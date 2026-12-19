package deploy

import (
	"context"
	"slices"
	"strings"
	"testing"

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
	if _, err := d.SetRouteFirewall(ctx, gen.ID, block, true); err == nil || !strings.Contains(err.Error(), "global default") {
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
