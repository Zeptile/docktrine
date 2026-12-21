package gateway

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// The ports of tcp and udp routes on the gateway (design: "Listen ports"
// and "The firewall", in "TCP and UDP routes"). The gateway's docktrine-wg
// agent opens them: Docktrine's container can't, and the load balancer's
// shouldn't. The ports opened are those of the config Caddy runs, so a
// revert, a pause or safe mode open and close the same ports as the routes
// they load: a port is opened before the config that listens on it loads,
// and closed after the config without it has.

// Firewall is the gateway's agent (hub.Manager).
type Firewall interface {
	// SetPorts opens exactly ports (starting the agent when the network is
	// off), and reports on them; nil once the agent isn't needed. services
	// are the private services' ports that Caddy runs or is about to: the
	// agent keeps its rules for them, which it doesn't open.
	SetPorts(ctx context.Context, ports, services []wgnet.Port) (*wgnet.PortsReport, error)
	// Report says what's bound on the host, starting the agent if needed.
	Report(ctx context.Context) (*wgnet.PortsReport, error)
}

// SetFirewall gives the manager the gateway's agent. Without one (tests,
// or no Docker socket), ports aren't opened or checked.
func (m *Manager) SetFirewall(f Firewall) { m.firewall = f }

// Port states in Status.
const (
	PortOpen = "open"
	// The agent couldn't open it, or the rule is gone and not back yet
	PortFailed = "failed"
	// An nftables ruleset of the user's own: open it there
	PortUnmanaged = "unmanaged"
	// Something else on the gateway holds it: its routes aren't loaded
	PortTaken = "taken"
	// Its routes aren't in the config Caddy runs yet (pending, paused)
	PortNotLoaded = "not loaded"
)

// PortStatus is a gateway port that tcp or udp routes listen on.
type PortStatus struct {
	// tcp/5432
	Port   string   `json:"port"`
	Routes []string `json:"routes"`
	State  string   `json:"state"`
	// Only on the WireGuard network (private routes): open from wg0 alone
	Private bool `json:"private,omitempty"`
	// What holds a taken port: the addresses it's bound on
	HeldBy string `json:"held_by,omitempty"`
	// A firewall error, or what to do
	Message string `json:"message,omitempty"`
}

func toWG(keys, private []string) []wgnet.Port {
	var ports []wgnet.Port
	for _, k := range keys {
		if p, err := wgnet.ParsePort(k); err == nil {
			p.Private = slices.Contains(private, k)
			ports = append(ports, p)
		}
	}
	return wgnet.SortPorts(ports)
}

