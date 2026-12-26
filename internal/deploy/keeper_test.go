package deploy

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// keeperFixture is a keeper over schedulerFixture's nodes (n1-n3 regular,
// n4 intermittent) and an environment running spec on the given nodes.
// Docker answers on every node not in dark; work is recorded, not done.
type keeperFixture struct {
	t    *testing.T
	k    *keeper
	db   *database.DB
	env  *database.Environment
	dep  *database.Deployment
	now  time.Time
	dark map[string]bool
	done chan *keepPlan
}

func newKeeperFixture(t *testing.T, spec *manifest.Spec, nodes ...string) *keeperFixture {
	t.Helper()
	if spec.Security == nil {
		spec.Security = &manifest.Security{Profile: manifest.ProfileDefault}
	}
	d, db := schedulerFixture(t)
	f := &keeperFixture{t: t, db: db, now: time.Now(), dark: map[string]bool{}, done: make(chan *keepPlan, 1)}
	f.k = newKeeper(d, KeeperOptions{})
	f.k.now = func() time.Time { return f.now }
	f.k.look = func(_ context.Context, s *database.Server, envs []*database.Environment) (map[int64]bool, error) {
		if f.dark[s.Name] {
			return nil, errors.New("no route to host")
		}
		out := map[int64]bool{}
		for _, e := range envs {
			out[e.ID] = true
		}
		return out, nil
	}
	f.k.work = func(_ *database.Environment, _ *database.Deployment, p *keepPlan) { f.done <- p }

	up := *spec
	up.Node = nodes[0]
	var err error
	if f.env, err = db.UpsertEnvironment(&up); err != nil {
		t.Fatal(err)
	}
	f.dep = f.deployment(spec)
	if err := db.SetEnvironmentReplicas(f.env.ID, spec.ReplicaKeys().Wanted(), spec.Placement, []string{"n1", "n2", "n3", "n4"}); err != nil {
		t.Fatal(err)
	}
	for i, n := range nodes {
		f.run(i+1, n, false)
	}
	if err := db.SetCurrentDeployment(f.env.ID, f.dep.ID); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *keeperFixture) deployment(spec *manifest.Spec) *database.Deployment {
	f.t.Helper()
	dep, err := f.db.CreateDeployment(f.env, spec, "test")
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.db.SetDeploymentStatus(dep.ID, database.DeploymentSucceeded, ""); err != nil {
		f.t.Fatal(err)
	}
	return dep
}

