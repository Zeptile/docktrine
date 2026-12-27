package mcp

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/gofiber/fiber/v2"
	_ "github.com/mattn/go-sqlite3"
)

type fixture struct {
	url                              string
	viewer, deployer, shopOnly, root string
	// The last request a stand-in route served
	seen *seenRequest
}

type seenRequest struct {
	method, path, query, body, by string
}

// newFixture serves a real app on a random port: the real auth middleware
// and role checks, with stand-in handlers that record what reached them.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	f := &fixture{seen: &seenRequest{}}
	keyFor := func(name, role, scope string) string {
		u, _, err := db.CreateUser(name, "", []database.NewGrant{{Role: role, Scope: scope}}, nil, "test")
		if err != nil {
			t.Fatal(err)
		}
		k, err := db.CreateAPIKey(name+"-key", &u.ID)
		if err != nil {
			t.Fatal(err)
		}
		return k.Key
	}
	f.viewer = keyFor("vera", access.RoleViewer, "*")
	f.deployer = keyFor("dan", access.RoleDeployer, "*")
	f.shopOnly = keyFor("sam", access.RoleDeployer, "app:shop")
	k, err := db.CreateAPIKey("ownerless", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.root = k.Key

	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.All("/mcp", New(db, app, "test").Handler())
	api := app.Group("/api", middleware.Auth(db))
	record := func(c *fiber.Ctx) error {
		*f.seen = seenRequest{c.Method(), c.Path(), string(c.Request().URI().QueryString()),
			string(c.Body()), middleware.GetPrincipal(c).Name()}
		return c.JSON(fiber.Map{"ok": true, "app": c.Params("app")})
	}
	onPath := func(c *fiber.Ctx) (access.Resource, bool, error) {
		return access.Resource{App: c.Params("app"), Env: c.Params("env"), Server: c.Params("name")}, true, nil
	}
	canDeploy := middleware.NeedOn(access.AppsDeploy, onPath)
	api.Get("/apps", record)
	api.Get("/apps/:app/:env", record)
	api.Get("/apps/:app/:env/logs", func(c *fiber.Ctx) error { return c.SendString("line 1\nline 2\n") })
	api.Post("/apps/:app/:env/update", canDeploy, record)
	api.Delete("/apps/:app/:env", middleware.NeedOn(access.AppsDestroy, onPath), record)
	api.Put("/apps/:app/:env/secrets", middleware.NeedOn(access.SecretsWrite, onPath), record)
	api.Post("/nodes/:name/prune", middleware.NeedOn(access.ServersManage, onPath), record)
	api.Get("/users", middleware.Need(access.UsersManage), record)
	api.Get("/network/devices", record)
	api.Post("/network/devices", record)
	api.Post("/network/devices/:id/renew", record)
	api.Delete("/network/devices/:id", record)
	api.Get("/network/services", record)
	api.Get("/firewall/events", record)
	api.Get("/firewall/events/counts", record)
	api.Get("/firewall/suggestions", record)
	api.Post("/routes/:id/firewall/put-away", record)
	api.Delete("/routes/:id/firewall/put-away", record)
	api.Put("/routes/:id/rate-limits", middleware.Need(access.RoutesManage), record)
	api.Put("/routes/:id/firewall", middleware.Need(access.RoutesManage), record)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go app.Listener(ln)
	t.Cleanup(func() { app.Shutdown() })
	f.url = "http://" + ln.Addr().String() + "/mcp"
	return f
}

