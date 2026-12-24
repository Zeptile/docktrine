package handlers

import (
	"context"
	"errors"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/gofiber/fiber/v2"
)

// importRequest reads what to import. Copying an app's database reads all of
// it, as a shell in its container does. ok is false when it answered already.
func (h *Handler) importRequest(c *fiber.Ctx) (req managed.ImportRequest, ok bool, err error) {
	if err := c.BodyParser(&req); err != nil {
		return req, false, c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	if req.URL != "" {
		middleware.AuditDetail(c, "from", h.databases.SourceAddress(req.URL))
	}
	if req.Database != "" {
		middleware.AuditDetail(c, "into", req.Database)
	}
	if req.App == "" {
		return req, true, nil
	}
	middleware.AuditDetail(c, "from", req.App+"/"+req.Environment)
	r := h.linkResource(req.App, req.Environment)
	if !middleware.GetPrincipal(c).Can(access.ContainersShell, r) {
		return req, false, forbidden(c, access.ContainersShell, r)
	}
	return req, true, nil
}

// ListDatabaseImportSources godoc
// @Summary List the PostgreSQL servers in apps that can be imported
// @Description Those that run in apps' own stacks, with their version, databases and sizes, on every node that answers. Only of environments where you have containers.shell. One that can't be asked says why in error.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Success 200 {array} managed.AppSource
// @Router /databases/{name}/import/sources [get]
func (h *Handler) ListDatabaseImportSources(c *fiber.Ctx) error {
	p := middleware.GetPrincipal(c)
	list, err := h.databases.ImportSources(context.Background(), func(e *database.Environment) bool {
		return p.Can(access.ContainersShell, access.Resource{App: e.App, Env: e.Name, Server: e.Server})
	})
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(list)
}

// PreflightDatabaseImport godoc
// @Summary Check an import into a managed database
// @Description Looks at the source, which it only reads: its version, extensions, size, what its user can't read and what wouldn't come along, and whether the node has room. Importing checks the same, and refuses when a check failed. For an app on another node it may get PostgreSQL's image there first.
// @Tags databases
// @Accept json
// @Produce json
// @Param name path string true "Database name"
// @Param request body managed.ImportRequest true "As for the import"
// @Success 200 {object} managed.ImportPlan
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/import/preflight [post]
func (h *Handler) PreflightDatabaseImport(c *fiber.Ctx) error {
	req, ok, err := h.importRequest(c)
	if !ok {
		return err
	}
	plan, err := h.databases.PlanImport(context.Background(), pathDatabase(c), req)
	if err != nil {
		return insideFailed(c, err)
	}
	return c.JSON(plan)
}

// ImportDatabase godoc
// @Summary Copy a PostgreSQL database into a managed one
// @Description In the background, into a new PostgreSQL database in the server: from one that runs in an app here (app, environment, and service if it has several), which also needs containers.shell on it, or from any that the server's node can reach (url, a connection string, kept encrypted until it's done and never shown). The source is only read. The rows of every table are counted on both sides, at the moment that the copy is of; when they differ or anything fails, nothing of the copy stays. Users and rights don't come along. The app isn't switched over: once it's done, imported in GET /databases/{name}/contents says how, and how to go back. From an app it asks to confirm first in a browser session (/me/confirm), and an API key's owner approves it.
// @Tags databases
// @Accept json
// @Produce json
// @Param name path string true "Database name"
// @Param request body managed.ImportRequest true "Either app and environment, or url. database is what the copy is called: the app's name, or the source's, if left out"
// @Success 202 {object} DatabaseChange
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/import [post]
func (h *Handler) ImportDatabase(c *fiber.Ctx) error {
	req, ok, err := h.importRequest(c)
	if !ok {
		return err
	}
	d := pathDatabase(c)
	if req.App != "" && middleware.GetPrincipal(c).Unconfirmed {
		return middleware.AskConfirm(c, "this copies all the data of "+req.App+"/"+req.Environment+"'s own PostgreSQL into the database "+d.Name)
	}
	db, op, err := h.databases.Import(context.Background(), d, req, createdBy(c))
	if refused := (*managed.PreflightError)(nil); errors.As(err, &refused) {
		return c.Status(409).JSON(fiber.Map{"error": refused.Error(), "checks": refused.Checks})
	}
	if err != nil {
		return insideFailed(c, err)
	}
	return databaseChanged(c, db, op, nil)
}
