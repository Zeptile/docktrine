package database

import (
	"database/sql"
	"fmt"
	"time"
)

// Promotions of managed databases (docs/roadmap/managed-databases.md#promotion):
// a replica takes the primary's place, and the old primary is fenced: seen to
// be stopped, and kept from starting.

// KeepFenced is how long the data of a primary that was replaced by force
// stays, so that someone can look for what didn't make it.
const KeepFenced = 7 * 24 * time.Hour

// How far an old primary is with being fenced.
const (
	// It hasn't been seen stopped: its node doesn't answer
	FencePending = "pending"
	// It's stopped, and its container is gone. Its node gets a new replica
	FenceStopped = "stopped"
	// Only its data is left, until KeepFenced is over
	FenceKept = "kept"
)

// ErrNotFenced is for removing an old primary that may still run.
var ErrNotFenced = fmt.Errorf("%w: the old primary hasn't been seen stopped yet", ErrDatabaseState)

// PromotionParams are what a promotion was asked to do.
type PromotionParams struct {
	// The node and number of the primary that it replaces
	From string `json:"from"`
	Old  int    `json:"old"`
	// Without knowing that it stopped, or that nothing is lost
	Force bool `json:"force,omitempty"`
}

// Fenced are the instances that were the primary until another one was
// promoted by force.
func (d *ManagedDatabase) Fenced() []*ManagedInstance {
	list := []*ManagedInstance{}
	for i := range d.Instances {
		if d.Instances[i].Role == RoleFenced {
			list = append(list, &d.Instances[i])
		}
	}
	return list
}

// BeginManagedPromotion starts giving a replica the primary's place. By
// force also while the database is stopped: its primary's node may be lost.
func (db *DB) BeginManagedPromotion(d *ManagedDatabase, number int, force bool, by string) (*ManagedOperation, error) {
	in, old := d.Instance(number), d.Primary()
	if in == nil || old == nil || in.Role != RoleReplica {
		return nil, ErrNoReplica
	}
	from := []string{ManagedRunning}
	if force {
		from = append(from, ManagedStopped)
	}
	params := OperationParams{Instance: number, Node: in.Server, Promotion: &PromotionParams{From: old.Server, Old: old.Number, Force: force}}
	return db.beginOperation(d.ID, OperationPromote, ManagedRunning, from, &params, by, func(tx *sql.Tx) error {
		var ready int
		// As they were when it was checked
		if err := tx.QueryRow(`SELECT COUNT(*) FROM managed_database_instances WHERE id = ? AND role = ? AND state NOT IN (?, ?)
			OR id = ? AND role = ?`, in.ID, RoleReplica, ManagedReplicaCopying, ManagedReplicaOutdated, old.ID, RolePrimary).Scan(&ready); err != nil {
			return err
		}
		if ready != 2 {
			return fmt.Errorf("%w: its instances changed meanwhile", ErrDatabaseState)
		}
		return nil
	})
}

