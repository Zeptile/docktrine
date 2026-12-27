package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/handlers"
	"github.com/Zeptile/docktrine/internal/alerts"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/lb/gateway"
	"github.com/Zeptile/docktrine/internal/secrets"
)

// refusals stores what the firewall refused of n customers of a route.
func (s *server) refusals(route int64, n, rule int, path string, at time.Time) {
	s.t.Helper()
	cur, err := s.db.GetWAFEventCursor("gateway")
	if err != nil {
		s.t.Fatal(err)
	}
	if cur.Started.IsZero() {
		cur.Started = at
	}
	status, use, credentials := 0, 5, true
	var events []lb.WAFEvent
	for i := range n {
		cur.Seq++
		events = append(events, lb.WAFEvent{Seq: cur.Seq, Time: at, RequestID: fmt.Sprint(cur.Seq), Route: fmt.Sprint(route),
			Client: fmt.Sprintf("203.0.113.%d", i+1), Method: "PATCH", Path: path, RuleID: rule, Message: "Method is not allowed by policy",
			Variable: "ARGS_NAMES:hunter2", Value: "hunter2", Blocked: true, WouldBlock: true, Status: &status, ClientOK: &use, Credentials: &credentials})
	}
	if _, err := s.db.AddWAFEvents("gateway", cur, events, nil); err != nil {
		s.t.Fatal(err)
	}
}

// deployed is what a deploy leaves of an app's route: the exclusions of its
// docktrine.yaml.
func (s *server) deployed(route int64, app, mode string, exclusions ...lb.FirewallExclusion) {
	s.t.Helper()
	old, err := s.db.GetLBRoute(route)
	if err != nil || old == nil {
		s.t.Fatal(old, err)
	}
	r := lb.GeneratedRoute(app, "production", *old.EnvironmentID, old.Hostnames, "10.88.0.16:8880")
	r.Firewall = &lb.Firewall{Mode: mode, Exclusions: exclusions}
	if _, err := s.db.ReplaceLBEnvironmentRoutes(*old.EnvironmentID, []lb.Route{*r}); err != nil {
		s.t.Fatal(err)
	}
}

