package lb

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// l4Rendered is what tcp and udp routes add to a config.
type l4Rendered struct {
	// The layer4 app's servers, by name (tcp-5432, udp-27015)
	servers obj
	// Routes for the HTTPS server's layer4 listener wrapper: tcp routes on
	// 443, chosen by SNI before Caddy's own TLS
	on443 []any
	// Uploaded certificates terminating routes use, to load
	load []int64
	// Names Caddy must get certificates for (tls auto), since no HTTP
	// route makes it manage them
	automate []string
	// Wildcards among them, got by DNS-01
	dnsSubjects []string
}

// l4Entry is one layer4 route: a tcp or udp route, or for an SNI route
// with both exact and wildcard hostnames, one of the two halves.
type l4Entry struct {
	route *Route
	// SNI names to match; none for a route alone on its port
	hosts    []string
	wildcard bool
}

// ServerName is the layer4 server a tcp or udp route goes in.
func ServerName(kind string, port int) string { return kind + "-" + strconv.Itoa(port) }

// privateServer ends the name of a layer4 server whose routes are private,
// so the ports of a rendered config say which only open on the WireGuard
// network (ConfigPrivatePorts), whatever config Caddy runs.
const privateServer = "-private"

// serviceServer ends the name of a private service's layer4 server: its
// port is left out of ConfigPorts, since the gateway's agent lets clients
// in by its own rules (ConfigServicePorts).
const serviceServer = "-service"

// PortKey names a gateway port the way the firewall and status do:
// "tcp/5432".
func PortKey(kind string, port int) string { return kind + "/" + strconv.Itoa(port) }

// ConfigPorts lists the ports a rendered config's layer4 servers listen
// on, as PortKeys, sorted: the ports the gateway's firewall opens for it.
// TCP 443 isn't among them (it's the HTTPS server's, open since install).
func ConfigPorts(config []byte) ([]string, error) {
	var c struct {
		Apps struct {
			Layer4 struct {
				Servers map[string]struct {
					Listen []string `json:"listen"`
				} `json:"servers"`
			} `json:"layer4"`
		} `json:"apps"`
	}
	if len(config) == 0 {
		return nil, nil
	}
	if err := json.Unmarshal(config, &c); err != nil {
		return nil, err
	}
	var ports []string
	for name, srv := range c.Apps.Layer4.Servers {
		if strings.HasSuffix(name, serviceServer) {
			continue
		}
		for _, l := range srv.Listen {
			network, addr, ok := strings.Cut(l, "/")
			if !ok {
				continue
			}
			_, port, err := net.SplitHostPort(addr)
			if err != nil {
				continue
			}
			n, err := strconv.Atoi(port)
			if err != nil {
				continue
			}
			kind := strings.TrimRight(network, "46")
			if kind == KindTCP || kind == KindUDP {
				ports = append(ports, PortKey(kind, n))
			}
		}
	}
	slices.Sort(ports)
	return slices.Compact(ports), nil
}

// ConfigPrivatePorts lists the PortKeys of ConfigPorts that only private
// routes listen on: the gateway's firewall opens them on the WireGuard
// network alone.
func ConfigPrivatePorts(config []byte) ([]string, error) {
	return serversBySuffix(config, privateServer)
}

// ConfigServicePorts lists the PortKeys private services listen on, which
// ConfigPorts leaves out: the gateway's agent keeps its rules for them
// while a config Caddy runs, or is about to, listens there.
func ConfigServicePorts(config []byte) ([]string, error) {
	return serversBySuffix(config, serviceServer)
}

// serversBySuffix lists the PortKeys of the layer4 servers whose names end
// with suffix.
func serversBySuffix(config []byte, suffix string) ([]string, error) {
	var c struct {
		Apps struct {
			Layer4 struct {
				Servers map[string]json.RawMessage `json:"servers"`
			} `json:"layer4"`
		} `json:"apps"`
	}
	if len(config) == 0 {
		return nil, nil
	}
	if err := json.Unmarshal(config, &c); err != nil {
		return nil, err
	}
	var ports []string
	for name := range c.Apps.Layer4.Servers {
		base, ok := strings.CutSuffix(name, suffix)
		if !ok {
			continue
		}
		kind, port, ok := strings.Cut(base, "-")
		n, err := strconv.Atoi(port)
		if ok && err == nil && (kind == KindTCP || kind == KindUDP) {
			ports = append(ports, PortKey(kind, n))
		}
	}
	slices.Sort(ports)
	return slices.Compact(ports), nil
}

// RoutesOnPort are the names of the enabled routes that listen on key.
func RoutesOnPort(routes []Route, key string) []string {
	var names []string
	for _, r := range routes {
		if r.Enabled && (r.Kind == KindTCP || r.Kind == KindUDP) && PortKey(r.Kind, r.ListenPort) == key {
			names = append(names, r.Name)
		}
	}
	return names
}

