package lb

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Phase 4's options for routes with several backends: health checks,
// retries, load balancing policies, sticky sessions and a per-backend
// request limit. A route without any of them renders as before (round
// robin, weighted when weights differ, no checks, no retries), so
// existing configs don't change. Design: "Health checks and retries" and
// "Policies" in docs/roadmap/load-balancer.md.

// Health is the gateway's active checks of each of a route's backends.
type Health struct {
	// http: GET this path on each backend; without it, only passive
	// checks run (failed connections)
	Path string `json:"path,omitempty"`
	// tcp: dial this port instead of the backend's
	Port int `json:"port,omitempty"`
	// 2s when unset
	Interval Duration `json:"interval,omitempty" swaggertype:"string" example:"2s"`
	// 2s when unset
	Timeout Duration `json:"timeout,omitempty" swaggertype:"string" example:"2s"`
	// Failures in a row before a backend leaves the pool; 2 when unset
	Fall int `json:"fall,omitempty"`
	// Successes in a row before it's back; 2 when unset
	Rise int `json:"rise,omitempty"`
	// http: what a healthy backend answers, 200 or a class like 2xx (the
	// default)
	Status string `json:"status,omitempty"`
	// http, dynamic routes only: the Host header of checks (generated
	// routes set the first hostname, for the node's Traefik)
	Host string `json:"host,omitempty"`
}

// Retries says which requests are tried again on another backend after
// they were sent. Connections that never got through always are.
type Retries struct {
	// http: GET, HEAD and OPTIONS when unset
	Methods []string `json:"methods,omitempty"`
	// How long to keep trying; 5s when unset
	Duration Duration `json:"duration,omitempty" swaggertype:"string" example:"5s"`
}

// Load balancing policies (options.balance).
const (
	BalanceRoundRobin = "round_robin"
	BalanceLeastConn  = "least_conn"
	// Two backends at random, the one with fewer requests
	BalanceRandomTwo = "random_two"
	// The first healthy backend takes everything: failover only
	BalanceFirst = "first"
)

// Sticky sessions (options.sticky).
const (
	StickyOff = "off"
	// http: a cookie names the backend
	StickyCookie = "cookie"
	// The visitor's address picks the backend
	StickyClientIP = "client_ip"
)

// StickyCookieName is the cookie sticky routes set.
const StickyCookieName = "dt_sticky"

// Defaults for the options above.
const (
	defaultHealthInterval = 2 * time.Second
	defaultHealthTimeout  = 2 * time.Second
	defaultFall           = 2
	defaultRise           = 2
	defaultTryDuration    = 5 * time.Second
	tryInterval           = 250 * time.Millisecond
	// Passive checks: a backend that fails max_fails times within
	// fail_duration is out until they expire
	passiveFailDuration = 30 * time.Second
	passiveMaxFailsHTTP = 3
	passiveMaxFailsTCP  = 1
	maxMaxRequests      = 1_000_000
)

var (
	balancePolicies     = []string{BalanceRoundRobin, BalanceLeastConn, BalanceRandomTwo, BalanceFirst}
	defaultRetryMethods = []string{"GET", "HEAD", "OPTIONS"}
	healthStatusPattern = regexp.MustCompile(`^[1-5]([0-9][0-9]|xx)$`)
)

// Balancing reports whether a route asks for any of phase 4's options.
// Only then does it get passive checks and retries.
func (o Options) Balancing() bool {
	return o.Health != nil || o.Balance != "" || o.Sticky != "" || o.Retries != nil ||
		o.MaxRequests != 0 || o.CloseIfUnhealthy
}