func (f *keeperFixture) run(ordinal int, server string, extra bool) {
	f.t.Helper()
	if err := f.db.SetReplica(f.env.ID, database.Replica{Ordinal: ordinal, Server: server,
		State: database.ReplicaRunning, DeploymentID: &f.dep.ID, Extra: extra}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *keeperFixture) status(server, status string) {
	f.t.Helper()
	s, err := f.db.GetServerByName(server)
	if err != nil {
		f.t.Fatal(err)
	}
	m, err := f.db.GetNetworkMemberByServer(s.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.db.SetNetworkMemberStatus(m.ID, status); err != nil {
		f.t.Fatal(err)
	}
}

// passes runs passes 30 s apart for d, and returns the first plan worked on.
func (f *keeperFixture) passes(d time.Duration) *keepPlan {
	f.t.Helper()
	for end := f.now.Add(d); f.now.Before(end); {
		f.now = f.now.Add(30 * time.Second)
		if err := f.k.pass(context.Background()); err != nil {
			f.t.Fatal(err)
		}
		if f.k.d.Busy(f.env.App, f.env.Name) == "" && len(f.done) == 0 {
			continue
		}
		p := <-f.done
		for f.k.d.Busy(f.env.App, f.env.Name) != "" {
			time.Sleep(time.Millisecond)
		}
		return p
	}
	return nil
}

func (f *keeperFixture) replica(server string) database.Replica {
	f.t.Helper()
	list, err := f.db.ListReplicas(f.env.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, r := range list {
		if r.Server == server {
			return r
		}
	}
	return database.Replica{}
}

func (f *keeperFixture) alerts() string {
	f.t.Helper()
	list, err := f.db.ListAlerts(false, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []string
	for _, a := range list {
		out = append(out, a.Severity+" "+a.Kind+" "+a.Subject)
	}
	return strings.Join(out, ", ")
}

func webSpec(replicas int, nodes ...string) *manifest.Spec {
	s := &manifest.Spec{App: "web", Environment: "prod", Image: "web:1", Replicas: replicas, Nodes: nodes}
	if len(nodes) > 0 {
		s.Node = nodes[0]
	}
	return s
}

func TestKeeperReplacesLostNode(t *testing.T) {
	f := newKeeperFixture(t, webSpec(2), "n1", "n2")
	if p := f.passes(3 * time.Minute); p != nil || f.alerts() != "" {
		t.Fatalf("a healthy environment: %+v, alerts %s", p, f.alerts())
	}

	// Docker alone not answering isn't a lost node, nor is a handshake alone
	f.dark["n1"] = true
	f.passes(10 * time.Minute)
	if f.replica("n1").LostAt != nil {
		t.Fatal("lost with a fresh handshake")
	}
	f.dark["n1"] = false
	f.status("n1", wgnet.StatusStale)
	f.passes(10 * time.Minute)
	if f.replica("n1").LostAt != nil {
		t.Fatal("lost with its Docker answering")
	}

	// Both, twice: lost, and the environment's node moves off it
	f.dark["n1"] = true
	if p := f.passes(30 * time.Second); p != nil || f.replica("n1").LostAt != nil {
		t.Fatal("lost on one pass")
	}
	f.passes(30 * time.Second)
	if f.replica("n1").LostAt == nil {
		t.Fatal("not lost after two passes")
	}
	if e, _ := f.db.GetEnvironment("web", "prod"); e.Server != "n2" {
		t.Errorf("environment's node: %s", e.Server)
	}
	if got := f.alerts(); !strings.Contains(got, "warning replica-down web/prod replica 1") || !strings.Contains(got, "warning replicas-short web/prod") {
		t.Errorf("alerts: %s", got)
	}

	// Nothing for the grace period, then a replacement on n3
	if p := f.passes(4 * time.Minute); p != nil {
		t.Fatalf("within the grace period: %s", p.sched.Describe())
	}
	p := f.passes(2 * time.Minute)
	if p == nil || len(p.starts) != 1 || p.starts[0].Server != "n3" || !p.starts[0].New || !p.settled ||
		len(p.sched.Lost) != 1 || p.sched.Lost[0].Server != "n1" {
		t.Fatalf("plan: %+v", p)
	}
	f.run(3, "n3", false)
	if err := f.db.SetReplicaState(f.env.ID, "n1", database.ReplicaLost); err != nil {
		t.Fatal(err)
	}
	if p := f.passes(2 * time.Minute); p != nil || f.alerts() != "" {
		t.Fatalf("once replaced: %+v, alerts %s", p, f.alerts())
	}

	// Back, but only once it has stayed up: what's on it goes
	f.dark["n1"] = false
	f.status("n1", wgnet.StatusUp)
	if p := f.passes(90 * time.Second); p != nil {
		t.Fatalf("not settled yet: %+v", p)
	}
	p = f.passes(2 * time.Minute)
	if p == nil || len(p.cleanups) != 1 || p.cleanups[0] != "n1" || len(p.starts) != 0 || len(p.sched.Remove) != 0 {
		t.Fatalf("back: %+v", p)
	}
}

func TestKeeperNodeBackInTime(t *testing.T) {
	f := newKeeperFixture(t, webSpec(2), "n1", "n2")
	f.status("n1", wgnet.StatusDown)
	f.dark["n1"] = true
	f.passes(2 * time.Minute)

	// Deployed without it meanwhile: it's behind
	f.dep = f.deployment(webSpec(2))
	f.run(2, "n2", false)
	if err := f.db.SetReplicaState(f.env.ID, "n1", database.ReplicaPending); err != nil {
		t.Fatal(err)
	}
	if err := f.db.SetCurrentDeployment(f.env.ID, f.dep.ID); err != nil {
		t.Fatal(err)
	}
	f.status("n1", wgnet.StatusUp)
	f.dark["n1"] = false
	p := f.passes(5 * time.Minute)
	if p == nil || len(p.starts) != 1 || p.starts[0].Server != "n1" || p.starts[0].New || len(p.sched.Lost)+len(p.sched.Remove) != 0 {
		t.Fatalf("plan: %+v", p)
	}
	if f.replica("n1").LostAt != nil {
		t.Error("still lost")
	}
}

func TestKeeperPinMovesBack(t *testing.T) {
	f := newKeeperFixture(t, webSpec(2, "n1", "n2"), "n3", "n2")
	// n1 was replaced by n3, and is back
	f.run(3, "n1", false)
	if err := f.db.SetReplicaState(f.env.ID, "n1", database.ReplicaLost); err != nil {
		t.Fatal(err)
	}
	p := f.passes(5 * time.Minute)
	if p == nil || len(p.starts) != 1 || p.starts[0].Server != "n1" || !p.starts[0].Pinned || p.starts[0].Ordinal != 3 ||
		len(p.sched.Remove) != 1 || p.sched.Remove[0].Server != "n3" || len(p.cleanups) != 0 {
		t.Fatalf("plan: %+v", p)
	}
}

func TestKeeperBacksOff(t *testing.T) {
	f := newKeeperFixture(t, webSpec(2), "n1", "n2")
	f.k.work = func(env *database.Environment, _ *database.Deployment, p *keepPlan) {
		f.k.failed(envKey(env), p.starts[0].Server, errors.New("no space left"))
		f.done <- p
	}
	f.status("n1", wgnet.StatusDown)
	f.dark["n1"] = true
	if p := f.passes(10 * time.Minute); p == nil {
		t.Fatal("not replaced")
	}
	start := f.now
	for _, wait := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 30 * time.Minute, 30 * time.Minute} {
		if p := f.passes(time.Hour); p == nil || f.now.Sub(start) != wait {
			t.Fatalf("tried again after %s, expected %s", f.now.Sub(start), wait)
		}
		start = f.now
	}
	f.passes(30 * time.Second)
	if got := f.alerts(); !strings.Contains(got, "critical replica-replace-failed web/prod") {
		t.Errorf("alerts: %s", got)
	}
	// The node is back before any try worked: nothing left to replace
	f.status("n1", wgnet.StatusUp)
	f.dark["n1"] = false
	f.passes(5 * time.Minute)
	if got := f.alerts(); got != "" {
		t.Errorf("alerts once it's back: %s", got)
	}
}

func TestKeeperNowhereToGo(t *testing.T) {
	f := newKeeperFixture(t, webSpec(3), "n1", "n2", "n3")
	for _, n := range []string{"n1", "n2", "n3"} {
		f.status(n, wgnet.StatusDown)
		f.dark[n] = true
	}
	// The gateway's own agent is broken: nothing is judged
	if err := f.db.OpenAlert(alertHub, "gateway", database.AlertCritical, "no agent"); err != nil {
		t.Fatal(err)
	}
	f.passes(20 * time.Minute)
	if f.replica("n1").LostAt != nil {
		t.Fatal("lost while the gateway's agent doesn't work")
	}
	if err := f.db.ResolveAlerts(alertHub, nil); err != nil {
		t.Fatal(err)
	}
	if p := f.passes(20 * time.Minute); p != nil {
		t.Fatalf("plan: %+v", p)
	}
	if got := f.alerts(); !strings.Contains(got, "critical replicas-short web/prod") {
		t.Errorf("alerts: %s", got)
	}
}

func TestKeeperIntermittent(t *testing.T) {
	spec := webSpec(2)
	spec.Placement = &manifest.Placement{Intermittent: "extra"}
	f := newKeeperFixture(t, spec, "n1", "n2")
	// n4 is awake: it gets one more, on top of the two
	p := f.passes(5 * time.Minute)
	if p == nil || len(p.starts) != 1 || p.starts[0].Server != "n4" || !p.starts[0].Extra {
		t.Fatalf("plan: %+v", p)
	}
	f.run(3, "n4", true)

	// Asleep: no alert, nothing lost, nothing replaced; nor in the minutes
	// before its handshake is old enough to show it
	f.dark["n4"] = true
	if err := f.db.SetReplicaHealth(f.env.ID, "n4", database.HealthUnhealthy); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Hour)
	if p := f.passes(3 * time.Minute); p != nil || f.alerts() != "" {
		t.Fatalf("falling asleep: %+v, alerts %s", p, f.alerts())
	}
	f.status("n4", wgnet.StatusAsleep)
	if p := f.passes(30 * time.Minute); p != nil || f.alerts() != "" || f.replica("n4").LostAt != nil {
		t.Fatalf("asleep: %+v, alerts %s", p, f.alerts())
	}

	// A quarter of the others' weight, and a lost node never moves there
	envs, err := f.k.environments()
	if err != nil {
		t.Fatal(err)
	}
	list := envs[0].ReplicaList
	if weightOf(list[0], list) != 4 || weightOf(list[2], list) != 1 || weightOf(list[0], list[:2]) != 0 {
		t.Errorf("weights: %d %d", weightOf(list[0], list), weightOf(list[2], list))
	}
	f.status("n4", wgnet.StatusUp)
	f.dark["n4"] = false
	if f.passes(time.Minute); f.alerts() != "" {
		t.Errorf("waking up: %s", f.alerts())
	}
	if err := f.db.SetReplicaHealth(f.env.ID, "n4", database.HealthHealthy); err != nil {
		t.Fatal(err)
	}
	f.status("n1", wgnet.StatusDown)
	f.dark["n1"] = true
	p = f.passes(10 * time.Minute)
	if p == nil || len(p.starts) != 1 || p.starts[0].Server != "n3" || p.starts[0].Extra {
		t.Fatalf("plan: %+v", p)
	}
}

func TestKeeperLeavesOneReplicaAlone(t *testing.T) {
	f := newKeeperFixture(t, webSpec(1, "n1"), "n1")
	f.k.look = func(context.Context, *database.Server, []*database.Environment) (map[int64]bool, error) {
		t.Fatal("looked at a node with nothing replicated")
		return nil, nil
	}
	f.status("n1", wgnet.StatusDown)
	if p := f.passes(30 * time.Minute); p != nil || f.replica("n1").LostAt != nil || f.alerts() != "" {
		t.Fatalf("plan: %+v, alerts %s", p, f.alerts())
	}
}

func TestScheduleLostNode(t *testing.T) {
	d, db := schedulerFixture(t)
	lost := time.Now()
	row := func(ordinal int, server, state string, at *time.Time) database.Replica {
		return database.Replica{Ordinal: ordinal, Server: server, State: state, LostAt: at}
	}
	s, err := db.GetServerByName("n2")
	if err != nil {
		t.Fatal(err)
	}
	m, _ := db.GetNetworkMemberByServer(s.ID)
	if err := db.SetNetworkMemberStatus(m.ID, wgnet.StatusDown); err != nil {
		t.Fatal(err)
	}
	running, gone := database.ReplicaRunning, database.ReplicaLost
	for _, c := range []struct {
		name string
		spec *manifest.Spec
		rows []database.Replica
		want string
	}{
		{"a deploy puts a substitute in a lost node's place", webSpec(2),
			[]database.Replica{row(1, "n1", running, nil), row(2, "n2", running, &lost)},
			"replicas 1 on n1, 3 on n3 (new); replaced, their node is away: 2 on n2"},
		{"and goes on without one when no node can take it", webSpec(3),
			[]database.Replica{row(1, "n1", running, nil), row(2, "n2", running, &lost), row(3, "n3", running, nil)},
			"replicas 1 on n1, 3 on n3; waiting for their node: 2 on n2; 1 short"},
		{"a pin on a lost node gets a substitute", webSpec(2, "n2", "n1"),
			[]database.Replica{row(1, "n2", running, &lost), row(2, "n1", running, nil)},
			"replicas 2 on n1 (pinned), 3 on n3 (new); replaced, their node is away: 1 on n2"},
		{"which stays while the node is gone", webSpec(2, "n2", "n1"),
			[]database.Replica{row(1, "n2", gone, &lost), row(2, "n1", running, nil), row(3, "n3", running, nil)},
			"replicas 2 on n1 (pinned), 3 on n3"},
		{"scaling down drops the lost one first", webSpec(2),
			[]database.Replica{row(1, "n1", running, nil), row(2, "n2", running, &lost), row(3, "n3", running, nil)},
			"replicas 1 on n1, 3 on n3; replaced, their node is away: 2 on n2"},
	} {
		s, err := d.schedule(c.spec, c.rows, nil)
		if err != nil || s.Describe() != c.want {
			t.Errorf("%s: %v\n got %s\nwant %s", c.name, err, s.Describe(), c.want)
		}
	}
	// More than the lost one is missing
	if _, err := d.schedule(webSpec(4), []database.Replica{row(1, "n1", running, nil), row(2, "n2", running, &lost)}, nil); err == nil {
		t.Error("4 replicas on 2 nodes went through")
	}
	// Intermittent nodes hold none of the count
	if _, err := d.schedule(webSpec(2, "n4"), nil, nil); err == nil || !strings.Contains(err.Error(), "n4 is intermittent") {
		t.Errorf("pin on an intermittent node: %v", err)
	}
	// One replica, pinned to a lost node, may keep data there: never moved
	if _, err := d.schedule(webSpec(1, "n2"), []database.Replica{row(1, "n2", running, &lost), row(2, "n1", running, nil)}, nil); err == nil {
		t.Error("one pinned replica moved off its lost node")
	}
}

func TestLostReplicaLeavesUDP(t *testing.T) {
	d, db := schedulerFixture(t)
	env, err := db.UpsertEnvironment(&manifest.Spec{App: "dns", Environment: "prod", Node: "n1", Image: "dns:1"})
	if err != nil {
		t.Fatal(err)
	}
	for i, n := range []string{"n1", "n2"} {
		if err := db.SetReplica(env.ID, database.Replica{Ordinal: i + 1, Server: n, State: database.ReplicaRunning}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	if _, err := db.SetReplicasLost("n2", &now); err != nil {
		t.Fatal(err)
	}
	for kind, want := range map[string]int{lb.KindUDP: 1, lb.KindTCP: 2} {
		r := lb.GeneratedL4Route("dns", "prod", env.ID, kind, 53, "10.88.0.16:40000", "", nil, lb.Options{})
		r.Backends = append(r.Backends, lb.Backend{Address: "10.88.0.17:40000"})
		got, err := d.PrepareRoutes([]lb.Route{r})
		if err != nil || len(got[0].Backends) != want || got[0].Backends[0].Weight != 0 {
			t.Errorf("%s: %+v %v", kind, got, err)
		}
	}
}
