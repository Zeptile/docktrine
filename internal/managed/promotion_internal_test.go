package managed

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
)

// The nodes of these tests are all Docker in Docker, each with an address on
// a private network of its own. A database's name is led to its primary by
// each node's own rules, as the gateway would.
//
// DOCKTRINE_TEST_LAB is a number for each process that runs at the same time.
// Those with the same tens share their nodes: see labMachines.
func labNumber() (number, group int) {
	number, _ = strconv.Atoi(os.Getenv("DOCKTRINE_TEST_LAB"))
	return number, number / 10
}

func labNetwork() string {
	_, group := labNumber()
	return fmt.Sprintf("docktrine-test-promotion-%d", group)
}

func labIP(i int) string {
	_, group := labNumber()
	return fmt.Sprintf("10.213.%d.%d", 77+group, 10+i)
}

type labNode struct {
	name, id, ip string
	// On the private network
	address string
	n       *node
	// Where the name leads to from here
	leads string
	cut   bool
}

type lab struct {
	// Its node is the primary's: see goes
	*dockerTest
	host  *node
	nodes []*labNode
	// Each process's rules, in the nat table
	chain string
	mu    sync.Mutex
}

// labMachines starts the nodes, for every test that uses them. With
// DOCKTRINE_TEST_LAB, from 1 to 99, they stay when it ends, and are used as
// they are if they run already: remove them by hand. They can be shared, but for the tests that cut nodes off or restart them.
func labMachines(t *testing.T) (host *node, machines []*labNode) {
	t.Helper()
	db := openDB(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s, err := db.ResolveServer("")
	must(err)
	host, err = connect(s)
	must(err)
	ctx := context.Background()
	must(deploy.EnsureImage(ctx, host.cli, otherImage))
	keep := os.Getenv("DOCKTRINE_TEST_LAB") != ""
	names := []string{"a", "b", "c"}
	connects := func(m *labNode) {
		m.n, err = connect(&database.Server{Name: m.name, Host: "tcp://" + m.ip + ":2375"})
		must(err)
		t.Cleanup(m.n.Close)
		must(m.answers())
		machines = append(machines, m)
	}
	if keep {
		for i, name := range names {
			if c, err := host.cli.ContainerInspect(ctx, labNetwork()+"-"+name); err == nil && c.State.Running {
				connects(&labNode{name: "lab-" + name, id: c.ID, ip: labIP(i)})
			}
		}
		if len(machines) > 0 {
			t.Cleanup(func() { host.Close() })
			return host, machines
		}
	}
	host.cli.NetworkRemove(ctx, labNetwork())
	net, err := host.cli.NetworkCreate(ctx, labNetwork(), network.CreateOptions{IPAM: &network.IPAM{Config: []network.IPAMConfig{{Subnet: strings.TrimSuffix(labIP(0), "10") + "0/24"}}}})
	must(err)
	t.Cleanup(func() {
		if !keep {
			host.cli.NetworkRemove(ctx, net.ID)
		}
		host.Close()
	})
	for i, name := range names {
		m := &labNode{name: "lab-" + name, ip: labIP(i)}
		opts := &container.HostConfig{Privileged: true, NetworkMode: container.NetworkMode(labNetwork())}
		// Its address is there before Docker starts what is published on it,
		// after a reboot too
		made, err := host.cli.ContainerCreate(ctx, &container.Config{Image: otherImage, Hostname: m.name, Env: []string{"DOCKER_TLS_CERTDIR="}, Entrypoint: []string{"sh", "-c",
			`for a in $(cat /address 2>/dev/null); do ip addr replace "$a/32" dev lo; done
rm -f /var/run/docker.pid /run/docker/containerd/containerd.pid
exec dockerd-entrypoint.sh dockerd -H tcp://0.0.0.0:2375 -H unix:///var/run/docker.sock --tls=false`}}, opts,
			&network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{labNetwork(): m.endpoint()}}, nil, labNetwork()+"-"+name)
		must(err)
		m.id = made.ID
		if !keep {
			t.Cleanup(func() { host.remove(m.id) })
		}
		must(host.cli.ContainerStart(ctx, m.id, container.StartOptions{}))
		connects(m)
	}
	return host, machines
}

func (m *labNode) endpoint() *network.EndpointSettings {
	return &network.EndpointSettings{IPAMConfig: &network.EndpointIPAMConfig{IPv4Address: m.ip}}
}

func (m *labNode) answers() error {
	for i := 0; ; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, err := m.n.cli.Ping(ctx)
		cancel()
		if err == nil || i == 90 {
			return err
		}
		time.Sleep(time.Second)
	}
}

// has loads images that the host has into a node: a development build's
// aren't in a registry, and the others needn't be fetched three times.
func (m *labNode) has(host *node, images ...string) error {
	ctx := context.Background()
	for _, image := range images {
		if there, err := m.n.hasImage(ctx, image); err != nil || there {
			if err != nil {
				return err
			}
			continue
		}
		if err := deploy.EnsureImage(ctx, host.cli, image); err != nil {
			return err
		}
		// By its tag, or it has no name there. Its digest stays the same
		tag, _, _ := strings.Cut(image, "@")
		from, err := host.cli.ImageSave(ctx, []string{tag})
		if err != nil {
			return err
		}
		into, err := m.n.cli.ImageLoad(ctx, from)
		from.Close()
		if err != nil {
			return err
		}
		io.Copy(io.Discard, into.Body)
		into.Body.Close()
	}
	return nil
}

