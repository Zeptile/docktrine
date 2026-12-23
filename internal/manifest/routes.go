package manifest

import (
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
)

// HTTPOptions are options of an environment's HTTP route on Docktrine's
// load balancer, for all of its hostnames.
type HTTPOptions struct {
	// The largest request body, e.g. 2GB; unlimited when empty
	MaxBody string `yaml:"max_body,omitempty" json:"max_body,omitempty"`
	// Set on every response
	Headers map[string]string `yaml:"headers,omitempty" json:"headers,omitempty"`
	// Addresses or CIDRs. With allow, everyone else gets 403; deny is
	// checked first.
	Allow []string `yaml:"allow,omitempty" json:"allow,omitempty"`
	Deny  []string `yaml:"deny,omitempty" json:"deny,omitempty"`
	// With several replicas: round_robin (default), least_conn,
	// random_two or first
	Balance string `yaml:"balance,omitempty" json:"balance,omitempty"`
	// off (default), cookie or client_ip
	Sticky  string   `yaml:"sticky,omitempty" json:"sticky,omitempty"`
	Retries *Retries `yaml:"retries,omitempty" json:"retries,omitempty"`
	// Most requests in flight to each replica; 0 is no limit
	MaxRequests int `yaml:"max_requests,omitempty" json:"max_requests,omitempty"`
	// The web application firewall on the route; the load balancer's
	// default when unset
	Firewall *FirewallOptions `yaml:"firewall,omitempty" json:"firewall,omitempty"`
	// Most requests per visitor, by path (docs/firewall.md, "Rate limits")
	RateLimits []RateLimit `yaml:"rate_limits,omitempty" json:"rate_limits,omitempty"`
	// Private hostnames: answered only to the devices on the WireGuard
	// network whose owner may connect to the environment; to everyone
	// else they look unknown
	Private bool `yaml:"private,omitempty" json:"private,omitempty"`
}

// RateLimit is the most requests one visitor can make to a path in some
// time.
type RateLimit struct {
	// sign-in: POST /login, 10 a minute, block, for what's left out
	Preset string `yaml:"preset,omitempty" json:"preset,omitempty"`
	// A path prefix; every path when empty
	Path string `yaml:"path,omitempty" json:"path,omitempty"`
	// Every method when empty
	Methods  []string `yaml:"methods,omitempty" json:"methods,omitempty"`
	Requests int      `yaml:"requests,omitempty" json:"requests,omitempty"`
	// 1s to 24h
	Per string `yaml:"per,omitempty" json:"per,omitempty"`
	// off, detect or block
	Mode string `yaml:"mode,omitempty" json:"mode,omitempty"`
}

// LBRateLimits are the rate limits as the load balancer takes them,
// checked as a route's would be.
func (h *HTTPOptions) LBRateLimits() ([]lb.RateLimit, error) {
	if h == nil || len(h.RateLimits) == 0 {
		return nil, nil
	}
	var out []lb.RateLimit
	for i, l := range h.RateLimits {
		x := lb.RateLimit{Preset: l.Preset, Path: l.Path, Methods: l.Methods, Requests: l.Requests, Mode: l.Mode}
		if l.Per != "" {
			d, err := time.ParseDuration(l.Per)
			if err != nil {
				return nil, fmt.Errorf("http.rate_limits[%d].per: %q isn't a duration like 1m or 24h", i, l.Per)
			}
			x.Per = lb.Duration(d)
		}
		out = append(out, x)
	}
	out, err := lb.ValidateRateLimits(out)
	if err != nil {
		return nil, fmt.Errorf("http.rate_limits: %w", err)
	}
	return out, nil
}

// FirewallOptions are the route's firewall settings (docs/firewall.md).
// Each one left out follows the load balancer's default.
type FirewallOptions struct {
	// off, detect or block
	Mode string `yaml:"mode,omitempty" json:"mode,omitempty"`
	// The Core Rule Set's paranoia level, 1 to 4
	Paranoia int `yaml:"paranoia,omitempty" json:"paranoia,omitempty"`
	// How much of a request body is inspected, e.g. 256KB
	BodyLimit string `yaml:"body_limit,omitempty" json:"body_limit,omitempty"`
	// What happens to bodies over body_limit: pass or refuse
	OverLimit *FirewallOverLimit `yaml:"over_limit,omitempty" json:"over_limit,omitempty"`
	// Rules turned off, everywhere or under a path prefix
	Exclusions []FirewallExclusion `yaml:"exclusions,omitempty" json:"exclusions,omitempty"`
	// Virtual patches turned off, by ID (VP-0001)
	PatchesOff []string `yaml:"patches_off,omitempty" json:"patches_off,omitempty"`
}

