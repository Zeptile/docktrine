package handlers

import (
	"fmt"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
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

// ContainerResource is the container in the path (/:id) on ?server=. A
// container Docktrine deployed carries its app and environment in labels,
// so grants on the app reach it.
func (h *Handler) ContainerResource(c *fiber.Ctx) (access.Resource, bool, error) {
	server, err := h.db.ResolveServer(c.Query("server"))
	if err != nil {
		return access.Resource{}, false, c.Status(404).JSON(fiber.Map{"error": err.Error()})
	}
	r := access.Resource{Server: server.Name}
	if labels, err := h.docker.ContainerLabels(c.Params("id"), server.Name); err == nil {
		r.App, r.Env = labels[deploy.LabelApp], labels[deploy.LabelEnv]
		if r.App == "" {
			r.Env = ""
		}
	}
	return r, true, nil
}

func containerResource(server string, labels any) access.Resource {
	r := access.Resource{Server: server}
	if m, ok := labels.(map[string]string); ok {
		r.App, r.Env = m[deploy.LabelApp], m[deploy.LabelEnv]
		if r.App == "" {
			r.Env = ""
		}
	}
	return r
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
			"error":      fmt.Sprintf("You need the %q permission on server %s", access.ServersView, c.Params("name")),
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
