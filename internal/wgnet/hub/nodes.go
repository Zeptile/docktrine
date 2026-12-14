package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/docker"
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
	// Takes the agent off the node without waiting for the result: its
	// container goes (wg0 outlives it), then a one-off container runs
	// `down` and removes itself. For a node reached through the tunnel
	// that `down` removes.
	Teardown(ctx context.Context) error
	Close()
}

// Errors the API turns into statuses.
var (
	ErrNotMember   = errors.New("that node isn't on the network")
	ErrMember      = errors.New("that node is already on the network")
	ErrHubDown     = errors.New("the gateway's agent isn't up")
	ErrNotMoved    = errors.New("that node joined over the network")
	ErrUnsupported = errors.New("that node isn't reached over SSH")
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
	return &dockerNode{dockerRuntime{opts: opts, cli: cli}}, nil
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
	return wgnet.Render(*n, members, *member, NodeAccess(s, member))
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
}

// MoveNode moves a node Docktrine reaches over SSH onto the network: it
// starts the agent there over the current connection, adds the node,
// applies its config, checks SSH and Docker over the tunnel, and only then
// points the node's host at its private address. Any failure undoes the
// steps before it. progress is told each step.
//
// The ingress stays where it is: moving it to the private address is part
// of routes over the network.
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
	removeAgent := func() {
		ctx := context.WithoutCancel(ctx)
		if _, err := agent.Exec(ctx, nil, "down"); err != nil {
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

	// 2. Its address, its peer on the gateway, its config
	from, _ := json.Marshal(movedFrom{Host: s.Host, IngressHost: s.IngressHost, IngressPort: s.IngressPort})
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
	logger.Info(fmt.Sprintf("WireGuard: %s moved onto the network (%s, was %s)", s.Name, moved.Host, s.Host))
	return &moved, nil
}

func (m *Manager) applyNode(ctx context.Context, agent NodeAgent, member *wgnet.Member, config *wgnet.Config) error {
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
	out, err := agent.Exec(ctx, b, "apply")
	if err != nil {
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

	// 2. Switch back, then take it off the network
	if err := m.db.UpdateServer(&back); err != nil {
		return nil, err
	}
	if err := m.db.SetNetworkMemberStatus(member.ID, wgnet.StatusLeaving); err != nil {
		logger.Warn("WireGuard: " + err.Error())
	}
	progress("Removing " + s.Name + " from the network")
	m.removeMember(ctx, member, t.Port)
	if _, err := agent.Exec(ctx, nil, "down"); err != nil {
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
		Cmd:    []string{"down"},
		Labels: map[string]string{"docktrine.role": "wg-down"},
	}, &container.HostConfig{
		NetworkMode: "host",
		CapAdd:      []string{"NET_ADMIN"},
		AutoRemove:  true,
		Mounts: []mount.Mount{
			{Type: mount.TypeVolume, Source: d.opts.DataVolume, Target: "/var/lib/docktrine-wg"},
		},
	}, nil, nil, "")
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
	}, &container.HostConfig{
		NetworkMode: "none",
		Mounts:      []mount.Mount{{Type: mount.TypeBind, Source: "/etc/ssh", Target: "/host-ssh", ReadOnly: true}},
	}, nil, nil, "")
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
