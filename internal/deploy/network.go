package deploy

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/errdefs"
)

// Routes over the WireGuard network: a node on it gets its private address
// as its ingress, and the load balancer reaches it there from the
// gateway's address (.1). Design: docs/roadmap/load-balancer.md, "Moving
// an existing node over" and "The deny list".

// networkIngress is where a node stands on the network, for its ingress.
type networkIngress struct {
	// The node's address and the gateway's
	address, gateway string
	// The node's ingress_host is its address
	onIt bool
}

// ingressOnNetwork returns the node's place on the network, nil when it
// isn't a member (or is leaving it).
func (d *Deployer) ingressOnNetwork(s *database.Server) (*networkIngress, error) {
	if s.ID == 0 {
		return nil, nil
	}
	member, err := d.db.GetNetworkMemberByServer(s.ID)
	if err != nil || member == nil || member.Status == wgnet.StatusLeaving {
		return nil, err
	}
	n, err := d.db.GetNetwork()
	if err != nil || n == nil {
		return nil, err
	}
	p, err := wgnet.ParseCIDR(n.CIDR)
	if err != nil {
		return nil, err
	}
	return &networkIngress{
		address: member.Address,
		gateway: wgnet.At(p, wgnet.GatewayOffset).String(),
		onIt:    s.IngressHost == member.Address,
	}, nil
}