// PromoteManagedInstance makes a replica the primary, whose log goes on on
// the timeline epoch. The one that was is fenced. Snapshots begin again: the
// ones on the old node can't be restored from the new one, and nothing after
// at can until there is a new one.
func (db *DB) PromoteManagedInstance(databaseID int64, number, epoch int, fence string, at time.Time) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var role string
	if err := tx.QueryRow(`SELECT role FROM managed_database_instances WHERE database_id = ? AND number = ?`, databaseID, number).Scan(&role); err != nil {
		return err
	}
	if role == RolePrimary {
		return nil
	}
	if role != RoleReplica {
		return fmt.Errorf("%w: it's no replica any more", ErrDatabaseState)
	}
	at = at.UTC()
	// The data from before a restore is the old node's too: it stays there as
	// long as the rest
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE managed_database_instances SET role = ?, fence = ?, retired_at = ?, node_port = 0 WHERE database_id = ? AND role = ?`,
			[]any{RoleFenced, FenceKept, at, databaseID, RoleRetired}},
		// Its port stays closed at the gateway until it's fenced
		{`UPDATE managed_database_instances SET role = ?, fence = ?, retired_at = ?, state = '', message = '', reads = 0 WHERE database_id = ? AND role = ?`,
			[]any{RoleFenced, fence, at, databaseID, RolePrimary}},
		{`UPDATE managed_database_instances SET role = ?, state = '', message = '', reads = 0, applied = '', lag_bytes = 0, lag_seconds = 0,
			lag_at = NULL, streamed_at = NULL, held_bytes = 0, held_limit = 0 WHERE database_id = ? AND number = ?`, []any{RolePrimary, databaseID, number}},
		// What was being restored on the old node goes once that answers
		{`UPDATE managed_database_instances SET role = ?, node_port = 0 WHERE database_id = ? AND role = ?`, []any{RoleRemoved, databaseID, RoleRestoring}},
		{`UPDATE managed_databases SET epoch = MAX(epoch, ?) WHERE id = ?`, []any{epoch, databaseID}},
		{`UPDATE managed_database_targets SET paused_at = ? WHERE database_id = ?`, []any{at, databaseID}},
		{`DELETE FROM managed_database_snapshots WHERE target_id IN (SELECT id FROM managed_database_targets WHERE database_id = ? AND kind = ?)`, []any{databaseID, TargetNode}},
		{`DELETE FROM managed_database_gaps WHERE target_id IN (SELECT id FROM managed_database_targets WHERE database_id = ? AND kind = ?)`, []any{databaseID, TargetNode}},
		{`UPDATE managed_database_targets SET state = ?, message = '', archived_to = NULL, used_bytes = 0 WHERE database_id = ? AND kind = ?`,
			[]any{TargetSetup, databaseID, TargetNode}},
	} {
		if _, err := tx.Exec(q.sql, q.args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// OutdateManagedReplica has a replica copied again, by itself: it has
// something that its primary hasn't.
func (db *DB) OutdateManagedReplica(id int64) error {
	_, err := db.Exec(`UPDATE managed_database_instances SET state = ?, message = '', reads = 0 WHERE id = ? AND role = ?`, ManagedReplicaOutdated, id, RoleReplica)
	return err
}

// SetManagedFence records how far an old primary is with being fenced. Once
// it's stopped it has no port any more.
func (db *DB) SetManagedFence(id int64, fence, message string) error {
	_, err := db.Exec(`UPDATE managed_database_instances SET fence = ?, message = ?, node_port = CASE WHEN ? = ? THEN node_port ELSE 0 END WHERE id = ? AND role = ?`,
		fence, message, fence, FencePending, id, RoleFenced)
	return err
}

// RejoinManagedInstance makes an old primary a replica, on the data it has.
// Only for one whose data is a replica's by now: it's started next.
func (db *DB) RejoinManagedInstance(id int64) error {
	_, err := db.Exec(`UPDATE managed_database_instances SET role = ?, fence = '', retired_at = NULL, state = ?, message = '', applied = '' WHERE id = ? AND role = ?`,
		RoleReplica, ManagedReplicaCatchingUp, id, RoleFenced)
	return err
}

// ResumeManagedOperation has an operation that was to be undone go on
// instead, from a phase.
func (db *DB) ResumeManagedOperation(id int64, phase string) error {
	_, err := db.Exec(`UPDATE managed_database_operations SET status = ?, message = '', phase = ? WHERE id = ? AND status = ?`, OperationRunning, phase, id, OperationUndoing)
	return err
}

// FencedPort is where an old primary was published.
type FencedPort struct {
	Server string
	Port   int
}

// ManagedFencedPorts are the ports that nobody may be led to any more: of old
// primaries that may still run, and of those that a restore in place has
// replaced. Nothing listens there, but the load balancer has no limit on how
// long it dials, and whoever connected at that moment would wait with it.
func (db *DB) ManagedFencedPorts() ([]FencedPort, error) {
	rows, err := db.Query(`SELECT server, node_port FROM managed_database_instances WHERE (role = ? AND fence = ? OR role = ?) AND node_port != 0 ORDER BY server, node_port`,
		RoleFenced, FencePending, RoleRetired)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []FencedPort{}
	for rows.Next() {
		var p FencedPort
		if err := rows.Scan(&p.Server, &p.Port); err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}
