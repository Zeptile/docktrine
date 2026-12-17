package database

import (
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
)

func TestRouteTraffic(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := &lb.Route{Name: "web", Kind: lb.KindHTTP, Hostnames: []string{"web.example.com"},
		Backends: []lb.Backend{{Address: "app:80"}}, TLS: lb.TLSAuto, Source: lb.SourceCustom, Enabled: true}
	if err := db.SaveLBRoute(r); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 9, 12, 1, 0, 0, time.UTC)
	fast, slow := lb.Histogram{10}, lb.Histogram{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 10}
	add := func(at time.Time, traffic map[int64]lb.Traffic) {
		t.Helper()
		if err := db.AddRouteTraffic(at, traffic); err != nil {
			t.Fatal(err)
		}
	}
	add(at, map[int64]lb.Traffic{r.ID: {Requests: 10, Err5xx: 1, Latency: fast}, AllRoutes: {Requests: 10}, 999: {Requests: 1}})
	add(at.Add(time.Minute), map[int64]lb.Traffic{r.ID: {Requests: 10, Latency: slow}, AllRoutes: {Requests: 10}})
	// Measured, but quiet; then nothing for 10 minutes
	add(at.Add(5*time.Minute), map[int64]lb.Traffic{AllRoutes: {}})
	add(at.Add(20*time.Minute), map[int64]lb.Traffic{r.ID: {Requests: 1}, AllRoutes: {Requests: 1}})

	points, err := db.RouteTraffic(r.ID, at.Add(-time.Hour), TrafficStep)
	if err != nil || len(points) != 3 {
		t.Fatalf("%+v %v", points, err)
	}
	p := points[0]
	if p.Requests != 20 || p.Err5xx != 1 || !p.At.Equal(at.Truncate(TrafficStep)) || *p.Latency.Quantile(0.25) > 1 || *p.Latency.Quantile(0.95) < 75 {
		t.Errorf("first step: %+v", p)
	}
	if points[1].Requests != 0 || points[2].Requests != 1 {
		t.Errorf("%+v", points)
	}
	if hour, err := db.RouteTraffic(r.ID, at.Add(-time.Hour), time.Hour); err != nil || len(hour) != 1 || hour[0].Requests != 21 {
		t.Errorf("by the hour: %+v %v", hour, err)
	}

	// Pruning drops old steps and routes that are gone
	count := func() (n int) {
		_ = db.QueryRow(`SELECT COUNT(*) FROM route_traffic`).Scan(&n)
		return
	}
	if err := db.PruneSamples(at.Add(-time.Hour)); err != nil || count() != 5 {
		t.Errorf("%d rows, want 5 without route 999's (%v)", count(), err)
	}
	if err := db.PruneSamples(at.Add(10 * time.Minute)); err != nil || count() != 2 {
		t.Errorf("%d rows, want 2 (%v)", count(), err)
	}
}

func TestTrafficCounts(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UTC()
	since := now.Add(-2 * time.Hour)
	add := func(at time.Time, traffic map[int64]lb.Traffic) {
		t.Helper()
		if err := db.AddRouteTraffic(at, traffic); err != nil {
			t.Fatal(err)
		}
	}
	// Two hours ago: route 1 busy; an hour ago measured and quiet; now
	// route 2's connections. Nothing older than since counts.
	add(since.Add(-2*time.Hour), map[int64]lb.Traffic{1: {Requests: 99}, AllRoutes: {Requests: 99}})
	add(since, map[int64]lb.Traffic{1: {Requests: 5, Err5xx: 2}, AllRoutes: {Requests: 5}})
	add(since.Add(time.Hour), map[int64]lb.Traffic{AllRoutes: {}})
	add(now, map[int64]lb.Traffic{1: {Requests: 1}, 2: {Connections: 3}, AllRoutes: {Requests: 1}})

	counts, errs, err := db.TrafficCounts(since, time.Hour)
	if err != nil || len(counts) != 2 || len(counts[1]) != 3 {
		t.Fatalf("%v %v", counts, err)
	}
	if *counts[1][0] != 5 || *errs[1][0] != 2 || *counts[1][1] != 0 || *counts[1][2] != 1 || *counts[2][2] != 3 || *counts[2][0] != 0 {
		t.Errorf("counts %v errors %v", counts, errs)
	}
	// A step nobody measured is nil
	add(now, map[int64]lb.Traffic{})
	db.Exec(`DELETE FROM route_traffic WHERE route_id = 0 AND at = ?`, since.Add(time.Hour).Truncate(TrafficStep).Unix())
	if counts, _, _ = db.TrafficCounts(since, time.Hour); counts[1][1] != nil {
		t.Errorf("unmeasured step: %v", *counts[1][1])
	}
}
