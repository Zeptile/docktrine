package deploy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
)

// Move is what the migration switch did with a hostname.
type Move struct {
	Hostname string `json:"hostname"`
	// lb or npm
	To string `json:"to"`
	// False when it was already there
	Changed bool `json:"changed"`
	// The route that serves it on the load balancer, or stopped serving it
	Route string `json:"route,omitempty"`
	// Other hostnames that moved with it: a custom or imported route moves
	// as a whole
	With []string `json:"with,omitempty"`
	// The load balancer runs the change; false while it's pending (the
	// instance is unreachable, paused, reverted or in safe mode)
	Loaded bool `json:"loaded"`
	// Something to know, such as a move the next deploy undoes
	Warning string `json:"warning,omitempty"`
	// Hostnames Caddy will request a certificate for
	Certificates []string `json:"certificates,omitempty"`
	// Nothing was changed: this is what would be
	DryRun bool `json:"dry_run"`
}

// MoveCause is the config version's cause for a move.
func MoveCause(hostname string) string { return "move:" + hostname }

// MoveHostname is the migration switch for one hostname, while NPM is
// behind the load balancer. To lb: the hostname gets a route (its
// environment's generated route, or its imported or custom route is
// enabled), Caddy gets a certificate, and the next connection goes to it.
// To npm: the route goes (or is disabled), and connections fall through to
// NPM again, which kept its proxy host. A route Caddy refuses puts
// everything back; an unreachable instance leaves the move pending.
//
// With dryRun, it checks everything and says what would change, changing
// nothing. Without network (the network.route permission), it doesn't turn
// on a custom or imported route to the WireGuard network: a *NetworkError.
func (d *Deployer) MoveHostname(ctx context.Context, hostname, to string, dryRun, network bool) (*Move, error) {
	host := strings.ToLower(strings.TrimSpace(hostname))
	if host == "" {
		return nil, errors.New("no hostname")
	}
	s, err := d.db.GetLBSettings()
	if err != nil {
		return nil, err
	}
	if !s.Active() || d.lb == nil {
		return nil, errors.New("the load balancer is off: put NPM behind it first (npm_http and npm_https)")
	}
	routes, err := d.db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	var current *lb.Route
	for i := range routes {
		if slices.Contains(routes[i].Hostnames, host) {
			current = &routes[i]
			break
		}
	}

	if to == lb.RouterNPM && current != nil && current.EnvironmentID != nil {
		if env, err := d.environmentByID(*current.EnvironmentID); err != nil {
			return nil, err
		} else if env != nil && env.Replicated() {
			return nil, fmt.Errorf("%s/%s runs several replicas, which NPM can't balance: scale it to 1, with no extra replicas on intermittent nodes, first", env.App, env.Name)
		}
	}

	m := &Move{Hostname: host, To: to, DryRun: dryRun}
	var undo func() error
	switch to {
	case lb.RouterLB:
		undo, err = d.moveToLB(ctx, m, current, network)
	case lb.RouterNPM:
		if !s.SideBySide() {
			return nil, fmt.Errorf("NPM isn't behind the load balancer, so %s would have nowhere to fall through to", host)
		}
		undo, err = d.moveToNPM(m, current, s)
	default:
		return nil, fmt.Errorf("move to lb or npm, not %q", to)
	}
	if err != nil || !m.Changed || dryRun {
		return m, err
	}

	loaded, err := d.lb.Apply(ctx, MoveCause(host))
	var refused *lb.AdminError
	switch {
	case errors.As(err, &refused):
		if uerr := undo(); uerr != nil {
			logger.Warn(fmt.Sprintf("Load balancer: putting back the routes for %s: %v", host, uerr))
		} else {
			d.lb.Push(MoveCause(host))
		}
		return nil, fmt.Errorf("the load balancer refused the change, so %s didn't move: %s", host, refused.Message)
	case err != nil:
		logger.Warn(fmt.Sprintf("Load balancer: moving %s to %s is pending: %v", host, to, err))
	}
	m.Loaded = loaded
	return m, nil
}

