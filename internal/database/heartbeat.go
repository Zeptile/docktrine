package database

import (
	"database/sql"
	"errors"
	"time"
)

// The heartbeat: a URL pinged on a schedule, so that a monitor elsewhere
// notices when the pings stop. One row, or none when it's off.
const heartbeatTable = `CREATE TABLE IF NOT EXISTS heartbeat (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	-- Encrypted: whoever knows it can ping in Docktrine's place
	url BLOB NOT NULL,
	-- The url's server, to show
	host TEXT NOT NULL,
	every_minutes INTEGER NOT NULL,
	last_attempt DATETIME,
	last_success DATETIME,
	-- Since the last success
	failures INTEGER NOT NULL DEFAULT 0,
	last_error TEXT NOT NULL DEFAULT ''
)`

// AlertHeartbeat is the kind of the alert about pings that don't get
// through; the subject is the url's server.
const AlertHeartbeat = "heartbeat"

// Heartbeat is the URL to ping, and how the last pings went.
type Heartbeat struct {
	URL          []byte     `json:"-"`
	Host         string     `json:"host"`
	EveryMinutes int        `json:"every_minutes"`
	LastAttempt  *time.Time `json:"last_attempt,omitempty"`
	LastSuccess  *time.Time `json:"last_success,omitempty"`
	Failures     int        `json:"failures"`
	LastError    string     `json:"last_error,omitempty"`
}

// GetHeartbeat returns the heartbeat, or nil when it's off.
func (db *DB) GetHeartbeat() (*Heartbeat, error) {
	var b Heartbeat
	var attempt, success sql.NullTime
	err := db.QueryRow(`SELECT url, host, every_minutes, last_attempt, last_success, failures, last_error FROM heartbeat`).
		Scan(&b.URL, &b.Host, &b.EveryMinutes, &attempt, &success, &b.Failures, &b.LastError)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if attempt.Valid {
		b.LastAttempt = &attempt.Time
	}
	if success.Valid {
		b.LastSuccess = &success.Time
	}
	return &b, nil
}

// SaveHeartbeat sets the URL and the schedule. How earlier pings went is
// forgotten.
func (db *DB) SaveHeartbeat(url []byte, host string, everyMinutes int) error {
	_, err := db.Exec(`INSERT OR REPLACE INTO heartbeat (id, url, host, every_minutes) VALUES (1, ?, ?, ?)`, url, host, everyMinutes)
	return err
}

// SetHeartbeatInterval changes only the schedule. False when it's off.
func (db *DB) SetHeartbeatInterval(everyMinutes int) (bool, error) {
	return changed(db.Exec(`UPDATE heartbeat SET every_minutes = ?`, everyMinutes))
}

// DeleteHeartbeat turns it off.
func (db *DB) DeleteHeartbeat() error {
	_, err := db.Exec(`DELETE FROM heartbeat`)
	return err
}

// StartHeartbeat records a ping before it's made. False when the URL isn't
// the current one any more.
func (db *DB) StartHeartbeat(url []byte, now time.Time) (bool, error) {
	return changed(db.Exec(`UPDATE heartbeat SET last_attempt = ? WHERE url = ?`, now.UTC(), url))
}

// FinishHeartbeat records how a ping went; reason is empty when it got
// through. False when the URL isn't the current one any more.
func (db *DB) FinishHeartbeat(url []byte, reason string, now time.Time) (bool, error) {
	if reason == "" {
		return changed(db.Exec(`UPDATE heartbeat SET last_success = ?, failures = 0, last_error = '' WHERE url = ?`, now.UTC(), url))
	}
	return changed(db.Exec(`UPDATE heartbeat SET failures = failures + 1, last_error = ? WHERE url = ?`, truncate(reason, 500), url))
}

func changed(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
