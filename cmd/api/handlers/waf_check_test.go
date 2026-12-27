package handlers

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/requests"
	"github.com/gofiber/fiber/v2"
)

func TestJudgeCheck(t *testing.T) {
	event := func(rule int, path, variable string) lb.WAFEvent {
		return lb.WAFEvent{RuleID: rule, Message: "rule", Path: path, Variable: variable, WouldBlock: true}
	}
	result := func(status int, events ...lb.WAFEvent) lb.WAFCheckResult {
		r := lb.WAFCheckResult{Checked: true}
		r.Status, r.Passed, r.Events = status, status == 200, events
		return r
	}
	logged := event(920300, "/", "")
	logged.WouldBlock = false
	qs := []requests.Request{
		{Name: "fine", Method: "GET", Target: "/api/bookings-old?x=1"},
		{Name: "logs", Method: "GET", Target: "/"},
		{Name: "book", Method: "POST", Target: "/api/bookings"},
		{Name: "large", Method: "POST", Target: "/import"},
		{Name: "patch", Method: "GET", Target: "/run"},
		{Name: "scores", Method: "GET", Target: "/scores"},
		{Name: "broken", Method: "GET", Target: "/a%zz"},
		{Name: "late", Method: "GET", Target: "/late"},
	}
	broken := lb.WAFCheckResult{}
	broken.Error = "invalid URL escape"
	a := &lb.WAFCheckAnswer{Stopped: "the check took more than 30s", Results: []lb.WAFCheckResult{
		result(200), result(200, logged, logged),
		// Twice the same rule is one refusal; what only logged beside it isn't one
		result(403, event(943110, "/api/bookings", "ARGS_NAMES:json.sessionId"), event(943110, "/api/bookings", "ARGS_NAMES:x"), logged),
		result(413, event(0, "/import", "")), result(403, event(4000100, "/run", "ARGS:cmd")), result(403, event(949110, "/scores", "")),
		broken, {},
	}}
	out := judgeCheck(qs, a)
	if out.Passed || out.Total != 8 || out.Refused != 4 || out.Logged != 1 || out.Unchecked != 2 || len(out.Requests) != 6 {
		t.Fatalf("%+v", out)
	}
	if q := out.Requests[0]; q.Index != 2 || q.Status != 403 || len(q.Rules) != 1 || q.Rules[0].Rule != 943110 {
		t.Errorf("%+v", q)
	}
	if out.Requests[4].Error != "invalid URL escape" || out.Requests[5].Error != a.Stopped {
		t.Errorf("%+v", out.Requests[4:])
	}
	if len(out.LoggedRules) != 1 || out.LoggedRules[0].Requests != 1 {
		t.Errorf("%+v", out.LoggedRules)
	}
	var offered []int
	for _, x := range out.Exclusions {
		if (x.Path == "") == (x.Why == "") {
			t.Errorf("neither or both of path and why: %+v", x)
		}
		if x.Path != "" {
			offered = append(offered, x.Rule)
			if x.Path != "/api/bookings" || !slices.Contains(x.Also, "/api/bookings-old") {
				t.Errorf("%+v", x)
			}
		}
	}
	if len(out.Exclusions) != 4 || !slices.Equal(offered, []int{943110}) {
		t.Errorf("%+v", out.Exclusions)
	}
	if out := judgeCheck(qs[:2], &lb.WAFCheckAnswer{Results: a.Results[:2]}); !out.Passed {
		t.Errorf("%+v", out)
	}
}

// Who may deploy to an environment may check it; another route needs
// routes.manage. Everyone allowed ends at the load balancer, which is off.
func TestCheckFirewallAccess(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	spec := &manifest.Spec{App: "shop", Environment: "prod", Node: "n1", Image: "shop:1", Port: 8080, Hostnames: []string{"api.example.com"}}
	env, _ := db.UpsertEnvironment(spec)
	if _, err := db.ReplaceLBEnvironmentRoutes(env.ID, []lb.Route{*lb.GeneratedRoute("shop", "prod", env.ID, spec.Hostnames, "10.0.0.1:8081")}); err != nil {
		t.Fatal(err)
	}
	custom := &lb.Route{Name: "nas", Kind: lb.KindHTTP, Hostnames: []string{"nas.example.com"},
		Backends: []lb.Backend{{Address: "192.168.1.2:5000"}}, TLS: lb.TLSAuto, Source: lb.SourceCustom, Enabled: true}
	if err := db.SaveLBRoute(custom); err != nil {
		t.Fatal(err)
	}
	h := &Handler{db: db}
	who := map[string]*middleware.Principal{"admin": principal(access.RoleAdmin), "shop": scoped("shop"), "blog": scoped("blog"), "viewer": principal(access.RoleViewer)}
	f := fiber.New()
	f.Use(func(c *fiber.Ctx) error { c.Locals("principal", who[c.Get("X-Who")]); return c.Next() })
	f.Post("/check", h.CheckFirewall)
	nas, _ := json.Marshal(custom.ID)
	const one = `"requests": [{"name": "a", "method": "GET", "target": "/"}]`
	for _, c := range []struct {
		as, body string
		want     int
		says     string
	}{
		{"admin", `{"app": "shop", "env": "prod", ` + one + `}`, 503, "off"},
		{"shop", `{"app": "shop", "env": "prod", "firewall": {}, ` + one + `}`, 503, "off"},
		{"viewer", `{"app": "shop", "env": "prod", ` + one + `}`, 403, "apps.deploy"},
		{"blog", `{"app": "shop", "env": "prod", ` + one + `}`, 403, "apps.deploy"},
		{"blog", `{"app": "shop", "env": "nope", ` + one + `}`, 403, "apps.deploy"},
		{"shop", `{"app": "shop", "env": "new", "firewall": {"mode": "block"}, ` + one + `}`, 503, "off"},
		{"shop", `{"app": "shop", "env": "new", ` + one + `}`, 404, "give the settings"},
		{"admin", `{"route": ` + string(nas) + `, ` + one + `}`, 503, "off"},
		{"shop", `{"route": ` + string(nas) + `, ` + one + `}`, 404, "not found"},
		{"admin", `{"route": 999, ` + one + `}`, 404, "not found"},
		{"admin", `{` + one + `}`, 400, "give route"},
		{"admin", `{"app": "shop", ` + one + `}`, 400, "give route"},
		{"admin", `{"app": "shop", "env": "prod", "requests": []}`, 400, "1 to 1000"},
		{"admin", `{"app": "shop", "env": "prod", "firewall": {"mode": "loud"}, ` + one + `}`, 400, "mode"},
		{"admin", `{"app": "shop", "env": "prod", "surprise": 1, ` + one + `}`, 400, "surprise"},
	} {
		req := httptest.NewRequest("POST", "/check", strings.NewReader(c.body))
		req.Header.Set("X-Who", c.as)
		res, err := f.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != c.want || !strings.Contains(string(b), c.says) {
			t.Errorf("%s %s: %d %s, want %d with %q", c.as, c.body, res.StatusCode, b, c.want, c.says)
		}
	}
}

func TestAddHost(t *testing.T) {
	qs := []requests.Request{{}, {Headers: map[string]string{"host": "b.example.com"}}}
	addHost(qs, []string{"*.example.com", "a.example.com"})
	if qs[0].Headers["Host"] != "a.example.com" || len(qs[1].Headers) != 1 {
		t.Errorf("%+v", qs)
	}
}
