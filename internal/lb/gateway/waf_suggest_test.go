package gateway

import (
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/suggest"
)

// block puts a route in block mode.
func block(t *testing.T, db *database.DB, r *lb.Route, exclusions ...lb.FirewallExclusion) {
	t.Helper()
	r.Firewall = &lb.Firewall{Mode: lb.FirewallBlock, Exclusions: exclusions}
	if err := db.SaveLBRoute(r); err != nil {
		t.Fatal(err)
	}
}

// seedRefusals stores n refused requests of a route, from many visitors.
func seedRefusals(t *testing.T, db *database.DB, route int64, n, visitors, rule int, credentials bool, at time.Time) {
	t.Helper()
	status, use := 0, 5
	events := make([]lb.WAFEvent, n)
	cur, err := db.GetWAFEventCursor("gateway")
	if err != nil {
		t.Fatal(err)
	}
	if cur.Started.IsZero() {
		cur.Started = at
	}
	for i := range events {
		cur.Seq++
		v := i % visitors
		events[i] = lb.WAFEvent{Seq: cur.Seq, Time: at, RequestID: fmt.Sprint("r", cur.Seq), Route: fmt.Sprint(route),
			Client: fmt.Sprintf("10.%d.%d.%d", v>>16, v>>8&255, v&255), Method: "PATCH", Host: "h", Path: fmt.Sprintf("/api/orders/%d", i),
			RuleID: rule, Message: "Method is not allowed by policy", Variable: "REQUEST_METHOD", Value: "PATCH",
			Blocked: true, WouldBlock: true, Status: &status, ClientOK: &use, Credentials: &credentials}
	}
	if _, err := db.AddWAFEvents("gateway", cur, events, nil); err != nil {
		t.Fatal(err)
	}
}

// Events are judged every ten minutes, but a route that changed at once.
func TestSuggestionsSchedule(t *testing.T) {
	m, db, _, _ := setup(t)
	turnOn(t, db)
	now := time.Now()
	r := addRoute(t, db, "app.example.com")
	block(t, db, r)
	open := func(after time.Duration, want bool) {
		t.Helper()
		if err := m.CheckSuggestions(now.Add(after)); err != nil {
			t.Fatal(err)
		}
		if _, ok := openAlerts(t, db)[AlertWAFSuggestion+" "+r.Name]; ok != want {
			t.Fatalf("after %s: open is %v, want %v", after, ok, want)
		}
	}
	open(0, false)
	seedRefusals(t, db, r.ID, 3, 3, 911100, true, now)
	open(time.Minute, false)
	open(suggestEvery, true)
	block(t, db, r, lb.FirewallExclusion{Rule: 911100, Path: "/api/orders/"})
	open(suggestEvery+time.Minute, false)
	block(t, db, r)
	open(suggestEvery+2*time.Minute, true)
	// A restart neither resolves nor repeats it
	first := openAlerts(t, db)[AlertWAFSuggestion+" "+r.Name].ID
	m.suggested = nil
	open(suggestEvery+3*time.Minute, true)
	if again := openAlerts(t, db)[AlertWAFSuggestion+" "+r.Name].ID; again != first {
		t.Errorf("alert %d became %d", first, again)
	}
	// Turned off, and too long ago
	r.Enabled = false
	block(t, db, r)
	open(suggestEvery+4*time.Minute, false)
	r.Enabled = true
	block(t, db, r)
	open(suggestEvery+5*time.Minute, true)
	open(suggest.Window+time.Hour, false)
}

// TestSuggestionsCost measures a look at 100,000 events: COST=1 go test -run
// SuggestionsCost -v ./internal/lb/gateway.
func TestSuggestionsCost(t *testing.T) {
	if os.Getenv("COST") == "" {
		t.Skip("COST isn't set")
	}
	for _, c := range []struct {
		name        string
		routes      int
		credentials bool
	}{{"customers, one route", 1, true}, {"customers, two routes", 2, true}, {"no session, one route", 1, false}} {
		m, db, _, _ := setup(t)
		turnOn(t, db)
		now := time.Now()
		for i := range c.routes {
			r := addRoute(t, db, fmt.Sprintf("r%d.example.com", i))
			block(t, db, r)
			seedRefusals(t, db, r.ID, 100_000/c.routes, 20_000, 911100, c.credentials, now.Add(-time.Hour))
		}
		look := func(what string, at time.Time) {
			var before runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			stop, highest := make(chan struct{}), make(chan uint64)
			go func() {
				var top uint64
				for {
					var now runtime.MemStats
					runtime.ReadMemStats(&now)
					top = max(top, now.HeapInuse)
					select {
					case <-stop:
						highest <- top
						return
					case <-time.After(50 * time.Millisecond):
					}
				}
			}()
			start := time.Now()
			if err := m.CheckSuggestions(at); err != nil {
				t.Fatal(err)
			}
			took := time.Since(start)
			close(stop)
			peak := <-highest
			t.Logf("%s, %s: %s, %d MB of memory at most", c.name, what, took.Round(time.Microsecond), (peak-min(peak, before.HeapInuse))>>20)
		}
		look("judged", now)
		look("the minutes between", now.Add(time.Minute))
		look("nothing new", now.Add(suggestEvery))
	}
}
