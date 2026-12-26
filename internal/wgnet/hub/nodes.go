package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/docker"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/limits"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/pkg/stdcopy"
)

// Nodes on the network: a new machine joining over it (the install script
// runs the agent itself; see AddNode), an existing node moving over and
// back (MoveNode, LeaveNode), and a node removed from Docktrine (DropNode).
//
// Design: docs/roadmap/load-balancer.md, "Moving an existing node over".

// Self is Docktrine's own member (userspace.Manager): the stack ssh reaches
// nodes through.
type Self interface {
	// Brings the stack and ssh's settings in line with the database now
	Reconcile(ctx context.Context) error
	Dial(ctx context.Context, addr string) (net.Conn, error)
}

// NodeAgent is a node's agent and Docker, reached the way every Docker
// call to that node is.
type NodeAgent interface {
	Runtime
	// The node's SSH host keys (/etc/ssh/ssh_host_*_key.pub), read with a
	// one-off container
	HostKeys(ctx context.Context) ([]string, error)
	// Docker answers
	Ping(ctx context.Context) error
	// Swaps a wireguard-go agent by the node's Docker alone, leaving the
	// old container aside for RemoveSwapped (docker.go)
	SwapUserspace(ctx context.Context) error
	RemoveSwapped(ctx context.Context) error
	// Takes the agent off the node without waiting for the result: its
	// container goes (wg0 outlives it), then a one-off container runs
	// `down` and removes itself. For a node reached through the tunnel
	// that `down` removes.
	Teardown(ctx context.Context) error
	Close()
}

// Errors the API turns into statuses.
var (
	ErrNotMember    = errors.New("that node isn't on the network")
	ErrMember       = errors.New("that node is already on the network")
	ErrHubDown      = errors.New("the gateway's agent isn't up")
	ErrNotMoved     = errors.New("that node joined over the network")
	ErrUnsupported  = errors.New("that node isn't reached over SSH")
	ErrGatewayNode  = errors.New("that node is the gateway")
	ErrOtherNetwork = errors.New("that machine is already on a WireGuard network")
)

// How long a node gets to shake hands and answer SSH over the tunnel.
var nodeWait = time.Minute

// SetSelf gives the hub Docktrine's own member.
func (m *Manager) SetSelf(s Self) { m.self = s }

// Image is the docktrine-wg image nodes run, the gateway's.
func (m *Manager) Image() string { return m.opts.Image }

func (m *Manager) nodeAgent(s *database.Server) (NodeAgent, error) {
	if m.connectNode != nil {
		return m.connectNode(s)
	}
	cli, err := docker.Connect(s)
	if err != nil {
		return nil, err
	}
	opts := m.opts
	opts.Network = "host"
	return &dockerNode{dockerRuntime{opts: opts, cli: cli, node: true}}, nil
}

func (m *Manager) trustHostKeys(host string, port int, keys []string) error {
	if m.trustKeys != nil {
		return m.trustKeys(host, port, keys)
	}
	return docker.TrustHostKeys(host, port, keys)
}

// Ready returns the network when nodes can join it: on, with the
// gateway's agent up.
func (m *Manager) Ready() (*wgnet.Network, error) {
	n, err := m.db.GetNetwork()
	if err != nil {
		return nil, err
	}
	if n == nil || !n.Enabled {
		return nil, database.ErrNoNetwork
	}
	gw, err := m.gatewayMember()
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	lastErr := m.lastErr
	m.mu.Unlock()
	switch {
	case gw == nil:
		return nil, fmt.Errorf("%w: it hasn't joined the network yet", ErrHubDown)
	case lastErr != "":
		return nil, fmt.Errorf("%w: %s", ErrHubDown, lastErr)
	case gw.Status != wgnet.StatusUp:
		return nil, fmt.Errorf("%w (%s)", ErrHubDown, gw.Status)
	}
	return n, nil
}

// sshTarget is where a server's ssh:// host points.
type sshTarget struct {
	User string
	Host string
	Port int
}

func parseSSHHost(host string) (*sshTarget, error) {
	if !strings.HasPrefix(host, "ssh://") {
		return nil, ErrUnsupported
	}
	u, err := url.Parse(host)
	if err != nil {
		return nil, fmt.Errorf("the node's host %q: %w", host, err)
	}
	t := &sshTarget{User: u.User.Username(), Host: u.Hostname(), Port: 22}
	if p := u.Port(); p != "" {
		if t.Port, err = strconv.Atoi(p); err != nil {
			return nil, fmt.Errorf("the node's host %q: bad port", host)
		}
	}
	if t.User == "" || t.Host == "" {
		return nil, fmt.Errorf("the node's host %q needs a user and an address", host)
	}
	return t, nil
}

