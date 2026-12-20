package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/wafcandidates"
	"github.com/Zeptile/docktrine/lb/patches"
	"github.com/gofiber/fiber/v2"
)

// Patch candidates: built once a day from open data (wafcandidates) and
// stored whole; patches and skips are taken out when they're read, so
// either applies at once.

const (
	candidatesEvery = 24 * time.Hour
	// After a failure (offline, a feed down)
	candidatesRetry = 3 * time.Hour
)

// candidatesEnabled is false when DOCKTRINE_WAF_CANDIDATES=off: nothing is
// fetched, and the list stays empty.
func candidatesEnabled() bool {
	return !strings.EqualFold(os.Getenv("DOCKTRINE_WAF_CANDIDATES"), "off")
}

// StartWAFCandidates builds the list now if it is due, then checks every
// hour whether it is due again.
func (h *Handler) StartWAFCandidates(ctx context.Context) {
	if !candidatesEnabled() {
		logger.Info("Firewall patch candidates: off (DOCKTRINE_WAF_CANDIDATES)")
		return
	}
	feeds := wafcandidates.Public()
	go func() {
		// Out of the way of startup
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			h.buildCandidatesIfDue(ctx, feeds)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

func (h *Handler) buildCandidatesIfDue(ctx context.Context, feeds *wafcandidates.Feeds) {
	stored, err := h.db.GetWAFCandidates()
	if err != nil {
		logger.Error(err, "Failed to read the firewall's patch candidates")
		return
	}
	var prev *wafcandidates.List
	if stored != nil {
		since := time.Since(stored.AttemptedAt)
		if since < candidatesRetry || (stored.Error == "" && since < candidatesEvery) {
			return
		}
		if stored.List != "" {
			prev = &wafcandidates.List{}
			if err := json.Unmarshal([]byte(stored.List), prev); err != nil {
				prev = nil
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	start := time.Now()
	list, err := wafcandidates.Build(ctx, feeds, prev)
	if err != nil {
		logger.Warn("Firewall patch candidates: " + err.Error())
		if err := h.db.FailWAFCandidates(time.Now(), err.Error()); err != nil {
			logger.Error(err, "Failed to record the patch candidates' failure")
		}
		return
	}
	data, err := json.Marshal(list)
	if err == nil {
		err = h.db.SaveWAFCandidates(string(data), list.BuiltAt)
	}
	if err != nil {
		logger.Error(err, "Failed to store the firewall's patch candidates")
		return
	}
	logger.Info(fmt.Sprintf("Firewall patch candidates: %d, built in %s", len(list.Candidates), time.Since(start).Round(time.Second)))
}

// WAFCandidatesView is the list as the API returns it.
type WAFCandidatesView struct {
	// False when this install doesn't fetch them (DOCKTRINE_WAF_CANDIDATES=off)
	Enabled bool `json:"enabled"`
	// When the list was built; absent before one ever was (offline installs)
	BuiltAt     *time.Time `json:"built_at,omitempty"`
	AttemptedAt *time.Time `json:"attempted_at,omitempty"`
	// Why the last attempt failed
	Error      string                    `json:"error,omitempty"`
	Sources    []wafcandidates.Source    `json:"sources"`
	Candidates []wafcandidates.Candidate `json:"candidates"`
	// Candidates of the list not shown: past the limit, or that matched the filter
	More int `json:"more"`
	// Left out: a bundled patch covers them
	Covered int `json:"covered"`
	// Left out: skipped
	Skipped []database.WAFCandidateSkip `json:"skipped"`
}

var cveID = regexp.MustCompile(`^CVE-\d{4}-\d{4,}$`)

// ListWAFCandidates godoc
// @Summary Virtual patch candidates
// @Description CVEs a virtual patch could be written for, built once a day from open data: exploited in the wild (CISA KEV) or likely to be soon (EPSS), reachable over HTTP in self-hosted software (a nuclei HTTP template or an Emerging Threats HTTP rule names it), with affected packages from OSV. Each has its advisories, versions, scores, and the templates and rules found with their licences. Those a patch covers and those skipped are left out. Empty before the first build, and on installs that can't reach the feeds.
// @Tags firewall
// @Produce json
// @Param cve query string false "Only this CVE (skipped or covered ones too)"
// @Param limit query int false "At most this many (0: all)"
// @Success 200 {object} WAFCandidatesView
// @Router /firewall/candidates [get]
func (h *Handler) ListWAFCandidates(c *fiber.Ctx) error {
	out := WAFCandidatesView{Enabled: candidatesEnabled(), Sources: []wafcandidates.Source{}, Candidates: []wafcandidates.Candidate{}}
	stored, err := h.db.GetWAFCandidates()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	skips, err := h.db.ListWAFCandidateSkips()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	out.Skipped = skips
	var list wafcandidates.List
	if stored != nil {
		out.BuiltAt, out.AttemptedAt, out.Error = stored.BuiltAt, &stored.AttemptedAt, stored.Error
		if stored.List != "" {
			if err := json.Unmarshal([]byte(stored.List), &list); err != nil {
				return c.Status(500).JSON(fiber.Map{"error": "the stored list is unreadable: " + err.Error()})
			}
			out.Sources = list.Sources
		}
	}

	if want := strings.ToUpper(strings.TrimSpace(c.Query("cve"))); want != "" {
		for _, cand := range list.Candidates {
			if cand.CVE == want {
				out.Candidates = append(out.Candidates, cand)
			}
		}
		out.More = len(list.Candidates) - len(out.Candidates)
		return c.JSON(out)
	}

	// The patches the gateway runs: a fetched set, or the bundled one
	running := patches.List()
	if s := patches.Current(); s != nil {
		running = s.List()
	}
	// and this install's local patches, on or off
	if local, err := h.db.ListLocalPatches(); err == nil {
		for _, p := range local {
			running = append(running, p.File.SetPatch().Patch)
		}
	}
	covered := map[string]string{}
	for _, p := range running {
		for _, cve := range p.CVEs {
			covered[cve] = p.ID
		}
	}
	skipped := map[string]bool{}
	for _, s := range skips {
		skipped[s.CVE] = true
	}
	out.Candidates, out.Covered, _ = wafcandidates.Visible(list.Candidates, covered, skipped)
	if limit := c.QueryInt("limit"); limit > 0 && len(out.Candidates) > limit {
		out.More = len(out.Candidates) - limit
		out.Candidates = out.Candidates[:limit]
	}
	return c.JSON(out)
}

// SkipWAFCandidate godoc
// @Summary Skip a patch candidate
// @Description Leaves a CVE out of the candidates, with the reason (no such software here, its exploit has no shape a rule can catch...), until it is unskipped. Not a load balancer change.
// @Tags firewall
// @Accept json
// @Produce json
// @Param skip body object true "{cve, reason}"
// @Success 200 {object} database.WAFCandidateSkip
// @Router /firewall/candidates/skips [post]
func (h *Handler) SkipWAFCandidate(c *fiber.Ctx) error {
	var body struct {
		CVE    string `json:"cve"`
		Reason string `json:"reason"`
	}
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid body: " + err.Error()})
	}
	cve := strings.ToUpper(strings.TrimSpace(body.CVE))
	reason := strings.TrimSpace(body.Reason)
	middleware.AuditTarget(c, "cve:"+cve)
	if !cveID.MatchString(cve) {
		return c.Status(400).JSON(fiber.Map{"error": "cve: expected an ID like CVE-2025-29927"})
	}
	if reason == "" || len(reason) > 500 {
		return c.Status(400).JSON(fiber.Map{"error": "reason: say why, in at most 500 characters"})
	}
	middleware.AuditDetail(c, "reason", reason)
	s := database.WAFCandidateSkip{CVE: cve, Reason: reason, SkippedBy: middleware.GetPrincipal(c).Name(), SkippedAt: time.Now().UTC()}
	if err := h.db.SkipWAFCandidate(s); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(s)
}

// UnskipWAFCandidate godoc
// @Summary Unskip a patch candidate
// @Description Puts a skipped CVE back among the candidates, if the list has it.
// @Tags firewall
// @Param cve path string true "CVE ID"
// @Success 204
// @Router /firewall/candidates/skips/{cve} [delete]
func (h *Handler) UnskipWAFCandidate(c *fiber.Ctx) error {
	cve := strings.ToUpper(c.Params("cve"))
	middleware.AuditTarget(c, "cve:"+cve)
	ok, err := h.db.UnskipWAFCandidate(cve)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if !ok {
		return c.Status(404).JSON(fiber.Map{"error": cve + " isn't skipped"})
	}
	return c.SendStatus(204)
}
