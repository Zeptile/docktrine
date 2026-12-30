package docktrine

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp/reverseproxy"
	"github.com/prometheus/client_golang/prometheus"
)

func init() {
	caddy.RegisterModule(Upstreams{})
	caddy.RegisterModule(Admin{})
}

// Upstreams is the upstream source of a replicated route:
//
//	"dynamic_upstreams": {"source": "docktrine", "route": "12"}
//
// It returns the route's healthy backends that aren't draining. Weights
// are applied by repetition: a backend of weight 3 is in the list three
// times, interleaved, so round robin, least_conn, random and first all
// share requests by weight without a policy of our own. Sticky routes set
// all_backends: each backend once, since their policies hash the list.
type Upstreams struct {
	// The route's ID in Docktrine
	Route string `json:"route"`
	// Each healthy backend once, ignoring weights
	AllBackends bool `json:"all_backends,omitempty"`
}

// CaddyModule returns the module's information.
func (Upstreams) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "http.reverse_proxy.upstreams.docktrine",
		New: func() caddy.Module { return new(Upstreams) },
	}
}

// Provision loads the state file the first time.
func (u *Upstreams) Provision(caddy.Context) error {
	if u.Route == "" {
		return fmt.Errorf("docktrine upstreams: route is required")
	}
	start()
	return nil
}

// GetUpstreams returns the backends this request may use. A route with no
// list yet has none (Caddy answers 502).
func (u *Upstreams) GetUpstreams(*http.Request) ([]*reverseproxy.Upstream, error) {
	list, backends := thePool.candidates(u.Route)
	if !u.AllBackends {
		backends = repeat(backends)
	}
	out := make([]*reverseproxy.Upstream, len(backends))
	for i, b := range backends {
		out[i] = &reverseproxy.Upstream{Dial: b.Address, MaxRequests: list.MaxRequests}
	}
	return out, nil
}

// maxRepeated bounds the list repetition makes; weights are scaled down to
// fit, keeping their order.
const maxRepeated = 64

// repeat lists each backend weight times (weights divided by their
// greatest common divisor), in smooth weighted round robin order: with 3,
// 1 and 1, a a b a c rather than a a a b c, so a run of requests never
// piles onto one backend.
func repeat(backends []Backend) []Backend {
	if len(backends) < 2 {
		return backends
	}
	ws := make([]int, len(backends))
	g, sum := 0, 0
	for i, b := range backends {
		ws[i] = weight(b)
		g = gcd(g, ws[i])
	}
	for i := range ws {
		ws[i] /= g
		sum += ws[i]
	}
	if sum == len(backends) {
		return backends
	}
	if sum > maxRepeated {
		scaled := 0
		for i := range ws {
			ws[i] = max(1, ws[i]*maxRepeated/sum)
			scaled += ws[i]
		}
		sum = scaled
	}
	out := make([]Backend, 0, sum)
	current := make([]int, len(ws))
	for range sum {
		best := 0
		for i := range ws {
			current[i] += ws[i]
			if current[i] > current[best] {
				best = i
			}
		}
		current[best] -= sum
		out = append(out, backends[best])
	}
	return out
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func weight(b Backend) int {
	if b.Weight <= 0 {
		return 1
	}
	return b.Weight
}

// Admin adds the module's endpoints to Caddy's admin API, on the socket
// only. None of them loads a config:
//
//	GET    /docktrine/upstreams          every route's list, health and hash
//	PUT    /docktrine/upstreams/<route>  sets a route's list (a List)
//	DELETE /docktrine/upstreams/<route>  drops it
//	GET    /docktrine/state              health and traffic of every route (State)
//	GET    /docktrine/waf/events         the firewall's latest events (EventPage)
//	POST   /docktrine/waf/patch-test     what requests get from one virtual patch (patchtest.go)
//	POST   /docktrine/waf/check          what they get from a route's firewall (wafcheck.go)
//	GET    /docktrine/bans               the banned visitors (ban.go); PUT and DELETE change them
//	GET    /docktrine/private            every private route's devices (private.go)
//	PUT    /docktrine/private/<route>    sets them (a PrivateList)
//	DELETE /docktrine/private/<route>    drops them
type Admin struct {
	// The running config's metrics, and when it was loaded
	registry *prometheus.Registry
	loadedAt time.Time
}

// CaddyModule returns the module's information.
func (Admin) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "admin.api.docktrine",
		New: func() caddy.Module { return new(Admin) },
	}
}

