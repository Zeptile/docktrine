package hub

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// Private hostnames: a device whose owner may connect to the environment
// reaches the gateway's web ports, sees the names at the gateway's address,
// and is in the load balancer's list; a change wakes the load balancer.
func TestPrivateHostnames(t *testing.T) {
	m, db, gw := setup(t)
	ctx := context.Background()
	if _, err := m.Enable(ctx, wgnet.Network{Endpoint: "wg.test"}); err != nil {
		t.Fatal(err)
	}
	env, err := db.UpsertEnvironment(&manifest.Spec{App: "admin", Environment: "prod", Node: "n1", Image: "nginx"})
	if err != nil {
		t.Fatal(err)
	}
	r := lb.GeneratedRoute("admin", "prod", env.ID, []string{"admin.example.com", "*.admin.example.com"}, "10.88.0.17:8080")
	r.Options.Private = true
	if _, err := db.ReplaceLBEnvironmentRoutes(env.ID, []lb.Route{*r}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.CreateUser("root", "", []database.NewGrant{{Role: "admin", Scope: "*"}}, nil, "test"); err != nil {
		t.Fatal(err)
	}
	alice, _, err := db.CreateUser("alice", "", []database.NewGrant{{Role: "deployer", Scope: "env:admin/prod"}}, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	carol, _, err := db.CreateUser("carol", "", []database.NewGrant{{Role: "viewer", Scope: "*"}}, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	device := func(owner int64, name string) *database.NetworkDevice {
		_, key, _ := wgnet.GenerateKey()
		d, err := db.AddNetworkDevice(owner, name, key, false, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	a, c := device(alice.ID, "laptop"), device(carol.ID, "tablet")
	woken := 0
	m.SetOnHostAccess(func() { woken++ })

	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	gwAddr := strings.Split(gw.applied.Interface.Address, "/")[0]
	for _, port := range []string{"-p tcp --dport 80 ", "-p tcp --dport 443 ", "-p udp --dport 443 "} {
		if !hasRule(gw.applied, wgnet.ChainDevices, "-s "+a.Address+"/32 -d "+gwAddr+"/32 "+port+"-j RETURN") {
			t.Errorf("alice's laptop can't reach the gateway's %s", port)
		}
		if hasRule(gw.applied, wgnet.ChainDevices, "-s "+c.Address+"/32 -d "+gwAddr+"/32 "+port) {
			t.Errorf("carol's tablet reaches the gateway's %s without apps.connect", port)
		}
	}
	if !seesName(gw.applied, a, "admin.example.com", gwAddr) || seesName(gw.applied, c, "admin.example.com", gwAddr) {
		t.Error("the private hostname's name is answered to the wrong devices")
	}
	for _, n := range gw.applied.DNS.Names {
		if strings.HasPrefix(n.Name, "*") {
			t.Errorf("a wildcard in DNS: %+v", n)
		}
	}
	access, err := m.PrivateHostAccess()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(access[env.ID], ","); got != a.Address {
		t.Errorf("load balancer's list: %q, want %s", got, a.Address)
	}
	if woken != 1 {
		t.Errorf("load balancer woken %d times, want 1", woken)
	}
	// Nothing changed: not woken again
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if woken != 1 {
		t.Errorf("woken %d times with no change", woken)
	}

	// Alice loses her grant: her laptop reaches nothing, and the load
	// balancer hears of it
	grants, err := db.ListGrants()
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range grants {
		if g.UserID == nil || *g.UserID != alice.ID {
			continue
		}
		if _, err := db.DeleteGrant(g.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if hasRule(gw.applied, wgnet.ChainDevices, "-s "+a.Address+"/32 -d "+gwAddr+"/32 -p tcp --dport 443") {
		t.Error("alice's laptop still reaches 443 after losing her grant")
	}
	if seesName(gw.applied, a, "admin.example.com", gwAddr) {
		t.Error("alice's laptop still sees the name")
	}
	if woken != 2 {
		t.Errorf("woken %d times, want 2", woken)
	}
	if access, _ := m.PrivateHostAccess(); len(access[env.ID]) != 0 {
		t.Errorf("load balancer's list after the grant went: %v", access)
	}
}
