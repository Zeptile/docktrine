package managed

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
)

const otherImage = "docker:dind"

// otherNode is a second node: Docker in Docker. It's on the database's
// network, and takes the primary's address on the private one to its
// container, as the gateway would.
type otherNode struct {
	*dockerTest
	id, ip string
	// Its address on the private network
	address string
	b       *node
}

// startOther makes the container, for every test that uses it.
func startOther(t *testing.T) (id, ip string) {
	t.Helper()
	db := openDB(t)
	s, err := db.ResolveServer("")
	if err != nil {
		t.Fatal(err)
	}
	n, err := connect(s)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := deploy.EnsureImage(ctx, n.cli, otherImage); err != nil {
		t.Fatal(err)
	}
	// Its images stay for the next run if DOCKTRINE_TEST_NODE_VOLUME names a
	// volume for them
	host := &container.HostConfig{Privileged: true}
	if v := os.Getenv("DOCKTRINE_TEST_NODE_VOLUME"); v != "" {
		host.Binds = []string{v + ":/var/lib/docker"}
	}
	made, err := n.cli.ContainerCreate(ctx, &container.Config{Image: otherImage, Env: []string{"DOCKER_TLS_CERTDIR="}, Cmd: []string{"dockerd", "-H", "tcp://0.0.0.0:2375", "-H", "unix:///var/run/docker.sock", "--tls=false"}}, host, nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.remove(made.ID); n.Close() })
	if err := n.cli.ContainerStart(ctx, made.ID, container.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	c, err := n.cli.ContainerInspect(ctx, made.ID)
	if err != nil {
		t.Fatal(err)
	}
	return made.ID, c.NetworkSettings.Networks["bridge"].IPAddress
}

func replicaTests(t *testing.T, open func(*testing.T, string) *dockerTest) {
	id, ip := startOther(t)
	with := func(name string, do func(*otherNode)) {
		t.Run(name, func(t *testing.T) {
			do(open(t, "test-ro-"+strings.ToLower(strings.ReplaceAll(name, " ", "-"))).other(id, ip))
		})
	}
	with("follows", (*otherNode).follows)
	with("apps", (*otherNode).apps)
	with("killed", (*otherNode).killed)
	with("fails", (*otherNode).fails)
	with("no room", (*otherNode).noRoom)
	with("helper killed", (*otherNode).helperKilled)
	with("lost node", (*otherNode).lostNode)
	with("removed while away", (*otherNode).removedAway)
	with("restore", (*otherNode).restored)
	with("S3", (*otherNode).fromS3)
	with("upgrade", (*otherNode).upgraded)
	with("monitoring", (*otherNode).lagKept)
}

func (d *dockerTest) other(id, ip string) *otherNode {
	d.Helper()
	networkOn(d.T, d.db)
	(&outside{db: d.db}).connect(d.m)
	// The disk may be fuller than the one of a server
	d.m.reserve = func(total int64) int64 { return total / 100 }
	d.m.keepMost = keepLeast
	s := &database.Server{Name: "node-b", Host: "tcp://" + ip + ":2375"}
	d.must(d.db.CreateServer(s))
	member := &wgnet.Member{Kind: wgnet.KindNode, ServerID: &s.ID, PublicKey: base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))}
	d.must(d.db.AddNetworkMember(member))
	b, err := connect(s)
	d.must(err)
	o := &otherNode{dockerTest: d, id: id, ip: ip, address: member.Address, b: b}
	for i := 0; ; i++ {
		if _, err = b.cli.Ping(context.Background()); err == nil || i == 60 {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	d.must(err)
	o.in("ip addr replace " + o.address + "/32 dev lo")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); o.lead(ctx) }()
	d.Cleanup(func() {
		d.m.wg.Wait()
		cancel()
		<-done
		d.n.cli.NetworkDisconnect(context.Background(), networkName(d.name), id, true)
		o.in("iptables -t nat -F PREROUTING_TEST 2>/dev/null || true")
		if m, _ := d.db.GetManagedDatabase(d.name); m != nil {
			removed, _ := d.db.RemovedManagedInstances(m.ID)
			all := m.Replicas()
			for i := range removed {
				all = append(all, &removed[i])
			}
			for _, r := range all {
				if err := d.m.cleanInstance(context.Background(), m, r); err != nil {
					d.Errorf("cleaning up: %v", err)
				}
			}
		}
		if left := o.left(); len(left) > 0 {
			d.Errorf("left on the other node: %v", left)
		}
		b.Close()
	})
	return o
}

