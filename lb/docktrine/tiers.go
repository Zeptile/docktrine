package docktrine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp/reverseproxy"
	"github.com/mholt/caddy-l4/layer4"
	"github.com/mholt/caddy-l4/modules/l4proxy"
)

func init() {
	caddy.RegisterModule(new(HTTPTiers))
	caddy.RegisterModule(new(L4Tiers))
}

// HTTPTiers shares requests over a route's main upstreams, and uses its
// backups only when every main one is down:
//
//	"selection_policy": {"policy": "docktrine_tiers", "main": 2, "inner": {"policy": "round_robin"}}
//
// The main upstreams come first in the route's list. The inner policy sees
// one tier at a time, so it can't be one that counts on positions in the
// whole list (weights).
type HTTPTiers struct {
	// How many upstreams are main; the rest are backups
	Main int `json:"main"`
	// The policy that picks within a tier
	InnerRaw json.RawMessage `json:"inner" caddy:"namespace=http.reverse_proxy.selection_policies inline_key=policy"`

	// One each, so that the tiers keep their own counters
	main, backup reverseproxy.Selector
}

// CaddyModule returns the module's information.
func (*HTTPTiers) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "http.reverse_proxy.selection_policies.docktrine_tiers",
		New: func() caddy.Module { return new(HTTPTiers) },
	}
}

// Provision loads the inner policy, once per tier.
func (t *HTTPTiers) Provision(ctx caddy.Context) error {
	var err error
	t.main, t.backup, err = loadTiers[reverseproxy.Selector](ctx, t, &t.InnerRaw)
	return err
}

// Validate refuses a route without a main upstream.
func (t *HTTPTiers) Validate() error { return validateMain(t.Main) }

// Select returns a main upstream, or a backup if every main one is down.
// Main ones that are only at max_requests aren't down: then there's none,
// as without backups.
func (t *HTTPTiers) Select(pool reverseproxy.UpstreamPool, r *http.Request, w http.ResponseWriter) *reverseproxy.Upstream {
	n := min(t.Main, len(pool))
	if u := selectHTTP(t.main, pool[:n], r, w); u != nil {
		return u
	}
	for _, u := range pool[:n] {
		if u.Healthy() {
			return nil
		}
	}
	return selectHTTP(t.backup, pool[n:], r, w)
}

// selectHTTP asks a policy for an upstream. Under load, round_robin can miss
// the only available one (other requests move its counter between its tries),
// so "none" is checked.
func selectHTTP(p reverseproxy.Selector, tier reverseproxy.UpstreamPool, r *http.Request, w http.ResponseWriter) *reverseproxy.Upstream {
	if u := p.Select(tier, r, w); u != nil {
		return u
	}
	return reverseproxy.FirstSelection{}.Select(tier, r, w)
}

// L4Tiers is HTTPTiers for caddy-l4's proxy:
//
//	"selection": {"policy": "docktrine_tiers", "main": 2, "inner": {"policy": "round_robin"}}
//
// caddy-l4 doesn't export whether an upstream is down or full, so main
// upstreams at max_connections count as down. Docktrine doesn't set it.
type L4Tiers struct {
	// How many upstreams are main; the rest are backups
	Main int `json:"main"`
	// The policy that picks within a tier
	InnerRaw json.RawMessage `json:"inner" caddy:"namespace=layer4.proxy.selection_policies inline_key=policy"`

	// One each, so that the tiers keep their own counters
	main, backup l4proxy.Selector
	// caddy-l4's round_robin isn't safe for concurrent use: it could miss the
	// only available main upstream, and send a visitor to a backup
	mu sync.Mutex
}

// CaddyModule returns the module's information.
func (*L4Tiers) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "layer4.proxy.selection_policies.docktrine_tiers",
		New: func() caddy.Module { return new(L4Tiers) },
	}
}

// Provision loads the inner policy, once per tier.
func (t *L4Tiers) Provision(ctx caddy.Context) error {
	var err error
	t.main, t.backup, err = loadTiers[l4proxy.Selector](ctx, t, &t.InnerRaw)
	return err
}

// Validate refuses a route without a main upstream, and random_choose:
// caddy-l4 v0.1.3's can panic, which ends the process, when it samples fewer
// upstreams than it has room for (one down, or just by chance).
func (t *L4Tiers) Validate() error {
	if _, ok := t.main.(*l4proxy.RandomChoiceSelection); ok {
		return fmt.Errorf("docktrine_tiers: random_choose can't be the inner policy for TCP")
	}
	return validateMain(t.Main)
}

// Select returns a main upstream, or a backup if no main one is available.
func (t *L4Tiers) Select(pool l4proxy.UpstreamPool, conn *layer4.Connection) *l4proxy.Upstream {
	n := min(t.Main, len(pool))
	t.mu.Lock()
	defer t.mu.Unlock()
	if u := t.main.Select(pool[:n], conn); u != nil {
		return u
	}
	return t.backup.Select(pool[n:], conn)
}

func validateMain(n int) error {
	if n < 1 {
		return fmt.Errorf("docktrine_tiers: main must be at least 1, not %d", n)
	}
	return nil
}

// loadTiers loads a module's InnerRaw twice. LoadModule clears the field, so
// it's put back in between.
func loadTiers[S any](ctx caddy.Context, module any, inner *json.RawMessage) (main, backup S, err error) {
	raw := *inner
	if len(raw) == 0 {
		return main, backup, fmt.Errorf("docktrine_tiers: inner is required")
	}
	for _, tier := range []*S{&main, &backup} {
		*inner = raw
		mod, err := ctx.LoadModule(module, "InnerRaw")
		if err != nil {
			return main, backup, fmt.Errorf("docktrine_tiers: loading the inner policy: %w", err)
		}
		s, ok := mod.(S)
		if !ok {
			return main, backup, fmt.Errorf("docktrine_tiers: %T is not a selection policy", mod)
		}
		*tier = s
	}
	return main, backup, nil
}

// Interface guards
var (
	_ caddy.Provisioner     = (*HTTPTiers)(nil)
	_ caddy.Validator       = (*HTTPTiers)(nil)
	_ reverseproxy.Selector = (*HTTPTiers)(nil)
	_ caddy.Provisioner     = (*L4Tiers)(nil)
	_ caddy.Validator       = (*L4Tiers)(nil)
	_ l4proxy.Selector      = (*L4Tiers)(nil)
)
