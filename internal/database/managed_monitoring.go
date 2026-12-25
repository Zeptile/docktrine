package database

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// What is measured of managed databases
// (docs/roadmap/managed-databases.md#monitoring): when to alert about it, and
// which queries took how long. The rest are metric samples, whose subject is
// ManagedSubject.

const managedMonitoringTables = `
-- Only of databases whose limits someone changed
CREATE TABLE IF NOT EXISTS managed_database_alerts (
	database_id INTEGER PRIMARY KEY REFERENCES managed_databases(id) ON DELETE CASCADE,
	disk_days INTEGER NOT NULL,
	lag_minutes INTEGER NOT NULL,
	connections_percent INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS managed_database_queries (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	database_id INTEGER NOT NULL REFERENCES managed_databases(id) ON DELETE CASCADE,
	-- The engine's ID for it; empty for all queries together
	query TEXT NOT NULL,
	dbname TEXT NOT NULL,
	-- Without values
	text TEXT NOT NULL,
	UNIQUE (database_id, query, dbname)
);
CREATE TABLE IF NOT EXISTS managed_database_query_hours (
	query_id INTEGER NOT NULL REFERENCES managed_database_queries(id) ON DELETE CASCADE,
	-- When the hour began
	at INTEGER NOT NULL,
	calls INTEGER NOT NULL,
	ms REAL NOT NULL,
	PRIMARY KEY (query_id, at)
) WITHOUT ROWID;
`

// Metrics of a managed database, taken every few minutes.
const (
	MetricManagedSize        = "db_size"        // bytes, all its databases together
	MetricManagedConnections = "db_connections" // the most since the last one
)

// ManagedSubject is whose samples a managed database's are. By ID, as
// another one can have its name later.
func ManagedSubject(databaseID int64) string { return fmt.Sprintf("database:%d", databaseID) }

// MetricManagedDisk is how many bytes are used of the disk its data is on, by
// everything on it. By node: a restore in place stays on the same disk.
func MetricManagedDisk(server string) string { return "db_disk:" + server }

// MetricManagedLag is by how many seconds a replica was behind, the most
// since the last one.
func MetricManagedLag(number int) string { return fmt.Sprintf("db_lag:%d", number) }

// AlertLimits are when a managed database's measurements become alerts.
type AlertLimits struct {
	// The disk is full within so many days
	DiskDays int `json:"disk_days"`
	// A replica is this far behind
	LagMinutes int `json:"lag_minutes"`
	// So many of the connections there can be are taken
	ConnectionsPercent int `json:"connections_percent"`
}

// DefaultAlertLimits are those of a database until someone changes them.
var DefaultAlertLimits = AlertLimits{DiskDays: 14, LagMinutes: 5, ConnectionsPercent: 80}

// ManagedAlertLimits returns a database's limits.
func (db *DB) ManagedAlertLimits(databaseID int64) (AlertLimits, error) {
	l := DefaultAlertLimits
	err := db.QueryRow(`SELECT disk_days, lag_minutes, connections_percent FROM managed_database_alerts WHERE database_id = ?`, databaseID).
		Scan(&l.DiskDays, &l.LagMinutes, &l.ConnectionsPercent)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return l, err
}

func (db *DB) SetManagedAlertLimits(databaseID int64, l AlertLimits) error {
	_, err := db.Exec(`INSERT INTO managed_database_alerts (database_id, disk_days, lag_minutes, connections_percent) VALUES (?, ?, ?, ?)
		ON CONFLICT (database_id) DO UPDATE SET disk_days = excluded.disk_days, lag_minutes = excluded.lag_minutes,
			connections_percent = excluded.connections_percent`, databaseID, l.DiskDays, l.LagMinutes, l.ConnectionsPercent)
	return err
}

// QueryTime is how often a query ran in some time, and how long it took all
// those times together.
type QueryTime struct {
	// The engine's ID for it
	Query string `json:"-"`
	// The PostgreSQL database it ran in
	Database string  `json:"database"`
	Text     string  `json:"text"`
	Calls    int64   `json:"calls"`
	MS       float64 `json:"ms"`
}

// AddManagedQueries adds what ran since the last time to the hour of at. all
// is how many milliseconds every query took together, also those that aren't
// in the list.
func (db *DB) AddManagedQueries(databaseID int64, at time.Time, all float64, list []QueryTime) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	hour := at.Truncate(time.Hour).Unix()
	for _, q := range append([]QueryTime{{MS: all}}, list...) {
		var id int64
		if err := tx.QueryRow(`INSERT INTO managed_database_queries (database_id, query, dbname, text) VALUES (?, ?, ?, ?)
			ON CONFLICT (database_id, query, dbname) DO UPDATE SET text = excluded.text RETURNING id`,
			databaseID, q.Query, q.Database, q.Text).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO managed_database_query_hours (query_id, at, calls, ms) VALUES (?, ?, ?, ?)
			ON CONFLICT (query_id, at) DO UPDATE SET calls = calls + excluded.calls, ms = ms + excluded.ms`,
			id, hour, q.Calls, q.MS); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SlowManagedQueries returns the queries that took the longest together
// since a time, in whole hours, and how long all of them did.
func (db *DB) SlowManagedQueries(databaseID int64, since time.Time, limit int) (list []QueryTime, all float64, err error) {
	hour := since.Truncate(time.Hour).Unix()
	if err := db.QueryRow(`SELECT COALESCE(SUM(h.ms), 0) FROM managed_database_queries q JOIN managed_database_query_hours h ON h.query_id = q.id
		WHERE q.database_id = ? AND q.query = '' AND h.at >= ?`, databaseID, hour).Scan(&all); err != nil {
		return nil, 0, err
	}
	rows, err := db.Query(`SELECT q.query, q.dbname, q.text, SUM(h.calls), SUM(h.ms) FROM managed_database_queries q
		JOIN managed_database_query_hours h ON h.query_id = q.id
		WHERE q.database_id = ? AND q.query != '' AND h.at >= ?
		GROUP BY q.id ORDER BY SUM(h.ms) DESC, q.id LIMIT ?`, databaseID, hour, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	list = []QueryTime{}
	for rows.Next() {
		var q QueryTime
		if err := rows.Scan(&q.Query, &q.Database, &q.Text, &q.Calls, &q.MS); err != nil {
			return nil, 0, err
		}
		list = append(list, q)
	}
	return list, all, rows.Err()
}

// PruneManagedQueries deletes what ran before a time.
func (db *DB) PruneManagedQueries(before time.Time) error {
	if _, err := db.Exec(`DELETE FROM managed_database_query_hours WHERE at < ?`, before.Unix()); err != nil {
		return err
	}
	_, err := db.Exec(`DELETE FROM managed_database_queries WHERE id NOT IN (SELECT query_id FROM managed_database_query_hours)`)
	return err
}