// addressInUse reads the port out of Caddy refusing a config because a
// listener couldn't bind: "listen tcp :5432: bind: address already in
// use", as a PortKey.
var addressInUse = regexp.MustCompile(`listen (tcp|udp)[46]? [^ ]*:(\d+): bind: address already in use`)

// PortInUse is the port a refusal says something else holds, "" when it
// says nothing of the kind.
func PortInUse(refusal string) string {
	m := addressInUse.FindStringSubmatch(refusal)
	if m == nil {
		return ""
	}
	n, _ := strconv.Atoi(m[2])
	return PortKey(m[1], n)
}

// renderL4 renders the enabled tcp and udp routes: one layer4 server per
// port and protocol, except tcp on 443, which goes in front of the HTTPS
// server. Inside a server, SNI routes go exact names first, then
// wildcards, then by priority; there's no catch-all, so a connection no
// route matches is closed.
func renderL4(routes []Route, certs []Certificate, s Settings) (*l4Rendered, error) {
	groups := map[string][]*Route{}
	var names []string
	for i := range routes {
		r := &routes[i]
		if !r.Enabled || (r.Kind != KindTCP && r.Kind != KindUDP) {
			continue
		}
		if s.TakenPorts[PortKey(r.Kind, r.ListenPort)] && !(r.Kind == KindTCP && r.ListenPort == 443) {
			// Something else holds it: Caddy would refuse the whole config
			continue
		}
		name := ServerName(r.Kind, r.ListenPort)
		if r.Options.Service != "" {
			if s.Network == "" {
				// The network is off: nothing redirects to it
				continue
			}
			name += serviceServer
		} else if r.Options.Private {
			if s.Network == "" {
				// The network is off: nothing could reach it
				continue
			}
			name += privateServer
		}
		if groups[name] == nil {
			names = append(names, name)
		}
		groups[name] = append(groups[name], r)
	}
	out := &l4Rendered{servers: obj{}}
	slices.Sort(names)
	for _, name := range names {
		group := groups[name]
		first := group[0]
		// A route alone on its port takes every connection, SNI or not
		// (clients by IP send none), except on 443, where the rest goes
		// on to Caddy's HTTP routes
		alone := len(group) == 1 && first.ListenPort != 443
		var entries []l4Entry
		for _, r := range group {
			if !r.UsesSNI() || (alone && r.Terminates()) {
				entries = append(entries, l4Entry{route: r})
				continue
			}
			var exact, wild []string
			for _, h := range r.Hostnames {
				if IsWildcard(h) {
					wild = append(wild, h)
				} else {
					exact = append(exact, h)
				}
			}
			if len(exact) > 0 {
				entries = append(entries, l4Entry{route: r, hosts: exact})
			}
			if len(wild) > 0 {
				entries = append(entries, l4Entry{route: r, hosts: wild, wildcard: true})
			}
		}
		slices.SortStableFunc(entries, func(a, b l4Entry) int {
			if c := boolFirst(!a.wildcard, !b.wildcard); c != 0 {
				return c
			}
			if c := cmp.Compare(b.route.Priority, a.route.Priority); c != 0 {
				return c
			}
			return cmp.Compare(a.route.ID, b.route.ID)
		})

		var l4routes []any
		for _, e := range entries {
			rs, err := renderL4Entry(e, alone, certs, s, out)
			if err != nil {
				return nil, fmt.Errorf("route %q: %w", e.route.Name, err)
			}
			l4routes = append(l4routes, rs...)
		}
		if first.Kind == KindTCP && first.ListenPort == 443 {
			out.on443 = l4routes
			continue
		}
		server := obj{
			"listen": []string{first.Kind + "/:" + strconv.Itoa(first.ListenPort)},
			"routes": l4routes,
		}
		if first.Kind == KindUDP {
			idle := time.Duration(first.Options.IdleTimeout)
			if idle == 0 {
				idle = DefaultUDPIdleTimeout
			}
			server["idle_timeout"] = duration(idle)
		}
		out.servers[name] = server
	}
	return out, nil
}

