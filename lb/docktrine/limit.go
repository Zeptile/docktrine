package docktrine

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

func init() {
	caddy.RegisterModule(Limit{})
}

// Limit counts a route's requests per visitor, ahead of everything that
// costs more (basic auth, the OWASP rules, the backend):
//
//	{"handler": "docktrine_limit", "route": "12", "limits": [
//	  {"path": "/login", "methods": ["POST"], "requests": 10, "per": "1m", "mode": "block"}]}
//
// Every limit that matches the request counts it. Past one, a request is an
// event in the firewall's ring (rule RuleRateLimit), and in block it's
// answered with 429 and Retry-After. A visitor is an IPv4 address, or an
// IPv6 /64: one subscriber has at least that many.
//
// The counters are in theLimits, not in the config, so a load doesn't
// reset them.
type Limit struct {
	// The route's ID in Docktrine
	Route  string      `json:"route"`
	Limits []RateLimit `json:"limits"`

	// Those that aren't off
	active []activeLimit
	store  *limitStore
	sink   *events
}

// RateLimit is one limit of a route.
type RateLimit struct {
	// A prefix: "/api" is /api and /api/..., not /apix. Empty is every path
	Path string `json:"path,omitempty"`
	// Upper case; empty is every method
	Methods []string `json:"methods,omitempty"`
	// So many requests per visitor in any Per
	Requests int            `json:"requests"`
	Per      caddy.Duration `json:"per"`
	// off, detect (logged only) or block
	Mode string `json:"mode"`
}

type activeLimit struct {
	RateLimit
	id      uint64
	message string
}

// RuleRateLimit is the rule ID of a rate limit's events, after the status
// it answers with. No rule set has a rule this low.
const RuleRateLimit = 429

// Bounds of a limit; Docktrine checks the same ones (lb.ValidateRateLimits).
const (
	maxLimits        = 20
	maxLimitRequests = 1_000_000
	minLimitPer      = time.Second
	maxLimitPer      = 24 * time.Hour
)

// CaddyModule returns the module's information.
func (Limit) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "http.handlers.docktrine_limit",
		New: func() caddy.Module { return new(Limit) },
	}
}

// Provision checks the limits and finds their counters.
func (l *Limit) Provision(caddy.Context) error {
	if l.Route == "" {
		return fmt.Errorf("docktrine_limit: route is required")
	}
	if len(l.Limits) > maxLimits {
		return fmt.Errorf("docktrine_limit: at most %d limits, not %d", maxLimits, len(l.Limits))
	}
	if l.store == nil {
		l.store = theLimits
	}
	l.active = nil
	for i, rl := range l.Limits {
		if err := rl.check(); err != nil {
			return fmt.Errorf("docktrine_limit: limit %d: %w", i+1, err)
		}
		if rl.Mode == ModeOff {
			continue
		}
		rl.Path = cleanPath(rl.Path)
		if rl.Path == "/" {
			rl.Path = ""
		}
		rl.Methods = slices.Sorted(slices.Values(rl.Methods))
		what := strings.Join(rl.Methods, ", ")
		if rl.Path != "" {
			what = strings.TrimSpace(what + " " + rl.Path)
		}
		if what != "" {
			what = " to " + what
		}
		l.active = append(l.active, activeLimit{
			RateLimit: rl,
			// The number of requests isn't part of it: changing it keeps
			// what was counted
			id: limitID(l.Route, rl.Path, strings.Join(rl.Methods, ","), time.Duration(rl.Per).String(), rl.Mode),
			message: truncate(fmt.Sprintf("Over %d requests per %s%s",
				rl.Requests, shortDuration(time.Duration(rl.Per)), what), maxMessage),
		})
	}
	return nil
}

func (rl RateLimit) check() error {
	switch rl.Mode {
	case ModeOff, ModeDetect, ModeBlock:
	default:
		return fmt.Errorf("mode must be off, detect or block, not %q", rl.Mode)
	}
	if rl.Requests < 1 || rl.Requests > maxLimitRequests {
		return fmt.Errorf("requests must be 1 to %d, not %d", maxLimitRequests, rl.Requests)
	}
	if per := time.Duration(rl.Per); per < minLimitPer || per > maxLimitPer {
		return fmt.Errorf("per must be %s to %s, not %s", minLimitPer, maxLimitPer, per)
	}
	if rl.Path != "" && !strings.HasPrefix(rl.Path, "/") {
		return fmt.Errorf("path %q must start with /", rl.Path)
	}
	return nil
}

// shortDuration is d without its zero units: 1m, not 1m0s.
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

