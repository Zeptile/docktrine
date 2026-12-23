package handlers

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/importer"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/gofiber/fiber/v2"
)

// Importing from Portainer needs import.run, which only counts everywhere:
// it reads every container on every server and creates environments and
// secrets on any of them, so scoped grants can't bound it.

// AnalyzePortainer godoc
// @Summary Analyze a Portainer for import
// @Description Read a Portainer CE 2.x instance with an access token (sent as X-API-Key; used for this request only, never stored) and return a plan: which Docktrine server each Portainer environment is, which stacks and containers become which environments, the volumes and directories they keep, and what can't be imported and why. Nothing is changed, in Portainer or on any server. Plans expire after 30 minutes.
// @Tags import
// @Accept json
// @Produce json
// @Param request body importer.AnalyzeRequest true "Portainer URL and access token"
// @Success 200 {object} importer.Plan
// @Failure 400 {object} interface{}
// @Router /import/portainer/analyze [post]
func (h *Handler) AnalyzePortainer(c *fiber.Ctx) error {
	var req importer.AnalyzeRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	if u, err := url.Parse(req.URL); err == nil {
		middleware.AuditTarget(c, "portainer:"+u.Host)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	plan, err := h.importer.Analyze(ctx, req)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	ready := 0
	for _, it := range plan.Items {
		if it.Status == importer.StatusReady {
			ready++
		}
	}
	middleware.AuditDetail(c, "plan", plan.ID)
	middleware.AuditDetail(c, "items", len(plan.Items))
	middleware.AuditDetail(c, "ready", ready)
	return c.JSON(plan)
}

// ApplyImport godoc
// @Summary Apply an import plan
// @Description Take over the picked items of a plan, one after another, in the background. "adopt" (the default) records an environment for what runs, without restarting anything; "redeploy" also backs up its volumes, checks the backup, then deploys it with Docktrine, keeping its compose project and volumes. skip_backup redeploys without a backup and must be said explicitly. Poll GET /import/runs/{id}.
// @Tags import
// @Accept json
// @Produce json
// @Param request body importer.ApplyRequest true "The plan and the items to take over"
// @Success 202 {object} importer.Run
// @Failure 400 {object} interface{}
// @Router /import/portainer/apply [post]
func (h *Handler) ApplyImport(c *fiber.Ctx) error {
	var req importer.ApplyRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	p := middleware.GetPrincipal(c)
	hostAccess := p.CanGlobally(access.AppsDeployHost)
	redeploys := slices.ContainsFunc(req.Items, func(s importer.Selection) bool { return s.Mode == importer.ModeRedeploy })
	if redeploys && hostAccess && p.Unconfirmed {
		return middleware.AskConfirm(c, "this deploys what you import, which may reach the node")
	}
	run, err := h.importer.Apply(req, createdBy(c), hostAccess)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	names := []string{}
	for _, it := range run.Items {
		names = append(names, fmt.Sprintf("%s → %s/%s (%s)", it.Name, it.App, it.Environment, it.Mode))
	}
	middleware.AuditTarget(c, "import:"+run.ID)
	middleware.AuditDetail(c, "source", run.Source)
	middleware.AuditDetail(c, "items", names)
	middleware.AuditDetail(c, "skip_backup", req.SkipBackup)
	logger.Info(fmt.Sprintf("Importing from Portainer %s as run %s: %d items", run.Source, run.ID, len(run.Items)))
	return c.Status(202).JSON(run)
}

// GetImportRun godoc
// @Summary Get an import run
// @Description Progress of an applied import, item by item, with each item's log. Runs are kept in memory.
// @Tags import
// @Produce json
// @Param id path string true "Run ID"
// @Success 200 {object} importer.Run
// @Failure 404 {object} interface{}
// @Router /import/runs/{id} [get]
func (h *Handler) GetImportRun(c *fiber.Ctx) error {
	run := h.importer.GetRun(c.Params("id"))
	if run == nil {
		return c.Status(404).JSON(fiber.Map{"error": "import run not found"})
	}
	return c.JSON(run)
}

// ListImportRuns godoc
// @Summary List recent import runs
// @Tags import
// @Produce json
// @Success 200 {array} importer.Run
// @Router /import/runs [get]
func (h *Handler) ListImportRuns(c *fiber.Ctx) error {
	return c.JSON(h.importer.Runs())
}
