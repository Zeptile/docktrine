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
)

func TestSetRouteFirewall(t *testing.T) {
	d, f, rt := moveFixture(t)
	ctx := context.Background()

	r := customRoute("nas.example.com", "192.168.1.20:5000")
	if _, err := d.SaveRoute(ctx, r, false); err != nil {
		t.Fatal(err)
	}
	f.applied = nil

	// A dry run says what the route would run, and changes nothing
	block := &lb.Firewall{Mode: lb.FirewallBlock, Exclusions: []lb.FirewallExclusion{{Rule: 942100}}}
	p, err := d.SetRouteFirewall(ctx, r.ID, block, true)
	if err != nil || p.Action != "update" || !p.DryRun || p.Firewall == nil || p.Firewall.Mode != lb.FirewallBlock ||
		p.Firewall.Paranoia != 1 || len(p.Firewall.Exclusions) != 1 {
		t.Fatalf("dry run %+v (%+v), %v", p, p.Firewall, err)
	}
	if saved, _ := d.db.GetLBRoute(r.ID); saved.Firewall != nil || len(f.applied) != 0 {
		t.Fatalf("dry run changed something: %+v %v", saved.Firewall, f.applied)
	}

	p, err = d.SetRouteFirewall(ctx, r.ID, block, false)
	if err != nil || p.Action != "update" || !p.Loaded || !slices.Equal(f.applied, []string{RouteCause(r.ID)}) {
		t.Fatalf("set %+v, %v, applied %v", p, err, f.applied)
	}
	if saved, _ := d.db.GetLBRoute(r.ID); saved.Firewall == nil || saved.Firewall.Mode != lb.FirewallBlock {
		t.Fatalf("stored %+v", saved.Firewall)
	}
	if p, err := d.SetRouteFirewall(ctx, r.ID, block, false); err != nil || p.Action != "none" {
		t.Fatalf("again %+v, %v", p, err)
	}

	// An image without the firewall says so
	f.noWAF = true
	if p, err := d.SetRouteFirewall(ctx, r.ID, &lb.Firewall{Mode: lb.FirewallDetect}, true); err != nil || p.Warning != FirewallUnused {
		t.Fatalf("old image %+v, %v", p, err)
	}
	f.noWAF = false

	// Back to the default (the fixture's: detect)
	p, err = d.SetRouteFirewall(ctx, r.ID, nil, false)
	if err != nil || p.Firewall.Mode != lb.FirewallDetect {
		t.Fatalf("follow the default %+v, %v", p, err)
	}
	if saved, _ := d.db.GetLBRoute(r.ID); saved.Firewall != nil {
		t.Fatalf("stored %+v", saved.Firewall)
	}

	// Docktrine's own: off until turned on here
	if err := d.db.ReplaceLBSystemRoutes(lb.SystemRoutes("docktrine.example.com", "", "172.17.0.1:3000")); err != nil {
		t.Fatal(err)
	}
	system, _ := d.db.ListLBSystemRoutes()
	if _, err := d.SaveRoute(ctx, &system[0], true); err == nil {
		t.Fatal("SaveRoute changed a system route")
	}
	p, err = d.SetRouteFirewall(ctx, system[0].ID, nil, true)
	if err != nil || p.Firewall.Mode != lb.FirewallOff {
		t.Fatalf("system route %+v, %v", p, err)
	}
	p, err = d.SetRouteFirewall(ctx, system[0].ID, &lb.Firewall{Mode: lb.FirewallDetect}, false)
	if err != nil || p.Firewall.Mode != lb.FirewallDetect {
		t.Fatalf("system route on %+v, %v", p, err)
	}

	// Routes from deploys, tcp routes
	gen := &lb.Route{Name: "notes dev", Kind: lb.KindHTTP, Hostnames: []string{"gen.example.com"},
		Backends: []lb.Backend{{Address: "10.0.0.12:8000"}}, TLS: lb.TLSAuto,
		Source: lb.SourceGenerated, EnvironmentID: &rt.env.ID, Enabled: true}
	if err := d.db.SaveLBRoute(gen); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SetRouteFirewall(ctx, gen.ID, block, true); err == nil || !strings.Contains(err.Error(), "docktrine.yaml") {
		t.Errorf("generated: %v", err)
	}
	tcp := &lb.Route{Name: "pg", Kind: lb.KindTCP, ListenPort: 15432, Enabled: true,
		Backends: []lb.Backend{{Address: "192.168.1.20:5432"}}}
	if _, err := d.SaveRoute(ctx, tcp, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SetRouteFirewall(ctx, tcp.ID, block, true); err == nil || !strings.Contains(err.Error(), "can't have a firewall") {
		t.Errorf("tcp: %v", err)
	}
	tcp.Firewall = block
	if _, err := d.SaveRoute(ctx, tcp, true); err == nil || !strings.Contains(err.Error(), "can't have a firewall") {
		t.Errorf("tcp save: %v", err)
	}
}

func TestBlockPreview(t *testing.T) {
	d, _, _ := moveFixture(t)
	ctx := context.Background()
	r := customRoute("nas.example.com", "192.168.1.20:5000")
	if _, err := d.SaveRoute(ctx, r, false); err != nil {
		t.Fatal(err)
	}
	route := strconv.FormatInt(r.ID, 10)
	now := time.Now()
	ev := func(seq uint64, route, request string, rule int, wouldBlock bool, ago time.Duration) lb.WAFEvent {
		return lb.WAFEvent{Seq: seq, Time: now.Add(-ago), RequestID: request, Route: route, Client: "203.0.113.1",
			Method: "GET", Host: "nas.example.com", Path: "/", RuleID: rule, Message: "rule", WouldBlock: wouldBlock}
	}
	events := []lb.WAFEvent{
		ev(1, route, "a", 942100, true, time.Hour),
		ev(2, route, "a", 949110, true, time.Hour),
		ev(3, route, "b", 942100, true, 2*time.Hour),
		ev(4, route, "c", 920350, false, time.Hour),          // logged only
		ev(5, route, "d", 930100, true, 8*24*time.Hour),      // too old
		ev(6, route+"0", "e", 930100, true, time.Hour),       // another route
		ev(7, route, "f", lb.RuleRateLimit, true, time.Hour), // a limit has its own mode
	}
	if _, err := d.db.AddWAFEvents("gw", database.WAFEventCursor{Started: now, Seq: 7}, events, nil); err != nil {
		t.Fatal(err)
	}

	// Detect (the fixture's default) to block: the preview
	p, err := d.SetRouteFirewall(ctx, r.ID, &lb.Firewall{Mode: lb.FirewallBlock}, true)
	if err != nil || p.BlockPreview == nil {
		t.Fatalf("%+v %v", p, err)
	}
	bp := p.BlockPreview
	if bp.Requests != 2 || len(bp.Rules) != 2 || bp.Rules[0].Key != "942100" || bp.Rules[0].Requests != 2 ||
		bp.Rules[1].Key != "949110" {
		t.Fatalf("preview %+v", bp)
	}

	// Detect again, or block already: none
	if p, _ := d.SetRouteFirewall(ctx, r.ID, &lb.Firewall{Mode: lb.FirewallDetect}, true); p.BlockPreview != nil {
		t.Fatalf("detect %+v", p.BlockPreview)
	}
	if _, err := d.SetRouteFirewall(ctx, r.ID, &lb.Firewall{Mode: lb.FirewallBlock}, false); err != nil {
		t.Fatal(err)
	}
	if p, _ := d.SetRouteFirewall(ctx, r.ID, &lb.Firewall{Mode: lb.FirewallBlock, Paranoia: 2}, true); p.BlockPreview != nil {
		t.Fatalf("already block %+v", p.BlockPreview)
	}
}

func TestExcludeFirewallRule(t *testing.T) {
	d, f, _ := moveFixture(t)
	ctx := context.Background()

	r := customRoute("nas.example.com", "192.168.1.20:5000")
	r.Firewall = &lb.Firewall{Mode: lb.FirewallBlock, Paranoia: 2}
	if _, err := d.SaveRoute(ctx, r, false); err != nil {
		t.Fatal(err)
	}
	f.applied = nil
	search := lb.FirewallExclusion{Rule: 942100, Path: "/search"}

	// A dry run shows it, and changes nothing
	p, err := d.ExcludeFirewallRule(ctx, r.ID, search, false, true)
	if err != nil || p.Action != "update" || !p.DryRun || !slices.Equal(p.Route.Firewall.Exclusions, []lb.FirewallExclusion{search}) {
		t.Fatalf("dry run %+v, %v", p, err)
	}
	if saved, _ := d.db.GetLBRoute(r.ID); len(saved.Firewall.Exclusions) != 0 || len(f.applied) != 0 {
		t.Fatalf("dry run changed something: %+v %v", saved.Firewall, f.applied)
	}

	// Added, keeping the rest; twice changes nothing
	whole := lb.FirewallExclusion{Rule: 920350}
	for _, e := range []lb.FirewallExclusion{search, whole} {
		if p, err := d.ExcludeFirewallRule(ctx, r.ID, e, false, false); err != nil || p.Action != "update" || !p.Loaded {
			t.Fatalf("add %+v: %+v, %v", e, p, err)
		}
	}
	if p, err := d.ExcludeFirewallRule(ctx, r.ID, search, false, false); err != nil || p.Action != "none" {
		t.Fatalf("again %+v, %v", p, err)
	}
	saved, _ := d.db.GetLBRoute(r.ID)
	if saved.Firewall.Mode != lb.FirewallBlock || saved.Firewall.Paranoia != 2 || !slices.Equal(saved.Firewall.Exclusions, []lb.FirewallExclusion{search, whole}) {
		t.Fatalf("stored %+v", saved.Firewall)
	}
	if len(f.applied) != 2 {
		t.Fatalf("applied %v", f.applied)
	}

	// Removed by rule and path: the same rule elsewhere isn't it
	if _, err := d.ExcludeFirewallRule(ctx, r.ID, lb.FirewallExclusion{Rule: 942100}, true, false); err == nil || !strings.Contains(err.Error(), "no exclusion of rule 942100 on the whole route") {
		t.Fatalf("remove a missing one: %v", err)
	}
	if _, err := d.ExcludeFirewallRule(ctx, r.ID, search, true, false); err != nil {
		t.Fatal(err)
	}
	if saved, _ := d.db.GetLBRoute(r.ID); !slices.Equal(saved.Firewall.Exclusions, []lb.FirewallExclusion{whole}) {
		t.Fatalf("after removing %+v", saved.Firewall)
	}

	// A route with only an exclusion follows the default again without it
	r2 := customRoute("cloud.example.com", "192.168.1.21:5000")
	if _, err := d.SaveRoute(ctx, r2, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExcludeFirewallRule(ctx, r2.ID, whole, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExcludeFirewallRule(ctx, r2.ID, whole, true, false); err != nil {
		t.Fatal(err)
	}
	if saved, _ := d.db.GetLBRoute(r2.ID); saved.Firewall != nil {
		t.Fatalf("stored %+v", saved.Firewall)
	}

	// Bad ones
	if _, err := d.ExcludeFirewallRule(ctx, r.ID, lb.FirewallExclusion{Rule: 942100, Path: "search"}, false, true); err == nil {
		t.Fatal("a path without / was taken")
	}
	if _, err := d.ExcludeFirewallRule(ctx, r.ID, lb.FirewallExclusion{}, false, true); err == nil {
		t.Fatal("rule 0 was taken")
	}
}

func TestRateLimitsOnRoute(t *testing.T) {
	d, f, _ := moveFixture(t)
	ctx := context.Background()
	r := customRoute("nas.example.com", "192.168.1.20:5000")
	r.Options.RateLimits = []lb.RateLimit{{Path: "/login", Requests: 10, Per: lb.Duration(time.Minute), Mode: lb.FirewallBlock}}
	f.noRateLimits = true
	p, err := d.SaveRoute(ctx, r, true)
	if err != nil || !strings.Contains(p.Warning, RateLimitsUnused) {
		t.Fatalf("old image: %+v %v", p, err)
	}
	f.noRateLimits = false
	if p, err = d.SaveRoute(ctx, r, false); err != nil || strings.Contains(p.Warning, RateLimitsUnused) {
		t.Fatalf("%+v %v", p, err)
	}
	if got, err := d.db.GetLBRoute(r.ID); err != nil || len(got.Options.RateLimits) != 1 {
		t.Fatalf("saved %+v %v", got, err)
	}
	// Its events have a rule ID, but there's no rule to turn off
	if _, err := d.ExcludeFirewallRule(ctx, r.ID, lb.FirewallExclusion{Rule: lb.RuleRateLimit}, false, true); err == nil {
		t.Error("a rate limit was excluded like a rule")
	}
}

func TestSetRouteRateLimits(t *testing.T) {
	d, f, rt := moveFixture(t)
	ctx := context.Background()
	r := customRoute("nas.example.com", "192.168.1.20:5000")
	r.Firewall = &lb.Firewall{Mode: lb.FirewallOff}
	r.Options.DenyIPs = []string{"203.0.113.9"}
	if _, err := d.SaveRoute(ctx, r, false); err != nil {
		t.Fatal(err)
	}
	f.applied = nil
	preset := []lb.RateLimit{{Preset: lb.PresetSignIn}}

	f.noRateLimits = true
	p, err := d.SetRouteRateLimits(ctx, r.ID, preset, true)
	if err != nil || p.Action != "update" || !p.DryRun || !strings.Contains(p.Warning, RateLimitsUnused) {
		t.Fatalf("dry run on an old image: %+v %v", p, err)
	}
	f.noRateLimits = false
	if saved, _ := d.db.GetLBRoute(r.ID); len(saved.Options.RateLimits) != 0 || len(f.applied) != 0 {
		t.Fatalf("dry run changed something: %+v %v", saved.Options, f.applied)
	}
	if p, err = d.SetRouteRateLimits(ctx, r.ID, preset, false); err != nil || !p.Loaded || p.Warning != "" {
		t.Fatalf("set %+v %v", p, err)
	}
	// Only the limits changed, and what's stored is the values
	saved, _ := d.db.GetLBRoute(r.ID)
	if lb.DescribeRateLimits(saved.Options.RateLimits) != "POST /login: 10 in 1m, block" || saved.Options.RateLimits[0].Preset != "" ||
		len(saved.Options.DenyIPs) != 1 || saved.Firewall == nil || saved.Firewall.Mode != lb.FirewallOff {
		t.Fatalf("saved %+v %+v", saved.Options, saved.Firewall)
	}
	if p, err := d.SetRouteRateLimits(ctx, r.ID, preset, false); err != nil || p.Action != "none" {
		t.Fatalf("again %+v %v", p, err)
	}
	if _, err := d.SetRouteRateLimits(ctx, r.ID, []lb.RateLimit{}, false); err != nil {
		t.Fatal(err)
	}
	if saved, _ := d.db.GetLBRoute(r.ID); len(saved.Options.RateLimits) != 0 {
		t.Fatalf("removed, but %+v", saved.Options.RateLimits)
	}

	// Docktrine's own keep theirs when it starts again
	system := func() []lb.Route { return lb.SystemRoutes("docktrine.example.com", "", "172.17.0.1:3000") }
	if err := d.db.ReplaceLBSystemRoutes(system()); err != nil {
		t.Fatal(err)
	}
	own, _ := d.db.ListLBSystemRoutes()
	if _, err := d.SetRouteRateLimits(ctx, own[0].ID, preset, false); err != nil {
		t.Fatal(err)
	}
	if err := d.db.ReplaceLBSystemRoutes(system()); err != nil {
		t.Fatal(err)
	}
	if own, _ = d.db.ListLBSystemRoutes(); len(own[0].Options.RateLimits) != 1 {
		t.Fatalf("after a start: %+v", own[0].Options)
	}

	// Routes from deploys, tcp routes, no route
	gen := &lb.Route{Name: "notes dev", Kind: lb.KindHTTP, Hostnames: []string{"gen.example.com"},
		Backends: []lb.Backend{{Address: "10.0.0.12:8000"}}, TLS: lb.TLSAuto,
		Source: lb.SourceGenerated, EnvironmentID: &rt.env.ID, Enabled: true}
	if err := d.db.SaveLBRoute(gen); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SetRouteRateLimits(ctx, gen.ID, preset, true); err == nil || !strings.Contains(err.Error(), "http.rate_limits") {
		t.Errorf("generated: %v", err)
	}
	tcp := &lb.Route{Name: "pg", Kind: lb.KindTCP, ListenPort: 15432, Enabled: true,
		Backends: []lb.Backend{{Address: "192.168.1.20:5432"}}}
	if _, err := d.SaveRoute(ctx, tcp, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SetRouteRateLimits(ctx, tcp.ID, preset, true); err == nil {
		t.Error("a tcp route took a limit")
	}
	if _, err := d.SetRouteRateLimits(ctx, 9999, preset, true); err == nil {
		t.Error("no such route, no error")
	}
}
