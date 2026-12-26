package handlers

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/gofiber/fiber/v2"
)

// Resolvers for middleware.NeedOn: what a request touches.

func envResource(env *database.Environment) access.Resource {
	return access.Resource{Server: env.Server, App: env.App, Env: env.Name}
}

// EnvResource is the environment in the path (/:app/:env), on its server.
func (h *Handler) EnvResource(c *fiber.Ctx) (access.Resource, bool, error) {
	env, err := h.environmentParam(c)
	if env == nil {
		return access.Resource{}, false, err
	}
	c.Locals("environment", env)
	return envResource(env), true, nil
}

// ServerResource is the server in the path (/:name).
func (h *Handler) ServerResource(c *fiber.Ctx) (access.Resource, bool, error) {
	return access.Resource{Server: c.Params("name")}, true, nil
}

// QueryServerResource is the server in ?server=, or the default server.
func (h *Handler) QueryServerResource(c *fiber.Ctx) (access.Resource, bool, error) {
	server, err := h.db.ResolveServer(c.Query("server"))
	if err != nil {
		return access.Resource{}, false, c.Status(404).JSON(fiber.Map{"error": err.Error()})
	}
	return access.Resource{Server: server.Name}, true, nil
}

// ContainerResource is the container in the path (/:id) on ?server=, with
// the app and environment it belongs to (see containerOwner).
func (h *Handler) ContainerResource(c *fiber.Ctx) (access.Resource, bool, error) {
	server, err := h.db.ResolveServer(c.Query("server"))
	if err != nil {
		return access.Resource{}, false, c.Status(404).JSON(fiber.Map{"error": err.Error()})
	}
	r := access.Resource{Server: server.Name}
	if id, labels, err := h.docker.ContainerLabels(c.Params("id"), server.Name); err == nil {
		r = containerOwner(server.Name, id, labels, h.adoptedOn(server.Name))
		c.Locals("container_labels", labels)
		c.Locals("container_owner", r)
	}
	return r, true, nil
}

// adoptedOn lists the environments on a server that took over containers
// as they ran (a Portainer import). Errors read as none: the container then
// belongs only to its server, which grants less, never more.
func (h *Handler) adoptedOn(server string) []database.Environment {
	envs, err := h.db.ListEnvironments()
	if err != nil {
		logger.Error(err, "Failed to list environments for container access")
		return nil
	}
	adopted := []database.Environment{}
	for _, e := range envs {
		if e.Server == server && e.Adoption != nil {
			adopted = append(adopted, e)
		}
	}
	return adopted
}

// containerOwner is the resource a container is: its server, and the app
// and environment it belongs to. A container a Docktrine deploy created
// says so in its labels. One an environment took over as it ran carries no
// Docktrine labels until a deploy replaces it; it belongs to the
// environment by its ID, or for a compose stack by its project, the same
// way the deployer finds it (deploy.workload.adoptedContainer).
func containerOwner(server, id string, labels map[string]string, adopted []database.Environment) access.Resource {
	r := access.Resource{Server: server}
	if app := labels[deploy.LabelApp]; app != "" {
		r.App, r.Env = app, labels[deploy.LabelEnv]
		return r
	}
	if labels[deploy.LabelDeployment] != "" || labels[deploy.LabelRole] != "" {
		return r
	}
	project := labels["com.docker.compose.project"]
	for _, e := range adopted {
		a := e.Adoption
		if a == nil || e.Server != server {
			continue
		}
		if slices.Contains(a.Containers, id) || (a.Kind == "compose" && project != "" && project == a.Project) {
			r.App, r.Env = e.App, e.Name
			return r
		}
	}
	return r
}

func labelMap(labels any) map[string]string {
	m, _ := labels.(map[string]string)
	return m
}

// canSeeServer: servers.view on it, or able to deploy there (the launch
// form lists the servers an app can go to).
func canSeeServer(p *middleware.Principal, server string) bool {
	return p.Can(access.ServersView, access.Resource{Server: server}) || p.Access.CanDeployTo(server)
}

// ServerVisible guards reading one server.
func (h *Handler) ServerVisible(c *fiber.Ctx) error {
	if !canSeeServer(middleware.GetPrincipal(c), c.Params("name")) {
		c.Locals("audit_permission", string(access.ServersView))
		return c.Status(403).JSON(fiber.Map{
			"error":      fmt.Sprintf("You need the %q permission on node %s", access.ServersView, c.Params("name")),
			"permission": access.ServersView,
		})
	}
	return c.Next()
}

func forbidden(c *fiber.Ctx, perm access.Permission, r access.Resource) error {
	c.Locals("audit_permission", string(perm))
	msg := fmt.Sprintf("You need the %q permission", perm)
	if where := middleware.Describe(r); where != "" {
		msg += " on " + where
	}
	return c.Status(403).JSON(fiber.Map{"error": msg, "permission": perm})
}

// AppPathResource is /:app/:env whether or not it is deployed yet: secrets
// can be set before the first deploy.
func (h *Handler) AppPathResource(c *fiber.Ctx) (access.Resource, bool, error) {
	r := access.Resource{App: c.Params("app"), Env: c.Params("env")}
	if env, err := h.db.GetEnvironment(r.App, r.Env); err == nil && env != nil {
		r.Server = env.Server
	}
	return r, true, nil
}

// hostAccessOn says whether the principal may deploy env with host access.
func hostAccessOn(c *fiber.Ctx, env *database.Environment) bool {
	return middleware.GetPrincipal(c).Can(access.AppsDeployHost, envResource(env))
}

// deployRefused answers a deploy that didn't start: 403 when it needs host
// access the principal lacks or has to confirm first, 400 otherwise.
func deployRefused(c *fiber.Ctx, err error) error {
	if isQuarantined(err) {
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	}
	if errors.Is(err, deploy.ErrUnconfirmed) {
		return middleware.AskConfirm(c, strings.TrimPrefix(err.Error(), deploy.ErrUnconfirmed.Error()+": "))
	}
	if errors.Is(err, deploy.ErrHostAccess) {
		c.Locals("audit_permission", string(access.AppsDeployHost))
		return c.Status(403).JSON(fiber.Map{"error": err.Error(), "permission": access.AppsDeployHost})
	}
	if errors.Is(err, deploy.ErrImageAccess) {
		c.Locals("audit_permission", string(access.RegistryPull))
		return c.Status(403).JSON(fiber.Map{"error": err.Error(), "permission": access.RegistryPull})
	}
	return c.Status(400).JSON(fiber.Map{"error": err.Error()})
}
