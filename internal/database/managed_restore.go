package database

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Restores of managed databases in place (docs/roadmap/managed-databases.md#restore):
// a second instance is restored beside the primary and takes its place. The
// one it replaced is kept, retired, until someone confirms.

// ErrRestoreOpen: one at a time, as there is one place for the data from
// before.
var ErrRestoreOpen = fmt.Errorf("%w: the data from before the last restore is still kept. Confirm that restore or go back first", ErrDatabaseState)

// ErrNoRestore is for a database that has nothing to confirm or go back to.
var ErrNoRestore = fmt.Errorf("%w: there is no restore to confirm or to go back from", ErrDatabaseState)

// BeginManagedRestore starts restoring a database in place, into an instance
// of its own on the same node, whose volume name gives.
func (db *DB) BeginManagedRestore(d *ManagedDatabase, p *RestorePoint, volume func(number int) string, by string) (*ManagedOperation, error) {
	params := OperationParams{Restore: p}
	return db.beginOperation(d.ID, OperationRestore, d.State, []string{ManagedRunning, ManagedStopped},
		&params, by, func(tx *sql.Tx) error {
			var others int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM managed_database_instances WHERE database_id = ? AND role IN (?, ?)`,
				d.ID, RoleRetired, RoleRestoring).Scan(&others); err != nil {
				return err
			}
			if others > 0 {
				return ErrRestoreOpen
			}
			number, err := nextInstance(tx, d.ID)
			if err != nil {
				return err
			}
			params.Instance = number
			_, err = tx.Exec(`INSERT INTO managed_database_instances (database_id, number, server, role, volume, restored_to)
				SELECT database_id, ?, server, ?, ?, ? FROM managed_database_instances WHERE database_id = ? AND role = ?`,
				number, RoleRestoring, volume(number), p.Moment.UTC(), d.ID, RolePrimary)
			return err
		})
}

// BeginManagedRestoreEnd confirms the last restore, or goes back from it.
func (db *DB) BeginManagedRestoreEnd(d *ManagedDatabase, kind, by string) (*ManagedOperation, error) {
	retired := d.Retired()
	if retired == nil {
		return nil, ErrNoRestore
	}
	return db.beginOperation(d.ID, kind, d.State, []string{ManagedRunning, ManagedStopped}, &OperationParams{Instance: retired.Number}, by, func(tx *sql.Tx) error {
		var role string
		err := tx.QueryRow(`SELECT role FROM managed_database_instances WHERE id = ?`, retired.ID).Scan(&role)
		if errors.Is(err, sql.ErrNoRows) || err == nil && role != RoleRetired {
			return ErrNoRestore
		}
		return err
	})
}

// SwitchManagedPrimary makes the instance with a number the primary, and
// retires the one that was. Its log goes on from another point, so nothing
// from at on can be restored until there is a new snapshot: that is what a
// target's pause means as well. Replicas have to be copied again.
func (db *DB) SwitchManagedPrimary(databaseID int64, number int, at time.Time) error {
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
	// It keeps its port, for the gateway to refuse (ManagedFencedPorts)
	if _, err := tx.Exec(`UPDATE managed_database_instances SET role = ?, retired_at = ? WHERE database_id = ? AND role = ?`,
		RoleRetired, at.UTC(), databaseID, RolePrimary); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE managed_database_instances SET role = ?, retired_at = NULL, node_port = 0 WHERE database_id = ? AND number = ?`,
		RolePrimary, databaseID, number); err != nil {
		return err
	}
	// They follow the one that was, and have what it had
	if _, err := tx.Exec(`UPDATE managed_database_instances SET state = ?, message = '', reads = 0 WHERE database_id = ? AND role = ?`,
		ManagedReplicaOutdated, databaseID, RoleReplica); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE managed_database_targets SET paused_at = ? WHERE database_id = ?`, at.UTC(), databaseID); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteManagedInstance forgets an instance that isn't the primary.
func (db *DB) DeleteManagedInstance(id int64) error {
	_, err := db.Exec(`DELETE FROM managed_database_instances WHERE id = ? AND role != ?`, id, RolePrimary)
	return err
}

// RaiseManagedEpoch records a timeline that a database's log has used.
func (db *DB) RaiseManagedEpoch(databaseID int64, epoch int) error {
	_, err := db.Exec(`UPDATE managed_databases SET epoch = MAX(epoch, ?) WHERE id = ?`, epoch, databaseID)
	return err
}

// SetManagedArchivedTo records up to when the log is in a target.
func (db *DB) SetManagedArchivedTo(targetID int64, to time.Time) error {
	_, err := db.Exec(`UPDATE managed_database_targets SET archived_to = ? WHERE id = ? AND paused_at IS NULL`, to.UTC(), targetID)
	return err
}

// SetManagedRestoredTo records which moment an instance's data is from.
func (db *DB) SetManagedRestoredTo(id int64, moment time.Time) error {
	_, err := db.Exec(`UPDATE managed_database_instances SET restored_to = ? WHERE id = ?`, moment.UTC(), id)
	return err
}

// GetManagedSnapshot returns a snapshot by its ID, or nil.
func (db *DB) GetManagedSnapshot(id int64) (*ManagedSnapshot, error) {
	list, err := db.querySnapshots(`WHERE s.id = ?`, id)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}
