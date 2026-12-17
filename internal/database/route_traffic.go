package database

import (
	"database/sql"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
)

// Each route's traffic, in steps of five minutes, kept as long as the
// dashboard's samples and pruned with them (PruneSamples). It has a table
// of its own because a percentile can't be averaged: a step keeps its
// latency histogram, so any stretch of steps has an exact enough p95. One
// row per route and step, and none for a route with no traffic in it.

// TrafficStep is the time one row covers.
const TrafficStep = 5 * time.Minute

// AllRoutes is the route ID of every HTTP route's traffic together. It has
// a row for each step the gateway was measured in, even with no traffic:
// that tells a quiet route from one nobody measured.
const AllRoutes int64 = 0

const routeTrafficTable = `CREATE TABLE IF NOT EXISTS route_traffic (
	route_id INTEGER NOT NULL,
	at INTEGER NOT NULL,
	requests INTEGER NOT NULL,
	errors_4xx INTEGER NOT NULL,
	errors_5xx INTEGER NOT NULL,
	connections INTEGER NOT NULL,
	latency BLOB NOT NULL,
	PRIMARY KEY (route_id, at)
) WITHOUT ROWID`

// AddRouteTraffic adds to the step that at is in.
func (db *DB) AddRouteTraffic(at time.Time, traffic map[int64]lb.Traffic) error {
	if len(traffic) == 0 {
		return nil
	}
	step := at.Truncate(TrafficStep).Unix()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, t := range traffic {
		var latency []byte
		err := tx.QueryRow(`SELECT latency FROM route_traffic WHERE route_id = ? AND at = ?`, id, step).Scan(&latency)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO route_traffic (route_id, at, requests, errors_4xx, errors_5xx, connections, latency)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (route_id, at) DO UPDATE SET requests = requests + excluded.requests,
				errors_4xx = errors_4xx + excluded.errors_4xx, errors_5xx = errors_5xx + excluded.errors_5xx,
				connections = connections + excluded.connections, latency = excluded.latency`,
			id, step, t.Requests, t.Err4xx, t.Err5xx, t.Connections,
			lb.UnpackHistogram(latency).Add(t.Latency).Pack()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// TrafficPoint is a route's traffic from At on, for as long as the series'
// step.
type TrafficPoint struct {
	At time.Time
	lb.Traffic
}

// RouteTraffic is a route's traffic since a time in steps of step (a
// multiple of TrafficStep), oldest first. Steps the gateway wasn't
// measured in are missing; a quiet one is there with zeros.
func (db *DB) RouteTraffic(routeID int64, since time.Time, step time.Duration) ([]TrafficPoint, error) {
	rows, err := db.Query(`SELECT a.at, COALESCE(t.requests, 0), COALESCE(t.errors_4xx, 0), COALESCE(t.errors_5xx, 0),
			COALESCE(t.connections, 0), t.latency
		FROM route_traffic a LEFT JOIN route_traffic t ON t.route_id = ? AND t.at = a.at
		WHERE a.route_id = ? AND a.at >= ? ORDER BY a.at`,
		routeID, AllRoutes, since.Truncate(TrafficStep).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TrafficPoint{}
	for rows.Next() {
		var at int64
		var t lb.Traffic
		var latency []byte
		if err := rows.Scan(&at, &t.Requests, &t.Err4xx, &t.Err5xx, &t.Connections, &latency); err != nil {
			return nil, err
		}
		t.Latency = lb.UnpackHistogram(latency)
		start := time.Unix(at, 0).UTC().Truncate(step)
		if n := len(out); n > 0 && out[n-1].At.Equal(start) {
			out[n-1].Add(t)
			continue
		}
		out = append(out, TrafficPoint{At: start, Traffic: t})
	}
	return out, rows.Err()
}
