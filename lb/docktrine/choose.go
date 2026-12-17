package docktrine

import (
	"fmt"
	"math/rand/v2"

	"github.com/caddyserver/caddy/v2"
	"github.com/mholt/caddy-l4/layer4"
	"github.com/mholt/caddy-l4/modules/l4proxy"
)

func init() {
	caddy.RegisterModule(new(L4RandomChoose))
}

// L4RandomChoose takes a few upstreams at random and picks the one with the
// fewest connections, for TCP and UDP routes:
//
//	"selection": {"policy": "docktrine_random_choose", "choose": 2}
//
// It stands in for caddy-l4 v0.1.3's random_choose, which panics, ending the
// whole gateway, whenever its sample has an empty slot: a backend is down,
// or the reservoir sample just left one. caddy-l4 doesn't export whether an
// upstream is available, so the sample goes to its least_conn, which skips
// the ones that aren't. If none in the sample is, the next few are tried.
type L4RandomChoose struct {
	// How many upstreams to compare; 2 when left out
	Choose int `json:"choose,omitempty"`

	least l4proxy.LeastConnSelection
}

// CaddyModule returns the module's information.
func (*L4RandomChoose) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "layer4.proxy.selection_policies.docktrine_random_choose",
		New: func() caddy.Module { return new(L4RandomChoose) },
	}
}

// Provision sets the default sample size.
func (r *L4RandomChoose) Provision(caddy.Context) error {
	if r.Choose == 0 {
		r.Choose = 2
	}
	return nil
}

// Validate refuses a sample of fewer than two.
func (r *L4RandomChoose) Validate() error {
	if r.Choose < 2 {
		return fmt.Errorf("docktrine_random_choose: choose must be at least 2, not %d", r.Choose)
	}
	return nil
}

// Select returns an available upstream, or nil if none is.
func (r *L4RandomChoose) Select(pool l4proxy.UpstreamPool, conn *layer4.Connection) *l4proxy.Upstream {
	if len(pool) <= r.Choose {
		return r.least.Select(pool, conn)
	}
	shuffled := make(l4proxy.UpstreamPool, len(pool))
	copy(shuffled, pool)
	rand.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
	for start := 0; start < len(shuffled); start += r.Choose {
		end := min(start+r.Choose, len(shuffled))
		if u := r.least.Select(shuffled[start:end], conn); u != nil {
			return u
		}
	}
	return nil
}

// Interface guards
var (
	_ caddy.Provisioner = (*L4RandomChoose)(nil)
	_ caddy.Validator   = (*L4RandomChoose)(nil)
	_ l4proxy.Selector  = (*L4RandomChoose)(nil)
)
