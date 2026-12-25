package lb

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// ValidateHostname checks a hostname's shape: lowercase, valid labels, and
// at most one wildcard, as the whole leftmost label.
func ValidateHostname(h string) error {
	if h == "" {
		return fmt.Errorf("hostname is empty")
	}
	if h != strings.ToLower(h) {
		return fmt.Errorf("hostname %q must be lowercase", h)
	}
	if len(h) > 253 {
		return fmt.Errorf("hostname %q is longer than 253 characters", h)
	}
	if _, err := netip.ParseAddr(strings.Trim(h, "[]")); err == nil {
		return fmt.Errorf("%q is an address, not a hostname", h)
	}
	labels := strings.Split(h, ".")
	for i, l := range labels {
		if l == "*" {
			if i != 0 {
				return fmt.Errorf("hostname %q: a wildcard can only be the leftmost label", h)
			}
			if len(labels) < 3 {
				return fmt.Errorf("hostname %q: a wildcard needs at least two labels after it", h)
			}
			continue
		}
		if err := validateLabel(l); err != nil {
			return fmt.Errorf("hostname %q: %w", h, err)
		}
	}
	// A last label of only digits would read as an address
	if last := labels[len(labels)-1]; strings.Trim(last, "0123456789") == "" {
		return fmt.Errorf("hostname %q: the last label can't be all digits", h)
	}
	return nil
}

func validateLabel(l string) error {
	if l == "" {
		return fmt.Errorf("empty label")
	}
	if len(l) > 63 {
		return fmt.Errorf("label %q is longer than 63 characters", l)
	}
	if strings.Contains(l, "*") {
		return fmt.Errorf("label %q: a wildcard must be a whole label", l)
	}
	for _, c := range l {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return fmt.Errorf("label %q has %q; only a-z, 0-9 and - are allowed (use punycode for other letters)", l, c)
		}
	}
	if l[0] == '-' || l[len(l)-1] == '-' {
		return fmt.Errorf("label %q can't start or end with -", l)
	}
	return nil
}

// IsWildcard reports whether a hostname is a wildcard (*.example.com).
func IsWildcard(h string) bool { return strings.HasPrefix(h, "*.") }

