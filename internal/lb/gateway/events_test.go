package gateway

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
)

// ringAdmin is a gateway with the firewall: a ring of events as the module
// keeps it.
type ringAdmin struct {
	*countingAdmin
	started time.Time
	size    int
	events  []lb.WAFEvent // all of them since started; the ring is the last size
	reads   int
}

func (a *ringAdmin) add(n int, route string) {
	for range n {
		seq := uint64(len(a.events) + 1)
		a.events = append(a.events, lb.WAFEvent{Seq: seq, Time: a.started.Add(time.Duration(seq) * time.Second),
			RequestID: "r" + strconv.Itoa(int(seq)), Route: route, Client: "203.0.113.9", Method: "GET",
			Host: "web.example.com", Path: "/", RuleID: 942100, Message: "SQL Injection", WouldBlock: seq%2 == 0})
	}
}

// restart empties the ring, as a new gateway process.
func (a *ringAdmin) restart() {
	a.started, a.events = a.started.Add(time.Hour), nil
}

func (a *ringAdmin) WAFEvents(_ context.Context, after uint64, limit int) (*lb.WAFEventPage, error) {
	a.reads++
	last := uint64(len(a.events))
	p := &lb.WAFEventPage{Started: a.started, Last: last, Events: []lb.WAFEvent{}}
	oldest := uint64(1)
	if last > uint64(a.size) {
		oldest = last - uint64(a.size) + 1
	}
	from := after + 1
	if from < oldest {
		p.Lost, from = oldest-from, oldest
	}
	for seq := from; seq <= last; seq++ {
		if len(p.Events) == limit {
			p.More = true
			break
		}
		p.Events = append(p.Events, a.events[seq-1])
	}
	return p, nil
}

func countEvents(t *testing.T, db *database.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM waf_events`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Events are read once each, page by page, from where the last read
// stopped; a restarted gateway is read from its start.
func TestPollEvents(t *testing.T) {
	m, db, admin, _ := setup(t)
	a := &ringAdmin{countingAdmin: &countingAdmin{fakeAdmin: admin, state: &lb.GatewayState{WAF: true}},
		started: time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC), size: 10000}
	m.admin = a
	turnOn(t, db)
	r := addRoute(t, db, "web.example.com")
	e, err := db.UpsertEnvironment(&manifest.Spec{App: "notes", Environment: "dev", Node: "local", Image: "notes:1"})
	if err != nil {
		t.Fatal(err)
	}
	env := e.ID
	// As an app's route
	if _, err := db.Exec(`UPDATE lb_routes SET environment_id = ? WHERE id = ?`, env, r.ID); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	poll := func(want int) {
		t.Helper()
		n, err := m.pollEvents(ctx, m.Live(ctx))
		if err != nil || n != want {
			t.Fatalf("stored %d (%v), want %d", n, err, want)
		}
	}

	poll(0)
	a.add(2500, strconv.FormatInt(r.ID, 10))
	a.reads = 0
	poll(2500)
	if a.reads != 3 {
		t.Fatalf("%d reads for 2,500 events", a.reads)
	}
	poll(0)
	a.add(3, "nope")
	poll(3)
	if n := countEvents(t, db); n != 2503 {
		t.Fatalf("%d stored", n)
	}
	events, err := db.ListWAFEvents(database.WAFEventFilter{}, 0, 2)
	if err != nil || len(events) != 2 || events[0].RouteID != nil {
		t.Fatalf("%+v %v", events, err)
	}
	route := r.ID
	events, err = db.ListWAFEvents(database.WAFEventFilter{RouteID: &route}, 0, 1)
	if err != nil || len(events) != 1 || events[0].EnvironmentID == nil || *events[0].EnvironmentID != env ||
		events[0].Action != lb.ActionWouldBlock || !events[0].Time.Equal(a.started.Add(2500*time.Second)) {
		t.Fatalf("%+v %v", events, err)
	}

	// Restarted with fewer events than were read: all of them are new
	a.restart()
	a.add(2, "1")
	poll(2)
	poll(0)
	// Restarted, and quiet: nothing to read, and no restart next time
	a.restart()
	poll(0)
	a.reads = 0
	poll(0)
	if a.reads != 1 {
		t.Fatalf("%d reads of a quiet gateway", a.reads)
	}
	// Restarted with more events than were read
	a.restart()
	a.add(5, "1")
	poll(5)

	// More than the ring holds came between two reads: what's left is read
	a.size = 100
	a.add(250, "1")
	poll(100)
	if n := countEvents(t, db); n != 2503+2+5+100 {
		t.Fatalf("%d stored", n)
	}

	// An image without the firewall isn't asked
	a.state.WAF = false
	a.reads = 0
	m.traffic.at = time.Time{}
	poll(0)
	if a.reads != 0 {
		t.Fatal("asked an image without the firewall")
	}
}
