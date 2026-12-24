package database

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
)

// Read replicas of managed databases (docs/roadmap/managed-databases.md#replication):
// instances on other nodes that follow the primary.

// MaxReplicas of one database: each takes a connection for the log, and two
// more while it's copied, of the ten there are.
const MaxReplicas = 4

// States of a replica, as last seen.
const (
	// The primary is being copied to it
	ManagedReplicaCopying   = "copying"
	ManagedReplicaStreaming = "streaming"
	// It runs, and isn't connected to the primary: it replays what it missed,
	// from S3 perhaps
	ManagedReplicaCatchingUp  = "catching-up"
	ManagedReplicaStopped     = "stopped"
	ManagedReplicaUnreachable = "unreachable"
	// The primary doesn't answer, so there is nothing to follow
	ManagedReplicaNoPrimary = "no-primary"
	// What it needs next is gone: only a new copy helps
	ManagedReplicaLost = "lost"
	// The primary has other data since a restore. It's copied again by itself
	ManagedReplicaOutdated = "outdated"
)

var (
	ErrReplicaThere = fmt.Errorf("%w: it has a replica on that node already", ErrDatabaseState)
	ErrNoReplica    = errors.New("there is no such replica")
	ErrMaxReplicas  = fmt.Errorf("%w: it has %d replicas, the most there can be", ErrDatabaseState, MaxReplicas)
)

// ReplicaStatus is how a replica was when it was last looked at.
type ReplicaStatus struct {
	State   string `json:"state,omitempty"`
	Message string `json:"message,omitempty"`
	// How far it's behind the primary, measured at LagAt. While the primary
	// or the replica can't be asked it stays what it was
	LagBytes   int64      `json:"lag_bytes,omitempty"`
	LagSeconds float64    `json:"lag_seconds,omitempty"`
	LagAt      *time.Time `json:"lag_at,omitempty"`
	// When it was last seen streaming
	StreamedAt *time.Time `json:"streamed_at,omitempty"`
	// What the primary keeps of its log for it, and at how much it gives up
	HeldBytes int64 `json:"held_bytes,omitempty"`
	HeldLimit int64 `json:"held_limit,omitempty"`
	// The replicas' name leads to it
	Reads bool `json:"reads,omitempty"`
}

// Replicas are the instances that follow the primary.
func (d *ManagedDatabase) Replicas() []*ManagedInstance {
	list := []*ManagedInstance{}
	for i := range d.Instances {
		if d.Instances[i].Role == RoleReplica {
			list = append(list, &d.Instances[i])
		}
	}
	return list
}

// nextInstance is a number no instance has, nor one that is gone but whose
// timeline is used.
func nextInstance(tx *sql.Tx, databaseID int64) (number int, err error) {
	err = tx.QueryRow(`SELECT 1 + MAX(d.epoch, COALESCE((SELECT MAX(number) FROM managed_database_instances WHERE database_id = d.id), 0))
		FROM managed_databases d WHERE d.id = ?`, databaseID).Scan(&number)
	return number, err
}

// BeginManagedReplica starts adding a replica on a server.
func (db *DB) BeginManagedReplica(d *ManagedDatabase, server string, volume func(number int) string, by string) (*ManagedOperation, error) {
	params := OperationParams{Node: server}
	return db.beginOperation(d.ID, OperationReplicaAdd, ManagedRunning, []string{ManagedRunning}, &params, by, func(tx *sql.Tx) error {
		var there bool
		var replicas int
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM managed_database_instances WHERE database_id = ? AND server = ? AND role != ? AND fence NOT IN (?, ?)),
			(SELECT COUNT(*) FROM managed_database_instances WHERE database_id = ? AND role = ?)`,
			d.ID, server, RoleRemoved, FenceStopped, FenceKept, d.ID, RoleReplica).Scan(&there, &replicas); err != nil {
			return err
		}
		if there {
			return ErrReplicaThere
		}
		if replicas >= MaxReplicas {
			return ErrMaxReplicas
		}
		var err error
		if params.Instance, err = nextInstance(tx, d.ID); err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO managed_database_instances (database_id, number, server, role, volume, state) VALUES (?, ?, ?, ?, ?, ?)`,
			d.ID, params.Instance, server, RoleReplica, volume(params.Instance), ManagedReplicaCopying)
		return err
	})
}

// BeginManagedReplicaChange starts copying a replica again
// (OperationReplicaRebuild), or removing it (OperationReplicaRemove).
func (db *DB) BeginManagedReplicaChange(d *ManagedDatabase, number int, kind, by string) (*ManagedOperation, error) {
	from := []string{ManagedRunning}
	if kind == OperationReplicaRemove {
		from = append(from, ManagedStopped)
	}
	in := d.Instance(number)
	role := RoleReplica
	if in != nil && in.Role == RoleFenced && kind == OperationReplicaRemove {
		// What an old primary has left
		if role = RoleFenced; in.Fence == FencePending {
			return nil, ErrNotFenced
		}
	}
	if in == nil || in.Role != role {
		return nil, ErrNoReplica
	}
	params := OperationParams{Instance: number, Node: in.Server}
	return db.beginOperation(d.ID, kind, d.State, from, &params, by, func(tx *sql.Tx) error {
		set := `role = role`
		if kind == OperationReplicaRebuild {
			set = `state = '` + ManagedReplicaCopying + `', message = '', reads = 0`
		}
		res, err := tx.Exec(`UPDATE managed_database_instances SET `+set+` WHERE database_id = ? AND number = ? AND role = ?`, d.ID, number, role)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNoReplica
		}
		return nil
	})
}

