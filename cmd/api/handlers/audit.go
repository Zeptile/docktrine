package handlers

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/gofiber/fiber/v2"
)

// auditFilter reads filters from the query string. Without audit.view a
// signed-in user sees only their own events.
func auditFilter(c *fiber.Ctx) (database.AuditFilter, error) {
	f := database.AuditFilter{
		Actor:   c.Query("actor"),
		Action:  c.Query("action"),
		Outcome: c.Query("outcome"),
		Target:  c.Query("target"),
		Query:   c.Query("q"),
		Limit:   c.QueryInt("limit", 100),
	}
	if v := c.Query("actor_id"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return f, fmt.Errorf("invalid actor_id")
		}
		f.ActorID = &id
	}
	if v := c.Query("before"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return f, fmt.Errorf("invalid before")
		}
		f.Before = id
	}
	for _, t := range []struct {
		name string
		dst  *time.Time
	}{{"since", &f.Since}, {"until", &f.Until}} {
		if v := c.Query(t.name); v != "" {
			parsed, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return f, fmt.Errorf("%s must be an RFC 3339 time, like 2026-01-31T00:00:00Z", t.name)
			}
			*t.dst = parsed
		}
	}
	p := middleware.GetPrincipal(c)
	if !p.CanGlobally(access.AuditView) {
		id := p.UserID()
		if id == nil {
			return f, fiber.ErrForbidden
		}
		f.ActorID, f.Actor = id, ""
	}
	return f, nil
}

// ListAudit godoc
// @Summary Search the audit log
// @Description Newest first. Filters: actor_id, actor, action (exact, or a category ending in "." like "user."), outcome (ok, denied, failed), target, q (free text), since and until (RFC 3339), before (an event id, for the next page), limit (default 100, at most 1000). Without audit.view, only your own events.
// @Tags audit
// @Produce json
// @Success 200 {object} interface{}
// @Router /audit [get]
func (h *Handler) ListAudit(c *fiber.Ctx) error {
	f, err := auditFilter(c)
	if err == fiber.ErrForbidden {
		return forbidden(c, access.AuditView, access.Resource{})
	}
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	events, err := h.db.ListAudit(f)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	result := fiber.Map{"events": events}
	if len(events) > 0 && len(events) == f.Limit {
		result["next_before"] = events[len(events)-1].ID
	}
	return c.JSON(result)
}

// AuditStats godoc
// @Summary Audit log summary
// @Description Counts for the last 24 hours
// @Tags audit
// @Produce json
// @Success 200 {object} database.AuditStats
// @Router /audit/stats [get]
func (h *Handler) AuditStats(c *fiber.Ctx) error {
	s, err := h.db.AuditStats()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(fiber.Map{"stats": s, "retention_days": h.auditRetentionDays})
}

// VerifyAudit godoc
// @Summary Check the audit log's integrity
// @Description Recomputes the hash chain: any event edited or removed (other than by retention) shows up
// @Tags audit
// @Produce json
// @Success 200 {object} database.AuditVerification
// @Router /audit/verify [get]
func (h *Handler) VerifyAudit(c *fiber.Ctx) error {
	middleware.Audit(c, "audit.verify", "")
	v, err := h.db.VerifyAudit()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditDetail(c, "ok", v.OK)
	return c.JSON(v)
}

// ExportAudit godoc
// @Summary Export the audit log
// @Description Every matching event (the same filters as listing, without a limit), as CSV or JSON lines
// @Tags audit
// @Produce text/csv
// @Param format query string false "csv (default) or jsonl"
// @Router /audit/export [get]
func (h *Handler) ExportAudit(c *fiber.Ctx) error {
	f, err := auditFilter(c)
	if err == fiber.ErrForbidden {
		return forbidden(c, access.AuditView, access.Resource{})
	}
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	format := c.Query("format", "csv")
	if format != "csv" && format != "jsonl" {
		return c.Status(400).JSON(fiber.Map{"error": "format is csv or jsonl"})
	}
	// Exporting is itself worth knowing about
	middleware.Audit(c, "audit.export", "")
	middleware.AuditDetail(c, "format", format)

	name := "docktrine-audit-" + time.Now().UTC().Format("20060102-150405") + "." + format
	c.Set(fiber.HeaderContentDisposition, `attachment; filename="`+name+`"`)
	if format == "csv" {
		c.Set(fiber.HeaderContentType, "text/csv; charset=utf-8")
	} else {
		c.Set(fiber.HeaderContentType, "application/x-ndjson")
	}

	// Rendered here rather than streamed, so the auditor sees the outcome
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)
	if format == "csv" {
		cw := csv.NewWriter(w)
		cw.Write([]string{"id", "time", "actor", "actor_id", "via", "key", "ip", "action", "target", "outcome", "status", "detail", "user_agent", "hash"})
		err = h.db.EachAudit(f, func(e *database.AuditEvent) error {
			actorID, detail := "", ""
			if e.ActorID != nil {
				actorID = strconv.FormatInt(*e.ActorID, 10)
			}
			if len(e.Detail) > 0 {
				b, _ := json.Marshal(e.Detail)
				detail = string(b)
			}
			return cw.Write([]string{
				strconv.FormatInt(e.ID, 10), e.At.UTC().Format(time.RFC3339), csvSafe(e.Actor), actorID, e.Via,
				csvSafe(e.KeyName), e.IP, e.Action, csvSafe(e.Target), e.Outcome, strconv.Itoa(e.Status),
				csvSafe(detail), csvSafe(e.UserAgent), e.Hash,
			})
		})
		cw.Flush()
	} else {
		enc := json.NewEncoder(w)
		err = h.db.EachAudit(f, func(e *database.AuditEvent) error {
			return enc.Encode(struct {
				*database.AuditEvent
				Hash string `json:"hash"`
			}{e, e.Hash})
		})
	}
	if err != nil {
		c.Set(fiber.HeaderContentDisposition, "")
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	w.Flush()
	return c.Send(buf.Bytes())
}

// csvSafe stops spreadsheets from running a cell as a formula.
func csvSafe(s string) string {
	if s != "" && (s[0] == '=' || s[0] == '+' || s[0] == '-' || s[0] == '@') {
		return "'" + s
	}
	return s
}
