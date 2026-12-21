package gateway

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// fakeFirewall is the gateway's agent: it records the ports it's asked to
// open, and reports what's bound on the host.
type fakeFirewall struct {
	sets [][]string
	// The services' ports of each set
	services [][]string
	// The private ones of each set
	privates  [][]string
	reports   int
	open      []wgnet.Port
	listening []wgnet.Listener
	// Ports whose rule won't apply
	broken map[string]bool
}

func (f *fakeFirewall) SetPorts(_ context.Context, ports, services []wgnet.Port) (*wgnet.PortsReport, error) {
	var keys, private, kept []string
	for _, p := range services {
		kept = append(kept, p.String())
	}
	f.services = append(f.services, kept)
	for _, p := range ports {
		keys = append(keys, p.String())
		if p.Private {
			private = append(private, p.String())
		}
	}
	f.sets = append(f.sets, keys)
	f.privates = append(f.privates, private)
	f.open = ports
	if len(ports) == 0 {
		return nil, nil
	}
	return f.report(), nil
}

func (f *fakeFirewall) report() *wgnet.PortsReport {
	r := &wgnet.PortsReport{Firewall: wgnet.FirewallIPTables, Listening: f.listening}
	for _, p := range f.open {
		r.Ports = append(r.Ports, wgnet.PortState{Port: p, Open: !f.broken[p.String()]})
	}
	return r
}

func (f *fakeFirewall) Report(context.Context) (*wgnet.PortsReport, error) {
	f.reports++
	return f.report(), nil
}

func (f *fakeFirewall) last() string {
	if len(f.sets) == 0 {
		return "(never)"
	}
	return strings.Join(f.sets[len(f.sets)-1], " ")
}

// bindAdmin is Caddy refusing configs that listen on a port it can't bind.
type bindAdmin struct {
	*fakeAdmin
	cantBind string
}

func (a *bindAdmin) Load(ctx context.Context, config []byte) error {
	ports, _ := lb.ConfigPorts(config)
	if a.cantBind != "" && slices.Contains(ports, a.cantBind) {
		proto, port, _ := strings.Cut(a.cantBind, "/")
		return &lb.AdminError{Status: 400, Message: "loading new config: loading layer4 app module: start: listen " + proto + " :" + port + ": bind: address already in use"}
	}
	return a.fakeAdmin.Load(ctx, config)
}

func addL4(t *testing.T, db *database.DB, name, kind string, port int) *lb.Route {
	r := &lb.Route{Name: name, Kind: kind, ListenPort: port, Backends: []lb.Backend{{Address: "app:7000"}},
		Source: lb.SourceCustom, Enabled: true}
	if err := lb.Validate(r); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveLBRoute(r); err != nil {
		t.Fatal(err)
	}
	return r
}

func alertSubjects(t *testing.T, db *database.DB, kind string) []string {
	alerts, err := db.ListAlerts(false, 0)
	if err != nil {
		t.Fatal(err)
	}
	var subjects []string
	for _, a := range alerts {
		if a.Kind == kind {
			subjects = append(subjects, a.Subject)
		}
	}
	slices.Sort(subjects)
	return subjects
}

func TestNoTCPRoutesTouchNoPorts(t *testing.T) {
	m, db, _, _ := setup(t)
	fw := &fakeFirewall{}
	m.SetFirewall(fw)
	turnOn(t, db)
	addRoute(t, db, "notes.example.com")
	ctx := context.Background()
	for range 3 {
		if err := m.Reconcile(ctx, CauseReconcile); err != nil {
			t.Fatal(err)
		}
		m.updateAlerts()
	}
	// Once, to close whatever a previous run left; never a report
	if len(fw.sets) != 1 || len(fw.sets[0]) != 0 || fw.reports != 0 {
		t.Errorf("sets %v, reports %d", fw.sets, fw.reports)
	}
	st, err := m.Status(ctx)
	if err != nil || st.Ports != nil {
		t.Errorf("status ports %+v (%v)", st.Ports, err)
	}
}

