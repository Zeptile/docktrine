package lb

import (
	"cmp"
	"fmt"
	"slices"
)

// L4Match is the tcp or udp route a connection to a gateway port would
// reach, and why. Route is nil when none would.
type L4Match struct {
	Route *Route
	// The hostname the SNI matched, for routes chosen by SNI
	Hostname string
	Why      string
}

// FindL4 finds the route a connection to port (kind tcp or udp), with the
// TLS server name sni (tcp only; "" for none), would reach, the way
// renderL4 orders them: a route alone on its port takes every connection
// (on 443 only by SNI), else exact names before wildcards, then priority,
// then the older route.
func FindL4(routes []Route, kind string, port int, sni string, s Settings) L4Match {
	key := PortKey(kind, port)
	var group []*Route
	for i := range routes {
		r := &routes[i]
		if r.Enabled && r.Kind == kind && r.ListenPort == port {
			group = append(group, r)
		}
	}
	if len(group) == 0 {
		if kind == KindTCP && port == 443 {
			return L4Match{Why: "no tcp route on 443: the connection goes to the HTTP routes"}
		}
		return L4Match{Why: "no enabled route listens on " + key + ": the gateway doesn't take the connection"}
	}
	if s.TakenPorts[key] && !(kind == KindTCP && port == 443) {
		return L4Match{Route: group[0], Why: "something else on the gateway holds " + key + ", so its routes aren't loaded (lb status says what)"}
	}
	alone := len(group) == 1 && port != 443
	if r := group[0]; alone && (!r.UsesSNI() || r.Terminates()) {
		why := "the only route on " + key + ": it takes every connection"
		if r.UsesSNI() {
			why += ", with or without SNI"
		}
		return L4Match{Route: r, Why: why}
	}
	type candidate struct {
		r        *Route
		host     string
		wildcard bool
	}
	var found []candidate
	for _, r := range group {
		if !r.UsesSNI() {
			return L4Match{Route: r, Why: "the only route on " + key + ": it takes every connection"}
		}
		for _, h := range r.Hostnames {
			if sni != "" && hostMatches(h, sni) {
				found = append(found, candidate{r, h, IsWildcard(h)})
			}
		}
	}
	if len(found) == 0 {
		why := "no route on " + key + " has this SNI"
		if sni == "" {
			why = "the routes on " + key + " are chosen by SNI and the client sent none"
		}
		if kind == KindTCP && port == 443 {
			return L4Match{Why: why + ": the connection goes to the HTTP routes"}
		}
		return L4Match{Why: why + ": the connection is closed"}
	}
	slices.SortStableFunc(found, func(a, b candidate) int {
		if c := boolFirst(!a.wildcard, !b.wildcard); c != 0 {
			return c
		}
		if c := cmp.Compare(b.r.Priority, a.r.Priority); c != 0 {
			return c
		}
		return cmp.Compare(a.r.ID, b.r.ID)
	})
	f := found[0]
	why := "SNI matches exact hostname " + f.host
	if f.wildcard {
		why = "SNI matches wildcard " + f.host + " (no exact hostname matched)"
	}
	if f.r.Priority != 0 {
		why += fmt.Sprintf("; priority %d", f.r.Priority)
	}
	return L4Match{Route: f.r, Hostname: f.host, Why: why}
}

// PortConnect is what testing a tcp route with connect found: each backend
// dialed from Docktrine, and for a route with TLS, the handshake through
// the gateway's port. It doesn't prove the gateway's firewall, since it
// doesn't come from outside.
type PortConnect struct {
	Backends []BackendDial `json:"backends,omitempty"`
	// The certificate a client gets through the gateway: the load
	// balancer's when it ends TLS, the backend's when it passes it through
	Certificate *ServedCertificate `json:"certificate,omitempty"`
	Note        string             `json:"note,omitempty"`
}

// BackendDial is one backend's TCP connect.
type BackendDial struct {
	Address string `json:"address"`
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
	Millis  int64  `json:"ms"`
}
