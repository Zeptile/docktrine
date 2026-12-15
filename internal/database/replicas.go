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
	Pinned bool `json:"pinned"`
	// On an intermittent node, on top of the count
	Extra bool `json:"extra,omitempty"`
	// Its node's status on the WireGuard network (up, stale, down, asleep);
	// empty when the node isn't on it
	NodeStatus string `json:"node_status,omitempty"`
	// Since when its node is lost: the replica is replaced after a grace
	// period, then its state is lost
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
	extra BOOLEAN NOT NULL DEFAULT 0,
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
	node_ports, pinned, extra, COALESCE((SELECT m.status FROM network_members m
		JOIN servers s ON s.id = m.server_id WHERE s.name = replicas.server), ''),
	lost_at, created_at, updated_at`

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
			&ports, &r.Pinned, &r.Extra, &r.NodeStatus, &lostAt, &r.CreatedAt, &r.UpdatedAt); err != nil {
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

// SetReplica creates or updates an environment's replica on a node, by
// node: its ordinal, state, deployment, node ports and pin.
func (db *DB) SetReplica(envID int64, r Replica) error {
	ports, err := json.Marshal(r.NodePorts)
	if err != nil {
		return err
	}
	if r.NodePorts == nil {
		ports = []byte("{}")
	}
	_, err = db.Exec(`
		INSERT INTO replicas (environment_id, ordinal, server, state, deployment_id, node_ports, pinned, extra)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(environment_id, server) DO UPDATE SET
			ordinal = excluded.ordinal,
			state = excluded.state,
			deployment_id = excluded.deployment_id,
			node_ports = excluded.node_ports,
			pinned = excluded.pinned,
			extra = excluded.extra,
			-- What it ran before failed its checks, not this
			health = CASE WHEN health = 'unhealthy' THEN 'unknown' ELSE health END,
			lost_at = NULL,
			updated_at = CURRENT_TIMESTAMP`,
		envID, r.Ordinal, r.Server, r.State, r.DeploymentID, string(ports), r.Pinned, r.Extra)
	return err
}

// SetReplicaState changes the state of an environment's replica on a node.
func (db *DB) SetReplicaState(envID int64, server, state string) error {
	_, err := db.Exec(`UPDATE replicas SET state = ?, updated_at = CURRENT_TIMESTAMP
		WHERE environment_id = ? AND server = ?`, state, envID, server)
	return err
}

// SetReplicasLost records when a node was lost (or, with nil, that it's
// back) on every replica it runs, and returns how many that changed.
// Extra replicas and ones already replaced don't count as lost.
func (db *DB) SetReplicasLost(server string, at *time.Time) (int64, error) {
	var res sql.Result
	var err error
	if at == nil {
		res, err = db.Exec(`UPDATE replicas SET lost_at = NULL, updated_at = CURRENT_TIMESTAMP
			WHERE server = ? AND lost_at IS NOT NULL AND state != ?`, server, ReplicaLost)
	} else {
		res, err = db.Exec(`UPDATE replicas SET lost_at = ?, updated_at = CURRENT_TIMESTAMP
			WHERE server = ? AND lost_at IS NULL AND extra = 0 AND state NOT IN (?, ?)`,
			at.UTC(), server, ReplicaLost, ReplicaStopped)
	}
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// LostServers are the nodes, by ID, that replicas were lost with.
func (db *DB) LostServers() (map[int64]bool, error) {
	rows, err := db.Query(`SELECT DISTINCT s.id FROM servers s JOIN replicas r ON r.server = s.name
		WHERE r.lost_at IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// DeleteReplica removes an environment's replica on a node.
func (db *DB) DeleteReplica(envID int64, server string) error {
	_, err := db.Exec(`DELETE FROM replicas WHERE environment_id = ? AND server = ?`, envID, server)
	return err
}

// SetReplicaHealth records what the gateway reports about a replica, when
// it changed.
func (db *DB) SetReplicaHealth(envID int64, server, health string) error {
	_, err := db.Exec(`UPDATE replicas SET health = ?, health_at = CURRENT_TIMESTAMP
		WHERE environment_id = ? AND server = ? AND health != ?`, health, envID, server, health)
	return err
}

// SetEnvironmentReplicas records how many replicas an environment wants,
// its placement and the nodes its last deployer could use.
func (db *DB) SetEnvironmentReplicas(envID int64, wanted int, placement any, candidates []string) error {
	p, err := json.Marshal(placement)
	if err != nil {
		return err
	}
	c, err := json.Marshal(candidates)
	if err != nil {
		return err
	}
	_, err = db.Exec(`UPDATE environments SET replicas = ?, placement = ?, candidates = ?,
		updated_at = CURRENT_TIMESTAMP WHERE id = ?`, wanted, string(p), string(c), envID)
	return err
}

// SetEnvironmentServer points the environment's server at the node of
// its lowest running replica, as the design keeps it: one whose node isn't
// lost, and not an extra one, when there is one.
func (db *DB) SetEnvironmentServer(envID int64) error {
	_, err := db.Exec(`UPDATE environments SET server = COALESCE((
			SELECT server FROM replicas WHERE environment_id = ? AND state = ?
			ORDER BY lost_at IS NOT NULL, extra, ordinal LIMIT 1), server), updated_at = CURRENT_TIMESTAMP
		WHERE id = ?`, envID, ReplicaRunning, envID)
	return err
}

// ReplicaLoad counts the replicas on each node that aren't stopped,
// failed or lost: what the scheduler calls a node's load.
func (db *DB) ReplicaLoad() (map[string]int, error) {
	rows, err := db.Query(`SELECT server, COUNT(*) FROM replicas
		WHERE state NOT IN (?, ?, ?) GROUP BY server`, ReplicaStopped, ReplicaFailed, ReplicaLost)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var s string
		var n int
		if err := rows.Scan(&s, &n); err != nil {
			return nil, err
		}
		out[s] = n
	}
	return out, rows.Err()
}
