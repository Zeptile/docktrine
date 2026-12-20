package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Zeptile/docktrine/lb/patches"
)

// Local patches: virtual patches added to this install only (docktrine waf
// patch add), after their test passed on the gateway. The gateway gets the
// enabled ones (gateway.Manager.renderedLocalPatches), in detect until
// detect_until.

const localPatchesTable = `CREATE TABLE IF NOT EXISTS waf_local_patches (
	id TEXT PRIMARY KEY,
	file TEXT NOT NULL,
	enabled INTEGER NOT NULL DEFAULT 1,
	detect_until DATETIME NOT NULL,
	-- When Docktrine pushed it out of detect; NULL before
	promoted_at DATETIME,
	-- The test it passed, as JSON
	test TEXT NOT NULL DEFAULT '',
	added_by TEXT NOT NULL,
	added_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
)`

// LocalPatch is one stored local patch.
type LocalPatch struct {
	ID          string          `json:"id"`
	File        patches.File    `json:"file"`
	Enabled     bool            `json:"enabled"`
	DetectUntil time.Time       `json:"detect_until"`
	PromotedAt  *time.Time      `json:"promoted_at,omitempty"`
	Test        json.RawMessage `json:"test,omitempty" swaggertype:"object"`
	AddedBy     string          `json:"added_by"`
	AddedAt     time.Time       `json:"added_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

// Detect reports whether it still only logs: until Docktrine promotes it,
// once DetectUntil is past (gateway.PromoteLocalPatches). The config
// changes only then, as a change of its own.
func (p *LocalPatch) Detect() bool { return p.PromotedAt == nil }

const localPatchColumns = `id, file, enabled, detect_until, promoted_at, test, added_by, added_at, updated_at`

func scanLocalPatch(row interface{ Scan(...any) error }) (*LocalPatch, error) {
	var p LocalPatch
	var file, test string
	var promoted sql.NullTime
	if err := row.Scan(&p.ID, &file, &p.Enabled, &p.DetectUntil, &promoted, &test, &p.AddedBy, &p.AddedAt, &p.UpdatedAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(file), &p.File); err != nil {
		return nil, err
	}
	if promoted.Valid {
		p.PromotedAt = &promoted.Time
	}
	if test != "" {
		p.Test = json.RawMessage(test)
	}
	return &p, nil
}

// ListLocalPatches is every local patch, by ID.
func (db *DB) ListLocalPatches() ([]LocalPatch, error) {
	rows, err := db.Query(`SELECT ` + localPatchColumns + ` FROM waf_local_patches ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LocalPatch{}
	for rows.Next() {
		p, err := scanLocalPatch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// GetLocalPatch is the local patch with that ID, or nil.
func (db *DB) GetLocalPatch(id string) (*LocalPatch, error) {
	p, err := scanLocalPatch(db.QueryRow(`SELECT `+localPatchColumns+` FROM waf_local_patches WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return p, err
}

// SaveLocalPatch adds a local patch, or replaces the one with its ID.
func (db *DB) SaveLocalPatch(p *LocalPatch) error {
	file, err := json.Marshal(p.File)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if p.AddedAt.IsZero() {
		p.AddedAt = now
	}
	p.UpdatedAt = now
	var promoted any
	if p.PromotedAt != nil {
		promoted = *p.PromotedAt
	}
	_, err = db.Exec(`INSERT INTO waf_local_patches (`+localPatchColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET file = excluded.file, enabled = excluded.enabled,
		detect_until = excluded.detect_until, promoted_at = excluded.promoted_at, test = excluded.test,
		updated_at = excluded.updated_at`,
		p.ID, string(file), p.Enabled, p.DetectUntil.UTC(), promoted, string(p.Test), p.AddedBy, p.AddedAt, p.UpdatedAt)
	return err
}

// DeleteLocalPatch removes one; false when there was none.
func (db *DB) DeleteLocalPatch(id string) (bool, error) {
	res, err := db.Exec(`DELETE FROM waf_local_patches WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
