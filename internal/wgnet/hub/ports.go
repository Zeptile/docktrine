package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// The load balancer's tcp and udp ports on the gateway (design: "The
// firewall", in "TCP and UDP routes"). The agent opens them, so it also
// runs while the network is off and a tcp or udp route exists: then its
// config has no interface, only ports.

// SetPorts makes the gateway's agent open exactly ports, starting it when
// the network is off, or removing it once neither the network nor a port
// needs it. It keeps the rules of the services on services, the ports
// Caddy runs or is about to (gatewayServices). It returns what the agent then reports (nil once it's gone).
// The load balancer calls it before loading a config that listens on a
// new port, and after a load, with the ports of what Caddy runs.
func (m *Manager) SetPorts(ctx context.Context, ports, services []wgnet.Port) (*wgnet.PortsReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ports, m.portsSet = wgnet.SortPorts(ports), true
	m.servicePorts = wgnet.SortPorts(services)
	n, err := m.db.GetNetwork()
	if err != nil {
		return nil, err
	}
	if n != nil && n.Enabled {
		if err := m.reconcile(ctx, n); err != nil {
			m.lastErr = err.Error()
			return nil, err
		}
		m.lastErr = ""
	} else if err := m.reconcilePorts(ctx); err != nil {
		return nil, err
	} else if len(m.ports) == 0 {
		return nil, nil
	}
	report, err := m.portsReport(ctx)
	if err != nil || report.Firewall != wgnet.FirewallD || report.DBus || m.dbus {
		return report, err
	}
	// firewalld: only it can open the ports, over D-Bus. Recreate the
	// container with the system bus's socket and apply again.
	logger.Info("Load balancer ports: the gateway runs firewalld; recreating " + m.opts.Container + " with the system D-Bus socket")
	m.dbus = true
	m.runtime.SetDBus(true)
	if err := m.applyAgain(ctx); err != nil {
		return nil, err
	}
	return m.portsReport(ctx)
}

