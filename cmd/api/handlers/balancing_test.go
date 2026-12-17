package handlers

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/gofiber/fiber/v2"
	_ "github.com/mattn/go-sqlite3"
)

// Who may read and change an app route's balancing.
func TestRouteBalancingAccess(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	spec := &manifest.Spec{App: "shop", Environment: "prod", Node: "n1", Nodes: []string{"n1", "n2"}, Replicas: 2,
		Image: "shop:1", Port: 8080, Healthcheck: "/healthz", Hostnames: []string{"shop.example.com"}}
	env, _ := db.UpsertEnvironment(spec)
	dep, _ := db.CreateDeployment(env, spec, "test")
	db.SetDeploymentStatus(dep.ID, database.DeploymentSucceeded, "")
	db.SetDeployedFile(env.ID, dep.ID)
	r := lb.GeneratedRoute("shop", "prod", env.ID, spec.Hostnames, "10.0.0.1:8081")
	if _, err := db.ReplaceLBEnvironmentRoutes(env.ID, []lb.Route{*r}); err != nil {
		t.Fatal(err)
	}
	h := &Handler{db: db, deployer: deploy.New(db, nil, deploy.Config{})}
	who := map[string]*middleware.Principal{
		"viewer": principal(access.RoleViewer), "deployer": scoped("shop"), "other": scoped("blog"),
	}
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error { c.Locals("principal", who[c.Get("X-Who")]); return c.Next() })
	app.Get("/routes/:id/balancing", h.GetRouteBalancing)
	app.Patch("/routes/:id/balancing", h.SetRouteBalancing)
	call := func(method, as string) (int, string) {
		req := httptest.NewRequest(method, "/routes/1/balancing?dry_run=true", strings.NewReader(`{"sticky": "cookie"}`))
		req.Header.Set("X-Who", as)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}
	for _, c := range []struct {
		method, as string
		want       int
	}{
		{"GET", "viewer", 200}, {"PATCH", "viewer", 403},
		{"GET", "deployer", 200}, {"PATCH", "deployer", 200},
		{"GET", "other", 404}, {"PATCH", "other", 404},
	} {
		if code, body := call(c.method, c.as); code != c.want {
			t.Errorf("%s as %s: %d %s, want %d", c.method, c.as, code, body, c.want)
		}
	}
}