// SetReplicaStatus saves how a replica was found. One that is being copied,
// or was removed meanwhile, stays as it is.
func (db *DB) SetReplicaStatus(id int64, s ReplicaStatus) error {
	return db.setReplicaStatus(id, s, ` AND state != '`+ManagedReplicaCopying+`'`)
}

// SetReplicaCopied ends the copying of a replica, well or not.
func (db *DB) SetReplicaCopied(id int64, s ReplicaStatus) error {
	return db.setReplicaStatus(id, s, ``)
}

func (db *DB) setReplicaStatus(id int64, s ReplicaStatus, and string) error {
	_, err := db.Exec(`UPDATE managed_database_instances SET state = ?, message = ?, lag_bytes = ?, lag_seconds = ?, lag_at = ?,
		streamed_at = ?, held_bytes = ?, held_limit = ?, reads = ? WHERE id = ? AND role = ?`+and,
		s.State, s.Message, s.LagBytes, s.LagSeconds, s.LagAt, s.StreamedAt, s.HeldBytes, s.HeldLimit, s.Reads, id, RoleReplica)
	return err
}

// SetManagedApplied records which config an instance runs with, as a sum.
func (db *DB) SetManagedApplied(id int64, applied string) error {
	_, err := db.Exec(`UPDATE managed_database_instances SET applied = ? WHERE id = ?`, applied, id)
	return err
}

// RemoveManagedReplica takes a replica out of its database. What it has on
// its node goes when that answers: RemovedManagedInstances.
func (db *DB) RemoveManagedReplica(id int64) error {
	_, err := db.Exec(`UPDATE managed_database_instances SET role = ?, reads = 0, node_port = 0 WHERE id = ? AND role IN (?, ?)`, RoleRemoved, id, RoleReplica, RoleFenced)
	return err
}

// RemovedManagedInstances returns a database's replicas that were removed
// while their node didn't answer.
func (db *DB) RemovedManagedInstances(databaseID int64) ([]ManagedInstance, error) {
	rows, err := db.Query(`SELECT id, number, server, role, volume FROM managed_database_instances WHERE database_id = ? AND role = ? ORDER BY number`,
		databaseID, RoleRemoved)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []ManagedInstance{}
	for rows.Next() {
		var in ManagedInstance
		if err := rows.Scan(&in.ID, &in.Number, &in.Server, &in.Role, &in.Volume); err != nil {
			return nil, err
		}
		list = append(list, in)
	}
	return list, rows.Err()
}

// ManagedReplicaAccess is a replica that opens its primary's address, from
// the bridge it's on.
type ManagedReplicaAccess struct {
	Server, Bridge, Address string
	Port                    int
}

// ListManagedReplicaAccess returns every replica's way to its primary.
func (db *DB) ListManagedReplicaAccess() ([]ManagedReplicaAccess, error) {
	rows, err := db.Query(`SELECT i.server, i.bridge, e.address, e.port FROM managed_database_instances i
		JOIN managed_database_endpoints e ON e.database_id = i.database_id AND e.kind = ?
		WHERE i.role = ? AND i.bridge != '' ORDER BY i.id`, EndpointPrimary, RoleReplica)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []ManagedReplicaAccess{}
	for rows.Next() {
		var a ManagedReplicaAccess
		if err := rows.Scan(&a.Server, &a.Bridge, &a.Address, &a.Port); err != nil {
			return nil, err
		}
		list = append(list, a)
	}
	return list, rows.Err()
}

// ManagedNodePorts returns the ports databases are published on, by server:
// a replica's too while no name leads to it.
func (db *DB) ManagedNodePorts() (map[string][]int, error) {
	rows, err := db.Query(`SELECT server, node_port FROM managed_database_instances WHERE node_port != 0 ORDER BY server, node_port`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ports := map[string][]int{}
	for rows.Next() {
		var server string
		var port int
		if err := rows.Scan(&server, &port); err != nil {
			return nil, err
		}
		ports[server] = append(ports[server], port)
	}
	return ports, rows.Err()
}

// ManagedRoutes returns a database's routes.
func (db *DB) ManagedRoutes(databaseID int64) ([]lb.Route, error) {
	all, err := db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	list := []lb.Route{}
	for _, r := range all {
		if r.ManagedDatabaseID != nil && *r.ManagedDatabaseID == databaseID {
			list = append(list, r)
		}
	}
	return list, nil
}
