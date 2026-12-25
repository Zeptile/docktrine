package gateway

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
)

// Health and traffic, read from the gateway's module every few seconds.
// The module only counts up; this turns two readings into what happened
// between them, keeps the last few minutes in memory and adds the rest to
// the database. It never takes the manager's lock for a reading: a slow
// load mustn't hold up a page that polls.

const (
	// TrafficWindow is how far back a route's live traffic looks
	TrafficWindow = 5 * time.Minute
	trafficEvery  = 10 * time.Second
	trafficSave   = time.Minute
	// A reading this fresh answers a poll, however many people poll
	stateFresh   = 2 * time.Second
	stateTimeout = 5 * time.Second
)

// ErrNoTraffic is a gateway whose image is older than these readings.
var ErrNoTraffic = errors.New("the load balancer's image is too old to report health and traffic: update it to this version's")

// StateAdmin is the part of lb.AdminClient that reads the module's state.
type StateAdmin interface {
	State(ctx context.Context) (*lb.GatewayState, error)
}

type tick struct {
	at     time.Time
	routes map[int64]lb.LiveTraffic
}

type tracker struct {
	// One reading at a time
	reading sync.Mutex
	mu      sync.Mutex
	last    *lb.GatewayState
	err     error
	at      time.Time
	// The last good reading: deltas are from it
	prev  *lb.GatewayState
	since time.Time
	ticks []tick
	// Not in the database yet
	unsaved map[int64]lb.Traffic
}

// detectImage asks the running image whether it can count traffic, use
// backup backends and run the firewall, before a config that tells it to is rendered: an older
// image would refuse all of it. Callers hold m.mu.
func (m *Manager) detectImage(ctx context.Context) {
	sa, ok := m.admin.(StateAdmin)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, stateTimeout)
	defer cancel()
	if st, err := sa.State(ctx); err == nil {
		m.countsTraffic, m.tiers, m.waf, m.patchSets, m.localPatches = true, st.Tiers, st.WAF, st.PatchSets, st.LocalPatches
		m.stagedPatches, m.rateLimits, m.canBan = st.StagedPatches, st.RateLimits, st.Bans
		m.ruleRanges = st.RuleRanges
	} else if lb.NoState(err) {
		m.countsTraffic, m.tiers, m.waf, m.patchSets, m.localPatches = false, false, false, false, false
		m.stagedPatches, m.rateLimits, m.canBan = false, false, false
		m.ruleRanges = false
	}
}

// NoBackups reports whether the gateway's image is known to be too old for
// backup backends, so routes run on their main ones only. It's false while
// the gateway is off or doesn't answer.
func (m *Manager) NoBackups(ctx context.Context) bool { return m.Live(ctx).NoBackups }

// NoWAF reports whether the gateway's image is known to be too old for the
// firewall, so routes run without it. It's false while the gateway is off
// or doesn't answer.
func (m *Manager) NoWAF(ctx context.Context) bool { return m.Live(ctx).NoWAF }

// NoRateLimits reports whether the gateway's image is known to be too old
// for rate limits, so routes run without theirs. It's false while the
// gateway is off or doesn't answer.
func (m *Manager) NoRateLimits(ctx context.Context) bool { return m.Live(ctx).NoRateLimits }

// RunTraffic reads the gateway's traffic and firewall events every few
// seconds while it's on, until ctx is done.
func (m *Manager) RunTraffic(ctx context.Context) {
	t := time.NewTicker(trafficEvery)
	defer t.Stop()
	saved := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		live := m.Live(ctx)
		if _, err := m.pollEvents(ctx, live); err != nil && ctx.Err() == nil {
			logger.Warn("Load balancer: reading firewall events: " + err.Error())
		}
		if err := m.SyncBans(ctx); err != nil && ctx.Err() == nil {
			logger.Warn("Load balancer: bans: " + err.Error())
		}
		if time.Since(saved) >= trafficSave {
			saved = time.Now()
			if err := m.db.PruneBans(saved); err != nil {
				logger.Warn("Load balancer: pruning bans: " + err.Error())
			}
			if err := m.saveTraffic(saved); err != nil {
				logger.Warn("Load balancer: recording traffic: " + err.Error())
			}
			if err := m.pruneEvents(saved); err != nil {
				logger.Warn("Load balancer: pruning firewall events: " + err.Error())
			}
			if err := m.wafAlerts(saved); err != nil {
				logger.Warn("Load balancer: firewall alerts: " + err.Error())
			}
		}
	}
}

func (m *Manager) saveTraffic(now time.Time) error {
	t := &m.traffic
	t.mu.Lock()
	unsaved := t.unsaved
	t.unsaved = nil
	t.mu.Unlock()
	return m.db.AddRouteTraffic(now, unsaved)
}

// Live returns the gateway's state, reading it unless the last reading is
// fresh.
func (m *Manager) Live(ctx context.Context) lb.LiveState {
	t := &m.traffic
	t.reading.Lock()
	defer t.reading.Unlock()
	if time.Since(t.at) >= stateFresh {
		m.read(ctx)
	}
	return t.live(time.Now())
}

