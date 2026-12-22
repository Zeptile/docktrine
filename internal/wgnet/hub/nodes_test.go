package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// fakeNode is a node's agent and Docker.
type fakeNode struct {
	fakeAgent
	pings []string
	host  string
	// wireguard-go swaps, the old containers removed after, and what a swap
	// fails with
	swaps, swappedRemoved int
	swapErr               error
	// The node is gone after its swap
	swapDown bool
}

func (f *fakeNode) SwapUserspace(context.Context) error {
	if f.swapErr != nil {
		return f.swapErr
	}
	f.swaps++
	if f.swapDown {
		f.state = "exited"
	}
	return nil
}
func (f *fakeNode) RemoveSwapped(context.Context) error { f.swappedRemoved++; return nil }

func (f *fakeNode) HostKeys(context.Context) ([]string, error) {
	return []string{"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl node"}, nil
}
func (f *fakeNode) Ping(context.Context) error { f.pings = append(f.pings, f.host); return nil }
func (f *fakeNode) Close()                     {}
func (f *fakeNode) Teardown(context.Context) error {
	f.calls = append(f.calls, "teardown")
	f.applied, f.mode, f.state = nil, "", ""
	return nil
}

// fakeSelf is Docktrine's stack: SSH at reachable answers.
type fakeSelf struct {
	reachable  map[string]bool
	reconciled int
}

func (f *fakeSelf) Reconcile(context.Context) error { f.reconciled++; return nil }
func (f *fakeSelf) Dial(_ context.Context, addr string) (net.Conn, error) {
	if !f.reachable[addr] {
		return nil, errors.New("i/o timeout")
	}
	a, b := net.Pipe()
	go func() { b.Write([]byte("SSH-2.0-OpenSSH_9.6\r\n")); b.Close() }()
	return a, nil
}

type nodeSetup struct {
	m      *Manager
	db     *database.DB
	node   *fakeNode
	self   *fakeSelf
	trust  map[string][]string
	server *database.Server
	gw     *fakeAgent
}

func setupNodes(t *testing.T) *nodeSetup {
	m, db, gw := setup(t)
	ctx := context.Background()
	if _, err := m.Enable(ctx, wgnet.Network{Endpoint: "wg.test"}); err != nil {
		t.Fatal(err)
	}
	_, nkey, _ := wgnet.GenerateKey()
	ns := &nodeSetup{m: m, db: db, gw: gw, node: &fakeNode{fakeAgent: fakeAgent{key: nkey}},
		self: &fakeSelf{reachable: map[string]bool{}}, trust: map[string][]string{}}
	m.SetSelf(ns.self)
	m.connectNode = func(s *database.Server) (NodeAgent, error) { ns.node.host = s.Host; return ns.node, nil }
	m.trustKeys = func(host string, port int, keys []string) error {
		if keys == nil {
			delete(ns.trust, host)
		} else {
			ns.trust[host] = keys
		}
		return nil
	}
	ns.server = &database.Server{Name: "n1", Host: "ssh://docktrine@192.0.2.10:2222", IngressHost: "127.0.0.1", IngressPort: 18001}
	if err := db.CreateServer(ns.server); err != nil {
		t.Fatal(err)
	}
	old := nodeWait
	nodeWait = 2 * time.Second
	t.Cleanup(func() { nodeWait = old })
	return ns
}

