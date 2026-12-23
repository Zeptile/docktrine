package gateway

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
)

// countingAdmin is a gateway that reports state.
type countingAdmin struct {
	*fakeAdmin
	state *lb.GatewayState
	old   bool
}

func (a *countingAdmin) State(context.Context) (*lb.GatewayState, error) {
	switch {
	case a.down:
		return nil, &downErr{}
	case a.old:
		return nil, &lb.AdminError{Status: 404, Message: "not found"}
	}
	st := *a.state
	return &st, nil
}

// The config only counts traffic when the running image can.
func TestCountsOnlyWhenTheImageCan(t *testing.T) {
	m, db, admin, _ := setup(t)
	c := &countingAdmin{fakeAdmin: admin, state: &lb.GatewayState{}, old: true}
	m.admin = c
	turnOn(t, db)
	addRoute(t, db, "web.example.com")
	ctx := context.Background()
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(admin.running), lb.TrafficHandler) {
		t.Fatal("an old image was told to count")
	}
	if l := m.Live(ctx); l.State != nil || l.Err != ErrNoTraffic {
		t.Fatalf("old image: %+v", l)
	}
	// Upgraded
	c.old = false
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(admin.running), lb.TrafficHandler) || admin.loads != 2 {
		t.Fatalf("a new image doesn't count (%d loads)", admin.loads)
	}
	if st, err := m.Status(ctx); err != nil || !st.InSync {
		t.Fatalf("not in sync: %+v %v", st, err)
	}
}

// An image without docktrine_tiers refuses a config that names it, so its
// routes run on their main backends until it's updated.
func TestBackupsOnlyWhenTheImageCan(t *testing.T) {
	m, db, admin, _ := setup(t)
	// Reports its state, but says nothing about tiers (v0.3.1)
	c := &countingAdmin{fakeAdmin: admin, state: &lb.GatewayState{}}
	m.admin = c
	turnOn(t, db)
	r := addRoute(t, db, "web.example.com")
	r.Backends = []lb.Backend{{Address: "spare:80", Backup: true}, {Address: "app:80"}}
	if err := db.SaveLBRoute(r); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	check := func(when string, tiers bool) {
		t.Helper()
		if err := m.Reconcile(ctx, CauseReconcile); err != nil {
			t.Fatal(err)
		}
		config := string(admin.running)
		if strings.Contains(config, lb.TiersPolicy) != tiers || strings.Contains(config, "spare:80") != tiers || !strings.Contains(config, "app:80") {
			t.Errorf("%s: want backups %v in\n%s", when, tiers, config)
		}
		// Not a reading from before the change
		m.traffic.at = time.Time{}
		if m.NoBackups(ctx) == tiers {
			t.Errorf("%s: NoBackups is %v", when, tiers)
		}
		if st, err := m.Status(ctx); err != nil || !st.InSync {
			t.Errorf("%s: not in sync: %+v %v", when, st, err)
		}
	}
	check("old image", false)
	c.state.Tiers = true
	check("updated", true)
	c.old = true
	check("an even older image", false)

	// An image that doesn't answer isn't known to be old
	c.down, m.traffic.at = true, time.Time{}
	if m.NoBackups(ctx) {
		t.Error("an unreachable gateway was called too old")
	}
	// The saved order stays
	if saved, _ := db.GetLBRoute(r.ID); !saved.Backends[0].Backup || saved.Backends[1].Backup {
		t.Errorf("saved %+v", saved.Backends)
	}
}

func counters(since time.Time, requests, err5xx uint64) lb.RouteCounters {
	h := make([]uint64, len(lb.LatencyBounds)+1)
	h[5] = requests
	return lb.RouteCounters{Since: since, Requests: requests, Err5xx: err5xx, Latency: h,
		Backends: map[string]lb.BackendCounts{"app:80": {Requests: requests, Err5xx: err5xx}}}
}

