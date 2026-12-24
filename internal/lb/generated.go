package lb

import (
	"fmt"
	"slices"
	"strings"
	"time"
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

// GeneratedL4Name is the name of an environment's tcp or udp route on
// port.
func GeneratedL4Name(app, env, kind string, port int) string {
	return fmt.Sprintf("%s-%s-%s-%d", app, env, kind, port)
}

// GeneratedL4Route is a tcp or udp route an environment's deploy writes
// from docktrine.yaml's routes:, to backend (the node's address and the
// port the container is published at there).
func GeneratedL4Route(app, env string, environmentID int64, kind string, port int, backend, tls string, hostnames []string, options Options) Route {
	id := environmentID
	if tls == "" {
		tls = TLSNone
	}
	return Route{
		Name:          GeneratedL4Name(app, env, kind, port),
		Kind:          kind,
		ListenPort:    port,
		Hostnames:     lowerSorted(hostnames),
		Backends:      []Backend{{Address: backend}},
		TLS:           tls,
		Options:       options,
		Source:        SourceGenerated,
		EnvironmentID: &id,
		Enabled:       true,
	}
}

// GeneratedServiceName is the name of the route of an environment's
// private service on port (its port on the network, not the gateway's).
func GeneratedServiceName(app, env, kind string, port int) string {
	return fmt.Sprintf("%s-%s-private-%s-%d", app, env, kind, port)
}

// GeneratedServiceRoute is the route of a private service: the gateway's
// port for it (gatewayPort), to backend (the node's address and the port
// the container is published at there). service is its address and port
// on the network.
func GeneratedServiceRoute(app, env string, environmentID int64, kind string, port int, service string, gatewayPort int, backend string) Route {
	id := environmentID
	return Route{
		Name:          GeneratedServiceName(app, env, kind, port),
		Kind:          kind,
		ListenPort:    gatewayPort,
		Backends:      []Backend{{Address: backend}},
		TLS:           TLSNone,
		Options:       Options{Service: service},
		Source:        SourceGenerated,
		EnvironmentID: &id,
		Enabled:       true,
	}
}

// DatabaseRoute is the route of a managed database's name (shop-db.internal)
// to its primary. It has one backend, which only Docktrine changes: a
// health check must never move writes to another instance.
func DatabaseRoute(name string, databaseID int64, service string, gatewayPort int, backend string) Route {
	id := databaseID
	return Route{
		Name:              name,
		Kind:              KindTCP,
		ListenPort:        gatewayPort,
		Backends:          []Backend{{Address: backend}},
		TLS:               TLSNone,
		Options:           Options{Service: service},
		Source:            SourceDatabase,
		ManagedDatabaseID: &id,
		Enabled:           true,
	}
}

// ReplicasRoute is the route of a managed database's second name
// (shop-db-ro.internal), which is only to read: to its replicas, and to the
// primary while none of them answers. Without any it leads to the primary.
func ReplicasRoute(name string, databaseID int64, service string, gatewayPort int, primary string, replicas []string) Route {
	r := DatabaseRoute(name, databaseID, service, gatewayPort, primary)
	if len(replicas) == 0 {
		return r
	}
	r.Backends = []Backend{}
	for _, a := range replicas {
		r.Backends = append(r.Backends, Backend{Address: a})
	}
	r.Backends = append(r.Backends, Backend{Address: primary, Backup: true})
	// A lost node doesn't close its connections
	r.Options.Health = &Health{Interval: Duration(5 * time.Second), Timeout: Duration(3 * time.Second)}
	r.Options.CloseIfUnhealthy = true
	return r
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

// DescribeRoutes is "a.example.com, b.example.com, tcp/5432" for a log
// line.
func DescribeRoutes(routes []Route) string {
	hosts := []string{}
	for _, r := range routes {
		if r.Options.Service != "" {
			hosts = append(hosts, fmt.Sprintf("private %s/%s (gateway port %d)", r.Options.Service, r.Kind, r.ListenPort))
			continue
		}
		if r.Kind == KindTCP || r.Kind == KindUDP {
			hosts = append(hosts, PortKey(r.Kind, r.ListenPort))
			continue
		}
		hosts = append(hosts, r.Hostnames...)
	}
	if len(hosts) == 0 {
		return "no hostnames"
	}
	return strings.Join(hosts, ", ")
}
