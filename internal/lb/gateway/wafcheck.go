package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/requests"
)

// Checks (docktrine waf check): what a route's firewall would answer to
// requests, judged by the gateway, with nothing applied. It runs one check
// or patch test at a time, so the others wait here.

// WAFCheckAdmin is the part of lb.AdminClient that checks requests.
type WAFCheckAdmin interface {
	WAFCheck(ctx context.Context, w lb.WAFCheck) (*lb.WAFCheckAnswer, error)
}

var (
	// How long a check waits for the gateway to be free, and how often it asks
	wafCheckWait  = time.Minute
	wafCheckRetry = time.Second

	// One check at a time asks the gateway; the others queue for this
	wafChecking = make(chan struct{}, 1)

	// ErrWAFChecksUnsupported is a gateway whose image can't check requests.
	ErrWAFChecksUnsupported = errors.New("the load balancer's image is older than this Docktrine and can't check requests: update the load balancer")
	// ErrWAFCheckBusy is a gateway that stayed busy.
	ErrWAFCheckBusy = errors.New("the load balancer is busy with other checks or patch tests: try again in a moment")
	// ErrNoFirewall is a route that can't have a firewall.
	ErrNoFirewall = errors.New("only HTTP routes to a backend have a firewall")
)

// CheckFirewall runs requests through a firewall with r's settings on the
// load balancer's default, in block whatever its mode. An *lb.AdminError in
// the error is the gateway refusing the check itself.
func (m *Manager) CheckFirewall(ctx context.Context, r lb.Route, qs []requests.Request) (*lb.WAFCheckAnswer, error) {
	s, err := m.db.GetLBSettings()
	if err != nil {
		return nil, err
	}
	live := m.Live(ctx)
	admin, ok := m.admin.(WAFCheckAdmin)
	switch {
	case errors.Is(live.Err, ErrOff):
		return nil, live.Err
	case errors.Is(live.Err, ErrNoTraffic), !ok, live.State != nil && !live.State.WAFChecks:
		return nil, ErrWAFChecksUnsupported
	case live.State == nil:
		return nil, fmt.Errorf("the load balancer doesn't answer: %w", live.Err)
	}
	w := lb.WAFCheck{Firewall: lb.CheckSettings(r, s.Firewall, live.State.RuleRanges), Requests: qs}
	if w.Firewall == nil {
		return nil, ErrNoFirewall
	}

	giveUp := time.NewTimer(wafCheckWait)
	defer giveUp.Stop()
	select {
	case wafChecking <- struct{}{}:
		defer func() { <-wafChecking }()
	case <-giveUp.C:
		return nil, ErrWAFCheckBusy
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	for {
		a, err := admin.WAFCheck(ctx, w)
		var refused *lb.AdminError
		switch {
		case errors.As(err, &refused) && refused.Status == http.StatusTooManyRequests:
		case err != nil:
			return nil, err
		case len(a.Results) != len(qs):
			return nil, fmt.Errorf("the load balancer answered %d results for %d requests", len(a.Results), len(qs))
		default:
			return a, nil
		}
		select {
		case <-time.After(wafCheckRetry):
		case <-giveUp.C:
			return nil, ErrWAFCheckBusy
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}