func TestMoveAndLeave(t *testing.T) {
	ns := setupNodes(t)
	ctx := context.Background()
	ns.self.reachable["10.88.0.16:2222"] = true

	moved, err := ns.m.MoveNode(ctx, ns.server, nil)
	if err != nil {
		t.Fatal(err)
	}
	if moved.Host != "ssh://docktrine@10.88.0.16:2222" || moved.IngressHost != "127.0.0.1" {
		t.Errorf("moved: %+v", moved)
	}
	stored, _ := ns.db.GetServerByName("n1")
	if stored.Host != moved.Host {
		t.Errorf("stored host %s", stored.Host)
	}
	member, _ := ns.db.GetNetworkMemberByServer(ns.server.ID)
	if member == nil || member.Address != "10.88.0.16" || member.PublicKey != ns.node.key ||
		!strings.Contains(member.MovedFrom, `"host":"ssh://docktrine@192.0.2.10:2222"`) || member.ConfigHash == "" {
		t.Fatalf("member: %+v", member)
	}
	if len(ns.trust["10.88.0.16"]) != 1 {
		t.Errorf("host keys at the new address: %v", ns.trust)
	}
	// The node's firewall lets SSH in on its port, and no ingress yet
	c := ns.node.applied
	if c == nil || c.Peers[0].Endpoint != "wg.test:51820" || !strings.Contains(strings.Join(c.Firewall[0].Rules[0], " "), "--dport 2222") ||
		len(c.Firewall[0].Rules) != 3 {
		t.Fatalf("node's config: %+v", c)
	}
	// The gateway got its peer
	gw, _ := ns.m.gatewayMember()
	members, _ := ns.db.ListNetworkMembers()
	gc, _ := wgnet.Render(*mustNetwork(t, ns.db), members, *gw, wgnet.NodeAccess{})
	if len(gc.Peers) != 1 || gc.Peers[0].PublicKey != ns.node.key {
		t.Errorf("gateway's peers: %+v", gc.Peers)
	}
	if _, err := ns.m.MoveNode(ctx, stored, nil); !errors.Is(err, ErrMember) {
		t.Errorf("moved twice: %v", err)
	}

	back, err := ns.m.LeaveNode(ctx, stored, nil)
	if err != nil {
		t.Fatal(err)
	}
	if back.Host != "ssh://docktrine@192.0.2.10:2222" || back.IngressHost != "127.0.0.1" || back.IngressPort != 18001 {
		t.Errorf("back: %+v", back)
	}
	if m, _ := ns.db.GetNetworkMemberByServer(ns.server.ID); m != nil {
		t.Errorf("still a member: %+v", m)
	}
	if ns.node.applied != nil || ns.node.state != "" || len(ns.trust) != 0 {
		t.Errorf("left behind: applied %v, state %q, keys %v", ns.node.applied, ns.node.state, ns.trust)
	}
	if ns.node.pings[len(ns.node.pings)-1] != "ssh://docktrine@192.0.2.10:2222" {
		t.Errorf("checked %v, not the old address", ns.node.pings)
	}
	// Its address stays retired: the next node gets .17
	ns.self.reachable["10.88.0.17:2222"] = true
	if _, err := ns.m.MoveNode(ctx, back, nil); err != nil {
		t.Fatal(err)
	}
	if m, _ := ns.db.GetNetworkMemberByServer(ns.server.ID); m == nil || m.Address != "10.88.0.17" {
		t.Errorf("rejoined as %+v", m)
	}
}

func TestMoveUndoes(t *testing.T) {
	ns := setupNodes(t)
	// The node never answers over the tunnel (UDP blocked)
	_, err := ns.m.MoveNode(context.Background(), ns.server, nil)
	if err == nil || !strings.Contains(err.Error(), "wg.test:51820/udp") {
		t.Fatalf("err: %v", err)
	}
	stored, _ := ns.db.GetServerByName("n1")
	members, _ := ns.db.ListNetworkMembers()
	if stored.Host != "ssh://docktrine@192.0.2.10:2222" || len(members) != 1 || len(ns.trust) != 0 ||
		ns.node.state != "" || ns.node.applied != nil {
		t.Errorf("not undone: host %s, members %d, keys %v, agent %q %v", stored.Host, len(members), ns.trust, ns.node.state, ns.node.applied)
	}

	// A clashing route stops it before anything is added
	ns.node.overlaps = []string{"10.88.0.0/24 dev eth1"}
	if _, err := ns.m.MoveNode(context.Background(), ns.server, nil); !errors.Is(err, ErrOverlap) {
		t.Errorf("overlap: %v", err)
	}
	if members, _ := ns.db.ListNetworkMembers(); len(members) != 1 {
		t.Errorf("members after a clash: %d", len(members))
	}
}