// moveToLB routes host on the load balancer and returns how to undo it.
func (d *Deployer) moveToLB(ctx context.Context, m *Move, current *lb.Route, network bool) (func() error, error) {
	if current != nil {
		m.Route = current.Name
		m.With = others(current.Hostnames, m.Hostname)
		if current.Enabled {
			return nil, nil
		}
		if current.EnvironmentID == nil && !network {
			if backend, err := d.RouteOnNetwork(ctx, *current); err != nil {
				return nil, err
			} else if backend != "" {
				return nil, &NetworkError{Address: backend}
			}
		}
		// Imported routes are made disabled: the switch enables them
		return d.setEnabled(m, *current, true)
	}

	envID, err := d.db.ProxyHostEnvironment(m.Hostname)
	if err != nil {
		return nil, err
	}
	if envID == 0 {
		return nil, fmt.Errorf("%s has no route and isn't a Docktrine app's hostname: import it from NPM first", m.Hostname)
	}
	env, err := d.environmentByID(envID)
	if err != nil {
		return nil, err
	}
	server, err := d.db.GetServerByName(env.Server)
	if err != nil {
		return nil, err
	}
	if server == nil || server.IngressHost == "" || server.IngressPort == 0 {
		return nil, fmt.Errorf("node %s has no ingress_host/ingress_port for the load balancer to forward to", env.Server)
	}
	hosts := []string{m.Hostname}
	existing, err := d.db.ListLBEnvironmentRoutes(env.ID)
	if err != nil {
		return nil, err
	}
	// NPM applies none of docktrine.yaml's http:, so its first hostname to
	// move brings them, as a deploy through the load balancer would
	options, firewall, err := d.currentHTTPOptions(env)
	if err != nil {
		return nil, err
	}
	for _, r := range existing {
		if r.Kind == lb.KindHTTP {
			hosts = append(hosts, r.Hostnames...)
			options, firewall = r.Options, r.Firewall
		}
	}
	route := lb.GeneratedRoute(env.App, env.Name, env.ID, hosts,
		net.JoinHostPort(server.IngressHost, strconv.Itoa(server.IngressPort)))
	route.Options, route.Firewall = options, firewall
	if err := d.denyList().CheckBackends(ctx, *route); err != nil {
		return nil, fmt.Errorf("node %s's ingress: %w", server.Name, err)
	}
	return d.replaceEnvironmentRoutes(m, env, append([]lb.Route{*route}, l4Routes(existing)...))
}

// currentHTTPOptions are the route options and firewall env's current
// deployment asks for in http:.
func (d *Deployer) currentHTTPOptions(env *database.Environment) (lb.Options, *lb.Firewall, error) {
	if env.CurrentDeploymentID == nil {
		return lb.Options{}, nil, nil
	}
	dep, err := d.db.GetDeployment(*env.CurrentDeploymentID)
	if err != nil || dep == nil || dep.Spec == nil {
		return lb.Options{}, nil, err
	}
	o, err := httpOptions(dep.Spec.HTTP)
	if err != nil || dep.Spec.HTTP == nil {
		return o, nil, err
	}
	f, err := dep.Spec.HTTP.Firewall.LB()
	return o, f, err
}

// moveToNPM takes host off the load balancer and returns how to undo it.
func (d *Deployer) moveToNPM(m *Move, current *lb.Route, s lb.Settings) (func() error, error) {
	if current == nil || !current.Enabled {
		return nil, nil
	}
	m.Route = current.Name
	switch current.Source {
	case lb.SourceSystem:
		return nil, fmt.Errorf("%s is Docktrine's own hostname: it stays on the load balancer", m.Hostname)
	case lb.SourceGenerated:
		if current.IsPrivateHTTP() {
			return nil, fmt.Errorf("%s is a private hostname (http: { private: true }): NPM would serve it to everyone", m.Hostname)
		}
		envID, err := d.db.ProxyHostEnvironment(m.Hostname)
		if err != nil {
			return nil, err
		}
		if envID == 0 {
			return nil, fmt.Errorf("NPM has no proxy host for %s (it was deployed through the load balancer), so it can't fall through to NPM", m.Hostname)
		}
		env, err := d.environmentByID(*current.EnvironmentID)
		if err != nil {
			return nil, err
		}
		existing, err := d.db.ListLBEnvironmentRoutes(env.ID)
		if err != nil {
			return nil, err
		}
		// Its tcp and udp routes stay
		routes := l4Routes(existing)
		if rest := others(current.Hostnames, m.Hostname); len(rest) > 0 {
			r := *current
			r.ID, r.Hostnames = 0, rest
			routes = append([]lb.Route{r}, routes...)
		}
		if s.Router == lb.RouterLB {
			m.Warning = "the router setting is lb: the next deploy of " + env.App + "/" + env.Name + " puts it back on the load balancer"
		}
		return d.replaceEnvironmentRoutes(m, env, routes)
	default:
		// A custom or imported route moves as a whole
		m.With = others(current.Hostnames, m.Hostname)
		return d.setEnabled(m, *current, false)
	}
}

