package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// Routes over the network: a node on it gets its private address as its
// ingress, so the load balancer (on the gateway's host network, from .1)
// reaches it through the tunnel instead of an SSH tunnel. Design:
// docs/roadmap/load-balancer.md, "Moving an existing node over".

// Ingress is the node's ingress and the routes to it (deploy.Deployer).
type Ingress interface {
	GetIngressBinding(ctx context.Context, s *database.Server) (*deploy.IngressBinding, error)
	InstallIngress(s *database.Server, opts deploy.IngressOptions) error
	StartIngress(ctx context.Context, s *database.Server) ([]string, error)
	RerouteIngress(ctx context.Context, from, to, cause string) (int, func(), error)
}

// SetIngress gives the hub the nodes' ingresses. Without it, moving a node
// leaves its ingress where it is.
func (m *Manager) SetIngress(i Ingress) { m.ingress = i }

// How often a node's ingress is checked when nothing suggests it
// restarted; a new endpoint (a reboot gives wg0 a new port) checks it at
// once.
var ingressCheckEvery = 10 * time.Minute

// How many times the gateway asks a node's ingress before giving up
var probeAttempts = 3

// probeIngress asks the gateway's agent for an HTTP answer from addr, the
// way the load balancer reaches it. Any status counts: the node's Traefik
// answers 404 for a hostname it doesn't route.
func (m *Manager) probeIngress(ctx context.Context, addr string) error {
	var err error
	for i := 0; i < probeAttempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return err
			case <-time.After(time.Second):
			}
		}
		// Its own timeout, above the agent's 5 s, so what's reported is
		// the agent's answer, not a cut-off exec
		actx, cancel := context.WithTimeout(ctx, 10*time.Second)
		var out []byte
		out, err = m.runtime.Exec(actx, nil, "probe", addr)
		cancel()
		if err == nil {
			var res struct {
				Status int `json:"status"`
			}
			if err = json.Unmarshal(out, &res); err == nil {
				return nil
			}
		}
	}
	return err
}

// moveIngress points a node that just moved over at its private address
// for its ingress: its firewall lets the gateway in on the ingress port,
// the ingress listens on the address (as well as where it did) and
// trusts the gateway's forwarded headers, the load balancer gets an
// answer through the tunnel, and the routes to the old ingress follow.
// b is how its ingress listened before (it has one). It returns the node
// as saved and an undo.
func (m *Manager) moveIngress(ctx context.Context, s *database.Server, member *wgnet.Member, agent NodeAgent, b *deploy.IngressBinding, progress func(string)) (*database.Server, func(), error) {
	n, err := m.db.GetNetwork()
	if err != nil || n == nil {
		return nil, nil, fmt.Errorf("the network: %v", err)
	}
	p, err := wgnet.ParseCIDR(n.CIDR)
	if err != nil {
		return nil, nil, err
	}
	gateway := wgnet.At(p, wgnet.GatewayOffset).String()

	switched := *s
	switched.IngressHost, switched.IngressPort = member.Address, b.Port
	var undos []func()
	undo := func() {
		for i := len(undos) - 1; i >= 0; i-- {
			undos[i]()
		}
	}

	// The node's firewall lets .1 in on the ingress port
	progress(fmt.Sprintf("Letting the gateway reach %s's ingress on port %d", s.Name, b.Port))
	if err := m.applyNodeFor(ctx, agent, &switched, member); err != nil {
		return nil, nil, fmt.Errorf("opening %s's ingress to the gateway: %w", s.Name, err)
	}
	undos = append(undos, func() {
		if err := m.applyNodeFor(context.WithoutCancel(ctx), agent, s, member); err != nil {
			logger.Warn("WireGuard: " + s.Name + ": " + err.Error())
		}
	})

	// The ingress listens on the address and trusts the gateway
	if !b.Everywhere() || !b.Trusts(gateway) {
		bind := ""
		if !b.Everywhere() {
			bind = b.Bind() + "," + member.Address
		}
		progress(fmt.Sprintf("Restarting %s's ingress to listen on %s", s.Name, member.Address))
		if err := m.ingress.InstallIngress(&switched, deploy.IngressOptions{Port: b.Port, Bind: bind}); err != nil {
			undo()
			return nil, nil, fmt.Errorf("restarting %s's ingress: %w", s.Name, err)
		}
		undos = append(undos, func() {
			// Reinstalled as it was, before the member is gone, so it
			// trusts what it did
			if err := m.ingress.InstallIngress(s, deploy.IngressOptions{Port: b.Port, Bind: b.Bind()}); err != nil {
				logger.Warn("WireGuard: putting " + s.Name + "'s ingress back: " + err.Error())
			}
		})
	}

	// The load balancer's path: the gateway's host network, from .1
	addr := net.JoinHostPort(member.Address, strconv.Itoa(b.Port))
	progress("Checking that the gateway reaches " + addr)
	if err := m.probeIngress(ctx, addr); err != nil {
		undo()
		return nil, nil, fmt.Errorf("the gateway can't reach %s's ingress at %s: %w", s.Name, addr, err)
	}

	// The routes follow
	if err := m.db.UpdateServer(&switched); err != nil {
		undo()
		return nil, nil, err
	}
	undos = append(undos, func() {
		if err := m.db.UpdateServer(s); err != nil {
			logger.Warn("WireGuard: " + s.Name + ": " + err.Error())
		}
	})
	if s.IngressHost != "" && s.IngressPort != 0 {
		from := net.JoinHostPort(s.IngressHost, strconv.Itoa(s.IngressPort))
		n, unroute, err := m.ingress.RerouteIngress(ctx, from, addr, "network:"+s.Name)
		if err != nil {
			undo()
			return nil, nil, err
		}
		undos = append(undos, unroute)
		if n > 0 {
			progress(fmt.Sprintf("%d route(s) now reach %s at %s", n, s.Name, addr))
		}
	}
	return &switched, undo, nil
}

