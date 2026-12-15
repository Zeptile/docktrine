// Package docktrine is the Caddy module that feeds replicated routes their
// backends: Docktrine sets each route's list through the admin socket, the
// module checks every backend's health itself, and reverse_proxy asks it for
// the backends to use on each request. Lists change without a config load,
// so they never close WebSockets, and they stay (in memory and in a state
// file) while Docktrine is down.
//
// Design: "Dynamic upstreams" in docs/roadmap/load-balancer.md.
package docktrine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/caddyserver/caddy/v2"
	"go.uber.org/zap"
)

// Backend is one of a route's backends, as Docktrine sets it.
type Backend struct {
	// host:port
	Address string `json:"address"`
	// Relative share; 0 counts as 1
	Weight int `json:"weight,omitempty"`
	// Takes no new requests; the ones in flight finish
	Draining bool `json:"draining,omitempty"`
}

// Health is how the module checks a route's backends.
type Health struct {
	// GET this path; without one, the check is a TCP dial
	Path string `json:"path,omitempty"`
	// Check this port instead of the backend's
	Port     int            `json:"port,omitempty"`
	Interval caddy.Duration `json:"interval,omitempty"`
	Timeout  caddy.Duration `json:"timeout,omitempty"`
	// Failures in a row before a backend is out, successes before it's in
	Fall int `json:"fall,omitempty"`
	Rise int `json:"rise,omitempty"`
	// A status (200) or a class (2xx, the default)
	Status string `json:"status,omitempty"`
	// The Host header of an HTTP check: a replica's hostname, since its
	// node's Traefik routes by it
	Host string `json:"host,omitempty"`
}

// List is what Docktrine puts for a route.
type List struct {
	// Docktrine's hash of what it sent, handed back by GET so it can tell
	// which lists differ without both sides agreeing on an encoding
	Hash        string    `json:"hash,omitempty"`
	Backends    []Backend `json:"backends"`
	Health      Health    `json:"health"`
	MaxRequests int       `json:"max_requests,omitempty"`
}

// Defaults, the same as Docktrine's for static routes.
const (
	defaultInterval = 2 * time.Second
	defaultTimeout  = 2 * time.Second
	defaultFall     = 2
	defaultRise     = 2
	minInterval     = 250 * time.Millisecond
)

func (h Health) interval() time.Duration {
	if d := time.Duration(h.Interval); d >= minInterval {
		return d
	}
	if h.Interval != 0 {
		return minInterval
	}
	return defaultInterval
}

func (h Health) timeout() time.Duration {
	if h.Timeout > 0 {
		return time.Duration(h.Timeout)
	}
	return defaultTimeout
}

func (h Health) fall() int {
	if h.Fall > 0 {
		return h.Fall
	}
	return defaultFall
}

func (h Health) rise() int {
	if h.Rise > 0 {
		return h.Rise
	}
	return defaultRise
}

// Validate refuses a list the module couldn't use.
func (l *List) Validate() error {
	seen := map[string]bool{}
	for _, b := range l.Backends {
		if b.Address == "" {
			return fmt.Errorf("a backend has no address")
		}
		if seen[b.Address] {
			return fmt.Errorf("backend %s is listed twice", b.Address)
		}
		seen[b.Address] = true
		if b.Weight < 0 {
			return fmt.Errorf("backend %s: weight is negative", b.Address)
		}
	}
	h := l.Health
	if h.Port < 0 || h.Port > 65535 {
		return fmt.Errorf("health port %d is out of range", h.Port)
	}
	if h.Fall < 0 || h.Rise < 0 || h.Interval < 0 || h.Timeout < 0 || l.MaxRequests < 0 {
		return fmt.Errorf("health settings and max_requests can't be negative")
	}
	if h.Status != "" && expect(h.Status) == nil {
		return fmt.Errorf("health status %q is neither a status nor a class like 2xx", h.Status)
	}
	return nil
}

// state is one backend's health and where its checks stand.
type state struct {
	healthy   bool
	passes    int
	fails     int
	checkedAt time.Time
	lastError string
}

// route is a route's list and its backends' health.
type route struct {
	list   List
	health map[string]*state
	// Closed to stop the route's checker
	stop chan struct{}
}

// pool holds every route's list. It's package-level so that lists and
// health survive config loads, which provision new modules.
type pool struct {
	mu     sync.RWMutex
	routes map[string]*route
	file   string
	logger *zap.Logger
	// Serialises writes of the state file
	saveMu sync.Mutex
}

var (
	thePool  = &pool{routes: map[string]*route{}}
	loadOnce sync.Once
)

// statePath is where lists are kept across restarts: $XDG_DATA_HOME/docktrine
// (/data/docktrine in the image), or DOCKTRINE_UPSTREAMS_FILE.
func statePath() string {
	if p := os.Getenv("DOCKTRINE_UPSTREAMS_FILE"); p != "" {
		return p
	}
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "docktrine", "upstreams.json")
	}
	return filepath.Join(filepath.Dir(caddy.AppDataDir()), "docktrine", "upstreams.json")
}

