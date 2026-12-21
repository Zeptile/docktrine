package hub

import (
	"net"
	"net/netip"
	"strconv"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// Private services on the gateway (design: docs/roadmap/private-network.md,
// "Names and addresses"): each service route's address is redirected to its
// port on the load balancer, which nobody may open yet but who the rules
// let in.

// gatewayServices are the services the gateway's agent serves: every
// enabled service route's, and those whose route is gone but whose port a
// config Caddy runs (or is about to) still listens on, until it no longer
// does. So a service's rules are there before Caddy listens on its port,
// and stay until it has stopped: the port is never open meanwhile. Called
// with m.mu held.
func (m *Manager) gatewayServices(c *wgnet.Config) ([]wgnet.GatewayService, error) {
	prefix, err := netip.ParsePrefix(c.Interface.Address)
	if err != nil {
		return nil, err
	}
	prefix = prefix.Masked()
	routes, err := m.db.ListLBRoutes()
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
		s := wgnet.GatewayService{Address: host, Protocol: r.Kind, Port: n, GatewayPort: r.ListenPort}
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