// in runs something as root on the node itself.
func (o *otherNode) in(script string) string {
	o.Helper()
	out, err := o.n.Exec(context.Background(), o.id, "root", "sh", "-c", script)
	if err != nil {
		o.Errorf("%s: %v", script, err)
	}
	return out
}

// lead has the primary's address go to its container, wherever that is.
func (o *otherNode) lead(ctx context.Context) {
	last := ""
	for ctx.Err() == nil {
		time.Sleep(200 * time.Millisecond)
		m, err := o.db.GetManagedDatabase(o.name)
		if err != nil || m == nil || m.Primary() == nil {
			continue
		}
		e, err := o.db.GetManagedEndpoint(m.ID, database.EndpointPrimary)
		c, cerr := o.n.cli.ContainerInspect(ctx, containerName(o.name, m.Primary().Number))
		if err != nil || cerr != nil || e == nil || c.NetworkSettings.Networks[networkName(o.name)] == nil {
			continue
		}
		to := c.NetworkSettings.Networks[networkName(o.name)].IPAddress
		if to == "" || to == last {
			continue
		}
		if last == "" {
			o.n.cli.NetworkConnect(ctx, networkName(o.name), o.id, &network.EndpointSettings{})
		}
		if _, err := o.n.Exec(ctx, o.id, "root", "sh", "-c", fmt.Sprintf(`iptables -t nat -N PREROUTING_TEST 2>/dev/null && iptables -t nat -I PREROUTING -j PREROUTING_TEST
iptables -t nat -F PREROUTING_TEST && iptables -t nat -A PREROUTING_TEST -d %s -p tcp --dport 5432 -j DNAT --to %s:5432`, e.Address, to)); err == nil {
			last = to
		}
	}
}

func (o *otherNode) left() []string {
	ctx, found := context.Background(), []string{}
	cs, err := o.b.cli.ContainerList(ctx, container.ListOptions{All: true})
	o.must(err)
	for _, c := range cs {
		found = append(found, "container "+c.Names[0])
	}
	vs, err := o.b.cli.VolumeList(ctx, volume.ListOptions{Filters: filters.NewArgs(filters.Arg("label", LabelDatabase))})
	o.must(err)
	for _, v := range vs.Volumes {
		found = append(found, "volume "+v.Name)
	}
	ns, err := o.b.cli.NetworkList(ctx, network.ListOptions{Filters: filters.NewArgs(filters.Arg("name", deploy.DatabasePrefix))})
	o.must(err)
	for _, n := range ns {
		found = append(found, "network "+n.Name)
	}
	return found
}

// away takes the node off, as if it lost power; the returned function brings
// it back.
func (o *otherNode) away() func() {
	o.Helper()
	o.must(o.n.cli.ContainerPause(context.Background(), o.id))
	back := false
	again := func() {
		if !back {
			back = true
			o.must(o.n.cli.ContainerUnpause(context.Background(), o.id))
		}
	}
	o.Cleanup(again)
	return again
}

func (o *otherNode) replica() *database.ManagedInstance {
	o.Helper()
	list := o.get().Replicas()
	if len(list) != 1 {
		o.Fatalf("%d replicas, want 1", len(list))
	}
	return list[0]
}

func (o *otherNode) add() {
	o.Helper()
	if why := o.done(o.m.AddReplica(context.Background(), o.get(), ReplicaRequest{Node: "node-b"}, "test")); why != "" {
		o.Fatalf("adding a replica: %s\n%s", why, o.lastOp().Log)
	}
	if r := o.replica(); r.State != database.ManagedReplicaStreaming || !r.Reads || r.Bridge == "" || r.NodePort == 0 {
		o.Fatalf("just added: %+v", r)
	}
}

func (o *otherNode) on(query string) (string, error) {
	return o.b.Exec(context.Background(), containerName(o.name, o.replica().Number), "postgres", "psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-d", "postgres", "-c", query)
}

func (o *otherNode) watch() *database.ManagedInstance {
	o.Helper()
	o.must(o.m.WatchReplicas(context.Background(), time.Now()))
	if list := o.get().Replicas(); len(list) == 1 {
		return list[0]
	}
	return nil
}

// becomes looks until the replica is in a state.
func (o *otherNode) becomes(state string) *database.ManagedInstance {
	o.Helper()
	var r *database.ManagedInstance
	for end := time.Now().Add(90 * time.Second); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		if r = o.watch(); r != nil && r.State == state {
			return r
		}
	}
	o.Fatalf("%+v, want it %s", r, state)
	return nil
}

const tableSum = `SELECT count(*) || ' ' || md5(string_agg(v, '' ORDER BY i)) FROM t`