// Validate checks a route on its own: its shape, not whether it conflicts
// with others (CheckConflicts) or reaches a backend it shouldn't
// (DenyList.Check). It normalises path prefixes and methods in place.
func Validate(r *Route) error {
	if strings.TrimSpace(r.Name) == "" {
		return fmt.Errorf("a route needs a name")
	}
	switch r.Source {
	case SourceGenerated, SourceCustom, SourceSystem, SourceImported, SourceDatabase:
	default:
		return fmt.Errorf("unknown route source %q", r.Source)
	}
	if (r.Source == SourceGenerated) != (r.EnvironmentID != nil) {
		return fmt.Errorf("a route has an environment if and only if it's generated")
	}
	if (r.Source == SourceDatabase) != (r.ManagedDatabaseID != nil) || r.Source == SourceDatabase && r.Options.Service == "" {
		return fmt.Errorf("a route leads to a managed database's address if and only if it's that database's")
	}
	if r.Firewall.IsZero() {
		r.Firewall = nil
	}
	if r.Firewall != nil && (r.Kind == KindTCP || r.Kind == KindUDP) {
		return fmt.Errorf("a %s route can't have a firewall: it carries connections, not HTTP requests, so there is nothing for it to inspect", r.Kind)
	}
	if err := ValidateFirewall(r.Firewall, false); err != nil {
		return err
	}
	switch r.Kind {
	case KindHTTP:
	case KindTCP, KindUDP:
		return validateL4(r)
	default:
		return fmt.Errorf("unknown route kind %q", r.Kind)
	}
	if r.ListenPort != 0 {
		return fmt.Errorf("an http route has no listen port; it's served on 80 and 443")
	}

	if len(r.Hostnames) == 0 {
		return fmt.Errorf("an http route needs at least one hostname")
	}
	if err := validateHostnames(r.Hostnames); err != nil {
		return err
	}

	if err := normaliseMatch(&r.Match); err != nil {
		return err
	}

	switch {
	case r.TLS == TLSAuto, r.TLS == TLSNone:
	case r.TLS == TLSPassthrough:
		return fmt.Errorf("tls passthrough is for tcp routes; an http route ends TLS itself")
	case strings.HasPrefix(r.TLS, TLSCertificatePrefix):
		if CertificateID(r.TLS) == 0 {
			return fmt.Errorf("tls %q: expected certificate:<id>", r.TLS)
		}
	default:
		return fmt.Errorf("unknown tls mode %q (auto, none or certificate:<id>)", r.TLS)
	}

	if err := validateOptions(&r.Options); err != nil {
		return err
	}
	if o := r.Options; o.ProxyProtocol != "" || o.IdleTimeout != 0 || o.StartTLS != "" || len(o.ALPN) > 0 || o.Service != "" {
		return fmt.Errorf("proxy_protocol, idle_timeout, starttls, alpn and service are for tcp and udp routes")
	}
	// Private hostnames: who may open them is their environment's
	// apps.connect, so only an environment's own route has them
	if r.Options.Private && (r.Source != SourceGenerated || r.EnvironmentID == nil) {
		return fmt.Errorf("private is for tcp and udp routes, and for an environment's hostnames (docktrine.yaml's http: { private: true })")
	}

	if r.Options.Redirect != nil {
		if f := r.Firewall; f != nil && (f.Mode == FirewallDetect || f.Mode == FirewallBlock) {
			return fmt.Errorf("a route that redirects can't have its firewall on: it answers every request itself, with nothing behind it to protect")
		}
		if len(r.Backends) > 0 {
			return fmt.Errorf("a route that redirects has no backends")
		}
		if r.Options.Balancing() {
			return fmt.Errorf("a route that redirects has no health checks or balancing options")
		}
	} else if len(r.Backends) == 0 {
		return fmt.Errorf("a route needs at least one backend")
	}
	if err := validateBackends(r.Backends); err != nil {
		return err
	}
	return validatePolicy(r.Kind, &r.Options, r.Backends)
}

func validateHostnames(hosts []string) error {
	seen := map[string]bool{}
	for _, h := range hosts {
		if err := ValidateHostname(h); err != nil {
			return err
		}
		if seen[h] {
			return fmt.Errorf("hostname %q is listed twice", h)
		}
		seen[h] = true
	}
	return nil
}

func validateBackends(backends []Backend) error {
	for _, b := range backends {
		if _, _, err := splitBackend(b.Address); err != nil {
			return err
		}
		if b.Weight < 0 {
			return fmt.Errorf("backend %s: weight can't be negative", b.Address)
		}
	}
	return nil
}

// Terminates reports whether a tcp route ends TLS itself (auto or an
// uploaded certificate), as opposed to none or passthrough.
func (r Route) Terminates() bool {
	return r.Kind == KindTCP && r.TLS != "" && r.TLS != TLSNone && r.TLS != TLSPassthrough
}

// UsesSNI reports whether a tcp route is chosen by the TLS server name,
// so it can share its port with other such routes.
func (r Route) UsesSNI() bool {
	return r.Kind == KindTCP && r.TLS != "" && r.TLS != TLSNone && r.Options.StartTLS == ""
}

