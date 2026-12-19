package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Zeptile/docktrine/lb/patches"
)

// Virtual patch sets Docktrine fetched and pushed to the gateway
// (gateway.Manager.UpdatePatches), newest last. The set the gateway gets is
// the newest applied one; none means the image's own. A refused set stays,
// so the same version isn't tried again.

const patchSetsTable = `CREATE TABLE IF NOT EXISTS lb_patch_sets (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	version TEXT NOT NULL UNIQUE,
	set_json TEXT NOT NULL,
	signature TEXT NOT NULL,
	previous TEXT NOT NULL DEFAULT '',
	changes TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL,
	error TEXT NOT NULL DEFAULT '',
	fetched_at DATETIME NOT NULL
)`

// Statuses of a patch set.
const (
	PatchSetApplied = "applied"
	PatchSetRefused = "refused"
)

// PatchSet is one fetched set.
type PatchSet struct {
	ID      int64  `json:"id"`
	Version string `json:"version"`
	// The version it replaced ("bundled" for the image's), and what changed
	Previous  string          `json:"previous"`
	Changes   patches.Changes `json:"changes"`
	Status    string          `json:"status"`
	Error     string          `json:"error,omitempty"`
	FetchedAt time.Time       `json:"fetched_at"`
	// The set, as signed
	SetJSON   string `json:"-"`
	Signature string `json:"-"`
}

const patchSetColumns = `id, version, set_json, signature, previous, changes, status, error, fetched_at`

func scanPatchSet(row interface{ Scan(...any) error }) (*PatchSet, error) {
	var p PatchSet
	var changes string
	if err := row.Scan(&p.ID, &p.Version, &p.SetJSON, &p.Signature, &p.Previous, &changes, &p.Status, &p.Error, &p.FetchedAt); err != nil {
		return nil, err
	}
	if changes != "" {
		_ = json.Unmarshal([]byte(changes), &p.Changes)
	}
	return &p, nil
}

// AddPatchSet records a set as applied.
func (db *DB) AddPatchSet(p *PatchSet) error {
	changes, _ := json.Marshal(p.Changes)
	p.Status = PatchSetApplied
	if p.FetchedAt.IsZero() {
		p.FetchedAt = time.Now().UTC()
	}
	res, err := db.Exec(`INSERT INTO lb_patch_sets (version, set_json, signature, previous, changes, status, fetched_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, p.Version, p.SetJSON, p.Signature, p.Previous, string(changes), p.Status, p.FetchedAt)
	if err != nil {
		return err
	}
	p.ID, err = res.LastInsertId()
	return err
}

// RefusePatchSet marks a set the gateway refused: it's no longer pushed.
func (db *DB) RefusePatchSet(id int64, reason string) error {
	_, err := db.Exec(`UPDATE lb_patch_sets SET status = ?, error = ? WHERE id = ?`, PatchSetRefused, reason, id)
	return err
}

// CurrentPatchSet is the newest applied set, or nil for the image's.
func (db *DB) CurrentPatchSet() (*PatchSet, error) {
	p, err := scanPatchSet(db.QueryRow(`SELECT `+patchSetColumns+` FROM lb_patch_sets
		WHERE status = ? ORDER BY id DESC LIMIT 1`, PatchSetApplied))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return p, err
}

// GetPatchSet is the set of that version, or nil.
func (db *DB) GetPatchSet(version string) (*PatchSet, error) {
	p, err := scanPatchSet(db.QueryRow(`SELECT `+patchSetColumns+` FROM lb_patch_sets WHERE version = ?`, version))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return p, err
}

// ListPatchSets is the newest sets first, without their contents.
func (db *DB) ListPatchSets(limit int) ([]PatchSet, error) {
	rows, err := db.Query(`SELECT `+patchSetColumns+` FROM lb_patch_sets ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PatchSet{}
	for rows.Next() {
		p, err := scanPatchSet(rows)
		if err != nil {
			return nil, err
		}
		p.SetJSON, p.Signature = "", ""
		out = append(out, *p)
	}
	return out, rows.Err()
}
