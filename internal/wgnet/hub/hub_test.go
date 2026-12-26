package hub

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/wgnet"
	_ "github.com/mattn/go-sqlite3"
)

// fakeAgent plays the container and the agent in it.
type fakeAgent struct {
	state    string // "" missing, running, exited
	key      string
	applied  *wgnet.Config
	mode     string
	overlaps []string
	peers    []map[string]any
	calls    []string
	ensured  int
	removed  int
	// Addresses probe gets no answer from
	unreachable map[string]bool
	// The next key, once rotate made it
	next string
	// What status says of the DNS, with DNS in the config
	dnsError     string
	dnsListening string
	// The ports report's firewall, and whether the container has D-Bus
	firewall string
	dbus     bool
	// Recreated with D-Bus
	recreated int
	// What Ensure fails with, leaving the container as it is
	ensureErr error
	// Called with each config applied
	onApply func(*wgnet.Config)
}

func (f *fakeAgent) Ensure(context.Context) (bool, error) {
	f.ensured++
	if f.ensureErr != nil {
		return false, f.ensureErr
	}
	changed := f.state != "running"
	f.state = "running"
	return changed, nil
}
func (f *fakeAgent) Inspect(context.Context) (string, string, error) {
	if f.state == "" {
		return "", "", nil
	}
	return "docktrine-wg:test", f.state, nil
}
func (f *fakeAgent) Remove(context.Context) error { f.removed++; f.state = ""; return nil }
func (f *fakeAgent) SetDBus(on bool) {
	if on && !f.dbus {
		// The real runtime recreates the container on the next Ensure
		f.recreated++
		f.state = "exited"
	}
	f.dbus = on
}

func (f *fakeAgent) Exec(_ context.Context, stdin []byte, args ...string) ([]byte, error) {
	f.calls = append(f.calls, args[0])
	if f.state != "running" {
		return nil, errors.New("container not running")
	}
	switch args[0] {
	case "status":
		hash := ""
		if f.applied != nil {
			hash, _ = f.applied.Hash()
		}
		st := map[string]any{"public_key": f.key, "config_hash": hash,
			"interface": map[string]any{"name": "wg0", "mode": f.mode, "listen_port": 51820}, "peers": f.peers}
		st["node_ports"] = "open"
		if f.applied != nil && f.applied.NodePorts != nil {
			st["node_ports"] = "closed"
			if f.applied.NodePorts.Trial > 0 {
				st["node_ports"] = "trial"
			}
		}
		if f.applied != nil && f.applied.DNS != nil {
			st["dns"] = map[string]any{"listening": f.dnsListening, "error": f.dnsError}
		}
		return json.Marshal(st)
	case "apply":
		var c wgnet.Config
		if err := json.Unmarshal(stdin, &c); err != nil {
			return nil, &AgentError{Command: "apply", Message: err.Error()}
		}
		f.applied, f.mode = &c, "kernel"
		if f.onApply != nil {
			f.onApply(&c)
		}
		hash, _ := c.Hash()
		return json.Marshal(map[string]any{"config_hash": hash, "changed": []string{"peers"}, "warnings": []string{}})
	case "overlaps":
		return json.Marshal(map[string]any{"routes": f.overlaps})
	case "rotate":
		if f.next == "" {
			_, f.next, _ = wgnet.GenerateKey()
		}
		if len(args) > 1 {
			f.calls[len(f.calls)-1] = "rotate switch"
		}
		return json.Marshal(map[string]any{"public_key": f.key, "pending_public_key": f.next})
	case "down":
		f.applied, f.mode = nil, ""
		if len(args) > 1 && args[1] == "forget" {
			_, f.key, _ = wgnet.GenerateKey()
		}
		return []byte(`{"removed":["interface wg0"]}`), nil
	case "ports":
		r := wgnet.PortsReport{Firewall: f.firewall, DBus: f.dbus, Ports: []wgnet.PortState{}, Listening: []wgnet.Listener{}}
		if r.Firewall == "" {
			r.Firewall = wgnet.FirewallIPTables
		}
		if f.applied != nil {
			for _, p := range f.applied.Ports {
				r.Ports = append(r.Ports, wgnet.PortState{Port: p, Open: r.Firewall != wgnet.FirewallD || f.dbus})
			}
		}
		return json.Marshal(r)
	case "probe":
		if f.unreachable[args[1]] {
			return nil, &AgentError{Command: "probe", Message: "probe " + args[1] + ": i/o timeout"}
		}
		return []byte(`{"status":404}`), nil
	}
	return nil, &AgentError{Command: args[0], Message: "unknown command"}
}

func setup(t *testing.T) (*Manager, *database.DB, *fakeAgent) {
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	_, key, _ := wgnet.GenerateKey()
	agent := &fakeAgent{key: key}
	opts := OptionsFromEnv()
	// Not a socket to stat
	opts.DockerHost = "tcp://gateway.test:2375"
	m := New(db, opts, agent)
	m.SetEncrypt(func(s string) ([]byte, error) { return []byte("enc:" + s), nil })
	return m, db, agent
}

