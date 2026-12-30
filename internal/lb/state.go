package lb

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"
)

// What the gateway says about its routes: each backend's health and what
// was counted, read from the docktrine module (lb/docktrine/traffic.go)
// in one call over the admin socket. Design: "Health and traffic" in
// docs/roadmap/load-balancer.md.

// TrafficHandler is the module's name in a route's handlers.
const TrafficHandler = "docktrine_traffic"

// LatencyBounds are the upper bounds of the module's latency buckets, in
// milliseconds; the last bucket has none.
var LatencyBounds = []float64{1, 2, 3, 5, 7.5, 10, 15, 25, 35, 50, 75, 100, 150, 250, 350, 500, 750,
	1000, 1500, 2500, 5000, 10000, 30000, 60000}

// GatewayState is the module's answer.
type GatewayState struct {
	LoadedAt      time.Time                 `json:"loaded_at"`
	LatencyBounds []float64                 `json:"latency_bounds_ms"`
	Traffic       map[string]RouteCounters  `json:"traffic"`
	Proxies       map[string][]ProxyBackend `json:"proxies"`
	// By dial address: "10.0.0.2:5432", or "udp/10.0.0.2:27015"
	L4        map[string]L4Counters     `json:"l4"`
	Upstreams map[string]UpstreamStatus `json:"upstreams"`
	// The image has TiersPolicy; older ones don't say
	Tiers bool `json:"tiers"`
	// The image has the firewall (docktrine_waf); older ones don't say
	WAF bool `json:"waf"`
	// The image takes a virtual patch set in the config
	// (docktrine_patches), and the version its WAFs run: "bundled" for
	// the image's own
	PatchSets bool   `json:"patch_sets"`
	PatchSet  string `json:"patch_set"`
	// The image takes local patches and tests patches
	// (POST /docktrine/waf/patch-test), and the config's local patches
	LocalPatches  bool     `json:"local_patches"`
	LocalPatchIDs []string `json:"local_patch_ids,omitempty"`
	// The image takes docktrine_patches' detect: official patches in
	// their staged rollout, logged only
	StagedPatches bool `json:"staged_patches"`
	// The image has rate limits (docktrine_limit); older ones don't say
	RateLimits bool `json:"rate_limits"`
	// The image has bans (docktrine_ban); older ones don't say
	Bans bool `json:"bans"`
	// The image's firewall takes exclusions of a range of rules; older ones
	// don't say
	RuleRanges bool `json:"rule_ranges"`
	// The image checks requests (POST /docktrine/waf/check); older ones
	// don't say
	WAFChecks bool `json:"waf_checks"`
}

// RouteCounters are an HTTP route's, since Since.
type RouteCounters struct {
	Since    time.Time                `json:"since"`
	Requests uint64                   `json:"requests"`
	Err4xx   uint64                   `json:"errors_4xx"`
	Err5xx   uint64                   `json:"errors_5xx"`
	InFlight int                      `json:"in_flight"`
	Latency  []uint64                 `json:"latency"`
	Backends map[string]BackendCounts `json:"backends"`
}

// BackendCounts are the requests one backend answered.
type BackendCounts struct {
	Requests uint64 `json:"requests"`
	Err5xx   uint64 `json:"errors_5xx"`
}

// ProxyBackend is a static HTTP backend as Caddy sees it. Healthy is also
// true when nothing checks it.
type ProxyBackend struct {
	Address  string `json:"address"`
	Healthy  bool   `json:"healthy"`
	InFlight int    `json:"in_flight"`
}

// L4Counters are what caddy-l4 counts per backend since the config was
// loaded: connections, or udp sessions.
type L4Counters struct {
	Connections uint64 `json:"connections"`
	Active      int    `json:"active"`
	// The last active check, nil when there are none
	Healthy *bool `json:"healthy"`
}