func TestJoinedNodeAndDrop(t *testing.T) {
	ns := setupNodes(t)
	ctx := context.Background()
	s := &database.Server{Name: "n2", Host: "ssh://docktrine@joining.invalid", IngressPort: 8880}
	if err := ns.db.CreateServer(s); err != nil {
		t.Fatal(err)
	}
	member, config, err := ns.m.AddNode(ctx, s, ns.node.key, "", []string{"ssh-ed25519 AAAA x"})
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := ns.db.GetServerByName("n2")
	if stored.Host != "ssh://docktrine@10.88.0.16" || stored.IngressHost != "10.88.0.16" {
		t.Errorf("joined node: %+v", stored)
	}
	// Its ingress is let in from the gateway
	if len(config.Firewall[0].Rules) != 4 || !strings.Contains(strings.Join(config.Firewall[0].Rules[1], " "), "--dport 8880") {
		t.Errorf("rules: %v", config.Firewall[0].Rules)
	}
	if _, err := ns.m.LeaveNode(ctx, stored, nil); !errors.Is(err, ErrNotMoved) {
		t.Errorf("leave: %v", err)
	}
	ns.node.state = "running"
	if err := ns.m.DropNode(ctx, stored); err != nil {
		t.Fatal(err)
	}
	if m, _ := ns.db.GetNetworkMember(member.ID); m != nil || ns.node.state != "" || len(ns.trust) != 0 {
		t.Errorf("drop left %+v, agent %q, keys %v", m, ns.node.state, ns.trust)
	}
	// A node that isn't on the network: no Docker call
	ns.node.calls = nil
	if err := ns.m.DropNode(ctx, ns.server); err != nil || len(ns.node.calls) != 0 {
		t.Errorf("drop of a plain node: %v, calls %v", err, ns.node.calls)
	}
}

func mustNetwork(t *testing.T, db *database.DB) *wgnet.Network {
	n, err := db.GetNetwork()
	if err != nil || n == nil {
		t.Fatal(err)
	}
	return n
}

// The gateway's own machine added as a node over SSH: its docktrine-wg is
// the hub's, and the move is refused without touching it
func TestMoveRefusesGateway(t *testing.T) {
	ns := setupNodes(t)
	ns.node.key = ns.gw.key
	ns.node.state = "running"
	_, err := ns.m.MoveNode(context.Background(), ns.server, nil)
	if !errors.Is(err, ErrGatewayNode) || !strings.Contains(err.Error(), "10.88.0.1") {
		t.Fatalf("moved the gateway: %v", err)
	}
	for _, c := range ns.node.calls {
		if c != "status" {
			t.Errorf("ran %v on the gateway's agent", ns.node.calls)
			break
		}
	}
	if ns.node.ensured != 0 || ns.node.state != "running" {
		t.Errorf("ensured %d, state %q", ns.node.ensured, ns.node.state)
	}
	if m, _ := ns.db.GetNetworkMemberByServer(ns.server.ID); m != nil {
		t.Errorf("a member: %+v", m)
	}
}

