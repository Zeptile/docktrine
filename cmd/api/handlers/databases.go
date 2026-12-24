package handlers

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/console"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/gofiber/contrib/websocket"
	"github.com/gofiber/fiber/v2"
)

// SetDatabases sets what runs the managed databases.
func (h *Handler) SetDatabases(m *managed.Manager) { h.databases = m }

func databaseResource(d *database.ManagedDatabase) access.Resource {
	r := access.Resource{Database: d.Name}
	if p := d.Primary(); p != nil {
		r.Server = p.Server
	}
	return r
}

// DatabaseResource is the managed database in the path (/:name).
func (h *Handler) DatabaseResource(c *fiber.Ctx) (access.Resource, bool, error) {
	d, err := h.db.GetManagedDatabase(c.Params("name"))
	if err != nil {
		return access.Resource{}, false, c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if d == nil {
		return access.Resource{}, false, c.Status(404).JSON(fiber.Map{"error": "database not found"})
	}
	c.Locals("database", d)
	return databaseResource(d), true, nil
}

func pathDatabase(c *fiber.Ctx) *database.ManagedDatabase {
	d, _ := c.Locals("database").(*database.ManagedDatabase)
	return d
}

// DatabaseChange is a database and the operation that changes it.
type DatabaseChange struct {
	Database  *database.ManagedDatabase  `json:"database"`
	Operation *database.ManagedOperation `json:"operation"`
}

// DatabaseDetails is a database, how it is right now, and what was last
// done to it.
type DatabaseDetails struct {
	*database.ManagedDatabase
	Status     []managed.Status            `json:"status"`
	Operations []database.ManagedOperation `json:"operations"`
	// Its name on the private network; empty until apps can be linked
	Hostname string `json:"hostname,omitempty"`
	Address  string `json:"address,omitempty"`
	// The one that is only to read, once it had a replica
	ReplicasHostname string `json:"replicas_hostname,omitempty"`
	ReplicasAddress  string `json:"replicas_address,omitempty"`
	// The apps linked to it, those that wait for approval, and those whose
	// data is still there
	Links []database.ManagedLink `json:"links"`
	// How its snapshots are; GET /databases/{name}/snapshots lists them
	Snapshots *managed.SnapshotSummary `json:"snapshots"`
	// What was last measured, and when it alerts; GET
	// /databases/{name}/monitoring has how it was before
	Monitoring *managed.MonitorSummary `json:"monitoring"`
	// When it was last looked up which versions are out
	ReleasesAt *time.Time `json:"releases_at,omitempty"`
}

// DatabaseOptions are what a new database can have.
type DatabaseOptions struct {
	Versions    []managed.Version `json:"versions"`
	MinMemoryMB int               `json:"min_memory_mb"`
	// Sizes to offer; any size from the least is fine
	MemoryMB []int `json:"memory_mb"`
}

// ListDatabases godoc
// @Summary List managed databases
// @Description Those the caller may see, with the state Docktrine last left them in. A destroyed one whose data was kept is listed as destroyed.
// @Tags databases
// @Produce json
// @Param details query bool false "Each as GET /databases/{name} answers, but with only its last operation"
// @Success 200 {array} database.ManagedDatabase
// @Success 200 {array} DatabaseDetails
// @Router /databases [get]
func (h *Handler) ListDatabases(c *fiber.Ctx) error {
	all, err := h.db.ListManagedDatabases()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	p := middleware.GetPrincipal(c)
	visible := []database.ManagedDatabase{}
	for i := range all {
		if p.Can(access.DatabasesView, databaseResource(&all[i])) {
			visible = append(visible, all[i])
		}
	}
	if !c.QueryBool("details", false) {
		list := make([]*database.ManagedDatabase, len(visible))
		for i := range visible {
			list[i] = &visible[i]
		}
		if _, err := h.databases.Notice(list...); err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(visible)
	}
	// At once, so that a node that doesn't answer holds up only its own
	details, errs := make([]*DatabaseDetails, len(visible)), make([]error, len(visible))
	var wg sync.WaitGroup
	for i := range visible {
		wg.Go(func() { details[i], errs[i] = h.databaseDetails(&visible[i], 1) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(details)
}

// GetDatabaseOptions godoc
// @Summary What a new database can have
// @Description The PostgreSQL versions on offer, with when they stop getting fixes, and sizes
// @Tags databases
// @Produce json
// @Success 200 {object} DatabaseOptions
// @Router /databases/options [get]
func (h *Handler) GetDatabaseOptions(c *fiber.Ctx) error {
	return c.JSON(DatabaseOptions{Versions: h.databases.Versions(), MinMemoryMB: managed.MinMemoryMB,
		MemoryMB: []int{512, 1024, 2048, 4096, 8192, 16384}})
}

// GetDatabase godoc
// @Summary Get a managed database
// @Description With how each instance is right now, asked of its node, and its last operations with their logs
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Success 200 {object} DatabaseDetails
// @Failure 404 {object} interface{}
// @Router /databases/{name} [get]
func (h *Handler) GetDatabase(c *fiber.Ctx) error {
	details, err := h.databaseDetails(pathDatabase(c), 10)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(details)
}

// databaseDetails asks a database's nodes how it is, and reads its links and
// that many of its last operations.
func (h *Handler) databaseDetails(d *database.ManagedDatabase, operations int) (*DatabaseDetails, error) {
	ops, err := h.db.ListManagedOperations(d.ID, operations)
	if err != nil {
		return nil, err
	}
	for i := range ops {
		if ops[i].FinishedAt == nil {
			ops[i].Phases = managed.Phases(&ops[i])
		}
	}
	links, err := h.db.ListManagedLinks(d.ID)
	if err != nil {
		return nil, err
	}
	details := &DatabaseDetails{ManagedDatabase: d, Operations: ops, Links: links}
	if details.Snapshots, _, err = h.databases.Snapshots(d, time.Now()); err != nil {
		return nil, err
	}
	if details.Monitoring, err = h.databases.MonitorSummary(d); err != nil {
		return nil, err
	}
	if details.ReleasesAt, err = h.databases.Notice(d); err != nil {
		return nil, err
	}
	endpoint, err := h.db.GetManagedEndpoint(d.ID, database.EndpointPrimary)
	if err != nil {
		return nil, err
	}
	if endpoint != nil {
		details.Hostname, details.Address = managed.Hostname(d.Name), endpoint.Address
	}
	if endpoint, err = h.db.GetManagedEndpoint(d.ID, database.EndpointReplicas); err != nil {
		return nil, err
	}
	if endpoint != nil {
		details.ReplicasHostname, details.ReplicasAddress = database.ManagedHostname(d.Name, database.EndpointReplicas), endpoint.Address
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	details.Status = h.databases.Status(ctx, d)
	return details, nil
}

// databaseRequest reads what a new database should be. ok is false when it
// answered already.
func (h *Handler) databaseRequest(c *fiber.Ctx) (req managed.CreateRequest, ok bool, err error) {
	if err := c.BodyParser(&req); err != nil {
		return req, false, c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	// Who may not create any learns nothing about nodes or names
	p := middleware.GetPrincipal(c)
	server, err := h.db.ResolveServer(req.Node)
	r := access.Resource{Database: req.Name, Server: req.Node}
	if err == nil {
		r.Server = server.Name
	}
	if !p.Can(access.DatabasesManage, r) {
		return req, false, forbidden(c, access.DatabasesManage, r)
	}
	if err != nil {
		return req, false, c.Status(404).JSON(fiber.Map{"error": err.Error()})
	}
	req.Node = server.Name
	if err := h.databases.Normalize(&req); err != nil {
		return req, false, c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	return req, true, nil
}

// PreflightDatabase godoc
// @Summary Check whether a node can take a new database
// @Description The name, the version, and the node's memory, disk and private network. Creating one checks the same, and refuses when a check failed.
// @Tags databases
// @Accept json
// @Produce json
// @Param request body managed.CreateRequest true "What it should be"
// @Success 200 {object} deploy.PreflightResult
// @Failure 400 {object} interface{}
// @Router /databases/preflight [post]
func (h *Handler) PreflightDatabase(c *fiber.Ctx) error {
	req, ok, err := h.databaseRequest(c)
	if !ok {
		return err
	}
	checks, err := h.databases.Preflight(context.Background(), &req)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(deploy.PreflightResult{Checks: checks})
}

// CreateDatabase godoc
// @Summary Create a managed database
// @Description Checks the node and creates it in the background: poll the database until its state is running, or failed with a message. A create that fails leaves nothing on the node.
// @Tags databases
// @Accept json
// @Produce json
// @Param request body managed.CreateRequest true "What it should be. The version, memory (1024 MB) and node have defaults"
// @Success 202 {object} DatabaseChange
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases [post]
func (h *Handler) CreateDatabase(c *fiber.Ctx) error {
	req, ok, err := h.databaseRequest(c)
	if !ok {
		return err
	}
	middleware.AuditTarget(c, "database:"+req.Name)
	middleware.AuditDetail(c, "node", req.Node)
	middleware.AuditDetail(c, "version", req.Version)
	middleware.AuditDetail(c, "memory_mb", req.MemoryMB)
	d, op, err := h.databases.Create(context.Background(), req, createdBy(c))
	if refused := (*managed.PreflightError)(nil); errors.As(err, &refused) {
		return c.Status(409).JSON(fiber.Map{"error": refused.Error(), "checks": refused.Checks})
	}
	return databaseChanged(c, d, op, err)
}

func databaseChanged(c *fiber.Ctx, d *database.ManagedDatabase, op *database.ManagedOperation, err error) error {
	var refused *database.LinkError
	var invalid *managed.InvalidError
	switch {
	case errors.As(err, &invalid):
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	case errors.Is(err, managed.ErrNotLinked), errors.Is(err, database.ErrNoReplica):
		return c.Status(404).JSON(fiber.Map{"error": err.Error()})
	case errors.As(err, &refused), errors.Is(err, managed.ErrLink):
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	case errors.Is(err, database.ErrDatabaseExists), errors.Is(err, database.ErrDatabaseBusy), errors.Is(err, database.ErrDatabaseState):
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	case err != nil:
		logger.Error(err, "Failed to change a database")
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.Status(202).JSON(DatabaseChange{d, op})
}

// StartDatabase godoc
// @Summary Start a managed database
// @Description In the background. Also brings back a destroyed one whose data was kept, and one whose container is gone.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Success 202 {object} DatabaseChange
// @Failure 409 {object} interface{}
// @Router /databases/{name}/start [post]
func (h *Handler) StartDatabase(c *fiber.Ctx) error {
	d, op, err := h.databases.Start(pathDatabase(c), createdBy(c))
	return databaseChanged(c, d, op, err)
}

// StopDatabase godoc
// @Summary Stop a managed database
// @Description In the background. It stays stopped, also after its node restarts, until it's started.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Success 202 {object} DatabaseChange
// @Failure 409 {object} interface{}
// @Router /databases/{name}/stop [post]
func (h *Handler) StopDatabase(c *fiber.Ctx) error {
	d, op, err := h.databases.Stop(pathDatabase(c), createdBy(c))
	return databaseChanged(c, d, op, err)
}

// DestroyDatabase godoc
// @Summary Destroy a managed database
// @Description Remove its container and network, in the background. Its data stays on the node, and starting it brings it back, unless delete_data=true. That also deletes the data of one destroyed before; the database is gone from the list then. dry_run=true only says what would be removed and kept. In a browser session it asks to confirm first (/me/confirm), and an API key's owner approves it.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Param delete_data query bool false "Also delete its data, for good"
// @Param dry_run query bool false "Only say what it would do"
// @Success 202 {object} DatabaseChange
// @Success 200 {object} managed.DestroyPlan
// @Failure 409 {object} interface{}
// @Router /databases/{name} [delete]
func (h *Handler) DestroyDatabase(c *fiber.Ctx) error {
	d := pathDatabase(c)
	deleteData := c.QueryBool("delete_data", false)
	middleware.AuditDetail(c, "delete_data", deleteData)
	if c.QueryBool("dry_run", false) {
		middleware.AuditDetail(c, "dry_run", true)
		plan, err := h.databases.PlanDestroy(d, deleteData)
		if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(plan)
	}
	if p := middleware.GetPrincipal(c); p == nil || p.Unconfirmed {
		reason := "this stops the database " + d.Name + " and removes its container; its data is kept"
		if deleteData {
			reason = "this deletes the database " + d.Name + " and all its data, for good"
		}
		return middleware.AskConfirm(c, reason)
	}
	d, op, err := h.databases.Destroy(d, deleteData, createdBy(c))
	return databaseChanged(c, d, op, err)
}

// NotADatabase refuses to start, stop or restart a managed database's
// container behind its back. It goes after ContainerResource.
func (h *Handler) NotADatabase(c *fiber.Ctx) error {
	labels, _ := c.Locals("container_labels").(map[string]string)
	if labels[deploy.LabelRole] == managed.Role {
		name := labels[managed.LabelDatabase]
		return c.Status(409).JSON(fiber.Map{"error": "This is the container of the managed database " + name + ". Start and stop the database instead"})
	}
	return c.Next()
}

// GetDatabaseLogs godoc
// @Summary Stream a managed database's logs
// @Description Plain-text logs of its primary, or of a replica. PostgreSQL writes the statements that failed, whole, in them. Following ends after 12 hours.
// @Tags databases
// @Produce plain
// @Param name path string true "Database name"
// @Param instance query int false "Number of the instance (default: the primary)"
// @Param tail query int false "Lines of history (default 200)"
// @Param follow query bool false "Keep streaming new lines"
// @Param since query string false "Only lines from this time on (RFC 3339)"
// @Param until query string false "Only lines before this time (RFC 3339)"
// @Failure 409 {object} interface{}
// @Router /databases/{name}/logs [get]
func (h *Handler) GetDatabaseLogs(c *fiber.Ctx) error {
	opts, err := logsOptions(c)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	ctx, cancel := context.WithTimeout(context.Background(), console.DefaultMaxDuration)
	d := pathDatabase(c)
	logs, err := h.databases.LogsOf(ctx, d, c.QueryInt("instance"), opts)
	if err != nil {
		cancel()
		if errors.Is(err, managed.ErrNoContainer) {
			return c.Status(409).JSON(fiber.Map{"error": "The database " + d.Name + " has no container (it is " + d.State + "), so it has no logs"})
		}
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	streamLogs(c, ctx, cancel, logs.Copy)
	return nil
}

// DatabaseConsoleUpgrade asks to confirm, and checks the handshake.
func (h *Handler) DatabaseConsoleUpgrade(c *fiber.Ctx) error {
	if p := middleware.GetPrincipal(c); p == nil || p.Unconfirmed {
		return middleware.AskConfirm(c, "its superuser can read and change every app's data")
	}
	return h.ShellUpgrade(c)
}

// DatabaseConsole godoc
// @Summary Open a managed database's console
// @Description psql in its primary, as the superuser. The same WebSocket protocol as a container's shell (/containers/{id}/shell). In a browser session it asks to confirm first (/me/confirm), and an API key's owner approves it.
// @Tags databases
// @Param name path string true "Database name"
// @Param cols query int false "Terminal columns"
// @Param rows query int false "Terminal rows"
// @Success 101
// @Failure 403 {object} interface{}
// @Router /databases/{name}/console [get]
func (h *Handler) DatabaseConsole() fiber.Handler {
	return websocket.New(h.serveDatabaseConsole, shellSocket)
}

func (h *Handler) serveDatabaseConsole(conn *websocket.Conn) {
	p, _ := conn.Locals("principal").(*middleware.Principal)
	d, _ := conn.Locals("database").(*database.ManagedDatabase)
	if p == nil || d == nil {
		shellError(conn, "Sign in first")
		return
	}
	record := h.socketAudit(conn, "database:"+d.Name)
	fail := func(outcome string, err error) {
		record("database.console_open", outcome, map[string]any{"error": err.Error()})
		shellError(conn, err.Error())
	}
	// Again, so that a route wired without its middleware can't hand it out
	if !p.Can(access.DatabasesConsole, databaseResource(d)) {
		fail(database.AuditDenied, fmt.Errorf("This needs the %q permission", access.DatabasesConsole))
		return
	}
	if p.Unconfirmed {
		fail(database.AuditDenied, errors.New("Confirm that it's you first"))
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cols, rows := console.ParseSize(conn.Query("cols"), conn.Query("rows"))
	sh, err := h.databases.Console(ctx, d, cols, rows)
	if errors.Is(err, managed.ErrNoContainer) {
		err = fmt.Errorf("The database %s has no container (it is %s)", d.Name, d.State)
	}
	if err != nil {
		logger.Warn(fmt.Sprintf("Console of the database %s for %s failed to open: %v", d.Name, p.Name(), err))
		fail(database.AuditFailed, err)
		return
	}
	opened := time.Now()
	logger.Info(fmt.Sprintf("Console of the database %s opened by %s [IP: %s]", d.Name, p.Name(), conn.IP()))
	record("database.console_open", database.AuditOK, nil)
	res := console.Bridge(conn, sh, console.Options{})
	duration := time.Since(opened).Round(time.Second)
	logger.Info(fmt.Sprintf("Console of the database %s closed for %s after %s: %s", d.Name, p.Name(), duration, res))
	record("database.console_close", database.AuditOK, map[string]any{
		"duration_seconds": int(duration.Seconds()), "result": fmt.Sprint(res),
	})
}
