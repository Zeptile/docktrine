package handlers

import (
	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/gofiber/fiber/v2"
)

// linkResource is an environment that a database is linked to, which may
// not be deployed yet.
func (h *Handler) linkResource(app, env string) access.Resource {
	r := access.Resource{App: app, Env: env}
	if e, err := h.db.GetEnvironment(app, env); err == nil && e != nil {
		r.Server = e.Server
	}
	return r
}

// needOnApp refuses who may not deploy an environment and set its secrets,
// which linking does. ok is false when it answered already.
func (h *Handler) needOnApp(c *fiber.Ctx, app, env string) (ok bool, err error) {
	r := h.linkResource(app, env)
	for _, perm := range []access.Permission{access.AppsDeploy, access.SecretsWrite} {
		if !middleware.GetPrincipal(c).Can(perm, r) {
			return false, forbidden(c, perm, r)
		}
	}
	return true, nil
}

// ListDatabaseLinks godoc
// @Summary List the apps linked to a managed database
// @Description By state: pending (a deploy asked for it, and someone who may manage the database has to approve it), approved (an app's previews, each linked as it's deployed), linking, linked, unlinking, or unlinked with the data still there. No passwords.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Success 200 {array} database.ManagedLink
// @Router /databases/{name}/links [get]
func (h *Handler) ListDatabaseLinks(c *fiber.Ctx) error {
	links, err := h.db.ListManagedLinks(pathDatabase(c).ID)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(links)
}

// LinkDatabase godoc
// @Summary Link an environment to a managed database
// @Description Makes a database and user of its own in it, opens the private network to it and sets the connection string as a secret, for the environment's next deploy. In the background; without an operation in the answer it's done. Also approves a link that a deploy asked for, and changes the name of a link's secret. The environment preview approves every preview of the app: each gets a database when it's deployed, deleted with it. Also needs apps.deploy and secrets.write on the environment, unless it asked. The first link makes the database's container again when it was created before the private network was on.
// @Tags databases
// @Accept json
// @Produce json
// @Param name path string true "Database name"
// @Param link body managed.LinkRequest true "What to link"
// @Success 202 {object} DatabaseChange
// @Failure 409 {object} interface{}
// @Router /databases/{name}/links [post]
func (h *Handler) LinkDatabase(c *fiber.Ctx) error {
	var req managed.LinkRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	d := pathDatabase(c)
	middleware.AuditDetail(c, "app", req.App+"/"+req.Environment)
	asked, err := h.db.GetManagedLink(d.ID, req.App, req.Environment)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if asked == nil || asked.State != database.LinkPending || req.Secret != "" && req.Secret != asked.SecretKey ||
		req.ReplicasSecret != nil && *req.ReplicasSecret != asked.ReplicasKey {
		if ok, err := h.needOnApp(c, req.App, req.Environment); !ok {
			return err
		}
	}
	d, op, err := h.databases.Link(d, req, createdBy(c))
	return databaseChanged(c, d, op, err)
}

// RotateDatabasePassword godoc
// @Summary Give a linked environment a new password
// @Description In the background: sets it in the secret, deploys the environment again as it is, and ends the old password once nothing uses it. Both work meanwhile. When the deploy fails the old one keeps working, and rotating again finishes it. Also needs apps.deploy and secrets.write on the environment.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Success 202 {object} DatabaseChange
// @Failure 404 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/links/{app}/{env}/rotate [post]
func (h *Handler) RotateDatabasePassword(c *fiber.Ctx) error {
	app, env := c.Params("app"), c.Params("env")
	middleware.AuditDetail(c, "app", app+"/"+env)
	if ok, err := h.needOnApp(c, app, env); !ok {
		return err
	}
	d, op, err := h.databases.Rotate(pathDatabase(c), app, env, createdBy(c))
	return databaseChanged(c, d, op, err)
}

// UnlinkDatabase godoc
// @Summary Unlink an environment from a managed database
// @Description Closes the network to it, cuts its connections, takes its user's password and removes the secret. Deploys don't link it again until someone does. Its data stays, unless delete_data=true, which also works on one unlinked before and needs databases.destroy; in a browser session that asks to confirm first (/me/confirm), and an API key's owner approves it. The environment preview is every preview's. dry_run=true only says what would go and stay. Refuses a link that waits for approval.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Param delete_data query bool false "Also delete its data, for good"
// @Param dry_run query bool false "Only say what it would do"
// @Success 202 {object} DatabaseChange
// @Success 200 {object} managed.UnlinkPlan
// @Failure 404 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/links/{app}/{env} [delete]
func (h *Handler) UnlinkDatabase(c *fiber.Ctx) error {
	d, app, env := pathDatabase(c), c.Params("app"), c.Params("env")
	deleteData := c.QueryBool("delete_data", false)
	middleware.AuditDetail(c, "app", app+"/"+env)
	middleware.AuditDetail(c, "delete_data", deleteData)
	p := middleware.GetPrincipal(c)
	if deleteData && !p.Can(access.DatabasesDestroy, databaseResource(d)) {
		return forbidden(c, access.DatabasesDestroy, databaseResource(d))
	}
	if c.QueryBool("dry_run", false) {
		middleware.AuditDetail(c, "dry_run", true)
		plan, err := h.databases.PlanUnlink(d, app, env, deleteData)
		if err != nil {
			return databaseChanged(c, nil, nil, err)
		}
		return c.JSON(plan)
	}
	if deleteData && p.Unconfirmed {
		return middleware.AskConfirm(c, "this deletes the data of "+app+"/"+env+" in the database "+d.Name+", for good")
	}
	d, op, err := h.databases.Unlink(d, app, env, deleteData, createdBy(c))
	return databaseChanged(c, d, op, err)
}