// validateL4 checks a tcp or udp route; it sets the defaults (tls none,
// proxy_protocol off) in place.
func validateL4(r *Route) error {
	k := r.Kind
	if r.ListenPort < 1 || r.ListenPort > 65535 {
		return fmt.Errorf("a %s route needs a listen port, 1-65535", k)
	}
	if len(r.Match.PathPrefixes) > 0 || len(r.Match.Methods) > 0 || len(r.Match.Headers) > 0 {
		return fmt.Errorf("a %s route has no match rules (paths, methods, headers); tcp routes match on SNI with their hostnames", k)
	}
	r.Match = Match{}
	if r.TLS == "" {
		r.TLS = TLSNone
	}
	switch {
	case r.TLS == TLSNone, r.TLS == TLSPassthrough, r.TLS == TLSAuto:
	case strings.HasPrefix(r.TLS, TLSCertificatePrefix):
		if CertificateID(r.TLS) == 0 {
			return fmt.Errorf("tls %q: expected certificate:<id>", r.TLS)
		}
	default:
		return fmt.Errorf("unknown tls mode %q (none, auto, certificate:<id> or passthrough)", r.TLS)
	}
	if k == KindUDP && r.TLS != TLSNone {
		return fmt.Errorf("a udp route's tls is none: the load balancer can't end or route DTLS")
	}
	if r.TLS == TLSNone {
		if len(r.Hostnames) > 0 {
			return fmt.Errorf("a %s route with tls none has no hostnames: it can't see an SNI", k)
		}
		r.Hostnames = nil
	} else {
		if len(r.Hostnames) == 0 {
			return fmt.Errorf("a tcp route with tls %s needs hostnames (the SNI it answers)", r.TLS)
		}
		if err := validateHostnames(r.Hostnames); err != nil {
			return err
		}
	}

	o := &r.Options
	if o.WebSockets != nil || o.MaxBodySize != 0 || o.ResponseTimeout != 0 || o.H2C || o.HSTS != nil ||
		o.Compression != nil || len(o.RequestHeaders) > 0 || len(o.ResponseHeaders) > 0 || o.Redirect != nil ||
		len(o.BasicAuth) > 0 || len(o.RateLimits) > 0 {
		return fmt.Errorf("a %s route takes only proxy_protocol, idle_timeout, starttls, alpn, allow_ips, deny_ips, private and the balancing options", k)
	}
	if o.Private && r.ListenPort == 443 {
		return fmt.Errorf("a private route can't use 443: it's HTTPS's, open to the internet")
	}
	for _, list := range [][]string{o.AllowIPs, o.DenyIPs} {
		for _, s := range list {
			if _, err := parsePrefix(s); err != nil {
				return err
			}
		}
	}
	switch o.ProxyProtocol {
	case "", ProxyProtocolOff:
		o.ProxyProtocol = ""
	case ProxyProtocolV1:
		if k == KindUDP {
			return fmt.Errorf("a udp route takes proxy_protocol v2 only")
		}
	case ProxyProtocolV2:
	default:
		return fmt.Errorf("proxy_protocol must be off, v1 or v2, not %q", o.ProxyProtocol)
	}
	if o.IdleTimeout != 0 {
		if k != KindUDP {
			return fmt.Errorf("idle_timeout is for udp routes")
		}
		if d := time.Duration(o.IdleTimeout); d < minUDPIdleTimeout || d > maxUDPIdleTimeout {
			return fmt.Errorf("idle_timeout must be 5s to 1h, not %s", d)
		}
	}
	if o.StartTLS != "" {
		if o.StartTLS != StartTLSPostgres {
			return fmt.Errorf("starttls %q isn't supported: only postgres (use tls none or passthrough for others)", o.StartTLS)
		}
		if !r.Terminates() {
			return fmt.Errorf("starttls postgres needs the load balancer to end TLS (tls auto or certificate:<id>)")
		}
		if r.ListenPort == 443 {
			return fmt.Errorf("a postgres route can't use 443: tcp routes there are chosen by SNI")
		}
	}
	if len(o.ALPN) > 0 && !r.Terminates() {
		return fmt.Errorf("alpn is for tcp routes that end TLS")
	}
	if o.Service != "" {
		if err := validateService(r); err != nil {
			return err
		}
	}
	for _, p := range o.ALPN {
		if p == "" || len(p) > 255 {
			return fmt.Errorf("alpn protocol %q is not valid", p)
		}
	}

	if len(r.Backends) == 0 {
		return fmt.Errorf("a route needs at least one backend")
	}
	if err := validateBackends(r.Backends); err != nil {
		return err
	}
	return validatePolicy(k, o, r.Backends)
}

