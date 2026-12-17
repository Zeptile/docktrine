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
