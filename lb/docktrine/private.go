package docktrine

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"go.uber.org/zap"
)

// Private hostnames (docktrine.yaml's http: { private: true }): a route's
// match has
//
//	"docktrine_private": {"route": "12"}
//
// and the module answers it from the addresses Docktrine sets for the
// route through the admin socket: the devices whose owner may connect to
// the environment. A change of access is a list, never a config load. The
// lists are kept in a state file beside the upstreams', so a gateway that
// restarts while Docktrine is down still lets the same devices in. A route
// without a list matches no one. Design: "Private hostnames" in
// docs/roadmap/private-network.md.

func init() {
	caddy.RegisterModule(PrivateMatcher{})
}

// PrivateList is what Docktrine puts for a private route.
type PrivateList struct {
	// Docktrine's hash of what it sent, handed back by GET
	Hash string `json:"hash,omitempty"`
	// The devices' addresses on the network
	Addresses []string `json:"addresses"`
}

// Validate refuses a list with something other than IP addresses in it.
func (l *PrivateList) Validate() error {
	for _, a := range l.Addresses {
		if _, err := netip.ParseAddr(a); err != nil {
			return fmt.Errorf("%q isn't an IP address", a)
		}
	}
	return nil
}

// privateSet is a route's list as the matcher reads it.
type privateSet struct {
	list  PrivateList
	addrs map[netip.Addr]bool
}

// privateLists holds every private route's list; package-level, like the
// pool, so lists survive config loads.
type privateLists struct {
	mu     sync.RWMutex
	routes map[string]*privateSet
	file   string
	logger *zap.Logger
	saveMu sync.Mutex
}

var (
	thePrivate      = &privateLists{routes: map[string]*privateSet{}}
	privateLoadOnce sync.Once
)

// privatePath is the lists' state file: private.json beside the upstreams'
// state file, or DOCKTRINE_PRIVATE_FILE.
func privatePath() string {
	if p := os.Getenv("DOCKTRINE_PRIVATE_FILE"); p != "" {
		return p
	}
	return filepath.Join(filepath.Dir(statePath()), "private.json")
}

// startPrivate loads the state file once per process.
func startPrivate() {
	privateLoadOnce.Do(func() {
		p := thePrivate
		p.logger = caddy.Log().Named("docktrine.private")
		p.file = privatePath()
		data, err := os.ReadFile(p.file)
		if os.IsNotExist(err) {
			return
		}
		if err != nil {
			p.logger.Error("reading the private hostnames' state file", zap.String("file", p.file), zap.Error(err))
			return
		}
		var saved map[string]PrivateList
		if err := json.Unmarshal(data, &saved); err != nil {
			p.logger.Error("the private hostnames' state file isn't valid", zap.String("file", p.file), zap.Error(err))
			return
		}
		for id, l := range saved {
			if err := l.Validate(); err != nil {
				p.logger.Error("skipping a saved private list", zap.String("route", id), zap.Error(err))
				continue
			}
			p.set(id, l, false)
		}
		p.logger.Info("loaded private hostnames' lists from the state file", zap.String("file", p.file), zap.Int("routes", len(saved)))
	})
}

func (p *privateLists) set(id string, l PrivateList, save bool) {
	if l.Addresses == nil {
		l.Addresses = []string{}
	}
	s := &privateSet{list: l, addrs: map[netip.Addr]bool{}}
	for _, a := range l.Addresses {
		s.addrs[netip.MustParseAddr(a).Unmap()] = true
	}
	p.mu.Lock()
	p.routes[id] = s
	p.mu.Unlock()
	if save {
		p.save()
	}
}

func (p *privateLists) remove(id string) {
	p.mu.Lock()
	_, had := p.routes[id]
	delete(p.routes, id)
	p.mu.Unlock()
	if had {
		p.save()
	}
}

// allows reports whether route id's list has addr.
func (p *privateLists) allows(id string, addr netip.Addr) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	s := p.routes[id]
	return s != nil && s.addrs[addr.Unmap()]
}

func (p *privateLists) all() map[string]PrivateList {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make(map[string]PrivateList, len(p.routes))
	for id, s := range p.routes {
		out[id] = s.list
	}
	return out
}

// save writes every list to the state file, replacing it whole.
func (p *privateLists) save() {
	p.saveMu.Lock()
	defer p.saveMu.Unlock()
	saved := p.all()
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
		p.logger.Error("writing the private hostnames' state file", zap.String("file", p.file), zap.Error(err))
	}
}

// PrivateMatcher matches requests from the addresses in its route's list.
// It reads the connection's own address, never a header: devices come
// straight over the tunnel.
type PrivateMatcher struct {
	// The route's ID in Docktrine
	Route string `json:"route"`
}

// CaddyModule returns the module's information.
func (PrivateMatcher) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "http.matchers.docktrine_private",
		New: func() caddy.Module { return new(PrivateMatcher) },
	}
}

// Provision loads the state file the first time.
func (m *PrivateMatcher) Provision(caddy.Context) error {
	if m.Route == "" {
		return fmt.Errorf("docktrine_private: route is required")
	}
	startPrivate()
	return nil
}

// Match reports whether the request comes from one of the route's devices.
func (m PrivateMatcher) Match(r *http.Request) bool {
	ok, _ := m.MatchWithError(r)
	return ok
}

// MatchWithError is Match, for Caddy's newer matcher interface.
func (m PrivateMatcher) MatchWithError(r *http.Request) (bool, error) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false, nil
	}
	return thePrivate.allows(m.Route, addr), nil
}

// privateRoutes are the admin endpoints:
//
//	GET    /docktrine/private          every route's list
//	PUT    /docktrine/private/<route>  sets a route's list (a PrivateList)
//	DELETE /docktrine/private/<route>  drops it: the route matches no one
func (a *Admin) privateList(w http.ResponseWriter, r *http.Request) error {
	if r.Method != http.MethodGet {
		return apiError(http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
	}
	startPrivate()
	w.Header().Set("Content-Type", "application/json")
	return writeJSON(w, map[string]any{"routes": thePrivate.all()})
}

func (a *Admin) privateRoute(w http.ResponseWriter, r *http.Request) error {
	startPrivate()
	id := strings.TrimPrefix(r.URL.Path, "/docktrine/private/")
	if id == "" || strings.Contains(id, "/") {
		return apiError(http.StatusNotFound, fmt.Errorf("no such route %q", id))
	}
	switch r.Method {
	case http.MethodPut:
		var l PrivateList
		dec := json.NewDecoder(io.LimitReader(r.Body, 4<<20))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&l); err != nil {
			return apiError(http.StatusBadRequest, fmt.Errorf("decoding the list: %w", err))
		}
		if err := l.Validate(); err != nil {
			return apiError(http.StatusBadRequest, err)
		}
		l.Addresses = slices.Clone(l.Addresses)
		thePrivate.set(id, l, true)
		w.WriteHeader(http.StatusNoContent)
		return nil
	case http.MethodDelete:
		thePrivate.remove(id)
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	return apiError(http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
}

// Interface guards
var (
	_ caddy.Provisioner                 = (*PrivateMatcher)(nil)
	_ caddyhttp.RequestMatcherWithError = (*PrivateMatcher)(nil)
)