func TestPortsOpenBeforeLoadAndCloseAfter(t *testing.T) {
	m, db, admin, _ := setup(t)
	fw := &fakeFirewall{}
	m.SetFirewall(fw)
	turnOn(t, db)
	ctx := context.Background()
	echo := addL4(t, db, "echo", lb.KindTCP, 7000)
	addL4(t, db, "dns", lb.KindUDP, 7053)
	if err := m.Reconcile(ctx, "route:1"); err != nil {
		t.Fatal(err)
	}
	if fw.last() != "tcp/7000 udp/7053" {
		t.Fatalf("open: %v", fw.sets)
	}
	running, _ := lb.ConfigPorts(admin.running)
	if strings.Join(running, " ") != "tcp/7000 udp/7053" {
		t.Fatalf("running %v", running)
	}
	st, err := m.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Ports) != 2 || st.Ports[0].State != PortOpen || st.Ports[0].Routes[0] != "echo" || st.Firewall != wgnet.FirewallIPTables {
		t.Fatalf("status ports %+v", st.Ports)
	}

	// Deleting a route: its port stays open while the old config runs,
	// and closes once the new one does
	if err := db.DeleteLBRoute(echo.ID); err != nil {
		t.Fatal(err)
	}
	fw.sets = nil
	if err := m.Reconcile(ctx, "route:1"); err != nil {
		t.Fatal(err)
	}
	if len(fw.sets) != 2 || strings.Join(fw.sets[0], " ") != "tcp/7000 udp/7053" || fw.last() != "udp/7053" {
		t.Errorf("sets %v", fw.sets)
	}

	// A rule that won't apply: lb-firewall
	fw.broken = map[string]bool{"udp/7053": true}
	m.updateAlerts()
	if got := alertSubjects(t, db, AlertFirewall); !slices.Equal(got, []string{"udp/7053"}) {
		t.Errorf("lb-firewall %v", got)
	}
	fw.broken = nil
	m.updateAlerts()
	if got := alertSubjects(t, db, AlertFirewall); len(got) != 0 {
		t.Errorf("lb-firewall not resolved: %v", got)
	}

	// Turned off: the ports close
	if err := db.SaveLBSettings(lb.DefaultSettings()); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(ctx, CauseSettings); err != nil {
		t.Fatal(err)
	}
	if fw.last() != "" {
		t.Errorf("still open after turning off: %v", fw.sets)
	}
}

func TestTakenPortLeftOut(t *testing.T) {
	m, db, admin, _ := setup(t)
	fw := &fakeFirewall{listening: []wgnet.Listener{{Protocol: "udp", Port: 53, Address: "127.0.0.53"}, {Protocol: "tcp", Port: 22, Address: "0.0.0.0"}}}
	m.SetFirewall(fw)
	turnOn(t, db)
	ctx := context.Background()
	addL4(t, db, "echo", lb.KindTCP, 7000)
	addL4(t, db, "dns", lb.KindUDP, 53)
	if err := m.Reconcile(ctx, "route:1"); err != nil {
		t.Fatal(err)
	}
	m.updateAlerts()
	running, _ := lb.ConfigPorts(admin.running)
	if strings.Join(running, " ") != "tcp/7000" {
		t.Fatalf("running %v", running)
	}
	for _, set := range fw.sets {
		if slices.Contains(set, "udp/53") {
			t.Errorf("opened a taken port: %v", fw.sets)
		}
	}
	if got := alertSubjects(t, db, AlertPortTaken); !slices.Equal(got, []string{"udp/53"}) {
		t.Fatalf("lb-port-taken %v", got)
	}
	st, _ := m.Status(ctx)
	var dns PortStatus
	for _, p := range st.Ports {
		if p.Port == "udp/53" {
			dns = p
		}
	}
	if dns.State != PortTaken || dns.HeldBy != "127.0.0.53" || !strings.Contains(dns.Message, "DNSStubListener=no") {
		t.Errorf("udp/53: %+v", dns)
	}

	// Freed: it loads and the alert resolves
	fw.listening = nil
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	m.updateAlerts()
	running, _ = lb.ConfigPorts(admin.running)
	if strings.Join(running, " ") != "tcp/7000 udp/53" || fw.last() != "tcp/7000 udp/53" {
		t.Errorf("running %v, open %s", running, fw.last())
	}
	if got := alertSubjects(t, db, AlertPortTaken); len(got) != 0 {
		t.Errorf("not resolved: %v", got)
	}
}

func TestAddressInUseRetry(t *testing.T) {
	m, db, admin, rt := setup(t)
	bind := &bindAdmin{fakeAdmin: admin, cantBind: "tcp/7001"}
	m = New(db, m.opts, bind, rt)
	fw := &fakeFirewall{}
	m.SetFirewall(fw)
	turnOn(t, db)
	ctx := context.Background()
	addL4(t, db, "echo", lb.KindTCP, 7000)
	addL4(t, db, "stale", lb.KindTCP, 7001)
	if err := m.Reconcile(ctx, "route:2"); err != nil {
		t.Fatal(err)
	}
	running, _ := lb.ConfigPorts(admin.running)
	if strings.Join(running, " ") != "tcp/7000" {
		t.Fatalf("running %v", running)
	}
	h := history(t, m)
	if len(h) != 2 || h[1].Accepted == nil || *h[1].Accepted || !*h[0].Accepted {
		t.Fatalf("history %+v", h)
	}
	if fw.last() != "tcp/7000" {
		t.Errorf("open %v", fw.sets)
	}
	// The next loop doesn't try the refused config again
	if err := m.Reconcile(ctx, CauseReconcile); err != nil || len(history(t, m)) != 2 {
		t.Errorf("reconcile: %v, %d versions", err, len(history(t, m)))
	}
}

