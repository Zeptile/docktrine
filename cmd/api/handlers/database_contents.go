package handlers

import (
	"context"
	"errors"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/gofiber/fiber/v2"
)

// insideTimeout is for a few statements in a database, or a look at its
// node.
const insideTimeout = time.Minute

func insideContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), insideTimeout)
}

// insideFailed answers for what was asked of a server and didn't work.
func insideFailed(c *fiber.Ctx, err error) error {
	var refused *managed.RefusedError
	var preflight *managed.PreflightError
	switch {
	case errors.As(err, &preflight):
		return c.Status(409).JSON(fiber.Map{"error": preflight.Error(), "checks": preflight.Checks})
	case errors.As(err, &refused), errors.Is(err, managed.ErrNoContainer):
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	case errors.Is(err, managed.ErrNoUser), errors.Is(err, managed.ErrNoInner):
		return c.Status(404).JSON(fiber.Map{"error": err.Error()})
	}
	return databaseChanged(c, nil, nil, err)
}

// DatabaseContents are what a server has inside, and the extensions its
// databases can have.
type DatabaseContents struct {
	*managed.Contents
	Extensions []managed.Extension `json:"extensions"`
}

// GetDatabaseContents godoc
// @Summary What is in a managed database
// @Description The PostgreSQL databases in the server with their size and extensions, and the users that may sign in: linked apps' (named as their database), people's, and those made in the console, which are only shown. Asked of the server, so it has to run. No passwords.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Success 200 {object} DatabaseContents
// @Failure 409 {object} interface{}
// @Router /databases/{name}/contents [get]
func (h *Handler) GetDatabaseContents(c *fiber.Ctx) error {
	ctx, cancel := insideContext()
	defer cancel()
	in, err := h.databases.Contents(ctx, pathDatabase(c))
	if err != nil {
		return insideFailed(c, err)
	}
	return c.JSON(DatabaseContents{in, h.databases.Extensions()})
}

// InnerDatabaseRequest is a PostgreSQL database to add to a server.
type InnerDatabaseRequest struct {
	Name string `json:"name"`
}

// AddInnerDatabase godoc
// @Summary Add an empty PostgreSQL database to a managed database
// @Description With an owner of the same name that can't sign in. Linking an app to it by that name gives it to the app; users get rights on it with POST /databases/{name}/users.
// @Tags databases
// @Accept json
// @Param name path string true "Database name"
// @Param request body InnerDatabaseRequest true "Its name"
// @Success 204
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/databases [post]
func (h *Handler) AddInnerDatabase(c *fiber.Ctx) error {
	var req InnerDatabaseRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	middleware.AuditDetail(c, "in_it", req.Name)
	ctx, cancel := insideContext()
	defer cancel()
	if err := h.databases.AddInner(ctx, pathDatabase(c), req.Name); err != nil {
		return insideFailed(c, err)
	}
	return c.SendStatus(204)
}

// ExtensionsRequest turns extensions on and off.
type ExtensionsRequest struct {
	Add    []string `json:"add"`
	Remove []string `json:"remove"`
}

// ChangeDatabaseExtensions godoc
// @Summary Turn extensions of a PostgreSQL database on and off
// @Description Those that /databases/{name}/contents offers. All of them or none: turning one off is refused while something in the database uses it.
// @Tags databases
// @Accept json
// @Param name path string true "Database name"
// @Param inner path string true "The PostgreSQL database in it"
// @Param request body ExtensionsRequest true "What to turn on and off"
// @Success 204
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/databases/{inner} [patch]
func (h *Handler) ChangeDatabaseExtensions(c *fiber.Ctx) error {
	var req ExtensionsRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	middleware.AuditDetail(c, "in_it", c.Params("inner"))
	middleware.AuditDetail(c, "add", req.Add)
	middleware.AuditDetail(c, "remove", req.Remove)
	ctx, cancel := insideContext()
	defer cancel()
	if err := h.databases.ChangeExtensions(ctx, pathDatabase(c), c.Params("inner"), req.Add, req.Remove); err != nil {
		return insideFailed(c, err)
	}
	return c.SendStatus(204)
}

