package handlers

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/registry"
	"github.com/gofiber/fiber/v2"
)

func createdBy(c *fiber.Ctx) string {
	if p := middleware.GetPrincipal(c); p != nil {
		return p.Name()
	}
	return "api"
}

func (h *Handler) environmentParam(c *fiber.Ctx) (*database.Environment, error) {
	env, err := h.db.GetEnvironment(c.Params("app"), c.Params("env"))
	if err != nil {
		return nil, c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if env == nil {
		return nil, c.Status(404).JSON(fiber.Map{
			"error": fmt.Sprintf("environment %s/%s not found", c.Params("app"), c.Params("env")),
		})
	}
	return env, nil
}

// GetConfig godoc
// @Summary Get deployer configuration
// @Description Settings the CLI needs to build and push images. registry is where images go: DOCKTRINE_REGISTRY if set, else the built-in registry's host (registry_builtin).
// @Tags deployments
// @Produce json
// @Success 200 {object} interface{}
// @Router /config [get]
func (h *Handler) GetConfig(c *fiber.Ctx) error {
	cfg := h.deployer.Config()
	return c.JSON(fiber.Map{
		"registry":         h.deployer.ImageRegistry(h.registryHost(c)),
		"registry_builtin": cfg.Registry == "" && h.registry != nil,
		"builtin_registry": h.registryHost(c),
		"npm_configured":   cfg.NPM != nil,
		// Deploys have somewhere to route hostnames: the load balancer or NPM
		"routes_hostnames": h.deployer.RoutesHostnames(),
	})
}

// CreateDeployment godoc
// @Summary Deploy an environment
// @Description Start a deployment from a resolved spec. Poll GET /deployments/{id} for progress.
// @Tags deployments
// @Accept json
// @Produce json
// @Param spec body manifest.Spec true "Resolved environment spec"
// @Success 202 {object} database.Deployment
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /deployments [post]
func (h *Handler) CreateDeployment(c *fiber.Ctx) error {
	var spec manifest.Spec
	if err := c.BodyParser(&spec); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	middleware.AuditTarget(c, "env:"+spec.App+"/"+spec.Environment)
	middleware.AuditDetail(c, "node", spec.Node)
	if spec.Image != "" {
		middleware.AuditDetail(c, "image", spec.Image)
	}

	// The target server, and where the environment runs now if it moves
	p := middleware.GetPrincipal(c)
	target := access.Resource{App: spec.App, Env: spec.Environment, Server: spec.Node}
	if server, err := h.db.ResolveServer(spec.Node); err == nil {
		target.Server = server.Name
	}
	// Replicas with no pin have no node yet: the scheduler only uses nodes
	// the principal may deploy to
	unpinned := spec.Node == "" && spec.ReplicaKeys().Replicated()
	if !unpinned && !p.Can(access.AppsDeploy, target) {
		return forbidden(c, access.AppsDeploy, target)
	}
	if existing, err := h.db.GetEnvironment(spec.App, spec.Environment); err == nil && existing != nil &&
		existing.Server != target.Server && !p.Can(access.AppsDeploy, envResource(existing)) {
		return forbidden(c, access.AppsDeploy, envResource(existing))
	}

	// Replicas: every pinned node, and the scheduler only places the
	// others where the principal may deploy
	for _, n := range spec.Nodes {
		r := access.Resource{App: spec.App, Env: spec.Environment, Server: n}
		if !p.Can(access.AppsDeploy, r) {
			return forbidden(c, access.AppsDeploy, r)
		}
	}
	dep, err := h.deployer.StartFile(&spec, createdBy(c), h.deployAccess(p, spec.App, spec.Environment))
	if err != nil {
		logger.Warn(fmt.Sprintf("Deployment of %s/%s rejected: %v", spec.App, spec.Environment, err))
		return deployRefused(c, err)
	}
	return c.Status(202).JSON(dep)
}

// ListDeployments godoc
// @Summary List recent deployments
// @Tags deployments
// @Produce json
// @Param limit query int false "Max results (default 50)"
// @Success 200 {array} database.Deployment
// @Router /deployments [get]
func (h *Handler) ListDeployments(c *fiber.Ctx) error {
	limit := c.QueryInt("limit", 50)
	p := middleware.GetPrincipal(c)
	envs, err := h.db.ListEnvironments()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	resources := map[int64]access.Resource{}
	for i := range envs {
		resources[envs[i].ID] = envResource(&envs[i])
	}
	// Deployments of an environment since destroyed are only an admin's
	resourceOf := func(d database.Deployment) access.Resource {
		if r, ok := resources[d.EnvironmentID]; ok {
			return r
		}
		return access.Resource{App: d.App, Env: d.Environment}
	}

	fetch := limit
	if !p.CanGlobally(access.AppsView) {
		fetch = 2000
	}
	all, err := h.db.ListDeployments(0, fetch)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	deployments := []database.Deployment{}
	for _, d := range all {
		r := resourceOf(d)
		if p.Can(access.AppsView, r) && len(deployments) < limit {
			deployments = append(deployments, forReader(p, r, d))
		}
	}
	return c.JSON(deployments)
}

// GetDeployment godoc
// @Summary Get a deployment and its log
// @Tags deployments
// @Produce json
// @Param id path int true "Deployment ID"
// @Success 200 {object} database.Deployment
// @Failure 404 {object} interface{}
// @Router /deployments/{id} [get]
func (h *Handler) GetDeployment(c *fiber.Ctx) error {
	id, err := strconv.ParseInt(c.Params("id"), 10, 64)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid deployment id"})
	}
	dep, err := h.db.GetDeployment(id)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if dep == nil {
		return c.Status(404).JSON(fiber.Map{"error": "deployment not found"})
	}
	r := access.Resource{App: dep.App, Env: dep.Environment}
	if env, err := h.db.GetEnvironment(dep.App, dep.Environment); err == nil && env != nil {
		r = envResource(env)
	}
	p := middleware.GetPrincipal(c)
	if !p.Can(access.AppsView, r) {
		return c.Status(404).JSON(fiber.Map{"error": "deployment not found"})
	}
	return c.JSON(forReader(p, r, *dep))
}