// validateService checks a private service's route: generated, on one of
// the services' ports, and nothing between the client and the backend but
// balancing. The agent's rules are its only allow list.
func validateService(r *Route) error {
	o := r.Options
	ap, err := netip.ParseAddrPort(o.Service)
	if err != nil || !ap.Addr().Is4() || ap.Port() == 0 {
		return fmt.Errorf("service %q: expected the service's IPv4 address and port", o.Service)
	}
	if r.Source != SourceGenerated && r.Source != SourceDatabase {
		return fmt.Errorf("only a deploy makes a private service's route")
	}
	if r.ListenPort < wgnet.FirstServicePort || r.ListenPort > wgnet.LastServicePort {
		return fmt.Errorf("a private service's route listens on %d to %d, not %d", wgnet.FirstServicePort, wgnet.LastServicePort, r.ListenPort)
	}
	if r.TLS != TLSNone || o.Private || len(o.AllowIPs) > 0 || len(o.DenyIPs) > 0 || o.ProxyProtocol != "" || o.StartTLS != "" || len(o.ALPN) > 0 {
		return fmt.Errorf("a private service's route takes only idle_timeout and the balancing options")
	}
	return nil
}

// CheckPrivate checks a private route against the WireGuard network
// (network is its CIDR, empty while it's off): the network must be on,
// and an allow list must be inside it, since no one else can connect.
func CheckPrivate(r Route, network string) error {
	if !r.Options.Private {
		return nil
	}
	if r.Kind == KindHTTP {
		if network == "" {
			return fmt.Errorf("private hostnames are for devices on the WireGuard network, which is off: turn it on first (docktrine network enable)")
		}
		return nil
	}
	if network == "" {
		return fmt.Errorf("a private route listens on the WireGuard network, which is off: turn it on first (docktrine network enable)")
	}
	cidr, err := netip.ParsePrefix(network)
	if err != nil {
		return fmt.Errorf("the WireGuard network's CIDR %q: %w", network, err)
	}
	for _, a := range r.Options.AllowIPs {
		p, err := parsePrefix(a)
		if err != nil {
			return err
		}
		if p.Bits() < cidr.Bits() || !cidr.Contains(p.Addr()) {
			return fmt.Errorf("allow_ips: %s isn't on the WireGuard network (%s), the only place a private route can be reached from", a, network)
		}
	}
	return nil
}

// Reserved is what the gateway's ports are already used for, besides what
// the settings say (NPM behind it). Routes can't take these ports.
type Reserved struct {
	// The gateway's SSH port; 0 means 22
	SSHPort int
	// Docktrine's port (DOCKTRINE_LISTEN's); 0 means 3000
	DocktrinePort int
	// The WireGuard network's port, on or off; 0 means 51820
	WireGuardPort int
}

// CheckListenPort refuses a tcp or udp route on a port the gateway keeps
// for something else, with the reason.
func (res Reserved) CheckListenPort(r Route, s Settings) error {
	if r.Kind != KindTCP && r.Kind != KindUDP {
		return nil
	}
	if why := res.reason(r, s); why != "" {
		return fmt.Errorf("port %d/%s %s", r.ListenPort, r.Kind, why)
	}
	return nil
}

