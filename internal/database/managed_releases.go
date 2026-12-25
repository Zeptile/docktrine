package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const metaManagedReleases = "managed_database_releases"

// ManagedReleases are the images of managed databases' engine that were
// found in its registry.
type ManagedReleases struct {
	CheckedAt time.Time `json:"checked_at"`
	// With their digest; those on another system release than a database's
	// have none, as nothing goes to them
	Images []string `json:"images"`
}

// ManagedReleases returns what was found last, or nil.
func (db *DB) ManagedReleases() (*ManagedReleases, error) {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS docktrine_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		return nil, err
	}
	var value string
	err := db.QueryRow(`SELECT value FROM docktrine_meta WHERE key = ?`, metaManagedReleases).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r := &ManagedReleases{}
	return r, json.Unmarshal([]byte(value), r)
}

func (db *DB) SetManagedReleases(r *ManagedReleases) error {
	value, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS docktrine_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO docktrine_meta (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, metaManagedReleases, string(value))
	return err
}