// leaveIngress puts a node's ingress back where it was before it moved
// over (from), before the node leaves: it listens where it did, and the
// routes go back to the old ingress.
func (m *Manager) leaveIngress(ctx context.Context, s *database.Server, member *wgnet.Member, from movedFrom, progress func(string)) error {
	if m.ingress == nil || s.IngressHost != member.Address || s.IngressPort == 0 {
		return nil
	}
	if from.IngressBind != nil {
		progress(fmt.Sprintf("Restarting %s's ingress to listen where it did", s.Name))
		back := *s
		// Over the old address: the gateway drops a leaving member's peer
		// on its next pass, and the tunnel with it
		back.Host, back.IngressHost = from.Host, from.IngressHost
		bind := *from.IngressBind
		if err := m.ingress.InstallIngress(&back, deploy.IngressOptions{Port: s.IngressPort, Bind: bind}); err != nil {
			return fmt.Errorf("restarting %s's ingress: %w", s.Name, err)
		}
	}
	if from.IngressHost != "" && from.IngressPort != 0 {
		to := net.JoinHostPort(from.IngressHost, strconv.Itoa(from.IngressPort))
		addr := net.JoinHostPort(member.Address, strconv.Itoa(s.IngressPort))
		n, _, err := m.ingress.RerouteIngress(ctx, addr, to, "network:"+s.Name)
		if err != nil {
			return err
		}
		if n > 0 {
			progress(fmt.Sprintf("%d route(s) back to %s", n, to))
		}
	}
	return nil
}

// applyNodeFor renders and applies the node's config with s's settings
// (its SSH port, and the ingress port when its ingress is on the network).
func (m *Manager) applyNodeFor(ctx context.Context, agent NodeAgent, s *database.Server, member *wgnet.Member) error {
	config, err := m.NodeConfig(s, member)
	if err != nil {
		return err
	}
	return m.applyNode(ctx, agent, member, config)
}

// ingressSeen is what the watch last saw of a node.
type ingressSeen struct {
	endpoint string
	at       time.Time
}

// watchIngresses starts the ingress, and the apps with tcp or udp routes,
// of a node on the network that has them stopped: bound to the node's private address, it fails to start when
// Docker starts it before wg0 is up at boot, and Docker doesn't try again.
// A node that's up is checked when its endpoint changes (a reboot gives
// wg0 a new port) and every ingressCheckEvery.
func (m *Manager) watchIngresses(ctx context.Context) {
	if m.ingress == nil {
		return
	}
	members, err := m.db.ListNetworkMembers()
	if err != nil || len(members) == 0 {
		return
	}
	servers, err := m.db.GetServers()
	if err != nil {
		return
	}
	byID := map[int64]database.Server{}
	for _, s := range servers {
		byID[s.ID] = s
	}
	now := time.Now()
	for _, mem := range members {
		// Only nodes that are up: one that isn't can't be reached, and
		// trying stalls the loop (and its alerts) for the ssh timeout
		if mem.Kind != wgnet.KindNode || mem.ServerID == nil || mem.Status != wgnet.StatusUp || mem.LastHandshakeAt == nil {
			continue
		}
		s, ok := byID[*mem.ServerID]
		if !ok || s.IngressHost != mem.Address {
			continue
		}
		seen := m.ingressSeen[mem.ID]
		if seen.endpoint == mem.Endpoint && now.Sub(seen.at) < ingressCheckEvery {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		started, err := m.ingress.StartIngress(cctx, &s)
		cancel()
		if len(started) > 0 {
			logger.Info("WireGuard: started " + strings.Join(started, ", ") + " on " + s.Name + ", which had failed to start (a reboot before wg0 was up?)")
		}
		if err != nil {
			logger.Warn("WireGuard: checking " + s.Name + "'s ingress: " + err.Error())
			continue
		}
		m.ingressSeen[mem.ID] = ingressSeen{endpoint: mem.Endpoint, at: now}
	}
}
