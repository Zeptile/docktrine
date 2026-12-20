package handlers

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/gofiber/fiber/v2"
)

// Deploy holds (internal/deploy/holds.go): the setting per environment and
// the acceptances of a CVE's risk that let a deploy through it. Every
// change is in the audit log, with who, why and until when.

const (
	maxAcceptance = 365 * 24 * time.Hour
	// How far back GET .../hold?history=true goes
	acceptanceHistory = 90 * 24 * time.Hour
	maxReason         = 500
)

var vulnIDPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*-[A-Za-z0-9._:-]{1,60}$`)

// HoldView is an environment's deploy hold.
type HoldView struct {
	database.DeployHold
	// False when images aren't scanned: the hold can't check anything
	Scanning bool `json:"scanning"`
	// Active acceptances, newest first
	Acceptances []database.RiskAcceptance `json:"acceptances"`
	// With history=true: those of the last 90 days, expired and revoked too
	History []database.RiskAcceptance `json:"history,omitempty"`
}

func (h *Handler) holdView(envID int64, history bool) (*HoldView, error) {
	hold, err := h.db.GetDeployHold(envID)
	if err != nil {
		return nil, err
	}
	feeds, err := h.findingsFeeds()
	if err != nil {
		return nil, err
	}
	out := &HoldView{DeployHold: hold, Scanning: feeds.Scanning}
	now := time.Now()
	if out.Acceptances, err = h.db.ListRiskAcceptances(envID, now, nil); err != nil {
		return nil, err
	}
	if history {
		since := now.Add(-acceptanceHistory)
		if out.History, err = h.db.ListRiskAcceptances(envID, now, &since); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// GetDeployHold godoc
// @Summary An environment's deploy hold
// @Description Whether deploys of images with a critical or exploited vulnerability that has a fix are refused, and the accepted risks that let them through.
// @Tags apps
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Param history query bool false "Also expired and revoked acceptances of the last 90 days"
// @Success 200 {object} HoldView
// @Router /apps/{app}/{env}/hold [get]
func (h *Handler) GetDeployHold(c *fiber.Ctx) error {
	env, err := h.environmentParam(c)
	if env == nil {
		return err
	}
	out, err := h.holdView(env.ID, c.QueryBool("history"))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(out)
}

// SetDeployHold godoc
// @Summary Turn an environment's deploy hold on or off
// @Tags apps
// @Accept json
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Param body body object true "{\"enabled\": true}"
// @Success 200 {object} HoldView
// @Router /apps/{app}/{env}/hold [put]
func (h *Handler) SetDeployHold(c *fiber.Ctx) error {
	env, err := h.environmentParam(c)
	if env == nil {
		return err
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := c.BodyParser(&body); err != nil || body.Enabled == nil {
		return c.Status(400).JSON(fiber.Map{"error": `the body must be {"enabled": true} or {"enabled": false}`})
	}
	middleware.AuditDetail(c, "enabled", *body.Enabled)
	if err := h.db.SetDeployHold(env.ID, *body.Enabled, createdBy(c), time.Now()); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	out, err := h.holdView(env.ID, false)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(out)
}

// AcceptRiskRequest accepts the risk of CVEs in an environment.
type AcceptRiskRequest struct {
	VulnIDs []string `json:"vuln_ids"`
	Reason  string   `json:"reason"`
	// Until when: RFC 3339 or a date (YYYY-MM-DD, the end of that day in
	// UTC); or For, a duration such as 30d or 12h
	Until string `json:"until,omitempty"`
	For   string `json:"for,omitempty"`
}

// acceptUntil reads when an acceptance expires.
func acceptUntil(req AcceptRiskRequest, now time.Time) (time.Time, error) {
	var until time.Time
	switch {
	case req.Until != "" && req.For != "":
		return until, fmt.Errorf("give until or for, not both")
	case req.Until != "":
		if t, err := time.Parse(time.RFC3339, req.Until); err == nil {
			until = t
		} else if d, err := time.Parse("2006-01-02", req.Until); err == nil {
			until = d.Add(24*time.Hour - time.Second)
		} else {
			return until, fmt.Errorf("until must be a date (YYYY-MM-DD) or an RFC 3339 time")
		}
	case req.For != "":
		d, err := parseDays(req.For)
		if err != nil {
			return until, err
		}
		until = now.Add(d)
	default:
		return until, fmt.Errorf("say until when the risk is accepted: until (a date) or for (such as 30d)")
	}
	if !until.After(now) {
		return until, fmt.Errorf("until is in the past")
	}
	if until.Sub(now) > maxAcceptance {
		return until, fmt.Errorf("an acceptance lasts a year at most")
	}
	return until, nil
}

// parseDays reads a duration with days: 30d, 12h, 1d12h.
func parseDays(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	var total time.Duration
	if i := strings.Index(s, "d"); i > 0 {
		n, err := strconv.Atoi(s[:i])
		if err != nil || n < 0 {
			return 0, fmt.Errorf("for must be a duration such as 30d or 12h")
		}
		total = time.Duration(n) * 24 * time.Hour
		s = s[i+1:]
	}
	if s != "" {
		d, err := time.ParseDuration(s)
		if err != nil {
			return 0, fmt.Errorf("for must be a duration such as 30d or 12h")
		}
		total += d
	}
	if total <= 0 {
		return 0, fmt.Errorf("for must be more than zero")
	}
	return total, nil
}

// AcceptRisk godoc
// @Summary Accept the risk of CVEs in an environment
// @Description Lets the environment's deploy hold through images with these vulnerabilities until the acceptance expires. Who, why and until when go in the audit log. An active acceptance of the same CVE is replaced.
// @Tags apps
// @Accept json
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Param body body AcceptRiskRequest true "CVEs, reason, until or for"
// @Success 201 {array} database.RiskAcceptance
// @Router /apps/{app}/{env}/hold/accept [post]
func (h *Handler) AcceptRisk(c *fiber.Ctx) error {
	env, err := h.environmentParam(c)
	if env == nil {
		return err
	}
	var req AcceptRiskRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	req.Reason = strings.TrimSpace(req.Reason)
	if req.Reason == "" {
		return c.Status(400).JSON(fiber.Map{"error": "say why the risk is accepted (reason)"})
	}
	if len(req.Reason) > maxReason {
		return c.Status(400).JSON(fiber.Map{"error": fmt.Sprintf("the reason is %d characters at most", maxReason)})
	}
	if len(req.VulnIDs) == 0 || len(req.VulnIDs) > 100 {
		return c.Status(400).JSON(fiber.Map{"error": "give one to 100 vulnerability IDs (vuln_ids)"})
	}
	ids := []string{}
	for _, id := range req.VulnIDs {
		id = strings.ToUpper(strings.TrimSpace(id))
		if !vulnIDPattern.MatchString(id) {
			return c.Status(400).JSON(fiber.Map{"error": fmt.Sprintf("%q isn't a vulnerability ID such as CVE-2021-44228", id)})
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	now := time.Now()
	until, err := acceptUntil(req, now)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditDetail(c, "vulns", strings.Join(ids, ","))
	middleware.AuditDetail(c, "reason", req.Reason)
	middleware.AuditDetail(c, "until", until.UTC().Format(time.RFC3339))
	out := []database.RiskAcceptance{}
	for _, id := range ids {
		a, err := h.db.AcceptRisk(env.ID, id, req.Reason, createdBy(c), until, now)
		if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		out = append(out, *a)
	}
	return c.Status(201).JSON(out)
}

// RevokeRisk godoc
// @Summary Withdraw an accepted risk
// @Description The environment's deploy hold refuses the CVE again from the next deploy.
// @Tags apps
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Param vuln path string true "Vulnerability ID"
// @Success 204
// @Router /apps/{app}/{env}/hold/accept/{vuln} [delete]
func (h *Handler) RevokeRisk(c *fiber.Ctx) error {
	env, err := h.environmentParam(c)
	if env == nil {
		return err
	}
	id := strings.ToUpper(c.Params("vuln"))
	middleware.AuditDetail(c, "vuln", id)
	n, err := h.db.RevokeRisk(env.ID, id, createdBy(c), time.Now())
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if n == 0 {
		return c.Status(404).JSON(fiber.Map{"error": fmt.Sprintf("%s isn't accepted in %s/%s", id, env.App, env.Name)})
	}
	return c.SendStatus(204)
}
