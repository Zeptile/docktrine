package deploy

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
	_ "github.com/mattn/go-sqlite3"
)

// fakeLB answers Apply with err, or loaded.
type fakeLB struct {
	err             error
	loaded          bool
	synced          time.Time
	applied, pushed []string
	noBackups       bool
	noWAF           bool
	noRateLimits    bool
}

func (f *fakeLB) Apply(_ context.Context, cause string) (bool, error) {
	f.applied = append(f.applied, cause)
	if f.err == nil && f.loaded {
		f.synced = time.Now()
	}
	return f.loaded && f.err == nil, f.err
}
func (f *fakeLB) Push(cause string)   { f.pushed = append(f.pushed, cause) }
func (f *fakeLB) SyncedAt() time.Time { return f.synced }

func (f *fakeLB) NoBackups(context.Context) bool    { return f.noBackups }
func (f *fakeLB) NoWAF(context.Context) bool        { return f.noWAF }
func (f *fakeLB) NoRateLimits(context.Context) bool { return f.noRateLimits }

func routerFixture(t *testing.T) (*Deployer, *fakeLB, routing) {
	t.Helper()
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := lb.DefaultSettings()
	s.Router = lb.RouterLB
	if err := db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	spec := &manifest.Spec{App: "notes", Environment: "dev", Node: "local", Image: "notes:1",
		Hostnames: []string{"Notes.example.com"}}
	env, err := db.UpsertEnvironment(spec)
	if err != nil {
		t.Fatal(err)
	}
	dep, err := db.CreateDeployment(env, spec, "test")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeLB{loaded: true}
	d := New(db, nil, Config{})
	d.SetLoadBalancer(f)
	server := &database.Server{Name: "local", IngressHost: "127.0.0.1", IngressPort: 8081}
	return d, f, routing{env: env, spec: spec, server: server, deploymentID: dep.ID, log: &deployLog{db: db, id: dep.ID}}
}

func hostnames(t *testing.T, d *Deployer, env *database.Environment) []string {
	t.Helper()
	hosts, err := d.LBHostnames(env)
	if err != nil {
		t.Fatal(err)
	}
	return hosts
}

