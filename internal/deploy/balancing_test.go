package deploy

import (
	"context"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
)

// balancingFixture is a deployed environment with two replicas and its
// route on the load balancer, as a deploy of docktrine.yaml left them.
func balancingFixture(t *testing.T) (*Deployer, *fakeLB, routing) {
	t.Helper()
	d, f, r := routerFixture(t)
	spec := *r.spec
	spec.Replicas, spec.Port, spec.Healthcheck = 2, 8080, "/healthz"
	spec.Nodes, spec.Node = []string{"local", "n2"}, "local"
	spec.HTTP = &manifest.HTTPOptions{Balance: "least_conn"}
	r.spec = &spec
	n2 := &database.Server{Name: "n2", IngressHost: "10.0.0.2", IngressPort: 8081}
	r.servers, r.file = []*database.Server{r.server, n2}, true
	dep, err := d.db.CreateDeployment(r.env, r.spec, "test")
	if err != nil {
		t.Fatal(err)
	}
	r.deploymentID = dep.ID
	routeWith(t, d, r)
	if err := d.db.SetDeployedFile(r.env.ID, dep.ID); err != nil {
		t.Fatal(err)
	}
	finished(t, d, dep.ID)
	r.env = env(t, d, r)
	return d, f, r
}

// finished marks every deployment up to id done, as a deploy that ended.
func finished(t *testing.T, d *Deployer, id int64) {
	t.Helper()
	for i := int64(1); i <= id; i++ {
		if err := d.db.SetDeploymentStatus(i, database.DeploymentSucceeded, ""); err != nil {
			t.Fatal(err)
		}
	}
}

func env(t *testing.T, d *Deployer, r routing) *database.Environment {
	t.Helper()
	e, err := d.db.GetEnvironment(r.env.App, r.env.Name)
	if err != nil || e == nil {
		t.Fatal(err)
	}
	return e
}

// routeWith writes the environment's routes as a deploy (or a rollback, a
// scale, a replaced replica, with r.file false) does.
func routeWith(t *testing.T, d *Deployer, r routing) {
	t.Helper()
	router, err := d.router()
	if err != nil {
		t.Fatal(err)
	}
	c, err := router.Routes(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	c.Commit()
}

func httpRoute(t *testing.T, d *Deployer, r routing) lb.Route {
	t.Helper()
	route, err := d.EnvironmentRoute(env(t, d, r))
	if err != nil || route == nil {
		t.Fatalf("no route: %v", err)
	}
	return *route
}

func TestSetBalancing(t *testing.T) {
	d, f, r := balancingFixture(t)
	ctx := context.Background()

	got, err := d.Balancing(r.env)
	if err != nil || len(got.Keys) != 0 || got.Settings.Balance != "least_conn" || got.Settings.Sticky != "off" || got.YAML != "" {
		t.Fatalf("as deployed: %+v %v", got, err)
	}

	// A dry run changes nothing
	p, err := d.SetBalancing(ctx, r.env, []byte(`{"sticky": "cookie", "max_requests": 50, "health": {"interval": "5s"}}`), "ann", true)
	if err != nil {
		t.Fatal(err)
	}
	if p.Action != "update" || strings.Join(p.Keys, ",") != "sticky,max_requests,health.interval" ||
		p.Route.Options.Sticky != lb.StickyCookie || p.Route.Options.MaxRequests != 50 || p.Before.Options.Sticky != "" {
		t.Fatalf("dry run: %+v", p)
	}
	for _, want := range []string{"environments:\n  dev:\n", "health:\n      interval: 5s", "http:\n      sticky: cookie\n      max_requests: 50"} {
		if !strings.Contains(p.YAML, want) {
			t.Errorf("yaml has no %q:\n%s", want, p.YAML)
		}
	}
	if env(t, d, r).Balancing != nil || httpRoute(t, d, r).Options.Sticky != "" {
		t.Fatal("a dry run saved something")
	}

	// For real: saved, the route changes and loads
	applied := len(f.applied)
	if p, err = d.SetBalancing(ctx, r.env, []byte(`{"sticky": "cookie", "max_requests": 50, "health": {"interval": "5s"}}`), "ann", false); err != nil {
		t.Fatal(err)
	}
	if !p.Loaded || len(f.applied) != applied+1 || f.applied[applied] != RouteCause(p.RouteID) {
		t.Fatalf("not loaded: %+v %v", p, f.applied)
	}
	route := httpRoute(t, d, r)
	if o := route.Options; o.Sticky != lb.StickyCookie || o.MaxRequests != 50 || o.Balance != lb.BalanceLeastConn ||
		o.Health.Path != "/healthz" || o.Health.Interval != lb.Duration(5e9) {
		t.Fatalf("route: %+v", route.Options)
	}
	e := env(t, d, r)
	if e.Balancing == nil || e.Balancing.By != "ann" || e.Balancing.Settings.Sticky != "cookie" || e.Balancing.Settings.Balance != "" {
		t.Fatalf("saved: %+v", e.Balancing)
	}

	// The same again changes nothing; null puts back the file's value
	if p, _ = d.SetBalancing(ctx, e, []byte(`{"sticky": "cookie"}`), "bob", false); p.Action != "none" {
		t.Errorf("same again: %s", p.Action)
	}
	if p, err = d.SetBalancing(ctx, e, []byte(`{"sticky": null, "max_requests": null, "health": {"interval": null}}`), "bob", false); err != nil || len(p.Keys) != 0 {
		t.Fatalf("back to the file: %+v %v", p, err)
	}
	if env(t, d, r).Balancing != nil || httpRoute(t, d, r).Options.Sticky != "" {
		t.Fatal("back to the file should drop the change")
	}
}

func TestSetBalancingRefuses(t *testing.T) {
	d, _, r := balancingFixture(t)
	for patch, want := range map[string]string{
		`{"sticky": "sometimes"}`:           "http.sticky",
		`{"balance": "fastest"}`:            "http.balance",
		`{"replicas": 3}`:                   "scaling",
		`{"health": {"path": "/up"}}`:       "healthcheck:",
		`{"health": {"fall": 11}}`:          "health.fall",
		`{"drain": "1h"}`:                   "drain",
		`{"max_requests": -1}`:              "max_requests",
		`{"retries": {"methods": ["get"]}}`: "http.retries.methods",
		`{"retries": {"duration": "2m"}}`:   "http.retries.duration",
		`[]`:                                "expected an object",
		`{"weight": 2}`:                     "not one of",
	} {
		if _, err := d.SetBalancing(context.Background(), r.env, []byte(patch), "ann", true); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", patch, err, want)
		}
	}
}