// same waits until the replica has what the primary has.
func (o *otherNode) same() string {
	o.Helper()
	want, got := o.sum(), ""
	var err error
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
		if got, err = o.on(tableSum); err == nil && got == want {
			return got
		}
	}
	o.Fatalf("the replica has %q (%v), the primary %q", got, err, want)
	return ""
}

func (o *otherNode) routes() (primary, replicas []string) {
	o.Helper()
	routes, err := o.db.ManagedRoutes(o.get().ID)
	o.must(err)
	for _, r := range routes {
		for _, b := range r.Backends {
			host := strings.Split(b.Address, ":")[0]
			if b.Backup {
				host += " backup"
			}
			if strings.HasSuffix(r.Name, "-ro.internal") {
				replicas = append(replicas, host)
			} else {
				primary = append(primary, host)
			}
		}
	}
	return primary, replicas
}

func (o *otherNode) readsFrom(want ...string) {
	o.Helper()
	primary, replicas := o.routes()
	if !slices.Equal(primary, []string{"127.0.0.1"}) || !slices.Equal(replicas, want) {
		o.Fatalf("the names lead to %v and %v, want the second to %v", primary, replicas, want)
	}
}

func (o *otherNode) slots() string {
	o.Helper()
	return o.sql(`SELECT (SELECT count(*) FROM pg_replication_slots) || ' ' || (SELECT count(*) FROM pg_roles WHERE rolname ~ '^docktrine_replica')`)
}

