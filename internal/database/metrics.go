package database

import (
	"strings"
	"time"
)

// Metrics the dashboard samples every few minutes and keeps for a month.
const (
	MetricCPU        = "cpu"       // percent of all CPUs, over a second
	MetricMemory     = "memory"    // percent of memory in use
	MetricDisk       = "disk"      // percent of Docker's disk in use
	MetricDiskUsed   = "disk_used" // bytes
	MetricRegistry   = "registry"  // bytes the built-in registry stores
	MetricRegUnused  = "registry_unused"
	MetricBackupKept = "backups" // bytes of every kept backup
	// SubjectDocktrine holds samples about Docktrine itself rather than a server
	SubjectDocktrine = ""
)

const samplesTable = `CREATE TABLE IF NOT EXISTS metric_samples (
	at INTEGER NOT NULL,
	subject TEXT NOT NULL,
	metric TEXT NOT NULL,
	value REAL NOT NULL
)`

const samplesIndex = `CREATE INDEX IF NOT EXISTS metric_samples_by_series ON metric_samples (subject, metric, at)`

// Sample is one reading of a metric, for a server or for Docktrine.
type Sample struct {
	At      time.Time
	Subject string
	Metric  string
	Value   float64
}

// RecordSamples stores readings taken together.
func (db *DB) RecordSamples(samples []Sample) error {
	if len(samples) == 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, s := range samples {
		if _, err := tx.Exec(`INSERT INTO metric_samples (at, subject, metric, value) VALUES (?, ?, ?, ?)`,
			s.At.Unix(), s.Subject, s.Metric, s.Value); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Point is a reading in a series.
type Point struct {
	At    time.Time `json:"at"`
	Value float64   `json:"value"`
}

// Series returns a subject's readings of some metrics since a time, oldest
// first, keyed by metric.
func (db *DB) Series(subject string, since time.Time, metrics ...string) (map[string][]Point, error) {
	out := map[string][]Point{}
	if len(metrics) == 0 {
		return out, nil
	}
	args := []any{subject, since.Unix()}
	for _, m := range metrics {
		args = append(args, m)
		out[m] = []Point{}
	}
	rows, err := db.Query(`SELECT at, metric, value FROM metric_samples
		WHERE subject = ? AND at >= ? AND metric IN (?`+strings.Repeat(", ?", len(metrics)-1)+`)
		ORDER BY at`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var at int64
		var metric string
		var value float64
		if err := rows.Scan(&at, &metric, &value); err != nil {
			return nil, err
		}
		out[metric] = append(out[metric], Point{time.Unix(at, 0).UTC(), value})
	}
	return out, rows.Err()
}

// PruneSamples deletes readings older than a time, and the traffic of
// routes that are gone.
func (db *DB) PruneSamples(before time.Time) error {
	if _, err := db.Exec(`DELETE FROM metric_samples WHERE at < ?`, before.Unix()); err != nil {
		return err
	}
	_, err := db.Exec(`DELETE FROM route_traffic WHERE at < ?
		OR route_id != ? AND route_id NOT IN (SELECT id FROM lb_routes)`, before.Unix(), AllRoutes)
	return err
}

// growthWindow is how far back PerDay looks.
const growthWindow = 7 * 24 * time.Hour

// PerDay fits a line to the last week of a series and says by how much it
// grows in a day. It needs a day of history; ok is false with less.
func PerDay(points []Point, now time.Time) (perDay float64, ok bool) {
	var xs, ys []float64
	for _, p := range points {
		if p.At.After(now.Add(-growthWindow)) {
			xs = append(xs, p.At.Sub(now).Hours()/24)
			ys = append(ys, p.Value)
		}
	}
	if len(xs) < 2 || xs[len(xs)-1]-xs[0] < 1 {
		return 0, false
	}
	var mx, my float64
	for i := range xs {
		mx += xs[i]
		my += ys[i]
	}
	mx /= float64(len(xs))
	my /= float64(len(ys))
	var num, den float64
	for i := range xs {
		num += (xs[i] - mx) * (ys[i] - my)
		den += (xs[i] - mx) * (xs[i] - mx)
	}
	return num / den, true
}
