package deploy

import (
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// schedulerFixture: nodes n1-n4 on the network and up (n4 intermittent,
// n2 labelled zone=a), and off, which isn't on the network.
func schedulerFixture(t *testing.T) (*Deployer, *database.DB) {
	t.Helper()
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.DeleteServer(database.LocalServerName); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateNetwork(&wgnet.Network{Endpoint: "wg.example.com"}, []byte("key")); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"n1", "n2", "n3", "n4", "off"} {
		s := &database.Server{Name: name, Host: "ssh://root@192.0.2.1", IngressHost: "10.88.0." + string(rune('1'+i)), IngressPort: 8080}
		if err := db.CreateServer(s); err != nil {
			t.Fatal(err)
		}
		if name == "off" {
			continue
		}
		_, pub, _ := wgnet.GenerateKey()
		m := &wgnet.Member{Kind: wgnet.KindNode, ServerID: &s.ID, PublicKey: pub, Intermittent: name == "n4"}
		if err := db.AddNetworkMember(m); err != nil {
			t.Fatal(err)
		}
		if err := db.SetNetworkMemberStatus(m.ID, wgnet.StatusUp); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SetServerLabels("n2", map[string]string{"zone": "a"}); err != nil {
		t.Fatal(err)
	}
	return New(db, nil, Config{}), db
}

func servers(s *Schedule) string {
	return strings.Join(s.Servers(), ",")
}

func TestSchedule(t *testing.T) {
	d, db := schedulerFixture(t)
	spec := func(replicas int, nodes ...string) *manifest.Spec {
		s := &manifest.Spec{App: "web", Environment: "prod", Image: "web:1", Replicas: replicas, Nodes: nodes}
		if len(nodes) > 0 {
			s.Node = nodes[0]
		}
		return s
	}
	running := func(ordinal int, server string) database.Replica {
		return database.Replica{Ordinal: ordinal, Server: server, State: database.ReplicaRunning}
	}

	// Spread over the least loaded nodes, by name on a tie; never n4
	// (intermittent) or off (not on the network)
	s, err := d.schedule(spec(3), nil, nil)
	if err != nil || servers(s) != "n1,n2,n3" || s.Skipped["n4"] == "" || s.Skipped["off"] != "not on the network" {
		t.Fatalf("%+v %v", s, err)
	}
	for i, p := range s.Replicas {
		if p.Ordinal != i+1 || !p.New || p.Pinned {
			t.Errorf("replica %+v", p)
		}
	}

	// A pin first, then the others
	s, err = d.schedule(spec(2, "n3"), nil, nil)
	if err != nil || servers(s) != "n3,n1" || !s.Replicas[0].Pinned || s.Replicas[1].Pinned {
		t.Fatalf("%+v %v", s, err)
	}

	// A redeploy keeps every replica where it is; a new one gets the
	// lowest free ordinal
	existing := []database.Replica{running(1, "n3"), running(3, "n2")}
	s, err = d.schedule(spec(3), existing, nil)
	if err != nil || len(s.Remove) != 0 {
		t.Fatalf("%+v %v", s, err)
	}
	if got := s.Describe(); got != "replicas 1 on n3, 2 on n1 (new), 3 on n2" {
		t.Errorf("describe: %s", got)
	}

	// Scaling down stops the highest ordinals first
	existing = []database.Replica{running(1, "n1"), running(2, "n2"), running(3, "n3")}
	s, err = d.schedule(spec(1), existing, nil)
	if err != nil || servers(s) != "n1" || len(s.Remove) != 2 || s.Remove[0].Server != "n3" || s.Remove[1].Server != "n2" {
		t.Fatalf("%+v %v", s, err)
	}

	// Labels filter scheduled nodes, and not enough nodes names why
	labelled := spec(2)
	labelled.Placement = &manifest.Placement{Labels: map[string]string{"zone": "a"}}
	_, err = d.schedule(labelled, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "2 wanted but only 1") || !strings.Contains(err.Error(), "n1: no label zone=a") ||
		!strings.Contains(err.Error(), "off: not on the network") {
		t.Fatalf("labels: %v", err)
	}

	// Only nodes whoever deploys may use
	s, err = d.schedule(spec(2), nil, func(n string) bool { return n != "n1" })
	if err != nil || servers(s) != "n2,n3" || s.Skipped["n1"] != "you can't deploy there" {
		t.Fatalf("%+v %v", s, err)
	}

	// A replica runs where they can't deploy: refused, not moved
	if _, err := d.schedule(spec(3), existing, func(n string) bool { return n != "n2" }); err == nil || !strings.Contains(err.Error(), "replica 2 runs on n2, where you can't deploy") {
		t.Fatalf("no permission on a replica's node: %v", err)
	}

	// A pin that moves: the new replica's ordinal isn't the one stopping
	s, err = d.schedule(spec(2, "n1", "n3"), existing[:2], nil)
	if err != nil || s.Describe() != "replicas 1 on n1 (pinned), 3 on n3 (pinned) (new); stopping 2 on n2" {
		t.Fatalf("moved pin: %s %v", s.Describe(), err)
	}

	// A stale node keeps its replica, but gets no new one
	n2, _ := db.GetServerByName("n2")
	m, err := db.GetNetworkMemberByServer(n2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetNetworkMemberStatus(m.ID, wgnet.StatusStale); err != nil {
		t.Fatal(err)
	}
	if s, err = d.schedule(spec(3), existing, nil); err != nil || servers(s) != "n1,n2,n3" || len(s.Remove) != 0 {
		t.Fatalf("stale node: %+v %v", s, err)
	}
	if s, err = d.schedule(spec(2), nil, nil); err != nil || servers(s) != "n1,n3" {
		t.Fatalf("stale candidate: %+v %v", s, err)
	}

	// Pins are checked too
	if _, err := d.schedule(spec(2, "off"), nil, nil); err == nil || !strings.Contains(err.Error(), "off can't take a replica: not on the network") {
		t.Fatalf("pin off the network: %v", err)
	}
	if _, err := d.schedule(spec(2, "nope"), nil, nil); err == nil || !strings.Contains(err.Error(), "nope isn't a node") {
		t.Fatalf("unknown pin: %v", err)
	}
}

func TestScheduleLoad(t *testing.T) {
	d, db := schedulerFixture(t)
	// Another environment runs on n1 and n2: n3 is the least loaded
	other, err := db.UpsertEnvironment(&manifest.Spec{App: "other", Environment: "prod", Node: "n1", Image: "o:1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetReplica(other.ID, database.Replica{Ordinal: 2, Server: "n2", State: database.ReplicaRunning}); err != nil {
		t.Fatal(err)
	}
	s, err := d.schedule(&manifest.Spec{App: "web", Environment: "prod", Image: "web:1", Replicas: 2}, nil, nil)
	if err != nil || servers(s) != "n3,n1" {
		// n1 has a pending replica (UpsertEnvironment's), n2 a running one
		t.Fatalf("%+v %v", s, err)
	}
}

func TestPrepareRoutes(t *testing.T) {
	d, db := schedulerFixture(t)
	spec := &manifest.Spec{App: "web", Environment: "prod", Node: "n1", Image: "web:1", Hostnames: []string{"web.example.com"}}
	env, err := db.UpsertEnvironment(spec)
	if err != nil {
		t.Fatal(err)
	}
	single, err := db.UpsertEnvironment(&manifest.Spec{App: "one", Environment: "prod", Node: "n1", Image: "one:1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetEnvironmentReplicas(env.ID, 3, nil, nil); err != nil {
		t.Fatal(err)
	}
	for _, r := range []database.Replica{
		{Ordinal: 1, Server: "n1", State: database.ReplicaRunning},
		{Ordinal: 2, Server: "n2", State: database.ReplicaDraining},
		{Ordinal: 3, Server: "n3", State: database.ReplicaPending},
	} {
		if err := db.SetReplica(env.ID, r); err != nil {
			t.Fatal(err)
		}
	}
	routes := []lb.Route{
		*lb.GeneratedRoute("web", "prod", env.ID, spec.Hostnames, "10.88.0.1:8080"),
		*lb.GeneratedRoute("one", "prod", single.ID, []string{"one.example.com"}, "10.88.0.1:8080"),
	}
	routes[0].ID, routes[1].ID = 7, 8
	routes[0].Backends = append(routes[0].Backends, lb.Backend{Address: "10.88.0.2:8080"}, lb.Backend{Address: "10.88.0.3:8080"})
	got, err := d.PrepareRoutes(routes)
	if err != nil {
		t.Fatal(err)
	}
	// Only running and draining replicas are backends; pending ones wait
	// for their health gate
	if !got[0].Dynamic || len(got[0].Backends) != 2 || got[0].Backends[1].Address != "10.88.0.2:8080" {
		t.Fatalf("replicated route: %+v", got[0])
	}
	drain := d.DrainingBackends()
	if !drain[lb.DrainKey(7, "10.88.0.2:8080")] || len(drain) != 1 {
		t.Fatalf("draining: %v", drain)
	}
	l := lb.DynamicLists(got, drain)["7"]
	if len(l.Backends) != 2 || l.Backends[0].Draining || !l.Backends[1].Draining {
		t.Fatalf("list: %+v", l)
	}
	// A one-replica environment's route is left as stored
	if got[1].Dynamic || len(got[1].Backends) != 1 {
		t.Fatalf("one replica: %+v", got[1])
	}
}

func TestMergeBackends(t *testing.T) {
	a := lb.GeneratedL4Route("web", "prod", 1, lb.KindTCP, 5432, "10.88.0.16:40000", "", nil, lb.Options{})
	b := lb.GeneratedL4Route("web", "prod", 1, lb.KindTCP, 5432, "10.88.0.17:40000", "", nil, lb.Options{})
	got := mergeBackends(mergeBackends(nil, []lb.Route{a}), []lb.Route{b})
	if len(got) != 1 || len(got[0].Backends) != 2 {
		t.Fatalf("%+v", got)
	}
	if ports := nodePorts(got); len(ports) != 2 || ports["10.88.0.17"][0] != "40000/tcp" {
		t.Fatalf("node ports: %v", ports)
	}
}

func TestPrepareUDP(t *testing.T) {
	d, db := schedulerFixture(t)
	env, err := db.UpsertEnvironment(&manifest.Spec{App: "dns", Environment: "prod", Node: "n1", Image: "dns:1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []database.Replica{
		{Ordinal: 1, Server: "n1", State: database.ReplicaRunning},
		{Ordinal: 2, Server: "n2", State: database.ReplicaDraining},
	} {
		if err := db.SetReplica(env.ID, r); err != nil {
			t.Fatal(err)
		}
	}
	route := func() []lb.Route {
		r := lb.GeneratedL4Route("dns", "prod", env.ID, lb.KindUDP, 53, "10.88.0.16:40000", "", nil, lb.Options{})
		r.Backends = append(r.Backends, lb.Backend{Address: "10.88.0.17:40000"})
		return []lb.Route{r}
	}
	// Nothing checks a udp backend, so one being replaced leaves the route
	got, err := d.PrepareRoutes(route())
	if err != nil || len(got[0].Backends) != 1 || got[0].Backends[0].Address != "10.88.0.16:40000" {
		t.Fatalf("%+v %v", got, err)
	}
	// None running yet: as stored
	if err := db.SetReplicaState(env.ID, "n1", database.ReplicaPending); err != nil {
		t.Fatal(err)
	}
	if got, err = d.PrepareRoutes(route()); err != nil || len(got[0].Backends) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
}

// A dry run refuses what the real scale would: replicas with hostnames
// while apps still go to NPM.
func TestScaleDryRunNeedsLoadBalancer(t *testing.T) {
	d, db := schedulerFixture(t)
	spec := &manifest.Spec{App: "web", Environment: "prod", Node: "n1", Image: "web:1",
		Hostnames: []string{"web.example.com"}, Port: 80, Healthcheck: "/"}
	env, err := db.UpsertEnvironment(spec)
	if err != nil {
		t.Fatal(err)
	}
	dep, err := db.CreateDeployment(env, spec, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetCurrentDeployment(env.ID, dep.ID); err != nil {
		t.Fatal(err)
	}
	env.CurrentDeploymentID = &dep.ID
	by := Access{Deploy: func(string) bool { return true }, Host: func(string) bool { return true }}
	if _, err := d.Scale(env, 2, nil, "test", by, true); err == nil || !strings.Contains(err.Error(), "load balancer") {
		t.Fatalf("dry run with apps on NPM: %v", err)
	}
	if res, err := d.Scale(env, 1, nil, "test", by, true); err != nil || servers(res.Schedule) != "n1" {
		t.Fatalf("one replica: %+v %v", res, err)
	}
}

// An environment that moved from a node off the network (the gateway's own
// machine) to two on it can go back there with one replica, and no more.
func TestScheduleBackOffNetwork(t *testing.T) {
	d, _ := schedulerFixture(t)
	existing := []database.Replica{{Ordinal: 2, Server: "n1", State: database.ReplicaRunning},
		{Ordinal: 3, Server: "n2", State: database.ReplicaRunning}}
	s, err := d.schedule(&manifest.Spec{App: "web", Environment: "prod", Image: "web:1", Node: "off"}, existing, nil)
	if err != nil || servers(s) != "off" || len(s.Remove) != 2 {
		t.Fatalf("%+v %v", s, err)
	}
	_, err = d.schedule(&manifest.Spec{App: "web", Environment: "prod", Image: "web:1", Node: "off", Nodes: []string{"off"}, Replicas: 2}, existing, nil)
	if err == nil || !strings.Contains(err.Error(), "not on the network") {
		t.Fatalf("two replicas: %v", err)
	}
}