// Report is what the agent says about the firewall, the ports and the
// host's bound sockets, starting it if it isn't running, without changing
// what it applies.
func (m *Manager) Report(ctx context.Context) (*wgnet.PortsReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	changed, err := m.runtime.Ensure(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := m.agentStatus(ctx, changed); err != nil {
		return nil, err
	}
	return m.portsReport(ctx)
}

func (m *Manager) portsReport(ctx context.Context) (*wgnet.PortsReport, error) {
	out, err := m.runtime.Exec(ctx, nil, "ports")
	if err != nil {
		return nil, err
	}
	var r wgnet.PortsReport
	if err := json.Unmarshal(out, &r); err != nil {
		return nil, fmt.Errorf("docktrine-wg ports: %w: %s", err, out)
	}
	return &r, nil
}

// reconcilePorts runs the agent for the ports alone, with the network off.
// With no ports it removes the agent's rules and its container, if there
// is one.
func (m *Manager) reconcilePorts(ctx context.Context) error {
	if len(m.ports) == 0 {
		_, state, err := m.runtime.Inspect(ctx)
		if err != nil || state == "" {
			return err
		}
		if state == "running" {
			out, err := m.runtime.Exec(ctx, nil, "down")
			if err != nil {
				return err
			}
			var res struct {
				Removed []string `json:"removed"`
			}
			if json.Unmarshal(out, &res) == nil && len(res.Removed) > 0 {
				logger.Info("Load balancer ports: " + strings.Join(res.Removed, ", "))
			}
		}
		logger.Info("Load balancer ports: none left and the network is off; removing " + m.opts.Container)
		return m.runtime.Remove(ctx)
	}
	changed, err := m.runtime.Ensure(ctx)
	if err != nil {
		return err
	}
	st, err := m.agentStatus(ctx, changed)
	if err != nil {
		return err
	}
	c := portsConfig(m.ports)
	want, err := c.Hash()
	if err != nil {
		return err
	}
	if st.ConfigHash == want {
		return nil
	}
	return m.apply(ctx, c)
}

// portsConfig is the gateway's config with the network off.
func portsConfig(ports []wgnet.Port) *wgnet.Config {
	return &wgnet.Config{Peers: []wgnet.Peer{}, Firewall: []wgnet.Chain{}, Ports: ports}
}

// apply has the agent apply c.
func (m *Manager) apply(ctx context.Context, c *wgnet.Config) error {
	b, err := c.JSON()
	if err != nil {
		return err
	}
	out, err := m.runtime.Exec(ctx, b, "apply")
	if err != nil {
		return err
	}
	var res applyResult
	if err := json.Unmarshal(out, &res); err != nil {
		return fmt.Errorf("docktrine-wg apply: %w: %s", err, out)
	}
	if len(res.Changed) > 0 {
		logger.Info("Load balancer ports: gateway: " + strings.Join(res.Changed, ", "))
	}
	m.warnings = res.Warnings
	return nil
}

// applyAgain recreates the agent's container if it must (the D-Bus
// socket), and applies its config even though the hash hasn't changed.
func (m *Manager) applyAgain(ctx context.Context) error {
	changed, err := m.runtime.Ensure(ctx)
	if err != nil {
		return err
	}
	if _, err := m.agentStatus(ctx, changed); err != nil {
		return err
	}
	n, err := m.db.GetNetwork()
	if err != nil {
		return err
	}
	if n == nil || !n.Enabled {
		return m.apply(ctx, portsConfig(m.ports))
	}
	gw, err := m.gatewayMember()
	if err != nil || gw == nil {
		return err
	}
	members, err := m.db.ListNetworkMembers()
	if err != nil {
		return err
	}
	c, err := m.gatewayConfig(ctx, *n, members, *gw)
	if err != nil {
		return err
	}
	return m.apply(ctx, c)
}

// gatewayConfig is the gateway's config with the network on: its peers and
// chains, and the load balancer's ports.
func (m *Manager) gatewayConfig(ctx context.Context, n wgnet.Network, members []wgnet.Member, gw wgnet.Member) (*wgnet.Config, error) {
	devices, err := m.devicesAccess()
	if err != nil {
		return nil, err
	}
	c, err := wgnet.Render(n, devices.withoutSuspended(members), gw, wgnet.NodeAccess{})
	if err != nil {
		return nil, err
	}
	if len(m.ports) > 0 {
		c.Ports = slices.Clone(m.ports)
	}
	services, err := m.gatewayServices(c, devices)
	if err != nil {
		return nil, err
	}
	docktrine := wgnet.Port{Protocol: "tcp", Port: deploy.DocktrineHostPort()}
	if err := c.ServeToNodes(append(slices.Clone(m.ports), docktrine), services); err != nil {
		return nil, err
	}
	fenced, err := m.fencedPorts(members)
	if err != nil {
		return nil, err
	}
	if err := c.CutOff(fenced); err != nil {
		return nil, err
	}
	if err := c.ServeHostnames(devices.hostDevices()); err != nil {
		return nil, err
	}
	names := devices.dnsNames(services)
	if p, err := netip.ParsePrefix(c.Interface.Address); err == nil {
		names = append(names, devices.hostNames(p.Addr().String())...)
	}
	if err := c.ServeDNS(names); err != nil {
		return nil, err
	}
	if c.NodePorts, err = m.gatewayNodePorts(ctx); err != nil {
		return nil, err
	}
	m.hostAccessSeen(devices)
	return c, nil
}

// adoptPorts takes the ports the agent has, before the load balancer has
// said which it wants (Docktrine just started), so a reconcile of the
// network doesn't close them in the meantime.
func (m *Manager) adoptPorts(ctx context.Context) {
	if m.portsSet || m.portsAdopted {
		return
	}
	r, err := m.portsReport(ctx)
	if err != nil {
		// An agent from before phase 3 has no `ports`: it has none
		var agentErr *AgentError
		if !errors.As(err, &agentErr) {
			return
		}
	} else {
		for _, p := range r.Ports {
			m.ports = append(m.ports, p.Port)
		}
		m.ports = wgnet.SortPorts(m.ports)
	}
	m.portsAdopted = true
}
