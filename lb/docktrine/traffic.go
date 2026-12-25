package docktrine

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp/reverseproxy"
)

func init() {
	caddy.RegisterModule(Traffic{})
}

// Traffic counts a route's requests, wrapped around everything else the
// route does:
//
//	{"handler": "docktrine_traffic", "route": "12"}
//
// Caddy's own HTTP metrics can't do this: they know hostnames, not routes
// (two routes can share one, by path), start again at every config load,
// and on a TLS server give any Host header a visitor makes up its own
// series. These counters are one fixed-size block per route, and stay
// while a config with the route replaces another.
type Traffic struct {
	// The route's ID in Docktrine
	Route string `json:"route"`

	counters *counters
}

// CaddyModule returns the module's information.
func (Traffic) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "http.handlers.docktrine_traffic",
		New: func() caddy.Module { return new(Traffic) },
	}
}

// Provision finds the route's counters, or starts them.
func (t *Traffic) Provision(caddy.Context) error {
	if t.Route == "" {
		return fmt.Errorf("docktrine_traffic: route is required")
	}
	c, _, err := traffic.LoadOrNew(t.Route, func() (caddy.Destructor, error) {
		return &counters{since: time.Now()}, nil
	})
	if err != nil {
		return err
	}
	t.counters = c.(*counters)
	return nil
}

// Cleanup drops the counters with the last config that has the route.
func (t *Traffic) Cleanup() error {
	if t.counters == nil {
		return nil
	}
	_, err := traffic.Delete(t.Route)
	return err
}

// traffic has every loaded route's *counters, by route ID. A new config is
// provisioned before the old one is cleaned up, so counters go on through
// a load.
var traffic = caddy.NewUsagePool()

// latencyBounds are the upper bounds of the latency histogram, in
// milliseconds; one more bucket takes what's slower. Docktrine has the
// same list (lb.LatencyBounds).
var latencyBounds = [...]float64{1, 2, 3, 5, 7.5, 10, 15, 25, 35, 50, 75, 100, 150, 250, 350, 500, 750,
	1000, 1500, 2500, 5000, 10000, 30000, 60000}

// maxBackends bounds the addresses a route counts apart. Replicas come and
// go, so when it's reached the old ones are forgotten.
const maxBackends = 128

// counters are one route's, only ever added to.
type counters struct {
	since    time.Time
	requests atomic.Uint64
	err4xx   atomic.Uint64
	err5xx   atomic.Uint64
	inFlight atomic.Int64
	latency  [len(latencyBounds) + 1]atomic.Uint64

	mu       sync.RWMutex
	backends map[string]*backendCounters
}

type backendCounters struct{ requests, err5xx atomic.Uint64 }

// Destruct implements caddy.Destructor.
func (*counters) Destruct() error { return nil }

