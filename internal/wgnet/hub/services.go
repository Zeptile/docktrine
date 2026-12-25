package hub

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// Private services on the gateway (design: docs/roadmap/private-network.md,
// "Names and addresses"): each service route's address is redirected to its
// port on the load balancer, which only the nodes running an allowed
// consumer may open, and on the gateway's own machine, its bridges.

// gatewayServices are the services the gateway's agent serves: every
// enabled service route's, and those whose route is gone but whose port a
// config Caddy runs (or is about to) still listens on, until it no longer
// does. So a service's rules are there before Caddy listens on its port,
// and stay until it has stopped: the port is never open meanwhile. Called
// with m.mu held.
func (m *Manager) gatewayServices(c *wgnet.Config, devices *deviceAccess) ([]wgnet.GatewayService, error) {
	prefix, err := netip.ParsePrefix(c.Interface.Address)
	if err != nil {
		return nil, err
	}
	prefix = prefix.Masked()
	routes, err := m.db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	access, err := m.serviceAccess()
	if err != nil {
		return nil, err
	}
	served := map[string]wgnet.GatewayService{}
	for _, r := range routes {
		if !r.Enabled || r.Options.Service == "" {
			continue
		}
		host, port, err := net.SplitHostPort(r.Options.Service)
		n, _ := strconv.Atoi(port)
		if err != nil || n == 0 {
			continue
		}
		key := serviceKey{host, r.Kind, n}
		s := wgnet.GatewayService{Address: host, Protocol: r.Kind, Port: n, GatewayPort: r.ListenPort,
			Members: append(slices.Clone(access.members[key]), devices.reach[host]...), Bridges: access.bridges[key]}
		for _, b := range r.Backends {
			// The gateway's own machine's replicas are on loopback, out of
			// its containers' reach
			ap, err := netip.ParseAddrPort(b.Address)
			if err == nil && prefix.Contains(ap.Addr()) {
				s.Backends = append(s.Backends, wgnet.NodePort{Address: ap.Addr().String(), Port: int(ap.Port())})
			}
		}
		served[lb.PortKey(r.Kind, r.ListenPort)] = s
	}
	for _, p := range m.servicePorts {
		if s, ok := m.served[p.String()]; ok && served[p.String()].Address == "" {
			// Its route is gone: nobody may open it any more
			s.Members, s.Bridges = nil, nil
			served[p.String()] = s
		}
	}
	m.served = served
	out := make([]wgnet.GatewayService, 0, len(served))
	for _, s := range served {
		out = append(out, s)
	}
	return out, nil
}

// serviceKey is a port of a service: its address, protocol and port.
type serviceKey struct {
	address, protocol string
	port              int
}

// access is who may open which service, from the allowed links and where
// their consumers run.
type access struct {
	// On the gateway: the addresses of nodes running a consumer, and the
	// bridges of consumers on its own machine
	members, bridges map[serviceKey][]string
	// On nodes, by member address
	nodes map[string][]wgnet.ServiceLink
}