// A node that left makes a new key when it joins again, so a key that was
// stolen stops working for good.
func TestLeaveForgetsKey(t *testing.T) {
	ns := setupNodes(t)
	ctx := context.Background()
	ns.self.reachable["10.88.0.16:2222"], ns.self.reachable["10.88.0.17:2222"] = true, true
	old := ns.node.key
	moved, err := ns.m.MoveNode(ctx, ns.server, nil)
	if err != nil {
		t.Fatal(err)
	}
	back, err := ns.m.LeaveNode(ctx, moved, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ns.m.MoveNode(ctx, back, nil); err != nil {
		t.Fatal(err)
	}
	if m, _ := ns.db.GetNetworkMemberByServer(ns.server.ID); m == nil || m.PublicKey == old {
		t.Errorf("joined again with its old key: %+v", m)
	}
}

// A machine whose agent already runs a network's config (another
// Docktrine's, or left from a removal it never heard of) isn't touched.
func TestMoveRefusesOtherNetwork(t *testing.T) {
	ns := setupNodes(t)
	ns.node.state, ns.node.mode = "running", "kernel"
	ns.node.applied = &wgnet.Config{Interface: wgnet.InterfaceConfig{Name: "wg0", Address: "10.99.0.16/16", MTU: 1420}}
	_, err := ns.m.MoveNode(context.Background(), ns.server, nil)
	if !errors.Is(err, ErrOtherNetwork) {
		t.Fatalf("moved a node on another network: %v", err)
	}
	if ns.node.applied == nil || ns.node.state != "running" || slices.Contains(ns.node.calls, "down") {
		t.Errorf("its agent was touched: %q, calls %v", ns.node.state, ns.node.calls)
	}
}

// A member removed while a reconcile runs isn't the gateway's failure.
func TestRecordPeersSkipsRemoved(t *testing.T) {
	ns := setupNodes(t)
	gone := wgnet.Member{ID: 999, Kind: wgnet.KindNode, PublicKey: ns.node.key, Address: "10.88.0.99"}
	st := &AgentStatus{}
	if err := json.Unmarshal([]byte(`{"peers":[{"public_key":"`+ns.node.key+`","latest_handshake":1}]}`), st); err != nil {
		t.Fatal(err)
	}
	if err := ns.m.recordPeers(st, []wgnet.Member{gone}); err != nil {
		t.Errorf("a removed member failed the reconcile: %v", err)
	}
}

// A push brings the node's agent to the gateway's version before applying,
// and still tries the old one when that fails.
func TestPushUpgradesNodeAgent(t *testing.T) {
	ns := setupNodes(t)
	ctx := context.Background()
	ns.self.reachable["10.88.0.16:2222"] = true
	moved, err := ns.m.MoveNode(ctx, ns.server, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Another version: Ensure swaps it (here: the container comes back up)
	ns.node.state, ns.node.applied = "exited", nil
	if err := ns.m.ApplyNodeAccess(ctx, moved); err != nil {
		t.Fatal(err)
	}
	if ns.node.state != "running" || ns.node.applied == nil {
		t.Fatalf("not upgraded and applied: state %q, applied %v", ns.node.state, ns.node.applied != nil)
	}

	// No pull: the running agent still gets the config
	ns.node.ensureErr, ns.node.applied = errors.New("pull access denied"), nil
	if err := ns.m.ApplyNodeAccess(ctx, moved); err != nil {
		t.Fatal(err)
	}
	if ns.node.applied == nil {
		t.Fatal("the running agent wasn't tried")
	}

	// wireguard-go on an older image: swapped by the node's Docker, not
	// Ensure, then the old container goes once the node answers
	ns.node.ensureErr, ns.node.mode, ns.node.applied = nil, "wireguard-go", nil
	ensured := ns.node.ensured
	if err := ns.m.ApplyNodeAccess(ctx, moved); err != nil {
		t.Fatal(err)
	}
	if ns.node.ensured != ensured || ns.node.swaps != 1 || ns.node.swappedRemoved != 1 || ns.node.applied == nil {
		t.Fatalf("ensured %d more, swaps %d, removed %d, applied %v", ns.node.ensured-ensured, ns.node.swaps, ns.node.swappedRemoved, ns.node.applied != nil)
	}
	// A swap that can't be done: the running agent still gets the config
	ns.node.swapErr, ns.node.mode, ns.node.applied = errors.New("pull access denied"), "wireguard-go", nil
	if err := ns.m.ApplyNodeAccess(ctx, moved); err != nil || ns.node.applied == nil {
		t.Fatalf("after a failed swap: %v", err)
	}
	// A node that doesn't answer after its swap: the error says how to put
	// the old agent back
	oldWait, oldPoll := swapWait, swapPoll
	swapWait, swapPoll = 50*time.Millisecond, 10*time.Millisecond
	defer func() { swapWait, swapPoll = oldWait, oldPoll }()
	ns.node.swapErr, ns.node.mode = nil, "wireguard-go"
	ns.node.swapDown = true
	err = ns.m.ApplyNodeAccess(ctx, moved)
	if err == nil || !strings.Contains(err.Error(), "docker rename docktrine-wg-old docktrine-wg") {
		t.Fatalf("a node lost in its swap: %v", err)
	}
	ns.node.swapDown, ns.node.mode = false, "kernel"
	ns.node.ensureErr = errors.New("pull access denied")

	// Neither: the error says why it couldn't be upgraded
	ns.node.state = "exited"
	err = ns.m.ApplyNodeAccess(ctx, moved)
	if err == nil || !strings.Contains(err.Error(), "couldn't be upgraded") || !strings.Contains(err.Error(), "pull access denied") {
		t.Fatalf("err = %v", err)
	}
}