func promotionTests(t *testing.T, open func(*testing.T, string) *dockerTest) {
	host, machines := labMachines(t)
	with := func(name string, nodes int, do func(*lab)) {
		t.Run(name, func(t *testing.T) {
			do(open(t, "test-pro-"+strings.ToLower(strings.ReplaceAll(name, " ", "-"))).lab(host, machines[:nodes]))
		})
	}
	with("planned", 3, (*lab).planned)
	with("snapshots", 2, (*lab).keepsSnapshots)
	with("refused", 2, (*lab).refusals)
	for _, p := range phasesOf(&database.ManagedOperation{Kind: database.OperationPromote}) {
		with("fails at "+p.name, 2, func(l *lab) { l.failsAt(p.name) })
		with("killed at "+p.name, 2, func(l *lab) { l.killedAt(p.name) })
	}
	with("not all received", 2, (*lab).notAllReceived)
	with("replica lost", 2, (*lab).replicaLost)
	with("cut off", 3, (*lab).cutOff)
	with("rebooted", 2, (*lab).rebooted)
	with("no room", 2, (*lab).noRoomForAnother)
	with("restarts", 2, (*lab).restarts)
}

func (d *dockerTest) lab(host *node, machines []*labNode) *lab {
	d.Helper()
	// Every process has a private network of its own
	number, _ := labNumber()
	networkIn(d.T, d.db, fmt.Sprintf("10.%d.0.0/16", 88+number))
	(&outside{db: d.db}).connect(d.m)
	d.m.reserve = func(total int64) int64 { return total / 100 }
	d.m.keepMost = keepLeast
	l := &lab{dockerTest: d, host: host, chain: fmt.Sprintf("TEST_%d", number)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	images := []string{deploy.HelperImage, d.m.version("18").Image, toolsImage()}
	for i, machine := range machines {
		m := *machine
		m.leads, m.cut = "", false
		s := &database.Server{Name: m.name, Host: "tcp://" + m.ip + ":2375"}
		d.must(d.db.CreateServer(s))
		member := &wgnet.Member{Kind: wgnet.KindNode, ServerID: &s.ID, PublicKey: base64.StdEncoding.EncodeToString([]byte(strings.Repeat(string(rune('k'+i)), 32)))}
		d.must(d.db.AddNetworkMember(member))
		m.address = member.Address
		d.must(m.answers())
		d.must(m.has(host, images...))
		l.nodes = append(l.nodes, &m)
	}
	for _, m := range l.nodes {
		l.in(m, "echo "+m.address+" >>/address; ip addr replace "+m.address+"/32 dev lo")
		l.connects(m)
	}
	d.n = l.nodes[0].n
	go func() { defer close(done); l.lead(ctx) }()
	d.Cleanup(func() {
		d.m.wg.Wait()
		cancel()
		<-done
		if m, _ := d.db.GetManagedDatabase(d.name); m != nil {
			removed, _ := d.db.RemovedManagedInstances(m.ID)
			all := append([]database.ManagedInstance{}, m.Instances...)
			for _, in := range append(all, removed...) {
				if err := d.m.cleanInstance(context.Background(), m, &in); err != nil {
					d.Errorf("cleaning up: %v", err)
				}
			}
			for _, x := range l.nodes {
				d.must(x.n.removeNetwork(context.Background(), targetOf(m, &m.Instances[0])))
				d.must(x.n.removeSnapshots(context.Background(), targetOf(m, &m.Instances[0])))
			}
		}
		for _, x := range l.nodes {
			l.in(x, "iptables -t nat -F "+l.chain+" 2>/dev/null || true; sed -i /^"+x.address+"$/d /address; ip addr del "+x.address+"/32 dev lo")
			d.n = x.n
			d.nothingLeft()
		}
		// What is deferred before closes this one
		d.n, _ = connect(&database.Server{Name: "x", Host: "tcp://" + l.nodes[0].ip + ":2375"})
	})
	return l
}

// in runs something as root on a node itself, cut off or not.
func (l *lab) in(m *labNode, script string) string {
	l.Helper()
	out, err := l.host.Exec(context.Background(), m.id, "root", "sh", "-c", script)
	if err != nil {
		l.Errorf("%s on %s: %v", script, m.name, err)
	}
	return out
}

// connects gives a node its ways to the others.
func (l *lab) connects(m *labNode) {
	l.Helper()
	for _, other := range l.nodes {
		if other.id != m.id {
			l.in(m, "ip route replace "+other.address+"/32 via "+other.ip)
		}
	}
}

func (l *lab) node(name string) *labNode {
	for _, m := range l.nodes {
		if m.name == name {
			return m
		}
	}
	l.Fatalf("no node %s", name)
	return nil
}

// lead has the primary's address go to its published port, or straight to
// its container on the same node, for new connections.
func (l *lab) lead(ctx context.Context) {
	for ctx.Err() == nil {
		time.Sleep(200 * time.Millisecond)
		d, err := l.db.GetManagedDatabase(l.name)
		if err != nil || d == nil || d.Primary() == nil || d.Primary().NodePort == 0 {
			continue
		}
		e, err := l.db.GetManagedEndpoint(d.ID, database.EndpointPrimary)
		if err != nil || e == nil {
			continue
		}
		l.mu.Lock()
		at := l.node(d.Primary().Server)
		for _, m := range l.nodes {
			if m.cut {
				continue
			}
			to := fmt.Sprintf("%s:%d", at.address, d.Primary().NodePort)
			if m == at {
				ask, cancel := context.WithTimeout(ctx, 2*time.Second)
				c, err := m.n.cli.ContainerInspect(ask, containerName(l.name, d.Primary().Number))
				cancel()
				if err != nil || c.NetworkSettings.Networks[networkName(l.name)] == nil || c.NetworkSettings.Networks[networkName(l.name)].IPAddress == "" {
					continue
				}
				to = c.NetworkSettings.Networks[networkName(l.name)].IPAddress + ":5432"
			}
			if to == m.leads {
				continue
			}
			if _, err := l.host.Exec(ctx, m.id, "root", "sh", "-c", fmt.Sprintf(`iptables -w -t nat -N %[1]s 2>/dev/null && iptables -w -t nat -I PREROUTING -j %[1]s
iptables -w -t nat -F %[1]s && iptables -w -t nat -A %[1]s -d %[2]s -p tcp --dport 5432 -j DNAT --to %[3]s`, l.chain, e.Address, to)); err == nil {
				m.leads = to
			}
		}
		l.mu.Unlock()
	}
}

// cutOffNode takes a node off every network. It goes on by itself.
func (l *lab) cutOffNode(m *labNode) {
	l.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	m.cut = true
	l.must(l.host.cli.NetworkDisconnect(context.Background(), labNetwork(), m.id, true))
	l.Cleanup(func() {
		if m.cut {
			l.heal(m)
		}
	})
}

func (l *lab) heal(m *labNode) {
	l.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	m.cut, m.leads = false, ""
	l.must(l.host.cli.NetworkConnect(context.Background(), labNetwork(), m.id, m.endpoint()))
	l.connects(m)
	for _, other := range l.nodes {
		if other != m && !other.cut {
			l.connects(other)
		}
	}
}

// reboot is a clean one, or as after a power cut.
func (l *lab) reboot(m *labNode, hard bool) {
	l.Helper()
	ctx := context.Background()
	if hard {
		l.must(l.host.cli.ContainerKill(ctx, m.id, "KILL"))
		l.must(l.host.cli.ContainerStart(ctx, m.id, container.StartOptions{}))
	} else {
		l.must(l.host.cli.ContainerRestart(ctx, m.id, container.StopOptions{}))
	}
	l.mu.Lock()
	m.leads = ""
	l.mu.Unlock()
	// Docker there, which may not be reached
	for i := 0; ; i++ {
		if _, err := l.host.Exec(ctx, m.id, "root", "docker", "ps"); err == nil {
			break
		} else if i == 90 {
			l.Fatalf("%s doesn't come back: %v", m.name, err)
		}
		time.Sleep(time.Second)
	}
	if !m.cut {
		l.connects(m)
		l.must(m.answers())
	}
}

// goes has the test's queries go to the primary, which is on this node.
func (l *lab) goes(name string) {
	l.Helper()
	if at := l.get().Primary().Server; at != name {
		l.Fatalf("the primary is on %s, want it on %s\n%s", at, name, l.lastLog())
	}
	l.n = l.node(name).n
}

func (l *lab) lastLog() string {
	ops, err := l.db.ListManagedOperations(l.get().ID, 1)
	l.must(err)
	return fmt.Sprintf("%s %s %s: %s\n%s", ops[0].Kind, ops[0].Phase, ops[0].Status, ops[0].Message, ops[0].Log)
}

func (l *lab) make(replicas ...string) {
	l.Helper()
	db, _, err := l.m.Create(context.Background(), CreateRequest{Name: l.name, Node: "lab-a", Version: "18", MemoryMB: 512}, "test")
	l.must(err)
	l.stanzas[db.Stanza] = true
	l.m.wg.Wait()
	l.expect(database.ManagedRunning)
	for _, name := range replicas {
		if why := l.done(l.m.AddReplica(context.Background(), l.get(), ReplicaRequest{Node: name}, "test")); why != "" {
			l.Fatalf("a replica on %s: %s\n%s", name, why, l.lastLog())
		}
	}
	l.watchAll()
	if !supervised(l.get()) || l.policy("lab-a", 1) != "no" {
		l.Errorf("Docker still starts the primary by itself: %s", l.policy("lab-a", 1))
	}
}

func (l *lab) policy(node string, number int) string {
	c, err := l.node(node).n.cli.ContainerInspect(context.Background(), containerName(l.name, number))
	if err != nil {
		return err.Error()
	}
	return string(c.HostConfig.RestartPolicy.Name)
}

func (l *lab) watchAll() {
	l.Helper()
	l.must(l.m.WatchReplicas(context.Background(), time.Now()))
}

// on asks an instance, wherever its node is.
func (l *lab) on(number int, query string) (string, error) {
	in := l.get().Instance(number)
	if in == nil {
		return "", errors.New("it's gone")
	}
	return l.host.Exec(context.Background(), l.node(in.Server).id, "root", "docker", "exec", "-u", "postgres", containerName(l.name, number),
		"psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-d", "postgres", "-c", query)
}

const labSum = `SELECT count(*) || ' ' || coalesce(sum(i), 0) FROM w`

// follows waits until an instance is a replica that has what the primary has.
func (l *lab) follows(number int) {
	l.Helper()
	var got, want string
	var err error
	for end := time.Now().Add(3 * time.Minute); time.Now().Before(end); time.Sleep(time.Second) {
		l.watchAll()
		in := l.get().Instance(number)
		if in == nil || in.Role != database.RoleReplica || in.State != database.ManagedReplicaStreaming {
			continue
		}
		want = l.sql(labSum)
		if got, err = l.on(number, labSum); err == nil && got == want {
			if recovering, _ := l.on(number, "SELECT pg_is_in_recovery()"); recovering != "t" {
				l.Fatalf("%d is no replica", number)
			}
			return
		}
	}
	l.Fatalf("%d has %q (%v), the primary %q; %+v\n%s", number, got, err, want, l.get().Instance(number), l.lastLog())
}

// writes has rows written to the primary, wherever it is, one by one. stop
// returns the ones that were confirmed, and the longest time without one.
func (l *lab) writes() (stop func() (confirmed []int, longest time.Duration)) {
	l.Helper()
	l.sql(`CREATE TABLE IF NOT EXISTS w (i int PRIMARY KEY, at timestamptz DEFAULT clock_timestamp())`)
	end, done := make(chan struct{}), make(chan struct{})
	var confirmed []int
	var longest time.Duration
	go func() {
		defer close(done)
		last := time.Now()
		for i := 1; ; i++ {
			select {
			case <-end:
				return
			default:
			}
			d, err := l.db.GetManagedDatabase(l.name)
			if err != nil || d == nil || d.Primary() == nil {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, err = l.node(d.Primary().Server).n.Exec(ctx, containerName(l.name, d.Primary().Number), "postgres", "psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-c", "INSERT INTO w VALUES ("+strconv.Itoa(i)+")")
			cancel()
			if err != nil {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			confirmed = append(confirmed, i)
			longest = max(longest, time.Since(last))
			last = time.Now()
		}
	}()
	return func() ([]int, time.Duration) { close(end); <-done; return confirmed, longest }
}

// hasAll says which confirmed rows aren't there.
func (l *lab) hasAll(confirmed []int) {
	l.Helper()
	there := map[string]bool{}
	for _, i := range strings.Fields(l.sql("SELECT i FROM w")) {
		there[i] = true
	}
	lost := []int{}
	for _, i := range confirmed {
		if !there[strconv.Itoa(i)] {
			lost = append(lost, i)
		}
	}
	if len(lost) > 0 {
		l.Errorf("%d of %d confirmed rows are lost: %v\n%s", len(lost), len(confirmed), lost, l.lastLog())
	}
}

func (l *lab) number(node string) int {
	l.Helper()
	for _, in := range l.get().Instances {
		if in.Server == node && (in.Role == database.RolePrimary || in.Role == database.RoleReplica) {
			return in.Number
		}
	}
	l.Fatalf("nothing on %s: %+v", node, l.get().Instances)
	return 0
}

func (l *lab) promote(node string, force bool) string {
	l.Helper()
	return l.done(l.m.Promote(context.Background(), l.get(), l.number(node), force, "test"))
}

func (l *lab) names(want string) {
	l.Helper()
	routes, err := l.db.ManagedRoutes(l.get().ID)
	l.must(err)
	for _, r := range routes {
		if r.Name == Hostname(l.name) {
			if at := l.node(want).address + ":" + strconv.Itoa(l.get().Primary().NodePort); len(r.Backends) != 1 || r.Backends[0].Address != at {
				l.Errorf("the name leads to %+v, want %s", r.Backends, at)
			}
		}
	}
}

// planned moves the primary while it's written to, and back.
func (l *lab) planned() {
	l.make("lab-b", "lab-c")
	stop := l.writes()
	time.Sleep(3 * time.Second)
	plan, err := l.m.PlanPromotion(context.Background(), l.get(), l.number("lab-b"))
	l.must(err)
	if plan.Force || failed(plan.Checks) || plan.From != "lab-a" || plan.Node != "lab-b" {
		l.Fatalf("%+v", plan)
	}
	l.measures("lab-a")
	began := time.Now()
	if why := l.promote("lab-b", false); why != "" {
		l.Fatalf("%s\n%s", why, l.lastLog())
	}
	took := time.Since(began)
	time.Sleep(3 * time.Second)
	confirmed, longest := stop()
	l.Logf("promoted in %s, %d rows written, away for %s\n%s", took.Round(time.Second), len(confirmed), longest.Round(100*time.Millisecond), l.lastLog())
	l.goes("lab-b")
	l.names("lab-b")
	l.hasAll(confirmed)
	l.measures("lab-b")
	if d := l.get(); d.Epoch != 2 || len(d.Fenced()) != 0 || len(d.Replicas()) != 2 || l.policy("lab-b", 2) != "no" || l.policy("lab-a", 1) != "unless-stopped" {
		l.Errorf("%+v, %s, %s", d, l.policy("lab-b", 2), l.policy("lab-a", 1))
	}
	l.sql(`INSERT INTO w VALUES (-1)`)
	l.follows(1)
	l.follows(3)
	if _, err := l.on(1, `INSERT INTO w VALUES (-2)`); err == nil || !strings.Contains(err.Error(), "read-only") {
		l.Errorf("the old primary takes writes: %v", err)
	}
	// Nothing keeps the log for one that isn't there
	if got := l.sql(`SELECT string_agg(slot_name, ' ' ORDER BY slot_name) FROM pg_replication_slots`); got != "docktrine_1 docktrine_3" {
		l.Errorf("slots %q", got)
	}
	if got, _ := l.on(1, `SELECT count(*) FROM pg_replication_slots`); got != "0" {
		l.Errorf("the old primary keeps %s slots", got)
	}

	// And back, with the second one's own snapshots left behind
	if why := l.promote("lab-a", false); why != "" {
		l.Fatalf("back: %s\n%s", why, l.lastLog())
	}
	l.goes("lab-a")
	l.names("lab-a")
	l.hasAll(confirmed)
	l.sql(`INSERT INTO w VALUES (-3)`)
	l.follows(2)
	l.follows(3)
	if d := l.get(); d.Epoch != 3 {
		l.Errorf("epoch %d", d.Epoch)
	}
}

// measures: it's the primary there that is measured, and its queries counted.
func (l *lab) measures(node string) {
	l.Helper()
	l.look(time.Now())
	d := l.get()
	s := l.m.monitor.of(d.ID)
	if s.server != node || s.why != "" || s.last == nil || s.last.SizeBytes == 0 || s.trouble != "" || s.counts == nil || s.countsOf != d.Primary().Number {
		l.Errorf("measured on %s, want %s: %+v", s.server, node, s)
	}
}

// keepsSnapshots: they go on, on the new node and in S3, and what was before
// can be restored from S3.
func (l *lab) keepsSnapshots() {
	ctx := context.Background()
	l.make("lab-b")
	host := *l.dockerTest
	host.n = l.host
	s3 := host.s3On(labNetwork())
	s3.d = l.dockerTest
	server := &s3Server{d: &host, id: s3.id, cert: s3.cert}
	server.start()
	(&outside{db: l.db}).connect(l.m)
	l.sql(`CREATE TABLE w (i int PRIMARY KEY); INSERT INTO w SELECT generate_series(1, 1000)`)
	s3.join()
	l.sql(`INSERT INTO w VALUES (2000)`)
	time.Sleep(2 * time.Second)
	before := time.Now()
	time.Sleep(2 * time.Second)
	l.sql(`INSERT INTO w VALUES (3000)`)
	want := l.sql(labSum)
	for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); time.Sleep(2 * time.Second) {
		l.watch()
		if at := s3.target(); at.To != nil && at.To.After(before) {
			break
		}
	}
	if why := l.promote("lab-b", false); why != "" {
		l.Fatalf("%s\n%s", why, l.lastLog())
	}
	l.goes("lab-b")
	l.sql(`INSERT INTO w VALUES (4000)`)
	after := l.sql(labSum)
	time.Sleep(2 * time.Second)
	later := time.Now()
	s3.until("snapshots of the new primary in both places", func(node, s3 TargetStatus) bool {
		return node.State == database.TargetOK && s3.State == database.TargetOK && node.PausedAt == nil && s3.PausedAt == nil && s3.To != nil && s3.To.After(later)
	})
	_, list, err := l.m.Snapshots(l.get(), time.Now())
	l.must(err)
	for _, s := range list {
		l.Logf("%s %s %s %s", s.Target, s.Type, s.Status, s.Label)
	}
	if own := only(list, database.TargetNode); len(own) != 1 || own[0].Type != "full" || own[0].Status != database.SnapshotOK {
		l.Errorf("on the new node: %+v", own)
	}
	// Before the promotion, on the old timeline, and after it
	restore := func(name string, req RestoreRequest, want string) {
		l.Helper()
		req.Name, req.Node, req.From = name, "lab-b", database.TargetS3
		d, _, err := l.m.Restore(ctx, l.get(), req, "test")
		l.must(err)
		l.m.wg.Wait()
		if d, err = l.db.GetManagedDatabase(name); err != nil || d.State != database.ManagedRunning {
			l.Fatalf("%s: %+v, %v", name, d, err)
		}
		t := targetOf(d, d.Primary())
		got, err := l.node("lab-b").n.Exec(ctx, t.in.Container, "postgres", "psql", "-XAtq", "-c", labSum)
		if err != nil || got != want {
			l.Errorf("%s has %q, %v, want %q", name, got, err, want)
		}
		_, _, err = l.m.Destroy(d, true, "test")
		l.must(err)
		l.m.wg.Wait()
	}
	restore("test-pro-before", RestoreRequest{Time: &before}, "1001 502500")
	restore("test-pro-after", RestoreRequest{Time: &later}, after)
	if want == after {
		l.Error("nothing was written after it")
	}
}

func (l *lab) refusals() {
	ctx := context.Background()
	l.make("lab-b")
	l.sql(`CREATE TABLE w (i int PRIMARY KEY)`)
	if _, _, err := l.m.Promote(ctx, l.get(), 2, true, "test"); !errors.Is(err, ErrNoForce) {
		l.Errorf("by force with the primary there: %v", err)
	}
	if _, _, err := l.m.Promote(ctx, l.get(), 1, false, "test"); !errors.Is(err, database.ErrNoReplica) {
		l.Errorf("the primary itself: %v", err)
	}
	var refused *PreflightError
	refuse := func(what, why string) {
		l.Helper()
		if _, _, err := l.m.Promote(ctx, l.get(), 2, false, "test"); !errors.As(err, &refused) || !strings.Contains(err.Error(), why) {
			l.Errorf("%s: %v, want %q", what, err, why)
		}
	}
	reserve := l.m.reserve
	l.m.reserve = func(total int64) int64 { return total }
	refuse("without room", "Not enough room")
	l.m.reserve = reserve
	// A replica that isn't connected
	name := containerName(l.name, 2)
	l.must(l.node("lab-b").n.cli.ContainerStop(ctx, name, container.StopOptions{}))
	refuse("a stopped replica", "doesn't get the primary's changes")
	l.must(l.node("lab-b").n.cli.ContainerStart(ctx, name, container.StartOptions{}))
	l.follows(2)
	_, _, err := l.m.Stop(l.get(), "test")
	l.must(err)
	l.m.wg.Wait()
	refuse("stopped", "is stopped")
	_, _, err = l.m.Start(l.get(), "test")
	l.must(err)
	l.m.wg.Wait()
	l.follows(2)
	// Without the primary only by force
	l.cutOffNode(l.node("lab-a"))
	var force *ErrNeedsForce
	if _, _, err := l.m.Promote(ctx, l.get(), 2, false, "test"); !errors.As(err, &force) {
		l.Errorf("without the primary: %v", err)
	}
	l.heal(l.node("lab-a"))
	// Its data says that it's the primary's: it's never started as a replica
	d := l.get()
	old, err := l.m.replicaTarget(d, d.Primary())
	l.must(err)
	if _, err := l.m.writeReplica(ctx, l.node("lab-a").n, old); err == nil || !strings.Contains(err.Error(), "isn't a replica's") {
		l.Errorf("a primary's data as a replica: %v", err)
	}
}

// goesOn checks a database that went one way or the other: one primary, one
// replica, nothing lost.
func (l *lab) goesOn(node string, confirmed []int) {
	l.Helper()
	l.goes(node)
	l.names(node)
	l.hasAll(confirmed)
	l.sql(`INSERT INTO w VALUES (-1) ON CONFLICT DO NOTHING`)
	other := "lab-a"
	if node == other {
		other = "lab-b"
	}
	l.follows(l.number(other))
	if d := l.get(); len(d.Fenced()) != 0 {
		l.Errorf("fenced: %+v", d.Fenced())
	}
}

func (l *lab) failsAt(phase string) {
	l.make("lab-b")
	stop := l.writes()
	time.Sleep(time.Second)
	l.at(phase, errors.New("no"))
	why := l.promoteAnyway("lab-b")
	l.m.before = nil
	want := "lab-a"
	switch phase {
	case "switch":
		// The replica had taken over: it goes on by itself
		want = "lab-b"
		l.restart()
	case "rejoin":
		want = "lab-b"
	default:
		if !strings.Contains(why, "goes on, with nothing lost") {
			l.Errorf("%q\n%s", why, l.lastLog())
		}
	}
	confirmed, _ := stop()
	if phase == "rejoin" {
		// The old one gets another replica instead
		l.goes(want)
		l.hasAll(confirmed)
		l.fencesUntil(func(d *database.ManagedDatabase) bool { return len(d.Replicas()) == 1 })
		l.follows(3)
		return
	}
	l.goesOn(want, confirmed)
	if got, _ := l.on(2, `SELECT count(*) FROM pg_replication_slots`); want == "lab-a" && got != "0" {
		l.Errorf("the replica keeps %s slots", got)
	}
	// It can be done after all
	if want == "lab-a" {
		if why := l.promote("lab-b", false); why != "" {
			l.Fatalf("again: %s\n%s", why, l.lastLog())
		}
		l.goesOn("lab-b", confirmed)
	}
}

// promoteAnyway is promote for one that may not be finished.
func (l *lab) promoteAnyway(node string) string {
	l.Helper()
	_, op, err := l.m.Promote(context.Background(), l.get(), l.number(node), false, "test")
	l.must(err)
	l.m.wg.Wait()
	ops, err := l.db.ListManagedOperations(op.DatabaseID, 1)
	l.must(err)
	return ops[0].Message
}

func (l *lab) killedAt(phase string) {
	l.make("lab-b")
	stop := l.writes()
	time.Sleep(time.Second)
	l.at(phase, errKilled)
	l.promoteAnyway("lab-b")
	reserve := l.m.reserve
	time.Sleep(time.Second)
	l.m = New(l.db, l.m.driver)
	(&outside{db: l.db}).connect(l.m)
	l.m.reserve, l.m.keepMost = reserve, keepLeast
	l.m.Resume()
	l.m.wg.Wait()
	confirmed, _ := stop()
	l.goesOn("lab-b", confirmed)
}

// notAllReceived: a replica that lacks something isn't promoted.
func (l *lab) notAllReceived() {
	l.make("lab-b")
	stop := l.writes()
	l.m.before = func(_ *database.ManagedOperation, p string) error {
		if p == "fence" {
			_, err := l.on(2, "SELECT pg_wal_replay_pause()")
			l.sql(`CREATE TABLE more AS SELECT generate_series(1, 1000)`)
			return err
		}
		return nil
	}
	why := l.promoteAnyway("lab-b")
	if !strings.Contains(why, "lacks the last") {
		l.Errorf("%q\n%s", why, l.lastLog())
	}
	confirmed, longest := stop()
	l.Logf("%s; away for %s", why, longest.Round(time.Second))
	l.goesOn("lab-a", confirmed)
}

// replicaLost: the replica's node goes away once it was told to take writes.
// The old primary goes on, and whatever the other one is by then it's copied
// again.
func (l *lab) replicaLost() {
	l.make("lab-b")
	stop := l.writes()
	time.Sleep(time.Second)
	b := l.node("lab-b")
	l.m.before = func(_ *database.ManagedOperation, p string) error {
		if p == "switch" {
			l.cutOffNode(b)
			return errors.New("its node is gone")
		}
		return nil
	}
	why := l.promoteAnyway("lab-b")
	l.m.before = nil
	l.goes("lab-a")
	l.names("lab-a")
	l.Log(why)
	if out, err := l.on(2, "SELECT pg_is_in_recovery()"); err != nil || out != "f" {
		l.Errorf("it wasn't promoted: %s, %v", out, err)
	}
	confirmed, _ := stop()
	l.hasAll(confirmed)
	l.sql(`INSERT INTO w VALUES (-1)`)
	if d := l.get(); d.Epoch != 2 || d.Instance(2).State != database.ManagedReplicaOutdated {
		l.Errorf("%+v", d)
	}
	l.heal(b)
	l.watchAll()
	l.m.wg.Wait()
	l.follows(2)
	// And the timeline that it took isn't taken again
	if why := l.promote("lab-b", false); why != "" {
		l.Fatalf("again: %s\n%s", why, l.lastLog())
	}
	l.goesOn("lab-b", confirmed)
	if got := l.sql(`SELECT left(pg_walfile_name(pg_current_wal_lsn()), 8)`); got != "00000003" {
		l.Errorf("on timeline %s", got)
	}
}

// fencesUntil looks after old primaries until something is so.
func (l *lab) fencesUntil(ok func(*database.ManagedDatabase) bool) {
	l.Helper()
	now := time.Now()
	for end := now.Add(4 * time.Minute); time.Now().Before(end); time.Sleep(time.Second) {
		done, err := l.m.WatchFences(context.Background(), time.Now())
		l.must(err)
		done()
		l.m.wg.Wait()
		if ok(l.get()) {
			return
		}
	}
	l.Fatalf("it never was: %+v\n%s", l.get().Instances, l.lastLog())
}

func (l *lab) fenceAlert() string {
	l.Helper()
	list, err := l.db.ListAlerts(true, 100)
	l.must(err)
	for _, a := range list {
		if a.Kind == database.AlertDatabaseFence && a.ResolvedAt == nil {
			return a.Severity + " " + a.Message
		}
	}
	return ""
}

// strayWrites is an app on the old primary's own node, which writes straight
// to it, and notes when it could.
func (l *lab) strayWrites(m *labNode, number int) {
	l.Helper()
	l.in(m, `cat >/stray.sh <<'E'
i=1000000
while [ ! -f /stop ]; do i=$((i+1)); docker exec -u postgres `+containerName(l.name, number)+` psql -XAtq -v ON_ERROR_STOP=1 -c "INSERT INTO w VALUES ($i) RETURNING (extract(epoch FROM clock_timestamp())*1e9)::int8" 2>/dev/null >>/strays; sleep 0.05; done
E
rm -f /strays /stop; touch /strays; (setsid sh /stray.sh >/dev/null 2>&1 &)`)
	l.Cleanup(func() { l.in(m, "touch /stop") })
}

func (l *lab) strays(m *labNode) (count int, last time.Time) {
	l.Helper()
	out := strings.Fields(l.in(m, "wc -l </strays; tail -n 1 /strays"))
	count, _ = strconv.Atoi(out[0])
	if len(out) > 1 {
		ns, _ := strconv.ParseInt(out[1], 10, 64)
		last = time.Unix(0, ns)
	}
	return count, last
}

// cutOff is what forcing is for: the primary's node is gone, but only from
// here. Its database runs on, and an app there writes to it. Once it's back
// it must never take writes again.
func (l *lab) cutOff() {
	l.make("lab-b", "lab-c")
	a := l.node("lab-a")
	stop := l.writes()
	time.Sleep(3 * time.Second)
	l.watchAll()
	l.strayWrites(a, 1)
	time.Sleep(2 * time.Second)
	l.cutOffNode(a)
	cutAt := time.Now()
	confirmed, _ := stop()
	time.Sleep(3 * time.Second)

	plan, err := l.m.PlanPromotion(context.Background(), l.get(), 2)
	l.must(err)
	if !plan.Force || failed(plan.Checks) || plan.LagAt == nil {
		l.Fatalf("%+v", plan)
	}
	for _, c := range plan.Checks {
		l.Logf("%s %s: %s %s", c.Status, c.ID, c.Title, c.Detail)
	}
	if why := l.promote("lab-b", true); why != "" {
		l.Fatalf("%s\n%s", why, l.lastLog())
	}
	l.Log(l.lastLog())
	l.goes("lab-b")
	l.names("lab-b")
	if ports, err := l.db.ManagedFencedPorts(); err != nil || len(ports) != 1 || ports[0].Server != "lab-a" || ports[0].Port == 0 {
		l.Errorf("the gateway still leads to it: %+v, %v", ports, err)
	}
	there := map[string]bool{}
	for _, i := range strings.Fields(l.sql("SELECT i FROM w")) {
		there[i] = true
	}
	lost := 0
	for _, i := range confirmed {
		if !there[strconv.Itoa(i)] {
			lost++
		}
	}
	l.Logf("%d of %d confirmed rows were lost", lost, len(confirmed))
	if lost > 5 {
		l.Errorf("%d rows are lost of a replica that streamed", lost)
	}
	l.sql(`INSERT INTO w VALUES (-1)`)
	l.follows(3)

	// The loops of a server, from here on
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan struct{})
	go func() { defer close(ran); l.m.Run(ctx) }()
	defer func() { cancel(); <-ran; l.m.wg.Wait() }()
	for end := time.Now().Add(time.Minute); l.fenceAlert() == "" && time.Now().Before(end); time.Sleep(time.Second) {
	}
	if a := l.fenceAlert(); !strings.HasPrefix(a, "critical ") || !strings.Contains(a, "lab-a") {
		l.Errorf("alert %q", a)
	}
	if in := l.get().Instance(1); in.Role != database.RoleFenced || in.Fence != database.FencePending {
		l.Errorf("%+v", in)
	}
	count, last := l.strays(a)
	if count == 0 || last.Before(cutAt) {
		l.Fatalf("the app there doesn't write: %d, %s", count, last)
	}
	if _, _, err := l.m.RemoveReplica(l.get(), 1, "test"); !errors.Is(err, database.ErrNotFenced) {
		l.Errorf("removing it while it may run: %v", err)
	}

	l.heal(a)
	healed := time.Now()
	for end := time.Now().Add(time.Minute); time.Now().Before(end) && l.get().Instance(1).Fence == database.FencePending; time.Sleep(100 * time.Millisecond) {
	}
	if in := l.get().Instance(1); in.Fence == database.FencePending {
		l.Fatalf("it's never stopped: %+v", in)
	}
	count, last = l.strays(a)
	l.Logf("the app wrote for %s after the node was back, %d rows in all", last.Sub(healed).Round(10*time.Millisecond), count)
	if last.Sub(healed) > 15*time.Second {
		l.Error("that is too long")
	}
	time.Sleep(3 * time.Second)

	// It gets a new replica, and its data stays
	for end := time.Now().Add(4 * time.Minute); time.Now().Before(end) && (len(l.get().Replicas()) != 2 || l.get().Instance(1).Fence != database.FenceKept); time.Sleep(time.Second) {
	}
	l.follows(4)
	if now, _ := l.strays(a); now != count {
		l.Errorf("it took %d writes more", now-count)
	}
	if got := l.sql(`SELECT count(*) FROM w WHERE i > 1000000`); l.fenceAlert() != "" {
		l.Errorf("still an alert: %s (%s)", l.fenceAlert(), got)
	}
	// Not after a reboot either, clean or not
	for _, hard := range []bool{false, true} {
		l.reboot(a, hard)
		time.Sleep(5 * time.Second)
		if out := l.in(a, "docker ps -a --format '{{.Names}}'"); strings.Contains(out, containerName(l.name, 1)+"\n") || strings.HasSuffix(out, containerName(l.name, 1)) {
			l.Errorf("after a reboot: %s", out)
		}
		l.follows(4)
	}
	if now, _ := l.strays(a); now != count {
		l.Errorf("it took %d writes more after reboots", now-count)
	}
	if there, err := a.n.volume(ctx, targetOf(l.get(), l.get().Instance(1)), containerName(l.name, 1)); err != nil || !there {
		l.Errorf("its data is gone: %v", err)
	}

	// Which is deleted a week later
	done, err := l.m.WatchFences(ctx, time.Now().Add(database.KeepFenced+time.Hour))
	l.must(err)
	done()
	for end := time.Now().Add(time.Minute); l.get().Instance(1) != nil && time.Now().Before(end); time.Sleep(time.Second) {
	}
	l.watchAll()
	vs, err := a.n.cli.VolumeList(ctx, volume.ListOptions{Filters: filters.NewArgs(filters.Arg("label", LabelInstance+"=1"))})
	l.must(err)
	if len(vs.Volumes) != 0 || l.get().Instance(1) != nil {
		l.Errorf("a week later: %+v", vs.Volumes)
	}
}

// rebooted: the primary's node restarts while it's cut off, so that Docker
// there would start the old primary with nobody to ask.
func (l *lab) rebooted() {
	l.make("lab-b")
	a := l.node("lab-a")
	stop := l.writes()
	time.Sleep(2 * time.Second)
	l.watchAll()
	stop()
	l.cutOffNode(a)
	if why := l.promote("lab-b", true); why != "" {
		l.Fatalf("%s\n%s", why, l.lastLog())
	}
	l.goes("lab-b")
	l.strayWrites(a, 1)
	time.Sleep(time.Second)
	for _, hard := range []bool{true, false} {
		l.reboot(a, hard)
		l.strayWrites(a, 1)
		time.Sleep(5 * time.Second)
		if n, _ := l.strays(a); n != 0 {
			l.Errorf("it took %d writes after a reboot", n)
		}
		if out := l.in(a, "docker ps --format '{{.Names}}'"); out != "" {
			l.Errorf("runs after a reboot: %s", out)
		}
	}
	l.heal(a)
	l.fencesUntil(func(d *database.ManagedDatabase) bool { return len(d.Replicas()) == 1 })
	l.follows(3)
	if n, _ := l.strays(a); n != 0 {
		l.Errorf("it took %d writes", n)
	}
	// Someone who doesn't need the old data
	if why := l.done(l.m.RemoveReplica(l.get(), 1, "test")); why != "" || l.get().Instance(1) != nil {
		l.Errorf("removing it: %s, %+v", why, l.get().Instances)
	}
	l.follows(3)
}

// noRoomForAnother: the old primary is stopped, and that's it.
func (l *lab) noRoomForAnother() {
	l.make("lab-b")
	l.sql(`CREATE TABLE w (i int PRIMARY KEY)`)
	a := l.node("lab-a")
	l.watchAll()
	l.cutOffNode(a)
	if why := l.promote("lab-b", true); why != "" {
		l.Fatalf("%s\n%s", why, l.lastLog())
	}
	l.goes("lab-b")
	l.heal(a)
	reserve := l.m.reserve
	l.m.reserve = func(total int64) int64 { return total }
	l.fencesUntil(func(d *database.ManagedDatabase) bool { return d.Instance(1).Fence == database.FenceKept })
	if in := l.get().Instance(1); !strings.Contains(in.Message, "Not enough room") || len(l.get().Replicas()) != 0 {
		l.Errorf("%+v", in)
	}
	l.m.reserve = reserve
	// Without a replica Docker starts the primary again by itself, once the
	// old one is gone for good
	if why := l.done(l.m.RemoveReplica(l.get(), 1, "test")); why != "" {
		l.Error(why)
	}
	l.watchAll()
	if l.policy("lab-b", 2) != "unless-stopped" || supervised(l.get()) {
		l.Errorf("%s", l.policy("lab-b", 2))
	}
	// Destroying it takes both nodes' snapshots along
	if why := l.done(l.m.AddReplica(context.Background(), l.get(), ReplicaRequest{Node: "lab-a"}, "test")); why != "" {
		l.Error(why)
	}
}

// restarts: a primary with replicas is started by the watch, after a crash
// and after a reboot of its node, and never when it was stopped on purpose.
func (l *lab) restarts() {
	ctx := context.Background()
	l.make("lab-b")
	l.sql(`CREATE TABLE w (i int PRIMARY KEY); INSERT INTO w VALUES (1)`)
	a, name := l.node("lab-a"), containerName(l.name, 1)
	runs := func() bool {
		c, err := a.n.cli.ContainerInspect(ctx, name)
		l.must(err)
		return c.State.Running
	}
	again := func(after string) {
		l.Helper()
		if runs() {
			l.Errorf("after %s it runs by itself", after)
		}
		l.watchAll()
		if !runs() {
			l.Fatalf("after %s it isn't started", after)
		}
		l.follows(2)
	}
	l.must(a.n.cli.ContainerKill(ctx, name, "KILL"))
	time.Sleep(time.Second)
	again("a crash")
	l.reboot(a, false)
	again("a reboot")
	l.reboot(a, true)
	again("a power cut")
	_, _, err := l.m.Stop(l.get(), "test")
	l.must(err)
	l.m.wg.Wait()
	l.watchAll()
	if runs() {
		l.Error("it was stopped on purpose")
	}
	_, _, err = l.m.Start(l.get(), "test")
	l.must(err)
	l.m.wg.Wait()
	l.follows(2)
	if !slices.Equal([]string{l.policy("lab-a", 1), l.policy("lab-b", 2)}, []string{"no", "unless-stopped"}) {
		l.Errorf("%s %s", l.policy("lab-a", 1), l.policy("lab-b", 2))
	}
}
