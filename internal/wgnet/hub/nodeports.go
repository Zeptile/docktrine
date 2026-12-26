package hub

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/errdefs"
)

// Closing a node's own ports to its containers (design:
// docs/plans/container-security.md, "Reaching the node itself"). The agent
// has the chains (wgnet.NodePortChains); here is what they let through, and
// the switch: closed on trial first, checked, and only then for good. When
// the check fails they're opened again, and when Docktrine can't even do
// that, the agent does it by itself.

// ErrCutOff is a node whose ports were opened again, as something stopped
// answering.
var ErrCutOff = errors.New("its ports are open again")

const portsTrial = 90 * time.Second

// How long what answered before has to answer again, and how often it's
// asked.
var portsCheckFor, portsCheckEvery = 15 * time.Second, time.Second

// OwnNetwork is a network Docktrine's own container is on.
type OwnNetwork struct {
	Name   string
	Bridge string
	// Other containers on it, that are left out with it
	Others []string
}

// ownNetworks is a Runtime that can tell Docktrine's own networks.
type ownNetworks interface {
	OwnNetworks(ctx context.Context) ([]OwnNetwork, error)
}

// IsGateway says whether s is the machine Docktrine runs on, whose agent is
// the gateway's.
func IsGateway(s *database.Server) bool { return strings.HasPrefix(s.Host, "unix://") }

// portsSwitch is the switch's state in the Manager.
type portsSwitch struct {
	// One node at a time
	switching sync.Mutex
	mu        sync.Mutex
	// Nodes on trial
	trial map[int64]bool
	// Dials an address from Docktrine's container; for tests
	dial func(ctx context.Context, addr string) error
}

func (p *portsSwitch) onTrial(id int64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.trial[id]
}

func (p *portsSwitch) setTrial(id int64, on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.trial == nil {
		p.trial = map[int64]bool{}
	}
	if on {
		p.trial[id] = true
	} else {
		delete(p.trial, id)
	}
}

// nodePorts is what s's containers may open on it; nil when its ports are
// open.
func (m *Manager) nodePorts(s *database.Server) (*wgnet.NodePorts, error) {
	trial := m.portsSwitch.onTrial(s.ID)
	if !trial && !s.PortsClosed {
		return nil, nil
	}
	declared, err := m.HostPorts()
	if err != nil {
		return nil, err
	}
	n := &wgnet.NodePorts{Declared: []wgnet.BridgePort{}}
	if trial {
		n.Trial = int(portsTrial.Seconds())
	}
	bridges, err := m.db.ListEnvironmentBridges()
	if err != nil {
		return nil, err
	}
	for _, b := range bridges {
		if b.Server != s.Name {
			continue
		}
		for _, p := range declared[b.Ref] {
			n.Declared = append(n.Declared, wgnet.BridgePort{Bridge: b.Bridge, Port: p})
		}
	}
	n.Sort()
	return n, nil
}

// HostPorts are the ports each environment declares (host_ports:): what it
// runs, and while it's deployed, what it's coming to as well.
func (m *Manager) HostPorts() (map[links.Ref][]wgnet.Port, error) {
	envs, err := m.db.ListLinkEnvironments()
	if err != nil {
		return nil, err
	}
	m.deployingMu.Lock()
	envs = slices.AppendSeq(envs, maps.Values(m.deploying))
	m.deployingMu.Unlock()
	out := map[links.Ref][]wgnet.Port{}
	for _, e := range envs {
		for _, s := range e.HostPorts {
			p, err := manifest.ParseHostPort(s)
			if err != nil {
				return nil, fmt.Errorf("environment %s: host_ports: %w", e.Ref, err)
			}
			out[e.Ref] = append(out[e.Ref], wgnet.Port{Protocol: p.Protocol, Port: p.Port})
		}
	}
	return out, nil
}

// PublicPorts are the load balancer's ports, open to every container on the
// gateway's machine, as they are to anyone.
func (m *Manager) PublicPorts() []wgnet.Port {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.publicPorts()
}

func (m *Manager) publicPorts() []wgnet.Port {
	ports := slices.Clone(m.ports)
	ports = slices.DeleteFunc(ports, func(p wgnet.Port) bool { return p.Private })
	return wgnet.SortPorts(append(ports, wgnet.GatewayPorts()...))
}

