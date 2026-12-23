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
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/manifest"
)

// Router puts an environment's hostnames on the gateway: Nginx Proxy
// Manager, or Docktrine's load balancer once the router setting is lb.
type Router interface {
	// Routes starts routing a deploy's hostnames, before its new
	// containers take traffic. An error fails the deploy with nothing
	// changed.
	Routes(ctx context.Context, r routing) (RouteChange, error)
	// Remove stops routing an environment's hostnames, for a destroy.
	Remove(ctx context.Context, env *database.Environment) error
}

// RouteChange is what Routes started, finished by how the deploy ends.
type RouteChange interface {
	// Commit runs once the deploy succeeded, and returns a warning for the
	// deployment, or "".
	Commit() string
	// Rollback runs when the deploy failed after Routes.
	Rollback()
}

// routing is one deploy, as a router sees it.
type routing struct {
	env          *database.Environment
	spec         *manifest.Spec
	server       *database.Server
	deploymentID int64
	log          *deployLog
	// The deploy's tcp and udp routes (planAppRoutes)
	l4 []lb.Route
	// A replicated deploy: every replica's node, by ordinal (server is
	// the first). nil for one replica.
	servers []*database.Server
	// A deploy of docktrine.yaml: load balancing changed since the last one
	// goes back to what spec says. Otherwise it's kept (rollback, scale,
	// replacing a replica).
	file bool
}

// LoadBalancer is the gateway's load balancer (gateway.Manager), as
// deploys use it.
type LoadBalancer interface {
	// Apply loads the routes now and reports whether they're live; a
	// refusal wraps *lb.AdminError
	Apply(ctx context.Context, cause string) (bool, error)
	// Push asks for a load without waiting
	Push(cause string)
	// When the routes were last read for a config that runs
	SyncedAt() time.Time
	// Whether the gateway's image is too old for backup backends
	NoBackups(ctx context.Context) bool
	// Whether it's too old for the firewall
	NoWAF(ctx context.Context) bool
	// The gateway's image is known to be too old for rate limits
	NoRateLimits(ctx context.Context) bool
}

// SetLoadBalancer gives deploys the load balancer to route through when
// the router setting is lb.
func (d *Deployer) SetLoadBalancer(l LoadBalancer) { d.lb = l }

// router is where deploys route hostnames now.
func (d *Deployer) router() (Router, error) {
	s, err := d.db.GetLBSettings()
	if err != nil {
		return nil, err
	}
	if s.Router == lb.RouterLB {
		if d.lb == nil {
			return nil, fmt.Errorf("the router setting is lb, but the load balancer isn't running")
		}
		return &lbRouter{d: d}, nil
	}
	return &npmRouter{d: d}, nil
}

// RoutesHostnames says whether deploys have a gateway to put hostnames on:
// the load balancer, or a configured NPM.
func (d *Deployer) RoutesHostnames() bool {
	if d.cfg.NPM != nil {
		return true
	}
	s, err := d.db.GetLBSettings()
	return err == nil && s.Router == lb.RouterLB
}

// removeRoutes stops routing an environment's hostnames wherever they are,
// NPM or the load balancer, whatever the router setting says now.
func (d *Deployer) removeRoutes(ctx context.Context, env *database.Environment) error {
	if err := (&npmRouter{d: d}).Remove(ctx, env); err != nil {
		return err
	}
	return (&lbRouter{d: d}).Remove(ctx, env)
}

// RoutesPending reports whether an environment has routes on the load
// balancer that aren't loaded yet: it was paused or unreachable when they
// were written.
func (d *Deployer) RoutesPending(env *database.Environment) (bool, error) {
	if d.lb == nil {
		return false, nil
	}
	routes, err := d.db.ListLBEnvironmentRoutes(env.ID)
	if err != nil || len(routes) == 0 {
		return false, err
	}
	synced := d.lb.SyncedAt()
	for _, r := range routes {
		if r.UpdatedAt.After(synced) {
			return true, nil
		}
	}
	return false, nil
}

