package database

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/Zeptile/docktrine/internal/version"
)

const metaHighestVersion = "highest_release"

// CheckVersion guards against running an older release on a database a
// newer one already migrated, which would half-work. Call it after the
// database is open, with the running binary's version and whether it is a
// release (version.IsRelease). Development builds neither block nor record.
//
// A release newer than the recorded one raises the record; an older one is
// refused with an error, unless allowDowngrade is set, in which case the
// record stays as it is and warning says what is risky.
func (db *DB) CheckVersion(current string, release, allowDowngrade bool) (warning string, err error) {
	if !release {
		return "", nil
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS docktrine_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		return "", err
	}
	var recorded string
	err = db.QueryRow(`SELECT value FROM docktrine_meta WHERE key = ?`, metaHighestVersion).Scan(&recorded)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}

	if recorded != "" {
		// An unreadable record shouldn't brick startup; it gets overwritten
		if cmp, ok := version.Compare(current, recorded); ok {
			if cmp == 0 {
				return "", nil
			}
			if cmp < 0 {
				if !allowDowngrade {
					return "", fmt.Errorf("refusing to start: this database was last opened by Docktrine %s, "+
						"but this is %s, which is older and may not understand it. "+
						"Run %s or newer, or restore the backup of the data directory taken before the upgrade. "+
						"To start anyway at your own risk, set DOCKTRINE_ALLOW_DOWNGRADE=true",
						recorded, current, recorded)
				}
				return "DOCKTRINE_ALLOW_DOWNGRADE is set: starting " + current + " on a database last opened by " +
					recorded + ". It may be missing columns or tables this version expects, and data may be damaged. " +
					"Back up the data directory now", nil
			}
		}
	}
	_, err = db.Exec(`INSERT INTO docktrine_meta (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, metaHighestVersion, current)
	return "", err
}

const metaNetworkSeeded = "network_seeded"

// NetworkSeeded reports whether the network the installer asked for
// (DOCKTRINE_NETWORK_ENDPOINT) was turned on once, or found on already.
// After that the setting is ignored, so turning the network off sticks.
func (db *DB) NetworkSeeded() (bool, error) {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS docktrine_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		return false, err
	}
	var v string
	err := db.QueryRow(`SELECT value FROM docktrine_meta WHERE key = ?`, metaNetworkSeeded).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// MarkNetworkSeeded records that the installer's network was turned on.
func (db *DB) MarkNetworkSeeded() error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS docktrine_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		return err
	}
	_, err := db.Exec(`INSERT INTO docktrine_meta (key, value) VALUES (?, CURRENT_TIMESTAMP)
		ON CONFLICT(key) DO NOTHING`, metaNetworkSeeded)
	return err
}

const metaInstallUID = "install_uid"

// NewUID makes the random ID of something stored: 128 bits as 32 hex digits.
// Numbers of the database won't do, as one that went back in time hands them
// out again.
func NewUID() string {
	uid := make([]byte, 16)
	rand.Read(uid)
	return hex.EncodeToString(uid)
}

// InstallUID is this Docktrine's own, made when it's first asked for. Its
// objects are below it, so two can share a bucket.
func (db *DB) InstallUID() (string, error) {
	if _, err := db.Exec(`INSERT INTO docktrine_meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO NOTHING`, metaInstallUID, NewUID()); err != nil {
		return "", err
	}
	var uid string
	err := db.QueryRow(`SELECT value FROM docktrine_meta WHERE key = ?`, metaInstallUID).Scan(&uid)
	return uid, err
}
