// Package hub runs the WireGuard network's hub: the docktrine-wg agent on
// the gateway. It deploys the agent's container when the network is turned
// on, pushes the gateway's config (its peers and its forward rule), and a
// reconcile loop reads handshakes, endpoints and traffic back into the
// members and repairs a gateway whose config differs. Off, and touching
// nothing, until the network is turned on.
//
// Design: docs/roadmap/load-balancer.md, "How members run WireGuard".
package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/version"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// Options say where the gateway's agent runs.
type Options struct {
	Image     string
	Container string
	// Holds the gateway's private key and its last config
	DataVolume string
	// "host" on a gateway; container:<name> in tests
	Network string
	// The gateway's Docker daemon
	DockerHost string
	// How often the reconcile loop runs
	Interval time.Duration
}

// DefaultImage is the docktrine-wg image that goes with this build: the
// same version, or latest for a development build.
func DefaultImage() string {
	tag := "latest"
	if version.IsRelease() {
		tag = version.Version
	}
	return "ghcr.io/zeptile/docktrine-wg:" + tag
}

// OptionsFromEnv are the gateway's options, with DOCKTRINE_WG_IMAGE,
// DOCKTRINE_WG_DOCKER_HOST and, for tests, DOCKTRINE_WG_NETWORK.
func OptionsFromEnv() Options {
	o := Options{
		Image:      DefaultImage(),
		Container:  "docktrine-wg",
		DataVolume: "docktrine-wg-data",
		Network:    "host",
		DockerHost: "unix://" + database.LocalDockerSocket,
		Interval:   30 * time.Second,
	}
	if v := os.Getenv("DOCKTRINE_WG_IMAGE"); v != "" {
		o.Image = v
	}
	if v := os.Getenv("DOCKTRINE_WG_DOCKER_HOST"); v != "" {
		o.DockerHost = v
	}
	if v := os.Getenv("DOCKTRINE_WG_NETWORK"); v != "" {
		o.Network = v
	}
	return o
}

// Runtime runs the agent's container and the agent's commands in it.
type Runtime interface {
	// Ensure creates, upgrades or starts the container as needed, and
	// reports whether it did anything.
	Ensure(ctx context.Context) (changed bool, err error)
	// Inspect reports the container's image and state, "" when it's
	// missing.
	Inspect(ctx context.Context) (image, state string, err error)
	// Remove removes the container, keeping its volume.
	Remove(ctx context.Context) error
	// Exec runs `docktrine-wg args...` with stdin, and returns its stdout.
	Exec(ctx context.Context, stdin []byte, args ...string) ([]byte, error)
	// SetDBus has Ensure give the container the host's system D-Bus
	// socket (firewalld), recreating it if it hasn't.
	SetDBus(bool)
}

// AgentError is the agent refusing a command, with what it said.
type AgentError struct {
	Command string
	Message string
}

func (e *AgentError) Error() string { return "docktrine-wg " + e.Command + ": " + e.Message }

// AgentStatus is what `docktrine-wg status` prints.
type AgentStatus struct {
	PublicKey  string `json:"public_key"`
	ConfigHash string `json:"config_hash"`
	Interface  struct {
		Name       string `json:"name"`
		Mode       string `json:"mode"`
		ListenPort int    `json:"listen_port"`
	} `json:"interface"`
	Peers []struct {
		PublicKey       string `json:"public_key"`
		Endpoint        string `json:"endpoint"`
		LatestHandshake int64  `json:"latest_handshake"`
		RxBytes         int64  `json:"rx_bytes"`
		TxBytes         int64  `json:"tx_bytes"`
	} `json:"peers"`
	// The network's DNS, when the config has it
	DNS *wgnet.DNSStatus `json:"dns,omitempty"`
	// The machine's own ports, as its firewall has them now: closed, trial
	// or open; "" from an agent older than that
	NodePorts string `json:"node_ports"`
}

// applyResult is what `docktrine-wg apply` prints.
type applyResult struct {
	ConfigHash string   `json:"config_hash"`
	Changed    []string `json:"changed"`
	Warnings   []string `json:"warnings"`
}