func splitBinds(bind string) []string {
	var out []string
	for _, b := range strings.Split(bind, ",") {
		if b = strings.TrimSpace(b); b != "" && !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	return out
}

// IngressBinding is how a node's ingress is published.
type IngressBinding struct {
	// The port on the node; 0: there's no ingress
	Port int
	// The addresses it's published on; none: every address
	Binds []string
	// The gateways it takes X-Forwarded-* from (its trustedips flag)
	Trusted []string
}

// Bind is Binds as IngressOptions.Bind takes it.
func (b IngressBinding) Bind() string { return strings.Join(b.Binds, ",") }

// Everywhere reports whether it listens on every address.
func (b IngressBinding) Everywhere() bool {
	return len(b.Binds) == 0
}

// Trusts reports whether it takes forwarded headers from ip.
func (b IngressBinding) Trusts(ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	for _, t := range b.Trusted {
		if p, err := netip.ParsePrefix(t); err == nil && p.Contains(a) {
			return true
		}
		if t == ip {
			return true
		}
	}
	return false
}

// GetIngressBinding reads how the node's ingress container is published.
func (d *Deployer) GetIngressBinding(ctx context.Context, s *database.Server) (*IngressBinding, error) {
	cli, err := connect(s)
	if err != nil {
		return nil, err
	}
	defer cli.Close()
	c, err := cli.ContainerInspect(ctx, IngressContainer)
	if errdefs.IsNotFound(err) {
		return &IngressBinding{}, nil
	}
	if err != nil {
		return nil, err
	}
	b := ingressBinding(c)
	return &b, nil
}

func ingressBinding(c types.ContainerJSON) IngressBinding {
	b := IngressBinding{}
	if c.HostConfig != nil {
		for _, pb := range c.HostConfig.PortBindings["80/tcp"] {
			port, err := strconv.Atoi(pb.HostPort)
			if err != nil {
				continue
			}
			b.Port = port
			if pb.HostIP == "" || pb.HostIP == "0.0.0.0" || pb.HostIP == "::" {
				b.Binds = nil
				break
			}
			b.Binds = append(b.Binds, pb.HostIP)
		}
	}
	if c.Config != nil {
		for _, arg := range c.Config.Cmd {
			if v, ok := strings.CutPrefix(arg, "--entrypoints.web.forwardedheaders.trustedips="); ok {
				b.Trusted = strings.Split(v, ",")
			}
		}
	}
	return b
}

// StartIngress starts the node's ingress when it's there but failed to start: one
// bound to the node's private address fails to start at boot when Docker
// starts it before wg0 is up, and Docker doesn't try again. The same goes
// for apps with tcp and udp routes and for managed databases, whose node
// ports are on that address.
// It returns the names of what it started.
func (d *Deployer) StartIngress(ctx context.Context, s *database.Server) ([]string, error) {
	cli, err := connect(s)
	if err != nil {
		return nil, err
	}
	defer cli.Close()
	started := []string{}
	start := func(id string, failed func(string) bool) error {
		c, err := cli.ContainerInspect(ctx, id)
		if errdefs.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		// Only one whose start failed (State.Error, e.g. "cannot assign
		// requested address"): one stopped on purpose stays stopped
		if c.State == nil || c.State.Running || c.State.Restarting || c.State.Paused || !failed(c.State.Error) {
			return nil
		}
		if err := cli.ContainerStart(ctx, c.ID, container.StartOptions{}); err != nil {
			return err
		}
		started = append(started, strings.TrimPrefix(c.Name, "/"))
		return nil
	}
	if err := start(SocketContainer, func(e string) bool { return e != "" }); err != nil {
		return started, err
	}
	if err := start(IngressContainer, func(e string) bool { return e != "" }); err != nil {
		return started, err
	}
	stopped := []container.Summary{}
	for _, label := range []string{LabelApp, "docktrine.role=database"} {
		list, err := cli.ContainerList(ctx, container.ListOptions{All: true, Filters: filters.NewArgs(
			filters.Arg("label", label), filters.Arg("status", "exited"), filters.Arg("status", "created"))})
		if err != nil {
			return started, err
		}
		stopped = append(stopped, list...)
	}
	var failed []error
	for _, c := range stopped {
		if e, err := d.db.GetEnvironment(c.Labels[LabelApp], c.Labels[LabelEnv]); err != nil || refuseQuarantined(e) != nil {
			continue
		}
		if err := start(c.ID, unbound); err != nil {
			failed = append(failed, err)
		}
	}
	return started, errors.Join(failed...)
}

// unbound says whether a container's start failed because the address of
// its ports wasn't there yet.
func unbound(startError string) bool {
	return strings.Contains(startError, "cannot assign requested address")
}

// RerouteIngress points every generated route whose backend is from (a
// node's old ingress, host:port) at to, and loads them. It returns the
// number of routes it changed and an undo. A load balancer that refuses
// them gets them back as they were; one that's off or unreachable gets
// them from its reconcile loop.
func (d *Deployer) RerouteIngress(ctx context.Context, from, to, cause string) (int, func(), error) {
	routes, err := d.db.ListLBRoutes()
	if err != nil {
		return 0, nil, err
	}
	byEnv := map[int64][]lb.Route{}
	changed := 0
	for _, r := range routes {
		if r.Source != lb.SourceGenerated || r.EnvironmentID == nil || len(r.Backends) == 0 {
			continue
		}
		if !slices.ContainsFunc(r.Backends, func(b lb.Backend) bool { return b.Address == from }) {
			continue
		}
		if _, seen := byEnv[*r.EnvironmentID]; !seen {
			// The environment's other routes (tcp and udp) stay as they are
			for _, o := range routes {
				if o.ID != r.ID && o.Source == lb.SourceGenerated && o.EnvironmentID != nil && *o.EnvironmentID == *r.EnvironmentID &&
					!slices.ContainsFunc(o.Backends, func(b lb.Backend) bool { return b.Address == from }) {
					byEnv[*r.EnvironmentID] = append(byEnv[*r.EnvironmentID], o)
				}
			}
		}
		next := r
		next.Backends = slices.Clone(r.Backends)
		for i := range next.Backends {
			if next.Backends[i].Address == from {
				next.Backends[i].Address = to
			}
		}
		byEnv[*r.EnvironmentID] = append(byEnv[*r.EnvironmentID], next)
		changed++
	}
	if len(byEnv) == 0 {
		return 0, func() {}, nil
	}
	deny := d.denyList()
	for _, rs := range byEnv {
		for _, r := range rs {
			if err := deny.CheckBackends(ctx, r); err != nil {
				return 0, nil, err
			}
		}
	}
	previous := map[int64][]lb.Route{}
	restore := func() {
		for env, prev := range previous {
			if _, err := d.db.ReplaceLBEnvironmentRoutes(env, prev); err != nil {
				logger.Warn(fmt.Sprintf("Load balancer: restoring environment %d's routes: %v", env, err))
			}
		}
	}
	for env, rs := range byEnv {
		prev, err := d.db.ReplaceLBEnvironmentRoutes(env, rs)
		if err != nil {
			restore()
			return 0, nil, err
		}
		previous[env] = prev
	}
	undo := func() {
		restore()
		if d.lb != nil {
			d.lb.Push(cause)
		}
	}
	if d.lb == nil {
		return changed, undo, nil
	}
	actx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	_, err = d.lb.Apply(actx, cause)
	var refused *lb.AdminError
	if errors.As(err, &refused) {
		undo()
		return 0, nil, fmt.Errorf("the load balancer refused the routes to %s: %s", to, refused.Message)
	}
	if err != nil {
		logger.Warn(fmt.Sprintf("Load balancer: routes to %s pending: %v", to, err))
	}
	return changed, undo, nil
}

// denyList is the deny list for routes: the gateway's SSH port, Docker's
// ports and Docktrine's own port, and with the WireGuard network on,
// Docktrine's address there, the gateway's, and each node's SSH port at
// its address.
func (d *Deployer) denyList() lb.DenyList {
	deny := lb.DenyList{DocktrinePort: DocktrineHostPort()}
	n, err := d.db.GetNetwork()
	if err != nil {
		logger.Warn("Load balancer: the deny list's network: " + err.Error())
		return deny
	}
	if n == nil {
		return deny
	}
	p, err := wgnet.ParseCIDR(n.CIDR)
	if err != nil {
		return deny
	}
	deny.Network = p
	deny.NetworkDocktrine = wgnet.At(p, wgnet.DocktrineOffset)
	deny.GatewayHosts = append(deny.GatewayHosts, wgnet.At(p, wgnet.GatewayOffset).String())
	members, err := d.db.ListNetworkMembers()
	if err != nil {
		logger.Warn("Load balancer: the deny list's network: " + err.Error())
		return deny
	}
	servers, err := d.db.GetServers()
	if err != nil {
		logger.Warn("Load balancer: the deny list's network: " + err.Error())
		return deny
	}
	deny.NetworkSSH = map[netip.Addr]int{}
	for _, m := range members {
		if m.Kind != wgnet.KindNode || m.ServerID == nil {
			continue
		}
		a, err := netip.ParseAddr(m.Address)
		if err != nil {
			continue
		}
		port := 22
		for _, s := range servers {
			if s.ID == *m.ServerID {
				if _, p, ok := sshHostPort(s.Host); ok {
					port = p
				}
			}
		}
		deny.NetworkSSH[a] = port
	}
	return deny
}

// checkPrivate checks a private route against the WireGuard network as
// it is now (lb.CheckPrivate).
func (d *Deployer) checkPrivate(r lb.Route) error {
	if !r.Options.Private {
		return nil
	}
	n, err := d.db.GetNetwork()
	if err != nil {
		return err
	}
	cidr := ""
	if n != nil && n.Enabled {
		cidr = n.CIDR
	}
	return lb.CheckPrivate(r, cidr)
}

// NetworkError refuses to send visitors to a machine on the WireGuard
// network without the network.route permission: those aren't public.
type NetworkError struct{ Address string }

func (e *NetworkError) Error() string {
	return e.Address + " is on the WireGuard network: routing to it needs the network.route permission"
}

// AddressesOnNetwork is RouteOnNetwork for addresses outside a route.
func (d *Deployer) AddressesOnNetwork(ctx context.Context, addresses ...string) (string, error) {
	var r lb.Route
	for _, a := range addresses {
		if a != "" {
			r.Backends = append(r.Backends, lb.Backend{Address: a})
		}
	}
	return d.RouteOnNetwork(ctx, r)
}

// RouteOnNetwork reports the first of the route's backends that's on the
// WireGuard network ("" for none), which needs network.route on top of
// routes.manage.
func (d *Deployer) RouteOnNetwork(ctx context.Context, r lb.Route) (string, error) {
	deny := d.denyList()
	deny.Resolve = lb.SystemResolver
	backend, err := deny.OnNetwork(ctx, r)
	if err != nil {
		// A name that doesn't resolve reaches nothing yet; like the rest of
		// the deny list, this is a guard, not a boundary
		return "", nil
	}
	return backend, nil
}

// sshHostPort reads the address and port of an ssh:// host (22 when it
// gives none).
func sshHostPort(host string) (string, int, bool) {
	u, err := url.Parse(host)
	if err != nil || u.Scheme != "ssh" || u.Hostname() == "" {
		return "", 0, false
	}
	port := 22
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil {
			return "", 0, false
		}
		port = n
	}
	return u.Hostname(), port, true
}
