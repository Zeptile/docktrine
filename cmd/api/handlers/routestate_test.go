package handlers

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/gofiber/fiber/v2"
	_ "github.com/mattn/go-sqlite3"
)

// The sparklines show each caller only the routes they may see.
func TestRoutesTrafficVisibility(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	spec := &manifest.Spec{App: "shop", Environment: "prod", Node: "n1", Image: "shop:1", Port: 8080, Hostnames: []string{"shop.example.com"}}
	env, _ := db.UpsertEnvironment(spec)
	app := lb.GeneratedRoute("shop", "prod", env.ID, spec.Hostnames, "10.0.0.1:8081")
	if _, err := db.ReplaceLBEnvironmentRoutes(env.ID, []lb.Route{*app}); err != nil {
		t.Fatal(err)
	}
	routes, _ := db.ListLBRoutes()
	appID := routes[0].ID
	custom := &lb.Route{Name: "nas", Kind: lb.KindHTTP, Hostnames: []string{"nas.example.com"},
		Backends: []lb.Backend{{Address: "192.168.1.2:5000"}}, TLS: lb.TLSAuto, Source: lb.SourceCustom, Enabled: true}
	if err := db.SaveLBRoute(custom); err != nil {
		t.Fatal(err)
	}
	if err := db.AddRouteTraffic(time.Now(), map[int64]lb.Traffic{appID: {Requests: 4, Err5xx: 1}, custom.ID: {Requests: 2}, database.AllRoutes: {Requests: 6}}); err != nil {
		t.Fatal(err)
	}
	h := &Handler{db: db}
	who := map[string]*middleware.Principal{"admin": principal(access.RoleAdmin), "deployer": scoped("shop"), "other": scoped("blog")}
	f := fiber.New()
	f.Use(func(c *fiber.Ctx) error { c.Locals("principal", who[c.Get("X-Who")]); return c.Next() })
	f.Get("/routes/traffic", h.RoutesTraffic)
	for as, want := range map[string]int{"admin": 2, "deployer": 1, "other": 0} {
		req := httptest.NewRequest("GET", "/routes/traffic", nil)
		req.Header.Set("X-Who", as)
		res, err := f.Test(req)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("%s: %v %v", as, res.StatusCode, err)
		}
		var out RouteSparklines
		json.NewDecoder(res.Body).Decode(&out)
		if len(out.Routes) != want {
			t.Errorf("%s sees %d routes, want %d", as, len(out.Routes), want)
		}
		for _, r := range out.Routes {
			last := r.Counts[len(r.Counts)-1]
			if len(r.Counts) != 24 || last == nil || (r.ID == appID && (*last != 4 || *r.Errors5xx[23] != 1)) {
				t.Errorf("%s: route %d: %d steps, last %v", as, r.ID, len(r.Counts), last)
			}
		}
	}
}