// What changed stays through everything that writes the routes again but
// a deploy of docktrine.yaml, and through a restart.
func TestBalancingKept(t *testing.T) {
	d, _, r := balancingFixture(t)
	if _, err := d.SetBalancing(context.Background(), r.env, []byte(`{"sticky": "client_ip", "drain": "30s"}`), "ann", false); err != nil {
		t.Fatal(err)
	}
	sticky := func() string { return httpRoute(t, d, r).Options.Sticky }

	// A rollback, a scale or a replaced replica: routes written again from
	// a deployment's spec, not the file
	again := r
	again.file = false
	routeWith(t, d, again)
	if sticky() != lb.StickyClientIP {
		t.Fatalf("lost by writing the routes again: %q", sticky())
	}
	if err := d.db.SetCurrentDeployment(r.env.ID, r.deploymentID); err != nil || env(t, d, r).Balancing == nil {
		t.Fatalf("lost by a deploy that isn't the file's: %v", err)
	}
	// Scale and rollback drain with it too
	run := d.newReplicaRun(r.env, &database.Deployment{Spec: r.spec}, &Schedule{}, r.log)
	if got := d.balancedSpec(run.dep.Spec).Drain; got != "30s" {
		t.Errorf("drain: %q", got)
	}

	// A restart: everything is in the database
	d2 := New(d.db, nil, Config{})
	d2.SetLoadBalancer(&fakeLB{loaded: true})
	if p, err := d2.Balancing(env(t, d2, r)); err != nil || strings.Join(p.Keys, ",") != "sticky,drain" {
		t.Fatalf("after a restart: %+v %v", p, err)
	}

	// The file's next deploy goes back to it, routes and settings
	routeWith(t, d, r)
	if err := d.db.SetDeployedFile(r.env.ID, r.deploymentID); err != nil {
		t.Fatal(err)
	}
	if sticky() != "" || env(t, d, r).Balancing != nil {
		t.Fatalf("a deploy of the file should drop it: %q %+v", sticky(), env(t, d, r).Balancing)
	}
}

// A change the load balancer refuses is put back, settings and route.
func TestSetBalancingRefusedByLB(t *testing.T) {
	d, f, r := balancingFixture(t)
	f.err = &lb.AdminError{Status: 400, Message: "no"}
	if _, err := d.SetBalancing(context.Background(), r.env, []byte(`{"sticky": "cookie"}`), "ann", false); err == nil {
		t.Fatal("should fail")
	}
	if env(t, d, r).Balancing != nil || httpRoute(t, d, r).Options.Sticky != "" {
		t.Fatal("not put back")
	}
	// Unreachable: kept, pending
	f.err = context.DeadlineExceeded
	p, err := d.SetBalancing(context.Background(), r.env, []byte(`{"sticky": "cookie"}`), "ann", false)
	if err != nil || p.Loaded || env(t, d, r).Balancing == nil {
		t.Fatalf("pending: %+v %v", p, err)
	}
}

// One replica: kept for later, the route as before.
func TestBalancingOneReplica(t *testing.T) {
	d, _, r := routerFixture(t)
	spec := *r.spec
	spec.Port = 8080
	r.spec, r.file = &spec, true
	dep, err := d.db.CreateDeployment(r.env, r.spec, "test")
	if err != nil {
		t.Fatal(err)
	}
	routeWith(t, d, r)
	d.db.SetDeployedFile(r.env.ID, dep.ID)
	finished(t, d, dep.ID)
	p, err := d.SetBalancing(context.Background(), env(t, d, r), []byte(`{"balance": "first"}`), "ann", false)
	if err != nil || httpRoute(t, d, r).Options.Balancing() || !strings.Contains(strings.Join(p.Notes, " "), "one replica") {
		t.Fatalf("%+v %v", p, err)
	}
	if e := env(t, d, r); e.Balancing == nil || e.Balancing.Settings.Balance != "first" {
		t.Fatalf("not kept: %+v", e.Balancing)
	}
}
