package handlers

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/gofiber/fiber/v2"
	_ "github.com/mattn/go-sqlite3"
)

// Backups through POST and PUT /routes: dry run, saved order, refusals, and
// the permission a backend on the WireGuard network needs.
func TestSaveRouteBackups(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.CreateNetwork(&wgnet.Network{CIDR: "10.88.0.0/24", Endpoint: "wg.example.com", ListenPort: 51820}, []byte("key")); err != nil {
		t.Fatal(err)
	}
	h := &Handler{db: db, deployer: deploy.New(db, nil, deploy.Config{})}
	routesOnly := &middleware.Principal{User: &database.User{Username: "routes"}, Access: &access.Set{Grants: []access.Grant{{
		Scope: access.Global, Role: "routes", Permissions: []access.Permission{access.RoutesManage}}}}}
	who := map[string]*middleware.Principal{"admin": principal(access.RoleAdmin), "routes": routesOnly}
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error { c.Locals("principal", who[c.Get("X-Who")]); return c.Next() })
	app.Post("/routes", h.SaveRoute)
	app.Put("/routes/:id", h.SaveRoute)
	call := func(method, path, as, backends string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(`{"name": "nas", "hostnames": ["nas.example.com"], "backends": `+backends+`}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Who", as)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}
	const good = `[{"address": "192.0.2.9:80", "backup": true}, {"address": "192.0.2.1:80"}]`

	code, body := call("POST", "/routes?dry_run=true", "routes", good)
	var plan deploy.RoutePlan
	if err := json.Unmarshal([]byte(body), &plan); err != nil || code != 200 || !plan.DryRun ||
		!plan.Route.Backends[0].Backup || plan.Route.Backends[1].Backup || !strings.Contains(plan.Warning, "without health checks") {
		t.Fatalf("dry run: %d %s", code, body)
	}
	if routes, _ := db.ListLBRoutes(); len(routes) != 0 {
		t.Fatalf("a dry run saved %+v", routes)
	}
	if code, body := call("POST", "/routes", "routes", good); code != 200 {
		t.Fatalf("create: %d %s", code, body)
	}
	routes, _ := db.ListLBRoutes()
	if len(routes) != 1 || routes[0].Backends[0] != (lb.Backend{Address: "192.0.2.9:80", Backup: true}) {
		t.Fatalf("saved %+v", routes)
	}

	for _, c := range []struct {
		as, backends string
		code         int
		want         string
	}{
		{"routes", `[{"address": "192.0.2.1:80", "backup": true}]`, 400, "at least one must be a main"},
		{"routes", `[{"address": "192.0.2.1:80"}, {"address": "10.88.0.16:80", "backup": true}]`, 403, "network.route"},
		{"admin", `[{"address": "192.0.2.1:80"}, {"address": "10.88.0.16:80", "backup": true}]`, 200, `"backup":true`},
	} {
		if code, body := call("PUT", "/routes/1?dry_run=true", c.as, c.backends); code != c.code || !strings.Contains(body, c.want) {
			t.Errorf("%s %s: %d %s, want %d %q", c.as, c.backends, code, body, c.code, c.want)
		}
	}
}
