package manifest

import (
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"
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