// The alert opens once per route, stays quiet when it's put away, comes back
// for a new path, and resolves after the deploy.
func TestSuggestionAlert(t *testing.T) {
	s := newServer(t)
	var mu sync.Mutex
	var got []string
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var m struct{ Changes []database.AlertChange }
		if err := json.NewDecoder(req.Body).Decode(&m); err != nil {
			t.Error(err)
		}
		mu.Lock()
		defer mu.Unlock()
		for _, c := range m.Changes {
			if strings.Contains(c.Message, "hunter2") {
				t.Errorf("sent what matched: %s", c.Message)
			}
			got = append(got, c.Change+" "+c.Kind+" "+c.Subject+": "+c.Message)
		}
	}))
	defer hook.Close()
	if code, text := s.do("admin", "POST", "/api/alerts/channels", `{"name": "ops", "type": "webhook", "kinds": ["waf-suggestion"], "secrets": {"url": "`+hook.URL+`"}}`); code != 201 {
		t.Fatalf("%d %s", code, text)
	}
	box, err := secrets.LoadBox(database.DataPath())
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		alerts.New(s.db, box.Decrypt, alerts.Senders(""), alerts.Options{Interval: 10 * time.Millisecond, Window: time.Millisecond}).Run(ctx)
	}()
	defer func() { stop(); <-done }()

	now := time.Now()
	seen := 0
	// arrives looks three times, a minute apart, and wants exactly these
	arrives := func(step string, want ...string) {
		t.Helper()
		for range 3 {
			now = now.Add(time.Minute)
			if err := s.lb.CheckSuggestions(now); err != nil {
				t.Fatal(err)
			}
		}
		var new []string
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			mu.Lock()
			new = slices.Clone(got[seen:])
			mu.Unlock()
			if len(new) >= len(want) {
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		new = slices.Clone(got[seen:])
		seen = len(got)
		slices.Sort(new)
		if len(new) != len(want) {
			t.Fatalf("%s: arrived %q, want %q", step, new, want)
		}
		for i, w := range want {
			if !strings.HasPrefix(new[i], w) {
				t.Errorf("%s: arrived %q, want %q", step, new[i], w)
			}
		}
	}
	const putAway = "/api/routes/1/firewall/put-away"
	at := now.Add(-time.Hour)

	s.deployed(shopRoute, "shop", lb.FirewallDetect)
	s.deployed(blogRoute, "blog", lb.FirewallBlock)
	s.refusals(shopRoute, 4, 911100, "/api/profile", at)
	s.refusals(shopRoute, 4, 942100, "/search", at)
	s.refusals(blogRoute, 2, 911100, "/posts", at)
	arrives("in detect, and with 2 customers")

	s.deployed(shopRoute, "shop", lb.FirewallBlock)
	arrives("in block", "opened waf-suggestion shop/production: ")
	mu.Lock()
	for _, want := range []string{"rule 911100 (Method is not allowed by policy) under /api/profile, 4 visitors", "docktrine waf suggest shop/production"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("no %q in %q", want, got[0])
		}
	}
	mu.Unlock()
	s.refusals(shopRoute, 3, 911100, "/api/cart", at)
	now = now.Add(10 * time.Minute)
	arrives("another one on the same route")
	list, _ := s.db.ListAlerts(false, 0)
	if i := slices.IndexFunc(list, func(a database.Alert) bool { return a.Kind == gateway.AlertWAFSuggestion }); i < 0 || !strings.Contains(list[i].Message, "/api/cart") {
		t.Errorf("the open alert doesn't name the new one: %+v", list)
	}

	// Who sees it: whoever sees the route's events
	for who, want := range map[string]bool{"admin": true, "viewer": true, "scoped": true, "env": true, "looker": true, "database": false} {
		if _, text := s.do(who, "GET", "/api/alerts", ""); strings.Contains(text, `"waf-suggestion"`) != want {
			t.Errorf("%s sees it: %v, want %v: %s", who, !want, want, text)
		}
	}
	away := func(path string, want int) {
		t.Helper()
		if code, text := s.do("scoped", "POST", putAway, `{"rule": 911100, "path": "`+path+`", "reason": "a scanner"}`); code != want {
			t.Fatalf("%s: %d %s, want %d", path, code, text, want)
		}
	}
	away("/api/profile", 200)
	arrives("one of two put away")
	away("/api/cart", 200)
	arrives("both put away", "resolved waf-suggestion shop/production")
	s.refusals(shopRoute, 4, 911100, "/api/cart", at)
	now = now.Add(10 * time.Minute)
	arrives("more of what's put away")

	if code, text := s.do("scoped", "DELETE", putAway+"?rule=911100&path="+url.QueryEscape("/api/cart"), ""); code != 204 {
		t.Fatalf("%d %s", code, text)
	}
	arrives("undone", "opened waf-suggestion shop/production: ")
	s.deployed(shopRoute, "shop", lb.FirewallBlock, lb.FirewallExclusion{Rule: 911100, Path: "/api/cart"})
	arrives("deployed", "resolved waf-suggestion shop/production")
	// What was put away is still there after a deploy
	var out handlers.WAFSuggestions
	_, text := s.do("scoped", "GET", "/api/firewall/suggestions?route=1", "")
	if json.Unmarshal([]byte(text), &out); out.Likely != 0 || len(out.PutAway) != 1 || out.PutAway[0].PutAwayBy != "scoped (scoped)" || out.PutAway[0].Reason != "a scanner" {
		t.Errorf("after the deploy: %s", text)
	}

	// Another path, by itself
	s.refusals(shopRoute, 3, 911100, "/api/orders/12345", at)
	now = now.Add(10 * time.Minute)
	arrives("a new path", "opened waf-suggestion shop/production: ")
	// The load balancer turned off
	if err := s.db.SaveLBSettings(lb.DefaultSettings()); err != nil {
		t.Fatal(err)
	}
	arrives("off", "resolved waf-suggestion shop/production")
}

