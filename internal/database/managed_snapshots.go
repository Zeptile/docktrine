package database

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Snapshots of managed databases (docs/roadmap/managed-databases.md#snapshots):
// where each database keeps them, and which there are. The repository is the
// truth about what can be restored; these rows add who and why, and those
// that failed.
const managedSnapshotTables = `
CREATE TABLE IF NOT EXISTS managed_database_targets (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	database_id INTEGER NOT NULL REFERENCES managed_databases(id) ON DELETE CASCADE,
	kind TEXT NOT NULL,
	keep_days INTEGER NOT NULL,
	-- HH:MM, UTC
	daily_at TEXT NOT NULL,
	state TEXT NOT NULL,
	message TEXT NOT NULL DEFAULT '',
	paused_at DATETIME,
	-- Up to when the log is in it
	archived_to DATETIME,
	used_bytes INTEGER NOT NULL DEFAULT 0,
	UNIQUE (database_id, kind)
);
CREATE TABLE IF NOT EXISTS managed_database_snapshots (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	target_id INTEGER NOT NULL REFERENCES managed_database_targets(id) ON DELETE CASCADE,
	-- The repository's name for it; empty until it's taken
	label TEXT NOT NULL DEFAULT '',
	type TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL,
	note TEXT NOT NULL DEFAULT '',
	created_by TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL,
	message TEXT NOT NULL DEFAULT '',
	-- What it added to the repository, and the data it is of
	size_bytes INTEGER NOT NULL DEFAULT 0,
	data_bytes INTEGER NOT NULL DEFAULT 0,
	wal_start TEXT NOT NULL DEFAULT '',
	started_at DATETIME NOT NULL,
	-- What it can be restored to begins here
	finished_at DATETIME
);
CREATE INDEX IF NOT EXISTS managed_database_snapshots_target ON managed_database_snapshots (target_id, id);
CREATE UNIQUE INDEX IF NOT EXISTS managed_database_one_snapshot
	ON managed_database_snapshots (target_id) WHERE status = 'running';
CREATE TABLE IF NOT EXISTS managed_database_gaps (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	target_id INTEGER NOT NULL REFERENCES managed_database_targets(id) ON DELETE CASCADE,
	from_at DATETIME NOT NULL,
	-- NULL until a snapshot after it
	to_at DATETIME
);
`

// TargetNode keeps snapshots on the database's own node.
const TargetNode = "node"

// States of a target.
const (
	// Not archiving yet
	TargetSetup = "setup"
	TargetOK    = "ok"
	// It couldn't be set up
	TargetFailing = "failing"
	// The log waits on the node for too long
	TargetBehind = "behind"
	// As behind, and it would fill the disk within a day
	TargetFilling = "filling"
	// Nothing is archived, since the disk is nearly full
	TargetPaused = "paused"
)

// Statuses of a snapshot.
const (
	SnapshotRunning = "running"
	SnapshotOK      = "ok"
	SnapshotFailed  = "failed"
	// Its database was stopped meanwhile: nothing is wrong
	SnapshotCancelled = "cancelled"
)

// Why a snapshot is taken.
const (
	SnapshotScheduled = "scheduled"
	SnapshotManual    = "manual"
)

const (
	defaultKeepDays = 7
	defaultDailyAt  = "03:00"
)

// ErrSnapshotRunning: one at a time per target.
var ErrSnapshotRunning = errors.New("a snapshot of this database is being taken already")

// ManagedTarget is a place a database's snapshots are kept in.
type ManagedTarget struct {
	ID         int64  `json:"-"`
	DatabaseID int64  `json:"-"`
	Kind       string `json:"kind"`
	KeepDays   int    `json:"keep_days"`
	// HH:MM, UTC
	DailyAt  string     `json:"daily_at"`
	State    string     `json:"state"`
	Message  string     `json:"message,omitempty"`
	PausedAt *time.Time `json:"paused_at,omitempty"`
	// Up to when the log is in it
	ArchivedTo *time.Time `json:"archived_to,omitempty"`
	UsedBytes  int64      `json:"used_bytes"`
}

// ManagedSnapshot is one snapshot, or a try at one.
type ManagedSnapshot struct {
	ID       int64 `json:"id"`
	TargetID int64 `json:"-"`
	// The kind of target it's in
	Target string `json:"target"`
	Label  string `json:"label,omitempty"`
	// full or incremental
	Type      string `json:"type,omitempty"`
	Reason    string `json:"reason"`
	Note      string `json:"note,omitempty"`
	CreatedBy string `json:"created_by"`
	Status    string `json:"status"`
	Message   string `json:"message,omitempty"`
	// What it added to the target, and the data it is of
	SizeBytes  int64      `json:"size_bytes"`
	DataBytes  int64      `json:"data_bytes"`
	WALStart   string     `json:"-"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// ManagedGap is a time that can't be restored to: its log is missing.
type ManagedGap struct {
	From time.Time `json:"from"`
	// None while there is no snapshot after it
	To *time.Time `json:"to,omitempty"`
}

// EnsureManagedTarget returns a database's target, made with the defaults
// if it has none.
func (db *DB) EnsureManagedTarget(databaseID int64, kind string) (*ManagedTarget, error) {
	t, err := db.managedTarget(databaseID, kind)
	if !errors.Is(err, sql.ErrNoRows) {
		return t, err
	}
	if _, err := db.Exec(`INSERT INTO managed_database_targets (database_id, kind, keep_days, daily_at, state)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, databaseID, kind, defaultKeepDays, defaultDailyAt, TargetSetup); err != nil {
		return nil, err
	}
	return db.managedTarget(databaseID, kind)
}