func (res Reserved) reason(r Route, s Settings) string {
	or := func(v, def int) int {
		if v == 0 {
			return def
		}
		return v
	}
	p := r.ListenPort
	if r.Kind == KindUDP {
		switch p {
		case 443:
			return "is HTTP/3's"
		case or(res.WireGuardPort, 51820):
			return "is the WireGuard network's"
		}
		return ""
	}
	switch p {
	case or(res.SSHPort, 22):
		return "is the gateway's SSH port"
	case 80:
		return "is HTTP's"
	case or(res.DocktrinePort, 3000):
		return "is Docktrine's"
	case 2375, 2376:
		return "is Docker's API port"
	case 443:
		if !r.UsesSNI() {
			return "is HTTPS's: only tcp routes chosen by SNI (tls passthrough, auto or certificate) can share it"
		}
		return ""
	}
	if s.SideBySide() {
		if p == 81 {
			return "is NPM's admin port"
		}
		for _, addr := range []string{s.NPMHTTP, s.NPMHTTPS} {
			if _, port, err := net.SplitHostPort(addr); err == nil && port == strconv.Itoa(p) {
				return "is NPM's, behind the load balancer"
			}
		}
	}
	return ""
}

// ParsePorts reads a list of ports and ranges, "5432,6379,27000-27100",
// as lb_settings.app_ports has them. Empty is none.
func ParsePorts(list string) ([][2]int, error) {
	var out [][2]int
	for _, part := range strings.Split(list, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		lo, hi, isRange := strings.Cut(part, "-")
		a, err := parsePort(lo)
		if err != nil {
			return nil, fmt.Errorf("app_ports: %q: %v", part, err)
		}
		b := a
		if isRange {
			if b, err = parsePort(hi); err != nil {
				return nil, fmt.Errorf("app_ports: %q: %v", part, err)
			}
			if b < a {
				return nil, fmt.Errorf("app_ports: %q: the range runs backwards", part)
			}
		}
		out = append(out, [2]int{a, b})
	}
	return out, nil
}

func parsePort(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 1 || n > 65535 {
		return 0, fmt.Errorf("a port is 1-65535")
	}
	return n, nil
}

// AppPortAllowed reports whether apps may take port for their tcp and udp
// routes.
func (s Settings) AppPortAllowed(port int) bool {
	ranges, _ := ParsePorts(s.AppPorts)
	for _, r := range ranges {
		if port >= r[0] && port <= r[1] {
			return true
		}
	}
	return false
}

func normaliseMatch(m *Match) error {
	var paths []string
	for _, p := range m.PathPrefixes {
		if !strings.HasPrefix(p, "/") {
			return fmt.Errorf("path prefix %q must start with /", p)
		}
		if strings.ContainsAny(p, "*?#%{} \t") {
			return fmt.Errorf("path prefix %q can't have *, ?, #, %%, braces or spaces", p)
		}
		if p = strings.TrimRight(p, "/"); p == "" {
			p = "/"
		}
		if !slices.Contains(paths, p) {
			paths = append(paths, p)
		}
	}
	// "/" matches everything, so it's the same as none, unless other
	// prefixes are listed, where it still makes them pointless
	if slices.Contains(paths, "/") {
		paths = nil
	}
	m.PathPrefixes = paths

	var methods []string
	for _, meth := range m.Methods {
		meth = strings.ToUpper(strings.TrimSpace(meth))
		if meth == "" || strings.ContainsAny(meth, " \t") {
			return fmt.Errorf("method %q is not valid", meth)
		}
		if !slices.Contains(methods, meth) {
			methods = append(methods, meth)
		}
	}
	slices.Sort(methods)
	m.Methods = methods

	if len(m.Headers) > 0 {
		headers := map[string][]string{}
		for k, v := range m.Headers {
			name := http.CanonicalHeaderKey(strings.TrimSpace(k))
			if name == "" || strings.ContainsAny(name, " \t:") {
				return fmt.Errorf("header name %q is not valid", k)
			}
			if _, dup := headers[name]; dup {
				return fmt.Errorf("header %q is listed twice", name)
			}
			vals := slices.Clone(v)
			slices.Sort(vals)
			headers[name] = slices.Compact(vals)
		}
		m.Headers = headers
	} else {
		m.Headers = nil
	}
	return nil
}