func (m *Manager) read(ctx context.Context) {
	t := &m.traffic
	st, routes, err := m.readState(ctx)
	if errors.Is(err, context.Canceled) {
		// Whoever asked left: nothing learned about the gateway
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.last, t.err, t.at = st, err, time.Now()
	if st != nil {
		t.add(st, routes, t.at)
	}
}

func (m *Manager) readState(ctx context.Context) (*lb.GatewayState, []lb.Route, error) {
	s, err := m.db.GetLBSettings()
	if err != nil {
		return nil, nil, err
	}
	if !s.Active() {
		return nil, nil, ErrOff
	}
	sa, ok := m.admin.(StateAdmin)
	if !ok {
		return nil, nil, ErrNoTraffic
	}
	ctx, cancel := context.WithTimeout(ctx, stateTimeout)
	defer cancel()
	st, err := sa.State(ctx)
	if lb.NoState(err) {
		return nil, nil, ErrNoTraffic
	} else if err != nil {
		return nil, nil, err
	}
	// caddy-l4 counts by backend: its counts go to the route that has it
	routes, err := m.db.ListLBRoutes()
	return st, routes, err
}

// add records what happened since the reading before. The first one only
// says where the counters stand.
func (t *tracker) add(st *lb.GatewayState, routes []lb.Route, now time.Time) {
	prev := t.prev
	t.prev = st
	if prev == nil {
		t.since = now
		return
	}
	k := tick{at: now, routes: map[int64]lb.LiveTraffic{}}
	var all lb.Traffic
	for key, c := range st.Traffic {
		id, err := strconv.ParseInt(key, 10, 64)
		if err != nil {
			continue
		}
		p := prev.Traffic[key]
		if !p.Since.Equal(c.Since) {
			// Caddy restarted, or the route is new: from zero
			p = lb.RouteCounters{}
		}
		d := lb.LiveTraffic{Traffic: lb.Traffic{Requests: since(c.Requests, p.Requests),
			Err4xx: since(c.Err4xx, p.Err4xx), Err5xx: since(c.Err5xx, p.Err5xx)}}
		if d.Requests == 0 {
			continue
		}
		if slices.Equal(st.LatencyBounds, lb.LatencyBounds) {
			d.Latency = make(lb.Histogram, len(c.Latency))
			for i, n := range c.Latency {
				if i < len(p.Latency) {
					n = since(n, p.Latency[i])
				}
				d.Latency[i] = n
			}
		}
		for a, b := range c.Backends {
			pb := p.Backends[a]
			if n := since(b.Requests, pb.Requests); n > 0 {
				if d.Backends == nil {
					d.Backends = map[string]lb.BackendCounts{}
				}
				d.Backends[a] = lb.BackendCounts{Requests: n, Err5xx: since(b.Err5xx, pb.Err5xx)}
			}
		}
		k.routes[id] = d
		all.Add(d.Traffic)
	}

	for id, backends := range l4Backends(routes) {
		var d lb.LiveTraffic
		for _, b := range backends {
			c, p := st.L4[b.dial].Connections, prev.L4[b.dial].Connections
			if !st.LoadedAt.Equal(prev.LoadedAt) {
				// caddy-l4 starts again with every config
				p = 0
			}
			if n := since(c, p); n > 0 {
				if d.Backends == nil {
					d.Backends = map[string]lb.BackendCounts{}
				}
				d.Connections += n
				d.Backends[b.address] = lb.BackendCounts{Requests: n}
			}
		}
		if d.Connections > 0 {
			k.routes[id] = d
		}
	}

	if t.unsaved == nil {
		t.unsaved = map[int64]lb.Traffic{}
	}
	for id, d := range k.routes {
		u := t.unsaved[id]
		u.Add(d.Traffic)
		t.unsaved[id] = u
	}
	u := t.unsaved[database.AllRoutes]
	u.Add(all)
	t.unsaved[database.AllRoutes] = u

	t.ticks = append(t.ticks, k)
	t.ticks = slices.DeleteFunc(t.ticks, func(k tick) bool { return now.Sub(k.at) >= TrafficWindow })
}

// since is a counter's growth; a smaller count means it started again.
func since(now, before uint64) uint64 {
	if now < before {
		return now
	}
	return now - before
}

type l4Backend struct{ address, dial string }

// l4Backends are the backends of the enabled tcp and udp routes that only
// one of them has: caddy-l4 counts by address, so a shared one can't be
// told apart.
func l4Backends(routes []lb.Route) map[int64][]l4Backend {
	shared := lb.SharedL4(routes)
	out := map[int64][]l4Backend{}
	for _, r := range routes {
		if !r.Enabled || r.Kind != lb.KindTCP && r.Kind != lb.KindUDP || shared[r.ID] {
			continue
		}
		for _, b := range r.Backends {
			out[r.ID] = append(out[r.ID], l4Backend{b.Address, lb.L4Dial(r.Kind, b.Address)})
		}
	}
	return out
}

func (t *tracker) live(now time.Time) lb.LiveState {
	t.mu.Lock()
	defer t.mu.Unlock()
	l := lb.LiveState{State: t.last, Err: t.err, At: t.at, Routes: map[int64]lb.LiveTraffic{}}
	if t.last != nil {
		l.NoBackups, l.NoWAF, l.NoRateLimits, l.NoBans = !t.last.Tiers, !t.last.WAF, !t.last.RateLimits, !t.last.Bans
	} else {
		l.NoBackups = errors.Is(t.err, ErrNoTraffic)
		l.NoWAF, l.NoRateLimits, l.NoBans = l.NoBackups, l.NoBackups, l.NoBackups
	}
	if !t.since.IsZero() {
		l.Window = min(now.Sub(t.since), TrafficWindow)
	}
	for _, k := range t.ticks {
		if now.Sub(k.at) >= TrafficWindow {
			continue
		}
		for id, d := range k.routes {
			r := l.Routes[id]
			r.Add(d.Traffic)
			for a, b := range d.Backends {
				if r.Backends == nil {
					r.Backends = map[string]lb.BackendCounts{}
				}
				c := r.Backends[a]
				r.Backends[a] = lb.BackendCounts{Requests: c.Requests + b.Requests, Err5xx: c.Err5xx + b.Err5xx}
			}
			l.Routes[id] = r
		}
	}
	return l
}
