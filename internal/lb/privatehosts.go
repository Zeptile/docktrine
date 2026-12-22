package lb

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Private hostnames (docktrine.yaml's http: { private: true }): an
// environment's generated HTTP route with Options.Private matches only
// requests from the devices whose owner may connect to the environment.
// The docktrine module's docktrine_private matcher holds their addresses,
// set through the admin socket like dynamic upstreams, so a change of
// access never loads a config. Everyone else gets what a hostname with no
// route gets. Design: "Private hostnames" in docs/roadmap/private-network.md.

// PrivateMatcher is the module's matcher in a private route's match.
const PrivateMatcher = "docktrine_private"

// PrivateList is what Docktrine puts for a private route: the addresses
// of the devices that may open it, sorted, and its hash.
type PrivateList struct {
	Hash      string   `json:"hash,omitempty"`
	Addresses []string `json:"addresses"`
}

// IsPrivateHTTP reports whether r is a private hostnames' route.
func (r *Route) IsPrivateHTTP() bool {
	return r.Kind == KindHTTP && r.Options.Private
}

// PrivateLists are the lists the gateway should have: one per enabled
// private HTTP route, by route ID, from devices (the addresses of the
// devices that may connect, by environment ID). A route whose environment
// no device may reach gets an empty list: it matches no one.
func PrivateLists(routes []Route, devices map[int64][]string) map[string]PrivateList {
	out := map[string]PrivateList{}
	for i := range routes {
		r := &routes[i]
		if !r.Enabled || !r.IsPrivateHTTP() {
			continue
		}
		l := PrivateList{Addresses: []string{}}
		if r.EnvironmentID != nil {
			for _, a := range devices[*r.EnvironmentID] {
				if !slices.Contains(l.Addresses, a) {
					l.Addresses = append(l.Addresses, a)
				}
			}
		}
		slices.SortFunc(l.Addresses, func(a, b string) int {
			x, errx := netip.ParseAddr(a)
			y, erry := netip.ParseAddr(b)
			if errx != nil || erry != nil {
				return strings.Compare(a, b)
			}
			return x.Compare(y)
		})
		l.Hash = l.hash()
		out[strconv.FormatInt(r.ID, 10)] = l
	}
	return out
}

func (l PrivateList) hash() string {
	l.Hash = ""
	data, _ := json.Marshal(l)
	h, _ := Hash(data)
	return h
}

// PrivateRoutes returns every private route's list in the gateway, by
// route ID.
func (c *AdminClient) PrivateRoutes(ctx context.Context) (map[string]PrivateList, error) {
	data, err := c.do(ctx, http.MethodGet, "/docktrine/private", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Routes map[string]PrivateList `json:"routes"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	if out.Routes == nil {
		out.Routes = map[string]PrivateList{}
	}
	return out.Routes, nil
}

// PutPrivate sets a private route's devices. Nothing is loaded.
func (c *AdminClient) PutPrivate(ctx context.Context, route string, l PrivateList) error {
	data, err := json.Marshal(l)
	if err != nil {
		return err
	}
	_, err = c.do(ctx, http.MethodPut, "/docktrine/private/"+url.PathEscape(route), data)
	return err
}

// DeletePrivate drops a private route's list.
func (c *AdminClient) DeletePrivate(ctx context.Context, route string) error {
	_, err := c.do(ctx, http.MethodDelete, "/docktrine/private/"+url.PathEscape(route), nil)
	return err
}