// Manager owns the gateway's agent. Every action holds its lock, so the
// loop, turning the network on and off, and a status never interleave.
type Manager struct {
	db      *database.DB
	opts    Options
	runtime Runtime
	// Encrypts Docktrine's own private key (the secrets box); nil in tests
	// that don't turn the network on
	encrypt func(string) ([]byte, error)

	mu      sync.Mutex
	lastErr string
	// What the agent last warned about (a chain not applied yet)
	warnings []string
	wake     chan struct{}
	// Called when the gateway's member or the network itself changed, so
	// Docktrine's own member follows (userspace.Manager.Push)
	onChange func()

	// Nodes joining, moving and leaving, one at a time (see nodes.go)
	nodeMu sync.Mutex
	self   Self
	// The nodes' ingresses and the routes to them (deploy.Deployer)
	ingress Ingress
	// What watchIngresses last saw of each node, by member; the loop's own
	ingressSeen map[int64]ingressSeen
	// When the loop last failed to push a node's config (services.go)
	syncFailed map[int64]time.Time
	// Environments being deployed, with what their new spec says
	// (services.go, SetDeploying)
	deployingMu sync.Mutex
	deploying   map[links.Ref]links.Environment
	// Fakes for tests; nil: the node's Docker, Docktrine's known_hosts
	connectNode func(*database.Server) (NodeAgent, error)
	trustKeys   func(host string, port int, keys []string) error

	// The load balancer's tcp and udp ports (ports.go): what it last asked
	// for, or before it has (portsSet), what the agent had (portsAdopted)
	ports        []wgnet.Port
	portsSet     bool
	portsAdopted bool
	// Private services' ports the load balancer runs or is about to load
	// (services.go), and the services last served, by port
	servicePorts []wgnet.Port
	served       map[string]wgnet.GatewayService
	// The agent needs the system D-Bus socket: the gateway runs firewalld
	dbus bool
	// Why the network's DNS isn't answering, as the agent last said
	dnsError string
	// Whether the gateway's last config had the network's DNS
	dnsWanted bool
	// Who may open which private hostnames, as last rendered, and what
	// wakes the load balancer when that changes (devices.go)
	hostsMu      sync.Mutex
	hostsKey     string
	onHostAccess func()
	// Closing nodes' own ports (nodeports.go)
	portsSwitch portsSwitch
}

// New returns a manager for the agent opts describes. A nil runtime gets
// the real one.
func New(db *database.DB, opts Options, runtime Runtime) *Manager {
	if runtime == nil {
		runtime = &dockerRuntime{opts: opts}
	}
	if opts.Interval <= 0 {
		opts.Interval = 30 * time.Second
	}
	return &Manager{db: db, opts: opts, runtime: runtime, wake: make(chan struct{}, 1), ingressSeen: map[int64]ingressSeen{}, syncFailed: map[int64]time.Time{}}
}

// SetEncrypt gives the manager what encrypts Docktrine's private key.
func (m *Manager) SetEncrypt(encrypt func(string) ([]byte, error)) { m.encrypt = encrypt }

// SetOnChange sets what's called when the gateway's member or the network
// changes.
func (m *Manager) SetOnChange(f func()) { m.onChange = f }

func (m *Manager) changed() {
	if m.onChange != nil {
		m.onChange()
	}
}

// CanRun reports why the agent can't be deployed from here, nil when it
// can: Docktrine needs the gateway's Docker socket, which the installer
// mounts into its container.
func (m *Manager) CanRun() error {
	if sock, ok := strings.CutPrefix(m.opts.DockerHost, "unix://"); ok {
		if _, err := os.Stat(sock); err != nil {
			return fmt.Errorf("Docktrine's container has no %s, so it can't run WireGuard on the gateway: "+
				"mount /var/run/docker.sock into it, as deploy/README.md shows, then try again", sock)
		}
	}
	return nil
}

// Run reconciles at once, then every Interval and after each Push, until
// ctx is done. With the network off it does nothing at all.
func (m *Manager) Run(ctx context.Context) {
	for {
		wait := m.opts.Interval
		err := m.Reconcile(ctx)
		if err != nil && ctx.Err() == nil {
			logger.Warn("WireGuard: " + err.Error())
			wait = min(wait, 10*time.Second)
		} else {
			m.watchIngresses(ctx)
			m.syncNodesLoop(ctx)
			m.startPendingRotations(ctx)
		}
		if ctx.Err() == nil {
			m.updateAlerts(err)
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		case <-m.wake:
			t.Stop()
		}
	}
}

