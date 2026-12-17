package handlers

import (
	"net/http/httptest"
	"testing"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/gofiber/fiber/v2"
)

func principal(role string) *middleware.Principal {
	return &middleware.Principal{
		User:   &database.User{Username: role},
		Access: &access.Set{Grants: []access.Grant{{Scope: access.Global, Role: role, Permissions: access.BuiltinPermissions(role)}}},
	}
}

// scoped is a deployer on one app only.
func scoped(app string) *middleware.Principal {
	return &middleware.Principal{
		User: &database.User{Username: "scoped"},
		Access: &access.Set{Grants: []access.Grant{{
			Scope: access.Scope{Kind: "app", App: app}, Role: access.RoleDeployer,
			Permissions: access.BuiltinPermissions(access.RoleDeployer),
		}}},
	}
}

func TestCanOpenShell(t *testing.T) {
	shop := access.Resource{Server: "local", App: "shop", Env: "prod"}
	node := access.Resource{Server: "local"}
	socket := []string{"it mounts the node's /var/run/docker.sock"}
	cases := []struct {
		p    *middleware.Principal
		r    access.Resource
		host []string
		ok   bool
	}{
		{principal(access.RoleViewer), shop, nil, false},
		{principal(access.RoleDeployer), shop, nil, true},
		{principal(access.RoleAdmin), shop, nil, true},
		// Scoped to an app: its containers, not others
		{scoped("shop"), shop, nil, true},
		{scoped("blog"), shop, nil, false},
		{scoped("shop"), node, nil, false},
		// A container that reaches the node takes host access too
		{principal(access.RoleDeployer), shop, socket, false},
		{scoped("shop"), shop, socket, false},
		{principal(access.RoleAdmin), shop, socket, true},
		{nil, shop, nil, false},
	}
	for _, c := range cases {
		name := "nobody"
		if c.p != nil {
			name = c.p.Name() + "/" + c.p.Access.Summary()
		}
		if err := canOpenShell(c.p, c.r, c.host); (err == nil) != c.ok {
			t.Errorf("%s opening a shell in %+v (%v): %v, want ok %v", name, c.r, c.host, err, c.ok)
		}
	}
}

// The gate in front of the shell sockets, wired as in main.go: the permission
// first, then the handshake and origin checks.
func TestShellGate(t *testing.T) {
	h := &Handler{}
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("principal", principal(c.Get("X-Test-Role")))
		return c.Next()
	})
	ok := func(c *fiber.Ctx) error { return c.SendString("upgraded") }
	onLocal := func(c *fiber.Ctx) (access.Resource, bool, error) {
		return access.Resource{Server: "local"}, true, nil
	}
	app.Get("/containers/:id/shell", middleware.NeedOn(access.ContainersShell, onLocal), h.ShellUpgrade, ok)

	cases := []struct {
		path, role, origin string
		upgrade            bool
		want               int
	}{
		{"/containers/abc/shell", access.RoleViewer, "http://docktrine.test", true, 403},
		{"/containers/abc/shell", access.RoleDeployer, "http://docktrine.test", true, 200},
		{"/containers/abc/shell", access.RoleDeployer, "http://evil.test", true, 403},
		{"/containers/abc/shell", access.RoleDeployer, "http://docktrine.test", false, 426},
	}
	for _, c := range cases {
		req := httptest.NewRequest("GET", c.path, nil)
		req.Host = "docktrine.test"
		req.Header.Set("X-Test-Role", c.role)
		req.Header.Set("Origin", c.origin)
		if c.upgrade {
			req.Header.Set("Connection", "Upgrade")
			req.Header.Set("Upgrade", "websocket")
			req.Header.Set("Sec-WebSocket-Version", "13")
			req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != c.want {
			t.Errorf("%s as %s from %s (upgrade %v): status %d, want %d",
				c.path, c.role, c.origin, c.upgrade, resp.StatusCode, c.want)
		}
	}
}
