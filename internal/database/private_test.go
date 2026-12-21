package database

import (
	"errors"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

func testNetwork(t *testing.T, db *DB, cidr string) {
	t.Helper()
	if err := db.CreateNetwork(&wgnet.Network{Endpoint: "wg.example.com", CIDR: cidr}, []byte("x")); err != nil {
		t.Fatal(err)
	}
}

// deployed creates or updates an environment with spec as its last
// successful deploy.
func deployed(t *testing.T, db *DB, spec manifest.Spec) *Environment {
	t.Helper()
	spec.Node, spec.Image = "local", "nginx"
	env, err := db.UpsertEnvironment(&spec)
	if err != nil {
		t.Fatal(err)
	}
	dep, err := db.CreateDeployment(env, &spec, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetCurrentDeployment(env.ID, dep.ID); err != nil {
		t.Fatal(err)
	}
	return env
}

func addNode(t *testing.T, db *DB, name string) (*wgnet.Member, error) {
	t.Helper()
	s := &Server{Name: name, Host: "ssh://root@192.0.2.1"}
	if err := db.CreateServer(s); err != nil {
		t.Fatal(err)
	}
	m := &wgnet.Member{Kind: wgnet.KindNode, ServerID: &s.ID, PublicKey: mustKey(t)}
	return m, db.AddNetworkMember(m)
}

func TestPrivateService(t *testing.T) {
	db, _ := openTestDB(t)
	pg := []manifest.PrivateService{{Port: 5432}}
	shop := deployed(t, db, manifest.Spec{App: "shop-db", Environment: "prod"})
	other := deployed(t, db, manifest.Spec{App: "blog-db", Environment: "prod"})

	if _, err := db.SetPrivateService(shop.ID, pg); !errors.Is(err, ErrNoNetwork) {
		t.Fatal("an address with no network:", err)
	}
	testNetwork(t, db, "")
	if s, err := db.SetPrivateService(shop.ID, nil); s != nil || err != nil {
		t.Fatal("nothing private:", s, err)
	}

	// From the top, below the broadcast address; the same port twice
	s, err := db.SetPrivateService(shop.ID, pg)
	if err != nil || s.Address != "10.88.255.254" || len(s.Ports) != 1 || s.Ports[0] != (PrivatePort{5432, "tcp", 20000}) {
		t.Fatalf("%+v, %v", s, err)
	}
	o, err := db.SetPrivateService(other.ID, []manifest.PrivateService{{Port: 5432}, {Port: 5432, Protocol: "udp"}})
	if err != nil || o.Address != "10.88.255.253" || len(o.Ports) != 2 || o.Ports[0].GatewayPort != 20001 || o.Ports[1].GatewayPort != 20002 {
		t.Fatalf("%+v, %v", o, err)
	}

	// A redeploy keeps what it had, and skips a public route's port
	if err := db.SaveLBRoute(&lb.Route{Name: "game", Kind: lb.KindTCP, ListenPort: 20003, TLS: lb.TLSNone, Source: lb.SourceCustom,
		Backends: []lb.Backend{{Address: "10.0.0.12:7777"}}}); err != nil {
		t.Fatal(err)
	}
	s, err = db.SetPrivateService(shop.ID, []manifest.PrivateService{{Port: 80}, {Port: 5432}})
	if err != nil || s.Address != "10.88.255.254" || s.Ports[0] != (PrivatePort{80, "tcp", 20004}) || s.Ports[1] != (PrivatePort{5432, "tcp", 20000}) {
		t.Fatalf("%+v, %v", s, err)
	}
	// No services left: the ports go, the address stays
	s, err = db.SetPrivateService(shop.ID, nil)
	if err != nil || s.Address != "10.88.255.254" || len(s.Ports) != 0 {
		t.Fatalf("%+v, %v", s, err)
	}
	if list, err := db.ListPrivateServices(); err != nil || len(list) != 2 || list[0].App != "blog-db" || len(list[0].Ports) != 2 || len(list[1].Ports) != 0 {
		t.Fatalf("%+v, %v", list, err)
	}

	// Destroyed, its address isn't the next one given out; its port may be
	if err := db.DeleteEnvironment(other.ID); err != nil {
		t.Fatal(err)
	}
	other = deployed(t, db, manifest.Spec{App: "blog-db", Environment: "prod"})
	if o, err = db.SetPrivateService(other.ID, pg); err != nil || o.Address != "10.88.255.252" || o.Ports[0].GatewayPort != 20000 {
		t.Fatalf("%+v, %v", o, err)
	}

	// Services hold the network's CIDR as members do
	n, _ := db.GetNetwork()
	n.CIDR = "10.99.0.0/16"
	if err := db.UpdateNetwork(n); err == nil || !strings.Contains(err.Error(), "private services") {
		t.Fatal("changed the CIDR under a service:", err)
	}
	// and go with it
	if err := db.DeleteNetwork(); err != nil {
		t.Fatal(err)
	}
	if list, err := db.ListPrivateServices(); err != nil || len(list) != 0 {
		t.Fatalf("left after the network: %+v, %v", list, err)
	}
	testNetwork(t, db, "10.99.0.0/24")
	if s, err = db.SetPrivateService(shop.ID, pg); err != nil || s.Address != "10.99.0.254" {
		t.Fatalf("%+v, %v", s, err)
	}
}

// The smallest network has 15 addresses for nodes and services together.
func TestPrivateServiceSmallRange(t *testing.T) {
	db, _ := openTestDB(t)
	testNetwork(t, db, "192.168.50.0/27")
	pg := []manifest.PrivateService{{Port: 5432}}
	envs := []*Environment{}
	add := func(name string) (*PrivateService, error) {
		env := deployed(t, db, manifest.Spec{App: name, Environment: "prod"})
		envs = append(envs, env)
		return db.SetPrivateService(env.ID, pg)
	}
	seen := map[string]bool{}
	for i := 0; i < 8; i++ {
		s, err := add("db" + string(rune('a'+i)))
		if err != nil || seen[s.Address] {
			t.Fatal(s, err)
		}
		seen[s.Address] = true
		if i < 7 {
			m, err := addNode(t, db, "node"+string(rune('a'+i)))
			if err != nil || seen[m.Address] {
				t.Fatal(m.Address, err)
			}
			seen[m.Address] = true
		}
	}
	if !seen["192.168.50.16"] || !seen["192.168.50.30"] || seen["192.168.50.31"] {
		t.Fatal("outside the range:", seen)
	}

	// Full, for both, and nothing is left behind by the failure
	if _, err := addNode(t, db, "late"); !errors.Is(err, wgnet.ErrNoAddress) {
		t.Fatal("a node in a full network:", err)
	}
	if _, err := add("late"); !errors.Is(err, wgnet.ErrNoAddress) {
		t.Fatal("a service in a full network:", err)
	}
	if list, _ := db.ListPrivateServices(); len(list) != 8 {
		t.Fatal(len(list), "services")
	}

	// A destroyed one's address is given out again, there being no other
	freed, _ := db.GetPrivateService(envs[3].ID)
	if err := db.DeleteEnvironment(envs[3].ID); err != nil {
		t.Fatal(err)
	}
	if s, err := add("last"); err != nil || s.Address != freed.Address {
		t.Fatal(s, err)
	}
}

func TestLinks(t *testing.T) {
	db, _ := openTestDB(t)
	dbProd, shopProd := links.Ref{App: "db", Environment: "prod"}, links.Ref{App: "shop", Environment: "prod"}
	previews := links.Ref{App: "shop", Environment: "preview"}
	deployDB := func(allow ...string) *Environment {
		return deployed(t, db, manifest.Spec{App: "db", Environment: "prod", Private: []manifest.PrivateService{{Port: 5432, Allow: allow}}})
	}
	deployShop := func() *Environment {
		return deployed(t, db, manifest.Spec{App: "shop", Environment: "prod", Uses: []string{"db/prod"}})
	}
	deployPreview := func() *Environment {
		return deployed(t, db, manifest.Spec{App: "shop", Environment: "preview-a", Preview: true, Uses: []string{"db/prod"}})
	}
	// The states of shop/preview-a and shop/prod, as far as they exist
	expect := func(when string, want ...string) {
		t.Helper()
		list, err := db.ListLinks()
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, l := range list {
			got = append(got, l.State)
		}
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Fatalf("%s: %v, want %v", when, got, want)
		}
	}
	set := func(consumer links.Ref, revoked bool) {
		t.Helper()
		if err := db.SetLink(&links.Decision{Consumer: consumer, Provider: dbProd, Revoked: revoked, By: "ana"}); err != nil {
			t.Fatal(err)
		}
	}

	shop := deployShop()
	expect("no provider", "pending")
	if err := db.SetLink(&links.Decision{Consumer: shopProd, Provider: dbProd}); err == nil || !strings.Contains(err.Error(), "no environment db/prod") {
		t.Fatal("granted by no provider:", err)
	}
	provider := deployDB("shop/preview")
	preview := deployPreview()
	expect("previews allowed", "allowed", "pending")

	// A deploy that hasn't succeeded changes nothing
	if _, err := db.CreateDeployment(provider, &manifest.Spec{App: "db", Environment: "prod", Image: "nginx",
		Private: []manifest.PrivateService{{Port: 5432, Allow: []string{"shop/*"}}}}, "test"); err != nil {
		t.Fatal(err)
	}
	expect("a deploy in progress", "allowed", "pending")

	// Live decisions, kept over the provider's deploys
	set(shopProd, false)
	set(previews, true)
	expect("granted and revoked", "revoked", "allowed")
	deployDB("shop/preview")
	expect("provider deployed again", "revoked", "allowed")
	decisions, err := db.ListLinkDecisions()
	if err != nil || len(decisions) != 2 || decisions[1].Consumer != shopProd || decisions[1].Provider != dbProd ||
		decisions[1].Revoked || decisions[1].By != "ana" || decisions[1].At.IsZero() {
		t.Fatalf("%+v, %v", decisions, err)
	}
	set(shopProd, true)
	expect("a grant turned into a revocation", "revoked", "revoked")
	if ok, err := db.ClearLink(previews, dbProd); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := db.ClearLink(previews, dbProd); ok || err != nil {
		t.Fatal("lifted twice:", ok, err)
	}
	expect("lifted", "allowed", "revoked")

	// Destroying the consumer doesn't lift its revocation
	destroy := func(e *Environment) {
		t.Helper()
		if err := db.DeleteEnvironment(e.ID); err != nil {
			t.Fatal(err)
		}
	}
	destroy(shop)
	expect("consumer destroyed", "allowed")
	shop = deployShop()
	expect("and back", "allowed", "revoked")

	// but its grant goes with it; the one for previews with the whole app
	deployDB()
	set(shopProd, false)
	set(previews, false)
	expect("both granted", "allowed", "allowed")
	destroy(shop)
	shop = deployShop()
	expect("a granted consumer back", "allowed", "pending")
	destroy(preview)
	preview = deployPreview()
	expect("a preview back", "allowed", "pending")
	destroy(preview)
	destroy(shop)
	preview = deployPreview()
	expect("the app back", "pending")

	// The provider takes its decisions along
	set(previews, true)
	expect("revoked", "revoked")
	destroy(provider)
	expect("provider destroyed", "pending")
	deployDB("shop/*")
	expect("another provider by that name", "allowed")
	if decisions, _ := db.ListLinkDecisions(); len(decisions) != 0 {
		t.Fatalf("left: %+v", decisions)
	}

	for _, bad := range []links.Ref{{App: "shop"}, {App: "Shop", Environment: "prod"}, dbProd} {
		if err := db.SetLink(&links.Decision{Consumer: bad, Provider: dbProd}); err == nil {
			t.Errorf("took %q", bad)
		}
	}
}