// Push asks the loop to apply the configs again now, after a member
// changed. It doesn't wait.
func (m *Manager) Push() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// Reconcile makes the gateway's agent run the config the database renders,
// and records what it reports about each member.
func (m *Manager) Reconcile(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, err := m.db.GetNetwork()
	if err != nil {
		return err
	}
	if n == nil || !n.Enabled {
		m.lastErr, m.warnings = "", nil
		if m.portsSet {
			// The agent runs for the load balancer's ports alone
			return m.reconcilePorts(ctx)
		}
		return nil
	}
	err = m.reconcile(ctx, n)
	if err != nil {
		m.lastErr = err.Error()
	} else {
		m.lastErr = ""
	}
	return err
}

func (m *Manager) reconcile(ctx context.Context, n *wgnet.Network) error {
	gw, err := m.gatewayMember()
	if err != nil {
		return err
	}
	fail := func(err error) error {
		if gw != nil {
			if e := m.db.SetNetworkMemberStatus(gw.ID, wgnet.StatusDown); e != nil {
				logger.Warn("WireGuard: " + e.Error())
			}
		}
		return err
	}
	changed, err := m.runtime.Ensure(ctx)
	if err != nil {
		return fail(err)
	}
	st, err := m.agentStatus(ctx, changed)
	if err != nil {
		return fail(err)
	}

	if gw == nil {
		gw = &wgnet.Member{Kind: wgnet.KindGateway, PublicKey: st.PublicKey}
		if err := m.db.AddNetworkMember(gw); err != nil {
			return fail(fmt.Errorf("adding the gateway: %w", err))
		}
		logger.Info("WireGuard: the gateway joined as " + gw.Address)
		m.changed()
	} else if gw.PublicKey != st.PublicKey {
		// Its volume was lost and the agent made a new key. Nodes only
		// know the old one, and nothing reaches them to say so.
		logger.Warn("WireGuard: the gateway's key changed (was its docktrine-wg-data volume removed?): no node can reach it until it joins again, " +
			"or the old volume is restored. See docs/network.md, \"Backing up the gateway's key\"")
		if err := m.db.SetNetworkMemberPublicKey(gw.ID, st.PublicKey); err != nil {
			return fail(err)
		}
		gw.PublicKey = st.PublicKey
		m.changed()
	}

	if err := m.expireDevices(time.Now()); err != nil {
		return err
	}
	members, err := m.db.ListNetworkMembers()
	if err != nil {
		return err
	}
	m.adoptPorts(ctx)
	config, err := m.gatewayConfig(ctx, *n, members, *gw)
	if err != nil {
		return fail(fmt.Errorf("rendering the gateway's config: %w", err))
	}
	want, err := config.Hash()
	if err != nil {
		return err
	}
	if st.ConfigHash != want || gw.ConfigHash != want || st.Interface.Mode == "" {
		b, err := config.JSON()
		if err != nil {
			return err
		}
		out, err := m.runtime.Exec(ctx, b, "apply")
		if err != nil {
			return fail(err)
		}
		var res applyResult
		if err := json.Unmarshal(out, &res); err != nil {
			return fail(fmt.Errorf("docktrine-wg apply: %w: %s", err, out))
		}
		if res.ConfigHash != want {
			return fail(fmt.Errorf("docktrine-wg applied a config with hash %s, want %s: is it the same version as Docktrine?", res.ConfigHash, want))
		}
		if len(res.Changed) > 0 {
			logger.Info("WireGuard: gateway: " + strings.Join(res.Changed, ", "))
		}
		m.warnings = res.Warnings
		if err := m.db.SetNetworkMemberConfigHash(gw.ID, want); err != nil {
			return err
		}
	}
	if err := m.db.SetNetworkMemberStatus(gw.ID, wgnet.StatusUp); err != nil {
		return err
	}
	m.dnsError = ""
	m.dnsWanted = config.DNS != nil
	if config.DNS != nil && st.DNS != nil {
		m.dnsError = st.DNS.Error
	}
	return m.recordPeers(st, members)
}

