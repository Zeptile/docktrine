package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Quarantines: an environment whose containers are paused and off every
// network until a person lifts it. The rows are what Docktrine works from:
// a node it couldn't reach is finished from here, whatever restarted in
// between (internal/deploy/quarantine.go).

const quarantineTables = `CREATE TABLE IF NOT EXISTS quarantines (
	environment_id INTEGER PRIMARY KEY REFERENCES environments(id) ON DELETE CASCADE,
	state TEXT NOT NULL,
	reason TEXT NOT NULL DEFAULT '',
	put_by TEXT NOT NULL DEFAULT '',
	put_at DATETIME NOT NULL,
	lifted_by TEXT NOT NULL DEFAULT '',
	lifted_at DATETIME,
	-- The deployment that replaces its containers, when it's lifted with one
	deployment_id INTEGER,
	routes_done BOOLEAN NOT NULL DEFAULT 0,
	routes_error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS quarantine_nodes (
	environment_id INTEGER NOT NULL REFERENCES quarantines(environment_id) ON DELETE CASCADE,
	server TEXT NOT NULL,
	done BOOLEAN NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT '',
	containers TEXT NOT NULL DEFAULT '[]',
	checked_at DATETIME,
	PRIMARY KEY (environment_id, server)
)`

// States of a quarantine
const (
	// In force: nothing of the environment runs or is reached
	QuarantineOn = "on"
	// A clean deploy replaces its containers, which stay as they were
	QuarantineDeploying = "deploying"
	// Lifted: what's left is on nodes that weren't reached yet
	QuarantineLifting = "lifting"
)

// Quarantine is an environment's, while it lasts.
type Quarantine struct {
	EnvironmentID int64      `json:"-"`
	State         string     `json:"state"`
	Reason        string     `json:"reason,omitempty"`
	By            string     `json:"by"`
	At            time.Time  `json:"at"`
	LiftedBy      string     `json:"lifted_by,omitempty"`
	LiftedAt      *time.Time `json:"lifted_at,omitempty"`
	// Lifted with a clean deploy: this one
	DeploymentID *int64 `json:"deployment_id,omitempty"`
	// Its routes are off the gateway (or back on it, once lifted)
	RoutesDone  bool             `json:"routes_done"`
	RoutesError string           `json:"routes_error,omitempty"`
	Nodes       []QuarantineNode `json:"nodes"`
}

// QuarantineNode is a quarantine on one node.
type QuarantineNode struct {
	Server string `json:"server"`
	// Nothing left to do there
	Done bool `json:"done"`
	// Why it isn't done, such as a node that can't be reached
	Error      string                 `json:"error,omitempty"`
	CheckedAt  *time.Time             `json:"checked_at,omitempty"`
	Containers []QuarantinedContainer `json:"containers"`
}

// QuarantinedContainer is a container as it was before, to put it back.
type QuarantinedContainer struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Service string `json:"service,omitempty"`
	Image   string `json:"image,omitempty"`
	// Docker's state when it was last looked at: paused, or exited after its
	// node restarted
	State string `json:"state"`
	// It ran, so it runs again when lifted as it is
	Running        bool                 `json:"was_running"`
	Restart        string               `json:"restart_policy,omitempty"`
	RestartRetries int                  `json:"restart_retries,omitempty"`
	Networks       []QuarantinedNetwork `json:"networks"`
	// How it reaches the node itself, network or not
	NodeAccess []string `json:"node_access,omitempty"`
}

// QuarantinedNetwork is a network a container was on.
type QuarantinedNetwork struct {
	Name     string   `json:"name"`
	Aliases  []string `json:"aliases,omitempty"`
	Links    []string `json:"links,omitempty"`
	Priority int      `json:"priority,omitempty"`
	// Addresses it asked for, not those Docker gave it
	IPv4 string `json:"ipv4,omitempty"`
	IPv6 string `json:"ipv6,omitempty"`
}

