package deploy

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
)

// deployRoutes runs the router of a deploy of spec, as Deployer.run does.
func deployRoutes(t *testing.T, d *Deployer, r routing, spec *manifest.Spec) (string, error) {
	t.Helper()
	dep, err := d.db.CreateDeployment(r.env, spec, "test")
	if err != nil {
		t.Fatal(err)
	}
	r.spec, r.deploymentID, r.log, r.file = spec, dep.ID, &deployLog{db: d.db, id: dep.ID}, true
	router, err := d.router()
	if err != nil {
		t.Fatal(err)
	}
	change, err := router.Routes(context.Background(), r)
	if err != nil {
		return "", err
	}
	change.Commit()
	got, err := d.db.GetDeployment(dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got.Log, nil
}

func TestDeployAppliesHTTPFirewall(t *testing.T) {
	d, f, r := routerFixture(t)
	ctx := context.Background()
	spec := *r.spec
	spec.HTTP = &manifest.HTTPOptions{Firewall: &manifest.FirewallOptions{Mode: "detect", Paranoia: 2, BodyLimit: "64KB",
		Exclusions: []manifest.FirewallExclusion{{Rule: 942100}, {Rule: 932200, Path: "/api/search"}, {Rule: 942100}}}}
	log, err := deployRoutes(t, d, r, &spec)
	if err != nil {
		t.Fatal(err)
	}
	route, _ := d.EnvironmentRoute(r.env)
	want := &lb.Firewall{Mode: "detect", Paranoia: 2, BodyLimit: 64 << 10,
		Exclusions: []lb.FirewallExclusion{{Rule: 942100}, {Rule: 932200, Path: "/api/search"}}}
	if route == nil || route.Firewall == nil || route.Firewall.Mode != want.Mode || route.Firewall.Paranoia != 2 ||
		route.Firewall.BodyLimit != want.BodyLimit || !slices.Equal(route.Firewall.Exclusions, want.Exclusions) {
		t.Fatalf("route %+v", route)
	}
	if !strings.Contains(log, "Firewall: detect, paranoia 2, body limit 65536 bytes, 2 exclusions (docktrine.yaml)") {
		t.Errorf("log %q", log)
	}
	// Rendered into the route's handlers, as any route's firewall is
	all, _ := d.db.ListLBRoutes()
	s, _ := d.db.GetLBSettings()
	s.WAF = true
	cfg, err := lb.Render(all, nil, s)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"handler":"docktrine_waf"`, `"mode":"detect"`, `"paranoia":2`, `"body_limit":65536`, `"path":"/api/search"`} {
		if !strings.Contains(strings.Join(strings.Fields(string(cfg)), ""), want) {
			t.Errorf("config has no %s", want)
		}
	}
	ef, err := d.EnvironmentFirewall(ctx, r.env)
	if err != nil || ef.From != "docktrine.yaml" || ef.RouteID != route.ID || ef.Firewall.Mode != "detect" || ef.Unused {
		t.Fatalf("environment firewall %+v %v", ef, err)
	}

	// Events of detect, then block: the log says what block would refuse
	id := strconv.FormatInt(route.ID, 10)
	now := time.Now()
	events := []lb.WAFEvent{{Seq: 1, Time: now.Add(-time.Hour), RequestID: "a", Route: id, Client: "203.0.113.1",
		Method: "GET", Host: "notes.example.com", Path: "/", RuleID: 941100, Message: "xss", WouldBlock: true}}
	if _, err := d.db.AddWAFEvents("gw", database.WAFEventCursor{Started: now, Seq: 1}, events, nil); err != nil {
		t.Fatal(err)
	}
	spec.HTTP.Firewall.Mode = "block"
	if log, err = deployRoutes(t, d, r, &spec); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log, "(docktrine.yaml); it was detect, paranoia 2") || !strings.Contains(log, "would have refused 1 request (rule 941100: 1)") {
		t.Errorf("log %q", log)
	}

	// The same again: nothing said
	if log, _ = deployRoutes(t, d, r, &spec); strings.Contains(log, "Firewall") {
		t.Errorf("unchanged, but logged %q", log)
	}

	// Without it, the route follows the default (detect in the fixture)
	spec.HTTP = nil
	if log, err = deployRoutes(t, d, r, &spec); err != nil {
		t.Fatal(err)
	}
	route, _ = d.EnvironmentRoute(r.env)
	if route.Firewall != nil || !strings.Contains(log, "Firewall: detect, paranoia 1 (the load balancer's default); it was block") {
		t.Errorf("route %+v, log %q", route.Firewall, log)
	}
	f.noWAF = true
	if ef, _ := d.EnvironmentFirewall(ctx, r.env); ef.From != "default" || !ef.Unused {
		t.Errorf("environment firewall %+v", ef)
	}

	// Refused before anything changes; and not settable through the API
	spec.HTTP = &manifest.HTTPOptions{Firewall: &manifest.FirewallOptions{Mode: "on"}}
	if _, err := deployRoutes(t, d, r, &spec); err == nil || !strings.Contains(err.Error(), "http.firewall: mode") {
		t.Errorf("bad mode: %v", err)
	}
	if _, err := d.SetRouteFirewall(ctx, route.ID, &lb.Firewall{Mode: "off"}, true); err == nil ||
		!strings.Contains(err.Error(), "http.firewall") {
		t.Errorf("set on a generated route: %v", err)
	}
}

func TestEnvironmentFirewallWithoutRoute(t *testing.T) {
	d, _, r := routerFixture(t)
	if ef, err := d.EnvironmentFirewall(context.Background(), r.env); ef != nil || err != nil {
		t.Errorf("%+v %v", ef, err)
	}
}

func TestDeployAppliesRateLimits(t *testing.T) {
	d, f, r := routerFixture(t)
	ctx := context.Background()
	spec := *r.spec
	spec.HTTP = &manifest.HTTPOptions{RateLimits: []manifest.RateLimit{{Preset: "sign-in", Path: "/signin"},
		{Path: "/api", Requests: 300, Per: "1m", Mode: "detect"}}}
	log, err := deployRoutes(t, d, r, &spec)
	if err != nil {
		t.Fatal(err)
	}
	want := "POST /signin: 10 in 1m, block; /api: 300 in 1m, detect"
	ef, err := d.EnvironmentFirewall(ctx, r.env)
	if err != nil || lb.DescribeRateLimits(ef.RateLimits) != want || ef.RateLimitsUnused {
		t.Fatalf("environment %+v %v", ef, err)
	}
	if !strings.Contains(log, "Rate limits: "+want+"; before: none") {
		t.Errorf("log %q", log)
	}
	if log, _ = deployRoutes(t, d, r, &spec); strings.Contains(log, "Rate limits") {
		t.Errorf("unchanged, but logged %q", log)
	}
	// Refused before anything changes
	bad := spec
	bad.HTTP = &manifest.HTTPOptions{RateLimits: []manifest.RateLimit{{Path: "/api", Requests: 300, Per: "1m"}}}
	if _, err := deployRoutes(t, d, r, &bad); err == nil || !strings.Contains(err.Error(), "http.rate_limits") {
		t.Errorf("no mode: %v", err)
	}
	// An old image says so; and a deploy without them takes them away
	f.noRateLimits = true
	if ef, _ := d.EnvironmentFirewall(ctx, r.env); !ef.RateLimitsUnused {
		t.Error("an old image isn't mentioned")
	}
	spec.HTTP = nil
	if log, err = deployRoutes(t, d, r, &spec); err != nil || !strings.Contains(log, "Rate limits: none; before: "+want) {
		t.Errorf("log %q %v", log, err)
	}
	if route, _ := d.EnvironmentRoute(r.env); len(route.Options.RateLimits) != 0 {
		t.Errorf("still limited: %+v", route.Options)
	}
}
