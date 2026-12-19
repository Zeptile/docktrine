package deploy

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
)

// moveFixture is a load balancer side by side with NPM: router npm, NPM
// behind it, and notes/dev with two hostnames on NPM.
func moveFixture(t *testing.T) (*Deployer, *fakeLB, routing) {
	t.Helper()
	d, f, r := routerFixture(t)
	s := lb.DefaultSettings()
	s.NPMHTTP, s.NPMHTTPS = "127.0.0.1:8080", "127.0.0.1:8443"
	if err := d.db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	local, err := d.db.GetServerByName("local")
	if err != nil || local == nil {
		t.Fatal(err)
	}
	local.IngressHost, local.IngressPort = r.server.IngressHost, r.server.IngressPort
	if err := d.db.UpdateServer(local); err != nil {
		t.Fatal(err)
	}
	r.spec.Hostnames = []string{"notes.example.com", "www.notes.example.com"}
	for i, h := range r.spec.Hostnames {
		if err := d.db.SaveProxyHost(r.env.ID, h, int64(i+1)); err != nil {
			t.Fatal(err)
		}
	}
	return d, f, r
}

func move(t *testing.T, d *Deployer, host, to string) *Move {
	t.Helper()
	m, err := d.MoveHostname(context.Background(), host, to, false, true)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestMoveHostnameOneAtATime(t *testing.T) {
	d, f, r := moveFixture(t)

	m := move(t, d, "Notes.Example.com", lb.RouterLB)
	if !m.Changed || !m.Loaded || m.Route != "notes/dev" || m.Hostname != "notes.example.com" {
		t.Fatalf("move %+v", m)
	}
	if got := hostnames(t, d, r.env); !slices.Equal(got, []string{"notes.example.com"}) {
		t.Fatalf("hostnames %v", got)
	}
	routes, _ := d.db.ListLBEnvironmentRoutes(r.env.ID)
	if routes[0].Backends[0].Address != "127.0.0.1:8081" || routes[0].Source != lb.SourceGenerated {
		t.Errorf("route %+v", routes[0])
	}
	if !slices.Equal(f.applied, []string{"move:notes.example.com"}) {
		t.Errorf("applied %v", f.applied)
	}

	// Again: nothing to do
	if m := move(t, d, "notes.example.com", lb.RouterLB); m.Changed {
		t.Errorf("moved twice: %+v", m)
	}
	// The second hostname joins the same route
	move(t, d, "www.notes.example.com", lb.RouterLB)
	if got := hostnames(t, d, r.env); !slices.Equal(got, []string{"notes.example.com", "www.notes.example.com"}) {
		t.Fatalf("hostnames %v", got)
	}

	// Back to NPM, one at a time; the last one removes the route
	move(t, d, "notes.example.com", lb.RouterNPM)
	if got := hostnames(t, d, r.env); !slices.Equal(got, []string{"www.notes.example.com"}) {
		t.Fatalf("hostnames %v", got)
	}
	if m := move(t, d, "www.notes.example.com", lb.RouterNPM); !m.Changed || m.Warning != "" {
		t.Fatalf("move %+v", m)
	}
	if got := hostnames(t, d, r.env); len(got) != 0 {
		t.Fatalf("hostnames %v", got)
	}
	if m := move(t, d, "www.notes.example.com", lb.RouterNPM); m.Changed {
		t.Errorf("moved back twice: %+v", m)
	}
}

func TestMoveHostnameRefusals(t *testing.T) {
	d, f, _ := moveFixture(t)
	ctx := context.Background()
	for _, c := range []struct{ host, to, want string }{
		{"nas.example.com", lb.RouterLB, "import it from NPM first"},
		{"notes.example.com", "traefik", "move to lb or npm"},
	} {
		if _, err := d.MoveHostname(ctx, c.host, c.to, false, true); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s to %s: %v", c.host, c.to, err)
		}
	}

	// Caddy refuses: nothing moved
	f.err = &lb.AdminError{Status: 400, Message: "loading config: bad"}
	if _, err := d.MoveHostname(ctx, "notes.example.com", lb.RouterLB, false, true); err == nil || !strings.Contains(err.Error(), "didn't move") {
		t.Fatalf("refused: %v", err)
	}
	routes, _ := d.db.ListLBRoutes()
	if len(routes) != 0 || len(f.pushed) != 1 {
		t.Fatalf("routes %v, pushed %v", routes, f.pushed)
	}

	// Unreachable: moved, pending
	f.err = &downErr{}
	if m := move(t, d, "notes.example.com", lb.RouterLB); !m.Changed || m.Loaded {
		t.Fatalf("move %+v", m)
	}
	f.err = nil

	// Docktrine's own hostname stays
	if err := d.db.ReplaceLBSystemRoutes(lb.SystemRoutes("docktrine.example.com", "", "127.0.0.1:3000")); err != nil {
		t.Fatal(err)
	}
	if _, err := d.MoveHostname(ctx, "docktrine.example.com", lb.RouterNPM, false, true); err == nil || !strings.Contains(err.Error(), "stays on the load balancer") {
		t.Errorf("system route: %v", err)
	}

	// Without NPM behind, nothing can move back, and with the load
	// balancer off, nothing moves at all
	s, _ := d.db.GetLBSettings()
	s.NPMHTTP, s.NPMHTTPS, s.Router = "", "", lb.RouterLB
	d.db.SaveLBSettings(s)
	if _, err := d.MoveHostname(ctx, "notes.example.com", lb.RouterNPM, false, true); err == nil || !strings.Contains(err.Error(), "nowhere to fall through") {
		t.Errorf("no NPM: %v", err)
	}
	s.Router = lb.RouterNPM
	d.db.SaveLBSettings(s)
	if _, err := d.MoveHostname(ctx, "notes.example.com", lb.RouterLB, false, true); err == nil || !strings.Contains(err.Error(), "is off") {
		t.Errorf("off: %v", err)
	}
}