// DropInnerDatabase godoc
// @Summary Delete a PostgreSQL database in a managed database
// @Description With all its data and the users that were for it alone, for good. Refused while an app is linked to it. dry_run=true only says what would go. In a browser session it asks to confirm first (/me/confirm), and an API key's owner approves it. For the data that an unlinked app left the answer has an operation; without one it's done.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Param inner path string true "The PostgreSQL database in it"
// @Param dry_run query bool false "Only say what it would do"
// @Success 202 {object} DatabaseChange
// @Success 200 {object} managed.DropPlan
// @Failure 404 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/databases/{inner} [delete]
func (h *Handler) DropInnerDatabase(c *fiber.Ctx) error {
	d, inner := pathDatabase(c), c.Params("inner")
	middleware.AuditDetail(c, "in_it", inner)
	ctx, cancel := insideContext()
	defer cancel()
	if c.QueryBool("dry_run", false) {
		middleware.AuditDetail(c, "dry_run", true)
		plan, err := h.databases.PlanDropInner(ctx, d, inner)
		if err != nil {
			return insideFailed(c, err)
		}
		return c.JSON(plan)
	}
	if p := middleware.GetPrincipal(c); p == nil || p.Unconfirmed {
		return middleware.AskConfirm(c, "this deletes "+inner+" in the database "+d.Name+" and all its data, for good")
	}
	d, op, err := h.databases.DropInner(ctx, d, inner, createdBy(c))
	if err != nil {
		return insideFailed(c, err)
	}
	return databaseChanged(c, d, op, nil)
}