func TestPrivatePortsOnTheNetworkOnly(t *testing.T) {
	m, db, admin, _ := setup(t)
	fw := &fakeFirewall{}
	m.SetFirewall(fw)
	turnOn(t, db)
	if err := db.CreateNetwork(&wgnet.Network{Endpoint: "wg.example.com", Enabled: true}, []byte("key")); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r := &lb.Route{Name: "db", Kind: lb.KindTCP, ListenPort: 5432, Backends: []lb.Backend{{Address: "10.88.0.18:40000"}},
		Source: lb.SourceCustom, Enabled: true, Options: lb.Options{Private: true}}
	if err := lb.Validate(r); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveLBRoute(r); err != nil {
		t.Fatal(err)
	}
	addL4(t, db, "web", lb.KindTCP, 7000)
	lastPrivate := func() string { return strings.Join(fw.privates[len(fw.privates)-1], " ") }

	if err := m.Reconcile(ctx, "route:1"); err != nil {
		t.Fatal(err)
	}
	if fw.last() != "tcp/5432 tcp/7000" || lastPrivate() != "tcp/5432" {
		t.Fatalf("sets %v, private %v", fw.sets, fw.privates)
	}
	if p, _ := lb.ConfigPrivatePorts(admin.running); strings.Join(p, " ") != "tcp/5432" {
		t.Fatalf("running private ports %v", p)
	}
	st, err := m.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Ports) != 2 || st.Ports[0].Port != "tcp/5432" || !st.Ports[0].Private || st.Ports[0].State != PortOpen || st.Ports[1].Private {
		t.Fatalf("status ports %+v", st.Ports)
	}

	// Going public: open to everyone before the config that wants it
	// loads (nothing is cut), and it stays public
	r.Options.Private = false
	if err := db.SaveLBRoute(r); err != nil {
		t.Fatal(err)
	}
	fw.sets, fw.privates = nil, nil
	if err := m.Reconcile(ctx, "route:1"); err != nil {
		t.Fatal(err)
	}
	for i, p := range fw.privates {
		if len(p) != 0 {
			t.Errorf("set %d kept %v private while going public", i, p)
		}
	}

	// Going private again: public while the public config still runs,
	// closed to the internet once the private one does
	r.Options.Private = true
	if err := db.SaveLBRoute(r); err != nil {
		t.Fatal(err)
	}
	fw.sets, fw.privates = nil, nil
	if err := m.Reconcile(ctx, "route:1"); err != nil {
		t.Fatal(err)
	}
	if len(fw.privates) != 2 || len(fw.privates[0]) != 0 || lastPrivate() != "tcp/5432" {
		t.Errorf("going private: private %v", fw.privates)
	}

	// The network off: nothing could reach it, so it isn't loaded or open
	n, _ := db.GetNetwork()
	n.Enabled = false
	if err := db.UpdateNetwork(n); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(ctx, CauseReconcile); err != nil {
		t.Fatal(err)
	}
	if fw.last() != "tcp/7000" {
		t.Errorf("network off: open %v", fw.last())
	}
	st, _ = m.Status(ctx)
	if len(st.Ports) != 2 || st.Ports[0].State != PortNotLoaded || !st.Ports[0].Private {
		t.Errorf("network off: status %+v", st.Ports)
	}
}

// A private service's port isn't opened: the agent keeps its rules from
// before the config that listens on it loads until after the one without
// it has.
func TestServicePortsKeptAroundLoads(t *testing.T) {
	m, db, admin, _ := setup(t)
	fw := &fakeFirewall{}
	m.SetFirewall(fw)
	turnOn(t, db)
	if err := db.CreateNetwork(&wgnet.Network{Endpoint: "wg.example.com", Enabled: true}, []byte("key")); err != nil {
		t.Fatal(err)
	}
	env, err := db.UpsertEnvironment(&manifest.Spec{App: "db", Environment: "prod", Node: "n1", Image: "postgres"})
	if err != nil {
		t.Fatal(err)
	}
	svc := lb.GeneratedServiceRoute("db", "prod", env.ID, lb.KindTCP, 5432, "10.88.255.254:5432", 20000, "10.88.0.17:40000")
	if _, err := db.ReplaceLBEnvironmentRoutes(env.ID, []lb.Route{svc}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	fw.sets, fw.services = nil, nil
	if err := m.Reconcile(ctx, "deploy:1"); err != nil {
		t.Fatal(err)
	}
	if p, _ := lb.ConfigServicePorts(admin.running); !slices.Equal(p, []string{"tcp/20000"}) {
		t.Fatalf("running services %v", p)
	}
	if len(fw.services) == 0 || !slices.Equal(fw.services[0], []string{"tcp/20000"}) || fw.last() != "" {
		t.Fatalf("before the load: services %v, ports %v", fw.services, fw.sets)
	}

	if _, err := db.ReplaceLBEnvironmentRoutes(env.ID, nil); err != nil {
		t.Fatal(err)
	}
	fw.sets, fw.services = nil, nil
	if err := m.Reconcile(ctx, "destroy:db/prod"); err != nil {
		t.Fatal(err)
	}
	if len(fw.services) != 2 || !slices.Equal(fw.services[0], []string{"tcp/20000"}) || len(fw.services[1]) != 0 {
		t.Errorf("services %v", fw.services)
	}
}