func TestOffTouchesNothing(t *testing.T) {
	m, _, agent := setup(t)
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	st, err := m.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if agent.ensured != 0 || len(agent.calls) != 0 || st.Enabled || st.Hub != nil || len(st.Members) != 0 {
		t.Errorf("off, but ensured %d, ran %v, status %+v", agent.ensured, agent.calls, st)
	}
}

func TestEnableReconcileDisable(t *testing.T) {
	m, db, agent := setup(t)
	ctx := context.Background()

	res, err := m.Enable(ctx, wgnet.Network{Endpoint: "203.0.113.9"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Firewall[0], "ufw allow 51820/udp") || !res.Network.Enabled {
		t.Errorf("result: %+v", res)
	}
	if _, err := m.Enable(ctx, wgnet.Network{Endpoint: "wg.example.com"}); !errors.Is(err, database.ErrNetworkExists) {
		t.Errorf("enabled twice: %v", err)
	}
	if key, err := db.NetworkPrivateKey(func(b []byte) (string, error) { return strings.TrimPrefix(string(b), "enc:"), nil }); err != nil || wgnet.CheckKey(key) != nil {
		t.Errorf("Docktrine's key: %q %v", key, err)
	}
	members, _ := db.ListNetworkMembers()
	if len(members) != 1 || members[0].Kind != wgnet.KindGateway || members[0].Address != "10.88.0.1" ||
		members[0].PublicKey != agent.key || members[0].Status != wgnet.StatusUp || members[0].ConfigHash == "" {
		t.Fatalf("members: %+v", members)
	}
	if agent.applied == nil || agent.applied.Interface.ListenPort != 51820 || agent.applied.Firewall[0].Name != wgnet.ChainForward {
		t.Fatalf("applied: %+v", agent.applied)
	}

	// Docktrine joins (step 4 does it for real) and shakes hands: the
	// gateway gets its peer, and its handshake is read back
	_, dkey, _ := wgnet.GenerateKey()
	dk := &wgnet.Member{Kind: wgnet.KindDocktrine, PublicKey: dkey}
	if err := db.AddNetworkMember(dk); err != nil {
		t.Fatal(err)
	}
	agent.calls = nil
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if len(agent.applied.Peers) != 1 || agent.applied.Peers[0].PublicKey != dkey {
		t.Fatalf("peers: %+v", agent.applied.Peers)
	}
	handshake := time.Now().Add(-30 * time.Second).Unix()
	agent.peers = []map[string]any{{"public_key": dkey, "endpoint": "172.18.0.5:41234",
		"latest_handshake": handshake, "rx_bytes": 100, "tx_bytes": 200}}
	agent.calls = nil
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if strings.Join(agent.calls, ",") != "status" {
		t.Errorf("in sync, but ran %v", agent.calls)
	}
	got, _ := db.GetNetworkMember(dk.ID)
	if got.Status != wgnet.StatusUp || got.Endpoint != "172.18.0.5:41234" || got.RxBytes != 100 ||
		got.LastHandshakeAt == nil || got.LastHandshakeAt.Unix() != handshake {
		t.Errorf("docktrine member: %+v", got)
	}

	// A restarted gateway that lost its interface: applied again
	agent.mode = ""
	agent.calls = nil
	if err := m.Reconcile(ctx); err != nil || !strings.Contains(strings.Join(agent.calls, ","), "apply") {
		t.Errorf("not reapplied: %v %v", agent.calls, err)
	}

	// A lost volume: a new key, taken for the gateway
	_, agent.key, _ = wgnet.GenerateKey()
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	gw, _ := db.GetNetworkMember(members[0].ID)
	if gw.PublicKey != agent.key || gw.Address != "10.88.0.1" {
		t.Errorf("gateway after a new key: %+v", gw)
	}

	// The agent down: the gateway is down, and the error is shown
	agent.state = "exited"
	m.runtime = &brokenRuntime{agent}
	if err := m.Reconcile(ctx); err == nil {
		t.Error("no error with the agent down")
	}
	gw, _ = db.GetNetworkMember(gw.ID)
	st, _ := m.Status(ctx)
	if gw.Status != wgnet.StatusDown || st.Hub.Error == "" || st.Hub.State != "exited" {
		t.Errorf("down: %+v, hub %+v", gw, st.Hub)
	}
	m.runtime = agent
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	st, _ = m.Status(ctx)
	if !st.Hub.InSync || st.Hub.Error != "" || st.Hub.Mode != "kernel" || len(st.Members) != 2 {
		t.Errorf("status: %+v", st.Hub)
	}

	// Off: refused while a node is on it
	if _, err := db.Exec(`INSERT INTO servers (name, host) VALUES ('n1', 'ssh://root@10.0.0.9')`); err != nil {
		t.Fatal(err)
	}
	var sid int64
	db.QueryRow(`SELECT id FROM servers WHERE name = 'n1'`).Scan(&sid)
	_, nkey, _ := wgnet.GenerateKey()
	node := &wgnet.Member{Kind: wgnet.KindNode, ServerID: &sid, PublicKey: nkey}
	if err := db.AddNetworkMember(node); err != nil {
		t.Fatal(err)
	}
	if err := m.Disable(ctx); !errors.Is(err, ErrMembers) {
		t.Errorf("disabled with a node on it: %v", err)
	}
	db.RemoveNetworkMember(node.ID)
	agent.calls = nil
	if err := m.Disable(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := db.GetNetwork(); n != nil || agent.state != "" || agent.applied != nil || agent.calls[0] != "down" {
		t.Errorf("after disable: network %+v, agent %+v", n, agent)
	}
	if err := m.Disable(ctx); !errors.Is(err, database.ErrNoNetwork) {
		t.Errorf("disabled twice: %v", err)
	}
}

// brokenRuntime is an agent whose container won't start.
type brokenRuntime struct{ *fakeAgent }

func (b *brokenRuntime) Ensure(context.Context) (bool, error) {
	return false, errors.New("starting docktrine-wg: no such image")
}

func TestEnableUndoes(t *testing.T) {
	m, db, agent := setup(t)
	ctx := context.Background()
	agent.overlaps = []string{"10.88.5.0/24 dev br-x proto kernel scope link src 10.88.5.1"}
	_, err := m.Enable(ctx, wgnet.Network{Endpoint: "wg.example.com"})
	if err == nil || !strings.Contains(err.Error(), "br-x") {
		t.Fatalf("a clash: %v", err)
	}
	if n, _ := db.GetNetwork(); n != nil || agent.state != "" || agent.removed != 1 {
		t.Errorf("not undone: network %+v, agent state %q", n, agent.state)
	}

	// A bad endpoint: refused before anything starts
	agent.overlaps = nil
	if _, err := m.Enable(ctx, wgnet.Network{Endpoint: "not a name"}); err == nil || agent.ensured != 1 {
		t.Errorf("bad endpoint: %v, ensured %d", err, agent.ensured)
	}

	// Without the socket, nothing is tried
	m.opts.DockerHost = "unix:///nonexistent/docker.sock"
	if _, err := m.Enable(ctx, wgnet.Network{Endpoint: "wg.example.com"}); err == nil || !strings.Contains(err.Error(), "docker.sock") {
		t.Errorf("no socket: %v", err)
	}
}

func TestSeed(t *testing.T) {
	t.Setenv("DOCKTRINE_NETWORK_ENDPOINT", "")
	if _, ok, err := SeedFromEnv(); ok || err != nil {
		t.Errorf("no endpoint: %v %v", ok, err)
	}
	t.Setenv("DOCKTRINE_NETWORK_ENDPOINT", "wg.example.com")
	t.Setenv("DOCKTRINE_NETWORK_PORT", "nope")
	if _, _, err := SeedFromEnv(); err == nil {
		t.Error("a bad port was taken")
	}
	t.Setenv("DOCKTRINE_NETWORK_PORT", "51999")
	t.Setenv("DOCKTRINE_NETWORK_CIDR", "8.8.0.0/16")
	if _, _, err := SeedFromEnv(); err == nil {
		t.Error("a public CIDR was taken")
	}
	t.Setenv("DOCKTRINE_NETWORK_CIDR", "")
	n, ok, err := SeedFromEnv()
	if !ok || err != nil || n.ListenPort != 51999 || n.Endpoint != "wg.example.com" {
		t.Fatalf("seed: %+v %v %v", n, ok, err)
	}

	m, db, agent := setup(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// The agent can't start at first: tried again
	agent.overlaps = []string{"10.88.0.0/24 dev br-x"}
	m.Seed(ctx, n, time.Millisecond)
	if got, _ := db.GetNetwork(); got != nil {
		t.Fatalf("on despite a clash: %+v", got)
	}
	if seeded, _ := db.NetworkSeeded(); seeded {
		t.Fatal("a clash marked it seeded")
	}
	agent.overlaps = nil

	m.Seed(ctx, n, time.Millisecond)
	got, _ := db.GetNetwork()
	if got == nil || got.ListenPort != 51999 || got.Endpoint != "wg.example.com" {
		t.Fatalf("not on: %+v", got)
	}
	if seeded, _ := db.NetworkSeeded(); !seeded {
		t.Fatal("not marked seeded")
	}

	// Turned off by hand: the next start leaves it off
	if err := m.Disable(ctx); err != nil {
		t.Fatal(err)
	}
	m.Seed(ctx, n, time.Millisecond)
	if got, _ := db.GetNetwork(); got != nil {
		t.Errorf("seeded again after being turned off: %+v", got)
	}
}

func TestSeedFindsNetworkOn(t *testing.T) {
	m, db, _ := setup(t)
	ctx := context.Background()
	if _, err := m.Enable(ctx, wgnet.Network{Endpoint: "wg.example.com"}); err != nil {
		t.Fatal(err)
	}
	m.Seed(ctx, wgnet.Network{Endpoint: "other.example.com"}, time.Millisecond)
	if got, _ := db.GetNetwork(); got.Endpoint != "wg.example.com" {
		t.Errorf("changed: %+v", got)
	}
	if seeded, _ := db.NetworkSeeded(); !seeded {
		t.Error("not marked seeded")
	}
}