// FirewallOverLimit is what happens to bodies over the firewall's body
// limit.
type FirewallOverLimit struct {
	Uploads     string   `yaml:"uploads,omitempty" json:"uploads,omitempty"`
	Others      string   `yaml:"others,omitempty" json:"others,omitempty"`
	UploadTypes []string `yaml:"upload_types,omitempty" json:"upload_types,omitempty"`
}

// FirewallExclusion turns a rule off, or only under a path prefix.
type FirewallExclusion struct {
	Rule int    `yaml:"rule" json:"rule"`
	Path string `yaml:"path,omitempty" json:"path,omitempty"`
}

// LB is the firewall as the load balancer takes it, checked as a route's
// would be.
func (f *FirewallOptions) LB() (*lb.Firewall, error) {
	if f == nil {
		return nil, nil
	}
	out := &lb.Firewall{Mode: f.Mode, Paranoia: f.Paranoia}
	if f.BodyLimit != "" {
		n, err := ParseSize(f.BodyLimit)
		if err != nil {
			return nil, fmt.Errorf("http.firewall.body_limit: %w", err)
		}
		if n < 1 {
			return nil, fmt.Errorf("http.firewall.body_limit: must be at least 1 byte")
		}
		out.BodyLimit = n
	}
	if o := f.OverLimit; o != nil {
		out.OverLimit = &lb.OverLimit{Uploads: o.Uploads, Others: o.Others, UploadTypes: o.UploadTypes}
	}
	for _, e := range f.Exclusions {
		out.Exclusions = append(out.Exclusions, lb.FirewallExclusion{Rule: e.Rule, Path: e.Path})
	}
	out.PatchesOff = f.PatchesOff
	if err := lb.ValidateFirewall(out, false); err != nil {
		return nil, fmt.Errorf("http.%w", err)
	}
	if out.IsZero() {
		return nil, nil
	}
	return out, nil
}

// RouteSpec is a TCP or UDP port on the gateway that goes to one of the
// environment's containers.
type RouteSpec struct {
	// The port on the gateway
	Port int `yaml:"port" json:"port"`
	// tcp (default) or udp
	Protocol string `yaml:"protocol,omitempty" json:"protocol,omitempty"`
	// Compose apps: the service; expose.service when empty
	Service string `yaml:"service,omitempty" json:"service,omitempty"`
	// The container's port; port when empty
	Target int `yaml:"target,omitempty" json:"target,omitempty"`
	// tcp: none (default), auto (a certificate for hostnames), passthrough
	// (chosen by SNI) or certificate:<id>
	TLS       string       `yaml:"tls,omitempty" json:"tls,omitempty"`
	Hostnames []string     `yaml:"hostnames,omitempty" json:"hostnames,omitempty"`
	Options   RouteOptions `yaml:"options,omitempty" json:"options,omitempty"`
}

// RouteOptions are a TCP or UDP route's options.
type RouteOptions struct {
	// tcp with TLS ending on the gateway: postgres
	StartTLS string   `yaml:"starttls,omitempty" json:"starttls,omitempty"`
	ALPN     []string `yaml:"alpn,omitempty" json:"alpn,omitempty"`
	Allow    []string `yaml:"allow,omitempty" json:"allow,omitempty"`
	Deny     []string `yaml:"deny,omitempty" json:"deny,omitempty"`
	// udp: e.g. 2m
	IdleTimeout string `yaml:"idle_timeout,omitempty" json:"idle_timeout,omitempty"`
	// off, v1 (tcp only) or v2
	ProxyProtocol string `yaml:"proxy_protocol,omitempty" json:"proxy_protocol,omitempty"`
	// Only on the WireGuard network: the gateway's port stays closed to
	// the internet, and other nodes' containers reach it at the gateway's
	// private address
	Private bool `yaml:"private,omitempty" json:"private,omitempty"`
}

