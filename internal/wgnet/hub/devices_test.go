package hub

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	perm "github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

func TestDevicesExpireAndWarn(t *testing.T) {
	m, db, gw := setup(t)
	ctx := context.Background()
	if _, err := m.Enable(ctx, wgnet.Network{Endpoint: "wg.test"}); err != nil {
		t.Fatal(err)
	}
	alice, _, err := db.CreateUser("alice", "", nil, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	_, key, _ := wgnet.GenerateKey()
	phone, err := db.AddNetworkDevice(alice.ID, "phone", key, false, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	peers := func() []string {
		keys := []string{}
		for _, p := range gw.applied.Peers {
			keys = append(keys, p.PublicKey)
		}
		return keys
	}
	devicesChain := func() bool {
		return slices.ContainsFunc(gw.applied.Firewall, func(c wgnet.Chain) bool { return c.Name == wgnet.ChainDevices })
	}
	if !slices.Contains(peers(), key) || !devicesChain() {
		t.Fatalf("the device isn't on the gateway: %v", peers())
	}
	// Far from expiring: no alert, and never a member alert
	m.networkAlerts(nil, now)
	if alerts, _ := db.ListAlerts(false, 10); len(alerts) != 0 {
		t.Fatalf("alerts: %+v", alerts)
	}

	// Six days left: warned
	soon := phone.ExpiresAt.Add(-6 * 24 * time.Hour)
	m.networkAlerts(nil, soon)
	alerts, _ := db.ListAlerts(false, 10)
	if len(alerts) != 1 || alerts[0].Kind != AlertDevice || alerts[0].Subject != "alice/phone" ||
		alerts[0].Severity != database.AlertWarning || !strings.Contains(alerts[0].Message, "expires in 6 days") {
		t.Fatalf("alerts: %+v", alerts)
	}

	// Past it: the gateway drops the peer, the alert says so
	db.Exec(`UPDATE network_devices SET expires_at = ? WHERE member_id = ?`, now.Add(-time.Minute).UTC(), phone.ID)
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(peers(), key) || devicesChain() {
		t.Fatalf("the expired device is still on the gateway: %v", peers())
	}
	if d, _ := db.GetNetworkDevice(phone.ID); d.Status != wgnet.StatusExpired {
		t.Fatal(d.Status)
	}
	m.networkAlerts(nil, now)
	if alerts, _ := db.ListAlerts(false, 10); len(alerts) != 1 || !strings.Contains(alerts[0].Message, "expired on") {
		t.Fatalf("alerts: %+v", alerts)
	}

	// Renewed: back with the same key, the alert resolved
	if _, err := db.RenewNetworkDevice(phone.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(peers(), key) {
		t.Fatal("not back after renewal")
	}
	m.networkAlerts(nil, now)
	if alerts, _ := db.ListAlerts(false, 10); len(alerts) != 0 {
		t.Fatalf("alerts: %+v", alerts)
	}
	if DeviceAlertOwner("alice/phone") != "alice" {
		t.Error("owner")
	}
}

// A device opens the private services of the environments its owner has
// apps.connect on, by the raw table's RETURN above its DROP and the
// service's ACCEPT; a team removed, a role without it or a suspended owner
// take it away (a suspended owner's device isn't a peer at all).
func TestDeviceAccess(t *testing.T) {
	m, db, gw := setup(t)
	ctx := context.Background()
	if _, err := m.Enable(ctx, wgnet.Network{Endpoint: "wg.test"}); err != nil {
		t.Fatal(err)
	}
	serve := func(app string, port int) string {
		env, err := db.UpsertEnvironment(&manifest.Spec{App: app, Environment: "prod", Node: "n1", Image: "postgres"})
		if err != nil {
			t.Fatal(err)
		}
		svc, err := db.SetPrivateService(env.ID, []manifest.PrivateService{{Port: 5432, Protocol: "tcp"}})
		if err != nil {
			t.Fatal(err)
		}
		r := lb.GeneratedServiceRoute(app, "prod", env.ID, lb.KindTCP, 5432, svc.Address+":5432", port, "10.88.0.17:40000")
		if _, err := db.ReplaceLBEnvironmentRoutes(env.ID, []lb.Route{r}); err != nil {
			t.Fatal(err)
		}
		return svc.Address
	}
	shop, blog := serve("shop", 20000), serve("blog", 20001)
	if _, err := m.SetPorts(ctx, nil, []wgnet.Port{{Protocol: "tcp", Port: 20000}, {Protocol: "tcp", Port: 20001}}); err != nil {
		t.Fatal(err)
	}

	// Someone must manage access, or removing a team is refused
	if _, _, err := db.CreateUser("root", "", []database.NewGrant{{Role: "admin", Scope: "*"}}, nil, "test"); err != nil {
		t.Fatal(err)
	}
	// alice: deployer on shop alone; bob: through a team, everywhere
	alice, _, err := db.CreateUser("alice", "", []database.NewGrant{{Role: "deployer", Scope: "env:shop/prod"}}, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	team, err := db.CreateTeam("ops", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.AddGrant(nil, &team.ID, database.NewGrant{Role: "deployer", Scope: "*"}, "test"); err != nil {
		t.Fatal(err)
	}
	bob, _, err := db.CreateUser("bob", "", nil, []int64{team.ID}, "test")
	if err != nil {
		t.Fatal(err)
	}
	// carol: a role that deploys but doesn't connect
	role, err := db.CreateRole("shipper", "", []perm.Permission{perm.AppsView, perm.AppsDeploy})
	if err != nil {
		t.Fatal(err)
	}
	carol, _, err := db.CreateUser("carol", "", []database.NewGrant{{Role: role.Name, Scope: "*"}}, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	device := func(owner int64, name string) (*database.NetworkDevice, string) {
		_, key, _ := wgnet.GenerateKey()
		d, err := db.AddNetworkDevice(owner, name, key, false, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return d, key
	}
	a, _ := device(alice.ID, "laptop")
	b, bKey := device(bob.ID, "phone")
	c, _ := device(carol.ID, "tablet")

	may := func(dev *database.NetworkDevice, svc string, gwPort int) bool {
		t.Helper()
		raw := hasRule(gw.applied, wgnet.ChainDevices, "-s "+dev.Address+"/32 -d "+svc+"/32 -p tcp --dport 5432 -j RETURN")
		in := hasRule(gw.applied, wgnet.ChainServiceTCP, "-i wg0 -s "+dev.Address+"/32 -p tcp --dport "+strconv.Itoa(gwPort), "ACCEPT")
		if raw != in {
			t.Errorf("%s to %s: raw %v, filter %v", dev.Name, svc, raw, in)
		}
		return raw
	}
	check := func(when string, want map[string][2]bool) {
		t.Helper()
		if err := m.Reconcile(ctx); err != nil {
			t.Fatal(err)
		}
		for _, d := range []*database.NetworkDevice{a, b, c} {
			got := [2]bool{may(d, shop, 20000), may(d, blog, 20001)}
			if got != want[d.Name] {
				t.Errorf("%s: %s may open shop, blog: %v, want %v", when, d.Name, got, want[d.Name])
			}
			// The network's DNS gives it the names of those, and no other
			if names := [2]bool{seesName(gw.applied, d, "prod.shop.internal", shop), seesName(gw.applied, d, "prod.blog.internal", blog)}; names != got {
				t.Errorf("%s: %s sees shop's, blog's names: %v, may open %v", when, d.Name, names, got)
			}
			// Its DROP comes after whatever it may open
			rules := chainRules(gw.applied, wgnet.ChainDevices)
			drop := slices.IndexFunc(rules, func(r []string) bool { return strings.Join(r, " ") == "-s "+d.Address+"/32 -j DROP" })
			for i, r := range rules {
				if r[1] == d.Address+"/32" && r[len(r)-1] == "RETURN" && i > drop {
					t.Errorf("%s: %s's RETURN after its DROP: %v", when, d.Name, rules)
				}
			}
		}
	}
	check("at first", map[string][2]bool{"laptop": {true, false}, "phone": {true, true}, "tablet": {false, false}})

	// The team goes: bob's phone reaches nothing
	if _, err := db.DeleteTeam(team.ID); err != nil {
		t.Fatal(err)
	}
	check("team removed", map[string][2]bool{"laptop": {true, false}})

	// Carol's role gets apps.connect
	if _, err := db.UpdateRole(role.ID, role.Name, "", []perm.Permission{perm.AppsView, perm.AppsDeploy, perm.AppsConnect}, "test"); err != nil {
		t.Fatal(err)
	}
	check("role changed", map[string][2]bool{"laptop": {true, false}, "tablet": {true, true}})

	// Bob back on everything, then suspended: his phone is no peer at all
	if _, err := db.AddGrant(&bob.ID, nil, database.NewGrant{Role: "admin", Scope: "*"}, "test"); err != nil {
		t.Fatal(err)
	}
	check("bob admin", map[string][2]bool{"laptop": {true, false}, "phone": {true, true}, "tablet": {true, true}})
	if _, err := db.SuspendUser(bob.ID, "test", ""); err != nil {
		t.Fatal(err)
	}
	check("bob suspended", map[string][2]bool{"laptop": {true, false}, "tablet": {true, true}})
	if slices.ContainsFunc(gw.applied.Peers, func(p wgnet.Peer) bool { return p.PublicKey == bKey }) ||
		hasRule(gw.applied, wgnet.ChainDevices, "-s "+b.Address+"/32") {
		t.Error("a suspended user's device is still on the gateway")
	}
	if _, err := db.ReinstateUser(bob.ID); err != nil {
		t.Fatal(err)
	}
	check("bob reinstated", map[string][2]bool{"laptop": {true, false}, "phone": {true, true}, "tablet": {true, true}})

	// The environment goes: nobody may open it
	if _, err := db.ReplaceLBEnvironmentRoutes(mustEnv(t, db, "blog").ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetPorts(ctx, nil, []wgnet.Port{{Protocol: "tcp", Port: 20000}}); err != nil {
		t.Fatal(err)
	}
	check("blog gone", map[string][2]bool{"laptop": {true, false}, "phone": {true, false}, "tablet": {true, false}})

	// DNSReady waits for the DNS to listen, and returns at once when it does
	func() {
		short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		start := time.Now()
		m.DNSReady(short)
		if time.Since(start) < 250*time.Millisecond {
			t.Error("DNSReady returned before the DNS listened")
		}
		gw.dnsListening = gw.applied.DNS.Address
		start = time.Now()
		m.DNSReady(ctx)
		if time.Since(start) > 100*time.Millisecond {
			t.Error("DNSReady waited with the DNS listening")
		}
		gw.dnsListening = ""
	}()

	// The agent can't answer on port 53: a warning, until it can
	gw.dnsError = "address already in use"
	for _, want := range []int{1, 0} {
		if err := m.Reconcile(ctx); err != nil {
			t.Fatal(err)
		}
		if err := m.networkAlerts(nil, time.Now()); err != nil {
			t.Fatal(err)
		}
		alerts, _ := db.ListAlerts(false, 10)
		n := 0
		for _, a := range alerts {
			if a.Kind == AlertDNS {
				n++
				if a.Severity != database.AlertWarning || !strings.Contains(a.Message, "address already in use") {
					t.Errorf("DNS alert: %+v", a)
				}
			}
		}
		if n != want {
			t.Errorf("DNS alerts: %d, want %d: %+v", n, want, alerts)
		}
		gw.dnsError = ""
	}
}

// seesName reports whether the gateway's DNS gives dev name, at address.
func seesName(c *wgnet.Config, dev *database.NetworkDevice, name, address string) bool {
	if c.DNS == nil {
		return false
	}
	for _, n := range c.DNS.Names {
		if n.Name == name && n.Address == address && slices.Contains(n.Devices, dev.Address) {
			return slices.Contains(c.DNS.Clients, dev.Address)
		}
	}
	return false
}

func chainRules(c *wgnet.Config, name string) [][]string {
	for _, ch := range c.Firewall {
		if ch.Name == name {
			return ch.Rules
		}
	}
	return nil
}

func mustEnv(t *testing.T, db *database.DB, app string) *database.Environment {
	t.Helper()
	env, err := db.GetEnvironment(app, "prod")
	if err != nil || env == nil {
		t.Fatalf("%s/prod: %v", app, err)
	}
	return env
}

// A managed database is one more thing a device may open, by
// databases.connect on it: by its name and its node, and not by what lets
// someone manage it.
func TestDeviceReachesDatabases(t *testing.T) {
	m, db, gw := setup(t)
	ctx := context.Background()
	if _, err := m.Enable(ctx, wgnet.Network{Endpoint: "wg.test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateManagedDatabase(&database.ManagedDatabase{Name: "shop-db", Engine: "postgresql", Version: "18", Image: "postgres:18", MemoryMB: 1024}, "n1", "v", database.OperationParams{}, "test"); err != nil {
		t.Fatal(err)
	}
	d, err := db.GetManagedDatabase("shop-db")
	if err != nil {
		t.Fatal(err)
	}
	e, err := db.EnsureManagedEndpoint(d.ID, database.EndpointPrimary, 5432)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SetManagedRoutes(d.ID, []lb.Route{lb.DatabaseRoute("shop-db.internal", d.ID, e.Address+":5432", e.GatewayPort, "10.88.0.16:40000")}); err != nil {
		t.Fatal(err)
	}
	role, err := db.CreateRole("dba", "", []perm.Permission{perm.DatabasesView, perm.DatabasesManage})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"db:shop-db": true, "node:n1": true, "db:other-db": false, "node:n2": false, "*": false}
	devices := map[string]*database.NetworkDevice{}
	for scope := range want {
		grant := database.NewGrant{Role: "deployer", Scope: scope}
		if scope == "*" {
			grant.Role = role.Name
		}
		u, _, err := db.CreateUser("u"+strconv.Itoa(len(devices)), "", []database.NewGrant{grant}, nil, "test")
		if err != nil {
			t.Fatal(err)
		}
		_, key, _ := wgnet.GenerateKey()
		if devices[scope], err = db.AddNetworkDevice(u.ID, "laptop", key, false, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	access, err := m.devicesAccess()
	if err != nil {
		t.Fatal(err)
	}
	if access.names[e.Address] != "shop-db.internal" {
		t.Errorf("its name: %q", access.names[e.Address])
	}
	for scope, may := range want {
		if got := slices.Contains(access.reach[e.Address], devices[scope].Address); got != may {
			t.Errorf("with %s: %v, want %v", scope, got, may)
		}
		if got := hasRule(gw.applied, wgnet.ChainDevices, "-s "+devices[scope].Address+"/32 -d "+e.Address+"/32"); got != may {
			t.Errorf("the rule for %s: %v, want %v", scope, got, may)
		}
	}
}