// AddDatabaseUser godoc
// @Summary Add a user to a managed database
// @Description For a person, or something that isn't an app here: linked apps have theirs from the link. It reads every table of one PostgreSQL database, those made later too, or also changes rows; never tables. The answer has the password and connection string, this once: Docktrine doesn't keep them. With without_password it can't sign in until someone asks for a password. People connect from their own devices on the private network, which takes databases.connect.
// @Tags databases
// @Accept json
// @Produce json
// @Param name path string true "Database name"
// @Param request body managed.UserRequest true "Who, on what"
// @Success 201 {object} managed.NewPassword
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/users [post]
func (h *Handler) AddDatabaseUser(c *fiber.Ctx) error {
	var req managed.UserRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	middleware.AuditDetail(c, "user", req.Name)
	middleware.AuditDetail(c, "in_it", req.Database)
	middleware.AuditDetail(c, "rights", req.Rights)
	middleware.AuditDetail(c, "limit", req.Limit)
	ctx, cancel := insideContext()
	defer cancel()
	made, err := h.databases.AddUser(ctx, pathDatabase(c), req)
	if err != nil {
		return insideFailed(c, err)
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.Status(201).JSON(made)
}

// SetDatabaseUserPassword godoc
// @Summary Give a user of a managed database a new password
// @Description The answer has it and the connection string, this once. The old one stops working at once; connections that are open stay. A linked app's is rotated instead (/databases/{name}/links/{app}/{env}/rotate).
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Param login path string true "The user"
// @Success 200 {object} managed.NewPassword
// @Failure 404 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/users/{login}/password [post]
func (h *Handler) SetDatabaseUserPassword(c *fiber.Ctx) error {
	middleware.AuditDetail(c, "user", c.Params("login"))
	ctx, cancel := insideContext()
	defer cancel()
	made, err := h.databases.SetUserPassword(ctx, pathDatabase(c), c.Params("login"))
	if err != nil {
		return insideFailed(c, err)
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.JSON(made)
}

// UserLimitRequest limits a user's connections.
type UserLimitRequest struct {
	// 0 for no limit of its own
	Limit *int `json:"limit"`
}

// SetDatabaseUserLimit godoc
// @Summary Limit a user's connections to a managed database
// @Description Also a linked app's, whose user is named as its database. For new connections: those that are open stay.
// @Tags databases
// @Accept json
// @Param name path string true "Database name"
// @Param login path string true "The user"
// @Param request body UserLimitRequest true "At most this many at once"
// @Success 204
// @Failure 400 {object} interface{}
// @Failure 404 {object} interface{}
// @Router /databases/{name}/users/{login} [patch]
func (h *Handler) SetDatabaseUserLimit(c *fiber.Ctx) error {
	var req UserLimitRequest
	if err := c.BodyParser(&req); err != nil || req.Limit == nil {
		return c.Status(400).JSON(fiber.Map{"error": "give a limit, or 0 for none"})
	}
	middleware.AuditDetail(c, "user", c.Params("login"))
	middleware.AuditDetail(c, "limit", *req.Limit)
	ctx, cancel := insideContext()
	defer cancel()
	if err := h.databases.SetUserLimit(ctx, pathDatabase(c), c.Params("login"), *req.Limit); err != nil {
		return insideFailed(c, err)
	}
	return c.SendStatus(204)
}

// RemoveDatabaseUser godoc
// @Summary Remove a user from a managed database
// @Description Cuts its connections. The data stays. A linked app is unlinked instead.
// @Tags databases
// @Param name path string true "Database name"
// @Param login path string true "The user"
// @Success 204
// @Failure 404 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/users/{login} [delete]
func (h *Handler) RemoveDatabaseUser(c *fiber.Ctx) error {
	middleware.AuditDetail(c, "user", c.Params("login"))
	ctx, cancel := insideContext()
	defer cancel()
	if err := h.databases.RemoveUser(ctx, pathDatabase(c), c.Params("login")); err != nil {
		return insideFailed(c, err)
	}
	return c.SendStatus(204)
}

// GetDatabaseSettings godoc
// @Summary A managed database's settings
// @Description Its memory and CPUs, and PostgreSQL's settings that someone changed, each with what it would be without that. With all=true also every setting that can be changed, which takes a running database.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Param all query bool false "Also every setting that can be changed"
// @Success 200 {object} managed.CurrentSettings
// @Router /databases/{name}/settings [get]
func (h *Handler) GetDatabaseSettings(c *fiber.Ctx) error {
	ctx, cancel := insideContext()
	defer cancel()
	s, err := h.databases.Settings(ctx, pathDatabase(c), c.QueryBool("all", false))
	if err != nil {
		return insideFailed(c, err)
	}
	return c.JSON(s)
}

// configureRequest reads what should change. ok is false when it answered
// already.
func configureRequest(c *fiber.Ctx) (req managed.ConfigureRequest, ok bool, err error) {
	if err := c.BodyParser(&req); err != nil {
		return req, false, c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	names := []string{}
	for name := range req.Settings {
		names = append(names, name)
	}
	middleware.AuditDetail(c, "settings", names)
	if req.MemoryMB != 0 {
		middleware.AuditDetail(c, "memory_mb", req.MemoryMB)
	}
	if req.CPUs != nil {
		middleware.AuditDetail(c, "cpus", *req.CPUs)
	}
	return req, true, nil
}

// PreflightDatabaseSettings godoc
// @Summary Check new settings of a managed database
// @Description PostgreSQL itself reads each value, and the node's memory and CPUs are checked. Says which settings need a restart. Changes nothing.
// @Tags databases
// @Accept json
// @Produce json
// @Param name path string true "Database name"
// @Param request body managed.ConfigureRequest true "What to change; a setting that is null goes back to the preset"
// @Success 200 {object} managed.ConfigurePlan
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/settings/preflight [post]
func (h *Handler) PreflightDatabaseSettings(c *fiber.Ctx) error {
	req, ok, err := configureRequest(c)
	if !ok {
		return err
	}
	ctx, cancel := insideContext()
	defer cancel()
	plan, err := h.databases.PlanConfigure(ctx, pathDatabase(c), req)
	if err != nil {
		return insideFailed(c, err)
	}
	return c.JSON(plan)
}

// ChangeDatabaseSettings godoc
// @Summary Change a managed database's settings
// @Description PostgreSQL's settings, its memory or its CPUs; what is left out stays. Checked as the preflight does, and refused with the checks when one failed. Then in the background: applied without a restart if none needs it; else tried on an empty server first, and the old settings come back if PostgreSQL doesn't start with the new ones. Without an operation in the answer nothing had to change.
// @Tags databases
// @Accept json
// @Produce json
// @Param name path string true "Database name"
// @Param request body managed.ConfigureRequest true "What to change; a setting that is null goes back to the preset"
// @Success 202 {object} DatabaseChange
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/settings [patch]
func (h *Handler) ChangeDatabaseSettings(c *fiber.Ctx) error {
	req, ok, err := configureRequest(c)
	if !ok {
		return err
	}
	ctx, cancel := insideContext()
	defer cancel()
	d, op, err := h.databases.Configure(ctx, pathDatabase(c), req, createdBy(c))
	if err != nil {
		return insideFailed(c, err)
	}
	return databaseChanged(c, d, op, nil)
}

// RestartDatabase godoc
// @Summary Restart a managed database
// @Description In the background. Apps can't connect for a few seconds. One made before the private network was on gets its name there.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Success 202 {object} DatabaseChange
// @Failure 409 {object} interface{}
// @Router /databases/{name}/restart [post]
func (h *Handler) RestartDatabase(c *fiber.Ctx) error {
	d, op, err := h.databases.Restart(pathDatabase(c), createdBy(c))
	return databaseChanged(c, d, op, err)
}

// connectDatabases are the managed databases the caller's devices reach.
func (h *Handler) connectDatabases(p *middleware.Principal) ([]ConnectService, error) {
	addresses, err := h.db.ListManagedAddresses()
	if err != nil {
		return nil, err
	}
	out := []ConnectService{}
	for _, a := range addresses {
		if p.Can(access.DatabasesConnect, access.Resource{Server: a.Server, Database: a.Database}) {
			out = append(out, ConnectService{Name: managed.Hostname(a.Database), Database: a.Database, Server: a.Server, Address: a.Address,
				Ports: []ConnectServicePort{{Port: a.Port, Protocol: "tcp"}}})
		}
	}
	return out, nil
}
