package database

import (
	"strconv"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
)

func TestWAFEvents(t *testing.T) {
	db, _ := openTestDB(t)
	start := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	cur := WAFEventCursor{Started: start}
	ev := func(seq uint64, route string, rule int, client string, blocked bool) lb.WAFEvent {
		return lb.WAFEvent{Seq: seq, Time: start.Add(time.Duration(seq) * time.Minute), RequestID: "r" + strconv.Itoa(int(seq/2)),
			Route: route, Client: client, Method: "GET", Host: "a.example.com", Path: "/", RuleID: rule,
			Message: "rule " + strconv.Itoa(rule), Blocked: blocked}
	}
	events := []lb.WAFEvent{
		ev(1, "1", 942100, "203.0.113.1", false),
		ev(2, "1", 942100, "203.0.113.1", true),
		ev(3, "1", 930100, "203.0.113.1", true),
		ev(4, "2", 942100, "203.0.113.2", false),
		ev(5, "", 0, "203.0.113.3", false),
	}
	cur.Seq = 5
	n, err := db.AddWAFEvents("gateway", cur, events, map[int64]int64{1: 10})
	if err != nil || n != 5 {
		t.Fatalf("%d %v", n, err)
	}
	// Read again: nothing new
	if n, err := db.AddWAFEvents("gateway", cur, events[3:], nil); err != nil || n != 0 {
		t.Fatalf("again: %d %v", n, err)
	}
	if got, err := db.GetWAFEventCursor("gateway"); err != nil || !got.Started.Equal(start) || got.Seq != 5 {
		t.Fatalf("cursor %+v %v", got, err)
	}
	if got, err := db.GetWAFEventCursor("other"); err != nil || !got.Started.IsZero() {
		t.Fatalf("no cursor %+v %v", got, err)
	}

	list := func(f WAFEventFilter, before int64, limit int) []WAFEvent {
		t.Helper()
		out, err := db.ListWAFEvents(f, before, limit)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	all := list(WAFEventFilter{}, 0, 100)
	if len(all) != 5 || all[0].RuleID != 0 || all[0].RouteID != nil || all[4].Action != lb.ActionLogged ||
		*all[4].EnvironmentID != 10 || all[3].Action != lb.ActionBlocked {
		t.Fatalf("all: %+v", all)
	}
	if page := list(WAFEventFilter{}, all[1].ID, 2); len(page) != 2 || page[0].ID != all[2].ID {
		t.Fatalf("page: %+v", page)
	}
	route, env, rule := int64(1), int64(10), 942100
	for name, c := range map[string]struct {
		f    WAFEventFilter
		want int
	}{
		"route":      {WAFEventFilter{RouteID: &route}, 3},
		"env":        {WAFEventFilter{EnvironmentID: &env}, 3},
		"rule":       {WAFEventFilter{RuleID: &rule}, 3},
		"client":     {WAFEventFilter{Client: "203.0.113.2"}, 1},
		"action":     {WAFEventFilter{Action: lb.ActionBlocked}, 2},
		"since":      {WAFEventFilter{Since: start.Add(3 * time.Minute)}, 3},
		"until":      {WAFEventFilter{Until: start.Add(3 * time.Minute)}, 2},
		"restricted": {WAFEventFilter{Restrict: true, Routes: []int64{2}}, 1},
		"nothing":    {WAFEventFilter{Restrict: true}, 0},
		"both":       {WAFEventFilter{RuleID: &rule, Action: lb.ActionLogged}, 2},
	} {
		if got := list(c.f, 0, 100); len(got) != c.want {
			t.Errorf("%s: %d events, want %d", name, len(got), c.want)
		}
	}

	counts, err := db.CountWAFEvents(WAFEventFilter{}, WAFByRule, 10)
	if err != nil || len(counts) != 3 {
		t.Fatalf("by rule: %+v %v", counts, err)
	}
	if c := counts[0]; c.Key != "942100" || c.Events != 3 || c.Blocked != 1 || c.Requests != 3 ||
		c.Message != "rule 942100" || !c.Last.Equal(start.Add(4*time.Minute)) || !c.First.Equal(start.Add(time.Minute)) {
		t.Fatalf("by rule: %+v", c)
	}
	counts, err = db.CountWAFEvents(WAFEventFilter{}, WAFByRoute, 10)
	if err != nil || len(counts) != 3 || counts[0].Key != "1" || counts[0].Requests != 2 || counts[1].Key != "" {
		t.Fatalf("by route: %+v %v", counts, err)
	}
	counts, err = db.CountWAFEvents(WAFEventFilter{RouteID: &route}, WAFByClient, 10)
	if err != nil || len(counts) != 1 || counts[0].Key != "203.0.113.1" || counts[0].Events != 3 {
		t.Fatalf("by client: %+v %v", counts, err)
	}
	if _, err := db.CountWAFEvents(WAFEventFilter{}, "host", 10); err == nil {
		t.Fatal("counted by host")
	}
}

// Events are kept for so many days, and at most so many: the newest.
func TestPruneWAFEvents(t *testing.T) {
	db, _ := openTestDB(t)
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	var events []lb.WAFEvent
	for i := range 3000 {
		// One a minute, the last one now; so two days of them
		events = append(events, lb.WAFEvent{Seq: uint64(i + 1), Time: now.Add(-time.Duration(2999-i) * time.Minute)})
	}
	if _, err := db.AddWAFEvents("gateway", WAFEventCursor{Started: now, Seq: 3000}, events, nil); err != nil {
		t.Fatal(err)
	}
	n, err := db.PruneWAFEvents(lb.EventRetention{Days: 1, Events: 2000}, now)
	// A day is 1,441 of them (both ends), fewer than 2,000
	if err != nil || n != 3000-1441 {
		t.Fatalf("pruned %d, %v", n, err)
	}
	n, err = db.PruneWAFEvents(lb.EventRetention{Days: 1, Events: 1000}, now)
	if err != nil || n != 441 {
		t.Fatalf("pruned %d, %v", n, err)
	}
	left, _ := db.ListWAFEvents(WAFEventFilter{}, 0, 2000)
	if len(left) != 1000 || !left[0].Time.Equal(now) {
		t.Fatalf("%d left, newest %v", len(left), left[0].Time)
	}
	// The defaults keep them all
	if n, err := db.PruneWAFEvents(lb.EventRetention{}, now); err != nil || n != 0 {
		t.Fatalf("pruned %d, %v", n, err)
	}
}

// A database from before the evidence: the columns are added, the events
// stay without it, and an older gateway's go on having none. Zero is not
// the same.
func TestWAFEventEvidence(t *testing.T) {
	db, _ := openTestDB(t)
	at := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	cur := WAFEventCursor{Started: at, Seq: 1}
	add := func(db *DB, e lb.WAFEvent) {
		t.Helper()
		e.Time, e.Seq = at, cur.Seq
		if n, err := db.AddWAFEvents("gateway", cur, []lb.WAFEvent{e}, nil); err != nil || n != 1 {
			t.Fatalf("%d %v", n, err)
		}
		cur.Seq++
	}
	add(db, lb.WAFEvent{RuleID: 1})
	for _, c := range []string{"status", "client_ok", "credentials"} {
		if _, err := db.Exec(`ALTER TABLE waf_events DROP COLUMN ` + c); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	db, err := NewDatabaseConnection()
	must(t, err)
	defer db.Close()

	add(db, lb.WAFEvent{RuleID: 2})
	zero, no := 0, false
	add(db, lb.WAFEvent{RuleID: 3, Status: &zero, ClientOK: &zero, Credentials: &no})
	status, ok, yes := 201, 7, true
	add(db, lb.WAFEvent{RuleID: 4, Status: &status, ClientOK: &ok, Credentials: &yes})

	got, err := db.ListWAFEvents(WAFEventFilter{}, 0, 10)
	must(t, err)
	if len(got) != 4 {
		t.Fatalf("%d events", len(got))
	}
	for _, e := range got[2:] {
		if e.Status != nil || e.ClientOK != nil || e.Credentials != nil {
			t.Errorf("rule %d: unknown isn't null: %+v", e.RuleID, e)
		}
	}
	if e := got[1]; e.Status == nil || *e.Status != 0 || e.ClientOK == nil || *e.ClientOK != 0 || e.Credentials == nil || *e.Credentials {
		t.Errorf("zero: %+v", e)
	}
	if e := got[0]; e.Status == nil || *e.Status != 201 || e.ClientOK == nil || *e.ClientOK != 7 || e.Credentials == nil || !*e.Credentials {
		t.Errorf("known: %+v", e)
	}
}
