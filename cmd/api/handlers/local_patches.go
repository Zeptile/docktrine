package handlers

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb/gateway"
	"github.com/Zeptile/docktrine/lb/patches"
	"github.com/gofiber/fiber/v2"
)

// LocalPatchList is GET /firewall/local-patches's answer.
type LocalPatchList struct {
	Patches []LocalPatchView `json:"patches"`
	// The ID to give a new one, and its rule IDs
	NextID    string `json:"next_id"`
	NextRules string `json:"next_rules"`
}

// LocalPatchView is a local patch, with its whole file (what `waf patch
// add` took) and whether it's still in detect.
type LocalPatchView struct {
	database.LocalPatch
	Detect bool `json:"detect"`
}

// ListLocalPatches godoc
// @Summary This install's local patches
// @Description Virtual patches added to this install only (LP-0001...), each with its file (patch.json's fields and its rules), whether it's on, and until when it only logs. next_id is the ID to give a new one.
// @Tags firewall
// @Produce json
// @Success 200 {object} LocalPatchList
// @Router /firewall/local-patches [get]
func (h *Handler) ListLocalPatches(c *fiber.Ctx) error {
	list, err := h.db.ListLocalPatches()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	out := LocalPatchList{Patches: []LocalPatchView{}}
	for _, p := range list {
		out.Patches = append(out.Patches, LocalPatchView{LocalPatch: p, Detect: p.Detect()})
	}
	if h.lb != nil {
		out.NextID, _ = h.lb.NextLocalPatchID()
	} else {
		out.NextID = "LP-0001"
	}
	if lo, hi, ok := patches.RuleRange(out.NextID); ok {
		out.NextRules = strconv.Itoa(lo) + " to " + strconv.Itoa(hi)
	}
	return c.JSON(out)
}

// LocalPatchBody is a patch to test or add.
type LocalPatchBody struct {
	// patch.json's fields with the rules in "rules" (lb/patches/README.md)
	Patch json.RawMessage `json:"patch" swaggertype:"object"`
	// Add only: how long it only logs, as a Go duration (1h to 720h;
	// default 72h)
	DetectFor string `json:"detect_for,omitempty"`
}

func readPatchBody(c *fiber.Ctx) (*patches.File, time.Duration, error) {
	var b LocalPatchBody
	dec := json.NewDecoder(strings.NewReader(string(c.Body())))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return nil, 0, errors.New("invalid body: " + err.Error())
	}
	if len(b.Patch) == 0 {
		return nil, 0, errors.New("patch: the patch file is required")
	}
	f, err := patches.ParseFile(b.Patch)
	if err != nil {
		return nil, 0, errors.New("patch: " + err.Error())
	}
	var d time.Duration
	if b.DetectFor != "" {
		if d, err = time.ParseDuration(b.DetectFor); err != nil {
			return nil, 0, errors.New("detect_for: " + err.Error())
		}
	}
	return f, d, nil
}

func patchError(c *fiber.Ctx, err error) error {
	if errors.Is(err, gateway.ErrPatchTestsUnsupported) {
		return c.Status(503).JSON(fiber.Map{"error": err.Error()})
	}
	return c.Status(400).JSON(fiber.Map{"error": err.Error()})
}

// TestLocalPatch godoc
// @Summary Test a virtual patch
// @Description Runs a patch on the gateway against the docktrine_waf handler, in block mode, with its own tests (tests.caught must be refused with 403 and an event naming the patch, tests.pass let through) and the corpus of ordinary traffic (let through). Nothing is applied. Checks the file first: ID, rules (SecRule, SecAction, SecMarker only, IDs in its range), software, versions, sources and tests.
// @Tags firewall
// @Accept json
// @Produce json
// @Param body body LocalPatchBody true "The patch"
// @Success 200 {object} gateway.PatchTestReport
// @Router /firewall/local-patches/test [post]
func (h *Handler) TestLocalPatch(c *fiber.Ctx) error {
	if h.lb == nil {
		return c.Status(503).JSON(fiber.Map{"error": gateway.ErrPatchTestsUnsupported.Error()})
	}
	f, _, err := readPatchBody(c)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditTarget(c, "patch:"+f.ID)
	r, err := h.lb.TestPatch(c.UserContext(), f)
	if err != nil {
		return patchError(c, err)
	}
	middleware.AuditDetail(c, "passed", r.Passed)
	return c.JSON(r)
}