// DNSReady waits, until ctx ends, for the gateway's DNS to listen when
// its config has it: the agent's daemon starts it within a second of an
// apply, so a device that looks a name up at once finds it there.
func (m *Manager) DNSReady(ctx context.Context) {
	m.mu.Lock()
	wanted := m.dnsWanted
	m.mu.Unlock()
	for wanted {
		st, err := agentStatusOf(ctx, m.runtime, false)
		if err == nil && st.DNS != nil && st.DNS.Listening != "" {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// recordPeers writes what the gateway saw of each member back to it.
func (m *Manager) recordPeers(st *AgentStatus, members []wgnet.Member) error {
	now := time.Now()
	byKey := map[string]int{}
	for i, p := range st.Peers {
		byKey[p.PublicKey] = i
	}
	for _, mem := range members {
		if mem.Kind == wgnet.KindGateway || mem.Status == wgnet.StatusLeaving {
			continue
		}
		i, ok := byKey[mem.GatewayKey()]
		if !ok {
			// Not on the gateway yet: the next apply adds it. A rotation
			// can still time out
			if changed, err := m.finishRotation(mem, nil, now); err != nil {
				return err
			} else if changed {
				m.Push()
			}
			continue
		}
		p := st.Peers[i]
		seen := database.MemberSeen{Endpoint: p.Endpoint, RxBytes: p.RxBytes, TxBytes: p.TxBytes}
		if p.LatestHandshake > 0 {
			t := time.Unix(p.LatestHandshake, 0).UTC()
			seen.LastHandshakeAt = &t
		}
		if _, err := m.db.SetNetworkMemberSeen(mem.ID, seen, now); err != nil {
			if m2, e := m.db.GetNetworkMember(mem.ID); e == nil && m2 == nil {
				// Removed since members was read; the next pass drops its peer
				continue
			}
			return err
		}
		if changed, err := m.finishRotation(mem, seen.LastHandshakeAt, now); err != nil {
			return err
		} else if changed {
			// The gateway gets the old key back on the next pass
			m.Push()
		}
	}
	return nil
}

func (m *Manager) gatewayMember() (*wgnet.Member, error) {
	members, err := m.db.ListNetworkMembers()
	if err != nil {
		return nil, err
	}
	for i := range members {
		if members[i].Kind == wgnet.KindGateway {
			return &members[i], nil
		}
	}
	return nil, nil
}

// agentStatus asks the agent for its status, waiting for it to start when
// its container just did.
func (m *Manager) agentStatus(ctx context.Context, wait bool) (*AgentStatus, error) {
	return agentStatusOf(ctx, m.runtime, wait)
}

// agentStatusOf asks any member's agent for its status.
func agentStatusOf(ctx context.Context, runtime Runtime, wait bool) (*AgentStatus, error) {
	deadline := time.Now().Add(15 * time.Second)
	for {
		out, err := runtime.Exec(ctx, nil, "status")
		if err == nil {
			var st AgentStatus
			if err := json.Unmarshal(out, &st); err != nil {
				return nil, fmt.Errorf("docktrine-wg status: %w: %s", err, out)
			}
			if wgnet.CheckKey(st.PublicKey) != nil {
				return nil, fmt.Errorf("docktrine-wg status: no public key: %s", out)
			}
			return &st, nil
		}
		var agentErr *AgentError
		if !wait || errors.As(err, &agentErr) || time.Now().After(deadline) || ctx.Err() != nil {
			return nil, err
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// EnableResult is what turning the network on returns.
type EnableResult struct {
	Network *wgnet.Network `json:"network"`
	// Worth telling the user: an endpoint that's an IP, say
	Warnings []string `json:"warnings"`
	// Commands that open the UDP port on the gateway's firewall, which
	// Docktrine's container can't change
	Firewall []string `json:"firewall"`
}

// FirewallCommands are what opens port on the gateway, for ufw and
// firewalld, as the installer does on fresh installs.
func FirewallCommands(port int) []string {
	p := strconv.Itoa(port)
	return []string{
		"ufw allow " + p + "/udp",
		"firewall-cmd --permanent --add-port=" + p + "/udp && firewall-cmd --reload",
	}
}

// ErrOverlap is returned when the CIDR clashes with a network the gateway
// already reaches.
var ErrOverlap = errors.New("the CIDR clashes with networks the gateway already reaches")

// ErrMembers is returned when turning the network off while nodes are on it.
var ErrMembers = errors.New("nodes are still on the network")

// Enable turns the network on: it starts the agent on the gateway, checks
// that the CIDR doesn't clash with a network the gateway reaches, stores
// the network with Docktrine's own key, and applies the gateway's config.
// If any step fails, it undoes the ones before.
func (m *Manager) Enable(ctx context.Context, n wgnet.Network) (*EnableResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, err := m.db.GetNetwork(); err != nil {
		return nil, err
	} else if existing != nil {
		return nil, database.ErrNetworkExists
	}
	warnings, err := n.Validate()
	if err != nil {
		return nil, err
	}
	if m.encrypt == nil {
		return nil, fmt.Errorf("no secret key to encrypt Docktrine's WireGuard key with")
	}
	if err := m.CanRun(); err != nil {
		return nil, err
	}
	_, state, err := m.runtime.Inspect(ctx)
	if err != nil {
		return nil, err
	}
	existed := state != ""
	undo := func() {
		if existed {
			return
		}
		if err := m.runtime.Remove(ctx); err != nil {
			logger.Warn("WireGuard: " + err.Error())
		}
	}

	changed, err := m.runtime.Ensure(ctx)
	if err != nil {
		undo()
		return nil, err
	}
	if _, err := m.agentStatus(ctx, changed); err != nil {
		undo()
		return nil, err
	}
	out, err := m.runtime.Exec(ctx, nil, "overlaps", n.CIDR)
	if err != nil {
		undo()
		return nil, err
	}
	var overlaps struct {
		Routes []string `json:"routes"`
	}
	if err := json.Unmarshal(out, &overlaps); err != nil {
		undo()
		return nil, fmt.Errorf("docktrine-wg overlaps: %w: %s", err, out)
	}
	if len(overlaps.Routes) > 0 {
		undo()
		return nil, fmt.Errorf("%w: %s overlaps %s; choose another CIDR",
			ErrOverlap, n.CIDR, strings.Join(overlaps.Routes, "; "))
	}

	private, _, err := wgnet.GenerateKey()
	if err != nil {
		undo()
		return nil, err
	}
	enc, err := m.encrypt(private)
	if err != nil {
		undo()
		return nil, err
	}
	n.Enabled = true
	if err := m.db.CreateNetwork(&n, enc); err != nil {
		undo()
		return nil, err
	}
	if err := m.reconcile(ctx, &n); err != nil {
		if _, e := m.runtime.Exec(ctx, nil, "down"); e != nil {
			logger.Warn("WireGuard: " + e.Error())
		}
		undo()
		if e := m.db.DeleteNetwork(); e != nil {
			logger.Warn("WireGuard: " + e.Error())
		}
		// "down" closed the load balancer's tcp and udp ports too, if the
		// agent ran for them: open them again now, not on the next tick
		m.Push()
		return nil, fmt.Errorf("the gateway's agent: %w", err)
	}
	m.lastErr = ""
	logger.Info(fmt.Sprintf("WireGuard: the network is on (%s, %s:%d)", n.CIDR, n.Endpoint, n.ListenPort))
	return &EnableResult{Network: &n, Warnings: nonNil(warnings), Firewall: FirewallCommands(n.ListenPort)}, nil
}

// Disable turns the network off, only once no node is on it: the agent
// removes the gateway's interface and chains, its container goes (its
// volume and key stay), and the network and its members are deleted.
func (m *Manager) Disable(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, err := m.db.GetNetwork()
	if err != nil {
		return err
	}
	if n == nil {
		return database.ErrNoNetwork
	}
	members, err := m.db.ListNetworkMembers()
	if err != nil {
		return err
	}
	nodes := 0
	for _, mem := range members {
		if mem.Kind == wgnet.KindNode {
			nodes++
		}
	}
	if nodes > 0 {
		return fmt.Errorf("%w (%d): move them off it first", ErrMembers, nodes)
	}
	_, state, err := m.runtime.Inspect(ctx)
	if err != nil {
		return err
	}
	if state != "" && len(m.ports) > 0 {
		// The load balancer still needs the agent for its ports: it drops
		// the interface and its chains and keeps them open
		if _, err := m.runtime.Ensure(ctx); err != nil {
			return err
		}
		if _, err := m.agentStatus(ctx, true); err != nil {
			return err
		}
		if err := m.apply(ctx, portsConfig(m.ports)); err != nil {
			return err
		}
	} else if state != "" {
		if state != "running" {
			if _, err := m.runtime.Ensure(ctx); err != nil {
				return err
			}
			if _, err := m.agentStatus(ctx, true); err != nil {
				return err
			}
		}
		out, err := m.runtime.Exec(ctx, nil, "down")
		if err != nil {
			return err
		}
		var res struct {
			Removed []string `json:"removed"`
		}
		if json.Unmarshal(out, &res) == nil && len(res.Removed) > 0 {
			logger.Info("WireGuard: gateway down: " + strings.Join(res.Removed, ", "))
		}
		if err := m.runtime.Remove(ctx); err != nil {
			return err
		}
	}
	if err := m.db.DeleteNetwork(); err != nil {
		return err
	}
	// The chains that closed this machine's own ports went with the config
	if err := m.openPorts(IsGateway); err != nil {
		return err
	}
	m.lastErr, m.warnings = "", nil
	logger.Info("WireGuard: the network is off")
	m.changed()
	return nil
}

// Hub is the gateway's agent as Docktrine sees it.
type Hub struct {
	Container string `json:"container"`
	Image     string `json:"image"`
	WantImage string `json:"want_image"`
	// running, exited, ...; missing when there's no container
	State string `json:"state"`
	// kernel or wireguard-go; "" when there's no interface
	Mode       string `json:"mode"`
	ListenPort int    `json:"listen_port,omitempty"`
	// Whether the gateway runs the config the database renders
	InSync   bool     `json:"in_sync"`
	Warnings []string `json:"warnings"`
	Error    string   `json:"error,omitempty"`
}

// Status is the network as it is now.
type Status struct {
	Enabled bool           `json:"enabled"`
	Network *wgnet.Network `json:"network"`
	Members []wgnet.Member `json:"members"`
	// nil when the network is off
	Hub *Hub `json:"hub"`
	// What opens the UDP port on the gateway; nil when the network is off
	Firewall []string `json:"firewall"`
}

// Status looks at the network and the gateway's agent without changing
// anything. With the network off it doesn't touch Docker.
func (m *Manager) Status(ctx context.Context) (*Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := &Status{Members: []wgnet.Member{}}
	n, err := m.db.GetNetwork()
	if err != nil || n == nil {
		return st, err
	}
	st.Enabled, st.Network = n.Enabled, n
	if st.Members, err = m.db.ListNetworkMembers(); err != nil {
		return nil, err
	}
	st.Firewall = FirewallCommands(n.ListenPort)
	h := &Hub{Container: m.opts.Container, WantImage: m.opts.Image, Error: m.lastErr, Warnings: nonNil(m.warnings)}
	st.Hub = h
	if h.Image, h.State, err = m.runtime.Inspect(ctx); err != nil {
		h.Error = err.Error()
		return st, nil
	}
	if h.State == "" {
		h.State = "missing"
	}
	if h.State != "running" {
		return st, nil
	}
	agent, err := m.agentStatus(ctx, false)
	if err != nil {
		if h.Error == "" {
			h.Error = err.Error()
		}
		return st, nil
	}
	h.Mode, h.ListenPort = agent.Interface.Mode, agent.Interface.ListenPort
	for _, mem := range st.Members {
		if mem.Kind != wgnet.KindGateway {
			continue
		}
		config, err := m.gatewayConfig(ctx, *n, st.Members, mem)
		if err != nil {
			h.Error = "rendering: " + err.Error()
			break
		}
		want, _ := config.Hash()
		h.InSync = want == agent.ConfigHash && agent.Interface.Mode != ""
	}
	return st, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
