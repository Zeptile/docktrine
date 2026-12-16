package hub

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// fakeIngress is the node's ingress and the routes to it.
type fakeIngress struct {
	binding  deploy.IngressBinding
	installs []deploy.IngressOptions
	hosts    []string // where each install connected
	// Routes by backend
	routes  map[string]int
	stopped bool
	started int
}

func (f *fakeIngress) GetIngressBinding(context.Context, *database.Server) (*deploy.IngressBinding, error) {
	b := f.binding
	return &b, nil
}
func (f *fakeIngress) InstallIngress(s *database.Server, opts deploy.IngressOptions) error {
	f.hosts = append(f.hosts, s.Host)
	f.installs = append(f.installs, opts)
	f.binding.Binds = splitTest(opts.Bind)
	return nil
}
func (f *fakeIngress) StartIngress(context.Context, *database.Server) ([]string, error) {
	if !f.stopped {
		return nil, nil
	}
	f.stopped = false
	f.started++
	return []string{deploy.IngressContainer}, nil
}
func (f *fakeIngress) RerouteIngress(_ context.Context, from, to, _ string) (int, func(), error) {
	n := f.routes[from]
	f.routes[to] += n
	delete(f.routes, from)
	return n, func() { f.routes[from] = n; delete(f.routes, to) }, nil
}