// follows adds one while there are writes, and has it through what happens
// to its database.
func (o *otherNode) follows() {
	ctx := context.Background()
	o.create("18")
	o.write()
	plan, err := o.m.PlanReplica(ctx, o.get(), ReplicaRequest{Node: "node-b"})
	o.must(err)
	if failed(plan.Checks) || plan.SizeBytes == 0 {
		o.Fatalf("%+v", plan)
	}
	if plan, err = o.m.PlanReplica(ctx, o.get(), ReplicaRequest{Node: o.get().Primary().Server}); err != nil || !failed(plan.Checks) {
		o.Errorf("beside the primary: %+v, %v", plan, err)
	}

	stop, stopped := make(chan struct{}), make(chan int)
	go func() {
		n := 0
		for ; ; n++ {
			select {
			case <-stop:
				stopped <- n
				return
			default:
				o.sql(`INSERT INTO t SELECT 100000 + ` + fmt.Sprint(n) + `, 'more'`)
			}
		}
	}()
	o.add()
	close(stop)
	if n := <-stopped; n < 5 {
		o.Errorf("only %d writes meanwhile", n)
	}
	o.same()
	o.readsFrom(o.address, "127.0.0.1 backup")
	if _, err := o.on(`INSERT INTO t VALUES (1, 'x')`); err == nil || !strings.Contains(err.Error(), "read-only") {
		o.Errorf("writing to a replica: %v", err)
	}
	if out, err := o.on("SHOW primary_conninfo"); err != nil || strings.Contains(out, "password=") {
		o.Errorf("%s, %v", out, err)
	}
	if ops, _ := o.db.ListManagedOperations(o.get().ID, 1); strings.Contains(ops[0].Log, "PASSWORD") {
		o.Error("a password in the log")
	}
	if _, _, err := o.m.AddReplica(ctx, o.get(), ReplicaRequest{Node: "node-b"}, "test"); err == nil {
		o.Error("a second one on the same node")
	}
	c, err := o.b.cli.ContainerInspect(ctx, containerName(o.name, o.replica().Number))
	o.must(err)

	// Nothing changes by looking
	if r := o.watch(); r.State != database.ManagedReplicaStreaming || r.LagSeconds > 5 || !r.Reads {
		o.Errorf("looked at: %+v", r)
	}
	if again, err := o.b.cli.ContainerInspect(ctx, c.ID); err != nil || again.State.StartedAt != c.State.StartedAt {
		o.Errorf("the watch made it again: %v", err)
	}

	// Replay is held up: it's behind, and nobody reads from it
	replay := func(signal string) {
		_, err := o.b.Exec(ctx, containerName(o.name, o.replica().Number), "postgres", "sh", "-c", `for p in /proc/[0-9]*; do ! tr '\0' ' ' <$p/cmdline | grep -q '^postgres: .*startup recovering' || kill -`+signal+` ${p#/proc/}; done`)
		o.must(err)
	}
	replay("STOP")
	o.sql(`INSERT INTO t VALUES (-1, 'late')`)
	o.watch()
	o.must(o.m.WatchReplicas(ctx, time.Now().Add(6*time.Minute)))
	if r := o.replica(); r.LagSeconds < 300 || r.Reads || r.LagBytes == 0 {
		o.Errorf("behind: %+v", r)
	}
	o.readsFrom("127.0.0.1")
	if a := o.alerts(); !strings.Contains(a, "minutes behind") {
		o.Errorf("alerts: %s", a)
	}
	o.m.replicas = newReplicaWatch() // Its clock was ahead
	replay("CONT")
	o.same()
	o.becomes(database.ManagedReplicaStreaming)
	if a := o.alerts(); a != "" {
		o.Errorf("alerts: %s", a)
	}
	o.readsFrom(o.address, "127.0.0.1 backup")

	// Settings it needs as much of
	hundred, small := "150", "30"
	o.done(o.m.Configure(ctx, o.get(), ConfigureRequest{Settings: map[string]*string{"max_connections": &hundred}}, "test"))
	o.shows("max_connections", "150")
	o.done(o.m.Configure(ctx, o.get(), ConfigureRequest{Settings: map[string]*string{"max_connections": &small}}, "test"))
	o.shows("max_connections", "30")
	o.done(o.m.Configure(ctx, o.get(), ConfigureRequest{MemoryMB: 640}, "test"))
	o.becomes(database.ManagedReplicaStreaming)
	if c, err = o.b.cli.ContainerInspect(ctx, containerName(o.name, o.replica().Number)); err != nil || c.HostConfig.Memory != 640<<20 {
		o.Errorf("its memory: %v, %v", c.HostConfig.Memory, err)
	}
	o.same()

	// Stopped and started with its primary
	_, _, err = o.m.Stop(o.get(), "test")
	o.must(err)
	o.m.wg.Wait()
	if c, _ := o.b.cli.ContainerInspect(ctx, containerName(o.name, o.replica().Number)); c.State.Running {
		o.Error("it runs without its database")
	}
	if r := o.watch(); r.State != database.ManagedReplicaStopped {
		o.Errorf("stopped: %+v", r)
	}
	_, _, err = o.m.Start(o.get(), "test")
	o.must(err)
	o.m.wg.Wait()
	o.sql(`INSERT INTO t VALUES (-2, 'after')`)
	o.becomes(database.ManagedReplicaStreaming)
	o.same()

	// Stopped by hand it comes back
	o.must(o.b.cli.ContainerStop(ctx, containerName(o.name, o.replica().Number), container.StopOptions{}))
	o.becomes(database.ManagedReplicaStreaming)

	// Built again, removed, and nothing is kept for it
	if why := o.done(o.m.RebuildReplica(o.get(), o.replica().Number, "test")); why != "" {
		o.Fatalf("building it again: %s", why)
	}
	o.same()
	number := o.replica().Number
	if why := o.done(o.m.RemoveReplica(o.get(), number, "test")); why != "" || len(o.get().Replicas()) != 0 {
		o.Fatalf("removing it: %s", why)
	}
	if got := o.slots(); got != "0 0" {
		o.Errorf("slots and users left: %s", got)
	}
	o.readsFrom("127.0.0.1")
	if left := o.left(); len(left) > 0 {
		o.Errorf("left: %v", left)
	}
	if _, _, err := o.m.RemoveReplica(o.get(), number, "test"); !errors.Is(err, database.ErrNoReplica) {
		o.Errorf("removing it twice: %v", err)
	}
}

func (o *otherNode) shows(setting, want string) {
	o.Helper()
	got := ""
	for end := time.Now().Add(90 * time.Second); time.Now().Before(end); time.Sleep(time.Second) {
		if r := o.watch(); r.State == database.ManagedReplicaStreaming {
			if got, _ = o.on("SHOW " + setting); got == want {
				return
			}
		}
	}
	o.Fatalf("%s = %s on the replica, want %s", setting, got, want)
}

func (o *otherNode) alerts() string {
	o.Helper()
	list, err := o.db.ListAlerts(true, 100)
	o.must(err)
	all := []string{}
	for _, a := range list {
		if a.Kind == database.AlertDatabaseReplica && a.ResolvedAt == nil {
			all = append(all, a.Severity+" "+a.Message)
		}
	}
	return strings.Join(all, "\n")
}

