package deploy

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
)

func appRoutesFixture(t *testing.T, appPorts string) (*Deployer, *fakeLB, routing) {
	t.Helper()
	d, f, r := routerFixture(t)
	s, err := d.db.GetLBSettings()
	if err != nil {
		t.Fatal(err)
	}
	s.AppPorts = appPorts
	if err := d.db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	r.server.Host = "unix:///var/run/docker.sock"
	r.spec.Port = 8080
	r.spec.Routes = []manifest.RouteSpec{
		{Port: 5432, Target: 5432},
		{Port: 27015, Protocol: "udp", Options: manifest.RouteOptions{IdleTimeout: "2m", ProxyProtocol: "v2"}},
	}
	return d, f, r
}

func TestPlanAppRoutesNeedsAppPorts(t *testing.T) {
	d, _, r := appRoutesFixture(t, "")
	_, err := d.planAppRoutes(context.Background(), r.env, r.spec, r.server)
	if err == nil || !strings.Contains(err.Error(), "apps may not take 5432/tcp, 27015/udp") || !strings.Contains(err.Error(), "ask an admin") {
		t.Fatalf("err = %v", err)
	}
}

func TestPlanAppRoutesLocalNode(t *testing.T) {
	d, f, r := appRoutesFixture(t, "5432,27000-27100")
	plan, err := d.planAppRoutes(context.Background(), r.env, r.spec, r.server)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, p := range plan.ports {
		got = append(got, p.Mapping())
	}
	if want := []string{"127.0.0.1:40000:5432", "127.0.0.1:40001:8080/udp"}; !slices.Equal(got, want) {
		t.Fatalf("ports = %v, want %v", got, want)
	}
	if plan.routes[0].Name != "notes-dev-tcp-5432" || plan.routes[1].Options.IdleTimeout == 0 {
		t.Fatalf("routes = %+v", plan.routes)
	}

	// Written with the HTTP route, and kept by the next deploy
	r.l4 = plan.routes
	router, _ := d.router()
	if _, err := router.Routes(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	routes, _ := d.db.ListLBEnvironmentRoutes(r.env.ID)
	if len(routes) != 3 || len(f.applied) != 1 {
		t.Fatalf("routes = %d, applied %v", len(routes), f.applied)
	}
	if hosts := hostnames(t, d, r.env); !slices.Equal(hosts, []string{"notes.example.com"}) {
		t.Fatalf("LBHostnames = %v", hosts)
	}
	r.spec.Routes = r.spec.Routes[1:]
	again, err := d.planAppRoutes(context.Background(), r.env, r.spec, r.server)
	if err != nil {
		t.Fatal(err)
	}
	if again.ports[0].NodePort != 40001 {
		t.Fatalf("the udp route moved to node port %d", again.ports[0].NodePort)
	}

	// Another environment can't take the port, and is told whose it is
	other := &manifest.Spec{App: "shop", Environment: "prod", Node: "local", Image: "shop:1", Port: 5432,
		Routes: []manifest.RouteSpec{{Port: 5432}}}
	env2, err := d.db.UpsertEnvironment(other)
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.planAppRoutes(context.Background(), env2, other, r.server)
	if err == nil || !strings.Contains(err.Error(), `routes: port 5432/tcp: another route has the port; only tcp routes chosen by SNI can share one (notes/dev's route "notes-dev-tcp-5432")`) {
		t.Fatalf("err = %v", err)
	}
	// On another port it gets the next free node port
	other.Routes[0].Port = 27001
	plan2, err := d.planAppRoutes(context.Background(), env2, other, r.server)
	if err != nil {
		t.Fatal(err)
	}
	if plan2.ports[0].NodePort != 40002 {
		t.Fatalf("node port = %d, want 40002", plan2.ports[0].NodePort)
	}
}

func TestPlanAppRoutesNeedsTheNetwork(t *testing.T) {
	d, _, r := appRoutesFixture(t, "5432,27015")
	r.server.Host = "ssh://docktrine@203.0.113.5"
	r.server.Name = "n1"
	_, err := d.planAppRoutes(context.Background(), r.env, r.spec, r.server)
	if err == nil || !strings.Contains(err.Error(), "docktrine network join n1") {
		t.Fatalf("err = %v", err)
	}
}

func TestPlanAppRoutesReservedPort(t *testing.T) {
	d, _, r := appRoutesFixture(t, "1-65535")
	r.spec.Routes = []manifest.RouteSpec{{Port: 22}}
	_, err := d.planAppRoutes(context.Background(), r.env, r.spec, r.server)
	if err == nil || !strings.Contains(err.Error(), "SSH") {
		t.Fatalf("err = %v", err)
	}
}

func TestChangedNodePorts(t *testing.T) {
	route := func(backend string) lb.Route {
		return lb.Route{Kind: lb.KindTCP, Backends: []lb.Backend{{Address: backend}}}
	}
	before := []lb.Route{route("10.88.0.16:40000"), route("127.0.0.1:40000"), {Kind: lb.KindHTTP, Backends: []lb.Backend{{Address: "10.88.0.17:8081"}}}}
	if got := changedNodePorts(before, before); len(got) != 0 {
		t.Fatalf("unchanged: %v", got)
	}
	after := []lb.Route{route("10.88.0.16:40000"), route("10.88.0.17:40000")}
	if got := changedNodePorts(before, after); !slices.Equal(got, []string{"10.88.0.17"}) {
		t.Fatalf("changed = %v", got)
	}
	if got := changedNodePorts(before, nil); !slices.Equal(got, []string{"10.88.0.16"}) {
		t.Fatalf("removed = %v", got)
	}
}

func TestPublishWarnings(t *testing.T) {
	spec := &manifest.Spec{Image: "db:1", Publish: []string{"5432:5432", "8080:80"}}
	got := publishWarnings(spec, "n1", []appPort{{Target: 5432, Protocol: "tcp", ListenPort: 5432}})
	if len(got) != 1 || got[0] != "5432 is still published on n1 at 0.0.0.0:5432; drop it from publish: once clients use the gateway's port 5432" {
		t.Fatalf("warnings = %v", got)
	}
}
