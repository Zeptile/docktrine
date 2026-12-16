package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
)

// Dynamic upstreams: each replicated route's backends are set in the
// gateway's docktrine module, not in the config. Every reconcile compares
// the module's hashes with the lists the routes make and puts back what
// differs, so a gateway that restarted or missed a change catches up, and
// a list change never loads a config. Design: "Dynamic upstreams".

// UpstreamAdmin is the part of lb.AdminClient that sets the module's lists.
// An Admin without it (tests' fakes) has no dynamic routes.
type UpstreamAdmin interface {
	Upstreams(ctx context.Context) (map[string]lb.UpstreamStatus, error)
	PutUpstreams(ctx context.Context, route string, l lb.UpstreamList) error
	DeleteUpstreams(ctx context.Context, route string) error
}

// UpstreamsStatus is what the module last reported: every dynamic route's
// backends and their health, by route ID.
type UpstreamsStatus struct {
	Routes    map[string]lb.UpstreamStatus `json:"routes"`
	CheckedAt time.Time                    `json:"checked_at"`
	Error     string                       `json:"error,omitempty"`
}

// SetRoutes changes the routes before they're rendered and their lists
// set: step 5 marks generated routes of replicated environments Dynamic
// and fills their backends from the replica rows. nil leaves them as
// stored.
func (m *Manager) SetRoutes(prepare func([]lb.Route) ([]lb.Route, error)) { m.prepareRoutes = prepare }

// SetDraining says which backend addresses are draining (step 5's
// deploys); nil means none.
func (m *Manager) SetDraining(draining func() map[string]bool) { m.draining = draining }

// SetUpstreamsHook is called with what the module reported after each
// sync: step 5 copies each replica's health into its row.
func (m *Manager) SetUpstreamsHook(hook func(map[string]lb.UpstreamStatus)) { m.onUpstreams = hook }

// UpstreamRoutes is every dynamic route's list as the module last
// reported it, by route ID (deploy.UpstreamReader).
func (m *Manager) UpstreamRoutes() map[string]lb.UpstreamStatus {
	return m.Upstreams().Routes
}

// routes lists the routes to render: the system ones only in safe mode.
func (m *Manager) routes(safe bool) ([]lb.Route, error) {
	var routes []lb.Route
	var err error
	if safe {
		routes, err = m.db.ListLBSystemRoutes()
	} else {
		routes, err = m.db.ListLBRoutes()
	}
	if err != nil || m.prepareRoutes == nil {
		return routes, err
	}
	return m.prepareRoutes(routes)
}

// syncUpstreams puts the lists the routes make into the module, and drops
// the ones it has for routes that are gone or no longer dynamic. It runs
// whatever config the instance runs (a reverted one too): backends always
// follow the routes. Callers hold m.mu.
func (m *Manager) syncUpstreams(ctx context.Context) error {
	ua, ok := m.admin.(UpstreamAdmin)
	if !ok {
		return nil
	}
	routes, err := m.routes(false)
	if err != nil {
		return err
	}
	var draining map[string]bool
	if m.draining != nil {
		draining = m.draining()
	}
	want := lb.DynamicLists(routes, draining)
	have, err := ua.Upstreams(ctx)
	if err != nil {
		var ae *lb.AdminError
		if errors.As(err, &ae) && ae.Status == http.StatusNotFound && len(want) == 0 {
			// An image from before the module, with nothing to set
			m.upstreams = UpstreamsStatus{Routes: map[string]lb.UpstreamStatus{}, CheckedAt: time.Now()}
			return nil
		}
		m.upstreams.Error = err.Error()
		return fmt.Errorf("reading upstreams: %w", err)
	}
	var errs []string
	changed := false
	for _, id := range lb.SortedRouteIDs(want) {
		l := want[id]
		if h, ok := have[id]; ok && h.Hash == l.Hash {
			continue
		}
		if err := ua.PutUpstreams(ctx, id, l); err != nil {
			errs = append(errs, fmt.Sprintf("route %s: %v", id, err))
			continue
		}
		changed = true
		logger.Info(fmt.Sprintf("Load balancer: route %s upstreams set (%s)", id, describeList(l)))
	}
	for _, id := range lb.SortedRouteIDs(have) {
		if _, ok := want[id]; ok {
			continue
		}
		if err := ua.DeleteUpstreams(ctx, id); err != nil {
			errs = append(errs, fmt.Sprintf("route %s: %v", id, err))
			continue
		}
		changed = true
		logger.Info(fmt.Sprintf("Load balancer: route %s upstreams removed", id))
	}
	if changed {
		if have, err = ua.Upstreams(ctx); err != nil {
			errs = append(errs, err.Error())
		}
	}
	m.upstreams = UpstreamsStatus{Routes: have, CheckedAt: time.Now()}
	if m.onUpstreams != nil {
		m.onUpstreams(have)
	}
	if len(errs) > 0 {
		m.upstreams.Error = strings.Join(errs, "; ")
		return fmt.Errorf("setting upstreams: %s", m.upstreams.Error)
	}
	return nil
}

func describeList(l lb.UpstreamList) string {
	var parts []string
	for _, b := range l.Backends {
		s := b.Address
		if b.Weight > 1 {
			s += fmt.Sprintf("=%d", b.Weight)
		}
		if b.Draining {
			s += " draining"
		}
		parts = append(parts, s)
	}
	if len(parts) == 0 {
		return "no backends"
	}
	return strings.Join(parts, ", ")
}

// Upstreams is what the gateway's module last reported: each dynamic
// route's backends, their health and requests in flight. Step 5 copies
// health into the replica rows.
func (m *Manager) Upstreams() UpstreamsStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.upstreams
}