func (f *fixture) post(t *testing.T, headers map[string]string, body string) (*http.Response, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest("POST", f.url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	var out map[string]any
	json.Unmarshal(data, &out)
	return resp, out
}

func bearer(key string) map[string]string { return map[string]string{"Authorization": "Bearer " + key} }

// callTool returns the tool result's text and whether it is an error.
func (f *fixture) callTool(t *testing.T, key, name string, arguments map[string]any) (string, bool) {
	t.Helper()
	params, _ := json.Marshal(map[string]any{"name": name, "arguments": arguments})
	resp, out := f.post(t, bearer(key), `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":`+string(params)+`}`)
	if resp.StatusCode != 200 {
		t.Fatalf("%s: HTTP %d", name, resp.StatusCode)
	}
	result, ok := out["result"].(map[string]any)
	if !ok {
		t.Fatalf("%s: no result in %v", name, out)
	}
	text := result["content"].([]any)[0].(map[string]any)["text"].(string)
	return text, result["isError"] == true
}

func TestRefusesWithoutAValidKey(t *testing.T) {
	f := newFixture(t)
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`

	for name, headers := range map[string]map[string]string{
		"no credentials":   nil,
		"unknown key":      bearer("dkt_0000"),
		"basic auth":       {"Authorization": "Basic Zm9vOmJhcg=="},
		"empty bearer":     {"Authorization": "Bearer "},
		"session cookie":   {"Cookie": middleware.SessionCookie + "=anything"},
		"cookie, real key": {"Cookie": middleware.SessionCookie + "=" + f.root},
	} {
		resp, _ := f.post(t, headers, init)
		if resp.StatusCode != 401 {
			t.Errorf("%s: HTTP %d, want 401", name, resp.StatusCode)
		}
		if !strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Bearer") {
			t.Errorf("%s: no WWW-Authenticate challenge", name)
		}
	}

	if resp, _ := f.post(t, map[string]string{"X-API-Key": f.viewer}, init); resp.StatusCode != 200 {
		t.Errorf("X-API-Key: HTTP %d, want 200", resp.StatusCode)
	}
}

func TestRefusesForeignOrigins(t *testing.T) {
	f := newFixture(t)
	init := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	headers := bearer(f.root)
	headers["Origin"] = "https://evil.example"
	if resp, _ := f.post(t, headers, init); resp.StatusCode != 403 {
		t.Errorf("foreign origin: HTTP %d, want 403", resp.StatusCode)
	}
	headers["Origin"] = "http://" + strings.TrimSuffix(strings.TrimPrefix(f.url, "http://"), "/mcp")
	if resp, _ := f.post(t, headers, init); resp.StatusCode != 200 {
		t.Errorf("own origin: HTTP %d, want 200", resp.StatusCode)
	}
}

func TestProtocol(t *testing.T) {
	f := newFixture(t)
	h := bearer(f.viewer)

	_, out := f.post(t, h, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	result := out["result"].(map[string]any)
	if result["protocolVersion"] != "2025-06-18" {
		t.Errorf("negotiated %v", result["protocolVersion"])
	}
	_, out = f.post(t, h, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
	if v := out["result"].(map[string]any)["protocolVersion"]; v != protocolVersions[0] {
		t.Errorf("unknown version answered with %v", v)
	}

	if resp, _ := f.post(t, h, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); resp.StatusCode != 202 {
		t.Errorf("notification: HTTP %d, want 202", resp.StatusCode)
	}
	if _, out := f.post(t, h, `{"jsonrpc":"2.0","id":2,"method":"resources/list"}`); out["error"] == nil {
		t.Error("unknown method didn't fail")
	}
	if _, out := f.post(t, h, `[{"jsonrpc":"2.0","id":2,"method":"ping"}]`); out["error"] == nil {
		t.Error("batch didn't fail")
	}
	headers := bearer(f.viewer)
	headers["MCP-Protocol-Version"] = "1999-01-01"
	if resp, _ := f.post(t, headers, `{"jsonrpc":"2.0","id":2,"method":"ping"}`); resp.StatusCode != 400 {
		t.Errorf("bad protocol header: HTTP %d, want 400", resp.StatusCode)
	}

	resp, err := http.Get(f.url)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 405 {
		t.Errorf("GET: HTTP %d, want 405", resp.StatusCode)
	}
}

func TestToolListFollowsRole(t *testing.T) {
	f := newFixture(t)
	names := func(key string) map[string]bool {
		_, out := f.post(t, bearer(key), `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
		got := map[string]bool{}
		for _, tl := range out["result"].(map[string]any)["tools"].([]any) {
			got[tl.(map[string]any)["name"].(string)] = true
		}
		return got
	}

	viewer, deployer, admin := names(f.viewer), names(f.deployer), names(f.root)
	if !viewer["list_apps"] || viewer["deploy"] || viewer["prune_node"] {
		t.Errorf("viewer sees %v", viewer)
	}
	if !deployer["deploy"] || deployer["prune_node"] {
		t.Errorf("deployer sees %v", deployer)
	}
	if len(admin) != len(tools) {
		t.Errorf("admin sees %d of %d tools", len(admin), len(tools))
	}
}