func union(a, b []string) []string {
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

// setPorts asks the agent to open exactly keys, those in private on the
// WireGuard network only, to keep the rules of services, and keeps its
// report. An install with no tcp or udp route never gets here with
// anything to open, and asks the agent nothing once it knows there's
// nothing to close.
func (m *Manager) setPorts(ctx context.Context, keys, private, services []string) {
	if m.firewall == nil {
		return
	}
	if len(keys) == 0 && len(services) == 0 && m.portsKnown && len(m.portsOpen) == 0 && len(m.servicesKept) == 0 && m.portsErr == "" {
		return
	}
	report, err := m.firewall.SetPorts(ctx, toWG(keys, private), toWG(services, nil))
	m.portsKnown = true
	if err != nil {
		m.portsErr = err.Error()
		logger.Warn("Load balancer: opening ports " + strings.Join(keys, ", ") + ": " + err.Error())
		return
	}
	if !slices.Equal(m.portsOpen, keys) {
		logger.Info(fmt.Sprintf("Load balancer: gateway ports open: [%s]", strings.Join(keys, " ")))
	}
	m.portsOpen, m.servicesKept, m.portsReport, m.portsErr = slices.Clone(keys), slices.Clone(services), report, ""
}

// runningConfig is what Caddy runs now, nil when it can't be read.
func (m *Manager) runningConfig(ctx context.Context) []byte {
	c, err := m.admin.Config(ctx)
	if err != nil {
		return nil
	}
	return c
}

// openFor opens config's ports next to those of what runs now, before
// config loads.
func (m *Manager) openFor(ctx context.Context, config []byte) {
	if m.firewall == nil {
		return
	}
	runningConfig := m.runningConfig(ctx)
	want, _ := lb.ConfigPorts(config)
	running, _ := lb.ConfigPorts(runningConfig)
	wantServices, _ := lb.ConfigServicePorts(config)
	runningServices, _ := lb.ConfigServicePorts(runningConfig)
	// A service's rules stay until no config listens on its port: rules
	// first, then Caddy; Caddy first, then no rules
	services := union(wantServices, runningServices)
	if len(want) == 0 && len(running) == 0 {
		m.setPorts(ctx, nil, nil, services)
		return
	}
	wantPrivate, _ := lb.ConfigPrivatePorts(config)
	runningPrivate, _ := lb.ConfigPrivatePorts(runningConfig)
	keys := union(want, running)
	// Private only if every config that listens on it has it private: a
	// route going public opens before the config loads, and one going
	// private closes to the internet once it has
	var private []string
	for _, k := range keys {
		if (!slices.Contains(want, k) || slices.Contains(wantPrivate, k)) &&
			(!slices.Contains(running, k) || slices.Contains(runningPrivate, k)) {
			private = append(private, k)
		}
	}
	m.setPorts(ctx, keys, private, services)
}

// settlePorts leaves open only the ports of what Caddy runs now.
func (m *Manager) settlePorts(ctx context.Context) {
	if m.firewall == nil {
		return
	}
	config, err := m.admin.Config(ctx)
	if err != nil {
		return
	}
	ports, _ := lb.ConfigPorts(config)
	private, _ := lb.ConfigPrivatePorts(config)
	services, _ := lb.ConfigServicePorts(config)
	m.setPorts(ctx, ports, private, services)
}

// detectTaken finds which of the routes' ports something else holds: bound
// on the host, and not by the config Caddy runs. Ports Caddy couldn't bind
// (inUse) count too. They're left out of the render until they're free.
func (m *Manager) detectTaken(ctx context.Context, s lb.Settings) error {
	if m.firewall == nil {
		return nil
	}
	s.TakenPorts = nil
	full, err := m.render(s, false)
	if err != nil {
		return err
	}
	ports, _ := lb.ConfigPorts(full)
	taken := map[string]string{}
	if len(ports) > 0 {
		report, err := m.firewall.Report(ctx)
		if err != nil {
			// Not knowing isn't a reason to hold the routes back: Caddy's
			// own refusal still marks a port taken
			logger.Warn("Load balancer: the gateway's bound ports: " + err.Error())
		} else {
			running, _ := lb.ConfigPorts(m.runningConfig(ctx))
			for _, l := range report.Listening {
				key := lb.PortKey(l.Protocol, l.Port)
				if slices.Contains(ports, key) && !slices.Contains(running, key) {
					taken[key] = strings.TrimPrefix(taken[key]+", "+l.Address, ", ")
				}
			}
		}
	}
	for key, at := range m.inUse {
		// Tried again after a while, in case what held it is gone
		if !slices.Contains(ports, key) || (taken[key] == "" && time.Since(at) > InUseRetryAfter) {
			delete(m.inUse, key)
		} else if taken[key] == "" {
			taken[key] = inUseHolder
		}
	}
	for key, by := range taken {
		if m.taken[key] == "" {
			logger.Warn("Load balancer: " + key + " is held by something else on the gateway (" + by + "): its routes are left out")
		}
	}
	for key := range m.taken {
		if taken[key] == "" {
			logger.Info("Load balancer: " + key + " is free again")
		}
	}
	m.taken = taken
	return nil
}

// InUseRetryAfter is how long a port Caddy couldn't bind, and that the
// bound-ports report doesn't show, stays left out before it's tried again.
const InUseRetryAfter = 5 * time.Minute

const inUseHolder = "something Caddy couldn't bind next to"

// markInUse records a port Caddy said it couldn't bind, and reports
// whether it's new (so the config is worth rendering again without it).
func (m *Manager) markInUse(refusal string) bool {
	key := lb.PortInUse(refusal)
	if key == "" || m.taken[key] != "" {
		return false
	}
	if m.inUse == nil {
		m.inUse = map[string]time.Time{}
	}
	if m.taken == nil {
		m.taken = map[string]string{}
	}
	m.inUse[key] = time.Now()
	m.taken[key] = inUseHolder
	logger.Warn("Load balancer: Caddy couldn't bind " + key + ": rendering again without its routes")
	return true
}

// TakenPorts are the ports something else on the gateway holds, whose
// routes are left out of the render, as PortKeys.
func (m *Manager) TakenPorts() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.takenKeys()
}