// NodeAccess is what a node's firewall lets in over the tunnel: SSH on the
// port its host uses, and the ingress only once the node's ingress is its
// private address (the gateway then reaches it at ingress_port).
func NodeAccess(s *database.Server, member *wgnet.Member) wgnet.NodeAccess {
	a := wgnet.NodeAccess{SSHPort: 22}
	if t, err := parseSSHHost(s.Host); err == nil {
		a.SSHPort = t.Port
	}
	if s.IngressHost == member.Address {
		a.IngressPort = s.IngressPort
	}
	return a
}

// NodeConfig renders a node's config.
func (m *Manager) NodeConfig(s *database.Server, member *wgnet.Member) (*wgnet.Config, error) {
	n, err := m.db.GetNetwork()
	if err != nil {
		return nil, err
	}
	if n == nil {
		return nil, database.ErrNoNetwork
	}
	members, err := m.db.ListNetworkMembers()
	if err != nil {
		return nil, err
	}
	access := NodeAccess(s, member)
	if access.Routes, access.Services, err = m.routePorts(s.Name, member.Address); err != nil {
		return nil, err
	}
	if s.Isolated {
		routes, err := PrivateAppRoutes(m.db)
		if err != nil {
			return nil, err
		}
		for _, r := range routes {
			access.Closed = append(access.Closed, wgnet.Port{Protocol: r.Kind, Port: r.ListenPort})
		}
	}
	c, err := wgnet.Render(*n, members, *member, access)
	if err != nil {
		return nil, err
	}
	c.NodePorts, err = m.nodePorts(s)
	return c, err
}

// PrivateAppRoutes are apps' old private routes (options: { private: true }
// in docktrine.yaml's routes:), which isolation closes to a node's
// containers. Custom routes stay open.
func PrivateAppRoutes(db *database.DB) ([]lb.Route, error) {
	routes, err := db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	out := []lb.Route{}
	for _, r := range routes {
		if r.Source == lb.SourceGenerated && r.Options.Private && r.Options.Service == "" && r.Enabled &&
			(r.Kind == lb.KindTCP || r.Kind == lb.KindUDP) {
			out = append(out, r)
		}
	}
	return out, nil
}

// Sample asks a node's agent who talks to whom on its bridges, and what
// they open on the node itself, for seconds (docktrine-wg sample).
func (m *Manager) Sample(ctx context.Context, s *database.Server, seconds int) (*wgnet.Sample, error) {
	if err := m.canClose(s); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(seconds+20)*time.Second)
	defer cancel()
	var out []byte
	err := m.withAgent(s, func(r Runtime) (err error) {
		out, err = r.Exec(ctx, nil, "sample", strconv.Itoa(seconds))
		return err
	})
	if err != nil {
		return nil, err
	}
	var res wgnet.Sample
	if err := json.Unmarshal(out, &res); err != nil {
		return nil, fmt.Errorf("docktrine-wg sample: %w", err)
	}
	return &res, nil
}