// validatePolicy checks phase 4's options for a route of kind k, and
// normalises them in place (sticky off is unset, methods in capitals).
func validatePolicy(k string, o *Options, backends []Backend) error {
	if o.Sticky == StickyOff {
		o.Sticky = ""
	}
	if o.Balance != "" && !slices.Contains(balancePolicies, o.Balance) {
		return fmt.Errorf("balance %q: expected one of %s", o.Balance, strings.Join(balancePolicies, ", "))
	}
	switch o.Sticky {
	case "", StickyClientIP:
	case StickyCookie:
		if k != KindHTTP {
			return fmt.Errorf("sticky cookie is for http routes; a %s route can stick by client_ip", k)
		}
	default:
		return fmt.Errorf("sticky %q: expected off, cookie or client_ip", o.Sticky)
	}
	if weighted(backends) {
		if o.Balance != "" && o.Balance != BalanceRoundRobin {
			return fmt.Errorf("backend weights only work with balance round_robin, not %s", o.Balance)
		}
		if o.Sticky == StickyClientIP {
			return fmt.Errorf("backend weights don't work with sticky client_ip: the address alone picks the backend")
		}
	}
	if o.MaxRequests < 0 || o.MaxRequests > maxMaxRequests {
		return fmt.Errorf("max_requests must be between 0 (no limit) and %d", maxMaxRequests)
	}
	if o.MaxRequests > 0 && k != KindHTTP {
		return fmt.Errorf("max_requests is for http routes")
	}
	if o.CloseIfUnhealthy && (k != KindTCP || o.Health == nil) {
		return fmt.Errorf("close_if_unhealthy is for tcp routes with health checks")
	}

	if r := o.Retries; r != nil {
		if k == KindUDP {
			return fmt.Errorf("a udp route has no retries: sending a datagram never fails")
		}
		if len(r.Methods) > 0 && k != KindHTTP {
			return fmt.Errorf("retries.methods is for http routes; a tcp route retries connections that never got through")
		}
		var methods []string
		for _, m := range r.Methods {
			m = strings.ToUpper(strings.TrimSpace(m))
			if !validMethod(m) {
				return fmt.Errorf("retries.methods: %q isn't an HTTP method", m)
			}
			if !slices.Contains(methods, m) {
				methods = append(methods, m)
			}
		}
		r.Methods = methods
		if d := time.Duration(r.Duration); d < 0 || d > time.Minute {
			return fmt.Errorf("retries.duration must be 0s to 1m, not %s", d)
		}
	}

	h := o.Health
	if h == nil {
		return nil
	}
	if k == KindUDP {
		// caddy-l4 dials a UDP backend to check it, which always succeeds
		return fmt.Errorf("a udp route has no health checks: the load balancer can't tell a dead udp backend from a quiet one")
	}
	if k == KindHTTP {
		if h.Path != "" && (!strings.HasPrefix(h.Path, "/") || strings.ContainsAny(h.Path, " \t\r\n")) {
			return fmt.Errorf("health.path %q must start with / and have no spaces", h.Path)
		}
		if h.Port != 0 {
			return fmt.Errorf("health.port is for tcp routes; an http route's checks go to each backend's own port")
		}
		if h.Status != "" && !healthStatusPattern.MatchString(h.Status) {
			return fmt.Errorf("health.status %q: expected a status like 200 or a class like 2xx", h.Status)
		}
		if h.Path == "" && (h.Status != "" || h.Interval != 0 || h.Timeout != 0 || h.Fall != 0 || h.Rise != 0) {
			return fmt.Errorf("health.path is needed for active checks (interval, timeout, fall, rise, status)")
		}
	} else {
		if h.Path != "" || h.Status != "" {
			return fmt.Errorf("health.path and health.status are for http routes; a tcp route's checks dial each backend")
		}
		if h.Port < 0 || h.Port > 65535 {
			return fmt.Errorf("health.port must be 1-65535")
		}
	}
	if d := time.Duration(h.Interval); h.Interval != 0 && (d < 500*time.Millisecond || d > 5*time.Minute) {
		return fmt.Errorf("health.interval must be 500ms to 5m, not %s", d)
	}
	if d := time.Duration(h.Timeout); h.Timeout != 0 && (d < 100*time.Millisecond || d > time.Minute) {
		return fmt.Errorf("health.timeout must be 100ms to 1m, not %s", d)
	}
	if h.Fall < 0 || h.Fall > 10 || h.Rise < 0 || h.Rise > 10 {
		return fmt.Errorf("health.fall and health.rise must be between 1 and 10")
	}
	return nil
}

func validMethod(m string) bool {
	if m == "" {
		return false
	}
	for _, c := range m {
		if c < 'A' || c > 'Z' {
			return false
		}
	}
	return true
}

func weighted(backends []Backend) bool {
	for _, b := range backends {
		if b.Weight > 1 {
			return true
		}
	}
	return false
}

func orDuration(d Duration, def time.Duration) string {
	if d == 0 {
		return duration(def)
	}
	return duration(time.Duration(d))
}

func orInt(n, def int) int {
	if n == 0 {
		return def
	}
	return n
}

// httpSelection is an HTTP route's selection policy.
func httpSelection(o Options, weights []int, weightedRR bool) obj {
	var base obj
	switch o.Balance {
	case BalanceLeastConn:
		base = obj{"policy": "least_conn"}
	case BalanceRandomTwo:
		base = obj{"policy": "random_choose", "choose": 2}
	case BalanceFirst:
		base = obj{"policy": "first"}
	default:
		base = obj{"policy": "round_robin"}
		if weightedRR {
			base = obj{"policy": "weighted_round_robin", "weights": weights}
		}
	}
	switch o.Sticky {
	case StickyCookie:
		return obj{"policy": "cookie", "name": StickyCookieName, "secret": placeholder(stickySecret), "fallback": base}
	case StickyClientIP:
		// The visitor's address as the server sees it: Caddy trusts no
		// proxy in front of it
		return obj{"policy": "client_ip_hash"}
	}
	return base
}