// apps have a second secret, that can only read.
func (o *otherNode) apps() {
	ctx := context.Background()
	o.create("18")
	runs(o.T, o.db, manifest.Spec{App: "shop", Environment: "production", Node: "local"})
	key := "DATABASE_RO_URL"
	if why := o.done(o.m.Link(o.get(), LinkRequest{App: "shop", Environment: "production", ReplicasSecret: &key}, "test")); why != "" {
		o.Fatal(why)
	}
	// Before there is one it leads to the primary, and only reads there too
	o.readsFrom("127.0.0.1")
	url, ro := o.secret("shop", "production", "DATABASE_URL"), o.secret("shop", "production", key)
	if !strings.Contains(ro, "@"+o.name+"-ro.internal:5432/shop?") {
		o.Fatal("the second secret has another name in it")
	}
	o.works(url, "CREATE TABLE things (id int); INSERT INTO things VALUES (1)", "")
	local := strings.Replace(ro, o.name+"-ro.internal", o.name+".internal", 1)
	o.works(local, "SELECT count(*) FROM things", "1")
	o.refused(local, "INSERT INTO things VALUES (2)", "read-only transaction")
	o.add()

	there := func(url, query string) (string, error) {
		return o.b.Exec(ctx, containerName(o.name, o.replica().Number), "postgres", "psql", strings.Replace(strings.Replace(url, "-ro.internal", ".internal", 1), Hostname(o.name), "127.0.0.1", 1),
			"-XAtq", "-v", "ON_ERROR_STOP=1", "-c", query)
	}
	if got, err := there(ro, "SELECT count(*) FROM things"); err != nil || got != "1" {
		o.Fatalf("reading from the replica: %s, %v", got, err)
	}
	if _, err := there(strings.Replace(ro, "shop_a:", "shop_a:x", 1), "SELECT 1"); err == nil || !strings.Contains(err.Error(), "password authentication failed") {
		o.Errorf("with a wrong password: %v", err)
	}

	// A new password goes in both
	if why := o.done(o.m.Rotate(o.get(), "shop", "production", "test")); why != "" {
		o.Fatal(why)
	}
	rotated := o.secret("shop", "production", key)
	if rotated == ro {
		o.Error("the second secret has the old password")
	}
	// Someone who is connected while they're cut off
	ended := make(chan error, 1)
	go func() { _, err := there(rotated, "SELECT pg_sleep(60)"); ended <- err }()
	time.Sleep(2 * time.Second)
	if why := o.done(o.m.Unlink(o.get(), "shop", "production", false, "test")); why != "" {
		o.Fatal(why)
	}
	time.Sleep(time.Second)
	o.watch()
	select {
	case err := <-ended:
		if err == nil || !strings.Contains(err.Error(), "terminating connection") {
			o.Errorf("the connection ended with %v", err)
		}
	case <-time.After(15 * time.Second):
		o.Error("an unlinked app is still connected to the replica")
	}
	if _, err := there(rotated, "SELECT 1"); err == nil {
		o.Error("an unlinked app can sign in to the replica")
	}

	// Taken away with an operation of its own not needed
	if why := o.done(o.m.Link(o.get(), LinkRequest{App: "shop", Environment: "production"}, "test")); why != "" || o.secret("shop", "production", key) == "" {
		o.Fatalf("linked again: %s", why)
	}
	none := ""
	o.done(o.m.Link(o.get(), LinkRequest{App: "shop", Environment: "production", ReplicasSecret: &none}, "test"))
	if o.secret("shop", "production", key) != "" || o.secret("shop", "production", "DATABASE_URL") == "" {
		o.Error("the second secret is still there, or the first isn't")
	}
	o.done(o.m.Link(o.get(), LinkRequest{App: "shop", Environment: "production", ReplicasSecret: &key}, "test"))
	if got, err := there(o.secret("shop", "production", key), "SELECT count(*) FROM things"); err != nil || got != "1" {
		o.Errorf("with one added later: %s, %v", got, err)
	}
}

// killed stops Docktrine dead at each phase, and has it go on.
func (o *otherNode) killed() {
	o.create("18")
	want := o.write()
	for _, p := range phasesOf(&database.ManagedOperation{Kind: database.OperationReplicaAdd}) {
		o.at(p.name, errKilled)
		_, _, err := o.m.AddReplica(context.Background(), o.get(), ReplicaRequest{Node: "node-b"}, "test")
		o.must(err)
		o.m.wg.Wait()
		if op := o.lastOp(); op.Status != database.OperationRunning {
			o.Fatalf("killed at %s: %+v", p.name, op)
		}
		o.m.before = nil
		o.m.Resume()
		o.m.wg.Wait()
		if op := o.lastOp(); op.Status != database.OperationSucceeded {
			o.Fatalf("killed at %s: %s\n%s", p.name, op.Message, op.Log)
		}
		if got := o.same(); got != want {
			o.Errorf("killed at %s: %s, want %s", p.name, got, want)
		}
		o.at("remove", errKilled)
		_, _, err = o.m.RemoveReplica(o.get(), o.replica().Number, "test")
		o.must(err)
		o.m.wg.Wait()
		o.m.before = nil
		o.m.Resume()
		o.m.wg.Wait()
		if op := o.lastOp(); op.Status != database.OperationSucceeded || o.slots() != "0 0" || len(o.left()) > 0 {
			o.Fatalf("removing killed: %+v, %s, %v", op, o.slots(), o.left())
		}
	}
}