func TestTrafficDeltas(t *testing.T) {
	m, db, _, _ := setup(t)
	turnOn(t, db)
	boot, loaded := time.Now().Add(-time.Hour), time.Now().Add(-time.Minute)
	routes := []lb.Route{{ID: 9, Kind: lb.KindUDP, Enabled: true, Backends: []lb.Backend{{Address: "game:1"}}}}
	state := func(at time.Time, traffic map[string]lb.RouteCounters, udp uint64) *lb.GatewayState {
		return &lb.GatewayState{LoadedAt: at, LatencyBounds: lb.LatencyBounds, Traffic: traffic,
			L4: map[string]lb.L4Counters{"udp/game:1": {Connections: udp}}}
	}
	tr := &m.traffic
	now := time.Now()
	add := func(st *lb.GatewayState) { now = now.Add(10 * time.Second); tr.add(st, routes, now) }

	// What was counted before Docktrine started isn't news
	add(state(loaded, map[string]lb.RouteCounters{"1": counters(boot, 100, 5)}, 50))
	if l := tr.live(now); len(l.Routes) != 0 {
		t.Fatalf("first reading: %+v", l.Routes)
	}
	// Growth, and a route that's new since
	add(state(loaded, map[string]lb.RouteCounters{"1": counters(boot, 110, 6), "2": counters(now, 3, 0)}, 52))
	// Caddy restarted: from zero, even past the old count
	add(state(now, map[string]lb.RouteCounters{"1": counters(now, 200, 0), "2": counters(now, 0, 0)}, 60))
	l := tr.live(now)
	if r := l.Routes[1]; r.Requests != 210 || r.Err5xx != 1 || r.Backends["app:80"].Requests != 210 {
		t.Errorf("route 1: %+v", r)
	}
	if r := l.Routes[2]; r.Requests != 3 {
		t.Errorf("route 2: %+v", r)
	}
	if r := l.Routes[9]; r.Connections != 62 || r.Requests != 0 {
		t.Errorf("udp route: %+v", r)
	}
	if p := l.Routes[1].Latency.Quantile(0.95); p == nil || *p < 7.5 || *p > 10 {
		t.Errorf("p95 %v", p)
	}

	// The window moves on; the database has it all, for routes that exist
	if l := tr.live(now.Add(TrafficWindow)); len(l.Routes) != 0 || l.Window != TrafficWindow {
		t.Errorf("after the window: %+v", l)
	}
	if err := m.saveTraffic(now); err != nil {
		t.Fatal(err)
	}
	points, err := db.RouteTraffic(database.AllRoutes, now.Add(-time.Hour), time.Hour)
	if err != nil || len(points) == 0 || points[len(points)-1].Requests != 213 {
		t.Fatalf("all routes: %+v %v", points, err)
	}
}

func TestSharedL4(t *testing.T) {
	r := func(id int64, kind, addr string, on bool) lb.Route {
		return lb.Route{ID: id, Kind: kind, Enabled: on, Backends: []lb.Backend{{Address: addr}}}
	}
	got := lb.SharedL4([]lb.Route{r(1, lb.KindTCP, "a:1", true), r(2, lb.KindTCP, "a:1", true), r(3, lb.KindUDP, "a:1", true),
		r(4, lb.KindTCP, "b:1", true), r(5, lb.KindTCP, "b:1", false), r(6, lb.KindHTTP, "b:1", true)})
	if len(got) != 2 || !got[1] || !got[2] {
		t.Errorf("%v", got)
	}
}

// An image without docktrine_waf refuses a config that names it, so routes
// run without the firewall until it's updated.
func TestFirewallOnlyWhenTheImageCan(t *testing.T) {
	m, db, admin, _ := setup(t)
	// Reports its state, but says nothing about the firewall (v0.3.3)
	c := &countingAdmin{fakeAdmin: admin, state: &lb.GatewayState{}}
	m.admin = c
	turnOn(t, db)
	s, err := db.GetLBSettings()
	if err != nil {
		t.Fatal(err)
	}
	s.Firewall = lb.Firewall{Mode: lb.FirewallDetect}
	if err := db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	addRoute(t, db, "web.example.com")
	ctx := context.Background()
	check := func(when string, waf bool) {
		t.Helper()
		if err := m.Reconcile(ctx, CauseReconcile); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(admin.running), lb.WAFHandler) != waf {
			t.Errorf("%s: want the firewall %v in\n%s", when, waf, admin.running)
		}
		m.traffic.at = time.Time{}
		if m.NoWAF(ctx) == waf {
			t.Errorf("%s: NoWAF is %v", when, waf)
		}
	}
	check("old image", false)
	c.state.WAF = true
	check("updated", true)
	if !m.NoRateLimits(ctx) || m.rateLimits {
		t.Error("an image with the firewall only was taken to have rate limits")
	}
	c.state.RateLimits, m.traffic.at = true, time.Time{}
	m.detectImage(ctx)
	if m.NoRateLimits(ctx) || !m.rateLimits {
		t.Error("an image that says it has rate limits was called too old")
	}
	c.old = true
	check("an even older image", false)
	c.down, m.traffic.at = true, time.Time{}
	if m.NoWAF(ctx) {
		t.Error("an unreachable gateway was called too old")
	}
}