func (db *DB) managedTarget(databaseID int64, kind string) (*ManagedTarget, error) {
	t := &ManagedTarget{DatabaseID: databaseID, Kind: kind}
	var paused, archived sql.NullTime
	if err := db.QueryRow(`SELECT id, keep_days, daily_at, state, message, paused_at, archived_to, used_bytes
		FROM managed_database_targets WHERE database_id = ? AND kind = ?`, databaseID, kind).
		Scan(&t.ID, &t.KeepDays, &t.DailyAt, &t.State, &t.Message, &paused, &archived, &t.UsedBytes); err != nil {
		return nil, err
	}
	t.PausedAt, t.ArchivedTo = timeOrNil(paused), timeOrNil(archived)
	return t, nil
}

func timeOrNil(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

// SetManagedTargetSchedule changes how long a target keeps snapshots, and
// when one is taken.
func (db *DB) SetManagedTargetSchedule(id int64, keepDays int, dailyAt string) error {
	_, err := db.Exec(`UPDATE managed_database_targets SET keep_days = ?, daily_at = ? WHERE id = ?`, keepDays, dailyAt, id)
	return err
}

// SetManagedTargetState records how archiving to a target goes. A nil
// archivedTo leaves what was known.
func (db *DB) SetManagedTargetState(id int64, state, message string, pausedAt, archivedTo *time.Time) error {
	_, err := db.Exec(`UPDATE managed_database_targets SET state = ?, message = ?, paused_at = ?,
		archived_to = COALESCE(?, archived_to) WHERE id = ?`, state, message, utcOrNil(pausedAt), utcOrNil(archivedTo), id)
	return err
}

func utcOrNil(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC()
}

// BeginManagedSnapshot records that a snapshot is being taken. The database
// has to run.
func (db *DB) BeginManagedSnapshot(t *ManagedTarget, reason, note, by string) (*ManagedSnapshot, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var state string
	var busy bool
	if err := tx.QueryRow(`SELECT state, EXISTS (SELECT 1 FROM managed_database_snapshots WHERE target_id = ? AND status = ?)
		FROM managed_databases WHERE id = ?`, t.ID, SnapshotRunning, t.DatabaseID).Scan(&state, &busy); err != nil {
		return nil, err
	}
	if state != ManagedRunning {
		return nil, fmt.Errorf("%w: it is %s", ErrDatabaseState, state)
	}
	if busy {
		return nil, ErrSnapshotRunning
	}
	s := &ManagedSnapshot{TargetID: t.ID, Target: t.Kind, Reason: reason, Note: note, CreatedBy: by,
		Status: SnapshotRunning, StartedAt: time.Now().UTC()}
	res, err := tx.Exec(`INSERT INTO managed_database_snapshots (target_id, reason, note, created_by, status, started_at)
		VALUES (?, ?, ?, ?, ?, ?)`, s.TargetID, s.Reason, s.Note, s.CreatedBy, s.Status, s.StartedAt)
	if err != nil {
		return nil, err
	}
	if s.ID, err = res.LastInsertId(); err != nil {
		return nil, err
	}
	return s, tx.Commit()
}

// SaveManagedSnapshot saves what became of a snapshot.
func (db *DB) SaveManagedSnapshot(s *ManagedSnapshot) error {
	_, err := db.Exec(`UPDATE managed_database_snapshots SET label = ?, type = ?, status = ?, message = ?, size_bytes = ?,
		data_bytes = ?, wal_start = ?, finished_at = ? WHERE id = ?`, s.Label, s.Type, s.Status, s.Message, s.SizeBytes,
		s.DataBytes, s.WALStart, utcOrNil(s.FinishedAt), s.ID)
	return err
}

// SyncManagedTarget makes the rows match what the target really holds:
// snapshots that expired there go, ones nobody recorded are added, and the
// gaps are replaced. Failed tries older than before go too.
func (db *DB) SyncManagedTarget(t *ManagedTarget, found []ManagedSnapshot, gaps []ManagedGap, usedBytes int64, before time.Time) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT id, label FROM managed_database_snapshots WHERE target_id = ? AND status = ?`, t.ID, SnapshotOK)
	if err != nil {
		return err
	}
	defer rows.Close()
	known := map[string]int64{}
	for rows.Next() {
		var id int64
		var label string
		if err := rows.Scan(&id, &label); err != nil {
			return err
		}
		known[label] = id
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, s := range found {
		if _, ok := known[s.Label]; ok {
			delete(known, s.Label)
			continue
		}
		if _, err := tx.Exec(`INSERT INTO managed_database_snapshots
			(target_id, label, type, reason, status, message, size_bytes, data_bytes, wal_start, started_at, finished_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, t.ID, s.Label, s.Type, SnapshotScheduled, SnapshotOK, s.Message,
			s.SizeBytes, s.DataBytes, s.WALStart, s.StartedAt.UTC(), utcOrNil(s.FinishedAt)); err != nil {
			return err
		}
	}
	for _, id := range known {
		if _, err := tx.Exec(`DELETE FROM managed_database_snapshots WHERE id = ?`, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM managed_database_snapshots WHERE target_id = ? AND status IN (?, ?) AND started_at < ?`,
		t.ID, SnapshotFailed, SnapshotCancelled, before.UTC()); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM managed_database_gaps WHERE target_id = ?`, t.ID); err != nil {
		return err
	}
	for _, g := range gaps {
		if _, err := tx.Exec(`INSERT INTO managed_database_gaps (target_id, from_at, to_at) VALUES (?, ?, ?)`,
			t.ID, g.From.UTC(), utcOrNil(g.To)); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE managed_database_targets SET used_bytes = ? WHERE id = ?`, usedBytes, t.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// ListManagedSnapshots returns a database's snapshots, newest first.
func (db *DB) ListManagedSnapshots(databaseID int64) ([]ManagedSnapshot, error) {
	return db.querySnapshots(`WHERE t.database_id = ? ORDER BY s.started_at DESC, s.id DESC`, databaseID)
}

// RunningManagedSnapshots returns those being taken of a database.
func (db *DB) RunningManagedSnapshots(databaseID int64) ([]ManagedSnapshot, error) {
	return db.querySnapshots(`WHERE t.database_id = ? AND s.status = ? ORDER BY s.id`, databaseID, SnapshotRunning)
}

func (db *DB) querySnapshots(where string, args ...any) ([]ManagedSnapshot, error) {
	rows, err := db.Query(`SELECT s.id, s.target_id, t.kind, s.label, s.type, s.reason, s.note, s.created_by, s.status, s.message,
		s.size_bytes, s.data_bytes, s.wal_start, s.started_at, s.finished_at
		FROM managed_database_snapshots s JOIN managed_database_targets t ON t.id = s.target_id `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []ManagedSnapshot{}
	for rows.Next() {
		var s ManagedSnapshot
		var finished sql.NullTime
		if err := rows.Scan(&s.ID, &s.TargetID, &s.Target, &s.Label, &s.Type, &s.Reason, &s.Note, &s.CreatedBy, &s.Status,
			&s.Message, &s.SizeBytes, &s.DataBytes, &s.WALStart, &s.StartedAt, &finished); err != nil {
			return nil, err
		}
		s.FinishedAt = timeOrNil(finished)
		list = append(list, s)
	}
	return list, rows.Err()
}

// ListManagedGaps returns the times a target can't be restored to.
func (db *DB) ListManagedGaps(targetID int64) ([]ManagedGap, error) {
	rows, err := db.Query(`SELECT from_at, to_at FROM managed_database_gaps WHERE target_id = ? ORDER BY from_at`, targetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []ManagedGap{}
	for rows.Next() {
		var g ManagedGap
		var to sql.NullTime
		if err := rows.Scan(&g.From, &to); err != nil {
			return nil, err
		}
		g.To = timeOrNil(to)
		list = append(list, g)
	}
	return list, rows.Err()
}
