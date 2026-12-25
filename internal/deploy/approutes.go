package deploy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// A deploy's tcp and udp routes (docktrine.yaml's routes:): each a
// generated route on the gateway to a port Docktrine publishes on the
// node's WireGuard address, so it's reachable only through the tunnel.
// See docs/manifest.md, "TCP and UDP routes".

// appPort is a container port published for a route.
type appPort struct {
	// Compose apps: the service; "" for image apps
	Service  string
	Target   int
	Protocol string
	// Where it's published on the node
	Address  string
	NodePort int
	// The gateway's port, for the log
	ListenPort int
	// For a private service (private:), not a route
	Private bool
}

// Mapping is the port as docker publishes it.
func (p appPort) Mapping() string {
	m := fmt.Sprintf("%s:%d:%d", p.Address, p.NodePort, p.Target)
	if p.Protocol == "udp" {
		m += "/udp"
	}
	return m
}

// appRoutes is what a deploy's routes: became.
type appRoutes struct {
	routes []lb.Route
	ports  []appPort
}

// NodePortRange is where node ports for routes come from:
// DOCKTRINE_ROUTE_NODE_PORTS, 40000-40999 by default.
func NodePortRange() (int, int) {
	lo, hi := 40000, 40999
	if v := strings.TrimSpace(os.Getenv("DOCKTRINE_ROUTE_NODE_PORTS")); v != "" {
		a, b, _ := strings.Cut(v, "-")
		x, errA := strconv.Atoi(strings.TrimSpace(a))
		y, errB := strconv.Atoi(strings.TrimSpace(b))
		if errA == nil && errB == nil && x >= 1024 && x <= y && y <= 65535 {
			lo, hi = x, y
		}
	}
	return lo, hi
}

// isLocalNode says whether Docktrine reaches the node's Docker over a
// local socket: the gateway's own machine, where the load balancer (on the
// host network) reaches published ports on 127.0.0.1.
func isLocalNode(s *database.Server) bool {
	return strings.HasPrefix(s.Host, "unix://")
}