func (l *Limit) events() *events {
	if l.sink != nil {
		return l.sink
	}
	return theEvents
}

// ServeHTTP counts the request against every limit that matches it.
func (l *Limit) ServeHTTP(rw http.ResponseWriter, r *http.Request, next caddyhttp.Handler) error {
	var (
		client, path string
		visitor      uint64
		refused      bool
		wait         time.Duration
		id           uint64
		log          []Event
	)
	for i := range l.active {
		a := &l.active[i]
		if len(a.Methods) > 0 && !slices.Contains(a.Methods, r.Method) {
			continue
		}
		if a.Path != "" {
			if path == "" {
				path = cleanPath(r.URL.Path)
			}
			if !underPath(path, a.Path) {
				continue
			}
		}
		if client == "" {
			client = clientAddress(r)
			visitor = visitorOf(client)
		}
		t := l.store.take(limitKey{a.id, visitor}, a.Requests, time.Duration(a.Per))
		if t.ok {
			continue
		}
		block := a.Mode == ModeBlock
		if block {
			// The longest wait: until then one of them still refuses
			refused, wait, id = true, max(wait, t.wait), t.id
		}
		if t.log {
			value := "limit " + strconv.Itoa(a.Requests)
			if t.skipped > 0 {
				value += ", " + strconv.FormatUint(uint64(t.skipped), 10) + " more over it since the last event"
			}
			log = append(log, Event{
				Time: time.Now().UTC(), RequestID: requestID(t.id), Route: l.Route, Client: client,
				Method: truncate(r.Method, maxMethod), Host: truncate(r.Host, maxHost), Path: truncate(r.URL.Path, maxPath),
				RuleID: RuleRateLimit, Message: a.message, Severity: "notice",
				Variable: "requests", Value: value,
				Blocked: block, WouldBlock: true,
			})
		}
	}
	if len(log) > 0 {
		l.events().add(log)
	}
	if !refused {
		return next.ServeHTTP(rw, r)
	}
	banHit(r, client)
	// Whole seconds, rounded up: a client that waits them gets through
	seconds := strconv.FormatInt(int64((wait+time.Second-1)/time.Second), 10)
	rw.Header().Set("Retry-After", seconds)
	return refuse(rw, r, http.StatusTooManyRequests, requestID(id), "Too many requests. Try again in "+seconds+" s.")
}

func requestID(id uint64) string { return fmt.Sprintf("%016x", id) }

func newID() uint64 { return rand.Uint64() }

// visitorOf is who an address counts as: itself in IPv4, its /64 in IPv6.
// IPv4 takes the /64s of ffff:ffff::/32, which is multicast and never a
// client's. Anything that isn't an address counts as one visitor.
func visitorOf(client string) uint64 {
	a, err := netip.ParseAddr(client)
	if err != nil {
		return 0
	}
	if a = a.Unmap(); a.Is4() {
		b := a.As4()
		return 0xffffffff<<32 | uint64(b[0])<<24 | uint64(b[1])<<16 | uint64(b[2])<<8 | uint64(b[3])
	}
	b := a.As16()
	var v uint64
	for _, c := range b[:8] {
		v = v<<8 | uint64(c)
	}
	return v
}

// cleanPath is a decoded path as most backends resolve it, so a limit on
// /login isn't avoided with //login, /./login or /login;x (a parameter
// Java servers drop).
func cleanPath(p string) string {
	if p == "" || p[0] != '/' {
		p = "/" + p
	}
	if strings.Contains(p, ";") {
		var b strings.Builder
		in := false
		for i := 0; i < len(p); i++ {
			switch p[i] {
			case ';':
				in = true
			case '/':
				in = false
			}
			if !in {
				b.WriteByte(p[i])
			}
		}
		p = b.String()
	}
	if strings.Contains(p, "//") || strings.Contains(p, "/.") {
		p = caddyhttp.CleanPath(p, true)
	}
	if len(p) > 1 {
		p = strings.TrimRight(p, "/")
		if p == "" {
			p = "/"
		}
	}
	return p
}

// underPath reports whether path is prefix or under it, in any case, as
// Caddy's own path matcher compares.
func underPath(path, prefix string) bool {
	return len(path) >= len(prefix) && strings.EqualFold(path[:len(prefix)], prefix) &&
		(len(path) == len(prefix) || path[len(prefix)] == '/')
}

// Interface guards
var (
	_ caddy.Provisioner           = (*Limit)(nil)
	_ caddyhttp.MiddlewareHandler = (*Limit)(nil)
)