// fails has each phase fail: nothing stays of it.
func (o *otherNode) fails() {
	o.create("18")
	want := o.write()
	for _, p := range phasesOf(&database.ManagedOperation{Kind: database.OperationReplicaAdd}) {
		o.at(p.name, errors.New("made to fail"))
		if why := o.done(o.m.AddReplica(context.Background(), o.get(), ReplicaRequest{Node: "node-b"}, "test")); !strings.Contains(why, "made to fail. Nothing was changed") {
			o.Errorf("at %s: %q", p.name, why)
		}
		if len(o.get().Replicas()) != 0 || o.slots() != "0 0" || len(o.left()) > 0 || o.sum() != want {
			o.Errorf("failed at %s: %s, %v", p.name, o.slots(), o.left())
		}
	}
	o.m.before = nil
	o.add()
	o.at("copy", errors.New("made to fail"))
	o.done(o.m.RebuildReplica(o.get(), o.replica().Number, "test"))
	o.m.before = nil
	if r := o.watch(); r.State != database.ManagedReplicaLost || r.Reads || !strings.Contains(r.Message, "made to fail") {
		o.Errorf("half built: %+v", r)
	}
	o.readsFrom("127.0.0.1")
	if a := o.alerts(); !strings.HasPrefix(a, "critical ") || o.slots() != "0 0" {
		o.Errorf("%s, alerts: %s", o.slots(), a)
	}
	if why := o.done(o.m.RebuildReplica(o.get(), o.replica().Number, "test")); why != "" || o.watch().State != database.ManagedReplicaStreaming || o.alerts() != "" {
		o.Errorf("built again: %s, %s", why, o.alerts())
	}
}

func (o *otherNode) noRoom() {
	ctx := context.Background()
	o.create("18")
	o.write()
	enough := o.m.reserve
	o.m.reserve = func(total int64) int64 { return total }
	if _, _, err := o.m.AddReplica(ctx, o.get(), ReplicaRequest{Node: "node-b"}, "test"); err == nil || !strings.Contains(err.Error(), "Not enough room for a copy") {
		o.Errorf("without room: %v", err)
	}
	// It gets full meanwhile
	o.sql(`CREATE TABLE big AS SELECT i, repeat(md5(i::text), 20) AS v FROM generate_series(1, 700000) i`)
	o.m.reserve = enough
	o.m.before = func(_ *database.ManagedOperation, phase string) error {
		if phase == "copy" {
			o.m.reserve = func(total int64) int64 { return total }
		}
		return nil
	}
	why := o.done(o.m.AddReplica(ctx, o.get(), ReplicaRequest{Node: "node-b"}, "test"))
	o.m.before, o.m.reserve = nil, enough
	if !strings.Contains(why, ErrDiskFull.Error()) || o.slots() != "0 0" || len(o.left()) > 0 {
		o.Errorf("%s; %s, %v", why, o.slots(), o.left())
	}
}

func (o *otherNode) helperKilled() {
	ctx := context.Background()
	o.create("18")
	o.sql(`CREATE TABLE big AS SELECT i, repeat(md5(i::text), 20) AS v FROM generate_series(1, 700000) i`)
	killed := make(chan bool, 1)
	o.m.before = func(_ *database.ManagedOperation, phase string) error {
		if phase == "copy" {
			go func() {
				for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
					cs, _ := o.b.cli.ContainerList(ctx, container.ListOptions{Filters: filters.NewArgs(filters.Arg("label", deploy.LabelRole+"="+roleHelper))})
					for _, c := range cs {
						if strings.Contains(c.Command, "pg_basebackup") || strings.Contains(c.Command, "reserve=") {
							time.Sleep(300 * time.Millisecond)
							killed <- o.b.cli.ContainerKill(ctx, c.ID, "KILL") == nil
							return
						}
					}
				}
				killed <- false
			}()
		}
		return nil
	}
	why := o.done(o.m.AddReplica(ctx, o.get(), ReplicaRequest{Node: "node-b"}, "test"))
	o.m.before = nil
	if !<-killed {
		o.Fatal("the helper wasn't there to be killed")
	}
	if !strings.Contains(why, "killed") || o.slots() != "0 0" || len(o.left()) > 0 {
		o.Errorf("%q; %s, %v", why, o.slots(), o.left())
	}
}

