package deploy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/npm"
)

// What the import does with one of NPM's proxy hosts.
const (
	// A Docktrine app's hostnames: moved through its environment's
	// generated route, nothing to import
	ImportApp = "app"
	// Becomes an imported route, disabled until it's moved
	ImportNew = "import"
	// Already has a route on the load balancer
	ImportExists = "exists"
	// Can't be translated: stays on NPM until someone moves it by hand
	ImportFlagged = "flagged"
	// Disabled in NPM
	ImportSkipped = "skipped"
)

// ImportHost is one of NPM's proxy hosts, and what the import makes of it.
type ImportHost struct {
	NPMID     int64    `json:"npm_id"`
	Hostnames []string `json:"hostnames"`
	// scheme://host:port
	Forward string `json:"forward"`
	Status  string `json:"status"`
	// For an app's hostnames
	App string `json:"app,omitempty"`
	Env string `json:"env,omitempty"`
	// The route that has (or will have) these hostnames
	Route   string `json:"route,omitempty"`
	RouteID int64  `json:"route_id,omitempty"`
	// Why it can't be imported
	Flags []string `json:"flags,omitempty"`
	// What's different once it's on the load balancer
	Notes []string `json:"notes,omitempty"`
	// Hostnames the load balancer serves now; the rest fall through to NPM
	OnLB []string `json:"on_lb"`

	envID int64
}

// ImportPlan is the preview, or what the import did.
type ImportPlan struct {
	Hosts []ImportHost `json:"hosts"`
	// Routes created (or that would be, with dry_run)
	Created int  `json:"created"`
	DryRun  bool `json:"dry_run"`
	// Hostnames left out because they forward to the WireGuard network and
	// the caller lacks network.route
	NeedNetwork []string `json:"need_network_route,omitempty"`
}

// ImportFromNPM reads NPM's proxy hosts and creates a disabled imported
// route for each one that isn't a Docktrine app's and can be translated.
// Nothing moves: the migration switch enables them one by one. With
// dryRun, it's the preview. Without network (the network.route permission),
// hosts that forward to the WireGuard network are flagged, not imported.
func (d *Deployer) ImportFromNPM(ctx context.Context, dryRun, network bool) (*ImportPlan, error) {
	if d.cfg.NPM == nil {
		return nil, errors.New("NPM isn't configured (DOCKTRINE_NPM_URL)")
	}
	hosts, err := d.cfg.NPM.ListProxyHosts()
	if err != nil {
		return nil, fmt.Errorf("reading NPM's proxy hosts: %w", err)
	}
	routes, err := d.db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	envs, err := d.db.ListEnvironments()
	if err != nil {
		return nil, err
	}
	plan := &ImportPlan{Hosts: []ImportHost{}, DryRun: dryRun}
	for _, h := range hosts {
		ih, route := d.planImport(ctx, h, routes)
		if route != nil && !network {
			if backend, err := d.RouteOnNetwork(ctx, *route); err != nil {
				return nil, err
			} else if backend != "" {
				ih.Status, ih.Route, route = ImportFlagged, "", nil
				ih.Flags = append(ih.Flags, (&NetworkError{Address: backend}).Error())
				plan.NeedNetwork = append(plan.NeedNetwork, ih.Hostnames...)
			}
		}
		for _, e := range envs {
			if ih.envID != 0 && e.ID == ih.envID {
				ih.App, ih.Env = e.App, e.Name
			}
		}
		if route != nil {
			plan.Created++
			if !dryRun {
				if err := d.db.SaveLBRoute(route); err != nil {
					ih.Status, ih.Flags = ImportFlagged, append(ih.Flags, err.Error())
					plan.Created--
				} else {
					ih.RouteID = route.ID
					routes = append(routes, *route)
				}
			}
		}
		ih.OnLB = onLB(ih.Hostnames, routes)
		plan.Hosts = append(plan.Hosts, ih)
	}
	return plan, nil
}

