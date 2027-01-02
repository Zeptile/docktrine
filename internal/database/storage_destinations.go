package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Places that Docktrine stores things in
// (docs/roadmap/blob-storage-details.md#tables). internal/storage/destinations
// knows what is in settings, credentials and provides.
const storageDestinationTables = `
CREATE TABLE IF NOT EXISTS storage_destinations (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	uid TEXT UNIQUE NOT NULL,
	name TEXT UNIQUE NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN ('local', 'node', 's3', 'cluster')),
	-- Of a node's disk. Without its node it can't be reached any more
	server_id INTEGER REFERENCES servers(id) ON DELETE SET NULL,
	-- Where it is, and what it was seen to be able to do: JSON
	settings TEXT NOT NULL DEFAULT '{}',
	-- JSON, encrypted
	credentials BLOB,
	provides TEXT NOT NULL DEFAULT '{}',
	state TEXT NOT NULL CHECK (state IN ('checking', 'ok', 'failing', 'removing')),
	message TEXT NOT NULL DEFAULT '',
	checked_at DATETIME,
	created_by TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
)`

// Kinds of a destination.
const (
	DestinationLocal   = "local"
	DestinationNode    = "node"
	DestinationS3      = "s3"
	DestinationCluster = "cluster"
)

// States of a destination.
const (
	DestinationChecking = "checking"
	DestinationOK       = "ok"
	// The last check failed: the message says why
	DestinationFailing  = "failing"
	DestinationRemoving = "removing"
)

var (
	ErrDestinationExists = errors.New("there is a destination with this name already")
	ErrNoDestination     = errors.New("there is no such destination")
)

// StorageDestination is a place to store things.
type StorageDestination struct {
	ID       int64           `json:"-"`
	UID      string          `json:"-"`
	Name     string          `json:"name"`
	Kind     string          `json:"kind"`
	ServerID *int64          `json:"-"`
	Settings json.RawMessage `json:"settings"`
	// Encrypted
	Credentials []byte          `json:"-"`
	Provides    json.RawMessage `json:"provides"`
	State       string          `json:"state"`
	Message     string          `json:"message,omitempty"`
	CheckedAt   *time.Time      `json:"checked_at,omitempty"`
	CreatedBy   string          `json:"created_by"`
	CreatedAt   time.Time       `json:"created_at"`
}

const destinationColumns = `id, uid, name, kind, server_id, settings, credentials, provides, state, message, checked_at, created_by, created_at`

func scanDestination(row interface{ Scan(...any) error }) (*StorageDestination, error) {
	var d StorageDestination
	var server sql.NullInt64
	var checked sql.NullTime
	var settings, provides string
	if err := row.Scan(&d.ID, &d.UID, &d.Name, &d.Kind, &server, &settings, &d.Credentials, &provides,
		&d.State, &d.Message, &checked, &d.CreatedBy, &d.CreatedAt); err != nil {
		return nil, err
	}
	if server.Valid {
		d.ServerID = &server.Int64
	}
	d.Settings, d.Provides, d.CheckedAt = json.RawMessage(settings), json.RawMessage(provides), timeOrNil(checked)
	return &d, nil
}

// AddStorageDestination saves a new one, and sets its ID and when.
func (db *DB) AddStorageDestination(d *StorageDestination) error {
	d.CreatedAt = time.Now().UTC()
	res, err := db.Exec(`INSERT INTO storage_destinations (uid, name, kind, server_id, settings, credentials, provides, state, message, checked_at, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (name) DO NOTHING`, d.UID, d.Name, d.Kind, d.ServerID, string(d.Settings),
		d.Credentials, string(d.Provides), d.State, d.Message, utcOrNil(d.CheckedAt), d.CreatedBy, d.CreatedAt)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrDestinationExists
	}
	d.ID, err = res.LastInsertId()
	return err
}