// start loads the state file once per process, the first time any of the
// module's parts is provisioned.
func start() {
	loadOnce.Do(func() {
		p := thePool
		p.logger = caddy.Log().Named("docktrine.upstreams")
		p.file = statePath()
		data, err := os.ReadFile(p.file)
		if os.IsNotExist(err) {
			return
		}
		if err != nil {
			p.logger.Error("reading the upstreams state file", zap.String("file", p.file), zap.Error(err))
			return
		}
		var saved map[string]List
		if err := json.Unmarshal(data, &saved); err != nil {
			p.logger.Error("the upstreams state file isn't valid", zap.String("file", p.file), zap.Error(err))
			return
		}
		for id, l := range saved {
			if err := l.Validate(); err != nil {
				p.logger.Error("skipping a saved list", zap.String("route", id), zap.Error(err))
				continue
			}
			p.set(id, l, false)
		}
		p.logger.Info("loaded upstreams from the state file", zap.String("file", p.file), zap.Int("routes", len(saved)))
	})
}

// set replaces a route's list. Backends it had keep their health; new ones
// start healthy (Docktrine adds a replica once it passed its health gate)
// and are checked at once.
func (p *pool) set(id string, l List, save bool) {
	p.mu.Lock()
	old := p.routes[id]
	r := &route{list: l, health: map[string]*state{}, stop: make(chan struct{})}
	for _, b := range l.Backends {
		if old != nil && old.health[b.Address] != nil {
			s := *old.health[b.Address]
			r.health[b.Address] = &s
		} else {
			r.health[b.Address] = &state{healthy: true}
		}
	}
	if old != nil {
		close(old.stop)
	}
	p.routes[id] = r
	p.mu.Unlock()
	go p.check(id, r)
	if save {
		p.save()
	}
}

// remove drops a route's list, reporting whether it had one.
func (p *pool) remove(id string) bool {
	p.mu.Lock()
	r := p.routes[id]
	if r != nil {
		close(r.stop)
		delete(p.routes, id)
	}
	p.mu.Unlock()
	if r != nil {
		p.save()
	}
	return r != nil
}

// save writes every list to the state file, replacing it whole.
func (p *pool) save() {
	p.saveMu.Lock()
	defer p.saveMu.Unlock()
	p.mu.RLock()
	saved := make(map[string]List, len(p.routes))
	for id, r := range p.routes {
		saved[id] = r.list
	}
	p.mu.RUnlock()
	if p.file == "" {
		return
	}
	data, err := json.MarshalIndent(saved, "", "  ")
	if err == nil {
		err = os.MkdirAll(filepath.Dir(p.file), 0o700)
	}
	if err == nil {
		tmp := p.file + ".tmp"
		if err = os.WriteFile(tmp, data, 0o600); err == nil {
			err = os.Rename(tmp, p.file)
		}
	}
	if err != nil && p.logger != nil {
		p.logger.Error("writing the upstreams state file", zap.String("file", p.file), zap.Error(err))
	}
}

// BackendStatus is a backend as GET reports it.
type BackendStatus struct {
	Backend
	Healthy   bool       `json:"healthy"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	Error     string     `json:"error,omitempty"`
	// Requests in flight to its address, across routes
	InFlight int `json:"in_flight"`
}

// RouteStatus is a route's list as GET reports it.
type RouteStatus struct {
	Hash        string          `json:"hash,omitempty"`
	Backends    []BackendStatus `json:"backends"`
	Health      Health          `json:"health"`
	MaxRequests int             `json:"max_requests,omitempty"`
}

// status reports every route; inFlight maps addresses to requests.
func (p *pool) status(inFlight map[string]int) map[string]RouteStatus {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make(map[string]RouteStatus, len(p.routes))
	for id, r := range p.routes {
		rs := RouteStatus{Hash: r.list.Hash, Health: r.list.Health, MaxRequests: r.list.MaxRequests, Backends: []BackendStatus{}}
		for _, b := range r.list.Backends {
			s := r.health[b.Address]
			bs := BackendStatus{Backend: b, Healthy: s.healthy, Error: s.lastError, InFlight: inFlight[b.Address]}
			if !s.checkedAt.IsZero() {
				t := s.checkedAt
				bs.CheckedAt = &t
			}
			rs.Backends = append(rs.Backends, bs)
		}
		out[id] = rs
	}
	return out
}

// candidates returns the backends a request may use, with their weights:
// the healthy ones that aren't draining. With none of those it fails open,
// to every backend that isn't draining, then to every backend: Caddy's
// passive checks and retries still apply, and a guess beats a certain 502.
func (p *pool) candidates(id string) (List, []Backend) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	r := p.routes[id]
	if r == nil {
		return List{}, nil
	}
	var healthy, live []Backend
	for _, b := range r.list.Backends {
		if b.Draining {
			continue
		}
		live = append(live, b)
		if r.health[b.Address].healthy {
			healthy = append(healthy, b)
		}
	}
	switch {
	case len(healthy) > 0:
		return r.list, healthy
	case len(live) > 0:
		return r.list, live
	}
	return r.list, append([]Backend(nil), r.list.Backends...)
}

// routeIDs lists the routes, sorted, for logs and tests.
func (p *pool) routeIDs() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	ids := make([]string, 0, len(p.routes))
	for id := range p.routes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