// serviceAccess works out who may open which service: each allowed port
// of an allowed link, and each managed database's port for the apps linked
// to it, from each node a replica of the consumer is on, by
// its environment's bridge there. A database's replicas open their
// primary's as well. A node off the network has no way in.
func (m *Manager) serviceAccess() (*access, error) {
	a := &access{members: map[serviceKey][]string{}, bridges: map[serviceKey][]string{}, nodes: map[string][]wgnet.ServiceLink{}}
	all, err := m.links()
	if err != nil {
		return a, err
	}
	databases, err := m.db.ListManagedAccess()
	if err != nil {
		return a, err
	}
	replicas, err := m.db.ListManagedReplicaAccess()
	if err != nil || len(all)+len(databases)+len(replicas) == 0 {
		return a, err
	}
	services, err := m.db.ListPrivateServices()
	if err != nil {
		return nil, err
	}
	addresses := map[links.Ref]string{}
	for _, s := range services {
		addresses[links.Ref{App: s.App, Environment: s.Environment}] = s.Address
	}
	bridges, err := m.db.ListEnvironmentBridges()
	if err != nil {
		return nil, err
	}
	placed := map[links.Ref][]database.EnvironmentBridge{}
	for _, b := range bridges {
		placed[b.Ref] = append(placed[b.Ref], b)
	}
	servers, err := m.db.GetServers()
	if err != nil {
		return nil, err
	}
	members, err := m.db.ListNetworkMembers()
	if err != nil {
		return nil, err
	}
	byID := map[int64]string{}
	for _, mem := range members {
		if mem.Kind == wgnet.KindNode && mem.ServerID != nil {
			byID[*mem.ServerID] = mem.Address
		}
	}
	// A node's member address, or "" for the gateway's own machine
	where := map[string]*string{}
	for _, s := range servers {
		if strings.HasPrefix(s.Host, "unix://") {
			where[s.Name] = new(string)
		} else if addr, ok := byID[s.ID]; ok {
			where[s.Name] = &addr
		}
	}

	openFrom := func(server, bridge string, key serviceKey) {
		node := where[server]
		switch {
		case node == nil:
		case *node == "":
			a.bridges[key] = append(a.bridges[key], bridge)
		default:
			a.members[key] = append(a.members[key], *node)
			a.nodes[*node] = append(a.nodes[*node], wgnet.ServiceLink{Bridge: bridge, Address: key.address, Protocol: key.protocol, Port: key.port})
		}
	}
	open := func(consumer links.Ref, key serviceKey) {
		for _, b := range placed[consumer] {
			openFrom(b.Server, b.Bridge, key)
		}
	}
	for _, l := range all {
		address := addresses[l.Provider]
		if l.State != links.StateAllowed || address == "" {
			continue
		}
		for _, p := range l.Ports {
			if !p.Allowed {
				continue
			}
			open(l.Consumer, serviceKey{address, p.Protocol, p.Port})
		}
	}
	for _, l := range databases {
		open(links.Ref{App: l.App, Environment: l.Environment}, serviceKey{l.Address, "tcp", l.Port})
	}
	for _, r := range replicas {
		openFrom(r.Server, r.Bridge, serviceKey{r.Address, "tcp", r.Port})
	}
	return a, nil
}

// SetDeploying says env is being deployed with what it now says, or with
// nil that it's done. Meanwhile its links are those of both what it runs
// and what it's coming to use, so the replicas that start using a new
// name find it open, and those still on the old spec keep theirs. What it
// no longer uses closes once it's done. SyncServices pushes it.
func (m *Manager) SetDeploying(ref links.Ref, env *links.Environment) {
	m.deployingMu.Lock()
	defer m.deployingMu.Unlock()
	if env == nil {
		delete(m.deploying, ref)
		return
	}
	if m.deploying == nil {
		m.deploying = map[links.Ref]links.Environment{}
	}
	m.deploying[ref] = *env
}

// links are the links as they stand, with the uses of the environments
// being deployed added to what they run.
func (m *Manager) links() ([]links.Link, error) {
	m.deployingMu.Lock()
	deploying := maps.Clone(m.deploying)
	m.deployingMu.Unlock()
	if len(deploying) == 0 {
		return m.db.ListLinks()
	}
	envs, err := m.db.ListLinkEnvironments()
	if err != nil {
		return nil, err
	}
	for i := range envs {
		if next, ok := deploying[envs[i].Ref]; ok {
			for _, u := range next.Uses {
				if !slices.Contains(envs[i].Uses, u) {
					envs[i].Uses = append(envs[i].Uses, u)
				}
			}
			delete(deploying, envs[i].Ref)
		}
	}
	// Its first deploy: nothing runs yet but what's coming
	for _, next := range deploying {
		envs = append(envs, links.Environment{Ref: next.Ref, Preview: next.Preview, Uses: next.Uses})
	}
	decisions, err := m.db.ListLinkDecisions()
	if err != nil {
		return nil, err
	}
	return links.Resolve(envs, decisions), nil
}

// SyncServices pushes who may open private services now, as a deploy has
// changed it: to the gateway, then to every node whose config differs
// from what it last applied. It returns the nodes it pushed to. A node
// asleep or lost is left to the loop, once it's back.
func (m *Manager) SyncServices(ctx context.Context) ([]string, error) {
	n, err := m.db.GetNetwork()
	if err != nil || n == nil || !n.Enabled {
		return nil, err
	}
	if err := m.Reconcile(ctx); err != nil {
		return nil, fmt.Errorf("the gateway: %w", err)
	}
	return m.syncNodes(ctx, func(mem wgnet.Member) bool { return mem.Status != wgnet.StatusAsleep })
}

