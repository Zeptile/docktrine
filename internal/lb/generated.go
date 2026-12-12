package lb

import (
	"slices"
	"strings"
)

// GeneratedRoute is the route a deploy writes for an environment: its
// hostnames, sent to the node's ingress (Traefik), which picks the
// container by Host header. Empty hostnames give nil: the environment has
// no route.
func GeneratedRoute(app, env string, environmentID int64, hostnames []string, ingress string) *Route {
	hosts := lowerSorted(hostnames)
	if len(hosts) == 0 {
		return nil
	}
	id := environmentID
	return &Route{
		Name:          app + "/" + env,
		Kind:          KindHTTP,
		Hostnames:     hosts,
		Backends:      []Backend{{Address: ingress}},
		TLS:           TLSAuto,
		Source:        SourceGenerated,
		EnvironmentID: &id,
		Enabled:       true,
	}
}

// SystemRoutes are Docktrine's own routes: its UI and API at the host of
// DOCKTRINE_URL, and the registry when it has a host of its own. backend
// is where the load balancer reaches Docktrine on the gateway.
func SystemRoutes(docktrineHost, registryHost, backend string) []Route {
	route := func(name, host string) Route {
		return Route{
			Name:      name,
			Kind:      KindHTTP,
			Hostnames: []string{strings.ToLower(host)},
			Backends:  []Backend{{Address: backend}},
			TLS:       TLSAuto,
			Source:    SourceSystem,
			Enabled:   true,
		}
	}
	routes := []Route{}
	if docktrineHost != "" {
		routes = append(routes, route("docktrine", docktrineHost))
	}
	if registryHost != "" && !strings.EqualFold(registryHost, docktrineHost) {
		routes = append(routes, route("docktrine-registry", registryHost))
	}
	return routes
}

// AddedHostnames are the hostnames of next that prev doesn't have.
func AddedHostnames(prev []Route, next *Route) []string {
	if next == nil {
		return nil
	}
	added := []string{}
	for _, h := range next.Hostnames {
		if !slices.ContainsFunc(prev, func(r Route) bool { return slices.Contains(r.Hostnames, h) }) {
			added = append(added, h)
		}
	}
	return added
}

func lowerSorted(hostnames []string) []string {
	hosts := []string{}
	for _, h := range hostnames {
		h = strings.ToLower(strings.TrimSpace(h))
		if h != "" && !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	slices.Sort(hosts)
	return hosts
}

// DescribeRoutes is "a.example.com, b.example.com" for a log line.
func DescribeRoutes(routes []Route) string {
	hosts := []string{}
	for _, r := range routes {
		hosts = append(hosts, r.Hostnames...)
	}
	if len(hosts) == 0 {
		return "no hostnames"
	}
	return strings.Join(hosts, ", ")
}