func TestMoveImportedRoute(t *testing.T) {
	d, _, _ := moveFixture(t)
	r := &lb.Route{Name: "nas", Kind: lb.KindHTTP, Hostnames: []string{"nas.example.com", "files.example.com"},
		Backends: []lb.Backend{{Address: "10.0.0.5:80"}}, TLS: lb.TLSAuto, Source: lb.SourceImported}
	if err := d.db.SaveLBRoute(r); err != nil {
		t.Fatal(err)
	}
	m := move(t, d, "nas.example.com", lb.RouterLB)
	if !m.Changed || m.Route != "nas" || !slices.Equal(m.With, []string{"files.example.com"}) {
		t.Fatalf("move %+v", m)
	}
	if got, _ := d.db.GetLBRoute(r.ID); !got.Enabled {
		t.Fatal("not enabled")
	}
	move(t, d, "files.example.com", lb.RouterNPM)
	if got, _ := d.db.GetLBRoute(r.ID); got.Enabled {
		t.Fatal("still enabled")
	}
}

// While deploys go to NPM, a moved hostname's route follows the deploy,
// and hostnames that weren't moved stay off the load balancer.
func TestNPMDeployKeepsMovedHostnames(t *testing.T) {
	d, f, r := moveFixture(t)
	move(t, d, "notes.example.com", lb.RouterLB)

	r.server.IngressPort = 9090
	router, err := d.router()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := router.(*npmRouter); !ok {
		t.Fatalf("router %T", router)
	}
	change, err := router.Routes(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	routes, _ := d.db.ListLBEnvironmentRoutes(r.env.ID)
	if len(routes) != 1 || !slices.Equal(routes[0].Hostnames, []string{"notes.example.com"}) || routes[0].Backends[0].Address != "127.0.0.1:9090" {
		t.Fatalf("routes %+v", routes)
	}
	if !slices.Contains(f.applied, "deploy:"+itoa(r.deploymentID)) {
		t.Errorf("applied %v", f.applied)
	}
	// The deploy failed: the route is put back
	change.Rollback()
	routes, _ = d.db.ListLBEnvironmentRoutes(r.env.ID)
	if routes[0].Backends[0].Address != "127.0.0.1:8081" {
		t.Errorf("not put back: %+v", routes[0])
	}

	// The hostname is dropped from the manifest: its route goes
	r.spec.Hostnames = []string{"www.notes.example.com"}
	if _, err := router.Routes(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if got := hostnames(t, d, r.env); len(got) != 0 {
		t.Errorf("hostnames %v", got)
	}
}

type downErr struct{}

func (*downErr) Error() string { return "dial unix: connection refused" }

// A hostname's first move takes the options of its environment's http:,
// which NPM never applied: without them an allow list would be missing
// until the next deploy.
func TestMoveHostnameKeepsHTTPOptions(t *testing.T) {
	d, _, r := moveFixture(t)
	spec := *r.spec
	spec.HTTP = &manifest.HTTPOptions{Allow: []string{"203.0.113.0/24"},
		Firewall: &manifest.FirewallOptions{Mode: "block", Exclusions: []manifest.FirewallExclusion{{Rule: 942100}}}}
	dep, err := d.db.CreateDeployment(r.env, &spec, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.db.SetCurrentDeployment(r.env.ID, dep.ID); err != nil {
		t.Fatal(err)
	}
	move(t, d, "notes.example.com", lb.RouterLB)
	move(t, d, "www.notes.example.com", lb.RouterLB)
	routes, _ := d.db.ListLBEnvironmentRoutes(r.env.ID)
	if len(routes) != 1 || !slices.Equal(routes[0].Options.AllowIPs, []string{"203.0.113.0/24"}) ||
		routes[0].Firewall == nil || routes[0].Firewall.Mode != "block" || len(routes[0].Firewall.Exclusions) != 1 {
		t.Errorf("routes %+v", routes)
	}
}
