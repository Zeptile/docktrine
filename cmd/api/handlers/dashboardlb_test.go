package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/lb/gateway"
)

func traffic(requests, errs uint64) deploy.RouteTraffic {
	return deploy.RouteTraffic{Measured: true, Seconds: 300, Requests: &requests, Err5xx: &errs}
}

func replica(n int, state string) deploy.BackendState {
	return deploy.BackendState{Address: fmt.Sprintf("10.0.0.%d:80", n), State: state, Node: fmt.Sprintf("n%d", n),
		Replica: &deploy.BackendReplica{Ordinal: n, State: database.ReplicaRunning}}
}

func TestRouteAttention(t *testing.T) {
	shop := &database.Environment{ID: 1, App: "shop", Name: "prod", Replicas: 2}
	envs := map[int64]*database.Environment{1: shop}
	ok, bad := replica(1, deploy.BackendHealthy), replica(2, deploy.BackendUnhealthy)
	asleep := replica(3, deploy.BackendUnhealthy)
	asleep.Replica.Extra = true
	plain := deploy.BackendState{Address: "192.0.2.1:80", State: deploy.BackendUnhealthy, Error: "refused"}
	route := func(id int64, tr deploy.RouteTraffic, b ...deploy.BackendState) deploy.RouteState {
		return deploy.RouteState{ID: id, Name: fmt.Sprintf("r%d", id), Kind: lb.KindHTTP, Backends: b, Traffic: tr}
	}
	short := func(sev string) []database.Alert {
		return []database.Alert{{Kind: deploy.AlertReplicasShort, Subject: "shop/prod", Severity: sev}}
	}
	running := map[int64]*database.Deployment{1: {Status: database.DeploymentRunning}}
	for name, c := range map[string]struct {
		st     deploy.RouteState
		latest map[int64]*database.Deployment
		alerts []database.Alert
		want   string
	}{
		"all well":              {st: route(1, traffic(1000, 49), ok, ok)},
		"a few on a quiet one":  {st: route(1, traffic(4, 4), ok)},
		"not measured":          {st: route(1, deploy.RouteTraffic{}, ok)},
		"many errors":           {st: route(1, traffic(100, 5), ok), want: "warning errors r1 5% of requests fail"},
		"most fail":             {st: route(1, traffic(10, 6), ok), want: "failed errors r1 60% of requests fail"},
		"one of two":            {st: route(1, traffic(0, 0), ok, bad), want: "warning backend r1 1 of 2 backends failing"},
		"all, and one item":     {st: route(2, traffic(10, 10), plain), want: "failed backend r2 its backend is failing"},
		"an extra never counts": {st: route(1, traffic(0, 0), ok, asleep)},
		"during a deploy":       {st: route(1, traffic(0, 0), ok, bad), latest: running},
		"already an alert":      {st: route(1, traffic(0, 0), ok, bad), alerts: short(database.AlertWarning)},
		"alert, but errors too": {st: route(1, traffic(10, 5), ok, bad), alerts: short(database.AlertWarning), want: "failed errors r1 50% of requests fail"},
		"alert says it's down":  {st: route(1, traffic(10, 10), bad), alerts: short(database.AlertCritical)},
		"another app's alert":   {st: route(2, traffic(0, 0), plain), alerts: short(database.AlertCritical), want: "failed backend r2 its backend is failing"},
	} {
		var got []string
		for _, a := range routeAttention([]deploy.RouteState{c.st}, envs, c.latest, c.alerts) {
			got = append(got, strings.Join([]string{a.Severity, a.Kind, a.Subject, a.Title}, " "))
			if a.Link != fmt.Sprintf("#/routes/%d", c.st.ID) || a.Detail == "" {
				t.Errorf("%s: %+v", name, a)
			}
		}
		if strings.Join(got, "\n") != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

// A route on its backups is one item, and a backup that's down while the
// main ones work comes after everything else.
func TestBackupAttention(t *testing.T) {
	yes, no := true, false
	b := func(n int, state string, backup bool) deploy.BackendState {
		return deploy.BackendState{Address: fmt.Sprintf("192.0.2.%d:80", n), State: state, Backup: backup}
	}
	up, down := deploy.BackendHealthy, deploy.BackendUnhealthy
	st := func(on *bool, m1, m2, spare string) deploy.RouteState {
		return deploy.RouteState{ID: 1, Name: "nas", OnBackups: on, Backends: []deploy.BackendState{b(9, spare, true), b(1, m1, false), b(2, m2, false)}}
	}
	old := st(&no, down, down, deploy.BackendUnknown)
	old.BackupsUnused = deploy.BackupsUnused
	errs := st(&yes, down, down, up)
	errs.Traffic = traffic(10, 6)
	quiet := st(&no, up, up, down)
	quiet.Traffic = traffic(100, 10)
	for name, c := range map[string]struct {
		st   deploy.RouteState
		want string
		// in the detail, and not in it
		says, not string
	}{
		"all up":                 {st: st(&no, up, up, up)},
		"one main down":          {st(&no, down, up, up), "warning backend 1 of 2 main backends failing", "192.0.2.1:80", "Backups"},
		"on its backups":         {st(&yes, down, down, up), "warning on-backups running on its backups", "192.0.2.1:80, 192.0.2.2:80", "192.0.2.9"},
		"everything down":        {st(&no, down, down, down), "failed backend every backend is failing", "Backups failing: 192.0.2.9:80.", "aren't used"},
		"backups not known yet":  {st(nil, down, down, deploy.BackendUnknown), "warning backend every main backend is failing", "192.0.2.2:80", "aren't used"},
		"backups not used":       {old, "failed backend every main backend is failing", "image is too old", "192.0.2.9"},
		"only the backup":        {st(&no, up, up, down), "warning backup-backend its backup backend is failing", "192.0.2.9:80", "192.0.2.1"},
		"on them, with errors":   {errs, "failed on-backups running on its backups", "6 of 10 requests", "192.0.2.9"},
		"the backup, and errors": {quiet, "warning errors 10% of requests fail", "192.0.2.9:80", "192.0.2.1"},
	} {
		items := routeAttention([]deploy.RouteState{c.st}, nil, nil, nil)
		if c.want == "" {
			if len(items) != 0 {
				t.Errorf("%s: %+v", name, items)
			}
			continue
		}
		if len(items) != 1 {
			t.Errorf("%s: %d items: %+v", name, len(items), items)
			continue
		}
		a := items[0]
		if got := a.Severity + " " + a.Kind + " " + a.Title; got != c.want || a.Link != "#/routes/1" || a.Subject != "nas" {
			t.Errorf("%s: %+v, want %s", name, a, c.want)
		}
		if !strings.Contains(a.Detail, c.says) || strings.Contains(a.Detail, c.not) {
			t.Errorf("%s: %q", name, a.Detail)
		}
	}

	routes := routeAttention([]deploy.RouteState{st(&no, up, up, down), st(&yes, down, down, up)}, nil, nil, nil)
	d := &Dashboard{Backups: []DashboardBackup{{App: "shop", Env: "prod"}}}
	var kinds []string
	for _, a := range attention(d, nil, nil, routes, time.Now()) {
		kinds = append(kinds, a.Kind)
	}
	if got := strings.Join(kinds, " "); got != "on-backups backup backup-backend" {
		t.Errorf("order: %s", got)
	}
}

func TestBackendsAndShortRoutes(t *testing.T) {
	envs := map[int64]*database.Environment{
		1: {ID: 1, App: "shop", Name: "prod", Replicas: 3},
		2: {ID: 2, App: "blog", Name: "prod", Replicas: 1},
	}
	lost := deploy.BackendState{State: deploy.BackendUnknown, Node: "n3", Replica: &deploy.BackendReplica{Ordinal: 3, State: database.ReplicaRunning, Lost: true}}
	states := []deploy.RouteState{
		{ID: 1, Backends: []deploy.BackendState{replica(1, deploy.BackendHealthy), replica(2, deploy.BackendUnhealthy), lost}},
		{ID: 2, Backends: []deploy.BackendState{replica(1, deploy.BackendNotChecked)}},
	}
	if c := countBackends(states); *c != (DashboardBackends{Healthy: 1, Checked: 3, NotChecked: 1}) {
		t.Errorf("%+v", c)
	}
	s := shortRoutes(states, envs)
	if len(s) != 1 || s[0] != (DashboardShort{RouteID: 1, App: "shop", Env: "prod", Serving: 1, Wanted: 3}) {
		t.Errorf("%+v", s)
	}
}

func TestNextCertificate(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	next, missing := nextCertificate([]lb.ServedCertificate{
		{Hostname: "a", NotBefore: now.Add(-10 * day), NotAfter: now.Add(80 * day)},
		{Hostname: "b", NotBefore: now.Add(-80 * day), NotAfter: now.Add(10 * day)},
		{Hostname: "c", Missing: true},
	}, now)
	if missing != 1 || next == nil || next.Hostname != "b" || !next.Expiring {
		t.Errorf("%+v, %d missing", next, missing)
	}
	if next, _ := nextCertificate(nil, now); next != nil {
		t.Errorf("%+v", next)
	}
}

func TestDashboardTraffic(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := &Handler{db: db}
	now := time.Now().UTC()
	none, err := h.dashboardTraffic(nil, now)
	if err != nil || len(none.Hours) != 24 || none.Total.Requests != nil || none.Hours[23].Requests != nil {
		t.Fatalf("unmeasured: %+v %v", none, err)
	}
	routes := []lb.Route{}
	counts := map[int64]lb.Traffic{}
	var all lb.Traffic
	for i := 1; i <= 7; i++ {
		routes = append(routes, lb.Route{ID: int64(i), Name: fmt.Sprintf("r%d", i), Kind: lb.KindHTTP})
		tr := lb.Traffic{Requests: uint64(i * 10), Err5xx: uint64(i)}
		counts[int64(i)] = tr
		all.Add(tr)
	}
	routes = append(routes, lb.Route{ID: 8, Name: "db", Kind: lb.KindTCP})
	counts[8] = lb.Traffic{Connections: 9000}
	counts[database.AllRoutes] = all
	if err := db.AddRouteTraffic(now, counts); err != nil {
		t.Fatal(err)
	}
	got, err := h.dashboardTraffic(routes, now)
	if err != nil {
		t.Fatal(err)
	}
	if *got.Total.Requests != 280 || *got.Total.Err5xx != 28 || *got.Hours[23].Requests != 280 || got.Hours[22].Requests != nil {
		t.Errorf("%+v", got)
	}
	if len(got.Busiest) != 5 || got.Busiest[0] != (DashboardRoute{ID: 7, Name: "r7", Requests: 70, Err5xx: 7}) {
		t.Errorf("busiest %+v", got.Busiest)
	}
	if len(got.Blocked) != 24 || got.BlockedTotal != 0 {
		t.Errorf("blocked %v %d", got.Blocked, got.BlockedTotal)
	}

	// Blocked requests by hour and route: one that matched two rules
	// counts once; logged ones don't count
	ev := func(seq uint64, id string, at time.Time, blocked bool) lb.WAFEvent {
		return lb.WAFEvent{Seq: seq, Time: at, RequestID: id, Route: "7", Client: "203.0.113.9", Method: "GET",
			Host: "r7", Path: "/", RuleID: 942100 + int(seq), Message: "SQL Injection", Blocked: blocked}
	}
	events := []lb.WAFEvent{ev(1, "a", now.Add(-time.Hour), true), ev(2, "b", now, true), ev(3, "b", now, true), ev(4, "c", now, false)}
	if _, err := db.AddWAFEvents("gateway", database.WAFEventCursor{Started: now, Seq: 4}, events, nil); err != nil {
		t.Fatal(err)
	}
	got, err = h.dashboardTraffic(routes, now)
	if err != nil {
		t.Fatal(err)
	}
	if got.BlockedTotal != 2 || got.Blocked[23] != 1 || got.Blocked[22] != 1 || got.Busiest[0].Blocked != 2 || got.Busiest[1].Blocked != 0 {
		t.Errorf("blocked %v %d, busiest %+v", got.Blocked, got.BlockedTotal, got.Busiest)
	}
}

// The firewall's open alerts are items, linked to their events.
func TestWAFAttention(t *testing.T) {
	alerts := []database.Alert{
		{Kind: gateway.AlertWAFBlocks, Subject: "web", Message: "The firewall blocked 40 requests"},
		{Kind: gateway.AlertWAFBlocks, Subject: "gone", Message: "m"},
		{Kind: gateway.AlertWAFClient, Subject: "2001:db8::1", Message: "on 6 routes"},
		{Kind: gateway.AlertCertMissing, Subject: "web.example.com"},
		{Kind: gateway.AlertWAFSuggestion, Subject: "web", Message: "rule 911100"},
	}
	got := wafAttention(alerts, []lb.Route{{ID: 3, Name: "web"}})
	want := []Attention{
		{"warning", "blocks", "web", "is blocking many more requests than usual", "The firewall blocked 40 requests", "#/firewall?route=3&action=blocked&window=1h"},
		{"warning", "blocks", "gone", "is blocking many more requests than usual", "m", "#/firewall?action=blocked&window=1h"},
		{"warning", "waf-client", "2001:db8::1", "sets off the firewall on many routes", "on 6 routes", "#/firewall?client=2001%3Adb8%3A%3A1&window=1h&by=route"},
		{"warning", "waf-suggestion", "web", "refuses what looks like the app's own requests", "rule 911100", "#/firewall?route=3&action=blocked&window=7d&by=rule"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("%+v", got)
	}
}

// fakeGateway is a gateway whose second backend of route "nas" is down.
type fakeGateway struct {
	state  *lb.GatewayState
	config []byte
}

func (g *fakeGateway) Load(_ context.Context, config []byte) error { g.config = config; return nil }
func (g *fakeGateway) Config(context.Context) ([]byte, error)      { return g.config, nil }
func (g *fakeGateway) State(context.Context) (*lb.GatewayState, error) {
	if g.state == nil {
		return nil, errors.New("connection refused")
	}
	return g.state, nil
}
func (g *fakeGateway) Ensure(context.Context) (bool, error) { return false, nil }
func (g *fakeGateway) Inspect(context.Context) (string, string, error) {
	return "lb:test", "running", nil
}
func (g *fakeGateway) Stop(context.Context) (bool, error) { return false, nil }
func (g *fakeGateway) Kept() string                       { return "" }

func TestDashboardLoadBalancer(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	g := &fakeGateway{}
	h := &Handler{db: db, deployer: deploy.New(db, nil, deploy.Config{})}
	h.SetLoadBalancer(gateway.New(db, gateway.Options{InstanceName: "gateway"}, g, g))
	ctx := context.Background()

	// Off: no card
	d, err := h.dashboard(ctx, time.Now().UTC())
	if err != nil || d.LoadBalancer != nil {
		t.Fatalf("off: %+v %v", d, err)
	}

	s := lb.DefaultSettings()
	s.Router = lb.RouterLB
	if err := db.SaveLBSettings(s); err != nil {
		t.Fatal(err)
	}
	r := &lb.Route{Name: "nas", Kind: lb.KindHTTP, Hostnames: []string{"nas.example.com"}, Source: lb.SourceCustom, Enabled: true, TLS: lb.TLSAuto,
		Backends: []lb.Backend{{Address: "192.0.2.1:80"}, {Address: "192.0.2.2:80"}}}
	r.Options.Health = &lb.Health{Path: "/up"}
	if err := db.SaveLBRoute(r); err != nil {
		t.Fatal(err)
	}

	// The gateway doesn't answer: its backends are unknown, not failing
	d, err = h.dashboard(ctx, time.Now().UTC())
	if err != nil || d.LoadBalancer == nil || d.LoadBalancer.Backends != nil || d.LoadBalancer.Short != nil || len(d.Attention) != 0 {
		t.Fatalf("unreachable: %+v %v", d, err)
	}

	id := fmt.Sprint(r.ID)
	g.state = &lb.GatewayState{
		Traffic: map[string]lb.RouteCounters{id: {}},
		Proxies: map[string][]lb.ProxyBackend{id: {{Address: "192.0.2.1:80", Healthy: true}, {Address: "192.0.2.2:80"}}},
	}
	// A manager of its own, since a reading is kept for a moment
	h.SetLoadBalancer(gateway.New(db, gateway.Options{InstanceName: "gateway"}, g, g))
	d, err = h.dashboard(ctx, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if b := d.LoadBalancer.Backends; b == nil || *b != (DashboardBackends{Healthy: 1, Checked: 2}) || d.LoadBalancer.Mode != "live" || d.LoadBalancer.Routes != 1 {
		t.Errorf("%+v", d.LoadBalancer)
	}
	if len(d.Attention) != 1 || d.Attention[0].Title != "1 of 2 backends failing" || !strings.Contains(d.Attention[0].Detail, "192.0.2.2:80") {
		t.Errorf("%+v", d.Attention)
	}
}
