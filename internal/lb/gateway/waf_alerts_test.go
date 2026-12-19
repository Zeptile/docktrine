package gateway

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
)

// seedEvents stores n requests' events on route (0 for none) from client,
// at at.
func seedEvents(t *testing.T, db *database.DB, n int, route int64, client, action string, at time.Time) {
	t.Helper()
	var routeID any
	if route != 0 {
		routeID = route
	}
	for range n {
		var seq int
		if err := db.QueryRow(`SELECT COALESCE(MAX(seq), 0) + 1 FROM waf_events`).Scan(&seq); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO waf_events (gateway, started, seq, at, request_id, route_id, client,
			method, host, path, rule_id, message, severity, variable, value, action, over_limit)
			VALUES ('gateway', 1, ?, ?, ?, ?, ?, 'GET', 'h', '/', 942100, 'SQL Injection', '', '', '', ?, '')`,
			seq, at.UnixMilli(), fmt.Sprint("r", seq), routeID, client, action); err != nil {
			t.Fatal(err)
		}
	}
}

// A spike of blocks on a route, against its usual, and one client on many
// routes raise alerts; both resolve once the window is quiet.
func TestWAFAlerts(t *testing.T) {
	m, db, _, _ := setup(t)
	turnOn(t, db)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	var routes []*lb.Route
	for i := range 6 {
		routes = append(routes, addRoute(t, db, fmt.Sprintf("r%d.example.com", i)))
	}
	web, noisy := routes[0], routes[1]
	check := func(at time.Time, want ...string) map[string]database.Alert {
		t.Helper()
		if err := m.wafAlerts(at); err != nil {
			t.Fatal(err)
		}
		a := openAlerts(t, db)
		var got []string
		for k := range a {
			if strings.HasPrefix(k, "waf-") {
				got = append(got, k)
			}
		}
		if len(got) != len(want) {
			t.Fatalf("open %v, want %v", got, want)
		}
		for _, k := range want {
			if _, ok := a[k]; !ok {
				t.Fatalf("open %v, want %v", got, want)
			}
		}
		return a
	}

	// Under the minimum, and logged ones don't count
	seedEvents(t, db, WAFSpikeMin-1, web.ID, "198.51.100.1", lb.ActionBlocked, now.Add(-time.Minute))
	seedEvents(t, db, 50, web.ID, "198.51.100.1", lb.ActionWouldBlock, now.Add(-time.Minute))
	check(now)
	seedEvents(t, db, 1, web.ID, "198.51.100.2", lb.ActionBlocked, now.Add(-time.Minute))
	a := check(now, AlertWAFBlocks+" "+web.Name)
	if msg := a[AlertWAFBlocks+" "+web.Name].Message; !strings.Contains(msg, "blocked 20 requests") ||
		!strings.Contains(msg, "rule 942100") || !strings.Contains(msg, "from 198.51.100.1, 19") {
		t.Fatal(msg)
	}

	// A route that blocks this much all day has no spike: 30 in each
	// window over the day before
	seedEvents(t, db, 30*144, noisy.ID, "198.51.100.3", lb.ActionBlocked, now.Add(-12*time.Hour))
	seedEvents(t, db, 30, noisy.ID, "198.51.100.3", lb.ActionBlocked, now.Add(-time.Minute))
	check(now, AlertWAFBlocks+" "+web.Name)

	// One client on five routes, whatever was done; events with no route
	// don't count
	for _, r := range routes[2:5] {
		seedEvents(t, db, 1, r.ID, "203.0.113.7", lb.ActionLogged, now.Add(-2*time.Minute))
	}
	seedEvents(t, db, 1, 0, "203.0.113.7", lb.ActionBlocked, now.Add(-2*time.Minute))
	seedEvents(t, db, 1, web.ID, "203.0.113.7", lb.ActionBlocked, now.Add(-2*time.Minute))
	check(now, AlertWAFBlocks+" "+web.Name)
	seedEvents(t, db, 1, routes[5].ID, "203.0.113.7", lb.ActionWouldBlock, now.Add(-2*time.Minute))
	a = check(now, AlertWAFBlocks+" "+web.Name, AlertWAFClient+" 203.0.113.7")
	if msg := a[AlertWAFClient+" 203.0.113.7"].Message; !strings.Contains(msg, "on 5 routes") || !strings.Contains(msg, "5 requests, 1 of them blocked") {
		t.Fatal(msg)
	}

	// An open spike stays open at half the threshold, while the client's
	// events have left the window
	seedEvents(t, db, WAFSpikeMin/2, web.ID, "198.51.100.1", lb.ActionBlocked, now.Add(time.Minute))
	check(now.Add(9*time.Minute+30*time.Second), AlertWAFBlocks+" "+web.Name)
	// Quiet: both resolve
	check(now.Add(time.Hour))
	// The load balancer turned off resolves them too
	seedEvents(t, db, 40, web.ID, "198.51.100.1", lb.ActionBlocked, now.Add(time.Hour))
	check(now.Add(time.Hour+time.Minute), AlertWAFBlocks+" "+web.Name)
	if err := db.SaveLBSettings(lb.DefaultSettings()); err != nil {
		t.Fatal(err)
	}
	check(now.Add(time.Hour + time.Minute))
}
