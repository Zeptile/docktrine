package deploy

import (
	"context"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

func enableNetwork(t *testing.T, d *Deployer) {
	t.Helper()
	if err := d.db.CreateNetwork(&wgnet.Network{Endpoint: "wg.example.com", Enabled: true}, []byte("key")); err != nil {
		t.Fatal(err)
	}
}

func TestSavePrivateRoute(t *testing.T) {
	d, _, _ := moveFixture(t)
	ctx := context.Background()
	route := func() *lb.Route {
		return &lb.Route{Name: "db", Kind: lb.KindTCP, ListenPort: 5433, Enabled: true,
			Backends: []lb.Backend{{Address: "192.168.1.20:5432"}}, Options: lb.Options{Private: true}}
	}

	if _, err := d.SaveRoute(ctx, route(), true); err == nil || !strings.Contains(err.Error(), "network enable") {
		t.Fatalf("network off: %v", err)
	}

	enableNetwork(t, d)
	p, err := d.SaveRoute(ctx, route(), true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Warning, "WireGuard network only") || strings.Contains(p.Warning, "cloud provider") {
		t.Errorf("warning %q", p.Warning)
	}

	outside := route()
	outside.Options.AllowIPs = []string{"203.0.113.7"}
	if _, err := d.SaveRoute(ctx, outside, true); err == nil || !strings.Contains(err.Error(), "isn't on the WireGuard network") {
		t.Errorf("allow outside the network: %v", err)
	}
}

func TestPlanPrivateAppRoutes(t *testing.T) {
	d, _, r := appRoutesFixture(t, "5432,27000-27100")
	r.spec.Routes[0].Options.Private = true
	ctx := context.Background()

	if _, err := d.planAppRoutes(ctx, r.env, r.spec, r.server); err == nil || !strings.Contains(err.Error(), "network enable") {
		t.Fatalf("network off: %v", err)
	}

	enableNetwork(t, d)
	plan, err := d.planAppRoutes(ctx, r.env, r.spec, r.server)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.routes[0].Options.Private || plan.routes[1].Options.Private {
		t.Errorf("routes %+v", plan.routes)
	}
}