// renderL4Entry makes the layer4 routes of one entry: one, or two for
// Postgres (its SSLRequest, and PostgreSQL 17's direct TLS).
func renderL4Entry(e l4Entry, alone bool, certs []Certificate, s Settings, out *l4Rendered) ([]any, error) {
	r := e.route
	o := r.Options
	match := obj{}
	if len(o.AllowIPs) > 0 {
		match["remote_ip"] = obj{"ranges": o.AllowIPs}
	}
	if o.Private {
		// The firewall already keeps everyone else out; this holds even
		// where it doesn't (an agent too old to know private ports)
		if len(o.AllowIPs) == 0 {
			match["remote_ip"] = obj{"ranges": []string{s.Network}}
		}
		if r.Kind == KindTCP {
			// Connections to the gateway's address on the network. A udp
			// listener's local address is its own, so it can't be matched.
			gateway, err := privateAddress(s.Network)
			if err != nil {
				return nil, err
			}
			match["local_ip"] = obj{"ranges": []string{gateway}}
		}
	}
	if len(o.DenyIPs) > 0 {
		match["not"] = []any{obj{"remote_ip": obj{"ranges": o.DenyIPs}}}
	}
	withMatch := func(extra obj, handle []any) obj {
		m := obj{}
		for k, v := range match {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		route := obj{"handle": handle}
		if len(m) > 0 {
			route["match"] = []any{m}
		}
		return route
	}

	proxy := renderL4Proxy(r, s.Tiers)
	switch {
	case r.Kind == KindUDP || r.TLS == TLSNone:
		return []any{withMatch(nil, []any{proxy})}, nil
	case r.TLS == TLSPassthrough:
		return []any{withMatch(obj{"tls": obj{"sni": e.hosts}}, []any{proxy})}, nil
	}

	// Termination
	policy := obj{}
	if id := CertificateID(r.TLS); id != 0 {
		if findCert(certs, id) == nil {
			return nil, fmt.Errorf("certificate %d doesn't exist", id)
		}
		policy["certificate_selection"] = obj{"any_tag": []string{certTag(id)}}
		if !slices.Contains(out.load, id) {
			out.load = append(out.load, id)
		}
	} else {
		for _, h := range r.Hostnames {
			if coveredByDefault(h, certs, s) {
				continue
			}
			if !slices.Contains(out.automate, h) {
				out.automate = append(out.automate, h)
			}
			if IsWildcard(h) && s.DNSProvider != "" && !slices.Contains(out.dnsSubjects, h) {
				out.dnsSubjects = append(out.dnsSubjects, h)
			}
		}
	}
	alpn := o.ALPN
	if len(alpn) == 0 && o.StartTLS == StartTLSPostgres {
		alpn = []string{"postgresql"}
	}
	if len(alpn) > 0 {
		policy["alpn"] = alpn
	}
	if alone {
		// Clients by IP send no SNI: give them the route's certificate
		policy["default_sni"] = defaultSNI(r.Hostnames)
	}
	tlsHandler := obj{"handler": "tls", "connection_policies": []any{policy}}

	tlsMatch := obj{"tls": obj{}}
	if len(e.hosts) > 0 {
		tlsMatch = obj{"tls": obj{"sni": e.hosts}}
	}
	terminate := withMatch(tlsMatch, []any{tlsHandler, proxy})
	if o.StartTLS == StartTLSPostgres {
		return []any{
			withMatch(obj{"postgres": obj{}}, []any{obj{"handler": "postgres_tls"}, tlsHandler, proxy}),
			terminate,
		}, nil
	}
	return []any{terminate}, nil
}

// defaultSNI is the name a client without SNI is served as: the first
// exact hostname, else the first wildcard.
func defaultSNI(hosts []string) string {
	for _, h := range hosts {
		if !IsWildcard(h) {
			return h
		}
	}
	return hosts[0]
}

// tiers: the gateway's image has Docktrine's policies (see l4Balancing).
func renderL4Proxy(r *Route, tiers bool) obj {
	var upstreams []any
	weighted := false
	for _, b := range r.Backends {
		dial := b.Address
		if r.Kind == KindUDP {
			dial = "udp/" + dial
		}
		u := obj{"dial": []string{dial}}
		// caddy-l4 has the weight on the upstream, not the policy
		if b.Weight > 1 {
			u["weight"] = b.Weight
			weighted = true
		}
		upstreams = append(upstreams, u)
	}
	proxy := obj{"handler": "proxy", "upstreams": upstreams}
	if r.Balancing() {
		l4Balancing(proxy, r, weighted, tiers)
	} else if len(upstreams) > 1 {
		policy := "round_robin"
		if weighted {
			policy = "weighted_round_robin"
		}
		proxy["load_balancing"] = obj{"selection": obj{"policy": policy}}
	}
	if p := r.Options.ProxyProtocol; p != "" {
		proxy["proxy_protocol"] = p
	}
	return proxy
}

// privateAddress is the gateway's address on the WireGuard network, as a
// /32: what private tcp routes are reached at.
func privateAddress(network string) (string, error) {
	p, err := wgnet.ParseCIDR(network)
	if err != nil {
		return "", err
	}
	a, err := wgnet.ReservedAddress(p, wgnet.KindGateway)
	if err != nil {
		return "", err
	}
	return a.String() + "/32", nil
}