// gatewayNodePorts closes the ports of the machine Docktrine runs on, when
// they're to be. Docktrine's own networks are left out: it reaches NPM, its
// tunnels and the network itself through the machine. Called with m.mu held.
func (m *Manager) gatewayNodePorts(ctx context.Context) (*wgnet.NodePorts, error) {
	servers, err := m.db.GetServers()
	if err != nil {
		return nil, err
	}
	for i := range servers {
		if !IsGateway(&servers[i]) {
			continue
		}
		n, err := m.nodePorts(&servers[i])
		if err != nil {
			return nil, err
		}
		if n == nil {
			continue
		}
		n.Public = m.publicPorts()
		own, err := m.OwnNetworks(ctx)
		if err != nil {
			return nil, fmt.Errorf("finding Docktrine's own networks: %w", err)
		}
		for _, o := range own {
			n.Except = append(n.Except, o.Bridge)
		}
		n.Sort()
		return n, nil
	}
	return nil, nil
}

// OwnNetworks are the networks Docktrine's container is on; none when it
// doesn't run in one.
func (m *Manager) OwnNetworks(ctx context.Context) ([]OwnNetwork, error) {
	r, ok := m.runtime.(ownNetworks)
	if !ok {
		return nil, nil
	}
	return r.OwnNetworks(ctx)
}

func (r *dockerRuntime) OwnNetworks(ctx context.Context) ([]OwnNetwork, error) {
	cli, err := r.client()
	if err != nil {
		return nil, err
	}
	// The compose files' name for it, or Docker's: a container's hostname
	// is its ID unless it was given one
	names := []string{"docktrine"}
	if h, err := os.Hostname(); err == nil && h != "docktrine" {
		if _, err := os.Stat("/.dockerenv"); err == nil {
			names = append(names, h)
		}
	}
	found := map[string]OwnNetwork{}
	for _, name := range names {
		c, err := cli.ContainerInspect(ctx, name)
		if errdefs.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if c.NetworkSettings == nil {
			continue
		}
		for name := range c.NetworkSettings.Networks {
			n, err := cli.NetworkInspect(ctx, name, network.InspectOptions{})
			if errdefs.IsNotFound(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if n.Driver != "bridge" {
				continue
			}
			own := OwnNetwork{Name: n.Name, Bridge: deploy.BridgeName(n)}
			for id, e := range n.Containers {
				if id != c.ID {
					own.Others = append(own.Others, e.Name)
				}
			}
			slices.Sort(own.Others)
			found[n.ID] = own
		}
	}
	return slices.SortedFunc(maps.Values(found), func(a, b OwnNetwork) int { return cmp.Compare(a.Name, b.Name) }), nil
}

// NodePortsChange is what closing or opening a node's ports did.
type NodePortsChange struct {
	Closed bool `json:"closed"`
	// What answered with the ports closed, as it did before
	Checked  []string `json:"checked"`
	Warnings []string `json:"warnings"`
}

// SetNodePorts closes s's own ports to its containers, or opens them. They
// close on trial: what answered before must still answer, or they're opened
// again (ErrCutOff).
func (m *Manager) SetNodePorts(ctx context.Context, s *database.Server, closed bool) (*NodePortsChange, error) {
	m.portsSwitch.switching.Lock()
	defer m.portsSwitch.switching.Unlock()
	res := &NodePortsChange{Closed: closed, Checked: []string{}, Warnings: []string{}}
	if !closed {
		if err := m.db.SetServerPortsClosed(s.Name, false); err != nil {
			return nil, err
		}
		if err := m.pushPorts(ctx, s); err != nil && !errors.Is(err, ErrNotMember) {
			res.Warnings = append(res.Warnings, "the node doesn't have it yet ("+err.Error()+"); it's sent again until it does, and its ports stay closed until then")
		}
		return res, nil
	}
	if err := m.canClose(s); err != nil {
		return nil, err
	}
	checks, err := m.answering(ctx, m.portsChecks(s))
	if err != nil {
		return nil, err
	}

	m.portsSwitch.setTrial(s.ID, true)
	// The agent's own deadline is what counts when this can't reach it
	back := func(why error) error {
		m.portsSwitch.setTrial(s.ID, false)
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := m.pushPorts(ctx, s); err != nil {
			logger.Warn("WireGuard: opening " + s.Name + "'s ports again: " + err.Error())
			return fmt.Errorf("%w. %s couldn't be told to open its ports again (%v): it does so by itself within %s", why, s.Name, err, portsTrial)
		}
		return fmt.Errorf("%w: %w", ErrCutOff, why)
	}
	if err := m.pushPorts(ctx, s); err != nil {
		return nil, back(fmt.Errorf("closing them: %w", err))
	}
	if st, err := m.portsState(ctx, s); err != nil {
		return nil, back(fmt.Errorf("asking the agent: %w", err))
	} else if st != "trial" {
		return nil, back(fmt.Errorf("the agent says they're %q, not closed on trial", st))
	}
	if lost := m.stillAnswering(ctx, checks); lost != nil {
		return nil, back(lost)
	}
	for _, c := range checks {
		res.Checked = append(res.Checked, c.what)
	}

	// Recorded first: from here on, anything that renders the config closes
	// them for good
	if err := m.db.SetServerPortsClosed(s.Name, true); err != nil {
		return nil, back(err)
	}
	m.portsSwitch.setTrial(s.ID, false)
	if err := m.pushPorts(ctx, s); err != nil {
		res.Warnings = append(res.Warnings, "the node couldn't be told to keep them closed ("+err.Error()+"): it opens them again when the trial ends, until Docktrine reaches it")
	}
	return res, nil
}

// canClose says why s's ports can't be closed: its agent does it, with the
// network's config.
func (m *Manager) canClose(s *database.Server) error {
	n, err := m.db.GetNetwork()
	if err != nil {
		return err
	}
	if n == nil || !n.Enabled {
		return ErrNotMember
	}
	if IsGateway(s) {
		return nil
	}
	member, err := m.db.GetNetworkMemberByServer(s.ID)
	if err != nil {
		return err
	}
	if member == nil {
		return ErrNotMember
	}
	return nil
}

// pushPorts applies the config of s's machine as it is now.
func (m *Manager) pushPorts(ctx context.Context, s *database.Server) error {
	if err := m.canClose(s); err != nil {
		return err
	}
	if IsGateway(s) {
		return m.Reconcile(ctx)
	}
	fresh, err := m.db.GetServerByName(s.Name)
	if err != nil {
		return err
	}
	if fresh == nil {
		return ErrNotMember
	}
	return m.ApplyNodeAccess(ctx, fresh)
}

// portsState asks s's agent what its firewall has now: closed, trial or
// open; "" when the agent is older than this.
func (m *Manager) portsState(ctx context.Context, s *database.Server) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var st *AgentStatus
	err := m.withAgent(s, func(r Runtime) (err error) {
		st, err = agentStatusOf(ctx, r, false)
		return err
	})
	if err != nil {
		return "", err
	}
	return st.NodePorts, nil
}

