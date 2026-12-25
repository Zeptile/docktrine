package hub

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// hasRule says whether the config's chain has a rule with all of parts.
func hasRule(c *wgnet.Config, chain string, parts ...string) bool {
	for _, ch := range c.Firewall {
		if ch.Name != chain {
			continue
		}
		for _, r := range ch.Rules {
			line := strings.Join(r, " ")
			if !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(line, p) }) {
				return true
			}
		}
	}
	return false
}

// A service's rules are on the gateway while its route exists or Caddy
// still listens on its port; its port is never opened in the firewall. Its
// replica's node port is the node's Published, not a route's.
func TestGatewayServices(t *testing.T) {
	m, db, agent := setup(t)
	ctx := context.Background()
	if _, err := m.Enable(ctx, wgnet.Network{Endpoint: "wg.example.com"}); err != nil {
		t.Fatal(err)
	}
	env, err := db.UpsertEnvironment(&manifest.Spec{App: "db", Environment: "prod", Node: "n1", Image: "postgres"})
	if err != nil {
		t.Fatal(err)
	}
	svc := lb.GeneratedServiceRoute("db", "prod", env.ID, lb.KindTCP, 5432, "10.88.255.254:5432", 20000, "10.88.0.17:40000")
	svc.Backends = append(svc.Backends, lb.Backend{Address: "127.0.0.1:40001"})
	public := lb.GeneratedL4Route("db", "prod", env.ID, lb.KindTCP, 5432, "10.88.0.17:40002", "", nil, lb.Options{})
	if _, err := db.ReplaceLBEnvironmentRoutes(env.ID, []lb.Route{svc, public}); err != nil {
		t.Fatal(err)
	}
	tcp5432 := wgnet.Port{Protocol: "tcp", Port: 5432}
	svcPort := wgnet.Port{Protocol: "tcp", Port: 20000}

	served := func() bool {
		return hasRule(agent.applied, wgnet.ChainServiceNAT, "-d 10.88.255.254/32", "--dport 5432", "REDIRECT --to-ports 20000")
	}
	if _, err := m.SetPorts(ctx, []wgnet.Port{tcp5432}, []wgnet.Port{svcPort}); err != nil {
		t.Fatal(err)
	}
	if !served() || !hasRule(agent.applied, wgnet.ChainServiceBack, "-d 10.88.0.17/32", "--dport 40000", "DROP") {
		t.Fatalf("not served: %+v", agent.applied.Firewall)
	}
	// Nobody may open it yet
	if hasRule(agent.applied, wgnet.ChainServiceTCP, "ACCEPT") || !hasRule(agent.applied, wgnet.ChainServiceTCP, "--dport 20000", "DROP") {
		t.Errorf("someone may open it: %+v", agent.applied.Firewall)
	}
	if !slices.Equal(agent.applied.Ports, []wgnet.Port{tcp5432}) {
		t.Errorf("opened %+v", agent.applied.Ports)
	}

	// The node: the service's node port is Published, the route's a route
	routes, services, err := m.routePorts("n1", "10.88.0.17")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(routes, []wgnet.Port{{Protocol: "tcp", Port: 40002}}) || services == nil ||
		!slices.Equal(services.Published, []wgnet.Port{{Protocol: "tcp", Port: 40000}}) || services.Links == nil {
		t.Errorf("node: routes %+v, services %+v", routes, services)
	}
	// Another node gets the services' rules too, with nothing published
	if _, services, _ := m.routePorts("n1", "10.88.0.18"); services == nil || len(services.Published) != 0 {
		t.Errorf("other node: %+v", services)
	}

	// The route goes: the rules stay while Caddy still runs the port, then go
	if _, err := db.ReplaceLBEnvironmentRoutes(env.ID, []lb.Route{public}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetPorts(ctx, []wgnet.Port{tcp5432}, []wgnet.Port{svcPort}); err != nil {
		t.Fatal(err)
	}
	if !served() {
		t.Fatal("rules gone while Caddy listens")
	}
	if _, err := m.SetPorts(ctx, []wgnet.Port{tcp5432}, nil); err != nil {
		t.Fatal(err)
	}
	if served() || hasRule(agent.applied, wgnet.ChainServiceTCP, "--dport 20000") {
		t.Errorf("rules left: %+v", agent.applied.Firewall)
	}
	if _, services, _ := m.routePorts("n1", "10.88.0.17"); services != nil {
		t.Errorf("no service left, node still has %+v", services)
	}
}

// deployedOn records spec as an environment's last successful deploy, with
// a replica on server whose own network is bridge.
func deployedOn(t *testing.T, db *database.DB, spec manifest.Spec, server, bridge string) *database.Environment {
	t.Helper()
	spec.Node, spec.Image = server, "nginx"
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
	if err := db.SetReplica(env.ID, database.Replica{Ordinal: 1, Server: server, State: database.ReplicaRunning, DeploymentID: &dep.ID}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetEnvironmentBridge(env.ID, server, bridge); err != nil {
		t.Fatal(err)
	}
	return env
}

// Allowed links open the service to their consumer's bridge on its node
// and to that node on the gateway; a pending one doesn't. Grants and
// revocations follow without a deploy, pushed only to nodes they change.
func TestLinkRules(t *testing.T) {
	ns := setupNodes(t)
	ctx := context.Background()
	ns.self.reachable["10.88.0.16:2222"] = true
	if _, err := ns.m.MoveNode(ctx, ns.server, nil); err != nil {
		t.Fatal(err)
	}
	db, m := ns.db, ns.m

	private := []manifest.PrivateService{{Port: 5432, Allow: []string{"shop/prod"}}}
	provider := deployedOn(t, db, manifest.Spec{App: "db", Environment: "prod", Private: private}, "n1", "br-db")
	svc, err := db.SetPrivateService(provider.ID, private)
	if err != nil {
		t.Fatal(err)
	}
	route := lb.GeneratedServiceRoute("db", "prod", provider.ID, lb.KindTCP, 5432, svc.Address+":5432", 20000, "10.88.0.16:40000")
	if _, err := db.ReplaceLBEnvironmentRoutes(provider.ID, []lb.Route{route}); err != nil {
		t.Fatal(err)
	}
	deployedOn(t, db, manifest.Spec{App: "shop", Environment: "prod", Uses: []string{"db/prod"}}, "n1", "br-shop")
	deployedOn(t, db, manifest.Spec{App: "other", Environment: "prod", Uses: []string{"db/prod"}}, "n1", "br-other")

	pushed, err := m.SyncServices(ctx)
	if err != nil || !slices.Equal(pushed, []string{"n1"}) {
		t.Fatalf("pushed %v, %v", pushed, err)
	}
	node := ns.node.applied
	opens := func(bridge string) bool {
		return hasRule(ns.node.applied, wgnet.ChainServiceForward, "-i "+bridge, "-d "+svc.Address+"/32", "--dport 5432", "RETURN")
	}
	if !opens("br-shop") || opens("br-other") || opens("br-db") {
		t.Errorf("node: %+v", node.Firewall)
	}
	// db's replica is on the same node: shop is sent straight to it
	local := func(bridges ...string) bool {
		l := ns.node.applied.Local
		if len(bridges) == 0 {
			return len(l) == 0
		}
		return len(l) == 1 && l[0].Address == svc.Address && l[0].Port == 5432 &&
			slices.Equal(l[0].NodePorts, []int{40000}) && slices.Equal(l[0].Bridges, bridges)
	}
	if !local("br-shop") {
		t.Errorf("local: %+v", node.Local)
	}
	if !hasRule(ns.gw.applied, wgnet.ChainServiceTCP, "-s 10.88.0.16/32", "--dport 20000", "ACCEPT") {
		t.Errorf("gateway: %+v", ns.gw.applied.Firewall)
	}
	// Nothing changed: nothing pushed
	if pushed, err := m.SyncServices(ctx); err != nil || len(pushed) != 0 {
		t.Errorf("pushed again %v, %v", pushed, err)
	}

	// A live grant opens it to the other app, a revocation closes it to shop
	if err := db.SetLink(&links.Decision{Consumer: links.Ref{App: "other", Environment: "prod"}, Provider: links.Ref{App: "db", Environment: "prod"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetLink(&links.Decision{Consumer: links.Ref{App: "shop", Environment: "*"}, Provider: links.Ref{App: "db", Environment: "prod"}, Revoked: true}); err != nil {
		t.Fatal(err)
	}
	if pushed, err := m.SyncServices(ctx); err != nil || len(pushed) != 1 {
		t.Fatalf("pushed %v, %v", pushed, err)
	}
	if opens("br-shop") || !opens("br-other") || !local("br-other") {
		t.Errorf("node after grant and revoke: %+v, %+v", ns.node.applied.Firewall, ns.node.applied.Local)
	}

	// Revoked and nobody else: the gateway lets no node in
	if _, err := db.ClearLink(links.Ref{App: "other", Environment: "prod"}, links.Ref{App: "db", Environment: "prod"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SyncServices(ctx); err != nil {
		t.Fatal(err)
	}
	if hasRule(ns.gw.applied, wgnet.ChainServiceTCP, "ACCEPT") || opens("br-other") || !local() {
		t.Errorf("still open: %+v, %+v", ns.gw.applied.Firewall, ns.node.applied.Local)
	}
}

// While a consumer deploys a new uses:, its running replicas may open the
// service already; once it's done, what it runs decides.
func TestDeployingUses(t *testing.T) {
	ns := setupNodes(t)
	ctx := context.Background()
	ns.self.reachable["10.88.0.16:2222"] = true
	if _, err := ns.m.MoveNode(ctx, ns.server, nil); err != nil {
		t.Fatal(err)
	}
	db, m := ns.db, ns.m
	private := []manifest.PrivateService{{Port: 5432, Allow: []string{"shop/prod"}}}
	provider := deployedOn(t, db, manifest.Spec{App: "db", Environment: "prod", Private: private}, "n1", "br-db")
	svc, err := db.SetPrivateService(provider.ID, private)
	if err != nil {
		t.Fatal(err)
	}
	route := lb.GeneratedServiceRoute("db", "prod", provider.ID, lb.KindTCP, 5432, svc.Address+":5432", 20000, "10.88.0.16:40000")
	if _, err := db.ReplaceLBEnvironmentRoutes(provider.ID, []lb.Route{route}); err != nil {
		t.Fatal(err)
	}
	// shop runs without uses: yet
	deployedOn(t, db, manifest.Spec{App: "shop", Environment: "prod"}, "n1", "br-shop")
	opens := func() bool {
		return hasRule(ns.node.applied, wgnet.ChainServiceForward, "-i br-shop", "-d "+svc.Address+"/32", "--dport 5432", "RETURN")
	}
	if _, err := m.SyncServices(ctx); err != nil || opens() {
		t.Fatalf("open before: %v", err)
	}

	ref := links.Ref{App: "shop", Environment: "prod"}
	m.SetDeploying(ref, &links.Environment{Ref: ref, Uses: []string{"db/prod"}})
	if _, err := m.SyncServices(ctx); err != nil || !opens() {
		t.Fatalf("not open while deploying: %v", err)
	}

	// The deploy failed: shop still runs without it
	m.SetDeploying(ref, nil)
	if _, err := m.SyncServices(ctx); err != nil || opens() {
		t.Fatalf("still open after a failed deploy: %v", err)
	}

	// It succeeded: the new spec is current, and keeps it open
	m.SetDeploying(ref, &links.Environment{Ref: ref, Uses: []string{"db/prod"}})
	deployedOn(t, db, manifest.Spec{App: "shop", Environment: "prod", Uses: []string{"db/prod"}}, "n1", "br-shop")
	m.SetDeploying(ref, nil)
	if _, err := m.SyncServices(ctx); err != nil || !opens() {
		t.Fatalf("closed after a good deploy: %v", err)
	}
}

// A managed database opens to the environments linked to it, and closes
// when they aren't any more.
func TestDatabaseLinkRules(t *testing.T) {
	ns := setupNodes(t)
	ctx := context.Background()
	ns.self.reachable["10.88.0.16:2222"] = true
	if _, err := ns.m.MoveNode(ctx, ns.server, nil); err != nil {
		t.Fatal(err)
	}
	db, m := ns.db, ns.m
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	create, err := db.CreateManagedDatabase(&database.ManagedDatabase{Name: "shop-db", Engine: "postgresql", Version: "18", Image: "postgres", Stanza: "s"}, "n1", "v", database.OperationParams{}, "test")
	must(err)
	must(db.FinishManagedOperation(create, database.OperationSucceeded, "", database.ManagedRunning))
	e, err := db.EnsureManagedEndpoint(create.DatabaseID, database.EndpointPrimary, 5432)
	must(err)
	_, err = db.SetManagedRoutes(create.DatabaseID, []lb.Route{lb.DatabaseRoute("shop-db.internal", create.DatabaseID, e.Address+":5432", e.GatewayPort, "10.88.0.16:40000")})
	must(err)
	deployedOn(t, db, manifest.Spec{App: "shop", Environment: "prod"}, "n1", "br-shop")
	deployedOn(t, db, manifest.Spec{App: "other", Environment: "prod"}, "n1", "br-other")
	opens := func(bridge string) bool {
		t.Helper()
		if _, err := m.SyncServices(ctx); err != nil {
			t.Fatal(err)
		}
		open := hasRule(ns.node.applied, wgnet.ChainServiceForward, "-i "+bridge, "-d "+e.Address+"/32", "--dport 5432", "RETURN")
		// Its own node: straight to the container
		l := ns.node.applied.Local
		if straight := len(l) == 1 && slices.Contains(l[0].Bridges, bridge); straight != open {
			t.Errorf("%s: open %t, local %+v", bridge, open, l)
		}
		return open
	}
	if opens("br-shop") || opens("br-other") {
		t.Error("open to apps that aren't linked")
	}

	l := &database.ManagedLink{DatabaseID: create.DatabaseID, App: "shop", Environment: "prod", SecretKey: "DATABASE_URL"}
	op, err := db.BeginManagedLink(l, "shop", "test")
	must(err)
	if opens("br-shop") {
		t.Error("open before the link is made")
	}
	l, err = db.GetManagedLink(create.DatabaseID, "shop", "prod")
	must(err)
	must(db.FinishManagedLink(l, "a", database.LinkConnection{Primary: []byte("x")}))
	must(db.FinishManagedOperation(op, database.OperationSucceeded, "", database.ManagedRunning))
	if !opens("br-shop") || opens("br-other") {
		t.Error("open to the wrong app")
	}
	if !hasRule(ns.gw.applied, wgnet.ChainServiceTCP, "-s 10.88.0.16/32", "--dport "+strconv.Itoa(e.GatewayPort), "ACCEPT") {
		t.Errorf("gateway: %+v", ns.gw.applied.Firewall)
	}
	_, err = db.BeginManagedUnlink(l, false, "test")
	must(err)
	if opens("br-shop") || hasRule(ns.gw.applied, wgnet.ChainServiceTCP, "ACCEPT") {
		t.Error("still open after unlinking")
	}
}

// The gateway keeps the load balancer off an old primary that hasn't been
// seen stopped, whatever it still has open there.
func TestFencedDatabase(t *testing.T) {
	ns := setupNodes(t)
	ctx := context.Background()
	ns.self.reachable["10.88.0.16:2222"] = true
	if _, err := ns.m.MoveNode(ctx, ns.server, nil); err != nil {
		t.Fatal(err)
	}
	db := ns.db
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	op, err := db.CreateManagedDatabase(&database.ManagedDatabase{Name: "shop-db", Engine: "postgresql", Version: "18", Image: "postgres", Stanza: "s"}, "n1", "v", database.OperationParams{}, "test")
	must(err)
	must(db.FinishManagedOperation(op, database.OperationSucceeded, "", database.ManagedRunning))
	cut := func() bool {
		t.Helper()
		_, err := ns.m.SyncServices(ctx)
		must(err)
		return hasRule(ns.gw.applied, wgnet.ChainServiceFence, "-d 10.88.0.16/32", "--dport 40000", "REJECT")
	}
	set := func(role, fence string) {
		t.Helper()
		_, err := db.Exec("UPDATE managed_database_instances SET role = ?, fence = ?, node_port = 40000", role, fence)
		must(err)
	}
	set(database.RolePrimary, "")
	if cut() {
		t.Error("the primary is cut off")
	}
	set(database.RoleFenced, database.FencePending)
	if !cut() {
		t.Errorf("not cut off: %+v", ns.gw.applied.Firewall)
	}
	set(database.RoleFenced, database.FenceStopped)
	if cut() {
		t.Error("still cut off once it's stopped, when another one may have the port")
	}
	// Replaced by a restore in place: a dial there would wait for minutes
	set(database.RoleRetired, "")
	if !cut() {
		t.Errorf("a replaced one isn't cut off: %+v", ns.gw.applied.Firewall)
	}
}
