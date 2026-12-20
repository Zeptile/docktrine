package database

import (
	"database/sql"
	"errors"
	"time"
)

// Staged rollouts of official virtual patches (docs/firewall.md, "Staged
// rollout"): a patch a fetched set brings that this install didn't have
// runs in detect until detect_until, then Docktrine promotes it
// (gateway.PromotePatches) and it follows each route's mode. An admin may
// hold it in detect. Patches that came with the image have no row: they
// run as they always did.

const patchRolloutsTable = `CREATE TABLE IF NOT EXISTS waf_patch_rollouts (
	id TEXT PRIMARY KEY,
	-- The set that brought it
	version TEXT NOT NULL,
	arrived_at DATETIME NOT NULL,
	detect_until DATETIME NOT NULL,
	-- When Docktrine pushed it out of detect; NULL before
	promoted_at DATETIME,
	held INTEGER NOT NULL DEFAULT 0,
	held_by TEXT NOT NULL DEFAULT '',
	held_at DATETIME
)`

// PatchRollout is one official patch's staged rollout on this install.
type PatchRollout struct {
	ID          string     `json:"id"`
	Version     string     `json:"version"`
	ArrivedAt   time.Time  `json:"arrived_at"`
	DetectUntil time.Time  `json:"detect_until"`
	PromotedAt  *time.Time `json:"promoted_at,omitempty"`
	Held        bool       `json:"held"`
	HeldBy      string     `json:"held_by,omitempty"`
	HeldAt      *time.Time `json:"held_at,omitempty"`
}

// Detect reports whether it still only logs: held, or not promoted yet.
func (r *PatchRollout) Detect() bool { return r.Held || r.PromotedAt == nil }

const patchRolloutColumns = `id, version, arrived_at, detect_until, promoted_at, held, held_by, held_at`

func scanPatchRollout(row interface{ Scan(...any) error }) (*PatchRollout, error) {
	var r PatchRollout
	var promoted, held sql.NullTime
	if err := row.Scan(&r.ID, &r.Version, &r.ArrivedAt, &r.DetectUntil, &promoted, &r.Held, &r.HeldBy, &held); err != nil {
		return nil, err
	}
	if promoted.Valid {
		r.PromotedAt = &promoted.Time
	}
	if held.Valid {
		r.HeldAt = &held.Time
	}
	return &r, nil
}

// ListPatchRollouts is every staged rollout, by patch ID.
func (db *DB) ListPatchRollouts() ([]PatchRollout, error) {
	rows, err := db.Query(`SELECT ` + patchRolloutColumns + ` FROM waf_patch_rollouts ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PatchRollout{}
	for rows.Next() {
		r, err := scanPatchRollout(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// GetPatchRollout is patch id's rollout, or nil.
func (db *DB) GetPatchRollout(id string) (*PatchRollout, error) {
	r, err := scanPatchRollout(db.QueryRow(`SELECT `+patchRolloutColumns+` FROM waf_patch_rollouts WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// StartPatchRollouts records the patches set version brought, in detect
// until detectUntil. A patch that already has a rollout keeps it.
func (db *DB) StartPatchRollouts(ids []string, version string, arrived, detectUntil time.Time) error {
	for _, id := range ids {
		if _, err := db.Exec(`INSERT INTO waf_patch_rollouts (id, version, arrived_at, detect_until)
			VALUES (?, ?, ?, ?) ON CONFLICT(id) DO NOTHING`, id, version, arrived.UTC(), detectUntil.UTC()); err != nil {
			return err
		}
	}
	return nil
}

// DeletePatchRollouts drops the rollouts set version started: the gateway
// refused it.
func (db *DB) DeletePatchRollouts(version string) error {
	_, err := db.Exec(`DELETE FROM waf_patch_rollouts WHERE version = ?`, version)
	return err
}

// SavePatchRollout replaces a rollout's state.
func (db *DB) SavePatchRollout(r *PatchRollout) error {
	var promoted, held any
	if r.PromotedAt != nil {
		promoted = r.PromotedAt.UTC()
	}
	if r.HeldAt != nil {
		held = r.HeldAt.UTC()
	}
	_, err := db.Exec(`UPDATE waf_patch_rollouts SET detect_until = ?, promoted_at = ?, held = ?, held_by = ?, held_at = ? WHERE id = ?`,
		r.DetectUntil.UTC(), promoted, r.Held, r.HeldBy, held, r.ID)
	return err
}
