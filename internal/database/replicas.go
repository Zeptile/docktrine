package database

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

// Replica states: what Docktrine means a replica to be doing.
const (
	ReplicaPending  = "pending"
	ReplicaStarting = "starting"
	ReplicaRunning  = "running"
	ReplicaDraining = "draining"
	ReplicaStopping = "stopping"
	ReplicaStopped  = "stopped"
	ReplicaFailed   = "failed"
	ReplicaLost     = "lost"
)

// Replica health, as the gateway sees it.
const (
	HealthUnknown   = "unknown"
	HealthHealthy   = "healthy"
	HealthUnhealthy = "unhealthy"
)

// Replica is one copy of an environment, on one node. Its container or
// compose project is named as the environment's is today (<app>-<env>, or
// an adopted project's name) on that node, so it isn't stored.
type Replica struct {
	Ordinal      int        `json:"ordinal"`
	Server       string     `json:"server"`
	State        string     `json:"state"`
	Health       string     `json:"health"`
	HealthAt     *time.Time `json:"health_at,omitempty"`
	DeploymentID *int64     `json:"deployment_id,omitempty"`
	// TCP and UDP routes' node ports on this replica's node, by route ID
	NodePorts map[string]int `json:"node_ports,omitempty"`
	// Placed by node:/nodes: in docktrine.yaml rather than by the scheduler
	Pinned    bool       `json:"pinned"`
	LostAt    *time.Time `json:"lost_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

const replicasTable = `CREATE TABLE IF NOT EXISTS replicas (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	environment_id INTEGER NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
	ordinal INTEGER NOT NULL,
	server TEXT NOT NULL,
	state TEXT NOT NULL,
	health TEXT NOT NULL DEFAULT 'unknown',
	health_at DATETIME,
	deployment_id INTEGER,
	node_ports TEXT NOT NULL DEFAULT '{}',
	pinned BOOLEAN NOT NULL DEFAULT 0,
	lost_at DATETIME,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(environment_id, server),
	UNIQUE(environment_id, ordinal)
)`

// migrateReplicas gives every environment without replicas its one
// replica, on its node: what runs there now. It touches no container, and
// running it again changes nothing.
const migrateReplicas = `INSERT INTO replicas
	(environment_id, ordinal, server, state, health, deployment_id, pinned, created_at, updated_at)
	SELECT e.id, 1, e.server,
		CASE WHEN e.current_deployment_id IS NULL THEN 'stopped' ELSE 'running' END,
		'unknown', e.current_deployment_id, 1, e.created_at, CURRENT_TIMESTAMP
	FROM environments e
	WHERE NOT EXISTS (SELECT 1 FROM replicas r WHERE r.environment_id = e.id)`

// syncFirstReplica keeps a one-replica environment's row where the
// environment is, in the transaction that creates or moves it.
func syncFirstReplica(tx *sql.Tx, envID int64) error {
	if _, err := tx.Exec(`
		INSERT INTO replicas (environment_id, ordinal, server, state, pinned)
		SELECT id, 1, server, ?, 1 FROM environments
		WHERE id = ? AND NOT EXISTS (SELECT 1 FROM replicas WHERE environment_id = ?)`,
		ReplicaPending, envID, envID); err != nil {
		return err
	}
	_, err := tx.Exec(`
		UPDATE replicas SET server = (SELECT server FROM environments WHERE id = ?),
			updated_at = CURRENT_TIMESTAMP
		WHERE environment_id = ? AND ordinal = 1
			AND (SELECT replicas FROM environments WHERE id = ?) = 1
			AND (SELECT COUNT(*) FROM replicas WHERE environment_id = ?) = 1
			AND server != (SELECT server FROM environments WHERE id = ?)`,
		envID, envID, envID, envID, envID)
	return err
}

const replicaColumns = `environment_id, ordinal, server, state, health, health_at, deployment_id,
	node_ports, pinned, lost_at, created_at, updated_at`

func (db *DB) queryReplicas(where string, args ...any) (map[int64][]Replica, error) {
	rows, err := db.Query(`SELECT `+replicaColumns+` FROM replicas `+where+
		` ORDER BY environment_id, ordinal`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byEnv := map[int64][]Replica{}
	for rows.Next() {
		var r Replica
		var envID int64
		var healthAt, lostAt sql.NullTime
		var deployment sql.NullInt64
		var ports string
		if err := rows.Scan(&envID, &r.Ordinal, &r.Server, &r.State, &r.Health, &healthAt, &deployment,
			&ports, &r.Pinned, &lostAt, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		if healthAt.Valid {
			r.HealthAt = &healthAt.Time
		}
		if lostAt.Valid {
			r.LostAt = &lostAt.Time
		}
		if deployment.Valid {
			r.DeploymentID = &deployment.Int64
		}
		if ports != "" && ports != "{}" {
			if err := json.Unmarshal([]byte(ports), &r.NodePorts); err != nil {
				return nil, fmt.Errorf("replica %d: reading its node ports: %w", r.Ordinal, err)
			}
		}
		byEnv[envID] = append(byEnv[envID], r)
	}
	return byEnv, rows.Err()
}

// ListReplicas returns an environment's replicas by ordinal.
func (db *DB) ListReplicas(envID int64) ([]Replica, error) {
	byEnv, err := db.queryReplicas(`WHERE environment_id = ?`, envID)
	if err != nil {
		return nil, err
	}
	if list := byEnv[envID]; list != nil {
		return list, nil
	}
	return []Replica{}, nil
}

// WithReplicas fills each environment's replica list, in one query.
func (db *DB) WithReplicas(envs []Environment) error {
	byEnv, err := db.queryReplicas(``)
	if err != nil {
		return err
	}
	for i := range envs {
		envs[i].ReplicaList = byEnv[envs[i].ID]
		if envs[i].ReplicaList == nil {
			envs[i].ReplicaList = []Replica{}
		}
	}
	return nil
}
