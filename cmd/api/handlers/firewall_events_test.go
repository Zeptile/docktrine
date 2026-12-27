package handlers

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/gofiber/fiber/v2"
)

// Each caller sees the events of the routes they may see, filtered and
// counted, linked to the route and the environment's logs around them.
func TestWAFEventsAPI(t *testing.T) {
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
	at := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	var events []lb.WAFEvent
	for i, e := range []struct {
		route   int64
		rule    int
		client  string
		blocked bool
	}{{appID, 942100, "203.0.113.1", false}, {appID, 942100, "203.0.113.1", true}, {appID, 930120, "203.0.113.2", false},
		{custom.ID, 942100, "203.0.113.1", false}} {
		events = append(events, lb.WAFEvent{Seq: uint64(i + 1), Time: at.Add(time.Duration(i) * time.Minute),
			RequestID: strconv.Itoa(i), Route: strconv.FormatInt(e.route, 10), Client: e.client, RuleID: e.rule,
			Message: "rule", Blocked: e.blocked})
	}
	// The oldest has the evidence; the others are an older gateway's
	status, ok, yes := 0, 12, true
	events[0].Status, events[0].ClientOK, events[0].Credentials = &status, &ok, &yes
	if _, err := db.AddWAFEvents("gateway", database.WAFEventCursor{Started: at, Seq: 4}, events,
		map[int64]int64{appID: env.ID}); err != nil {
		t.Fatal(err)
	}

	h := &Handler{db: db}
	who := map[string]*middleware.Principal{"admin": principal(access.RoleAdmin), "deployer": scoped("shop"), "other": scoped("blog")}
	f := fiber.New()
	f.Use(func(c *fiber.Ctx) error { c.Locals("principal", who[c.Get("X-Who")]); return c.Next() })
	f.Get("/firewall/events", h.ListWAFEvents)
	f.Get("/firewall/events/counts", h.CountWAFEvents)
	get := func(as, path string, want int, out any) {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("X-Who", as)
		res, err := f.Test(req)
		if err != nil || res.StatusCode != want {
			t.Fatalf("%s %s: %v %v", as, path, res.StatusCode, err)
		}
		if out != nil {
			json.NewDecoder(res.Body).Decode(out)
		}
	}
	list := func(as, query string) WAFEventList {
		t.Helper()
		var out WAFEventList
		get(as, "/firewall/events?"+query, 200, &out)
		return out
	}

	for as, want := range map[string]int{"admin": 4, "deployer": 3, "other": 0} {
		if got := list(as, "").Events; len(got) != want {
			t.Errorf("%s sees %d events, want %d", as, len(got), want)
		}
	}
	all := list("admin", "")
	newest, oldest := all.Events[0], all.Events[3]
	if newest.RouteName != "nas" || newest.Links.Route != "/api/routes/"+strconv.FormatInt(custom.ID, 10) || newest.Links.Logs != "" {
		t.Fatalf("custom route's event: %+v", newest)
	}
	if oldest.Status == nil || *oldest.Status != 0 || oldest.ClientOK == nil || *oldest.ClientOK != 12 || oldest.Credentials == nil || !*oldest.Credentials {
		t.Fatalf("evidence: %+v", oldest)
	}
	var raw struct{ Events []map[string]any }
	get("admin", "/firewall/events", 200, &raw)
	for _, k := range []string{"status", "client_ok", "credentials"} {
		if v, there := raw.Events[0][k]; !there || v != nil {
			t.Errorf("unknown %s is %v, want null", k, v)
		}
	}
	logs, _ := url.Parse(oldest.Links.Logs)
	if oldest.App != "shop" || oldest.Env != "prod" || logs.Path != "/api/apps/shop/prod/logs" ||
		logs.Query().Get("since") != "2026-12-18T09:59:00Z" || logs.Query().Get("until") != "2026-12-18T10:01:00Z" {
		t.Fatalf("app route's event: %+v", oldest)
	}
	for query, want := range map[string]int{
		"route=" + strconv.FormatInt(appID, 10): 3,
		"app=shop&env=prod":                     3,
		"app=shop&env=nope":                     0,
		"rule=942100":                           3,
		"client=203.0.113.2":                    1,
		"action=blocked":                        1,
		"action=logged":                         3,
		"since=2026-12-18T10:01:00Z":            3,
		"until=2026-12-18T10:01:00Z":            1,
	} {
		if got := list("admin", query).Events; len(got) != want {
			t.Errorf("%s: %d events, want %d", query, len(got), want)
		}
	}
	page := list("admin", "limit=3")
	if len(page.Events) != 3 || page.Before == nil {
		t.Fatalf("page: %+v", page)
	}
	if rest := list("admin", "limit=3&before="+strconv.FormatInt(*page.Before, 10)); len(rest.Events) != 1 || rest.Before != nil {
		t.Fatalf("rest: %+v", rest)
	}
	for _, q := range []string{"action=maybe", "since=yesterday", "rule=x", "app=shop", "limit=0"} {
		get("admin", "/firewall/events?"+q, 400, nil)
	}

	var counts WAFEventCounts
	get("deployer", "/firewall/events/counts?by=rule", 200, &counts)
	if len(counts.Groups) != 2 || counts.Groups[0].Key != "942100" || counts.Groups[0].Events != 2 || counts.Groups[0].Blocked != 1 {
		t.Fatalf("by rule: %+v", counts)
	}
	get("admin", "/firewall/events/counts?by=route", 200, &counts)
	if len(counts.Groups) != 2 || counts.Groups[0].App != "shop" || counts.Groups[1].RouteName != "nas" {
		t.Fatalf("by route: %+v", counts)
	}
	get("admin", "/firewall/events/counts?by=client&rule=942100", 200, &counts)
	if len(counts.Groups) != 1 || counts.Groups[0].Key != "203.0.113.1" || counts.Groups[0].Events != 3 {
		t.Fatalf("by client: %+v", counts)
	}
	get("admin", "/firewall/events/counts?by=host", 400, nil)
}