// planImport decides what one proxy host becomes, and returns the route to
// create, if any.
func (d *Deployer) planImport(ctx context.Context, h npm.ProxyHost, routes []lb.Route) (ImportHost, *lb.Route) {
	ih := ImportHost{NPMID: h.ID, Status: ImportNew,
		Forward: fmt.Sprintf("%s://%s", h.ForwardScheme, net.JoinHostPort(h.ForwardHost, strconv.Itoa(h.ForwardPort)))}
	for _, n := range h.DomainNames {
		ih.Hostnames = append(ih.Hostnames, strings.ToLower(strings.TrimSpace(n)))
	}
	if !h.Enabled {
		ih.Status = ImportSkipped
		ih.Notes = append(ih.Notes, "disabled in NPM")
		return ih, nil
	}

	// A Docktrine app's hostnames move with its generated route
	var appEnv int64
	var notApp []string
	for _, n := range ih.Hostnames {
		id, err := d.db.ProxyHostEnvironment(n)
		if err != nil || id == 0 {
			notApp = append(notApp, n)
			continue
		}
		appEnv = id
	}
	if appEnv != 0 {
		if len(notApp) > 0 {
			ih.Status = ImportFlagged
			ih.Flags = append(ih.Flags, "some hostnames belong to a Docktrine app and others don't ("+strings.Join(notApp, ", ")+"): split it in NPM first")
			return ih, nil
		}
		ih.Status, ih.envID = ImportApp, appEnv
		return ih, nil
	}

	for _, n := range ih.Hostnames {
		for _, r := range routes {
			if slices.Contains(r.Hostnames, n) {
				ih.Status, ih.Route, ih.RouteID = ImportExists, r.Name, r.ID
				return ih, nil
			}
		}
	}

	// What can't be translated stays on NPM
	if strings.TrimSpace(h.AdvancedConfig) != "" {
		ih.Flags = append(ih.Flags, "it has advanced nginx configuration")
	}
	if len(h.Locations) > 0 {
		ih.Flags = append(ih.Flags, "it has custom locations")
	}
	if h.AccessListID != 0 {
		ih.Flags = append(ih.Flags, "it has an access list, whose passwords NPM doesn't give out: add a route by hand with basic auth or allowed addresses")
	}
	if h.ForwardScheme == "https" {
		ih.Flags = append(ih.Flags, "it forwards over HTTPS, which the load balancer doesn't do yet")
	}
	if dockerOnlyName(h.ForwardHost) {
		ih.Flags = append(ih.Flags, fmt.Sprintf("it forwards to %s, a name only Docker resolves: the load balancer runs on the host's network and would answer 502. Give the container a port on the host (127.0.0.1:<port>) and add the route by hand", h.ForwardHost))
	}

	r := &lb.Route{
		Name: ih.Hostnames[0], Kind: lb.KindHTTP, Hostnames: ih.Hostnames,
		Backends: []lb.Backend{{Address: net.JoinHostPort(h.ForwardHost, strconv.Itoa(h.ForwardPort))}},
		TLS:      lb.TLSAuto, Source: lb.SourceImported, Enabled: false,
	}
	off := false
	if !h.HasCertificate() {
		r.TLS = lb.TLSNone
		ih.Notes = append(ih.Notes, "HTTP only, as on NPM")
	} else {
		ih.Notes = append(ih.Notes, "Caddy gets a new certificate when it moves")
		if !h.SSLForced {
			ih.Notes = append(ih.Notes, "HTTP will redirect to HTTPS")
		}
		if !h.HSTSEnabled {
			r.Options.HSTS = &off
		}
	}
	if !h.Websockets {
		r.Options.WebSockets = &off
	}
	if h.CachingEnabled {
		ih.Notes = append(ih.Notes, "NPM's caching isn't carried over")
	}
	if h.BlockExploits {
		ih.Notes = append(ih.Notes, "NPM's \"block common exploits\" isn't carried over")
	}
	if err := lb.Validate(r); err != nil {
		ih.Flags = append(ih.Flags, err.Error())
	} else if err := d.denyList().CheckBackends(ctx, *r); err != nil {
		ih.Flags = append(ih.Flags, err.Error())
	} else if err := lb.CheckConflicts(*r, routes); err != nil {
		ih.Flags = append(ih.Flags, err.Error())
	}
	if len(ih.Flags) > 0 {
		ih.Status = ImportFlagged
		return ih, nil
	}
	ih.Route = r.Name
	return ih, r
}

// onLB are the hostnames an enabled route serves.
func onLB(hostnames []string, routes []lb.Route) []string {
	out := []string{}
	for _, n := range hostnames {
		for _, r := range routes {
			if r.Enabled && slices.Contains(r.Hostnames, n) {
				out = append(out, n)
				break
			}
		}
	}
	return out
}

// dockerOnlyName reports whether a forward host is a name the gateway's host
// can't resolve, though NPM in a container can: a container or service name
// (no dot), or Docker's host.docker.internal.
func dockerOnlyName(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if host == "" || host == "localhost" {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	return !strings.Contains(host, ".") || host == "host.docker.internal" || host == "gateway.docker.internal"
}