// planAppRoutes turns spec's routes into generated routes, checked as a
// custom route would be, plus refusals of their own: ports apps may take
// (app_ports), the node on the WireGuard network, and ports another
// environment or route holds. Node ports are kept from the environment's
// routes, so redeploys publish the same ones.
func (d *Deployer) planAppRoutes(ctx context.Context, env *database.Environment, spec *manifest.Spec, server *database.Server) (*appRoutes, error) {
	plan := &appRoutes{}
	// Its address and gateway ports, kept or given out (ports it no longer
	// lists are let go); nil when it has none
	service, err := d.planPrivateService(env, spec)
	if err != nil {
		return nil, err
	}
	if len(spec.Routes) == 0 && service == nil {
		return plan, nil
	}
	settings, err := d.db.GetLBSettings()
	if err != nil {
		return nil, err
	}
	if d.lb == nil || !settings.Active() {
		if len(spec.Routes) == 0 {
			return nil, fmt.Errorf("private: private services need Docktrine's load balancer, which isn't on")
		}
		return nil, fmt.Errorf("routes: tcp and udp routes need Docktrine's load balancer, which isn't on")
	}
	var refused []string
	for _, r := range spec.Routes {
		if !settings.AppPortAllowed(r.Port) {
			refused = append(refused, fmt.Sprintf("%d/%s", r.Port, r.Proto()))
		}
	}
	if len(refused) > 0 {
		allowed := settings.AppPorts
		if allowed == "" {
			allowed = "none yet"
		}
		return nil, fmt.Errorf("routes: apps may not take %s on the gateway (app ports: %s); ask an admin to allow it with `docktrine routes app-ports`",
			strings.Join(refused, ", "), allowed)
	}

	address := "127.0.0.1"
	if !isLocalNode(server) {
		member, err := d.db.GetNetworkMemberByServer(server.ID)
		if err != nil {
			return nil, err
		}
		if member == nil {
			if len(spec.Routes) == 0 {
				return nil, fmt.Errorf("private: node %s isn't on the WireGuard network, so the gateway can't reach the service there: move it over with `docktrine network join %s`",
					server.Name, server.Name)
			}
			return nil, fmt.Errorf("routes: node %s isn't on the WireGuard network, so the gateway can't reach its ports privately: move it over with `docktrine network join %s`, or use publish: on the node instead",
				server.Name, server.Name)
		}
		address = member.Address
	}

	all, err := d.db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	// Node ports on this address other environments' routes hold, and the
	// ones this environment had
	taken, mine := map[int]bool{}, map[string]int{}
	for _, r := range all {
		if (r.Source != lb.SourceGenerated && r.Source != lb.SourceDatabase) || (r.Kind != lb.KindTCP && r.Kind != lb.KindUDP) || len(r.Backends) == 0 {
			continue
		}
		// A replicated environment's route has a backend on each node
		for _, b := range r.Backends {
			host, port, err := net.SplitHostPort(b.Address)
			n, _ := strconv.Atoi(port)
			if err != nil || host != address || n == 0 {
				continue
			}
			if r.EnvironmentID != nil && *r.EnvironmentID == env.ID {
				mine[r.Name] = n
			} else {
				taken[n] = true
			}
		}
	}
	for _, n := range mine {
		taken[n] = true
	}
	lo, hi := NodePortRange()
	next := func() (int, error) {
		for p := lo; p <= hi; p++ {
			if !taken[p] {
				taken[p] = true
				return p, nil
			}
		}
		return 0, fmt.Errorf("routes: node %s has no free port left in %d-%d for routes (DOCKTRINE_ROUTE_NODE_PORTS)", server.Name, lo, hi)
	}

	exposed := ""
	if spec.Expose != nil {
		exposed = spec.Expose.Service
	}
	for _, rs := range spec.Routes {
		kind := rs.Proto()
		nodePort, ok := mine[lb.GeneratedL4Name(env.App, env.Name, kind, rs.Port)]
		if !ok {
			if nodePort, err = next(); err != nil {
				return nil, err
			}
		}
		opts, err := routeOptions(rs.Options)
		if err != nil {
			return nil, fmt.Errorf("routes: port %d/%s: %w", rs.Port, kind, err)
		}
		route := lb.GeneratedL4Route(env.App, env.Name, env.ID, kind, rs.Port,
			net.JoinHostPort(address, strconv.Itoa(nodePort)), rs.TLS, rs.Hostnames, opts)
		plan.routes = append(plan.routes, route)

		p := appPort{Target: rs.Target, Protocol: kind, Address: address, NodePort: nodePort, ListenPort: rs.Port}
		if p.Target == 0 {
			p.Target = spec.Port
		}
		if spec.Image == "" {
			p.Service = rs.Service
			if p.Service == "" {
				p.Service = exposed
			}
		}
		plan.ports = append(plan.ports, p)
	}
	if service != nil {
		for _, ps := range spec.Private {
			kind := ps.Proto()
			name := lb.GeneratedServiceName(env.App, env.Name, kind, ps.Port)
			nodePort, ok := mine[name]
			if !ok {
				if nodePort, err = next(); err != nil {
					return nil, err
				}
			}
			gatewayPort := service.GatewayPort(ps.Port, kind)
			if gatewayPort == 0 {
				return nil, fmt.Errorf("private: port %d/%s has no port on the gateway", ps.Port, kind)
			}
			plan.routes = append(plan.routes, lb.GeneratedServiceRoute(env.App, env.Name, env.ID, kind, ps.Port,
				net.JoinHostPort(service.Address, strconv.Itoa(ps.Port)), gatewayPort,
				net.JoinHostPort(address, strconv.Itoa(nodePort))))
			p := appPort{Target: ps.ContainerPort(), Protocol: kind, Address: address, NodePort: nodePort, ListenPort: gatewayPort, Private: true}
			if spec.Image == "" {
				p.Service = ps.Service
				if p.Service == "" {
					p.Service = exposed
				}
			}
			plan.ports = append(plan.ports, p)
		}
	}

	if err := d.checkAppRoutes(ctx, env, plan.routes, all, settings); err != nil {
		return nil, err
	}
	return plan, nil
}

// planPrivateService gives an environment with private: its address, once,
// and a port on the gateway to each of its ports, keeping those it had.
// One that no longer has any keeps its address (consumers have it in their
// host entries) and gives its ports up. nil: it has no private services.
func (d *Deployer) planPrivateService(env *database.Environment, spec *manifest.Spec) (*database.PrivateService, error) {
	if len(spec.Private) > 0 {
		n, err := d.db.GetNetwork()
		if err != nil {
			return nil, err
		}
		if n == nil || !n.Enabled {
			return nil, fmt.Errorf("private: private services are on the WireGuard network, which is off: turn it on first (docktrine network enable)")
		}
	}
	s, err := d.db.SetPrivateService(env.ID, spec.Private)
	if err != nil {
		return nil, fmt.Errorf("private: %w", err)
	}
	if s == nil || len(s.Ports) == 0 {
		return nil, nil
	}
	return s, nil
}