// PutInQuarantine records that an environment is in quarantine, whatever
// it was before. What is known of its containers stays.
func (db *DB) PutInQuarantine(envID int64, reason, by string, at time.Time) error {
	_, err := db.Exec(`INSERT INTO quarantines (environment_id, state, reason, put_by, put_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(environment_id) DO UPDATE SET state = excluded.state, reason = excluded.reason, put_by = excluded.put_by,
			put_at = excluded.put_at, lifted_by = '', lifted_at = NULL, deployment_id = NULL, routes_done = 0, routes_error = ''`,
		envID, QuarantineOn, reason, by, at.UTC())
	return err
}

// GetQuarantine returns an environment's quarantine, nil without one.
func (db *DB) GetQuarantine(envID int64) (*Quarantine, error) {
	q := Quarantine{EnvironmentID: envID, Nodes: []QuarantineNode{}}
	var lifted sql.NullTime
	var dep sql.NullInt64
	err := db.QueryRow(`SELECT state, reason, put_by, put_at, lifted_by, lifted_at, deployment_id, routes_done, routes_error
		FROM quarantines WHERE environment_id = ?`, envID).
		Scan(&q.State, &q.Reason, &q.By, &q.At, &q.LiftedBy, &lifted, &dep, &q.RoutesDone, &q.RoutesError)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	q.LiftedAt = nullTime(lifted)
	if dep.Valid {
		q.DeploymentID = &dep.Int64
	}
	rows, err := db.Query(`SELECT server, done, error, containers, checked_at FROM quarantine_nodes
		WHERE environment_id = ? ORDER BY server`, envID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var n QuarantineNode
		var containers string
		var checked sql.NullTime
		if err := rows.Scan(&n.Server, &n.Done, &n.Error, &containers, &checked); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(containers), &n.Containers); err != nil {
			return nil, fmt.Errorf("reading the quarantined containers on %s: %w", n.Server, err)
		}
		n.CheckedAt = nullTime(checked)
		q.Nodes = append(q.Nodes, n)
	}
	return &q, rows.Err()
}

// SetQuarantineState moves a quarantine on. dep is the deployment that
// lifts it, 0 for none.
func (db *DB) SetQuarantineState(envID int64, state, liftedBy string, dep int64, at time.Time) error {
	var deployment, lifted any
	if dep != 0 {
		deployment = dep
	}
	if liftedBy != "" {
		lifted = at.UTC()
	}
	_, err := db.Exec(`UPDATE quarantines SET state = ?, lifted_by = ?, lifted_at = ?, deployment_id = ?,
		routes_done = 0, routes_error = '' WHERE environment_id = ?`, state, liftedBy, lifted, deployment, envID)
	return err
}

// SetQuarantineRoutes records whether its routes are as its state wants.
func (db *DB) SetQuarantineRoutes(envID int64, done bool, problem string) error {
	_, err := db.Exec(`UPDATE quarantines SET routes_done = ?, routes_error = ? WHERE environment_id = ?`, done, problem, envID)
	return err
}

// SaveQuarantineNode records what a quarantine did, or is about to do, on
// a node.
func (db *DB) SaveQuarantineNode(envID int64, n QuarantineNode) error {
	if n.Containers == nil {
		n.Containers = []QuarantinedContainer{}
	}
	containers, err := json.Marshal(n.Containers)
	if err != nil {
		return err
	}
	var checked any
	if n.CheckedAt != nil {
		checked = n.CheckedAt.UTC()
	}
	_, err = db.Exec(`INSERT INTO quarantine_nodes (environment_id, server, done, error, containers, checked_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(environment_id, server) DO UPDATE SET done = excluded.done, error = excluded.error,
			containers = excluded.containers, checked_at = excluded.checked_at`,
		envID, n.Server, n.Done, n.Error, string(containers), checked)
	return err
}

// DeleteQuarantineNode forgets a node, once nothing is left to do there.
func (db *DB) DeleteQuarantineNode(envID int64, server string) error {
	_, err := db.Exec(`DELETE FROM quarantine_nodes WHERE environment_id = ? AND server = ?`, envID, server)
	return err
}

// EndQuarantine forgets a quarantine that was lifted everywhere.
func (db *DB) EndQuarantine(envID int64) error {
	_, err := db.Exec(`DELETE FROM quarantines WHERE environment_id = ?`, envID)
	return err
}