// syncRetry is how long the loop waits to push again to a node that is up
// but refused its config (an older agent), as trying stalls the loop. One
// that was away is tried again as soon as it's back: once it's had a
// handshake since.
const syncRetry = 5 * time.Minute

// syncNodesLoop is the loop's part: nodes that are up get their config
// again when it differs from what they last applied, such as one that was
// away while a link changed.
func (m *Manager) syncNodesLoop(ctx context.Context) {
	now := time.Now()
	pushed, err := m.syncNodes(ctx, func(mem wgnet.Member) bool {
		if mem.Status != wgnet.StatusUp || mem.LastHandshakeAt == nil {
			delete(m.syncFailed, mem.ID)
			return false
		}
		failed := m.syncFailed[mem.ID]
		return mem.LastHandshakeAt.After(failed) || now.Sub(failed) > syncRetry
	})
	if len(pushed) > 0 {
		logger.Info("WireGuard: pushed the configs of " + strings.Join(pushed, ", ") + ", which differed from what they ran")
	}
	if err != nil {
		logger.Warn("WireGuard: " + err.Error())
	}
}

// syncNodes applies the config of each node that want picks, if it
// differs from the one it last applied.
func (m *Manager) syncNodes(ctx context.Context, want func(wgnet.Member) bool) ([]string, error) {
	m.nodeMu.Lock()
	defer m.nodeMu.Unlock()
	members, err := m.db.ListNetworkMembers()
	if err != nil {
		return nil, err
	}
	lost, err := m.db.LostServers()
	if err != nil {
		return nil, err
	}
	servers, err := m.db.GetServers()
	if err != nil {
		return nil, err
	}
	byID := map[int64]*database.Server{}
	for i := range servers {
		byID[servers[i].ID] = &servers[i]
	}
	var pushed []string
	var errs []error
	for i := range members {
		mem := &members[i]
		if mem.Kind != wgnet.KindNode || mem.ServerID == nil || lost[*mem.ServerID] || mem.Status == wgnet.StatusLeaving || !want(*mem) {
			continue
		}
		s := byID[*mem.ServerID]
		if s == nil {
			continue
		}
		config, err := m.NodeConfig(s, mem)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", s.Name, err))
			continue
		}
		hash, err := config.Hash()
		if err != nil || hash == mem.ConfigHash {
			continue
		}
		if err := m.pushNode(ctx, s, mem, config); err != nil {
			m.syncFailed[mem.ID] = time.Now()
			errs = append(errs, fmt.Errorf("%s: %w", s.Name, err))
			continue
		}
		delete(m.syncFailed, mem.ID)
		pushed = append(pushed, s.Name)
	}
	return pushed, errors.Join(errs...)
}

func (m *Manager) pushNode(ctx context.Context, s *database.Server, member *wgnet.Member, config *wgnet.Config) error {
	agent, err := m.nodeAgent(s)
	if err != nil {
		return fmt.Errorf("connecting: %w", err)
	}
	defer agent.Close()
	return m.applyNode(ctx, agent, member, config)
}

// fencedPorts are where the old primaries of databases were published that
// nobody may be led to any more.
func (m *Manager) fencedPorts(members []wgnet.Member) ([]wgnet.NodePort, error) {
	fenced, err := m.db.ManagedFencedPorts()
	if err != nil || len(fenced) == 0 {
		return nil, err
	}
	servers, err := m.db.GetServers()
	if err != nil {
		return nil, err
	}
	list := []wgnet.NodePort{}
	for _, f := range fenced {
		for _, s := range servers {
			if s.Name != f.Server {
				continue
			}
			for _, mem := range members {
				if mem.Kind == wgnet.KindNode && mem.ServerID != nil && *mem.ServerID == s.ID {
					list = append(list, wgnet.NodePort{Address: mem.Address, Port: f.Port})
				}
			}
		}
	}
	return list, nil
}
