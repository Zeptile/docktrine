package lb

import (
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Rate limits (docs/roadmap/security.md): the docktrine_limit handler on
// HTTP routes. They have a mode of their own, so they work with the
// firewall off; their events are in the firewall's log.

// RateLimitHandler is the docktrine module's rate limits.
const RateLimitHandler = "docktrine_limit"

// RuleRateLimit is the rule ID of a rate limit's events.
const RuleRateLimit = 429

// Bounds of a rate limit, as the handler takes them.
const (
	maxRateLimits        = 20
	maxRateLimitRequests = 1_000_000
	minRateLimitPer      = time.Second
	maxRateLimitPer      = 24 * time.Hour
)

// RateLimit is the most requests one visitor (an IPv4 address, or an IPv6
// /64) can make to a path in some time. More get 429 with Retry-After.
type RateLimit struct {
	// sign-in fills in what's left out: POST /login, 10 a minute, block.
	// Not stored: a saved limit has the values
	Preset string `json:"preset,omitempty" enums:"sign-in"`
	// A prefix, as in Match: "/api" is /api and /api/..., not /apix.
	// Empty is every path
	Path string `json:"path,omitempty"`
	// Upper case. None is every method
	Methods  []string `json:"methods,omitempty"`
	Requests int      `json:"requests"`
	// 1s to 24h
	Per Duration `json:"per" swaggertype:"string" example:"1m"`
	// off, detect (logged, never refused) or block
	Mode string `json:"mode" enums:"off,detect,block"`
}

// PresetSignIn limits a sign-in page: enough for people who mistype their
// password, too few to guess one.
const PresetSignIn = "sign-in"

// expand fills in what a limit with a preset leaves out.
func (l *RateLimit) expand() error {
	switch l.Preset {
	case "":
		return nil
	case PresetSignIn:
	default:
		return fmt.Errorf("rate limit: preset must be %s, not %q", PresetSignIn, l.Preset)
	}
	if l.Path == "" {
		l.Path = "/login"
	}
	// Only sending the form: opening the page guesses nothing
	if len(l.Methods) == 0 {
		l.Methods = []string{"POST"}
	}
	if l.Requests == 0 {
		l.Requests = 10
	}
	if l.Per == 0 {
		l.Per = Duration(time.Minute)
	}
	if l.Mode == "" {
		l.Mode = FirewallBlock
	}
	l.Preset = ""
	return nil
}

// String is the limit in words: "POST /login: 10 in 1m, block".
func (l RateLimit) String() string {
	path, methods := l.Path, ""
	if path == "" {
		path = "every path"
	}
	if len(l.Methods) > 0 {
		methods = strings.Join(l.Methods, ",") + " "
	}
	per := time.Duration(l.Per).String()
	if strings.HasSuffix(per, "m0s") {
		per = strings.TrimSuffix(per, "0s")
	}
	if strings.HasSuffix(per, "h0m") {
		per = strings.TrimSuffix(per, "0m")
	}
	return fmt.Sprintf("%s%s: %d in %s, %s", methods, path, l.Requests, per, l.Mode)
}

// DescribeRateLimits is a route's limits in words, "none" without any.
func DescribeRateLimits(limits []RateLimit) string {
	if len(limits) == 0 {
		return "none"
	}
	var out []string
	for _, l := range limits {
		out = append(out, l.String())
	}
	return strings.Join(out, "; ")
}

// ValidateRateLimits checks limits as a route's, and returns them
// normalised, presets filled in.
func ValidateRateLimits(limits []RateLimit) ([]RateLimit, error) {
	o := Options{RateLimits: slices.Clone(limits)}
	err := validateRateLimits(&o)
	return o.RateLimits, err
}

// validateRateLimits checks a route's rate limits and normalises them.
func validateRateLimits(o *Options) error {
	if len(o.RateLimits) > maxRateLimits {
		return fmt.Errorf("a route has at most %d rate limits, not %d", maxRateLimits, len(o.RateLimits))
	}
	var out []RateLimit
	for _, l := range o.RateLimits {
		if err := l.expand(); err != nil {
			return err
		}
		switch l.Mode {
		case FirewallOff, FirewallDetect, FirewallBlock:
		default:
			return fmt.Errorf("rate limit: mode must be off, detect or block, not %q", l.Mode)
		}
		if l.Requests < 1 || l.Requests > maxRateLimitRequests {
			return fmt.Errorf("rate limit: requests must be 1 to %d, not %d", maxRateLimitRequests, l.Requests)
		}
		if per := time.Duration(l.Per); per < minRateLimitPer || per > maxRateLimitPer {
			return fmt.Errorf("rate limit: per must be 1s to 24h, not %s", per)
		}
		m := Match{Methods: l.Methods}
		if l.Path != "" {
			m.PathPrefixes = []string{l.Path}
		}
		if err := normaliseMatch(&m); err != nil {
			return fmt.Errorf("rate limit: %w", err)
		}
		l.Path, l.Methods = "", m.Methods
		if len(m.PathPrefixes) > 0 {
			l.Path = m.PathPrefixes[0]
		}
		// The gateway would count a request twice in one counter
		if slices.ContainsFunc(out, func(x RateLimit) bool {
			return strings.EqualFold(x.Path, l.Path) && slices.Equal(x.Methods, l.Methods) && x.Per == l.Per && x.Mode == l.Mode
		}) {
			return fmt.Errorf("rate limit: two limits have the same path, methods, time and mode")
		}
		out = append(out, l)
	}
	o.RateLimits = out
	return nil
}

// renderRateLimits is the route's docktrine_limit handler, or nil when it
// has no limit that's on.
func renderRateLimits(r *Route) obj {
	var limits []any
	for _, l := range r.Options.RateLimits {
		if l.Mode == FirewallOff {
			continue
		}
		o := obj{"requests": l.Requests, "per": duration(time.Duration(l.Per)), "mode": l.Mode}
		if l.Path != "" {
			o["path"] = l.Path
		}
		if len(l.Methods) > 0 {
			o["methods"] = l.Methods
		}
		limits = append(limits, o)
	}
	if limits == nil {
		return nil
	}
	return obj{"handler": RateLimitHandler, "route": strconv.FormatInt(r.ID, 10), "limits": limits}
}

// The widest networks a trusted proxy can be: a CDN's are narrower, and
// trusting everyone lets each visitor say who they are.
const (
	maxTrustedProxies  = 200
	minTrustedPrefixV4 = 8
	minTrustedPrefixV6 = 16
)

// ParseTrustedProxies checks a list of addresses and CIDRs, and returns
// it as CIDRs, sorted, each once.
func ParseTrustedProxies(list []string) ([]string, error) {
	var out []netip.Prefix
	for _, s := range list {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		p, err := parsePrefix(s)
		if err != nil {
			return nil, fmt.Errorf("trusted_proxies: %w", err)
		}
		if a := p.Addr(); a.Is4In6() || strings.Contains(s, "%") {
			return nil, fmt.Errorf("trusted_proxies: write %q as a plain IPv4 or IPv6 network", s)
		}
		if least := map[bool]int{true: minTrustedPrefixV4, false: minTrustedPrefixV6}[p.Addr().Is4()]; p.Bits() < least {
			return nil, fmt.Errorf("trusted_proxies: %s is too wide (/%d at most): anyone in it can claim any address", s, least)
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	if len(out) > maxTrustedProxies {
		return nil, fmt.Errorf("trusted_proxies: at most %d, not %d", maxTrustedProxies, len(out))
	}
	slices.SortFunc(out, func(a, b netip.Prefix) int {
		if c := a.Addr().Compare(b.Addr()); c != 0 {
			return c
		}
		return a.Bits() - b.Bits()
	})
	names := []string{}
	for _, p := range out {
		names = append(names, p.String())
	}
	return names, nil
}

func validateTrustedProxies(list []string) error {
	_, err := ParseTrustedProxies(list)
	return err
}

// trustProxies tells a server whose X-Forwarded-For to believe. Strict:
// read from the right, up to the first address that isn't a trusted
// proxy's. What's left of it the visitor may have made up.
func trustProxies(server obj, s Settings) {
	if len(s.TrustedProxies) == 0 {
		return
	}
	server["trusted_proxies"] = obj{"source": "static", "ranges": s.TrustedProxies}
	server["trusted_proxies_strict"] = 1
	server["client_ip_headers"] = []string{"X-Forwarded-For"}
}