// routePorts are the node ports of the load balancer's tcp and udp routes
// to address, the server's, which deploys publish there (docktrine.yaml's routes:), and
// the node's side of private services: once there is one anywhere, every
// node gets it, with its replicas' node ports (private:) as Published and
// what its consumers may open as Links.
func (m *Manager) routePorts(server, address string) ([]wgnet.Port, *wgnet.NodeServices, error) {
	routes, err := m.db.ListLBRoutes()
	if err != nil {
		return nil, nil, err
	}
	ports := []wgnet.Port{}
	var services *wgnet.NodeServices
	// Node ports of the services' replicas on this node
	local := map[serviceKey][]int{}
	for _, r := range routes {
		if (r.Source != lb.SourceGenerated && r.Source != lb.SourceDatabase) || (r.Kind != lb.KindTCP && r.Kind != lb.KindUDP) {
			continue
		}
		if r.Options.Service != "" && services == nil {
			services = &wgnet.NodeServices{Links: []wgnet.ServiceLink{}, Published: []wgnet.Port{}}
		}
		for _, b := range r.Backends {
			host, port, err := net.SplitHostPort(b.Address)
			n, _ := strconv.Atoi(port)
			if err != nil || host != address || n == 0 {
				continue
			}
			// Published also lets the gateway in
			if r.Options.Service != "" {
				services.Published = append(services.Published, wgnet.Port{Protocol: r.Kind, Port: n})
				if host, port, err := net.SplitHostPort(r.Options.Service); err == nil && r.Enabled {
					sp, _ := strconv.Atoi(port)
					key := serviceKey{host, r.Kind, sp}
					if b.Backup {
						// Only the gateway knows whether the others are down
						continue
					}
					local[key] = append(local[key], n)
				}
			} else {
				ports = append(ports, wgnet.Port{Protocol: r.Kind, Port: n})
			}
		}
	}
	if services != nil {
		// A database's replica that no name leads to is closed as well
		databases, err := m.db.ManagedNodePorts()
		if err != nil {
			return nil, nil, err
		}
		for _, n := range databases[server] {
			services.Published = append(services.Published, wgnet.Port{Protocol: lb.KindTCP, Port: n})
		}
		services.Published = wgnet.SortPorts(services.Published)
		// What its consumers may open
		access, err := m.serviceAccess()
		if err != nil {
			return nil, nil, err
		}
		if l := access.nodes[address]; l != nil {
			services.Links = l
		}
		// Those with a replica here are reached straight
		byKey := map[serviceKey]int{}
		for _, l := range services.Links {
			key := serviceKey{l.Address, l.Protocol, l.Port}
			if local[key] == nil {
				continue
			}
			i, ok := byKey[key]
			if !ok {
				i, byKey[key] = len(services.Local), len(services.Local)
				services.Local = append(services.Local, wgnet.LocalService{Address: l.Address, Protocol: l.Protocol, Port: l.Port, NodePorts: local[key]})
			}
			services.Local[i].Bridges = append(services.Local[i].Bridges, l.Bridge)
		}
	}
	return wgnet.SortPorts(ports), services, nil
}

// ApplyNodeAccess pushes a node's config now, as deploys do once its tcp
// and udp routes change, so its firewall lets the gateway in to their
// ports. A node that isn't on the network has nothing to push.
func (m *Manager) ApplyNodeAccess(ctx context.Context, s *database.Server) error {
	m.nodeMu.Lock()
	defer m.nodeMu.Unlock()
	member, err := m.db.GetNetworkMemberByServer(s.ID)
	if err != nil || member == nil {
		return err
	}
	agent, err := m.nodeAgent(s)
	if err != nil {
		return fmt.Errorf("connecting to %s: %w", s.Name, err)
	}
	defer agent.Close()
	return m.applyNodeFor(ctx, agent, s, member)
}

// pushNow applies the gateway's peers and Docktrine's ssh settings now,
// not on the next tick, so a new node is reachable at once.
func (m *Manager) pushNow(ctx context.Context) error {
	if err := m.Reconcile(ctx); err != nil {
		return fmt.Errorf("the gateway: %w", err)
	}
	if m.self != nil {
		if err := m.self.Reconcile(ctx); err != nil {
			return fmt.Errorf("Docktrine's own member: %w", err)
		}
	}
	return nil
}

// AddNode puts a node on the network with the public key its agent made:
// it gives it an address, trusts hostKeys there, and pushes its peer to
// the gateway and its address to ssh. The node's config comes back for its
// agent to apply. On failure nothing is left behind. With no movedFrom the
// node is joining over the network: its host and ingress_host become its
// address.
func (m *Manager) AddNode(ctx context.Context, s *database.Server, publicKey, movedFrom string, hostKeys []string) (*wgnet.Member, *wgnet.Config, error) {
	m.nodeMu.Lock()
	defer m.nodeMu.Unlock()
	return m.addNode(ctx, s, publicKey, movedFrom, hostKeys)
}

func (m *Manager) addNode(ctx context.Context, s *database.Server, publicKey, movedFrom string, hostKeys []string) (*wgnet.Member, *wgnet.Config, error) {
	if _, err := m.Ready(); err != nil {
		return nil, nil, err
	}
	t, err := parseSSHHost(s.Host)
	if err != nil {
		return nil, nil, err
	}
	if existing, err := m.db.GetNetworkMemberByServer(s.ID); err != nil {
		return nil, nil, err
	} else if existing != nil {
		return nil, nil, ErrMember
	}
	id := s.ID
	member := &wgnet.Member{Kind: wgnet.KindNode, ServerID: &id, PublicKey: publicKey, MovedFrom: movedFrom}
	if err := m.db.AddNetworkMember(member); err != nil {
		return nil, nil, err
	}
	undo := func() { m.removeMember(context.WithoutCancel(ctx), member, t.Port) }
	if movedFrom == "" {
		// Joining over the network: the node lives at its address, SSH and
		// ingress alike
		s.Host = docker.SSHURL(t.User, member.Address, t.Port)
		s.IngressHost = member.Address
		if err := m.db.UpdateServer(s); err != nil {
			undo()
			return nil, nil, err
		}
	}
	if err := m.trustHostKeys(member.Address, t.Port, hostKeys); err != nil {
		undo()
		return nil, nil, fmt.Errorf("the node's SSH host keys: %w", err)
	}
	config, err := m.NodeConfig(s, member)
	if err != nil {
		undo()
		return nil, nil, err
	}
	if err := m.pushNow(ctx); err != nil {
		undo()
		return nil, nil, err
	}
	logger.Info(fmt.Sprintf("WireGuard: %s joined as %s", s.Name, member.Address))
	return member, config, nil
}