func TestRolesAreEnforced(t *testing.T) {
	f := newFixture(t)

	if text, isErr := f.callTool(t, f.viewer, "update_environment", map[string]any{"app": "shop", "env": "prod"}); !isErr || !strings.Contains(text, "apps.deploy") {
		t.Errorf("viewer updating: %q", text)
	}
	if f.seen.path != "" {
		t.Errorf("viewer's call reached %s", f.seen.path)
	}

	text, isErr := f.callTool(t, f.deployer, "update_environment", map[string]any{"app": "shop", "env": "prod"})
	if isErr {
		t.Fatalf("deployer updating: %s", text)
	}
	if f.seen.method != "POST" || f.seen.path != "/api/apps/shop/prod/update" || f.seen.by != "dan (dan-key)" {
		t.Errorf("reached %+v", f.seen)
	}

	if text, isErr := f.callTool(t, f.deployer, "prune_node", map[string]any{"node": "local"}); !isErr || !strings.Contains(text, "servers.manage") {
		t.Errorf("deployer pruning: %q", text)
	}
	if _, isErr := f.callTool(t, f.root, "prune_node", map[string]any{"node": "local", "all": true}); isErr {
		t.Error("ownerless key can't prune")
	}
	if f.seen.query != "all=true" || f.seen.by != "ownerless" {
		t.Errorf("reached %+v", f.seen)
	}
	// "server" is the old name of the node argument and still works
	if _, isErr := f.callTool(t, f.root, "prune_node", map[string]any{"server": "local"}); isErr || f.seen.path != "/api/nodes/local/prune" {
		t.Errorf("old server argument: reached %+v", f.seen)
	}
}

// A key whose owner may deploy one app sees the deploy tools, but the REST
// API refuses them on other apps.
func TestScopedKeysAreEnforcedOnTheTarget(t *testing.T) {
	f := newFixture(t)
	if text, isErr := f.callTool(t, f.shopOnly, "update_environment", map[string]any{"app": "shop", "env": "prod"}); isErr {
		t.Fatalf("updating own app: %s", text)
	}
	f.seen.path = ""
	text, isErr := f.callTool(t, f.shopOnly, "update_environment", map[string]any{"app": "blog", "env": "prod"})
	if !isErr || !strings.Contains(text, "apps.deploy") || f.seen.path != "" {
		t.Errorf("updating another app: %q, reached %q", text, f.seen.path)
	}
}

func TestArgumentsCantReachOtherRoutes(t *testing.T) {
	f := newFixture(t)
	for _, app := range []string{"../../users", "..", ".", "shop/x", "shop%2F..%2Fusers", "shop?x=1", "shop#x", "", " shop"} {
		f.seen.path = ""
		text, isErr := f.callTool(t, f.root, "get_environment", map[string]any{"app": app, "env": "prod"})
		if !isErr || f.seen.path != "" {
			t.Errorf("app %q: reached %q (%s)", app, f.seen.path, text)
		}
	}
	if text, isErr := f.callTool(t, f.root, "get_environment", map[string]any{"app": 5, "env": "prod"}); !isErr {
		t.Errorf("number as app: %s", text)
	}
	if text, isErr := f.callTool(t, f.root, "get_deployment", map[string]any{"id": 1.5}); !isErr {
		t.Errorf("fractional id: %s", text)
	}
	if text, isErr := f.callTool(t, f.root, "destroy_environment", map[string]any{"app": "shop", "env": "prod", "confirm": "shop/prod", "purge_volumes": true}); !isErr || !strings.Contains(text, "purge_volumes") {
		t.Errorf("unknown argument: %s", text)
	}
}