func (m *Manager) takenKeys() map[string]bool {
	if len(m.taken) == 0 {
		return nil
	}
	keys := map[string]bool{}
	for k := range m.taken {
		keys[k] = true
	}
	return keys
}

// portStatuses lists every port enabled tcp and udp routes listen on.
// Called with m.mu held.
func (m *Manager) portStatuses(ctx context.Context, routes []lb.Route, running []byte) ([]PortStatus, string) {
	var keys []string
	private := map[string]bool{}
	for _, r := range routes {
		// Not a private service's: the agent's rules let clients in, not
		// the firewall
		if r.Enabled && (r.Kind == lb.KindTCP || r.Kind == lb.KindUDP) && !(r.Kind == lb.KindTCP && r.ListenPort == 443) && r.Options.Service == "" {
			keys = append(keys, lb.PortKey(r.Kind, r.ListenPort))
			private[lb.PortKey(r.Kind, r.ListenPort)] = r.Options.Private
		}
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	if len(keys) == 0 {
		return nil, ""
	}
	report := m.portsReport
	if m.firewall != nil {
		if r, err := m.firewall.Report(ctx); err == nil {
			report = r
		}
	}
	loaded, _ := lb.ConfigPorts(running)
	firewall := ""
	if report != nil {
		firewall = report.Firewall
	}
	var out []PortStatus
	for _, key := range keys {
		ps := PortStatus{Port: key, Routes: lb.RoutesOnPort(routes, key), Private: private[key]}
		switch {
		case m.taken[key] != "":
			ps.State, ps.HeldBy = PortTaken, m.taken[key]
			ps.Message = takenHint(key, ps.HeldBy)
		case !slices.Contains(loaded, key):
			ps.State = PortNotLoaded
		case firewall == wgnet.FirewallUnknown:
			ps.State = PortUnmanaged
			ps.Message = "the gateway's nftables ruleset isn't ufw's or firewalld's: open " + key + " in it"
			if ps.Private {
				ps.Message += ", from wg0 only"
			}
		case m.portsErr != "":
			ps.State, ps.Message = PortFailed, m.portsErr
		case report == nil:
			ps.State, ps.Message = PortFailed, "no answer from the gateway's agent"
		default:
			ps.State, ps.Message = PortFailed, report.Error
			for _, p := range report.Ports {
				if p.String() == key && p.Open {
					ps.State, ps.Message = PortOpen, ""
					if p.User {
						ps.Message = "already open in firewalld before Docktrine; left to you"
					}
				}
			}
			if ps.State == PortFailed && ps.Message == "" {
				ps.Message = "not open in the gateway's firewall yet"
			}
		}
		out = append(out, ps)
	}
	return out, firewall
}

// takenHint says what to do about a taken port.
func takenHint(key, by string) string {
	if strings.HasSuffix(key, "/53") && strings.Contains(by, "127.0.0.53") {
		return "systemd-resolved's stub listener holds it: set DNSStubListener=no in /etc/systemd/resolved.conf and restart systemd-resolved"
	}
	return "stop what listens on " + key + " on the gateway, or move the route to another port"
}

// portAlerts opens and resolves lb-port-taken (one per port) and
// lb-firewall (a loaded route's port that isn't open). Called with m.mu
// held.
func (m *Manager) portAlerts(ctx context.Context) error {
	routes, err := m.db.ListLBRoutes()
	if err != nil {
		return err
	}
	ports, _ := m.portStatuses(ctx, routes, m.runningConfig(ctx))
	var taken, failed []string
	for _, p := range ports {
		switch p.State {
		case PortTaken:
			taken = append(taken, p.Port)
			if err := m.db.OpenAlert(AlertPortTaken, p.Port, database.AlertWarning, fmt.Sprintf(
				"%s is held by something else on the gateway (bound on %s), so route %s isn't loaded (every other route is). To fix: %s",
				p.Port, p.HeldBy, strings.Join(p.Routes, ", "), p.Message)); err != nil {
				return err
			}
		case PortFailed:
			failed = append(failed, p.Port)
			if err := m.db.OpenAlert(AlertFirewall, p.Port, database.AlertCritical, fmt.Sprintf(
				"%s (route %s) isn't open in the gateway's firewall: %s", p.Port, strings.Join(p.Routes, ", "), p.Message)); err != nil {
				return err
			}
		}
	}
	if err := m.db.ResolveAlerts(AlertPortTaken, taken); err != nil {
		return err
	}
	return m.db.ResolveAlerts(AlertFirewall, failed)
}