func validateOptions(o *Options) error {
	if o.MaxBodySize < 0 {
		return fmt.Errorf("max body size can't be negative")
	}
	if o.ResponseTimeout < 0 {
		return fmt.Errorf("response timeout can't be negative")
	}
	for k := range o.RequestHeaders {
		if k == "" || strings.ContainsAny(k, " \t:") {
			return fmt.Errorf("request header name %q is not valid", k)
		}
	}
	for k := range o.ResponseHeaders {
		if k == "" || strings.ContainsAny(k, " \t:") {
			return fmt.Errorf("response header name %q is not valid", k)
		}
	}
	if rd := o.Redirect; rd != nil {
		u, err := url.Parse(rd.To)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("redirect target %q must be an absolute http or https URL", rd.To)
		}
		switch rd.Code {
		case 0, 301, 302, 307, 308:
		default:
			return fmt.Errorf("redirect code %d: use 301, 302, 307 or 308", rd.Code)
		}
	}
	for _, u := range o.BasicAuth {
		if u.Username == "" || strings.Contains(u.Username, ":") {
			return fmt.Errorf("basic auth username %q is not valid", u.Username)
		}
		if !strings.HasPrefix(u.PasswordHash, "$2") {
			return fmt.Errorf("basic auth for %q: the password must be a bcrypt hash", u.Username)
		}
	}
	for _, list := range [][]string{o.AllowIPs, o.DenyIPs} {
		for _, s := range list {
			if _, err := parsePrefix(s); err != nil {
				return err
			}
		}
	}
	return validateRateLimits(o)
}

func parsePrefix(s string) (netip.Prefix, error) {
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%q is not an address or CIDR", s)
	}
	return netip.PrefixFrom(a, a.BitLen()), nil
}

// splitBackend checks a backend is host:port and returns both.
func splitBackend(addr string) (string, int, error) {
	if strings.Contains(addr, "/") {
		return "", 0, fmt.Errorf("backend %q must be host:port, with no scheme, path or socket", addr)
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return "", 0, fmt.Errorf("backend %q must be host:port: %v", addr, err)
	}
	if host == "" {
		return "", 0, fmt.Errorf("backend %q has no host", addr)
	}
	var port int
	if _, err := fmt.Sscanf(portStr, "%d", &port); err != nil || port < 1 || port > 65535 || fmt.Sprint(port) != portStr {
		return "", 0, fmt.Errorf("backend %q: port must be 1-65535", addr)
	}
	return strings.ToLower(host), port, nil
}

// ValidateTLS checks a route's TLS can be served with the certificates and
// settings there are: the certificate it names exists, and a wildcard on
// auto is covered by an uploaded certificate or can use DNS-01.
func ValidateTLS(r Route, certs []Certificate, s Settings) error {
	if id := CertificateID(r.TLS); id != 0 {
		c := findCert(certs, id)
		if c == nil {
			return fmt.Errorf("certificate %d doesn't exist", id)
		}
		for _, h := range r.Hostnames {
			if !certCovers(c.Domains, h) {
				return fmt.Errorf("certificate %q doesn't cover %s", c.Name, h)
			}
		}
		return nil
	}
	if r.TLS != TLSAuto || s.DNSProvider != "" {
		return nil
	}
	for _, h := range r.Hostnames {
		if IsWildcard(h) && !coveredByDefault(h, certs, s) {
			return fmt.Errorf("%s: a wildcard needs a DNS provider (for DNS-01) or the default certificate covering it", h)
		}
	}
	return nil
}

func findCert(certs []Certificate, id int64) *Certificate {
	for i := range certs {
		if certs[i].ID == id {
			return &certs[i]
		}
	}
	return nil
}

// coveredByLoaded reports whether the default certificate covers h. Caddy
// uses a loaded certificate for a name it covers instead of getting one.
func coveredByLoaded(h string, certs []Certificate, s Settings) bool {
	if s.DefaultCertificateID == nil {
		return false
	}
	c := findCert(certs, *s.DefaultCertificateID)
	return c != nil && certCovers(c.Domains, h)
}