// AddLocalPatch godoc
// @Summary Add a local patch
// @Description Tests the patch (as POST /firewall/local-patches/test) and, when it passes, adds it to this install as a load balancer config change: every route with the firewall on runs it, unless in its patches_off. It only logs for detect_for (default 72h), then follows each route's mode. Its ID is LP-<4 digits> (next_id in the list), its rules 4000000+100N to +99. With dry_run, only tests it and says what would change. A failed test answers 422 with the plan and its test.
// @Tags firewall
// @Accept json
// @Produce json
// @Param dry_run query bool false "Only test it and say what would change"
// @Param body body LocalPatchBody true "The patch"
// @Success 200 {object} gateway.LocalPatchPlan
// @Router /firewall/local-patches [post]
func (h *Handler) AddLocalPatch(c *fiber.Ctx) error {
	if h.lb == nil {
		return c.Status(503).JSON(fiber.Map{"error": gateway.ErrPatchTestsUnsupported.Error()})
	}
	f, d, err := readPatchBody(c)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditTarget(c, "patch:"+f.ID)
	middleware.AuditDetail(c, "cves", f.CVEs)
	plan, err := h.lb.AddLocalPatch(c.UserContext(), f, d, middleware.GetPrincipal(c).Name(), c.QueryBool("dry_run"))
	if errors.Is(err, gateway.ErrPatchTestFailed) {
		return c.Status(422).JSON(fiber.Map{"error": err.Error(), "plan": plan})
	}
	if err != nil {
		return patchError(c, err)
	}
	auditPatchPlan(c, plan)
	if !plan.DryRun {
		middleware.AuditDetail(c, "detect_until", plan.DetectUntil)
	}
	return c.JSON(plan)
}

// SetLocalPatch godoc
// @Summary Switch a local patch on or off
// @Description A load balancer config change. A patch switched off stays listed, and can be switched back on.
// @Tags firewall
// @Accept json
// @Produce json
// @Param id path string true "Its ID, LP-0001"
// @Param dry_run query bool false "Only say what would change"
// @Param body body object true "{\"enabled\": false}"
// @Success 200 {object} gateway.LocalPatchPlan
// @Router /firewall/local-patches/{id} [patch]
func (h *Handler) SetLocalPatch(c *fiber.Ctx) error {
	if h.lb == nil {
		return c.Status(503).JSON(fiber.Map{"error": "no load balancer"})
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.Unmarshal(c.Body(), &body); err != nil || body.Enabled == nil {
		return c.Status(400).JSON(fiber.Map{"error": `invalid body: expected {"enabled": true|false}`})
	}
	id := c.Params("id")
	middleware.AuditTarget(c, "patch:"+id)
	middleware.AuditDetail(c, "enabled", *body.Enabled)
	plan, err := h.lb.SetLocalPatch(c.UserContext(), id, *body.Enabled, c.QueryBool("dry_run"))
	if err != nil {
		return patchError(c, err)
	}
	auditPatchPlan(c, plan)
	return c.JSON(plan)
}

// RemoveLocalPatch godoc
// @Summary Remove a local patch
// @Description A load balancer config change.
// @Tags firewall
// @Produce json
// @Param id path string true "Its ID, LP-0001"
// @Param dry_run query bool false "Only say what would change"
// @Success 200 {object} gateway.LocalPatchPlan
// @Router /firewall/local-patches/{id} [delete]
func (h *Handler) RemoveLocalPatch(c *fiber.Ctx) error {
	if h.lb == nil {
		return c.Status(503).JSON(fiber.Map{"error": "no load balancer"})
	}
	id := c.Params("id")
	middleware.AuditTarget(c, "patch:"+id)
	plan, err := h.lb.RemoveLocalPatch(c.UserContext(), id, c.QueryBool("dry_run"))
	if err != nil {
		return patchError(c, err)
	}
	auditPatchPlan(c, plan)
	return c.JSON(plan)
}

func auditPatchPlan(c *fiber.Ctx, p *gateway.LocalPatchPlan) {
	if p.DryRun {
		middleware.AuditDetail(c, "dry_run", true)
	}
	middleware.AuditDetail(c, "change", p.Action)
}
