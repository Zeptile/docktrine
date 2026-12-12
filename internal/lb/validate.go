package lb

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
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
	case SourceGenerated, SourceCustom, SourceSystem, SourceImported:
	default:
		return fmt.Errorf("unknown route source %q", r.Source)
	}
	if (r.Source == SourceGenerated) != (r.EnvironmentID != nil) {
		return fmt.Errorf("a route has an environment if and only if it's generated")
	}
	switch r.Kind {
	case KindHTTP:
	case KindTCP, KindUDP:
		return fmt.Errorf("%s routes aren't supported yet; only http", r.Kind)
	default:
		return fmt.Errorf("unknown route kind %q", r.Kind)
	}
	if r.ListenPort != 0 {
		return fmt.Errorf("an http route has no listen port; it's served on 80 and 443")
	}

	if len(r.Hostnames) == 0 {
		return fmt.Errorf("an http route needs at least one hostname")
	}
	seen := map[string]bool{}
	for _, h := range r.Hostnames {
		if err := ValidateHostname(h); err != nil {
			return err
		}
		if seen[h] {
			return fmt.Errorf("hostname %q is listed twice", h)
		}
		seen[h] = true
	}

	if err := normaliseMatch(&r.Match); err != nil {
		return err
	}

	switch {
	case r.TLS == TLSAuto, r.TLS == TLSNone:
	case r.TLS == TLSPassthrough:
		return fmt.Errorf("tls passthrough isn't supported yet")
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

	if r.Options.Redirect != nil {
		if len(r.Backends) > 0 {
			return fmt.Errorf("a route that redirects has no backends")
		}
	} else if len(r.Backends) == 0 {
		return fmt.Errorf("a route needs at least one backend")
	}
	for _, b := range r.Backends {
		if _, _, err := splitBackend(b.Address); err != nil {
			return err
		}
		if b.Weight < 0 {
			return fmt.Errorf("backend %s: weight can't be negative", b.Address)
		}
	}
	return nil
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
	if o.RateLimit != nil {
		return fmt.Errorf("rate limits aren't supported by the load balancer yet")
	}
	return nil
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