// lostNode: the primary's log for a node that is gone stays within its limit.
func (o *otherNode) lostNode() {
	o.create("18")
	o.write()
	o.add()
	o.watch()
	back := o.away()
	// It once waited for the frozen node's connection, for as long as TCP
	// does. Now that ends after a minute without an answer
	took := o.fill(80)
	o.Logf("the checkpoint took %s", took)
	if took > 90*time.Second {
		o.Errorf("the checkpoint took %s", took)
	}
	r := o.becomes(database.ManagedReplicaLost)
	if r.Reads || !strings.Contains(r.Message, "no longer has the log") {
		o.Errorf("%+v", r)
	}
	if a := o.alerts(); !strings.HasPrefix(a, "critical ") || !strings.Contains(a, "Build it again") {
		o.Errorf("alerts: %s", a)
	}
	o.readsFrom("127.0.0.1")
	o.sql("CHECKPOINT")
	if got := o.sql(`SELECT (SELECT count(*) FROM pg_replication_slots) || ' ' || (SELECT sum(size) < 1300 * 1024 * 1024 FROM pg_ls_waldir())`); got != "0 true" {
		o.Errorf("what is kept for it: %s, %s", got, o.sql(`SELECT pg_size_pretty(sum(size)) FROM pg_ls_waldir()`))
	}
	// Destroying it would leave the copy
	d := o.get()
	_, _, err := o.m.Destroy(d, true, "test")
	o.must(err)
	o.m.wg.Wait()
	if op := o.lastOp(); op.Status != database.OperationFailed || !strings.Contains(op.Message, "nothing was destroyed") || o.get().State != database.ManagedRunning {
		o.Errorf("destroyed with a copy left: %+v", op)
	}
	back()
	if why := o.done(o.m.RebuildReplica(o.get(), r.Number, "test")); why != "" {
		o.Fatal(why)
	}
	o.same()

	// Only the test has a node on another one's network
	o.must(o.n.cli.NetworkDisconnect(context.Background(), networkName(o.name), o.id, true))
	_, _, err = o.m.Destroy(o.get(), true, "test")
	o.must(err)
	o.m.wg.Wait()
	if o.get() != nil || len(o.left()) > 0 {
		o.Errorf("destroyed: %v", o.left())
	}
}

// fill writes so many segments of log, nearly empty. It returns how long the
// checkpoint after them took.
func (o *otherNode) fill(segments int) time.Duration {
	o.Helper()
	for range segments {
		o.sql(`INSERT INTO t VALUES (0, 'x')`)
		o.sql(`SELECT pg_switch_wal()`)
	}
	began := time.Now()
	o.sql("CHECKPOINT")
	return time.Since(began)
}

func (o *otherNode) removedAway() {
	o.create("18")
	o.write()
	o.add()
	back := o.away()
	if r := o.becomes(database.ManagedReplicaUnreachable); r.Reads {
		o.Errorf("%+v", r)
	}
	o.readsFrom("127.0.0.1")
	o.done(o.m.RemoveReplica(o.get(), o.replica().Number, "test"))
	if op := o.lastOp(); op.Status != database.OperationSucceeded || !strings.Contains(op.Message, "once that answers") || o.slots() != "0 0" || len(o.get().Replicas()) != 0 {
		o.Errorf("%+v, %s", op, o.slots())
	}
	back()
	for end := time.Now().Add(time.Minute); len(o.left()) > 0 && time.Now().Before(end); time.Sleep(time.Second) {
		o.watch()
	}
	if left := o.left(); len(left) > 0 {
		o.Errorf("still there: %v", left)
	}
	// And it takes one again
	o.add()
	o.same()
}

// restored: after a restore in place it's copied again by itself.
func (o *otherNode) restored() {
	ctx := context.Background()
	o.create("18")
	want := o.write()
	o.must(o.m.WatchSnapshots(ctx, time.Now()))
	o.add()
	if s := o.snapshot(); s.Status != database.SnapshotOK {
		o.Fatalf("%+v", s)
	}
	at := time.Now()
	time.Sleep(1500 * time.Millisecond)
	o.sql(`DELETE FROM t WHERE i > 10`)
	o.sql(`SELECT pg_switch_wal()`)
	o.same()
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(time.Second) {
		o.must(o.m.WatchSnapshots(ctx, time.Now().Add(2*time.Minute)))
		if _, err := o.m.PlanRestore(ctx, o.get(), RestoreRequest{Time: &at, InPlace: true}); err == nil {
			break
		}
	}
	before := o.replica().Number
	if why := o.done(o.m.Restore(ctx, o.get(), RestoreRequest{Time: &at, InPlace: true}, "test")); why != "" {
		o.Fatal(why)
	}
	if r := o.replica(); r.State != database.ManagedReplicaOutdated || r.Reads {
		o.Errorf("just restored: %+v", r)
	}
	if got := o.slots(); got != "0 0" {
		o.Errorf("the restored one has slots and users of before: %s", got)
	}
	o.watch()
	o.m.wg.Wait()
	o.becomes(database.ManagedReplicaStreaming)
	if got := o.same(); got != want || o.replica().Number != before {
		o.Errorf("restored: %s, want %s", got, want)
	}
}

