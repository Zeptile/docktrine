package lb

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"time"
)

// Dynamic upstreams: a replicated route's backends live in the docktrine
// module in the gateway (lb/docktrine), set through the admin socket, so
// they change without a config load. The config holds the route and its
// options; reverting a config never brings back an old list. Design:
// "Dynamic upstreams" in docs/roadmap/load-balancer.md.

// DynamicSource is the module's name in a route's dynamic_upstreams.
const DynamicSource = "docktrine"

// UpstreamBackend is a backend in a route's list.
type UpstreamBackend struct {
	Address string `json:"address"`
	Weight  int    `json:"weight,omitempty"`
	// Takes no new requests; the ones in flight finish
	Draining bool `json:"draining,omitempty"`
}

// UpstreamList is what Docktrine puts for a route: its backends, the
// module's health checks for them, and its hash of the two.
type UpstreamList struct {
	Hash        string            `json:"hash,omitempty"`
	Backends    []UpstreamBackend `json:"backends"`
	Health      Health            `json:"health"`
	MaxRequests int               `json:"max_requests,omitempty"`
}

// UpstreamListFor is a dynamic route's list: its backends, those in
// draining marked so, and its health settings. Without a health path the
// module dials each backend.
func UpstreamListFor(r *Route, draining map[string]bool) UpstreamList {
	l := UpstreamList{Backends: []UpstreamBackend{}, MaxRequests: r.Options.MaxRequests}
	for _, b := range r.Backends {
		drain := draining[b.Address] || draining[DrainKey(r.ID, b.Address)]
		l.Backends = append(l.Backends, UpstreamBackend{Address: b.Address, Weight: b.Weight, Draining: drain})
	}
	if h := r.Options.Health; h != nil {
		l.Health = *h
	}
	l.Hash = l.hash()
	return l
}

// hash identifies a list by everything but its hash.
func (l UpstreamList) hash() string {
	l.Hash = ""
	data, _ := json.Marshal(l)
	h, _ := Hash(data)
	return h
}

// DrainKey marks one route's backend draining, where the address alone
// would drain every route to it (a node's ingress serves many apps).
func DrainKey(route int64, address string) string {
	return strconv.FormatInt(route, 10) + " " + address
}

// DynamicLists are the lists the gateway should have: one per enabled
// dynamic route, by route ID.
func DynamicLists(routes []Route, draining map[string]bool) map[string]UpstreamList {
	out := map[string]UpstreamList{}
	for i := range routes {
		r := &routes[i]
		if r.Dynamic && r.Enabled && r.Kind == KindHTTP {
			out[strconv.FormatInt(r.ID, 10)] = UpstreamListFor(r, draining)
		}
	}
	return out
}

// UpstreamBackendStatus is a backend as the module reports it.
type UpstreamBackendStatus struct {
	UpstreamBackend
	Healthy   bool       `json:"healthy"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	Error     string     `json:"error,omitempty"`
	// Requests in flight to its address, across routes
	InFlight int `json:"in_flight"`
}

// UpstreamStatus is a route's list as the module reports it.
type UpstreamStatus struct {
	Hash     string                  `json:"hash,omitempty"`
	Backends []UpstreamBackendStatus `json:"backends"`
}

// Upstreams returns every route's list in the gateway, by route ID.
func (c *AdminClient) Upstreams(ctx context.Context) (map[string]UpstreamStatus, error) {
	data, err := c.do(ctx, http.MethodGet, "/docktrine/upstreams", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Routes map[string]UpstreamStatus `json:"routes"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	if out.Routes == nil {
		out.Routes = map[string]UpstreamStatus{}
	}
	return out.Routes, nil
}

// PutUpstreams sets a route's list. Nothing is loaded.
func (c *AdminClient) PutUpstreams(ctx context.Context, route string, l UpstreamList) error {
	data, err := json.Marshal(l)
	if err != nil {
		return err
	}
	_, err = c.do(ctx, http.MethodPut, "/docktrine/upstreams/"+url.PathEscape(route), data)
	return err
}

// DeleteUpstreams drops a route's list.
func (c *AdminClient) DeleteUpstreams(ctx context.Context, route string) error {
	_, err := c.do(ctx, http.MethodDelete, "/docktrine/upstreams/"+url.PathEscape(route), nil)
	return err
}

// SortedRouteIDs returns a map's route IDs in order.
func SortedRouteIDs[V any](m map[string]V) []string {
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