// State reads the gateway's state.
func (c *AdminClient) State(ctx context.Context) (*GatewayState, error) {
	data, err := c.do(ctx, http.MethodGet, "/docktrine/state", nil)
	if err != nil {
		return nil, err
	}
	var s GatewayState
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// NoState reports whether err is a gateway image from before State.
func NoState(err error) bool {
	var ae *AdminError
	return errors.As(err, &ae) && ae.Status == http.StatusNotFound
}

// L4Dial is a backend's key in GatewayState.L4.
func L4Dial(kind, address string) string {
	if kind == KindUDP {
		return "udp/" + address
	}
	return address
}

// Traffic is what a route did over some time. For tcp and udp routes it
// only has Connections (udp: sessions); for http ones, the rest.
type Traffic struct {
	Requests    uint64
	Err4xx      uint64
	Err5xx      uint64
	Connections uint64
	// Requests per LatencyBounds bucket
	Latency Histogram
}

// Empty reports whether nothing happened.
func (t Traffic) Empty() bool { return t.Requests == 0 && t.Connections == 0 }

// Add adds another stretch of time.
func (t *Traffic) Add(o Traffic) {
	t.Requests += o.Requests
	t.Err4xx += o.Err4xx
	t.Err5xx += o.Err5xx
	t.Connections += o.Connections
	t.Latency = t.Latency.Add(o.Latency)
}

// Histogram is requests per latency bucket; nil is none.
type Histogram []uint64

// Add returns the two together.
func (h Histogram) Add(o Histogram) Histogram {
	out := slices.Clone(h)
	if len(o) > len(out) {
		out = append(out, make(Histogram, len(o)-len(out))...)
	}
	for i, n := range o {
		out[i] += n
	}
	return out
}

// Quantile estimates the latency that share q of requests stayed under,
// in milliseconds, spreading each bucket's requests evenly over it. It's
// nil with no requests.
func (h Histogram) Quantile(q float64) *float64 {
	var total uint64
	for _, n := range h {
		total += n
	}
	if total == 0 {
		return nil
	}
	rank, seen := q*float64(total), 0.0
	for i, n := range h {
		if n == 0 || seen+float64(n) < rank {
			seen += float64(n)
			continue
		}
		low := 0.0
		if i > 0 {
			low = LatencyBounds[min(i, len(LatencyBounds))-1]
		}
		v := low
		if i < len(LatencyBounds) {
			v += (LatencyBounds[i] - low) * (rank - seen) / float64(n)
		}
		return &v
	}
	last := LatencyBounds[len(LatencyBounds)-1]
	return &last
}

// Pack is the histogram as bytes for the database: varints, with the empty
// buckets at the end left out.
func (h Histogram) Pack() []byte {
	end := len(h)
	for end > 0 && h[end-1] == 0 {
		end--
	}
	out := []byte{}
	for _, n := range h[:end] {
		out = binary.AppendUvarint(out, n)
	}
	return out
}

// UnpackHistogram reads Pack's bytes.
func UnpackHistogram(b []byte) Histogram {
	var h Histogram
	for len(b) > 0 && len(h) <= len(LatencyBounds) {
		n, size := binary.Uvarint(b)
		if size <= 0 {
			break
		}
		h, b = append(h, n), b[size:]
	}
	return h
}

// LiveTraffic is a route's traffic over the window, and its backends'.
type LiveTraffic struct {
	Traffic
	Backends map[string]BackendCounts
}

// LiveState is the last reading, with the traffic of the window.
type LiveState struct {
	// nil when there's none to go by; Err says why
	State *GatewayState
	Err   error
	At    time.Time
	// The gateway answered, and its image is too old for backup backends:
	// routes run on their main ones
	NoBackups bool
	// The gateway answered, and its image has no firewall: routes run
	// without it
	NoWAF bool
	// The gateway answered, and its image has no rate limits: routes run
	// without theirs
	NoRateLimits bool
	// The gateway answered, and its image has no bans: nobody is banned
	NoBans bool
	// How much of the window was measured: less just after a start
	Window time.Duration
	Routes map[int64]LiveTraffic
}

// SharedL4 are the enabled tcp and udp routes with a backend another one
// has too, by ID: their connections aren't measured.
func SharedL4(routes []Route) map[int64]bool {
	users := map[string][]int64{}
	for _, r := range routes {
		if !r.Enabled || r.Kind != KindTCP && r.Kind != KindUDP {
			continue
		}
		for _, b := range r.Backends {
			dial := L4Dial(r.Kind, b.Address)
			users[dial] = append(users[dial], r.ID)
		}
	}
	out := map[int64]bool{}
	for _, ids := range users {
		if len(ids) > 1 {
			for _, id := range ids {
				out[id] = true
			}
		}
	}
	return out
}