// routeOptions are docktrine.yaml's route options as the load balancer
// takes them.
func routeOptions(o manifest.RouteOptions) (lb.Options, error) {
	out := lb.Options{
		StartTLS:      o.StartTLS,
		ALPN:          o.ALPN,
		AllowIPs:      o.Allow,
		DenyIPs:       o.Deny,
		ProxyProtocol: o.ProxyProtocol,
		Private:       o.Private,
	}
	if o.IdleTimeout != "" {
		d, err := time.ParseDuration(o.IdleTimeout)
		if err != nil {
			return out, fmt.Errorf("idle_timeout: %w", err)
		}
		out.IdleTimeout = lb.Duration(d)
	}
	return out, nil
}

// checkAppRoutes checks routes as SaveRoute checks a custom one, before
// anything is written, so a refusal fails the deploy before any container
// starts and names whoever holds the port.
func (d *Deployer) checkAppRoutes(ctx context.Context, env *database.Environment, routes, all []lb.Route, settings lb.Settings) error {
	certs, err := d.db.ListLBCertificates(nil)
	if err != nil {
		return err
	}
	others := slices.DeleteFunc(slices.Clone(all), func(r lb.Route) bool {
		return r.Source == lb.SourceGenerated && r.EnvironmentID != nil && *r.EnvironmentID == env.ID
	})
	reserved := d.reservedPorts()
	deny := d.denyList()
	for i := range routes {
		r := &routes[i]
		where := fmt.Sprintf("routes: port %d/%s", r.ListenPort, r.Kind)
		if err := lb.Validate(r); err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		if err := reserved.CheckListenPort(*r, settings); err != nil {
			return fmt.Errorf("routes: %w", err)
		}
		if err := d.checkPrivate(*r); err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		if err := lb.ValidateTLS(*r, certs, settings); err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		if err := deny.CheckBackends(ctx, *r); err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		if err := lb.CheckConflicts(*r, others); err != nil {
			var c *lb.ConflictError
			if errors.As(err, &c) && c.Hostname == fmt.Sprintf("port %d/%s", r.ListenPort, r.Kind) {
				return fmt.Errorf("routes: %s", d.describeConflict(err))
			}
			return fmt.Errorf("%s: %s", where, d.describeConflict(err))
		}
	}
	return nil
}

// describeConflict names the app and environment that hold what a
// conflict is about, instead of the environment's ID.
func (d *Deployer) describeConflict(err error) string {
	var c *lb.ConflictError
	if !errors.As(err, &c) {
		return err.Error()
	}
	owner := c.Other.Source + " route"
	if c.Other.Source == lb.SourceGenerated && c.Other.EnvironmentID != nil {
		owner = "another environment's route"
		if e, err := d.environmentByID(*c.Other.EnvironmentID); err == nil && e != nil {
			owner = e.App + "/" + e.Name + "'s route"
		}
	} else if c.Other.Source == lb.SourceCustom {
		owner = "the custom route"
	}
	return fmt.Sprintf("%s: %s (%s %q)", c.Hostname, c.Reason, owner, c.Other.Name)
}

// publishWarnings are the log lines for container ports a deploy both
// publishes on the node and routes through the gateway.
func publishWarnings(spec *manifest.Spec, server string, ports []appPort) []string {
	mappings, err := manifest.ParsePublish(spec.Publish)
	if err != nil {
		return nil
	}
	exposed := ""
	if spec.Expose != nil {
		exposed = spec.Expose.Service
	}
	var out []string
	for _, p := range ports {
		if p.Service != "" && p.Service != exposed {
			continue
		}
		for _, m := range mappings {
			if m.Container == p.Target && m.Protocol == p.Protocol {
				addr := m.Address
				if addr == "" {
					addr = "0.0.0.0"
				}
				out = append(out, fmt.Sprintf("%d is still published on %s at %s:%d; drop it from publish: once clients use the gateway's port %d",
					p.Target, server, addr, m.Host, p.ListenPort))
			}
		}
	}
	return out
}

