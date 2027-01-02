package database

import (
	"database/sql"
	"encoding/json"
	"errors"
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