func TestUnknownToolIsAProtocolError(t *testing.T) {
	f := newFixture(t)
	_, out := f.post(t, bearer(f.root), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_users"}}`)
	if out["error"] == nil {
		t.Errorf("got %v", out)
	}
}

func TestDestructiveToolsNeedConfirmation(t *testing.T) {
	f := newFixture(t)
	for _, confirm := range []any{nil, "", "shop/staging", "shop"} {
		args := map[string]any{"app": "shop", "env": "prod", "purge": true}
		if confirm != nil {
			args["confirm"] = confirm
		}
		if text, isErr := f.callTool(t, f.deployer, "destroy_environment", args); !isErr || f.seen.path != "" {
			t.Errorf("confirm %v: %s", confirm, text)
		}
	}
	text, isErr := f.callTool(t, f.deployer, "destroy_environment",
		map[string]any{"app": "shop", "env": "prod", "purge": true, "confirm": "shop/prod"})
	if isErr || f.seen.method != "DELETE" || f.seen.path != "/api/apps/shop/prod" || f.seen.query != "purge=true" {
		t.Errorf("confirmed destroy: %s, reached %+v", text, f.seen)
	}
}

func TestResults(t *testing.T) {
	f := newFixture(t)

	text, isErr := f.callTool(t, f.viewer, "get_logs", map[string]any{"app": "shop", "env": "prod", "tail": 50})
	if isErr || text != "line 1\nline 2\n" {
		t.Errorf("logs: %q", text)
	}

	text, isErr = f.callTool(t, f.deployer, "set_secrets", map[string]any{"app": "shop", "env": "prod", "values": map[string]any{"TOKEN": "s3cret"}})
	if isErr || f.seen.body != `{"values":{"TOKEN":"s3cret"}}` {
		t.Errorf("secrets: %s, reached %+v", text, f.seen)
	}
	if text, isErr := f.callTool(t, f.deployer, "set_secrets", map[string]any{"app": "shop", "env": "prod", "values": map[string]any{"N": 1}}); !isErr {
		t.Errorf("number as secret: %s", text)
	}

	// Errors from the REST API come back as tool errors, with their message
	if text, isErr := f.callTool(t, f.viewer, "list_containers", nil); !isErr || !strings.Contains(text, "404") {
		t.Errorf("missing route: %q", text)
	}
}

// The firewall's tools reach the events, the counts with by, and a
// route's firewall, which a viewer can't change.
func TestFirewallTools(t *testing.T) {
	f := newFixture(t)
	if text, isErr := f.callTool(t, f.viewer, "firewall_events", map[string]any{"route": 3, "action": "blocked", "since": "2026-12-18T10:00:00Z"}); isErr {
		t.Fatalf("events: %s", text)
	}
	if f.seen.path != "/api/firewall/events" || f.seen.query != "action=blocked&route=3&since=2026-12-18T10%3A00%3A00Z" {
		t.Errorf("events reached %+v", f.seen)
	}
	if text, isErr := f.callTool(t, f.viewer, "firewall_events", map[string]any{"by": "rule", "limit": 10}); isErr {
		t.Fatalf("counts: %s", text)
	}
	if f.seen.path != "/api/firewall/events/counts" || f.seen.query != "by=rule&limit=10" {
		t.Errorf("counts reached %+v", f.seen)
	}
	for want, in := range map[string]map[string]any{
		"route=3&since=2026-12-18T10%3A00%3A00Z": {"route": 3, "since": "2026-12-18T10:00:00Z"},
		"all=true&app=shop&env=prod":             {"app": "shop", "env": "prod", "all": true},
	} {
		if text, isErr := f.callTool(t, f.viewer, "suggest_firewall_exclusions", in); isErr || f.seen.method != "GET" ||
			f.seen.path != "/api/firewall/suggestions" || f.seen.query != want {
			t.Errorf("suggestions: %s, reached %+v", text, f.seen)
		}
	}
	for _, bad := range []map[string]any{{}, {"app": "shop"}, {"route": 3, "env": "prod"}, {"route": 3, "app": "shop", "env": "prod"}} {
		f.seen.path = ""
		if text, isErr := f.callTool(t, f.viewer, "suggest_firewall_exclusions", bad); !isErr || f.seen.path != "" {
			t.Errorf("%v: %q, reached %q", bad, text, f.seen.path)
		}
	}
	away := map[string]any{"id": 3, "rule": 911100, "path": "/a b", "reason": "a scanner"}
	if text, isErr := f.callTool(t, f.deployer, "put_away_firewall_suggestion", away); isErr || f.seen.method != "POST" ||
		f.seen.path != "/api/routes/3/firewall/put-away" || f.seen.body != `{"path":"/a b","reason":"a scanner","rule":911100}` {
		t.Errorf("put away: %s, reached %+v", text, f.seen)
	}
	away["undo"] = true
	if text, isErr := f.callTool(t, f.deployer, "put_away_firewall_suggestion", away); isErr || f.seen.method != "DELETE" ||
		f.seen.path != "/api/routes/3/firewall/put-away" || f.seen.query != "path=%2Fa+b&rule=911100" {
		t.Errorf("undo: %s, reached %+v", text, f.seen)
	}
	f.seen.path = ""
	if text, isErr := f.callTool(t, f.viewer, "set_route_firewall", map[string]any{"id": 3, "firewall": map[string]any{"mode": "block"}}); !isErr || !strings.Contains(text, "routes.manage") || f.seen.path != "" {
		t.Errorf("viewer setting: %q, reached %q", text, f.seen.path)
	}
	if text, isErr := f.callTool(t, f.root, "set_route_firewall", map[string]any{"id": 3, "firewall": map[string]any{"mode": "block"}, "dry_run": true}); isErr {
		t.Fatalf("setting: %s", text)
	}
	if f.seen.method != "PUT" || f.seen.path != "/api/routes/3/firewall" || f.seen.query != "dry_run=true" || f.seen.body != `{"mode":"block"}` {
		t.Errorf("setting reached %+v", f.seen)
	}
	if text, isErr := f.callTool(t, f.root, "set_route_firewall", map[string]any{"id": 3}); !isErr {
		t.Errorf("no firewall: %s", text)
	}

	f.seen.path = ""
	limits := map[string]any{"id": 3, "rate_limits": []any{map[string]any{"preset": "sign-in"}}, "dry_run": true}
	if text, isErr := f.callTool(t, f.viewer, "set_route_rate_limits", limits); !isErr || f.seen.path != "" {
		t.Errorf("viewer limiting: %q, reached %q", text, f.seen.path)
	}
	for _, bad := range []map[string]any{{"id": 3}, {"id": 3, "rate_limits": map[string]any{}}} {
		if text, isErr := f.callTool(t, f.root, "set_route_rate_limits", bad); !isErr || f.seen.path != "" {
			t.Errorf("%v: %q, reached %q", bad, text, f.seen.path)
		}
	}
	if text, isErr := f.callTool(t, f.root, "set_route_rate_limits", limits); isErr {
		t.Fatalf("limiting: %s", text)
	}
	if f.seen.method != "PUT" || f.seen.path != "/api/routes/3/rate-limits" || f.seen.query != "dry_run=true" || f.seen.body != `{"rate_limits":[{"preset":"sign-in"}]}` {
		t.Errorf("limiting reached %+v", f.seen)
	}
}

// Devices are everyone's own (the handlers check whose), so a viewer has
// the tools; removing one repeats its id.
func TestDeviceTools(t *testing.T) {
	f := newFixture(t)
	cases := []struct {
		tool string
		args map[string]any
		want seenRequest
	}{
		{"list_devices", map[string]any{"all": true}, seenRequest{method: "GET", path: "/api/network/devices", query: "all=true"}},
		{"add_device", map[string]any{"name": "laptop", "public_key": "k"}, seenRequest{method: "POST", path: "/api/network/devices", body: `{"name":"laptop","public_key":"k"}`}},
		{"renew_device", map[string]any{"id": 7}, seenRequest{method: "POST", path: "/api/network/devices/7/renew"}},
		{"remove_device", map[string]any{"id": 7, "confirm": "7"}, seenRequest{method: "DELETE", path: "/api/network/devices/7"}},
		{"list_private_services", nil, seenRequest{method: "GET", path: "/api/network/services"}},
	}
	for _, c := range cases {
		*f.seen = seenRequest{}
		text, isErr := f.callTool(t, f.viewer, c.tool, c.args)
		got := *f.seen
		got.by = ""
		if isErr || got != c.want {
			t.Errorf("%s: %s, reached %+v", c.tool, text, got)
		}
	}
	*f.seen = seenRequest{}
	if text, isErr := f.callTool(t, f.viewer, "remove_device", map[string]any{"id": 7, "confirm": "8"}); !isErr || f.seen.path != "" {
		t.Errorf("unconfirmed remove: %s", text)
	}
}