// ListStorageDestinations returns all of them, by name.
func (db *DB) ListStorageDestinations() ([]*StorageDestination, error) {
	rows, err := db.Query(`SELECT ` + destinationColumns + ` FROM storage_destinations ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []*StorageDestination{}
	for rows.Next() {
		d, err := scanDestination(rows)
		if err != nil {
			return nil, err
		}
		all = append(all, d)
	}
	return all, rows.Err()
}

// GetStorageDestination is the one with this name, or ErrNoDestination.
func (db *DB) GetStorageDestination(name string) (*StorageDestination, error) {
	return db.storageDestination(`name = ?`, name)
}

// StorageDestinationByUID is the one with this uid, or ErrNoDestination.
func (db *DB) StorageDestinationByUID(uid string) (*StorageDestination, error) {
	return db.storageDestination(`uid = ?`, uid)
}

// StorageDestinationByID is the one with this ID, or ErrNoDestination.
func (db *DB) StorageDestinationByID(id int64) (*StorageDestination, error) {
	return db.storageDestination(`id = ?`, id)
}

func (db *DB) storageDestination(where string, arg any) (*StorageDestination, error) {
	d, err := scanDestination(db.QueryRow(`SELECT `+destinationColumns+` FROM storage_destinations WHERE `+where, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoDestination
	}
	return d, err
}

// SetStorageDestinationCheck records how a check went, unless where it is or
// its keys were changed since d was read, or it's being removed.
func (db *DB) SetStorageDestinationCheck(d *StorageDestination) error {
	_, err := db.Exec(`UPDATE storage_destinations SET state = ?, message = ?, provides = ?, checked_at = ?
		WHERE id = ? AND settings = ? AND credentials IS ? AND state <> ?`, d.State, d.Message, string(d.Provides),
		utcOrNil(d.CheckedAt), d.ID, string(d.Settings), d.Credentials, DestinationRemoving)
	return err
}

// ErrDestinationChanged: someone else was faster.
var ErrDestinationChanged = errors.New("the destination was changed or removed meanwhile")

// ChangeStorageDestination saves where d is, its keys and how trying it went.
// was is d as it was read before.
func (db *DB) ChangeStorageDestination(was, d *StorageDestination) error {
	res, err := db.Exec(`UPDATE storage_destinations SET settings = ?, credentials = ?, provides = ?, state = ?, message = ?, checked_at = ?
		WHERE id = ? AND settings = ? AND credentials IS ? AND state <> ?`, string(d.Settings), d.Credentials, string(d.Provides), d.State, d.Message,
		utcOrNil(d.CheckedAt), was.ID, string(was.Settings), was.Credentials, DestinationRemoving)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrDestinationChanged
	}
	return nil
}

// DestinationUse is what a destination is for and what is in it.
type DestinationUse struct {
	// Everyone's backups go there, unless an app says otherwise
	Default bool `json:"default"`
	// Environments that say so themselves, as app/env
	Apps []string `json:"apps"`
	// Backups that can be restored from there, and how many of those are in
	// no other place
	Backups  int `json:"backups"`
	OnlyHere int `json:"only_here"`
	// Bytes of those
	Bytes int64 `json:"bytes"`
}

// DestinationUse says what a destination is for.
func (db *DB) DestinationUse(d *StorageDestination) (*DestinationUse, error) {
	return destinationUse(db, d)
}

func destinationUse(q querier, d *StorageDestination) (*DestinationUse, error) {
	u := &DestinationUse{Apps: []string{}}
	if err := q.QueryRow(`SELECT EXISTS (SELECT 1 FROM storage_uses WHERE destination_id = ?)`, d.ID).Scan(&u.Default); err != nil {
		return nil, err
	}
	rows, err := q.Query(`SELECT a.name || '/' || e.name FROM environments e JOIN apps a ON a.id = e.app_id
		WHERE instr(COALESCE(e.backup_places, ''), ?) > 0 ORDER BY 1`, d.UID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		u.Apps = append(u.Apps, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// On the node of one that failed there it isn't
	err = q.QueryRow(`SELECT COUNT(*), COALESCE(SUM(c.size), 0), COALESCE(SUM(b.status <> ? AND NOT EXISTS (SELECT 1 FROM backup_copies o
			WHERE o.backup_id = c.backup_id AND o.uid <> c.uid AND o.status = ?)), 0)
		FROM backup_copies c JOIN backups b ON b.id = c.backup_id WHERE c.destination_id = ? AND c.status = ?`,
		BackupSucceeded, CopySucceeded, d.ID, CopySucceeded).Scan(&u.Backups, &u.Bytes, &u.OnlyHere)
	return u, err
}

// DestinationUsedError is why a destination can't be removed.
type DestinationUsedError struct{ Reason string }

func (e *DestinationUsedError) Error() string { return e.Reason }

// RemoveStorageDestination forgets a destination and the copies in it. What is
// stored there stays. Backups that are in no other place aren't listed any
// more. It's refused while anything goes there.
func (db *DB) RemoveStorageDestination(d *StorageDestination) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// First a write, so that nothing comes in between
	if err := changeOne(tx, `UPDATE storage_destinations SET state = ? WHERE id = ?`, DestinationRemoving, d.ID); errors.Is(err, sql.ErrNoRows) {
		return ErrNoDestination
	} else if err != nil {
		return err
	}
	use, err := destinationUse(tx, d)
	if err != nil {
		return err
	}
	if use.Default {
		return &DestinationUsedError{"new backups go to " + d.Name + ". Send them elsewhere first"}
	}
	if len(use.Apps) > 0 {
		return &DestinationUsedError{fmt.Sprintf("the backups of %s go to %s. Send them elsewhere first", strings.Join(use.Apps, ", "), d.Name)}
	}
	var running int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM backup_copies WHERE destination_id = ? AND status = ?`, d.ID, CopyRunning).Scan(&running); err != nil {
		return err
	}
	if running > 0 {
		return &DestinationUsedError{"a backup is being sent to " + d.Name + ". Try again when it's done"}
	}
	if _, err := tx.Exec(`DELETE FROM backup_copies WHERE destination_id = ?`, d.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM backups WHERE status = ? AND NOT EXISTS (SELECT 1 FROM backup_copies c
		WHERE c.backup_id = backups.id AND c.status IN (?, ?))`, BackupElsewhere, CopySucceeded, CopyRunning); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM storage_destinations WHERE id = ?`, d.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// NewestCopyIn is the uid of the newest good copy in a destination, or empty.
func (db *DB) NewestCopyIn(id int64) (uid string, err error) {
	err = db.QueryRow(`SELECT uid FROM backup_copies WHERE destination_id = ? AND status = ? ORDER BY backup_id DESC LIMIT 1`, id, CopySucceeded).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return uid, err
}