// How many past deployments each environment in the app list carries
const appHistory = 12

type historyEntry struct {
	ID        int64     `json:"id"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

// ListApps godoc
// @Summary List app environments
// @Description Every deployed environment with its latest deployment
// @Tags apps
// @Produce json
// @Success 200 {array} interface{}
// @Router /apps [get]
func (h *Handler) ListApps(c *fiber.Ctx) error {
	envs, err := h.db.ListEnvironments()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if err := h.db.WithReplicas(envs); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	checks, err := h.db.ListUpdateChecks()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	p := middleware.GetPrincipal(c)
	result := []fiber.Map{}
	for i := range envs {
		env := &envs[i]
		if !p.Can(access.AppsView, envResource(env)) {
			continue
		}
		recent, err := h.db.ListDeployments(env.ID, appHistory)
		if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		// The last few outcomes, oldest first, for a glance at how deploys go
		history := make([]historyEntry, len(recent))
		for j, d := range recent {
			history[len(recent)-1-j] = historyEntry{d.ID, d.Status, d.CreatedAt}
		}
		item := fiber.Map{"environment": env, "history": history}
		if len(recent) > 0 {
			item["latest_deployment"] = forReader(p, envResource(env), recent[0])
		}
		if env.CurrentDeploymentID != nil {
			if current, err := h.db.GetDeployment(*env.CurrentDeploymentID); err == nil && current != nil {
				current.Log = ""
				item["current_deployment"] = forReader(p, envResource(env), *current)
				if deploy.UpdatesCheckable(env, current.Spec) {
					if notice := deploy.UpdateNotice(env, checks[env.ID], current.Spec); notice != nil {
						item["update"] = notice
					}
				}
			}
		}
		result = append(result, item)
	}
	return c.JSON(result)
}

// GetAppEnvironment godoc
// @Summary Get an environment
// @Description Environment details, live containers and deployment history
// @Tags apps
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Success 200 {object} interface{}
// @Failure 404 {object} interface{}
// @Router /apps/{app}/{env} [get]
func (h *Handler) GetAppEnvironment(c *fiber.Ctx) error {
	env, err := h.environmentParam(c)
	if env == nil {
		return err
	}
	if env.ReplicaList, err = h.db.ListReplicas(env.ID); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	deployments, err := h.db.ListDeployments(env.ID, 25)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	hosts, err := h.db.ListProxyHosts(env.ID)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	domains := []string{}
	for _, host := range hosts {
		domains = append(domains, host.Domain)
	}
	// And the load balancer's, once deploys route through it
	lbHosts, err := h.deployer.LBHostnames(env)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	for _, host := range lbHosts {
		if !slices.Contains(domains, host) {
			domains = append(domains, host)
		}
	}
	pending, err := h.deployer.RoutesPending(env)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	firewall, err := h.deployer.EnvironmentFirewall(c.Context(), env)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	p := middleware.GetPrincipal(c)
	for i := range deployments {
		deployments[i] = forReader(p, envResource(env), deployments[i])
	}
	result := fiber.Map{
		"environment": env,
		"deployments": deployments,
		"hostnames":   domains,
		// Its load balancer routes aren't loaded yet
		"routes_pending": pending,
	}
	// Its HTTP route's firewall (docktrine.yaml's http.firewall)
	if firewall != nil {
		result["firewall"] = firewall
	}

	// Whether updates can be checked, and what the last check found
	if env.CurrentDeploymentID != nil {
		if current, err := h.db.GetDeployment(*env.CurrentDeploymentID); err == nil && current != nil {
			result["update_checkable"] = deploy.UpdatesCheckable(env, current.Spec)
			if notice := h.updateNotice(env, current); notice != nil {
				result["update"] = notice
			}
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	containers, err := h.deployer.Containers(ctx, env)
	if err != nil {
		result["containers_error"] = err.Error()
	} else {
		result["containers"] = containers
	}
	return c.JSON(result)
}

// GetAppUsage godoc
// @Summary Measure an environment
// @Description The memory and CPU each of its containers on its node uses now, and may use. Takes a second or two
// @Tags apps
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Success 200 {array} deploy.ContainerUse
// @Failure 502 {object} interface{}
// @Router /apps/{app}/{env}/usage [get]
func (h *Handler) GetAppUsage(c *fiber.Ctx) error {
	env, err := h.environmentParam(c)
	if env == nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	use, err := h.deployer.Use(ctx, env)
	if err != nil {
		return c.Status(502).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(use)
}

// GetAppLogs godoc
// @Summary Stream environment logs
// @Description Plain-text logs of every container of the environment
// @Tags apps
// @Produce plain
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Param tail query int false "Lines of history (default 200)"
// @Param follow query bool false "Keep streaming new lines"
// @Param since query string false "Only lines from this time on (RFC 3339)"
// @Param until query string false "Only lines before this time (RFC 3339)"
// @Router /apps/{app}/{env}/logs [get]
func (h *Handler) GetAppLogs(c *fiber.Ctx) error {
	env, err := h.environmentParam(c)
	if env == nil {
		return err
	}
	opts, err := logsOptions(c)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	ctx, cancel := context.WithCancel(context.Background())
	streamLogs(c, ctx, cancel, func(w io.Writer) error { return h.deployer.Logs(ctx, env, opts, w) })
	return nil
}

// logsOptions reads which lines of a log are asked for.
func logsOptions(c *fiber.Ctx) (deploy.LogsOptions, error) {
	opts := deploy.LogsOptions{Tail: c.QueryInt("tail", 200), Follow: c.QueryBool("follow", false)}
	for _, q := range []struct {
		name string
		to   *time.Time
	}{{"since", &opts.Since}, {"until", &opts.Until}} {
		if v := c.Query(q.name); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return opts, errors.New(q.name + " must be a time like 2026-12-18T10:00:00Z")
			}
			*q.to = t
		}
	}
	return opts, nil
}

// streamLogs answers with what write writes, as it comes. ctx is what write
// runs with: it's cancelled once the client has gone away.
func streamLogs(c *fiber.Ctx, ctx context.Context, cancel context.CancelFunc, write func(w io.Writer) error) {
	c.Set("Content-Type", "text/plain; charset=utf-8")
	c.Set("Cache-Control", "no-cache")
	c.Set("X-Accel-Buffering", "no")
	// What the client sends from here on is read by whenGone, so the
	// connection can't carry another request
	c.Context().SetConnectionClose()
	conn := c.Context().Conn()
	c.Context().SetBodyStreamWriter(func(w *bufio.Writer) {
		defer cancel()
		defer whenGone(conn, cancel)()
		out := &cancelOnError{w: w, cancel: cancel}
		if err := write(out); err != nil && ctx.Err() == nil {
			fmt.Fprintf(w, "error: %v\n", err)
			w.Flush()
		}
	})
}

// whenGone calls cancel once the client closes its connection. Writing only
// notices that with the next line, and a quiet container writes none: its
// log would hold one of the node's few SSH sessions for hours. The caller
// calls stop before it's done with the connection.
func whenGone(conn net.Conn, cancel context.CancelFunc) (stop func()) {
	tcp, ok := conn.(*net.TCPConn)
	if !ok {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, err := io.Copy(io.Discard, tcp); !errors.Is(err, os.ErrDeadlineExceeded) {
			cancel()
		}
	}()
	return func() {
		tcp.SetReadDeadline(time.Now())
		<-done
	}
}

// cancelOnError stops log streaming once the client has gone away.
type cancelOnError struct {
	w      *bufio.Writer
	cancel context.CancelFunc
}

func (c *cancelOnError) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if err != nil {
		c.cancel()
	}
	return n, err
}

func (c *cancelOnError) Flush() error {
	err := c.w.Flush()
	if err != nil {
		c.cancel()
	}
	return err
}

// RollbackEnvironment godoc
// @Summary Roll back an environment
// @Description Redeploy an earlier deployment (default: the previous successful one)
// @Tags apps
// @Accept json
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Success 202 {object} database.Deployment
// @Router /apps/{app}/{env}/rollback [post]
func (h *Handler) RollbackEnvironment(c *fiber.Ctx) error {
	env, err := h.environmentParam(c)
	if env == nil {
		return err
	}
	var body struct {
		DeploymentID int64 `json:"deployment_id"`
	}
	if len(c.Body()) > 0 {
		if err := c.BodyParser(&body); err != nil {
			return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
		}
	}

	dep, err := h.deployer.Rollback(env, body.DeploymentID, createdBy(c), h.deployAccess(middleware.GetPrincipal(c), env.App, env.Name))
	if err != nil {
		return deployRefused(c, err)
	}
	return c.Status(202).JSON(dep)
}

// deployAccess is what a principal may do with an environment, per node.
func (h *Handler) deployAccess(p *middleware.Principal, app, env string) deploy.Access {
	can := func(perm access.Permission) func(string) bool {
		return func(server string) bool {
			return p.Can(perm, access.Resource{App: app, Env: env, Server: server})
		}
	}
	return deploy.Access{Deploy: can(access.AppsDeploy), Host: can(access.AppsDeployHost), Unconfirmed: p.Unconfirmed, Pull: h.pullAccess(p, app, env),
		Database: func(d *database.ManagedDatabase) bool {
			return p.Can(access.DatabasesManage, databaseResource(d)) && p.Can(access.SecretsWrite, h.linkResource(app, env))
		}}
}

// pullAccess says which repositories of the built-in registry a principal
// may use in an environment; nil for all. app is "" outside one.
//
// A repository belongs to an app, so registry.pull counts on that app. It
// also counts on the environment being deployed for its own app's images,
// and on what already runs an image, so whoever holds a node can redeploy
// what is on it.
func (h *Handler) pullAccess(p *middleware.Principal, app, env string) func(repo string) bool {
	if p.CanGlobally(access.RegistryPull) {
		return nil
	}
	return func(repo string) bool {
		owner := registry.AppOf(repo)
		if p.Can(access.RegistryPull, access.Resource{App: owner}) ||
			app != "" && owner == app && p.Can(access.RegistryPull, access.Resource{App: app, Env: env}) {
			return true
		}
		envs, err := h.db.ListEnvironments()
		if err != nil {
			logger.Error(err, "Failed to list environments")
			return false
		}
		for i := range envs {
			if p.Can(access.RegistryPull, envResource(&envs[i])) && h.deployer.Runs(&envs[i], repo) {
				return true
			}
		}
		return false
	}
}

// ScaleEnvironment godoc
// @Summary Scale an environment's replicas
// @Description Redeploy the current deployment with replicas replicas, one per node, rolling one at a time. nodes pins them (the rest are scheduled). With dry_run=true, only lists where the replicas would go and which stop.
// @Tags apps
// @Accept json
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Param dry_run query bool false "Only schedule"
// @Success 200 {object} deploy.ScaleResult
// @Success 202 {object} deploy.ScaleResult
// @Router /apps/{app}/{env}/scale [post]
func (h *Handler) ScaleEnvironment(c *fiber.Ctx) error {
	env, err := h.environmentParam(c)
	if env == nil {
		return err
	}
	var body struct {
		Replicas int      `json:"replicas"`
		Nodes    []string `json:"nodes"`
	}
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	if body.Replicas < 1 || body.Replicas > manifest.MaxReplicas {
		return c.Status(400).JSON(fiber.Map{"error": fmt.Sprintf("replicas must be between 1 and %d", manifest.MaxReplicas)})
	}
	middleware.AuditDetail(c, "replicas", strconv.Itoa(body.Replicas))
	p := middleware.GetPrincipal(c)
	for _, n := range body.Nodes {
		r := access.Resource{App: env.App, Env: env.Name, Server: n}
		if !p.Can(access.AppsDeploy, r) {
			return forbidden(c, access.AppsDeploy, r)
		}
	}
	dryRun := c.QueryBool("dry_run")
	res, err := h.deployer.Scale(env, body.Replicas, body.Nodes, createdBy(c), h.deployAccess(p, env.App, env.Name), dryRun)
	if err != nil {
		return deployRefused(c, err)
	}
	if dryRun {
		return c.JSON(res)
	}
	return c.Status(202).JSON(res)
}

// DestroyEnvironment godoc
// @Summary Destroy an environment
// @Description Remove its containers and hostnames; purge=true also deletes volumes, except those an import adopted, which are listed in kept_volumes. Backups are kept unless delete_backups=true.
// @Tags apps
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Param purge query bool false "Also delete volumes"
// @Param delete_backups query bool false "Also delete its backups"
// @Param quarantined query bool false "Also when it's in quarantine, which is refused otherwise"
// @Success 200 {object} interface{}
// @Router /apps/{app}/{env} [delete]
func (h *Handler) DestroyEnvironment(c *fiber.Ctx) error {
	env, err := h.environmentParam(c)
	if env == nil {
		return err
	}
	active, err := h.db.HasActiveDeployment(env.ID)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if active {
		return c.Status(409).JSON(fiber.Map{"error": "a deployment is in progress"})
	}

	// Its replicas on other nodes go too
	replicas, err := h.db.ListReplicas(env.ID)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	for _, r := range replicas {
		res := access.Resource{App: env.App, Env: env.Name, Server: r.Server}
		if !middleware.GetPrincipal(c).Can(access.AppsDestroy, res) {
			return forbidden(c, access.AppsDestroy, res)
		}
	}

	purged, err := h.deployer.Destroy(env, c.QueryBool("purge", false), c.QueryBool("delete_backups", false), c.QueryBool("quarantined", false))
	if isQuarantined(err) {
		return c.Status(409).JSON(fiber.Map{"error": env.App + "/" + env.Name + " is in quarantine, and destroying it destroys what was kept to look at: ask for that with quarantined=true (--quarantined)"})
	}
	if err != nil {
		logger.Error(err, fmt.Sprintf("Failed to destroy %s/%s", env.App, env.Name))
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	logger.Info(fmt.Sprintf("Destroyed %s/%s", env.App, env.Name))
	return c.JSON(destroyResult(env, purged))
}

// destroyResult says what a destroy did, and which volumes a purge left
// because the environment adopted them from an import, with the command
// that removes them by hand.
func destroyResult(env *database.Environment, purged *deploy.Purged) fiber.Map {
	if purged == nil {
		purged = &deploy.Purged{Removed: []string{}, Kept: []string{}}
	}
	server := env.Server
	if server == "" {
		server = "its node"
	}
	message := fmt.Sprintf("%s/%s destroyed", env.App, env.Name)
	command := ""
	if len(purged.Kept) > 0 {
		command = "docker volume rm " + strings.Join(purged.Kept, " ")
		message += fmt.Sprintf(". Kept %d imported %s, which purging never deletes: %s. To delete them for good, run on %s: %s",
			len(purged.Kept), map[bool]string{true: "volume", false: "volumes"}[len(purged.Kept) == 1],
			strings.Join(purged.Kept, ", "), server, command)
	}
	result := fiber.Map{
		"message":         message,
		"server":          env.Server,
		"removed_volumes": purged.Removed,
		"kept_volumes":    purged.Kept,
	}
	if command != "" {
		result["remove_kept_command"] = command
	}
	return result
}

var secretKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ListSecrets godoc
// @Summary List secret names
// @Description Names only; values are never returned
// @Tags secrets
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name (use 'preview' for previews)"
// @Success 200 {array} database.SecretInfo
// @Router /apps/{app}/{env}/secrets [get]
func (h *Handler) ListSecrets(c *fiber.Ctx) error {
	list, err := h.db.ListSecrets(c.Params("app"), c.Params("env"))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(list)
}

// SetSecrets godoc
// @Summary Set secrets
// @Description Create or replace secret values; applied on the next deploy
// @Tags secrets
// @Accept json
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name (use 'preview' for previews)"
// @Success 200 {object} interface{}
// @Router /apps/{app}/{env}/secrets [put]
func (h *Handler) SetSecrets(c *fiber.Ctx) error {
	var body struct {
		Values map[string]string `json:"values"`
	}
	if err := c.BodyParser(&body); err != nil || len(body.Values) == 0 {
		return c.Status(400).JSON(fiber.Map{"error": "body must be {\"values\": {\"KEY\": \"value\"}}"})
	}

	names := make([]string, 0, len(body.Values))
	for key := range body.Values {
		names = append(names, key)
	}
	sort.Strings(names)
	middleware.AuditDetail(c, "keys", names)

	for key, value := range body.Values {
		if !secretKeyPattern.MatchString(key) {
			return c.Status(400).JSON(fiber.Map{"error": fmt.Sprintf("invalid secret name %q", key)})
		}
		encrypted, err := h.box.Encrypt(value)
		if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		if err := h.db.SetSecret(c.Params("app"), c.Params("env"), key, encrypted); errors.Is(err, database.ErrSecretManaged) {
			return c.Status(409).JSON(fiber.Map{"error": key + ": " + err.Error()})
		} else if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
	}
	return c.JSON(fiber.Map{"message": fmt.Sprintf("%d secret(s) saved, redeploy to apply", len(body.Values))})
}

// DeleteSecret godoc
// @Summary Delete a secret
// @Tags secrets
// @Produce json
// @Param app path string true "App name"
// @Param env path string true "Environment name"
// @Param key path string true "Secret name"
// @Success 200 {object} interface{}
// @Router /apps/{app}/{env}/secrets/{key} [delete]
func (h *Handler) DeleteSecret(c *fiber.Ctx) error {
	deleted, err := h.db.DeleteSecret(c.Params("app"), c.Params("env"), c.Params("key"))
	if errors.Is(err, database.ErrSecretManaged) {
		return c.Status(409).JSON(fiber.Map{"error": c.Params("key") + ": " + err.Error()})
	}
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if !deleted {
		return c.Status(404).JSON(fiber.Map{"error": "secret not found"})
	}
	return c.JSON(fiber.Map{"message": "secret deleted"})
}
