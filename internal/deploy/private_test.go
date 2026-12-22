package deploy

import (
	"context"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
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

// Two private services on 5432 and a public route on 5432: an address and a
// gateway port each, the container published at a node port. Going back to
// a spec without private: (a rollback) takes the route away and keeps the
// address; a destroy takes both.
func TestPlanPrivateServices(t *testing.T) {
	d, _, r := appRoutesFixture(t, "5432")
	ctx := context.Background()
	r.spec.Routes = r.spec.Routes[:1]
	r.spec.Private = []manifest.PrivateService{{Port: 5432, Target: 5433}}

	if _, err := d.planAppRoutes(ctx, r.env, r.spec, r.server); err == nil || !strings.Contains(err.Error(), "network enable") {
		t.Fatalf("network off: %v", err)
	}
	enableNetwork(t, d)
	plan, err := d.planAppRoutes(ctx, r.env, r.spec, r.server)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.routes) != 2 || len(plan.ports) != 2 {
		t.Fatalf("plan %+v", plan)
	}
	svc := plan.routes[1]
	if svc.Name != "notes-dev-private-tcp-5432" || svc.ListenPort != wgnet.FirstServicePort ||
		svc.Options.Service != "10.88.255.254:5432" || svc.Backends[0].Address != "127.0.0.1:40001" {
		t.Fatalf("service route %+v", svc)
	}
	if m := plan.ports[1].Mapping(); m != "127.0.0.1:40001:5433" {
		t.Fatalf("published as %s", m)
	}
	r.l4 = plan.routes
	router, _ := d.router()
	if _, err := router.Routes(ctx, r); err != nil {
		t.Fatal(err)
	}

	// Another environment's service on 5432 has its own address and port
	other := &manifest.Spec{App: "blog-db", Environment: "prod", Node: "local", Image: "postgres", Port: 5432,
		Private: []manifest.PrivateService{{Port: 5432}}}
	env2, err := d.db.UpsertEnvironment(other)
	if err != nil {
		t.Fatal(err)
	}
	plan2, err := d.planAppRoutes(ctx, env2, other, r.server)
	if err != nil {
		t.Fatal(err)
	}
	if s := plan2.routes[0]; s.ListenPort != wgnet.FirstServicePort+1 || s.Options.Service != "10.88.255.253:5432" ||
		s.Backends[0].Address != "127.0.0.1:40002" {
		t.Fatalf("second service %+v", s)
	}

	// Redeployed the same, it keeps its ports
	again, err := d.planAppRoutes(ctx, r.env, r.spec, r.server)
	if err != nil || again.routes[1].ListenPort != svc.ListenPort || again.ports[1].NodePort != 40001 {
		t.Fatalf("again: %+v, %v", again, err)
	}

	// Without private: the route goes, the address stays
	r.spec.Private = nil
	back, err := d.planAppRoutes(ctx, r.env, r.spec, r.server)
	if err != nil || len(back.routes) != 1 {
		t.Fatalf("without private: %+v, %v", back, err)
	}
	if s, err := d.db.GetPrivateService(r.env.ID); err != nil || s == nil || s.Address != "10.88.255.254" || len(s.Ports) != 0 {
		t.Fatalf("after: %+v, %v", s, err)
	}

	// Destroyed: no routes, no address
	if err := router.Remove(ctx, r.env); err != nil {
		t.Fatal(err)
	}
	if err := d.db.DeleteEnvironment(r.env.ID); err != nil {
		t.Fatal(err)
	}
	if s, err := d.db.GetPrivateService(r.env.ID); err != nil || s != nil {
		t.Fatalf("destroyed: %+v, %v", s, err)
	}
	if routes, _ := d.db.ListLBEnvironmentRoutes(r.env.ID); len(routes) != 0 {
		t.Fatalf("routes left: %+v", routes)
	}
}