func TestPutAway(t *testing.T) {
	s := newServer(t)
	at := time.Now().Add(-time.Hour)
	s.refusals(shopRoute, 3, 911100, "/api/orders/12345", at)
	s.refusals(shopRoute, 3, 942100, "/search", at)
	s.refusals(shopRoute, 1, 942100, "/once", at)
	s.refusals(shopRoute, 3, 911100, "/old", at.Add(-9*24*time.Hour))
	s.refusals(nasRoute, 3, 911100, "/files", at)
	post := func(who string, route int, body string, want int, says string) {
		t.Helper()
		if code, text := s.do(who, "POST", fmt.Sprintf("/api/routes/%d/firewall/put-away", route), body); code != want || !strings.Contains(text, says) {
			t.Errorf("%s %d %s: %d %s, want %d with %q", who, route, body, code, text, want, says)
		}
	}
	get := func(route int) (out handlers.WAFSuggestions) {
		t.Helper()
		_, text := s.do("admin", "GET", fmt.Sprintf("/api/firewall/suggestions?route=%d", route), "")
		if err := json.Unmarshal([]byte(text), &out); err != nil || out.PutAway == nil {
			t.Fatal(text, err)
		}
		return out
	}
	orders := `{"rule": 911100, "path": "/api/orders/", "reason": "not ours"}`
	files := `{"rule": 911100, "path": "/files", "reason": "not ours"}`

	post("viewer", shopRoute, orders, 403, "apps.deploy")
	s.refused("viewer", "apps.deploy")
	post("deployer", nasRoute, files, 404, "route not found")
	post("looker", nasRoute, files, 403, "routes.manage")
	post("looker", shopRoute, orders, 403, "apps.deploy")
	post("scoped", blogRoute, orders, 404, "route not found")
	post("scoped", shopRoute, `{"rule": 911100, "path": "/api/orders/"}`, 400, "reason")
	post("scoped", shopRoute, `{"rule": 911100, "path": "/api/orders/", "reason": "`+strings.Repeat("x", 501)+`"}`, 400, "500")
	post("scoped", shopRoute, `{"rule": 911100, "path": "/", "reason": "x"}`, 404, "no suggestion")
	post("scoped", shopRoute, `{"rule": 942100, "path": "/once", "reason": "x"}`, 404, "no suggestion")
	post("scoped", shopRoute, `{"rule": 911100, "path": "/old", "reason": "x"}`, 404, "no suggestion")
	post("scoped", shopRoute, `{"rule": 911100, "path": "/x", "reason": "x", "value": 1}`, 400, "unknown field")
	if out := get(shopRoute); out.Likely != 1 || out.Unclear != 1 || out.LeftAlone != 1 || len(out.PutAway) != 0 {
		t.Fatalf("a refused one put something away: %+v", out)
	}

	post("scoped", shopRoute, `{"rule": 911100, "path": "/old", "reason": "x", "since": "`+at.Add(-10*24*time.Hour).UTC().Format(time.RFC3339)+`"}`, 200, `"places":["/old"]`)
	post("scoped", shopRoute, orders, 200, `"put_away_by":"scoped (scoped)"`)
	post("env", shopRoute, `{"rule": 942100, "path": "/search", "reason": "a scanner"}`, 200, "a scanner")
	post("routes", nasRoute, files, 200, "not ours")
	if out := get(shopRoute); out.Likely != 0 || out.Unclear != 0 || out.LeftAlone != 1 || len(out.Suggestions) != 0 || len(out.PutAway) != 3 {
		t.Errorf("%+v", out)
	}
	if out := get(nasRoute); out.Likely != 0 || len(out.PutAway) != 1 {
		t.Errorf("%+v", out)
	}
	// Another order isn't a new path; the reason can be changed
	s.refusals(shopRoute, 3, 911100, "/api/orders/67890", at)
	post("scoped", shopRoute, strings.Replace(orders, "not ours", "a robot", 1), 200, "a robot")
	if out := get(shopRoute); out.Likely != 0 || len(out.PutAway) != 3 {
		t.Errorf("%+v", out)
	}
	undo := func(who, query string, want int) {
		t.Helper()
		if code, text := s.do(who, "DELETE", "/api/routes/1/firewall/put-away?"+query, ""); code != want {
			t.Errorf("undo %s as %s: %d %s, want %d", query, who, code, text, want)
		}
	}
	undo("viewer", "rule=911100&path=/api/orders/", 403)
	undo("scoped", "path=/api/orders/", 400)
	undo("scoped", "rule=911100&path=/nope", 404)
	undo("scoped", "rule=911100&path=/api/orders/", 204)
	undo("scoped", "rule=911100&path=/api/orders/", 404)
	if out := get(shopRoute); out.Likely != 1 || len(out.PutAway) != 2 {
		t.Errorf("undone: %+v", out)
	}

	// Each app's alert is for who sees that app
	for _, app := range []string{"shop", "blog"} {
		if err := s.db.OpenAlert(gateway.AlertWAFSuggestion, app+"/production", database.AlertWarning, "test"); err != nil {
			t.Fatal(err)
		}
	}
	if _, text := s.do("scoped", "GET", "/api/alerts", ""); !strings.Contains(text, "shop/production") || strings.Contains(text, "blog/production") {
		t.Errorf("shop's deployer sees %s", text)
	}

	events, err := s.db.ListAudit(database.AuditFilter{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	log, _ := json.Marshal(events)
	for _, want := range []string{"route.firewall.put_away", "route.firewall.put_away_undo", "route:shop/production", "a robot", "/api/orders/"} {
		if !strings.Contains(string(log), want) {
			t.Errorf("the audit log lacks %q", want)
		}
	}
	if strings.Contains(string(log), "hunter2") {
		t.Error("the audit log has what matched")
	}
}