// httpBalancing adds load balancing, retries and health checks to a
// reverse_proxy handler, for a route that asks for them. Active checks are
// left to the docktrine module on dynamic routes (active false).
func httpBalancing(proxy obj, o Options, weights []int, weightedRR, active bool) {
	try := defaultTryDuration
	methods := defaultRetryMethods
	if r := o.Retries; r != nil {
		if r.Duration != 0 {
			try = time.Duration(r.Duration)
		}
		if len(r.Methods) > 0 {
			methods = r.Methods
		}
	}
	lbObj := obj{"selection_policy": httpSelection(o, weights, weightedRR)}
	if try > 0 {
		lbObj["try_duration"] = duration(try)
		lbObj["try_interval"] = duration(tryInterval)
		// Requests that were sent are only tried again with these
		// methods; ones that never got through always are
		lbObj["retry_match"] = []any{obj{"method": methods}}
	}
	proxy["load_balancing"] = lbObj

	checks := obj{"passive": obj{
		"fail_duration": duration(passiveFailDuration),
		"max_fails":     passiveMaxFailsHTTP,
	}}
	if h := o.Health; active && h != nil && h.Path != "" {
		active := obj{
			"path":     h.Path,
			"interval": orDuration(h.Interval, defaultHealthInterval),
			"timeout":  orDuration(h.Timeout, defaultHealthTimeout),
			"passes":   orInt(h.Rise, defaultRise),
			"fails":    orInt(h.Fall, defaultFall),
		}
		if s := expectStatus(h.Status); s != 0 {
			active["expect_status"] = s
		}
		checks["active"] = active
	}
	proxy["health_checks"] = checks
}

// expectStatus is Caddy's expect_status for a status or class: 200, or 3
// for 3xx. 2xx, the default, is 0 (left out).
func expectStatus(s string) int {
	if s == "" || s == "2xx" {
		return 0
	}
	if strings.HasSuffix(s, "xx") {
		n, _ := strconv.Atoi(s[:1])
		return n
	}
	n, _ := strconv.Atoi(s)
	return n
}

// l4Balancing adds load balancing, retries and health checks to a layer4
// proxy handler, for a route that asks for them.
func l4Balancing(proxy obj, r *Route, weightedRR bool) {
	o := r.Options
	var sel obj
	switch {
	case o.Sticky == StickyClientIP:
		sel = obj{"policy": "ip_hash"}
	case o.Balance == BalanceLeastConn:
		sel = obj{"policy": "least_conn"}
	case o.Balance == BalanceRandomTwo:
		sel = obj{"policy": "random_choose", "choose": 2}
	case o.Balance == BalanceFirst:
		sel = obj{"policy": "first"}
	case weightedRR:
		sel = obj{"policy": "weighted_round_robin"}
	default:
		sel = obj{"policy": "round_robin"}
	}
	lbObj := obj{"selection": sel}
	if r.Kind == KindTCP {
		try := defaultTryDuration
		if o.Retries != nil && o.Retries.Duration != 0 {
			try = time.Duration(o.Retries.Duration)
		}
		if try > 0 {
			lbObj["try_duration"] = duration(try)
			lbObj["try_interval"] = duration(tryInterval)
		}
	}
	proxy["load_balancing"] = lbObj
	if r.Kind != KindTCP {
		// A UDP dial always succeeds: neither check would see anything
		return
	}
	checks := obj{"passive": obj{
		"fail_duration": duration(passiveFailDuration),
		"max_fails":     passiveMaxFailsTCP,
	}}
	if h := o.Health; h != nil {
		active := obj{
			"interval": orDuration(h.Interval, defaultHealthInterval),
			"timeout":  orDuration(h.Timeout, defaultHealthTimeout),
			"fall":     orInt(h.Fall, defaultFall),
			"rise":     orInt(h.Rise, defaultRise),
		}
		if h.Port != 0 {
			active["port"] = h.Port
		}
		if o.CloseIfUnhealthy {
			active["close_if_unhealthy"] = true
		}
		checks["active"] = active
		if r.Source == SourceGenerated {
			// Replicas are replaced one after the other, each refusing
			// connections for a moment: 30 s out for one failed dial would
			// add up to every one of them being out. The active checks
			// catch a dead one in seconds, and dials are retried.
			delete(checks, "passive")
		}
	}
	proxy["health_checks"] = checks
}