func splitTest(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

func TestMoveIngressOverTheNetwork(t *testing.T) {
	ns := setupNodes(t)
	ctx := context.Background()
	ns.self.reachable["10.88.0.16:2222"] = true
	// Behind an SSH tunnel: published on loopback, the gateway's end at 18001
	in := &fakeIngress{binding: deploy.IngressBinding{Port: 8880, Binds: []string{"127.0.0.1"}, Trusted: []string{"127.0.0.1/32"}},
		routes: map[string]int{"127.0.0.1:18001": 2}}
	ns.m.SetIngress(in)

	moved, err := ns.m.MoveNode(ctx, ns.server, nil)
	if err != nil {
		t.Fatal(err)
	}
	if moved.IngressHost != "10.88.0.16" || moved.IngressPort != 8880 {
		t.Errorf("moved: %+v", moved)
	}
	if stored, _ := ns.db.GetServerByName("n1"); stored.IngressHost != "10.88.0.16" || stored.IngressPort != 8880 {
		t.Errorf("stored: %+v", stored)
	}
	// Listens on the address too, the old tunnel still works
	if len(in.installs) != 1 || in.installs[0].Bind != "127.0.0.1,10.88.0.16" || in.installs[0].Port != 8880 {
		t.Errorf("installs: %+v", in.installs)
	}
	if in.routes["10.88.0.16:8880"] != 2 || len(in.routes) != 1 {
		t.Errorf("routes: %v", in.routes)
	}
	// The node's firewall lets the gateway in on 8880
	rules := ns.node.applied.Firewall[0].Rules
	if len(rules) != 4 || !strings.Contains(strings.Join(rules[1], " "), "-s 10.88.0.1/32 -p tcp --dport 8880") {
		t.Errorf("rules: %v", rules)
	}
	member, _ := ns.db.GetNetworkMemberByServer(ns.server.ID)
	if !strings.Contains(member.MovedFrom, `"ingress_bind":"127.0.0.1"`) {
		t.Errorf("moved_from: %s", member.MovedFrom)
	}

	// A reboot: the ingress didn't start, and the endpoint changed
	in.stopped = true
	ns.db.SetNetworkMemberSeen(member.ID, seenAt("198.51.100.7:40001"), now())
	ns.m.watchIngresses(ctx)
	if in.started != 1 {
		t.Errorf("not started after a new endpoint: %d", in.started)
	}
	// Same endpoint, checked a moment ago: left alone
	in.stopped = true
	ns.m.watchIngresses(ctx)
	if in.started != 1 {
		t.Errorf("checked again too soon: %d", in.started)
	}
	in.stopped = false

	// The way back: listens where it did, routes back to the tunnel
	stored, _ := ns.db.GetServerByName("n1")
	back, err := ns.m.LeaveNode(ctx, stored, nil)
	if err != nil {
		t.Fatal(err)
	}
	if back.IngressHost != "127.0.0.1" || back.IngressPort != 18001 {
		t.Errorf("back: %+v", back)
	}
	if last := in.installs[len(in.installs)-1]; last.Bind != "127.0.0.1" || last.Port != 8880 {
		t.Errorf("installs: %+v", in.installs)
	}
	if in.routes["127.0.0.1:18001"] != 2 || len(in.routes) != 1 {
		t.Errorf("routes: %v", in.routes)
	}
}

func TestMoveIngressUndoes(t *testing.T) {
	ns := setupNodes(t)
	ctx := context.Background()
	ns.self.reachable["10.88.0.16:2222"] = true
	in := &fakeIngress{binding: deploy.IngressBinding{Port: 8880, Binds: []string{"127.0.0.1"}},
		routes: map[string]int{"127.0.0.1:18001": 1}}
	ns.m.SetIngress(in)
	// The gateway gets no answer from the node's ingress
	ns.m.runtime.(*fakeAgent).unreachable = map[string]bool{"10.88.0.16:8880": true}

	_, err := ns.m.MoveNode(ctx, ns.server, nil)
	if err == nil || !strings.Contains(err.Error(), "can't reach n1's ingress at 10.88.0.16:8880") {
		t.Fatalf("err: %v", err)
	}
	stored, _ := ns.db.GetServerByName("n1")
	if stored.Host != "ssh://docktrine@192.0.2.10:2222" || stored.IngressHost != "127.0.0.1" || stored.IngressPort != 18001 {
		t.Errorf("not undone: %+v", stored)
	}
	if m, _ := ns.db.GetNetworkMemberByServer(ns.server.ID); m != nil {
		t.Errorf("still a member: %+v", m)
	}
	if last := in.installs[len(in.installs)-1]; last.Bind != "127.0.0.1" {
		t.Errorf("ingress not put back: %+v", in.installs)
	}
	if in.routes["127.0.0.1:18001"] != 1 || len(in.routes) != 1 {
		t.Errorf("routes: %v", in.routes)
	}
}

func TestMoveIngressEverywhere(t *testing.T) {
	ns := setupNodes(t)
	ns.self.reachable["10.88.0.16:2222"] = true
	// Listens everywhere and trusts private ranges: nothing to restart
	in := &fakeIngress{binding: deploy.IngressBinding{Port: 8880, Trusted: []string{"10.0.0.0/8"}},
		routes: map[string]int{"192.0.2.10:8880": 1}}
	ns.m.SetIngress(in)
	ns.server.IngressHost, ns.server.IngressPort = "192.0.2.10", 8880
	ns.db.UpdateServer(ns.server)
	moved, err := ns.m.MoveNode(context.Background(), ns.server, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(in.installs) != 0 || moved.IngressHost != "10.88.0.16" || in.routes["10.88.0.16:8880"] != 1 {
		t.Errorf("installs %+v, moved %+v, routes %v", in.installs, moved, in.routes)
	}
	member, _ := ns.db.GetNetworkMemberByServer(ns.server.ID)
	if strings.Contains(member.MovedFrom, "ingress_bind") {
		t.Errorf("moved_from: %s", member.MovedFrom)
	}
}

func now() time.Time { return time.Now() }

func seenAt(endpoint string) database.MemberSeen {
	t := time.Now().UTC()
	return database.MemberSeen{LastHandshakeAt: &t, Endpoint: endpoint}
}

// Leaving works over the old address: the gateway drops a leaving member's
// peer on its next pass, whatever step the leave is at.
func TestLeaveUsesOldAddress(t *testing.T) {
	ns := setupNodes(t)
	ctx := context.Background()
	ns.self.reachable["10.88.0.16:2222"] = true
	in := &fakeIngress{binding: deploy.IngressBinding{Port: 8880, Binds: []string{"127.0.0.1"}, Trusted: []string{"127.0.0.1/32"}},
		routes: map[string]int{}}
	ns.m.SetIngress(in)
	moved, err := ns.m.MoveNode(ctx, ns.server, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Saving the old address fails: the node stays, with its peer
	if _, err := ns.db.Exec(`CREATE TRIGGER no_update BEFORE UPDATE ON servers BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.m.LeaveNode(ctx, moved, nil); err == nil {
		t.Fatal("left without saving its address")
	}
	if got := in.hosts[len(in.hosts)-1]; got != "ssh://docktrine@192.0.2.10:2222" {
		t.Errorf("ingress restarted over %s", got)
	}
	if m, _ := ns.db.GetNetworkMemberByServer(ns.server.ID); m == nil || m.Status == wgnet.StatusLeaving {
		t.Errorf("stuck leaving: %+v", m)
	}
}