// LBHostnames are the hostnames an environment's load balancer routes
// serve.
func (d *Deployer) LBHostnames(env *database.Environment) ([]string, error) {
	routes, err := d.db.ListLBEnvironmentRoutes(env.ID)
	if err != nil {
		return nil, err
	}
	hosts := []string{}
	for _, r := range routes {
		if r.Kind == lb.KindHTTP {
			hosts = append(hosts, r.Hostnames...)
		}
	}
	return hosts, nil
}

// npmRouter is today's gateway: proxy hosts in Nginx Proxy Manager, made
// once the deploy succeeded. Its failures are warnings.
type npmRouter struct{ d *Deployer }

type npmChange struct {
	d *Deployer
	r routing
	// The hostnames already moved to the load balancer
	lb RouteChange
}

func (n *npmRouter) Routes(ctx context.Context, r routing) (RouteChange, error) {
	c := &npmChange{d: n.d, r: r}
	// Hostnames moved to the load balancer one at a time stay there:
	// their route follows the deploy (a new node, a hostname dropped),
	// and NPM keeps its proxy hosts too, so moving back is instant
	moved, err := n.moved(r.env)
	if err != nil {
		return nil, err
	}
	if err := privateOnNPM(r.spec, moved); err != nil {
		return nil, err
	}
	// tcp and udp routes only exist on the load balancer, side by side too
	l4, err := n.d.hasL4Routes(r.env)
	if err != nil {
		return nil, err
	}
	if len(moved) > 0 || len(r.l4) > 0 || l4 {
		only := append([]string{}, moved...)
		if c.lb, err = (&lbRouter{d: n.d, only: only}).Routes(ctx, r); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// privateOnNPM refuses private hostnames that would go through NPM: it
// can't tell devices from the internet, so they'd be public.
func privateOnNPM(spec *manifest.Spec, moved []string) error {
	if spec == nil || spec.HTTP == nil || !spec.HTTP.Private {
		return nil
	}
	var behind []string
	for _, h := range spec.Hostnames {
		if !slices.Contains(moved, strings.ToLower(strings.TrimSpace(h))) {
			behind = append(behind, h)
		}
	}
	if len(behind) == 0 {
		return nil
	}
	return fmt.Errorf("http.private: %s still behind NPM, which would serve it to everyone: "+
		"move them to the load balancer first (docktrine routes move <hostname> lb)", strings.Join(behind, ", "))
}

// hasL4Routes says whether an environment has tcp or udp routes.
func (d *Deployer) hasL4Routes(env *database.Environment) (bool, error) {
	if d.lb == nil {
		return false, nil
	}
	routes, err := d.db.ListLBEnvironmentRoutes(env.ID)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(routes, func(r lb.Route) bool { return r.Kind != lb.KindHTTP }), nil
}

// moved are the environment's hostnames on the load balancer while it
// runs side by side with NPM.
func (n *npmRouter) moved(env *database.Environment) ([]string, error) {
	if n.d.lb == nil {
		return nil, nil
	}
	s, err := n.d.db.GetLBSettings()
	if err != nil || !s.Active() {
		return nil, err
	}
	return n.d.LBHostnames(env)
}

func (c *npmChange) Commit() string {
	var warnings []string
	if c.lb != nil {
		if w := c.lb.Commit(); w != "" {
			warnings = append(warnings, w)
		}
	}
	if err := c.d.syncProxyHosts(c.r.env, c.r.spec, c.r.server, c.r.log); err != nil {
		warnings = append(warnings, "deployed, but hostnames were not configured: "+err.Error())
	}
	return strings.Join(warnings, "; ")
}

func (c *npmChange) Rollback() {
	if c.lb != nil {
		c.lb.Rollback()
	}
}

func (n *npmRouter) Remove(_ context.Context, env *database.Environment) error {
	return n.d.removeProxyHosts(env)
}

// lbRouter writes generated routes and loads them before the deploy's
// containers change, so a route the load balancer refuses fails the deploy
// while the old containers still serve. An unreachable instance doesn't:
// the routes stay pending and the reconcile loop loads them later.
type lbRouter struct {
	d *Deployer
	// When set, only these of the deploy's hostnames: the ones moved to
	// the load balancer while deploys still go to NPM
	only []string
}

type lbChange struct {
	d        *Deployer
	env      *database.Environment
	previous []lb.Route
	cause    string
	warning  string
	// Node addresses whose firewall was pushed for tcp and udp routes
	nodes []string
}

func (l *lbRouter) Routes(ctx context.Context, r routing) (RouteChange, error) {
	var routes []lb.Route
	if !r.file {
		r.spec = l.d.balancedSpec(r.spec)
	}
	hosts := r.spec.Hostnames
	if l.only != nil {
		hosts = slices.DeleteFunc(slices.Clone(hosts), func(h string) bool {
			return !slices.Contains(l.only, strings.ToLower(strings.TrimSpace(h)))
		})
	}
	if len(hosts) > 0 {
		nodes := r.servers
		if nodes == nil {
			nodes = []*database.Server{r.server}
		}
		var backends []lb.Backend
		for _, s := range nodes {
			if s.IngressHost == "" || s.IngressPort == 0 {
				return nil, fmt.Errorf("node %s has no ingress_host/ingress_port for the load balancer to forward to", s.Name)
			}
			backends = append(backends, lb.Backend{Address: net.JoinHostPort(s.IngressHost, strconv.Itoa(s.IngressPort))})
		}
		route := lb.GeneratedRoute(r.env.App, r.env.Name, r.env.ID, hosts, backends[0].Address)
		route.Backends = backends
		opts, err := httpOptions(r.spec.HTTP)
		if err != nil {
			return nil, err
		}
		if r.servers != nil && r.spec.ReplicaKeys().Replicated() {
			if err := replicaOptions(&opts, r.spec); err != nil {
				return nil, err
			}
		}
		route.Options = opts
		if r.spec.HTTP != nil {
			if route.Firewall, err = r.spec.HTTP.Firewall.LB(); err != nil {
				return nil, err
			}
		}
		if err := l.d.denyList().CheckBackends(ctx, *route); err != nil {
			return nil, fmt.Errorf("the nodes' ingress: %w", err)
		}
		if err := l.d.checkPrivate(*route); err != nil {
			return nil, fmt.Errorf("http.private: %w", err)
		}
		routes = []lb.Route{*route}
	}

	existing, err := l.d.db.ListLBEnvironmentRoutes(r.env.ID)
	if err != nil {
		return nil, err
	}
	if len(routes) == 0 && len(r.l4) == 0 && len(existing) == 0 {
		return &lbChange{}, nil
	}
	var added []string
	if len(routes) > 0 {
		added = lb.AddedHostnames(existing, &routes[0])
		l.d.logFirewallChange(ctx, r.log, existing, &routes[0])
		l.d.logRateLimitChange(ctx, r.log, existing, &routes[0])
	}
	routes = append(routes, r.l4...)
	nodes := changedNodePorts(existing, routes)

	previous, err := l.d.db.ReplaceLBEnvironmentRoutes(r.env.ID, routes)
	if err != nil {
		return nil, fmt.Errorf("routes for %s: %w", lb.DescribeRoutes(routes), err)
	}
	c := &lbChange{d: l.d, env: r.env, previous: previous, cause: "deploy:" + strconv.FormatInt(r.deploymentID, 10), nodes: nodes}
	r.log.Printf("Routing %s through the load balancer", lb.DescribeRoutes(routes))

	loaded, err := l.d.lb.Apply(ctx, c.cause)
	var refused *lb.AdminError
	switch {
	case errors.As(err, &refused):
		c.Rollback()
		return nil, fmt.Errorf("the load balancer refused the routes for %s, so nothing changed: %s",
			lb.DescribeRoutes(routes), refused.Message)
	case err != nil:
		r.log.Printf("Routes pending: the load balancer couldn't be reached (%v); they load when it's back", err)
		c.pending(added)
	case !loaded:
		r.log.Printf("Routes pending: the load balancer is paused, reverted or in safe mode, or still refuses an earlier config (see docktrine lb status)")
		c.pending(added)
	default:
		r.log.Printf("Routes loaded")
	}
	// The nodes' firewalls let the gateway in to the routes' node ports
	if len(nodes) > 0 {
		r.log.Printf("Letting the gateway in to the routes' ports on %s", strings.Join(nodes, ", "))
		if err := l.d.pushNodeAccess(ctx, nodes); err != nil {
			c.Rollback()
			return nil, fmt.Errorf("the node's firewall: %w", err)
		}
	}
	return c, nil
}

// pending warns about hostnames the deploy adds: unlike changed routes,
// which still serve the old way, they aren't reachable at all until the
// routes load.
func (c *lbChange) pending(added []string) {
	if len(added) > 0 {
		c.warning = "deployed, but routes are pending, so " + strings.Join(added, ", ") + " isn't reachable yet"
	}
}

func (c *lbChange) Commit() string { return c.warning }

func (c *lbChange) Rollback() {
	if c.d == nil {
		return
	}
	if _, err := c.d.db.ReplaceLBEnvironmentRoutes(c.env.ID, c.previous); err != nil {
		logger.Warn(fmt.Sprintf("Load balancer: restoring the routes of %s/%s: %v", c.env.App, c.env.Name, err))
		return
	}
	c.d.lb.Push(c.cause)
	if len(c.nodes) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := c.d.pushNodeAccess(ctx, c.nodes); err != nil {
			logger.Warn(fmt.Sprintf("WireGuard: restoring the firewall of %s: %v", strings.Join(c.nodes, ", "), err))
		}
	}
}

func (l *lbRouter) Remove(ctx context.Context, env *database.Environment) error {
	existing, err := l.d.db.ListLBEnvironmentRoutes(env.ID)
	if err != nil || len(existing) == 0 {
		return err
	}
	if _, err := l.d.db.ReplaceLBEnvironmentRoutes(env.ID, nil); err != nil {
		return err
	}
	if l.d.lb != nil {
		// Waits, so nothing routes to the containers once they're gone; an
		// unreachable instance gets it from the reconcile loop
		if _, err := l.d.lb.Apply(ctx, "destroy:"+env.App+"/"+env.Name); err != nil {
			logger.Warn(fmt.Sprintf("Load balancer: removing the routes of %s/%s: %v", env.App, env.Name, err))
		}
	}
	if nodes := changedNodePorts(existing, nil); len(nodes) > 0 {
		if err := l.d.pushNodeAccess(ctx, nodes); err != nil {
			logger.Warn(fmt.Sprintf("WireGuard: closing the routes' ports of %s/%s on %s: %v", env.App, env.Name, strings.Join(nodes, ", "), err))
		}
	}
	return nil
}

// DocktrineHostPort is the port Docktrine listens on on the gateway: the
// one in DOCKTRINE_LISTEN (the installer's "127.0.0.1:3000"), else PORT,
// else 3000.
func DocktrineHostPort() int {
	_, port := DocktrineListen()
	return port
}

// DocktrineListen is where the gateway's load balancer reaches Docktrine:
// DOCKTRINE_LISTEN's address (loopback when it listens on every address),
// else 127.0.0.1 and PORT.
func DocktrineListen() (string, int) {
	port := 3000
	if p, err := strconv.Atoi(os.Getenv("PORT")); err == nil && p > 0 {
		port = p
	}
	listen := strings.TrimSpace(os.Getenv("DOCKTRINE_LISTEN"))
	if listen == "" {
		return "127.0.0.1", port
	}
	host, p, err := net.SplitHostPort(listen)
	if err != nil {
		// A bare port, as compose takes it
		host, p = "", listen
	}
	if n, err := strconv.Atoi(p); err == nil && n > 0 {
		port = n
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return host, port
}