func (c *counters) backend(address string) *backendCounters {
	c.mu.RLock()
	b := c.backends[address]
	c.mu.RUnlock()
	if b != nil {
		return b
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if b = c.backends[address]; b != nil {
		return b
	}
	if c.backends == nil || len(c.backends) >= maxBackends {
		c.backends = map[string]*backendCounters{}
	}
	b = &backendCounters{}
	c.backends[address] = b
	return b
}

func (c *counters) count(status int, took time.Duration, backend string) {
	c.requests.Add(1)
	switch {
	case status >= 500:
		c.err5xx.Add(1)
	case status >= 400:
		c.err4xx.Add(1)
	}
	ms := float64(took) / float64(time.Millisecond)
	c.latency[sort.SearchFloat64s(latencyBounds[:], ms)].Add(1)
	if backend != "" {
		b := c.backend(backend)
		b.requests.Add(1)
		if status >= 500 {
			b.err5xx.Add(1)
		}
	}
}

// ServeHTTP counts the request when its response starts, so latency is the
// time to the first byte: a download, an event stream or a WebSocket isn't
// slow because it's long.
func (t *Traffic) ServeHTTP(w http.ResponseWriter, r *http.Request, next caddyhttp.Handler) error {
	c := t.counters
	c.inFlight.Add(1)
	defer c.inFlight.Add(-1)
	rec := &recorder{ResponseWriterWrapper: &caddyhttp.ResponseWriterWrapper{ResponseWriter: w}, c: c, r: r, start: time.Now()}
	// Deferred: reverse_proxy panics to cut a connection
	status := http.StatusBadGateway
	defer func() { rec.record(status) }()
	err := next.ServeHTTP(rec, r)
	if err == nil {
		// Nothing written: net/http sends a 200
		status = http.StatusOK
		return nil
	}
	// Caddy answers with the error's status after we return
	status = http.StatusInternalServerError
	var he caddyhttp.HandlerError
	if errors.As(err, &he) && he.StatusCode != 0 {
		status = he.StatusCode
	}
	return err
}

// recorder notes when a response starts and with which status.
type recorder struct {
	*caddyhttp.ResponseWriterWrapper
	c     *counters
	r     *http.Request
	start time.Time
	done  bool
}

func (rec *recorder) record(status int) {
	if rec.done {
		return
	}
	rec.done = true
	backend := ""
	if repl, ok := rec.r.Context().Value(caddy.ReplacerCtxKey).(*caddy.Replacer); ok {
		if v, ok := repl.Get("http.reverse_proxy.upstream.hostport"); ok {
			backend, _ = v.(string)
		}
	}
	rec.c.count(status, time.Since(rec.start), backend)
}

func (rec *recorder) WriteHeader(status int) {
	// 103 Early Hints and the like come before the response; 101 is one
	if status >= 200 || status == http.StatusSwitchingProtocols {
		rec.record(status)
	}
	rec.ResponseWriterWrapper.WriteHeader(status)
}

func (rec *recorder) Write(p []byte) (int, error) {
	rec.record(http.StatusOK)
	return rec.ResponseWriterWrapper.Write(p)
}

// TrafficStatus is a route's counters as GET /docktrine/state reports them.
type TrafficStatus struct {
	// When they started at zero: another time means they started again
	Since    time.Time `json:"since"`
	Requests uint64    `json:"requests"`
	Err4xx   uint64    `json:"errors_4xx"`
	Err5xx   uint64    `json:"errors_5xx"`
	InFlight int64     `json:"in_flight"`
	// Requests per latency bucket (State.LatencyBounds)
	Latency  []uint64                 `json:"latency"`
	Backends map[string]BackendCounts `json:"backends,omitempty"`
}

// BackendCounts are the requests a backend answered.
type BackendCounts struct {
	Requests uint64 `json:"requests"`
	Err5xx   uint64 `json:"errors_5xx"`
}

func (c *counters) status() TrafficStatus {
	s := TrafficStatus{Since: c.since, Requests: c.requests.Load(), Err4xx: c.err4xx.Load(),
		Err5xx: c.err5xx.Load(), InFlight: c.inFlight.Load(), Latency: make([]uint64, len(c.latency))}
	for i := range c.latency {
		s.Latency[i] = c.latency[i].Load()
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.backends) > 0 {
		s.Backends = make(map[string]BackendCounts, len(c.backends))
		for a, b := range c.backends {
			s.Backends[a] = BackendCounts{Requests: b.requests.Load(), Err5xx: b.err5xx.Load()}
		}
	}
	return s
}

// ProxyBackend is a static backend as its route's reverse_proxy sees it.
type ProxyBackend struct {
	Address string `json:"address"`
	// What Caddy goes by. It's also true when nothing checks the backend
	Healthy bool `json:"healthy"`
	// Requests in flight to its address, across routes
	InFlight int `json:"in_flight"`
}

// L4Backend is what caddy-l4 counts for a backend of a tcp or udp route,
// since the config was loaded: connections, or udp sessions.
type L4Backend struct {
	Connections uint64 `json:"connections"`
	Active      int64  `json:"active"`
	// The last active check, if there are any
	Healthy *bool `json:"healthy,omitempty"`
}

// State is everything Docktrine shows about the gateway, in one call.
type State struct {
	// When the running config was loaded, and L4 started at zero
	LoadedAt      time.Time                `json:"loaded_at"`
	LatencyBounds []float64                `json:"latency_bounds_ms"`
	Traffic       map[string]TrafficStatus `json:"traffic"`
	// Static HTTP backends, by route ID
	Proxies map[string][]ProxyBackend `json:"proxies"`
	// By dial address: "10.0.0.2:5432", or "udp/10.0.0.2:27015"
	L4 map[string]L4Backend `json:"l4"`
	// Dynamic routes' lists, as GET /docktrine/upstreams
	Upstreams map[string]RouteStatus `json:"upstreams"`
	// This image has the docktrine_tiers policies: Docktrine only puts
	// backup backends in a config for one that says so
	Tiers bool `json:"tiers"`
	// This image has the docktrine_waf handler and GET /docktrine/waf/events
	WAF bool `json:"waf"`
	// This image takes a virtual patch set in the config (docktrine_patches)
	PatchSets bool `json:"patch_sets"`
	// The version of the set the WAFs run: the config's, or "bundled"
	PatchSet string `json:"patch_set"`
	// This image takes local patches in docktrine_patches and tests
	// patches (POST /docktrine/waf/patch-test); the config's local ones
	LocalPatches  bool     `json:"local_patches"`
	LocalPatchIDs []string `json:"local_patch_ids,omitempty"`
	// This image takes docktrine_patches' detect: the set's patches in
	// their staged rollout, logged only
	StagedPatches bool `json:"staged_patches"`
	// This image has the docktrine_limit handler
	RateLimits bool `json:"rate_limits"`
	// This image has the docktrine_ban handler
	Bans bool `json:"bans"`
	// This image's firewall takes exclusions of a range of rules (to)
	RuleRanges bool `json:"rule_ranges"`
}

func (a *Admin) state(w http.ResponseWriter, r *http.Request) error {
	if r.Method != http.MethodGet {
		return apiError(http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
	}
	st := State{LoadedAt: a.loadedAt, LatencyBounds: latencyBounds[:], Traffic: map[string]TrafficStatus{},
		Proxies: map[string][]ProxyBackend{}, L4: a.l4(), Upstreams: thePool.status(inFlight()), Tiers: true, WAF: true,
		PatchSets: true, PatchSet: bundledVersion, LocalPatches: true, StagedPatches: true, RateLimits: true, Bans: true, RuleRanges: true}
	if app, err := caddy.ActiveContext().AppIfConfigured(PatchSetAppID); err == nil {
		a := app.(*PatchSetApp)
		if a.set != nil {
			st.PatchSet = a.set.version
		}
		for _, e := range a.Local {
			st.LocalPatchIDs = append(st.LocalPatchIDs, e.ID)
		}
	}
	traffic.Range(func(key, value any) bool {
		st.Traffic[key.(string)] = value.(*counters).status()
		return true
	})
	if app, err := caddy.ActiveContext().AppIfConfigured("http"); err == nil {
		if h, ok := app.(*caddyhttp.App); ok {
			for _, srv := range h.Servers {
				proxies(srv.Routes, "", st.Proxies)
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	return writeJSON(w, st)
}

// proxies collects the static backends of every route that counts its
// traffic, which is how a route here is known to be one of Docktrine's.
func proxies(routes caddyhttp.RouteList, id string, out map[string][]ProxyBackend) {
	for _, route := range routes {
		id := id
		for _, h := range route.Handlers {
			switch h := h.(type) {
			case *Traffic:
				id = h.Route
			case *caddyhttp.Subroute:
				proxies(h.Routes, id, out)
			case *reverseproxy.Handler:
				if id == "" {
					continue
				}
				for _, u := range h.Upstreams {
					if u.Host != nil {
						out[id] = addProxy(out[id], ProxyBackend{Address: u.Dial, Healthy: u.Healthy(), InFlight: u.Host.NumRequests()})
					}
				}
			}
		}
	}
}

// addProxy adds a backend once: a route with several hostnames has a proxy
// for each, and each does its own checks.
func addProxy(list []ProxyBackend, b ProxyBackend) []ProxyBackend {
	for i := range list {
		if list[i].Address == b.Address {
			list[i].Healthy = list[i].Healthy && b.Healthy
			return list
		}
	}
	return append(list, b)
}

// l4 reads caddy-l4's metrics for the running config.
func (a *Admin) l4() map[string]L4Backend {
	out := map[string]L4Backend{}
	if a.registry == nil {
		return out
	}
	families, err := a.registry.Gather()
	if err != nil {
		return out
	}
	for _, f := range families {
		name := f.GetName()
		switch name {
		case "caddy_layer4_proxy_connections_total", "caddy_layer4_proxy_active_connections", "caddy_layer4_proxy_upstream_healthy":
		default:
			continue
		}
		for _, m := range f.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() != "upstream" {
					continue
				}
				b := out[l.GetValue()]
				switch name {
				case "caddy_layer4_proxy_connections_total":
					b.Connections = uint64(m.GetCounter().GetValue())
				case "caddy_layer4_proxy_active_connections":
					b.Active = int64(m.GetGauge().GetValue())
				default:
					healthy := m.GetGauge().GetValue() == 1
					b.Healthy = &healthy
				}
				out[l.GetValue()] = b
			}
		}
	}
	return out
}

// Interface guards
var (
	_ caddy.Provisioner           = (*Traffic)(nil)
	_ caddy.CleanerUpper          = (*Traffic)(nil)
	_ caddyhttp.MiddlewareHandler = (*Traffic)(nil)
)