// NodePortsState is portsState for a node on the network, else ErrNotMember.
func (m *Manager) NodePortsState(ctx context.Context, s *database.Server) (string, error) {
	if err := m.canClose(s); err != nil {
		return "", err
	}
	return m.portsState(ctx, s)
}

// withAgent calls f with s's agent: the gateway's on Docktrine's own machine.
func (m *Manager) withAgent(s *database.Server, f func(Runtime) error) error {
	if IsGateway(s) {
		return f(m.runtime)
	}
	agent, err := m.nodeAgent(s)
	if err != nil {
		return fmt.Errorf("connecting to %s: %w", s.Name, err)
	}
	defer agent.Close()
	return f(agent)
}

// openPorts records that the ports of the servers which picks are open, as
// their agent is gone.
func (m *Manager) openPorts(which func(*database.Server) bool) error {
	servers, err := m.db.GetServers()
	if err != nil {
		return err
	}
	for i := range servers {
		if servers[i].PortsClosed && which(&servers[i]) {
			if err := m.db.SetServerPortsClosed(servers[i].Name, false); err != nil {
				return err
			}
		}
	}
	return nil
}

// portsCheck is something that has to go on answering.
type portsCheck struct {
	what string
	try  func(ctx context.Context) error
	// It has to answer before, too
	must bool
}