// fromS3 gets from there what the primary no longer has.
func (o *otherNode) fromS3() {
	ctx := context.Background()
	o.create("18")
	o.write()
	s3 := o.s3()
	(&outside{db: o.db}).connect(o.m)
	c, err := o.n.cli.ContainerInspect(ctx, s3.id)
	o.must(err)
	ip := c.NetworkSettings.Networks[networkName(o.name)].IPAddress
	// A development build's image isn't in a registry
	tools, err := o.n.cli.ImageSave(ctx, []string{toolsImage()})
	o.must(err)
	loaded, err := o.b.cli.ImageLoad(ctx, tools)
	o.must(err)
	io.Copy(io.Discard, loaded.Body)
	loaded.Body.Close()
	tools.Close()
	key := s3.join()
	o.must(o.m.ConfirmS3(o.get(), key.Key))
	o.must(o.m.WatchSnapshots(ctx, time.Now()))
	o.m.wg.Wait()
	o.add()
	// The name of the storage only Docker's DNS here knows
	name := containerName(o.name, o.replica().Number)
	hosts := func() {
		_, err := o.b.Exec(ctx, name, "root", "sh", "-c", "grep -q s3.test /etc/hosts || echo '"+ip+" s3.test' >>/etc/hosts")
		o.must(err)
	}
	hosts()
	o.watch()
	back := o.away()
	o.fill(80)
	for end := time.Now().Add(90 * time.Second); time.Now().Before(end); time.Sleep(time.Second) {
		if o.sql(`SELECT count(*) FROM pg_ls_archive_statusdir() WHERE name LIKE '%.ready'`) == "0" {
			break
		}
	}
	r := o.watch()
	if r.State != database.ManagedReplicaUnreachable || r.Reads {
		o.Errorf("away: %+v", r)
	}
	if got := o.sql(`SELECT count(*) FROM pg_replication_slots WHERE wal_status != 'lost'`); got != "1" {
		o.Errorf("%s slots kept again", got)
	}
	o.sql(`INSERT INTO t VALUES (-5, 'last')`)
	back()
	o.same()
	if r = o.becomes(database.ManagedReplicaStreaming); !r.Reads {
		o.Errorf("back: %+v", r)
	}
	if out, _ := o.b.Exec(ctx, name, "postgres", "cat", "/etc/docktrine/pgbackrest-s3.conf"); !strings.Contains(out, "repo1-s3-bucket=bucket") {
		o.Error("it has no config for S3")
	}
	o.must(o.m.RemoveS3(o.get()))
	o.watch()
	if out, _ := o.b.Exec(ctx, name, "postgres", "cat", "/etc/docktrine/pgbackrest-s3.conf"); out != "" {
		o.Error("it still has the keys of S3")
	}
}

func (o *otherNode) upgraded() {
	ctx := context.Background()
	o.m.driver = oldDriver{o.m.driver}
	o.create("18")
	want := o.write()
	o.must(o.m.WatchSnapshots(ctx, time.Now()))
	o.add()
	was, err := o.on("SHOW server_version")
	o.must(err)
	o.m.driver = o.m.driver.(oldDriver).Driver
	order := []string{}
	o.m.before = func(_ *database.ManagedOperation, phase string) error {
		if phase == "switch" {
			now, _ := o.on("SHOW server_version")
			order = append(order, now, o.sql("SHOW server_version"))
		}
		return nil
	}
	if why := o.done(o.m.Upgrade(ctx, o.get(), UpgradeRequest{}, "test")); why != "" {
		o.Fatal(why)
	}
	o.m.before = nil
	if len(order) != 2 || order[0] == was || order[1] != was {
		o.Errorf("before the primary went: %v, was %s", order, was)
	}
	o.becomes(database.ManagedReplicaStreaming)
	if got := o.same(); got != want {
		o.Errorf("%s, want %s", got, want)
	}
}
