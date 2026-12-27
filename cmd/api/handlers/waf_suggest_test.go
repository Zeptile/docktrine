package handlers

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/gofiber/fiber/v2"
)

// Whoever sees a route's events gets its suggestions, and nobody else.
func TestSuggestExclusions(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	spec := &manifest.Spec{App: "shop", Environment: "prod", Node: "n1", Image: "shop:1", Port: 8080, Hostnames: []string{"api.example.com"}}
	env, _ := db.UpsertEnvironment(spec)
	app := lb.GeneratedRoute("shop", "prod", env.ID, spec.Hostnames, "10.0.0.1:8081")
	app.Firewall = &lb.Firewall{Mode: lb.FirewallBlock, Exclusions: []lb.FirewallExclusion{{Rule: 942100, Path: "/search"}}}
	tcp := lb.GeneratedL4Route("shop", "prod", env.ID, lb.KindTCP, 5432, "10.0.0.1:5432", "", nil, lb.Options{})
	if _, err := db.ReplaceLBEnvironmentRoutes(env.ID, []lb.Route{tcp, *app}); err != nil {
		t.Fatal(err)
	}
	custom := &lb.Route{Name: "nas", Kind: lb.KindHTTP, Hostnames: []string{"nas.example.com"},
		Backends: []lb.Backend{{Address: "192.168.1.2:5000"}}, TLS: lb.TLSAuto, Source: lb.SourceCustom, Enabled: true}
	if err := db.SaveLBRoute(custom); err != nil {
		t.Fatal(err)
	}
	routes, _ := db.ListLBRoutes()
	var appID, tcpID int64
	for _, r := range routes {
		switch {
		case r.Kind == lb.KindTCP:
			tcpID = r.ID
		case r.EnvironmentID != nil:
			appID = r.ID
		}
	}

	now := time.Now().UTC()
	seq := uint64(0)
	var events []lb.WAFEvent
	add := func(route int64, client string, rule int, path string, ago time.Duration, use int) {
		seq++
		status, credentials := 0, true
		e := lb.WAFEvent{Seq: seq, Time: now.Add(-ago), RequestID: fmt.Sprint(seq), Route: fmt.Sprint(route), Client: client,
			Method: "PATCH", Path: path, RuleID: rule, Message: "rule", Value: "s3cret", Blocked: true, WouldBlock: true}
		if use >= 0 {
			e.Status, e.ClientOK, e.Credentials = &status, &use, &credentials
		}
		events = append(events, e)
	}
	for i := range 3 {
		client := fmt.Sprintf("203.0.113.%d", i+1)
		add(appID, client, 911100, "/api/profile", time.Hour, 5)
		add(appID, client, 942100, "/search", time.Hour, 5)
		add(appID, client, 911100, "/old", 9*24*time.Hour, 5)
		add(custom.ID, client, 911100, "/files", time.Hour, 5)
	}
	add(appID, "198.51.100.1", 930130, "/.env", time.Hour, 0)
	add(appID, "198.51.100.2", 0, "/import", time.Hour, 0)
	add(appID, "198.51.100.3", 942100, "/x", time.Hour, -1)
	add(appID, "198.51.100.4", lb.RuleRateLimit, "/login", time.Hour, -1)
	if _, err := db.AddWAFEvents("gateway", database.WAFEventCursor{Started: now, Seq: seq}, events,
		map[int64]int64{appID: env.ID}); err != nil {
		t.Fatal(err)
	}

	h := &Handler{db: db}
	who := map[string]*middleware.Principal{"admin": principal(access.RoleAdmin), "deployer": scoped("shop"), "other": scoped("blog")}
	f := fiber.New()
	f.Use(func(c *fiber.Ctx) error { c.Locals("principal", who[c.Get("X-Who")]); return c.Next() })
	f.Get("/firewall/suggestions", h.SuggestExclusions)
	get := func(as, query string, want int) (WAFSuggestions, string) {
		t.Helper()
		req := httptest.NewRequest("GET", "/firewall/suggestions?"+query, nil)
		req.Header.Set("X-Who", as)
		res, err := f.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d %s", as, query, res.StatusCode, body)
		}
		var out WAFSuggestions
		json.Unmarshal(body, &out)
		return out, string(body)
	}

	byRoute := fmt.Sprintf("route=%d", appID)
	for _, q := range []string{byRoute, "app=shop&env=prod"} {
		out, body := get("deployer", q, 200)
		if out.RouteID != appID || out.App != "shop" || out.Env != "prod" || out.Mode != "block" || out.Likely != 1 || out.Unclear != 0 ||
			out.LeftAlone != 4 || out.Unknown != 1 || out.OverLimit != 1 || out.Events != 10 || out.Cut || len(out.Exclusions) != 1 {
			t.Fatalf("%s: %s", q, body)
		}
		if len(out.Suggestions) != 1 || *out.Suggestions[0].Exclusion != (lb.FirewallExclusion{Rule: 911100, Path: "/api/profile"}) {
			t.Fatalf("%s: %s", q, body)
		}
		if strings.Contains(body, "s3cret") || strings.Contains(body, "null") && !strings.Contains(body, `"exclusion":null`) {
			t.Errorf("%s: %s", q, body)
		}
	}
	if out, body := get("admin", byRoute+"&all=true", 200); len(out.Suggestions) != 5 || strings.Contains(body, "s3cret") {
		t.Errorf("all: %s", body)
	}
	since := "&since=" + now.Add(-10*24*time.Hour).Format(time.RFC3339)
	if out, body := get("admin", byRoute+since, 200); out.Likely != 2 {
		t.Errorf("10 days: %s", body)
	}
	if out, body := get("admin", fmt.Sprintf("route=%d", custom.ID), 200); out.App != "" || out.Likely != 1 || out.Mode != "detect" {
		t.Errorf("custom: %s", body)
	}

	// An app launched from the UI has no docktrine.yaml: its running
	// deployment says so, and the next one from a file doesn't
	for _, origin := range []string{"", manifest.OriginUI, ""} {
		if origin != "" || env.CurrentDeploymentID != nil {
			deployed := *spec
			deployed.Origin = origin
			d, err := db.CreateDeployment(env, &deployed, "test")
			if err != nil {
				t.Fatal(err)
			}
			if err := db.SetCurrentDeployment(env.ID, d.ID); err != nil {
				t.Fatal(err)
			}
			env, _ = db.GetEnvironment("shop", "prod")
		}
		if out, body := get("deployer", byRoute, 200); out.Origin != origin || strings.Contains(body, `"origin"`) != (origin != "") {
			t.Errorf("origin %q: %s", origin, body)
		}
	}
	if _, body := get("admin", fmt.Sprintf("route=%d", custom.ID), 200); strings.Contains(body, `"origin"`) {
		t.Errorf("custom: %s", body)
	}

	for _, c := range []struct {
		as, query string
		want      int
	}{
		{"other", byRoute, 404},
		{"other", "app=shop&env=prod", 404},
		{"deployer", fmt.Sprintf("route=%d", custom.ID), 404},
		{"admin", "route=999", 404},
		{"admin", "app=shop&env=nope", 404},
		{"admin", fmt.Sprintf("route=%d", tcpID), 400},
		{"admin", "", 400},
		{"admin", "app=shop", 400},
		{"admin", byRoute + "&app=shop&env=prod", 400},
		{"admin", byRoute + "&since=yesterday", 400},
	} {
		get(c.as, c.query, c.want)
	}
}