// Proto is the route's protocol, tcp when unset.
func (r RouteSpec) Proto() string {
	if r.Protocol == "" {
		return "tcp"
	}
	return r.Protocol
}

var sizePattern = regexp.MustCompile(`(?i)^([0-9]+(?:\.[0-9]+)?)\s*([kmgt]?)i?b?$`)

// ParseSize reads sizes like 512KB, 2GB or 1.5g as bytes (powers of 1024).
func ParseSize(s string) (int64, error) {
	m := sizePattern.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, fmt.Errorf("invalid size %q, expected e.g. 512KB or 2GB", s)
	}
	f, _ := strconv.ParseFloat(m[1], 64)
	shift := 0
	if m[2] != "" {
		shift = strings.Index("kmgt", strings.ToLower(m[2])) + 1
	}
	return int64(f * float64(int64(1)<<(10*shift))), nil
}

func validateAddresses(field string, list []string) error {
	for _, a := range list {
		if _, err := netip.ParsePrefix(a); err == nil {
			continue
		}
		if _, err := netip.ParseAddr(a); err != nil {
			return fmt.Errorf("%s: %q isn't an address or CIDR", field, a)
		}
	}
	return nil
}

// Validate checks the options' syntax; the load balancer checks the rest
// when the route is written.
func (h *HTTPOptions) Validate() error {
	if h.MaxBody != "" {
		if _, err := ParseSize(h.MaxBody); err != nil {
			return fmt.Errorf("http.max_body: %w", err)
		}
	}
	if err := validateAddresses("http.allow", h.Allow); err != nil {
		return err
	}
	if err := validateAddresses("http.deny", h.Deny); err != nil {
		return err
	}
	if _, err := h.Firewall.LB(); err != nil {
		return err
	}
	if _, err := h.LBRateLimits(); err != nil {
		return err
	}
	return h.validatePolicy()
}

// validateRoutes checks an environment's routes. compose says whether the
// app is a compose app, defaultService is expose.service, and port is the
// environment's (or expose's) port, the default target.
func validateRoutes(routes []RouteSpec, compose bool, defaultService string, port int) error {
	seen := map[string]bool{}
	for i, r := range routes {
		field := fmt.Sprintf("routes[%d]", i)
		if r.Port < 1 || r.Port > 65535 {
			return fmt.Errorf("%s.port: %d isn't a port", field, r.Port)
		}
		proto := r.Proto()
		if proto != "tcp" && proto != "udp" {
			return fmt.Errorf("%s.protocol: %q, expected tcp or udp", field, r.Protocol)
		}
		if r.Target < 0 || r.Target > 65535 {
			return fmt.Errorf("%s.target: %d isn't a port", field, r.Target)
		}
		if r.Target == 0 && port == 0 {
			return fmt.Errorf("%s.target: the container's port is needed (there's no port to default to)", field)
		}
		if compose {
			if r.Service == "" && defaultService == "" {
				return fmt.Errorf("%s.service: needed in compose apps without expose.service", field)
			}
		} else if r.Service != "" {
			return fmt.Errorf("%s.service: only compose apps have services", field)
		}
		if proto == "udp" && (r.TLS != "" && r.TLS != "none" || len(r.Hostnames) > 0) {
			return fmt.Errorf("%s: udp routes have no TLS or hostnames", field)
		}
		if r.Options.IdleTimeout != "" {
			if proto != "udp" {
				return fmt.Errorf("%s.options.idle_timeout: udp routes only", field)
			}
			if _, err := time.ParseDuration(r.Options.IdleTimeout); err != nil {
				return fmt.Errorf("%s.options.idle_timeout: %w", field, err)
			}
		}
		if err := validateAddresses(field+".options.allow", r.Options.Allow); err != nil {
			return err
		}
		if err := validateAddresses(field+".options.deny", r.Options.Deny); err != nil {
			return err
		}
		// One route per port: list every hostname on it instead
		key := fmt.Sprintf("%d/%s", r.Port, proto)
		if seen[key] {
			return fmt.Errorf("%s: port %s is listed twice", field, key)
		}
		seen[key] = true
	}
	return nil
}
