package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Zeptile/docktrine/internal/manifest"
)

// Security trials: an environment runs with another security profile for a
// few minutes, and keeps it or goes back (internal/deploy/trial.go). The
// rows are what that works from, so a restart of Docktrine goes on with it.

const securityTrialTable = `CREATE TABLE IF NOT EXISTS security_trials (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	environment_id INTEGER NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
	state TEXT NOT NULL,
	security TEXT NOT NULL,
	previous TEXT NOT NULL,
	minutes INTEGER NOT NULL,
	from_deployment_id INTEGER NOT NULL,
	deployment_id INTEGER NOT NULL,
	back_deployment_id INTEGER NOT NULL DEFAULT 0,
	before TEXT NOT NULL DEFAULT '{}',
	until DATETIME,
	message TEXT NOT NULL DEFAULT '',
	reasons TEXT NOT NULL DEFAULT '[]',
	created_by TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	ended_at DATETIME
)`

// States of a security trial
const (
	TrialDeploying = "deploying"
	TrialWatching  = "watching"
	// It didn't work, and what ran before is being deployed again
	TrialGoingBack = "going_back"
	// It worked: the profile is the environment's now
	TrialKept = "kept"
	// It didn't: the environment runs as before
	TrialPutBack = "put_back"
	// It didn't, and going back failed too
	TrialFailed = "failed"
	// It ended without an answer: something else changed the environment, or
	// a node couldn't be reached. What runs is left as it is
	TrialUnsure = "unsure"
)

// SecurityTrial is one try of a security profile.
type SecurityTrial struct {
	ID            int64             `json:"id"`
	EnvironmentID int64             `json:"-"`
	State         string            `json:"state"`
	Security      manifest.Security `json:"security"`
	// What it ran with before
	Previous manifest.Security `json:"previous"`
	// How long it's watched
	Minutes          int   `json:"minutes"`
	FromDeploymentID int64 `json:"from_deployment_id"`
	DeploymentID     int64 `json:"deployment_id"`
	// The deployment that puts the old one back, 0 when none was needed
	BackDeploymentID int64 `json:"back_deployment_id,omitempty"`
	// The containers there were before, by ID, with what was wrong with them
	// already
	Before map[string]TrialContainer `json:"-"`
	// The watch ends then
	Until *time.Time `json:"until,omitempty"`
	// How it ended, in a sentence
	Message string `json:"message,omitempty"`
	// What the profile got in the way of, as far as the logs tell
	Reasons   []TrialReason `json:"reasons"`
	CreatedBy string        `json:"created_by"`
	CreatedAt time.Time     `json:"created_at"`
	EndedAt   *time.Time    `json:"ended_at,omitempty"`
}

// TrialContainer is a container from before a trial.
type TrialContainer struct {
	Name    string `json:"name"`
	Node    string `json:"node"`
	Trouble bool   `json:"trouble,omitempty"`
}

// TrialReason is something a profile got in the way of.
type TrialReason struct {
	// The service of a stack
	Service string `json:"service,omitempty"`
	Text    string `json:"text"`
	// What to put under security: for it, when a setting helps
	Add string `json:"add,omitempty"`
}

// Active says whether the trial is still going on.
func (t *SecurityTrial) Active() bool {
	return t.State == TrialDeploying || t.State == TrialWatching || t.State == TrialGoingBack
}

const trialColumns = `id, environment_id, state, security, previous, minutes, from_deployment_id, deployment_id,
	back_deployment_id, before, until, message, reasons, created_by, created_at, ended_at`

func scanTrial(row interface{ Scan(...any) error }) (*SecurityTrial, error) {
	var t SecurityTrial
	var security, previous, before, reasons string
	var until, ended sql.NullTime
	err := row.Scan(&t.ID, &t.EnvironmentID, &t.State, &security, &previous, &t.Minutes, &t.FromDeploymentID, &t.DeploymentID,
		&t.BackDeploymentID, &before, &until, &t.Message, &reasons, &t.CreatedBy, &t.CreatedAt, &ended)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t.Until, t.EndedAt = nullTime(until), nullTime(ended)
	return &t, errors.Join(json.Unmarshal([]byte(security), &t.Security), json.Unmarshal([]byte(previous), &t.Previous),
		json.Unmarshal([]byte(before), &t.Before), json.Unmarshal([]byte(reasons), &t.Reasons))
}

// CreateSecurityTrial records a trial whose deployment has started.
func (db *DB) CreateSecurityTrial(t *SecurityTrial) error {
	security, err1 := json.Marshal(t.Security)
	previous, err2 := json.Marshal(t.Previous)
	before, err3 := json.Marshal(t.Before)
	if err := errors.Join(err1, err2, err3); err != nil {
		return err
	}
	t.State, t.CreatedAt, t.Reasons = TrialDeploying, time.Now().UTC(), []TrialReason{}
	res, err := db.Exec(`INSERT INTO security_trials (environment_id, state, security, previous, minutes, from_deployment_id,
			deployment_id, before, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.EnvironmentID, t.State, string(security), string(previous), t.Minutes, t.FromDeploymentID, t.DeploymentID,
		string(before), t.CreatedBy, t.CreatedAt)
	if err != nil {
		return err
	}
	t.ID, err = res.LastInsertId()
	return err
}

// SaveSecurityTrial saves how far a trial is. One that's kept makes its
// profile the environment's, in the same transaction.
func (db *DB) SaveSecurityTrial(t *SecurityTrial) error {
	reasons, err := json.Marshal(t.Reasons)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE security_trials SET state = ?, back_deployment_id = ?, until = ?, message = ?, reasons = ?, ended_at = ?
		WHERE id = ?`, t.State, t.BackDeploymentID, t.Until, t.Message, string(reasons), t.EndedAt, t.ID); err != nil {
		return err
	}
	if t.State == TrialKept {
		security, err := json.Marshal(t.Security)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE environments SET security = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, string(security), t.EnvironmentID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LastSecurityTrial is an environment's latest trial, nil without one.
func (db *DB) LastSecurityTrial(envID int64) (*SecurityTrial, error) {
	return scanTrial(db.QueryRow(`SELECT `+trialColumns+` FROM security_trials WHERE environment_id = ? ORDER BY id DESC LIMIT 1`, envID))
}

// ActiveSecurityTrials are the trials that haven't ended.
func (db *DB) ActiveSecurityTrials() ([]SecurityTrial, error) {
	rows, err := db.Query(`SELECT `+trialColumns+` FROM security_trials WHERE state IN (?, ?, ?) ORDER BY id`,
		TrialDeploying, TrialWatching, TrialGoingBack)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SecurityTrial{}
	for rows.Next() {
		t, err := scanTrial(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}
