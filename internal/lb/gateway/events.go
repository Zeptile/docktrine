package gateway

import (
	"context"
	"fmt"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
)

// The firewall's events: read from the module's ring with the traffic,
// stored in the database (waf_events), pruned to the retention settings.
// Design: "Events" in docs/roadmap/waf.md.

const (
	// Events read in one request, the module's most
	eventPage = 1000
	// Pages read in one go: the module's whole ring of 10,000
	eventPages = 10
)

// EventsAdmin is the part of lb.AdminClient that reads the firewall's events.
type EventsAdmin interface {
	WAFEvents(ctx context.Context, after uint64, limit int) (*lb.WAFEventPage, error)
}

// pollEvents stores the events the gateway has that the database doesn't,
// when its image has the firewall. It reports how many it stored.
func (m *Manager) pollEvents(ctx context.Context, live lb.LiveState) (int, error) {
	if live.State == nil || !live.State.WAF {
		return 0, nil
	}
	ea, ok := m.admin.(EventsAdmin)
	if !ok {
		return 0, nil
	}
	gw := m.opts.InstanceName
	saved, err := m.db.GetWAFEventCursor(gw)
	if err != nil {
		return 0, err
	}
	cur := saved
	var envOf map[int64]int64
	stored := 0
	for range eventPages {
		rctx, cancel := context.WithTimeout(ctx, stateTimeout)
		p, err := ea.WAFEvents(rctx, cur.Seq, eventPage)
		cancel()
		if err != nil {
			return stored, err
		}
		if !p.Started.Equal(cur.Started) || p.Last < cur.Seq {
			// A gateway that restarted counts from 1 again: read it all
			if !cur.Started.IsZero() {
				logger.Info("Load balancer: the gateway restarted; reading its firewall events from the start")
			}
			reread := cur.Seq > 0
			cur = database.WAFEventCursor{Started: p.Started}
			if reread {
				continue
			}
		}
		if p.Lost > 0 {
			logger.Warn(fmt.Sprintf("Load balancer: %d firewall events were dropped by the gateway before they were read", p.Lost))
		}
		if len(p.Events) == 0 {
			if !cur.Started.Equal(saved.Started) || cur.Seq != saved.Seq {
				// Only the new ring's start, or it's taken for a restart again
				_, err = m.db.AddWAFEvents(gw, cur, nil, nil)
			}
			return stored, err
		}
		if envOf == nil {
			if envOf, err = m.routeEnvironments(); err != nil {
				return stored, err
			}
		}
		cur.Seq = p.Events[len(p.Events)-1].Seq
		n, err := m.db.AddWAFEvents(gw, cur, p.Events, envOf)
		if err != nil {
			return stored, err
		}
		saved = cur
		stored += n
		if !p.More {
			break
		}
	}
	return stored, nil
}

// routeEnvironments maps each route that has one to its environment.
func (m *Manager) routeEnvironments() (map[int64]int64, error) {
	routes, err := m.db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	out := map[int64]int64{}
	for _, r := range routes {
		if r.EnvironmentID != nil {
			out[r.ID] = *r.EnvironmentID
		}
	}
	return out, nil
}

// pruneEvents deletes the events past the retention settings.
func (m *Manager) pruneEvents(now time.Time) error {
	s, err := m.db.GetLBSettings()
	if err != nil {
		return err
	}
	_, err = m.db.PruneWAFEvents(s.FirewallEvents, now)
	return err
}