// removeMember takes a node's member off the network: off the gateway,
// out of ssh's settings and known_hosts. Its address stays retired.
func (m *Manager) removeMember(ctx context.Context, member *wgnet.Member, sshPort int) {
	if _, err := m.db.RemoveNetworkMember(member.ID); err != nil {
		logger.Warn("WireGuard: removing member " + member.Address + ": " + err.Error())
	}
	if err := m.trustHostKeys(member.Address, sshPort, nil); err != nil {
		logger.Warn("WireGuard: " + err.Error())
	}
	if err := m.pushNow(ctx); err != nil {
		logger.Warn("WireGuard: " + err.Error())
		// The loop tries again
		m.Push()
	}
}

// WaitForNode waits until the node answers SSH at its address through
// Docktrine's stack: the node shook hands with the gateway, and Docktrine
// reaches it.
func (m *Manager) WaitForNode(ctx context.Context, member *wgnet.Member, sshPort int) error {
	if m.self == nil {
		return fmt.Errorf("Docktrine isn't on the network")
	}
	n, _ := m.db.GetNetwork()
	addr := net.JoinHostPort(member.Address, strconv.Itoa(sshPort))
	deadline := time.Now().Add(nodeWait)
	var last error
	for {
		if last = m.sshAnswers(ctx, addr); last == nil {
			return nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
	endpoint := "the gateway's UDP port"
	if n != nil {
		endpoint = fmt.Sprintf("%s:%d/udp", n.Endpoint, n.ListenPort)
	}
	return fmt.Errorf("the node didn't answer over the network within %s (%v). Check that the node reaches %s:"+
		" the gateway's firewall and its cloud provider's must let it in, and the node must be able to send UDP out",
		nodeWait, last, endpoint)
}

func (m *Manager) sshAnswers(ctx context.Context, addr string) error {
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := m.self.Dial(dctx, addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	banner := make([]byte, 4)
	if _, err := io.ReadFull(conn, banner); err != nil {
		return fmt.Errorf("no SSH banner: %w", err)
	}
	if string(banner) != "SSH-" {
		return fmt.Errorf("something other than SSH answers at %s", addr)
	}
	return nil
}

// movedFrom is what a node used before it moved over, for the way back.
type movedFrom struct {
	Host        string `json:"host"`
	IngressHost string `json:"ingress_host"`
	IngressPort int    `json:"ingress_port"`
	// Where the ingress listened ("" for every address) when moving
	// restarted it; nil: it wasn't
	IngressBind *string `json:"ingress_bind,omitempty"`
}

// MoveNode moves a node Docktrine reaches over SSH onto the network: it
// starts the agent there over the current connection, adds the node,
// applies its config, checks SSH and Docker over the tunnel, and only then
// points the node's host at its private address. Any failure undoes the
// steps before it. progress is told each step.
//
// Then its ingress moves to the private address too (moveIngress), so the
// load balancer reaches it through the tunnel.
func (m *Manager) MoveNode(ctx context.Context, s *database.Server, progress func(string)) (*database.Server, error) {
	m.nodeMu.Lock()
	defer m.nodeMu.Unlock()
	if progress == nil {
		progress = func(string) {}
	}
	n, err := m.Ready()
	if err != nil {
		return nil, err
	}
	t, err := parseSSHHost(s.Host)
	if err != nil {
		return nil, err
	}
	if existing, err := m.db.GetNetworkMemberByServer(s.ID); err != nil {
		return nil, err
	} else if existing != nil {
		return nil, ErrMember
	}

	// 1. The agent, over the node's current connection
	progress("Starting docktrine-wg on " + s.Name)
	agent, err := m.nodeAgent(s)
	if err != nil {
		return nil, fmt.Errorf("connecting to %s: %w", s.Name, err)
	}
	defer agent.Close()
	_, state, err := agent.Inspect(ctx)
	if err != nil {
		return nil, fmt.Errorf("connecting to %s: %w", s.Name, err)
	}
	// The gateway's own machine, added as a node over SSH: its docktrine-wg
	// is the hub's, so don't touch it (undoing would take the hub down)
	if state == "running" {
		if st, err := agentStatusOf(ctx, agent, false); err == nil {
			if gw, err := m.gatewayMember(); err == nil && gw != nil && st.PublicKey == gw.PublicKey {
				return nil, fmt.Errorf("%w: %s runs the gateway's docktrine-wg, so it's the gateway's own machine, on the network already as %s",
					ErrGatewayNode, s.Name, gw.Address)
			}
		}
	}
	removeAgent := func() {
		ctx := context.WithoutCancel(ctx)
		if _, err := agent.Exec(ctx, nil, "down", "forget"); err != nil {
			logger.Warn("WireGuard: " + s.Name + ": " + err.Error())
		}
		if state == "" {
			if err := agent.Remove(ctx); err != nil {
				logger.Warn("WireGuard: " + s.Name + ": " + err.Error())
			}
		}
	}
	changed, err := agent.Ensure(ctx)
	if err != nil {
		return nil, fmt.Errorf("starting docktrine-wg on %s: %w", s.Name, err)
	}
	st, err := agentStatusOf(ctx, agent, changed)
	if err != nil {
		removeAgent()
		return nil, fmt.Errorf("docktrine-wg on %s: %w", s.Name, err)
	}
	// It runs a config Docktrine didn't give it as this node: another
	// Docktrine's, or one left from a removal it never heard of. Taking it
	// over would cut the first off, and bring back a removed key
	if st.ConfigHash != "" {
		return nil, fmt.Errorf("%w: docktrine-wg on %s has a config already. If it's left from a node removed earlier, run this on it and try again: "+
			"docker exec docktrine-wg docktrine-wg down forget", ErrOtherNetwork, s.Name)
	}
	out, err := agent.Exec(ctx, nil, "overlaps", n.CIDR)
	if err != nil {
		removeAgent()
		return nil, err
	}
	var overlaps struct {
		Routes []string `json:"routes"`
	}
	if err := json.Unmarshal(out, &overlaps); err != nil {
		removeAgent()
		return nil, fmt.Errorf("docktrine-wg overlaps: %w: %s", err, out)
	}
	if len(overlaps.Routes) > 0 {
		removeAgent()
		return nil, fmt.Errorf("%w: %s overlaps %s on %s", ErrOverlap, n.CIDR, strings.Join(overlaps.Routes, "; "), s.Name)
	}
	hostKeys, err := agent.HostKeys(ctx)
	if err != nil {
		removeAgent()
		return nil, fmt.Errorf("reading %s's SSH host keys: %w", s.Name, err)
	}

	// How its ingress listens, for the way back
	var binding *deploy.IngressBinding
	if m.ingress != nil {
		if binding, err = m.ingress.GetIngressBinding(ctx, s); err != nil {
			removeAgent()
			return nil, fmt.Errorf("reading %s's ingress: %w", s.Name, err)
		}
	}

	// 2. Its address, its peer on the gateway, its config
	mf := movedFrom{Host: s.Host, IngressHost: s.IngressHost, IngressPort: s.IngressPort}
	if binding != nil && binding.Port != 0 && (!binding.Everywhere() || !binding.Trusts(wgnet.At(mustPrefix(n.CIDR), wgnet.GatewayOffset).String())) {
		bind := binding.Bind()
		mf.IngressBind = &bind
	}
	from, _ := json.Marshal(mf)
	member, config, err := m.addNode(ctx, s, st.PublicKey, string(from), hostKeys)
	if err != nil {
		removeAgent()
		return nil, err
	}
	undo := func() {
		m.removeMember(context.WithoutCancel(ctx), member, t.Port)
		removeAgent()
	}
	progress(fmt.Sprintf("%s is %s on the network; applying its config", s.Name, member.Address))
	if err := m.applyNode(ctx, agent, member, config); err != nil {
		undo()
		return nil, fmt.Errorf("applying %s's config: %w", s.Name, err)
	}

	// 3. SSH and Docker over the tunnel
	progress("Waiting for " + s.Name + " to answer over the network")
	if err := m.WaitForNode(ctx, member, t.Port); err != nil {
		if st, e := agentStatusOf(ctx, agent, false); e == nil && len(st.Peers) > 0 && st.Peers[0].LatestHandshake == 0 {
			err = fmt.Errorf("%w (%s has had no handshake with the gateway)", err, s.Name)
		}
		undo()
		return nil, err
	}
	moved := *s
	moved.Host = docker.SSHURL(t.User, member.Address, t.Port)
	check, err := m.nodeAgent(&moved)
	if err == nil {
		err = check.Ping(ctx)
		check.Close()
	}
	if err != nil {
		undo()
		return nil, fmt.Errorf("Docker over the network on %s: %w", s.Name, err)
	}

	// 4. SSH switches over
	if err := m.db.UpdateServer(&moved); err != nil {
		undo()
		return nil, err
	}
	progress(fmt.Sprintf("%s is reached at %s", s.Name, moved.Host))

	// 5. The ingress switches over
	if binding != nil && binding.Port != 0 {
		switched, _, err := m.moveIngress(ctx, &moved, member, agent, binding, progress)
		if err != nil {
			if e := m.db.UpdateServer(s); e != nil {
				logger.Warn("WireGuard: " + s.Name + ": " + e.Error())
			}
			undo()
			return nil, err
		}
		moved = *switched
		progress(fmt.Sprintf("The load balancer reaches %s at %s:%d", s.Name, moved.IngressHost, moved.IngressPort))
	} else if m.ingress != nil {
		progress(s.Name + " has no ingress, so it stays as it is (install it with docktrine nodes ingress)")
	}
	logger.Info(fmt.Sprintf("WireGuard: %s moved onto the network (%s, was %s)", s.Name, moved.Host, s.Host))
	return &moved, nil
}

func mustPrefix(cidr string) netip.Prefix {
	p, _ := wgnet.ParseCIDR(cidr)
	return p
}

func (m *Manager) applyNode(ctx context.Context, agent NodeAgent, member *wgnet.Member, config *wgnet.Config) error {
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	want, err := config.Hash()
	if err != nil {
		return err
	}
	b, err := config.JSON()
	if err != nil {
		return err
	}
	// The node runs the gateway's docktrine-wg: an upgraded gateway brings
	// its nodes' agents along on the next push, as an older one refuses
	// fields it doesn't know. The key and wg0 outlive the container. If it
	// can't be swapped (no pull, say), the running one is tried anyway.
	// With wireguard-go, wg0 goes with the container, and with it the way
	// to the node's Docker: the node's Docker swaps it alone.
	userspace := false
	if img, state, err := agent.Inspect(ctx); err == nil && img != "" && img != m.opts.Image && state == "running" {
		st, err := agentStatusOf(ctx, agent, false)
		userspace = err == nil && st.Interface.Mode == "wireguard-go"
	}
	var changed bool
	var upgradeErr error
	if userspace {
		upgradeErr = m.swapUserspace(parent, agent)
		changed = upgradeErr == nil
		// The apply's minute starts now
		cancel()
		ctx, cancel = context.WithTimeout(parent, time.Minute)
		defer cancel()
	} else {
		changed, upgradeErr = agent.Ensure(ctx)
	}
	if upgradeErr != nil {
		logger.Warn("WireGuard: the node at " + member.Address + " stays on its docktrine-wg: " + upgradeErr.Error())
	}
	if upgradeErr == nil && changed {
		logger.Info("WireGuard: the node at " + member.Address + " now runs " + m.opts.Image)
		if _, err := agentStatusOf(ctx, agent, true); err != nil {
			return fmt.Errorf("docktrine-wg after its upgrade to %s: %w", m.opts.Image, err)
		}
	}
	out, err := agent.Exec(ctx, b, "apply")
	if err != nil {
		if upgradeErr != nil {
			return fmt.Errorf("%w (and it couldn't be upgraded to %s: %v)", err, m.opts.Image, upgradeErr)
		}
		return err
	}
	var res applyResult
	if err := json.Unmarshal(out, &res); err != nil {
		return fmt.Errorf("docktrine-wg apply: %w: %s", err, out)
	}
	if res.ConfigHash != want {
		return fmt.Errorf("docktrine-wg applied a config with hash %s, want %s: is it the same version as Docktrine?", res.ConfigHash, want)
	}
	return m.db.SetNetworkMemberConfigHash(member.ID, want)
}

// swapWait is how long a node may take to answer again after its
// wireguard-go agent's swap, and swapPoll how often it's asked.
var swapWait, swapPoll = 2 * time.Minute, 2 * time.Second

// swapUserspace swaps a wireguard-go agent for the gateway's (see
// SwapUserspace), then waits for the node to answer through its new tunnel
// and removes the old container.
func (m *Manager) swapUserspace(ctx context.Context, agent NodeAgent) error {
	ctx, cancel := context.WithTimeout(ctx, swapWait+time.Minute)
	defer cancel()
	if err := agent.SwapUserspace(ctx); err != nil {
		return err
	}
	deadline := time.Now().Add(swapWait)
	for {
		if _, err := agentStatusOf(ctx, agent, false); err == nil {
			break
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return fmt.Errorf("the node didn't answer within %s of its agent's swap: on the node, `docker rm -f docktrine-wg && docker rename docktrine-wg-old docktrine-wg && docker update --restart unless-stopped docktrine-wg && docker start docktrine-wg` puts the old one back", swapWait)
		}
		time.Sleep(swapPoll)
	}
	if err := agent.RemoveSwapped(ctx); err != nil {
		logger.Warn("WireGuard: removing the old docktrine-wg: " + err.Error())
	}
	return nil
}

// LeaveNode moves a node back off the network: its host (and ingress) go
// back to what they were, checked over the old address first, then its
// peer leaves the gateway and its agent stops, taking wg0 and its chains
// with it. A node that joined over the network has nowhere to go back to:
// ErrNotMoved (remove it from Docktrine instead).
func (m *Manager) LeaveNode(ctx context.Context, s *database.Server, progress func(string)) (*database.Server, error) {
	m.nodeMu.Lock()
	defer m.nodeMu.Unlock()
	if progress == nil {
		progress = func(string) {}
	}
	member, err := m.db.GetNetworkMemberByServer(s.ID)
	if err != nil {
		return nil, err
	}
	if member == nil {
		return nil, ErrNotMember
	}
	if member.MovedFrom == "" {
		return nil, ErrNotMoved
	}
	var from movedFrom
	if err := json.Unmarshal([]byte(member.MovedFrom), &from); err != nil || from.Host == "" {
		return nil, fmt.Errorf("%s's old settings are unreadable (%q)", s.Name, member.MovedFrom)
	}
	t, err := parseSSHHost(s.Host)
	if err != nil {
		return nil, err
	}

	// 1. The old address still works
	back := *s
	back.Host, back.IngressHost, back.IngressPort = from.Host, from.IngressHost, from.IngressPort
	progress("Checking SSH and Docker at " + back.Host)
	agent, err := m.nodeAgent(&back)
	if err == nil {
		err = agent.Ping(ctx)
	}
	if err != nil {
		if agent != nil {
			agent.Close()
		}
		return nil, fmt.Errorf("Docktrine can't reach %s at its old address %s, so it stays on the network: %w", s.Name, back.Host, err)
	}
	defer agent.Close()

	// 2. The ingress and its routes go back, then SSH, then it leaves the
	// network. Leaving first, so the ingress no longer counts it a member
	if err := m.db.SetNetworkMemberStatus(member.ID, wgnet.StatusLeaving); err != nil {
		return nil, err
	}
	stay := func(err error) (*database.Server, error) {
		// Or the gateway would drop its peer while its host still is its
		// address on the network
		if e := m.db.SetNetworkMemberStatus(member.ID, wgnet.StatusUp); e != nil {
			logger.Warn("WireGuard: " + e.Error())
		}
		return nil, fmt.Errorf("%w; %s stays on the network", err, s.Name)
	}
	if err := m.leaveIngress(ctx, s, member, from, progress); err != nil {
		return stay(err)
	}
	if err := m.db.UpdateServer(&back); err != nil {
		return stay(fmt.Errorf("saving %s's old address: %w", s.Name, err))
	}
	progress("Removing " + s.Name + " from the network")
	m.removeMember(ctx, member, t.Port)
	// Its own ports open with it. Should it come back, they're closed again
	// by hand, once checked
	if err := m.openPorts(func(o *database.Server) bool { return o.ID == s.ID }); err != nil {
		logger.Warn("WireGuard: " + s.Name + ": " + err.Error())
	}
	back.PortsClosed = false
	// Its key goes too: joining again makes a new one
	if _, err := agent.Exec(ctx, nil, "down", "forget"); err != nil {
		logger.Warn("WireGuard: " + s.Name + ": " + err.Error())
	}
	if err := agent.Remove(ctx); err != nil {
		logger.Warn("WireGuard: " + s.Name + ": " + err.Error())
	}
	logger.Info(fmt.Sprintf("WireGuard: %s left the network (back at %s)", s.Name, back.Host))
	return &back, nil
}

// DropNode takes a node that's being removed from Docktrine off the
// network: its agent stops (if the node still answers), then its peer goes
// from the gateway and its address from ssh. A node that isn't on the
// network is left alone, with no Docker call.
func (m *Manager) DropNode(ctx context.Context, s *database.Server) error {
	m.nodeMu.Lock()
	defer m.nodeMu.Unlock()
	member, err := m.db.GetNetworkMemberByServer(s.ID)
	if err != nil || member == nil {
		return err
	}
	port := 22
	if t, err := parseSSHHost(s.Host); err == nil {
		port = t.Port
	}
	actx, cancel := context.WithTimeout(ctx, 20*time.Second)
	if agent, err := m.nodeAgent(s); err == nil {
		if err := agent.Teardown(actx); err != nil {
			logger.Warn("WireGuard: " + s.Name + " (being removed): " + err.Error())
		}
		agent.Close()
	}
	cancel()
	if err := m.db.SetNetworkMemberStatus(member.ID, wgnet.StatusLeaving); err != nil {
		logger.Warn("WireGuard: " + err.Error())
	}
	m.removeMember(ctx, member, port)
	logger.Info(fmt.Sprintf("WireGuard: %s left the network (removed from Docktrine)", s.Name))
	return nil
}

// dockerNode is a node's agent and Docker, through the Docker client
// Docktrine uses for that node.
type dockerNode struct {
	dockerRuntime
}

func (d *dockerNode) Close() { d.cli.Close() }

func (d *dockerNode) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, err := d.cli.ServerVersion(ctx)
	return err
}

func (d *dockerNode) Teardown(ctx context.Context) error {
	if err := d.Remove(ctx); err != nil {
		return err
	}
	created, err := d.cli.ContainerCreate(ctx, &container.Config{
		Image:  d.opts.Image,
		Cmd:    []string{"down", "forget"},
		Labels: map[string]string{"docktrine.role": "wg-down"},
	}, limits.Least(&container.HostConfig{
		NetworkMode: "host",
		AutoRemove:  true,
		Tmpfs:       map[string]string{"/run": runTmpfs},
		Mounts: []mount.Mount{
			{Type: mount.TypeVolume, Source: d.opts.DataVolume, Target: "/var/lib/docktrine-wg"},
		},
	}, agentCapabilities...), nil, nil, "")
	if err != nil {
		return err
	}
	// Starting it may be the last thing the tunnel carries
	return d.cli.ContainerStart(ctx, created.ID, container.StartOptions{})
}

// HostKeys reads the node's SSH host keys with a one-off container of the
// agent's image, which is already on the node.
func (d *dockerNode) HostKeys(ctx context.Context) ([]string, error) {
	cli := d.cli
	created, err := cli.ContainerCreate(ctx, &container.Config{
		Image:      d.opts.Image,
		Entrypoint: []string{"/bin/sh", "-c"},
		Cmd:        []string{"cat /host-ssh/ssh_host_*_key.pub"},
		Labels:     map[string]string{"docktrine.role": "wg-hostkeys"},
	}, limits.Helper(&container.HostConfig{
		NetworkMode: "none",
		// Over the image's volume, or each run leaves an anonymous one
		Tmpfs:  map[string]string{"/var/lib/docktrine-wg": "ro,size=4k"},
		Mounts: []mount.Mount{{Type: mount.TypeBind, Source: "/etc/ssh", Target: "/host-ssh", ReadOnly: true}},
	}), nil, nil, "")
	if err != nil {
		return nil, err
	}
	defer cli.ContainerRemove(context.WithoutCancel(ctx), created.ID, container.RemoveOptions{Force: true})
	if err := cli.ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
		return nil, err
	}
	waitC, errC := cli.ContainerWait(ctx, created.ID, container.WaitConditionNotRunning)
	select {
	case err := <-errC:
		return nil, err
	case <-waitC:
	}
	logs, err := cli.ContainerLogs(ctx, created.ID, container.LogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		return nil, err
	}
	defer logs.Close()
	var stdout, stderr bytes.Buffer
	if _, err := stdcopy.StdCopy(&stdout, &stderr, logs); err != nil {
		return nil, err
	}
	var keys []string
	for _, line := range strings.Split(stdout.String(), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			keys = append(keys, line)
		}
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("no keys in /etc/ssh: %s", strings.TrimSpace(stderr.String()))
	}
	return keys, nil
}