func TestLBRouterLoads(t *testing.T) {
	d, f, r := routerFixture(t)
	router, err := d.router()
	if err != nil {
		t.Fatal(err)
	}
	change, err := router.Routes(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if w := change.Commit(); w != "" {
		t.Errorf("warning %q", w)
	}
	if got := hostnames(t, d, r.env); !slices.Equal(got, []string{"notes.example.com"}) {
		t.Errorf("hostnames %v", got)
	}
	routes, _ := d.db.ListLBEnvironmentRoutes(r.env.ID)
	if routes[0].Backends[0].Address != "127.0.0.1:8081" || routes[0].Name != "notes/dev" {
		t.Errorf("route %+v", routes[0])
	}
	if !slices.Equal(f.applied, []string{"deploy:" + itoa(r.deploymentID)}) {
		t.Errorf("applied %v", f.applied)
	}
	if pending, _ := d.RoutesPending(r.env); pending {
		t.Error("pending after a load")
	}
}

func TestLBRouterUnreachableIsPending(t *testing.T) {
	d, f, r := routerFixture(t)
	f.err = errors.New("dial unix: connection refused")
	router, _ := d.router()
	change, err := router.Routes(context.Background(), r)
	if err != nil {
		t.Fatalf("an unreachable instance failed the deploy: %v", err)
	}
	// A new hostname isn't reachable at all yet
	if w := change.Commit(); !strings.Contains(w, "notes.example.com isn't reachable yet") {
		t.Errorf("warning %q", w)
	}
	if pending, _ := d.RoutesPending(r.env); !pending {
		t.Error("not pending")
	}

	// The same hostname again: pending, but it still serves the old way
	r.deploymentID++
	change, err = router.Routes(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if w := change.Commit(); w != "" {
		t.Errorf("warning for a hostname already routed: %q", w)
	}
	got := ""
	d.db.QueryRow(`SELECT log FROM deployments WHERE id = ?`, r.deploymentID-1).Scan(&got)
	if !strings.Contains(got, "Routes pending") {
		t.Errorf("log %q", got)
	}
}

func TestLBRouterRefusedRestores(t *testing.T) {
	d, f, r := routerFixture(t)
	router, _ := d.router()
	if _, err := router.Routes(context.Background(), r); err != nil {
		t.Fatal(err)
	}

	f.err = &lb.AdminError{Status: 400, Message: "loading config: bad"}
	r.spec.Hostnames = []string{"other.example.com"}
	_, err := router.Routes(context.Background(), r)
	if err == nil || !strings.Contains(err.Error(), "refused the routes for other.example.com") || !strings.Contains(err.Error(), "loading config: bad") {
		t.Fatalf("error %v", err)
	}
	if got := hostnames(t, d, r.env); !slices.Equal(got, []string{"notes.example.com"}) {
		t.Errorf("not restored: %v", got)
	}
	if len(f.pushed) != 1 {
		t.Errorf("pushed %v", f.pushed)
	}
	// Put back as it was, so what runs is still what the routes say
	if pending, _ := d.RoutesPending(r.env); pending {
		t.Error("pending after the routes were put back")
	}
}

func TestLBRouterSameHostnamesChangeNothing(t *testing.T) {
	d, f, r := routerFixture(t)
	router, _ := d.router()
	if _, err := router.Routes(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	before, _ := d.db.ListLBEnvironmentRoutes(r.env.ID)
	// Paused or down: a redeploy with the same hostnames isn't pending
	f.err = errors.New("down")
	if _, err := router.Routes(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	after, _ := d.db.ListLBEnvironmentRoutes(r.env.ID)
	if after[0].ID != before[0].ID || !after[0].UpdatedAt.Equal(before[0].UpdatedAt) {
		t.Errorf("rewritten: %+v then %+v", before[0], after[0])
	}
	if pending, _ := d.RoutesPending(r.env); pending {
		t.Error("pending with nothing changed")
	}
	// A change keeps the ID, but is pending
	r.spec.Hostnames = append(r.spec.Hostnames, "more.example.com")
	if _, err := router.Routes(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	after, _ = d.db.ListLBEnvironmentRoutes(r.env.ID)
	if after[0].ID != before[0].ID {
		t.Errorf("new ID %d, was %d", after[0].ID, before[0].ID)
	}
	if pending, _ := d.RoutesPending(r.env); !pending {
		t.Error("not pending")
	}
}

func TestLBRouterRollbackAndConflicts(t *testing.T) {
	d, _, r := routerFixture(t)
	router, _ := d.router()
	change, err := router.Routes(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	// The deploy failed: a first deploy leaves no route behind
	change.Rollback()
	if got := hostnames(t, d, r.env); len(got) != 0 {
		t.Errorf("left %v", got)
	}

	// Another environment's hostname
	if _, err := router.Routes(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	other, _ := d.db.UpsertEnvironment(&manifest.Spec{App: "shop", Environment: "prod", Node: "local", Image: "shop:1"})
	r2 := r
	r2.env = other
	r2.spec = &manifest.Spec{App: "shop", Environment: "prod", Hostnames: []string{"notes.example.com"}}
	var conflict *lb.ConflictError
	if _, err := router.Routes(context.Background(), r2); !errors.As(err, &conflict) {
		t.Fatalf("error %v", err)
	}

	// No ingress to send to
	r.server = &database.Server{Name: "bare"}
	if _, err := router.Routes(context.Background(), r); err == nil || !strings.Contains(err.Error(), "no ingress_host") {
		t.Fatalf("error %v", err)
	}
	// Docktrine's own port
	r.server = &database.Server{Name: "odd", IngressHost: "127.0.0.1", IngressPort: 3000}
	if _, err := router.Routes(context.Background(), r); err == nil || !strings.Contains(err.Error(), "Docktrine's own port") {
		t.Fatalf("error %v", err)
	}
}

func TestLBRouterRemove(t *testing.T) {
	d, f, r := routerFixture(t)
	router, _ := d.router()
	if _, err := router.Routes(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if err := d.removeRoutes(context.Background(), r.env); err != nil {
		t.Fatal(err)
	}
	if got := hostnames(t, d, r.env); len(got) != 0 {
		t.Errorf("left %v", got)
	}
	if f.applied[len(f.applied)-1] != "destroy:notes/dev" {
		t.Errorf("applied %v", f.applied)
	}
}

func TestRouterFollowsSetting(t *testing.T) {
	d, _, _ := routerFixture(t)
	s, _ := d.db.GetLBSettings()
	s.Router = lb.RouterNPM
	d.db.SaveLBSettings(s)
	if r, _ := d.router(); r == nil {
		t.Fatal("no router")
	} else if _, ok := r.(*npmRouter); !ok {
		t.Errorf("router %T", r)
	}
}

func TestDocktrineListen(t *testing.T) {
	for _, c := range []struct {
		listen, port, host string
		want               int
	}{
		{"", "", "127.0.0.1", 3000},
		{"", "3999", "127.0.0.1", 3999},
		{"127.0.0.1:3000", "", "127.0.0.1", 3000},
		{"0.0.0.0:8080", "3000", "127.0.0.1", 8080},
		{"10.0.0.5:3000", "", "10.0.0.5", 3000},
		{"4000", "", "127.0.0.1", 4000},
	} {
		t.Setenv("DOCKTRINE_LISTEN", c.listen)
		t.Setenv("PORT", c.port)
		if host, port := DocktrineListen(); host != c.host || port != c.want {
			t.Errorf("%q/%q: %s %d", c.listen, c.port, host, port)
		}
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// Once every hostname moved and NPM is gone, its leftover proxy hosts don't
// stop an environment from being destroyed. While NPM may still serve them,
// they do.
func TestRemoveRoutesWithoutNPM(t *testing.T) {
	d, _, r := routerFixture(t)
	if err := d.db.SaveProxyHost(r.env.ID, "notes.example.com", 1); err != nil {
		t.Fatal(err)
	}
	s, _ := d.db.GetLBSettings()
	s.NPMHTTP, s.NPMHTTPS = "127.0.0.1:8080", "127.0.0.1:8443"
	if err := d.db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	if err := d.removeRoutes(context.Background(), r.env); err == nil {
		t.Error("NPM is still behind the load balancer, and its proxy host was forgotten")
	}
	s.NPMHTTP, s.NPMHTTPS = "", ""
	if err := d.db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	if err := d.removeRoutes(context.Background(), r.env); err != nil {
		t.Fatal(err)
	}
	if hosts, _ := d.db.ListProxyHosts(r.env.ID); len(hosts) != 0 {
		t.Errorf("left %v", hosts)
	}
}

func TestRoutesHostnames(t *testing.T) {
	d, _, _ := routerFixture(t)
	if !d.RoutesHostnames() {
		t.Error("the load balancer routes hostnames without NPM")
	}
	s, _ := d.db.GetLBSettings()
	s.Router = lb.RouterNPM
	d.db.SaveLBSettings(s)
	if d.RoutesHostnames() {
		t.Error("the router is npm, and NPM isn't configured")
	}
}
