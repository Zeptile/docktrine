package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/suggest"
)

// AlertWAFSuggestion: a route in block refuses what looks like its app's own
// requests (a likely suggestion of internal/suggest). One per route, whose
// name is the subject; it resolves when nothing is left to suggest: excluded,
// put away, or too long ago. What users are told of
// it: "The alert" in docs/firewall.md.
const AlertWAFSuggestion = "waf-suggestion"

const (
	// How often a changed route is noticed: one whose exclusions were
	// deployed, or whose suggestions were put away. It's cheap
	suggestTick = time.Minute
	// How often new events are judged. At worst, with 100,000 of them, that
	// takes 3 seconds and 100 MB of memory (TestSuggestionsCost)
	suggestEvery = 10 * time.Minute
	// Without new ones: they still get too old to count
	suggestAnyway = time.Hour
)

// suggested is what each route was last found to need, by ID. Only
// RunSuggestions uses it.
type suggested map[int64]suggestedRoute

type suggestedRoute struct {
	// The exclusions and what was put away then: another answer when they
	// change
	with string
	// When it was last looked at, and judged; its newest event then
	at, judged time.Time
	newest     int64
	// The alert's, or nothing
	message string
}

// RunSuggestions keeps the waf-suggestion alerts current until ctx is done.
// Apart from RunTraffic, so a long look never delays reading events.
func (m *Manager) RunSuggestions(ctx context.Context) {
	t := time.NewTicker(suggestTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := m.CheckSuggestions(time.Now()); err != nil {
			logger.Warn("Load balancer: firewall suggestions: " + err.Error())
		}
	}
}

// CheckSuggestions opens and resolves the alerts at now.
func (m *Manager) CheckSuggestions(now time.Time) error {
	s, err := m.db.GetLBSettings()
	if err != nil {
		return err
	}
	var routes []lb.Route
	if s.Active() {
		if routes, err = m.db.ListLBRoutes(); err != nil {
			return err
		}
	}
	before := m.suggested
	m.suggested = suggested{}
	var keep []string
	for _, r := range routes {
		fw := lb.EffectiveFirewall(r, s.Firewall)
		if !r.Enabled || r.Kind != lb.KindHTTP || fw.Mode != lb.FirewallBlock {
			continue
		}
		was, seen := before[r.ID]
		is, err := m.suggestionsOf(r, fw.Exclusions, was, now)
		if err != nil {
			// What's known stays, and it's tried again: the others don't wait
			logger.Warn(fmt.Sprintf("Load balancer: firewall suggestions of %s: %v", r.Name, err))
			keep = append(keep, r.Name)
			if seen {
				m.suggested[r.ID] = was
			}
			continue
		}
		m.suggested[r.ID] = is
		if is.message == "" {
			continue
		}
		keep = append(keep, r.Name)
		if err := m.db.OpenAlert(AlertWAFSuggestion, r.Name, database.AlertWarning, is.message); err != nil {
			return err
		}
	}
	return m.db.ResolveAlerts(AlertWAFSuggestion, keep)
}

// suggestionsOf is what a route needs: was, while that's recent and nothing
// it depends on changed.
func (m *Manager) suggestionsOf(r lb.Route, have []lb.FirewallExclusion, was suggestedRoute, now time.Time) (suggestedRoute, error) {
	away, err := m.db.ListWAFPutAway(r.ID)
	if err != nil {
		return was, err
	}
	with, err := json.Marshal([]any{have, away})
	if err != nil {
		return was, err
	}
	if was.with == string(with) && now.Sub(was.at) < suggestEvery {
		return was, nil
	}
	newest, err := m.db.NewestWAFEvent(r.ID)
	if err != nil {
		return was, err
	}
	if was.with == string(with) && was.newest == newest && now.Sub(was.judged) < suggestAnyway {
		was.at = now
		return was, nil
	}
	is := suggestedRoute{with: string(with), at: now, judged: now, newest: newest}
	since := now.Add(-suggest.Window)
	if may, err := suggest.MayBeLikely(m.db, r.ID, since); err != nil || !may {
		return is, err
	}
	f, err := suggest.Route(m.db, r.ID, have, since)
	if err != nil {
		return was, err
	}
	is.message = suggestionMessage(r.Name, suggest.Likelies(f.Shown))
	return is, nil
}

// suggestionMessage names the rules and paths, never what matched: neither
// values nor parameters, whose names can hold one.
func suggestionMessage(route string, likely []suggest.Suggestion) string {
	if len(likely) == 0 {
		return ""
	}
	var parts []string
	for _, s := range likely[:min(len(likely), 3)] {
		visitors := "visitors"
		if s.Customers == 1 {
			visitors = "visitor"
		}
		parts = append(parts, fmt.Sprintf("rule %d (%s) under %s, %d %s", s.Rule, s.Message, s.Path, s.Customers, visitors))
	}
	if more := len(likely) - len(parts); more > 0 {
		parts = append(parts, fmt.Sprintf("and %d more", more))
	}
	return fmt.Sprintf("The firewall refuses what looks like the app's own requests on %s: %s. "+
		"`docktrine waf suggest %s` has the reasons and the exclusions to add, `docktrine waf put-away` is for what isn't the app's.",
		route, strings.Join(parts, "; "), route)
}