func (d *Deployer) replaceEnvironmentRoutes(m *Move, env *database.Environment, routes []lb.Route) (func() error, error) {
	if m.To == lb.RouterLB && len(routes) > 0 && routes[0].Kind == lb.KindHTTP && routes[0].TLS == lb.TLSAuto {
		m.Certificates = []string{m.Hostname}
	}
	if m.DryRun {
		all, err := d.db.ListLBRoutes()
		if err != nil {
			return nil, err
		}
		others := slices.DeleteFunc(all, func(r lb.Route) bool {
			return r.EnvironmentID != nil && *r.EnvironmentID == env.ID
		})
		for _, r := range routes {
			if err := lb.Validate(&r); err != nil {
				return nil, fmt.Errorf("routes for %s/%s: %w", env.App, env.Name, err)
			}
			if err := lb.CheckConflicts(r, others); err != nil {
				return nil, fmt.Errorf("routes for %s/%s: %w", env.App, env.Name, err)
			}
		}
		m.Changed = true
		if m.Route == "" {
			m.Route = env.App + "/" + env.Name
		}
		return nil, nil
	}
	previous, err := d.db.ReplaceLBEnvironmentRoutes(env.ID, routes)
	if err != nil {
		return nil, fmt.Errorf("routes for %s/%s: %w", env.App, env.Name, err)
	}
	m.Changed = true
	if m.Route == "" {
		m.Route = env.App + "/" + env.Name
	}
	return func() error {
		_, err := d.db.ReplaceLBEnvironmentRoutes(env.ID, previous)
		return err
	}, nil
}

func (d *Deployer) setEnabled(m *Move, r lb.Route, enabled bool) (func() error, error) {
	r.Enabled = enabled
	if enabled && r.TLS == lb.TLSAuto {
		m.Certificates = r.Hostnames
	}
	if m.DryRun {
		m.Changed = true
		return nil, nil
	}
	if err := d.db.SaveLBRoute(&r); err != nil {
		return nil, fmt.Errorf("route %q: %w", r.Name, err)
	}
	m.Changed = true
	return func() error {
		r.Enabled = !enabled
		return d.db.SaveLBRoute(&r)
	}, nil
}

// EnvironmentByID is the environment with that ID.
func (d *Deployer) EnvironmentByID(id int64) (*database.Environment, error) {
	return d.environmentByID(id)
}

func (d *Deployer) environmentByID(id int64) (*database.Environment, error) {
	envs, err := d.db.ListEnvironments()
	if err != nil {
		return nil, err
	}
	for i := range envs {
		if envs[i].ID == id {
			return &envs[i], nil
		}
	}
	return nil, fmt.Errorf("environment %d doesn't exist", id)
}

// others are hosts without host.
func others(hosts []string, host string) []string {
	var out []string
	for _, h := range hosts {
		if h != host {
			out = append(out, h)
		}
	}
	return out
}

// l4Routes are the tcp and udp routes among routes.
func l4Routes(routes []lb.Route) []lb.Route {
	out := []lb.Route{}
	for _, r := range routes {
		if r.Kind != lb.KindHTTP {
			out = append(out, r)
		}
	}
	return out
}
