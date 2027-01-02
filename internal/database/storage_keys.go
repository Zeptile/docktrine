package database

import (
	"database/sql"
	"fmt"
	"time"
)

// The keys that objects in storage are encrypted with (internal/storage).
// One is current: new objects are written with it. Old ones are kept, as
// objects still need them.
const storageKeyTables = `
CREATE TABLE IF NOT EXISTS storage_keys (
	id TEXT PRIMARY KEY,
	key BLOB NOT NULL,
	state TEXT NOT NULL CHECK (state IN ('waiting', 'current', 'old')),
	created_at DATETIME NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS storage_keys_current ON storage_keys (state) WHERE state = 'current'`

const (
	// StorageKeyWaiting: not used before a recovery kit holds it
	StorageKeyWaiting = "waiting"
	StorageKeyCurrent = "current"
	StorageKeyOld     = "old"
)

type StorageKey struct {
	ID        string    `json:"id"`
	Key       []byte    `json:"-"` // encrypted with secret.key
	State     string    `json:"state"`
	CreatedAt time.Time `json:"created_at"`
}

// StorageKeys returns all of them, oldest first.
func (db *DB) StorageKeys() ([]StorageKey, error) {
	rows, err := db.Query(`SELECT id, key, state, created_at FROM storage_keys ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []StorageKey{}
	for rows.Next() {
		var k StorageKey
		if err := rows.Scan(&k.ID, &k.Key, &k.State, &k.CreatedAt); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// AddStorageKey adds one that waits. key is encrypted already.
func (db *DB) AddStorageKey(id string, key []byte) error {
	_, err := db.Exec(`INSERT INTO storage_keys (id, key, state, created_at) VALUES (?, ?, ?, ?)`,
		id, key, StorageKeyWaiting, time.Now().UTC())
	return err
}

// UseStorageKey makes a waiting key the current one, and the one before it
// old. It can be repeated. An old key never comes back. sql.ErrNoRows when
// there is no such key.
func (db *DB) UseStorageKey(id string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var state string
	if err := tx.QueryRow(`SELECT state FROM storage_keys WHERE id = ?`, id).Scan(&state); err != nil {
		return err
	}
	switch state {
	case StorageKeyCurrent:
		return nil
	case StorageKeyOld:
		return fmt.Errorf("storage key %s was replaced already", id)
	}
	if _, err := tx.Exec(`UPDATE storage_keys SET state = ? WHERE state = ?`, StorageKeyOld, StorageKeyCurrent); err != nil {
		return err
	}
	res, err := tx.Exec(`UPDATE storage_keys SET state = ? WHERE id = ? AND state = ?`, StorageKeyCurrent, id, StorageKeyWaiting)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if err == nil {
			err = sql.ErrNoRows
		}
		return err
	}
	return tx.Commit()
}