// portsChecks is what closing s's ports must not cut off: Docktrine's way to
// the node and the load balancer's, and on Docktrine's own machine, the way
// to Docktrine and what Docktrine reaches through the machine.
func (m *Manager) portsChecks(s *database.Server) []portsCheck {
	probe := func(what, addr string) portsCheck {
		return portsCheck{what: what, try: func(ctx context.Context) error {
			_, err := m.runtime.Exec(ctx, nil, "probe", addr)
			return err
		}}
	}
	if !IsGateway(s) {
		checks := []portsCheck{{what: "Docker on " + s.Name, must: true, try: func(ctx context.Context) error {
			// A connection of its own: one that's open could outlive the way in
			agent, err := m.nodeAgent(s)
			if err != nil {
				return err
			}
			defer agent.Close()
			return agent.Ping(ctx)
		}}}
		if member, err := m.db.GetNetworkMemberByServer(s.ID); err == nil && member != nil && s.IngressHost == member.Address && s.IngressPort != 0 {
			checks = append(checks, probe("the ingress on "+s.Name, joinPort(s.IngressHost, s.IngressPort)))
		}
		return checks
	}

	host, port := deploy.DocktrineListen()
	checks := []portsCheck{probe("Docktrine", joinPort(host, port))}
	dial := m.portsSwitch.dial
	if dial == nil {
		dial = func(ctx context.Context, addr string) error {
			conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
			if err != nil {
				return err
			}
			return conn.Close()
		}
	}
	seen := map[string]bool{}
	reach := func(what, addr string) {
		if !seen[addr] {
			seen[addr] = true
			checks = append(checks, portsCheck{what: what, try: func(ctx context.Context) error { return dial(ctx, addr) }})
		}
	}
	reach("the load balancer from Docktrine", "host.docker.internal:443")
	reach("the load balancer from Docktrine, over HTTP", "host.docker.internal:80")
	if u, err := url.Parse(os.Getenv("DOCKTRINE_NPM_URL")); err == nil && u.Hostname() != "" {
		p := u.Port()
		if p == "" {
			p = map[string]string{"https": "443"}[u.Scheme]
		}
		reach("Nginx Proxy Manager", net.JoinHostPort(u.Hostname(), cmp.Or(p, "80")))
	}
	servers, err := m.db.GetServers()
	if err != nil {
		return checks
	}
	members, err := m.db.ListNetworkMembers()
	if err != nil {
		return checks
	}
	for i := range servers {
		n := &servers[i]
		j := slices.IndexFunc(members, func(mem wgnet.Member) bool {
			return mem.Kind == wgnet.KindNode && mem.ServerID != nil && *mem.ServerID == n.ID
		})
		if j >= 0 {
			if m.self == nil || members[j].Status != wgnet.StatusUp {
				continue
			}
			// Through the tunnel, whose packets go to this machine
			t, err := parseSSHHost(n.Host)
			if err != nil {
				continue
			}
			addr := joinPort(members[j].Address, t.Port)
			checks = append(checks, portsCheck{what: n.Name + " over the network", try: func(ctx context.Context) error { return m.sshAnswers(ctx, addr) }})
			continue
		}
		u, err := url.Parse(n.Host)
		if err != nil || u.Hostname() == "" {
			continue
		}
		p := u.Port()
		if p == "" && u.Scheme == "ssh" {
			p = "22"
		}
		if p != "" {
			reach(n.Name, net.JoinHostPort(u.Hostname(), p))
		}
	}
	return checks
}

func joinPort(host string, port int) string { return net.JoinHostPort(host, fmt.Sprint(port)) }

// tryChecks runs them side by side, and returns each one's error.
func tryChecks(ctx context.Context, checks []portsCheck) []error {
	errs := make([]error, len(checks))
	var wg sync.WaitGroup
	for i, c := range checks {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
			defer cancel()
			errs[i] = c.try(ctx)
		})
	}
	wg.Wait()
	return errs
}

// answering are the checks that pass now: the others say nothing about the
// ports.
func (m *Manager) answering(ctx context.Context, checks []portsCheck) ([]portsCheck, error) {
	var out []portsCheck
	for i, err := range tryChecks(ctx, checks) {
		if err == nil {
			out = append(out, checks[i])
		} else if checks[i].must {
			return nil, fmt.Errorf("%s doesn't answer, so closing its ports couldn't be checked: %w", checks[i].what, err)
		}
	}
	return out, nil
}

// stillAnswering tries the checks until all pass, and says what doesn't when
// portsCheckFor is over.
func (m *Manager) stillAnswering(ctx context.Context, checks []portsCheck) error {
	deadline := time.Now().Add(portsCheckFor)
	for {
		var left []portsCheck
		var lost []error
		for i, err := range tryChecks(ctx, checks) {
			if err != nil {
				left = append(left, checks[i])
				lost = append(lost, fmt.Errorf("%s stopped answering (%w)", checks[i].what, err))
			}
		}
		if len(left) == 0 {
			return nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return errors.Join(lost...)
		}
		checks = left
		time.Sleep(portsCheckEvery)
	}
}
