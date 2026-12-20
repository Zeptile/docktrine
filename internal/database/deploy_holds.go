package database

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Deploy holds: an environment with its hold on refuses to deploy images
// with a critical or exploited vulnerability that has a fix (what the
// image-cve alert is about, EnvFinding.Alerting), unless someone accepted
// the risk of that CVE there: who, why, and until when.

const deployHoldTables = `CREATE TABLE IF NOT EXISTS deploy_holds (
	environment_id INTEGER PRIMARY KEY REFERENCES environments(id) ON DELETE CASCADE,
	enabled INTEGER NOT NULL DEFAULT 0,
	changed_by TEXT NOT NULL DEFAULT '',
	changed_at DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS risk_acceptances (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	environment_id INTEGER NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
	vuln_id TEXT NOT NULL,
	reason TEXT NOT NULL,
	accepted_by TEXT NOT NULL,
	accepted_at DATETIME NOT NULL,
	expires_at DATETIME NOT NULL,
	-- Set when someone withdrew it before it expired
	revoked_by TEXT NOT NULL DEFAULT '',
	revoked_at DATETIME
);
CREATE INDEX IF NOT EXISTS risk_acceptances_env ON risk_acceptances (environment_id, vuln_id)`

// DeployHold is an environment's hold setting.
type DeployHold struct {
	Enabled   bool       `json:"enabled"`
	ChangedBy string     `json:"changed_by,omitempty"`
	ChangedAt *time.Time `json:"changed_at,omitempty"`
}

// GetDeployHold returns an environment's hold; off when never set.
func (db *DB) GetDeployHold(envID int64) (DeployHold, error) {
	var h DeployHold
	var at time.Time
	err := db.QueryRow(`SELECT enabled, changed_by, changed_at FROM deploy_holds WHERE environment_id = ?`, envID).
		Scan(&h.Enabled, &h.ChangedBy, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return h, nil
	}
	if err != nil {
		return h, err
	}
	h.ChangedAt = &at
	return h, nil
}

// SetDeployHold turns an environment's hold on or off.
func (db *DB) SetDeployHold(envID int64, enabled bool, by string, at time.Time) error {
	_, err := db.Exec(`INSERT INTO deploy_holds (environment_id, enabled, changed_by, changed_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(environment_id) DO UPDATE SET enabled = excluded.enabled, changed_by = excluded.changed_by,
			changed_at = excluded.changed_at`, envID, enabled, by, at.UTC())
	return err
}

// RiskAcceptance lets an environment's hold pass a CVE until it expires.
type RiskAcceptance struct {
	ID         int64      `json:"id"`
	VulnID     string     `json:"vuln_id"`
	Reason     string     `json:"reason"`
	AcceptedBy string     `json:"accepted_by"`
	AcceptedAt time.Time  `json:"accepted_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	RevokedBy  string     `json:"revoked_by,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

// Active is whether it still lets the CVE through at now.
func (a RiskAcceptance) Active(now time.Time) bool {
	return a.RevokedAt == nil && now.Before(a.ExpiresAt)
}

// AcceptRisk records an acceptance of vulnID in an environment. One that
// was still active for the same CVE is replaced: revoked by the same person.
func (db *DB) AcceptRisk(envID int64, vulnID, reason, by string, until, at time.Time) (*RiskAcceptance, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE risk_acceptances SET revoked_by = ?, revoked_at = ?
		WHERE environment_id = ? AND vuln_id = ? AND revoked_at IS NULL AND expires_at > ?`,
		by, at.UTC(), envID, vulnID, at.UTC()); err != nil {
		return nil, err
	}
	res, err := tx.Exec(`INSERT INTO risk_acceptances (environment_id, vuln_id, reason, accepted_by, accepted_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?)`, envID, vulnID, reason, by, at.UTC(), until.UTC())
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &RiskAcceptance{ID: id, VulnID: vulnID, Reason: reason, AcceptedBy: by, AcceptedAt: at.UTC(), ExpiresAt: until.UTC()}, nil
}

// RevokeRisk withdraws an environment's active acceptances of vulnID; how
// many there were.
func (db *DB) RevokeRisk(envID int64, vulnID, by string, at time.Time) (int, error) {
	res, err := db.Exec(`UPDATE risk_acceptances SET revoked_by = ?, revoked_at = ?
		WHERE environment_id = ? AND vuln_id = ? AND revoked_at IS NULL AND expires_at > ?`,
		by, at.UTC(), envID, vulnID, at.UTC())
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// ListRiskAcceptances returns an environment's acceptances, newest first:
// with history, also those that expired or were revoked since the cutoff.
func (db *DB) ListRiskAcceptances(envID int64, now time.Time, historySince *time.Time) ([]RiskAcceptance, error) {
	q := `SELECT id, vuln_id, reason, accepted_by, accepted_at, expires_at, revoked_by, revoked_at
		FROM risk_acceptances WHERE environment_id = ? AND `
	args := []any{envID}
	if historySince != nil {
		q += `accepted_at >= ?`
		args = append(args, historySince.UTC())
	} else {
		q += `revoked_at IS NULL AND expires_at > ?`
		args = append(args, now.UTC())
	}
	rows, err := db.Query(q+` ORDER BY accepted_at DESC, id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RiskAcceptance{}
	for rows.Next() {
		var a RiskAcceptance
		var revoked sql.NullTime
		if err := rows.Scan(&a.ID, &a.VulnID, &a.Reason, &a.AcceptedBy, &a.AcceptedAt, &a.ExpiresAt, &a.RevokedBy, &revoked); err != nil {
			return nil, err
		}
		a.RevokedAt = nullTime(revoked)
		out = append(out, a)
	}
	return out, rows.Err()
}

// ActiveAcceptances maps each CVE accepted in an environment at now to its
// acceptance.
func (db *DB) ActiveAcceptances(envID int64, now time.Time) (map[string]RiskAcceptance, error) {
	list, err := db.ListRiskAcceptances(envID, now, nil)
	if err != nil {
		return nil, err
	}
	out := map[string]RiskAcceptance{}
	for _, a := range list {
		if _, ok := out[a.VulnID]; !ok {
			out[a.VulnID] = a
		}
	}
	return out, nil
}

// HeldImage is an image a deploy is about to run, by the digest its scan
// is kept under.
type HeldImage struct {
	Service string
	Image   string
	Digest  string
}

// ImagesFindings returns the findings of images as EnvironmentFindings
// returns an environment's: each package's vulnerability once, sorted.
func (db *DB) ImagesFindings(images []HeldImage) ([]EnvFinding, error) {
	var parts []string
	var args []any
	for _, img := range images {
		if img.Digest == "" {
			continue
		}
		parts = append(parts, `SELECT `+findingColumns+`, ? AS service, ? AS image
			FROM image_findings f LEFT JOIN vuln_intel v ON v.cve = f.vuln_id WHERE f.digest = ?`)
		args = append(args, img.Service, img.Image, img.Digest)
	}
	if len(parts) == 0 {
		return []EnvFinding{}, nil
	}
	return db.queryFindings(strings.Join(parts, " UNION ALL "), args...)
}