// Provision loads the state file the first time, so a gateway restarted
// while Docktrine is down routes with its last lists.
func (a *Admin) Provision(ctx caddy.Context) error {
	a.registry, a.loadedAt = ctx.GetMetricsRegistry(), time.Now()
	start()
	startPrivate()
	return nil
}

// Routes returns the admin endpoints.
func (a *Admin) Routes() []caddy.AdminRoute {
	return []caddy.AdminRoute{
		{Pattern: "/docktrine/upstreams", Handler: caddy.AdminHandlerFunc(a.list)},
		{Pattern: "/docktrine/upstreams/", Handler: caddy.AdminHandlerFunc(a.route)},
		{Pattern: "/docktrine/state", Handler: caddy.AdminHandlerFunc(a.state)},
		{Pattern: "/docktrine/waf/events", Handler: caddy.AdminHandlerFunc(a.wafEvents)},
		{Pattern: "/docktrine/waf/patch-test", Handler: caddy.AdminHandlerFunc(a.patchTest)},
		{Pattern: "/docktrine/waf/check", Handler: caddy.AdminHandlerFunc(a.wafCheck)},
		{Pattern: "/docktrine/bans", Handler: caddy.AdminHandlerFunc(a.bans)},
		{Pattern: "/docktrine/private", Handler: caddy.AdminHandlerFunc(a.privateList)},
		{Pattern: "/docktrine/private/", Handler: caddy.AdminHandlerFunc(a.privateRoute)},
	}
}

func apiError(code int, err error) error {
	return caddy.APIError{HTTPStatus: code, Err: err}
}

func (a *Admin) list(w http.ResponseWriter, r *http.Request) error {
	if r.Method != http.MethodGet {
		return apiError(http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
	}
	w.Header().Set("Content-Type", "application/json")
	return writeJSON(w, map[string]any{"routes": thePool.status(inFlight())})
}

func writeJSON(w io.Writer, v any) error { return json.NewEncoder(w).Encode(v) }

func (a *Admin) route(w http.ResponseWriter, r *http.Request) error {
	id := strings.TrimPrefix(r.URL.Path, "/docktrine/upstreams/")
	if id == "" || strings.Contains(id, "/") {
		return apiError(http.StatusNotFound, fmt.Errorf("no such route %q", id))
	}
	switch r.Method {
	case http.MethodPut:
		var l List
		dec := json.NewDecoder(io.LimitReader(r.Body, 4<<20))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&l); err != nil {
			return apiError(http.StatusBadRequest, fmt.Errorf("decoding the list: %w", err))
		}
		if err := l.Validate(); err != nil {
			return apiError(http.StatusBadRequest, err)
		}
		if l.Backends == nil {
			l.Backends = []Backend{}
		}
		thePool.set(id, l, true)
		w.WriteHeader(http.StatusNoContent)
		return nil
	case http.MethodDelete:
		thePool.remove(id)
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	return apiError(http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
}

// inFlight asks reverse_proxy's own admin endpoint for each address's
// requests in flight: its host table isn't exported, and a dynamic
// upstream's counter lives there.
func inFlight() map[string]int {
	out := map[string]int{}
	mi, err := caddy.GetModule("admin.api.reverse_proxy")
	if err != nil {
		return out
	}
	router, ok := mi.New().(caddy.AdminRouter)
	if !ok {
		return out
	}
	for _, rt := range router.Routes() {
		if rt.Pattern != "/reverse_proxy/upstreams" {
			continue
		}
		rec := httptest.NewRecorder()
		if err := rt.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/reverse_proxy/upstreams", nil)); err != nil {
			return out
		}
		var hosts []struct {
			Address     string `json:"address"`
			NumRequests int    `json:"num_requests"`
		}
		if json.Unmarshal(rec.Body.Bytes(), &hosts) == nil {
			for _, h := range hosts {
				out[h.Address] = max(out[h.Address], h.NumRequests)
			}
		}
	}
	return out
}

// Interface guards
var (
	_ caddy.Provisioner           = (*Upstreams)(nil)
	_ reverseproxy.UpstreamSource = (*Upstreams)(nil)
	_ caddy.AdminRouter           = (*Admin)(nil)
	_ caddy.Provisioner           = (*Admin)(nil)
)