// replicaOptions add what a replicated environment's HTTP route needs:
// the module's checks of each replica through its node's Traefik (its
// healthcheck path, with the first hostname as Host), and http:'s policy
// keys. A one-replica environment's route gets none of them, so it
// renders as before.
func replicaOptions(o *lb.Options, spec *manifest.Spec) error {
	h := &lb.Health{Path: spec.Healthcheck}
	if len(spec.Hostnames) > 0 {
		h.Host = strings.ToLower(spec.Hostnames[0])
	}
	if mh := spec.Health; mh != nil {
		for _, f := range []struct {
			v   string
			out *lb.Duration
		}{{mh.Interval, &h.Interval}, {mh.Timeout, &h.Timeout}} {
			if f.v == "" {
				continue
			}
			d, err := time.ParseDuration(f.v)
			if err != nil {
				return fmt.Errorf("health: %w", err)
			}
			*f.out = lb.Duration(d)
		}
		h.Fall, h.Rise, h.Status = mh.Fall, mh.Rise, mh.Status
	}
	o.Health = h
	if hh := spec.HTTP; hh != nil {
		o.Balance, o.MaxRequests = hh.Balance, hh.MaxRequests
		if hh.Sticky != "off" {
			o.Sticky = hh.Sticky
		}
		if r := hh.Retries; r != nil {
			o.Retries = &lb.Retries{Methods: r.Methods}
			if r.Duration != "" {
				d, err := time.ParseDuration(r.Duration)
				if err != nil {
					return fmt.Errorf("http.retries.duration: %w", err)
				}
				o.Retries.Duration = lb.Duration(d)
			}
		}
	}
	return nil
}

// httpOptions are docktrine.yaml's http: as the load balancer takes them.
func httpOptions(h *manifest.HTTPOptions) (lb.Options, error) {
	var o lb.Options
	if h == nil {
		return o, nil
	}
	if h.MaxBody != "" {
		n, err := manifest.ParseSize(h.MaxBody)
		if err != nil {
			return o, fmt.Errorf("http.max_body: %w", err)
		}
		o.MaxBodySize = n
	}
	o.ResponseHeaders = h.Headers
	o.AllowIPs, o.DenyIPs = h.Allow, h.Deny
	o.Private = h.Private
	limits, err := h.LBRateLimits()
	if err != nil {
		return o, err
	}
	o.RateLimits = limits
	return o, nil
}

// NodeFirewall pushes a node's agent config (wgnet/hub.Manager), whose
// firewall lets the gateway in to the node ports of the tcp and udp routes
// to the node.
type NodeFirewall interface {
	ApplyNodeAccess(ctx context.Context, s *database.Server) error
}

// SetNodeFirewall gives deploys the WireGuard hub, to open routes' node
// ports on nodes.
func (d *Deployer) SetNodeFirewall(f NodeFirewall) { d.nodeFirewall = f }

// nodePorts are the node ports of the tcp and udp routes in routes, by
// node address (loopback left out: the gateway's own machine has no
// tunnel firewall).
func nodePorts(routes []lb.Route) map[string][]string {
	out := map[string][]string{}
	for _, r := range routes {
		if r.Kind == lb.KindHTTP {
			continue
		}
		for _, b := range r.Backends {
			host, port, err := net.SplitHostPort(b.Address)
			if err != nil || host == "127.0.0.1" {
				continue
			}
			out[host] = append(out[host], port+"/"+r.Kind)
		}
	}
	for _, ports := range out {
		slices.Sort(ports)
	}
	return out
}

// changedNodePorts are the node addresses whose route ports differ
// between before and after, sorted.
func changedNodePorts(before, after []lb.Route) []string {
	a, b := nodePorts(before), nodePorts(after)
	changed := []string{}
	for host, ports := range a {
		if !slices.Equal(ports, b[host]) {
			changed = append(changed, host)
		}
	}
	for host := range b {
		if _, ok := a[host]; !ok {
			changed = append(changed, host)
		}
	}
	slices.Sort(changed)
	return changed
}

// pushNodeAccess pushes the agent config of the nodes at addresses. A
// node no longer on the network is skipped: its tunnel is gone anyway.
func (d *Deployer) pushNodeAccess(ctx context.Context, addresses []string) error {
	if d.nodeFirewall == nil {
		return fmt.Errorf("the WireGuard network isn't running here")
	}
	members, err := d.db.ListNetworkMembers()
	if err != nil {
		return err
	}
	servers, err := d.db.GetServers()
	if err != nil {
		return err
	}
	lost, err := d.db.LostServers()
	if err != nil {
		return err
	}
	for _, addr := range addresses {
		for _, m := range members {
			if m.Address != addr || m.ServerID == nil {
				continue
			}
			// Asleep or lost: its agent gets the config with the replica
			// that's deployed there once it's back
			if m.Status == wgnet.StatusAsleep || lost[*m.ServerID] {
				continue
			}
			for i := range servers {
				if servers[i].ID == *m.ServerID {
					if err := d.nodeFirewall.ApplyNodeAccess(ctx, &servers[i]); err != nil {
						return fmt.Errorf("%s: %w", servers[i].Name, err)
					}
				}
			}
		}
	}
	return nil
}