// coveredByDefault reports whether a default certificate, uploaded or by
// DNS-01, covers h, so h needs no certificate of its own.
func coveredByDefault(h string, certs []Certificate, s Settings) bool {
	return coveredByLoaded(h, certs, s) || (s.DNSProvider != "" && certCovers(s.DNSWildcards, h))
}

// certCovers reports whether a certificate for domains is valid for h. A
// wildcard covers one label, as in TLS.
func certCovers(domains []string, h string) bool {
	for _, d := range domains {
		if d == h {
			return true
		}
		if IsWildcard(d) && !IsWildcard(h) {
			if i := strings.IndexByte(h, '.'); i > 0 && h[i:] == d[1:] {
				return true
			}
		}
	}
	return false
}

// ValidateSettings checks lb_settings before they're saved.
func ValidateSettings(s Settings) error {
	if err := s.FirewallEvents.Validate(); err != nil {
		return err
	}
	if err := validateTrustedProxies(s.TrustedProxies); err != nil {
		return err
	}
	if err := s.Bans.WithDefaults().Validate(); err != nil {
		return err
	}
	switch s.Router {
	case RouterNPM, RouterLB:
	default:
		return fmt.Errorf("router must be npm or lb, not %q", s.Router)
	}
	switch s.ACMECA {
	case ACMEProduction, ACMEStaging:
	default:
		return fmt.Errorf("acme_ca must be production or staging, not %q", s.ACMECA)
	}
	if s.DNSProvider != "" && !slices.Contains(DNSProviders, s.DNSProvider) {
		return fmt.Errorf("dns provider %q isn't supported (%s)", s.DNSProvider, strings.Join(DNSProviders, ", "))
	}
	if s.DNSProvider != "" && s.DNSToken == "" && !s.DNSTokenSet {
		return fmt.Errorf("dns provider %s needs a token", s.DNSProvider)
	}
	if s.DNSToken != "" {
		if err := ValidateDNSToken(s.DNSProvider, s.DNSToken); err != nil {
			return err
		}
	}
	if len(s.DNSWildcards) > 0 && s.DNSProvider == "" {
		return fmt.Errorf("dns_wildcards need a DNS provider")
	}
	for _, w := range s.DNSWildcards {
		if !IsWildcard(w) || ValidateHostname(w) != nil {
			return fmt.Errorf("dns_wildcards: %q isn't a wildcard like *.example.com", w)
		}
	}
	switch s.UnknownHost {
	case UnknownHost404, UnknownHostReject:
	default:
		return fmt.Errorf("unknown_host must be 404 or reject, not %q", s.UnknownHost)
	}
	switch s.NoSNIDefault {
	case NoSNIReject, NoSNIDefault:
	default:
		return fmt.Errorf("nosni_default must be reject or default, not %q", s.NoSNIDefault)
	}
	fw := s.Firewall
	if fw.OverLimit != nil {
		o := *fw.OverLimit
		fw.OverLimit = &o
	}
	if err := ValidateFirewall(&fw, true); err != nil {
		return err
	}
	if _, err := ParsePorts(s.AppPorts); err != nil {
		return err
	}
	if (s.NPMHTTP == "") != (s.NPMHTTPS == "") {
		return fmt.Errorf("npm_http and npm_https go together: NPM is behind the load balancer on both ports, or not at all")
	}
	for name, addr := range map[string]string{"npm_http": s.NPMHTTP, "npm_https": s.NPMHTTPS} {
		if addr == "" {
			continue
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil || port == "" {
			return fmt.Errorf("%s must be host:port, not %q", name, addr)
		}
		// The load balancer itself, on the gateway's host network
		if (port == "80" || port == "443") && slices.Contains([]string{"", "localhost", "127.0.0.1", "::1", "0.0.0.0", "::"}, host) {
			return fmt.Errorf("%s %s is the load balancer's own port: move NPM to other ports (8080 and 8443) first", name, addr)
		}
	}
	return nil
}
