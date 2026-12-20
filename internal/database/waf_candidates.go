package database

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// The firewall's patch candidates (wafcandidates): the last list built,
// kept as JSON since it is only ever read whole, and the CVEs an admin
// skipped, which hide from every list until unskipped.

const wafCandidateTables = `CREATE TABLE IF NOT EXISTS waf_candidates (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	-- The last list that built, or '' before any did
	list TEXT NOT NULL DEFAULT '',
	built_at DATETIME,
	-- The last attempt, and its error when it failed
	attempted_at DATETIME NOT NULL,
	error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS waf_candidate_skips (
	cve TEXT PRIMARY KEY,
	reason TEXT NOT NULL,
	skipped_by TEXT NOT NULL,
	skipped_at DATETIME NOT NULL
)`

// WAFCandidates is the stored state of the list.
type WAFCandidates struct {
	// JSON, empty before a list built
	List        string
	BuiltAt     *time.Time
	AttemptedAt time.Time
	Error       string
}

// GetWAFCandidates returns the stored list, or nil before any attempt.
func (db *DB) GetWAFCandidates() (*WAFCandidates, error) {
	var w WAFCandidates
	var built sql.NullTime
	err := db.QueryRow(`SELECT list, built_at, attempted_at, error FROM waf_candidates WHERE id = 1`).
		Scan(&w.List, &built, &w.AttemptedAt, &w.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if built.Valid {
		w.BuiltAt = &built.Time
	}
	return &w, nil
}

// SaveWAFCandidates records a list that built.
func (db *DB) SaveWAFCandidates(list string, at time.Time) error {
	_, err := db.Exec(`INSERT INTO waf_candidates (id, list, built_at, attempted_at, error) VALUES (1, ?, ?, ?, '')
		ON CONFLICT(id) DO UPDATE SET list = excluded.list, built_at = excluded.built_at,
			attempted_at = excluded.attempted_at, error = ''`, list, at.UTC(), at.UTC())
	return err
}

// FailWAFCandidates records an attempt that failed, keeping the last list.
func (db *DB) FailWAFCandidates(at time.Time, msg string) error {
	_, err := db.Exec(`INSERT INTO waf_candidates (id, attempted_at, error) VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET attempted_at = excluded.attempted_at, error = excluded.error`, at.UTC(), msg)
	return err
}

// WAFCandidateSkip is a CVE an admin chose not to patch.
type WAFCandidateSkip struct {
	CVE       string    `json:"cve"`
	Reason    string    `json:"reason"`
	SkippedBy string    `json:"skipped_by"`
	SkippedAt time.Time `json:"skipped_at"`
}

// ListWAFCandidateSkips returns the skipped CVEs, newest first.
func (db *DB) ListWAFCandidateSkips() ([]WAFCandidateSkip, error) {
	rows, err := db.Query(`SELECT cve, reason, skipped_by, skipped_at FROM waf_candidate_skips ORDER BY skipped_at DESC, cve`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WAFCandidateSkip{}
	for rows.Next() {
		var s WAFCandidateSkip
		if err := rows.Scan(&s.CVE, &s.Reason, &s.SkippedBy, &s.SkippedAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// SkipWAFCandidate skips a CVE, replacing an earlier skip's reason.
func (db *DB) SkipWAFCandidate(s WAFCandidateSkip) error {
	_, err := db.Exec(`INSERT INTO waf_candidate_skips (cve, reason, skipped_by, skipped_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(cve) DO UPDATE SET reason = excluded.reason, skipped_by = excluded.skipped_by,
			skipped_at = excluded.skipped_at`, strings.ToUpper(s.CVE), s.Reason, s.SkippedBy, s.SkippedAt.UTC())
	return err
}

// UnskipWAFCandidate removes a skip, reporting whether there was one.
func (db *DB) UnskipWAFCandidate(cve string) (bool, error) {
	res, err := db.Exec(`DELETE FROM waf_candidate_skips WHERE cve = ?`, strings.ToUpper(cve))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
