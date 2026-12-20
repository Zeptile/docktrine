package gateway

import (
	"fmt"
	"strconv"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
)

// The firewall's alerts, from the stored events: a spike of blocks on a
// route, and one client setting it off on many routes. Both resolve by
// themselves once the window has none. Design: "Alerts" in
// docs/roadmap/waf.md.
const (
	// A route blocks many more requests than it usually does; the subject is
	// the route's name
	AlertWAFBlocks = "waf-blocks"
	// One client has events on many routes; the subject is its address
	AlertWAFClient = "waf-client"
)

const (
	// What both alerts look at
	WAFAlertWindow = 10 * time.Minute
	// A spike is at least this many blocked requests in the window, and
	// WAFSpikeFactor times the route's usual: its average window over the
	// day before
	WAFSpikeMin    = 20
	WAFSpikeFactor = 5
	// An open spike stays open until its blocks fall under half of that, so
	// it doesn't flap at the edge
	wafSpikeKeep = 2
	// Routes a client's events have to name in the window
	WAFClientRoutes = 5
	// Clients alerted on at most, the most routes first
	wafClientAlerts = 20
	// How far back the usual goes
	wafUsualOver = 24 * time.Hour
)

// wafAlerts opens and resolves the firewall's alerts at now.
func (m *Manager) wafAlerts(now time.Time) error {
	s, err := m.db.GetLBSettings()
	if err != nil {
		return err
	}
	var blocks, clients []string
	if s.Active() {
		if blocks, err = m.blockSpikes(now); err != nil {
			return err
		}
		if clients, err = m.clientSpreads(now); err != nil {
			return err
		}
	}
	if err := m.db.ResolveAlerts(AlertWAFBlocks, blocks); err != nil {
		return err
	}
	return m.db.ResolveAlerts(AlertWAFClient, clients)
}

// blockSpikes raises an alert for each route with a spike of blocks, and
// returns their names.
func (m *Manager) blockSpikes(now time.Time) ([]string, error) {
	since := now.Add(-WAFAlertWindow)
	recent, err := m.db.CountWAFEvents(database.WAFEventFilter{Action: lb.ActionBlocked, Since: since}, database.WAFByRoute, 1000)
	if err != nil || len(recent) == 0 {
		return nil, err
	}
	before, err := m.db.CountWAFEvents(database.WAFEventFilter{Action: lb.ActionBlocked, Since: since.Add(-wafUsualOver), Until: since},
		database.WAFByRoute, 1000)
	if err != nil {
		return nil, err
	}
	usual := map[string]float64{}
	for _, c := range before {
		usual[c.Key] = float64(c.Requests) * float64(WAFAlertWindow) / float64(wafUsualOver)
	}
	routes, err := m.db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, r := range routes {
		names[strconv.FormatInt(r.ID, 10)] = r.Name
	}
	open, err := m.openAlerts(AlertWAFBlocks)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range recent {
		name := names[c.Key]
		if name == "" {
			continue
		}
		threshold := max(WAFSpikeMin, WAFSpikeFactor*usual[c.Key])
		if open[name] {
			threshold /= wafSpikeKeep
		}
		if float64(c.Requests) < threshold {
			continue
		}
		id, _ := strconv.ParseInt(c.Key, 10, 64)
		msg := fmt.Sprintf("The firewall blocked %d requests on %s in the last %d minutes, against about %.0f usually.",
			c.Requests, name, int(WAFAlertWindow.Minutes()), usual[c.Key])
		f := database.WAFEventFilter{RouteID: &id, Action: lb.ActionBlocked, Since: since}
		if top, err := m.db.CountWAFEvents(f, database.WAFByRule, 1); err == nil && len(top) == 1 {
			msg += fmt.Sprintf(" Most for rule %s (%s), %d.", top[0].Key, top[0].Message, top[0].Requests)
		}
		if top, err := m.db.CountWAFEvents(f, database.WAFByClient, 1); err == nil && len(top) == 1 {
			msg += fmt.Sprintf(" Most from %s, %d.", top[0].Key, top[0].Requests)
		}
		if err := m.db.OpenAlert(AlertWAFBlocks, name, database.AlertWarning, msg); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, nil
}

// clientSpreads raises an alert for each client with events on many routes,
// and returns their addresses.
func (m *Manager) clientSpreads(now time.Time) ([]string, error) {
	list, err := m.db.WAFClientsOnRoutes(now.Add(-WAFAlertWindow), WAFClientRoutes, wafClientAlerts)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range list {
		msg := fmt.Sprintf("%s set off the firewall on %d routes in the last %d minutes: %d requests, %d of them blocked.",
			c.Client, c.Routes, int(WAFAlertWindow.Minutes()), c.Requests, c.Blocked)
		if err := m.db.OpenAlert(AlertWAFClient, c.Client, database.AlertWarning, msg); err != nil {
			return nil, err
		}
		out = append(out, c.Client)
	}
	return out, nil
}

// openAlerts is the subjects of kind's open alerts.
func (m *Manager) openAlerts(kind string) (map[string]bool, error) {
	list, err := m.db.ListAlerts(false, 0)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, a := range list {
		if a.Kind == kind {
			out[a.Subject] = true
		}
	}
	return out, nil
}
