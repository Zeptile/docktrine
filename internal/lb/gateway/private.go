package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
)

// Private hostnames: each private route's devices are set in the gateway's
// docktrine module, not in the config, the way dynamic upstreams are.
// Every reconcile compares the module's hashes with the lists access makes
// and puts back what differs. Design: "Private hostnames" in
// docs/roadmap/private-network.md.

// PrivateAdmin is the part of lb.AdminClient that sets private routes'
// devices. An Admin without it (tests' fakes) has none.
type PrivateAdmin interface {
	PrivateRoutes(ctx context.Context) (map[string]lb.PrivateList, error)
	PutPrivate(ctx context.Context, route string, l lb.PrivateList) error
	DeletePrivate(ctx context.Context, route string) error
}

// SetPrivateAccess says which devices may connect to each environment
// (their addresses, by environment ID): the WireGuard hub's. nil: none.
func (m *Manager) SetPrivateAccess(access func() (map[int64][]string, error)) {
	m.privateAccess = access
}

// syncPrivate puts the lists private routes make into the module, and
// drops the ones of routes that are gone or no longer private. Callers
// hold m.mu.
func (m *Manager) syncPrivate(ctx context.Context) error {
	pa, ok := m.admin.(PrivateAdmin)
	if !ok {
		return nil
	}
	routes, err := m.routes(false)
	if err != nil {
		return err
	}
	devices := map[int64][]string{}
	if m.privateAccess != nil && hasPrivate(routes) {
		if devices, err = m.privateAccess(); err != nil {
			return fmt.Errorf("private hostnames: %w", err)
		}
	}
	want := lb.PrivateLists(routes, devices)
	have, err := pa.PrivateRoutes(ctx)
	if err != nil {
		var ae *lb.AdminError
		if errors.As(err, &ae) && ae.Status == http.StatusNotFound && len(want) == 0 {
			// An image from before private hostnames, with nothing to set
			return nil
		}
		return fmt.Errorf("reading private hostnames' devices: %w", err)
	}
	var errs []error
	for _, id := range lb.SortedRouteIDs(want) {
		l := want[id]
		if h, ok := have[id]; ok && h.Hash == l.Hash {
			continue
		}
		if err := pa.PutPrivate(ctx, id, l); err != nil {
			errs = append(errs, fmt.Errorf("route %s: %w", id, err))
			continue
		}
		logger.Info(fmt.Sprintf("Load balancer: route %s private hostnames open to %d device(s)", id, len(l.Addresses)))
	}
	for _, id := range lb.SortedRouteIDs(have) {
		if _, ok := want[id]; ok {
			continue
		}
		if err := pa.DeletePrivate(ctx, id); err != nil {
			errs = append(errs, fmt.Errorf("route %s: %w", id, err))
			continue
		}
		logger.Info(fmt.Sprintf("Load balancer: route %s is no longer private", id))
	}
	if len(errs) > 0 {
		return fmt.Errorf("setting private hostnames' devices: %w", errors.Join(errs...))
	}
	return nil
}

func hasPrivate(routes []lb.Route) bool {
	for i := range routes {
		if routes[i].Enabled && routes[i].IsPrivateHTTP() {
			return true
		}
	}
	return false
}
