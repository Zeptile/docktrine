package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Managed databases (docs/roadmap/managed-databases.md): the server, its
// instances on nodes, and the operations that change them.
//
// An operation's phase is saved before it starts, so that after a restart
// Docktrine goes on from it. The index on unfinished ones allows one at a
// time per database.
const managedDatabaseTables = `
CREATE TABLE IF NOT EXISTS managed_databases (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT UNIQUE NOT NULL,
	engine TEXT NOT NULL,
	-- The major version
	version TEXT NOT NULL,
	-- Tag and digest
	image TEXT NOT NULL,
	memory_mb INTEGER NOT NULL,
	-- 0 for no limit
	cpus REAL NOT NULL DEFAULT 0,
	-- The engine's own that someone changed, by name
	settings TEXT NOT NULL DEFAULT '{}',
	state TEXT NOT NULL,
	message TEXT NOT NULL DEFAULT '',
	-- A random ID: marks what is this database's on the node, and names its
	-- snapshots, so a new database can't be taken for an old one of its name
	stanza TEXT UNIQUE NOT NULL,
	-- The highest timeline its log ever had: a restore in place or a
	-- promotion begins the next one, and none is used twice
	epoch INTEGER NOT NULL DEFAULT 1,
	created_by TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE TABLE IF NOT EXISTS managed_database_instances (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	database_id INTEGER NOT NULL REFERENCES managed_databases(id) ON DELETE CASCADE,
	-- Never reused
	number INTEGER NOT NULL,
	server TEXT NOT NULL,
	role TEXT NOT NULL,
	volume TEXT NOT NULL,
	-- Its network's bridge on the node
	bridge TEXT NOT NULL DEFAULT '',
	-- Where it's published at the node's private address; 0 for nowhere
	node_port INTEGER NOT NULL DEFAULT 0,
	-- The moment its data was restored to, if it was
	restored_to DATETIME,
	-- Since when another one has its place
	retired_at DATETIME,
	-- The rest is about replicas, as last seen (ReplicaStatus)
	state TEXT NOT NULL DEFAULT '',
	message TEXT NOT NULL DEFAULT '',
	lag_bytes INTEGER NOT NULL DEFAULT 0,
	lag_seconds REAL NOT NULL DEFAULT 0,
	lag_at DATETIME,
	streamed_at DATETIME,
	held_bytes INTEGER NOT NULL DEFAULT 0,
	held_limit INTEGER NOT NULL DEFAULT 0,
	reads BOOLEAN NOT NULL DEFAULT 0,
	-- Which config it runs with, as a sum
	applied TEXT NOT NULL DEFAULT '',
	-- Of an old primary: whether it was seen stopped
	fence TEXT NOT NULL DEFAULT '',
	UNIQUE (database_id, number)
);
CREATE UNIQUE INDEX IF NOT EXISTS managed_database_one_primary
	ON managed_database_instances (database_id) WHERE role = 'primary';
CREATE TABLE IF NOT EXISTS managed_database_operations (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	database_id INTEGER NOT NULL REFERENCES managed_databases(id) ON DELETE CASCADE,
	kind TEXT NOT NULL,
	phase TEXT NOT NULL DEFAULT '',
	params TEXT NOT NULL DEFAULT '{}',
	status TEXT NOT NULL,
	message TEXT NOT NULL DEFAULT '',
	log TEXT NOT NULL DEFAULT '',
	-- What an import signs in to its source with, encrypted, while it runs
	secret BLOB,
	created_by TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	finished_at DATETIME
);
CREATE UNIQUE INDEX IF NOT EXISTS managed_database_one_operation
	ON managed_database_operations (database_id) WHERE status IN ('running', 'undoing');
`

// States of a managed database: what Docktrine last made of it. Whether
// PostgreSQL answers right now is asked of it, not stored.
const (
	ManagedCreating   = "creating"
	ManagedRunning    = "running"
	ManagedStarting   = "starting"
	ManagedStopping   = "stopping"
	ManagedStopped    = "stopped"
	ManagedDestroying = "destroying"
	// Its container is gone and its data kept: starting it brings it back
	ManagedDestroyed = "destroyed"
	// It couldn't be created. Nothing of it is left on the node
	ManagedFailed = "failed"
)

// Kinds of operation.
const (
	OperationCreate  = "create"
	OperationStart   = "start"
	OperationStop    = "stop"
	OperationDestroy = "destroy"
	OperationLink    = "link"
	OperationUnlink  = "unlink"
	OperationRotate  = "rotate"
	OperationRestart = "restart"
	// Other settings, memory or CPUs
	OperationConfigure = "configure"
	// Back to an earlier moment, in place: the data from before stays until
	// a confirm deletes it, or an undo goes back to it. Restored into a new
	// database, that one's operation is a create
	OperationRestore        = "restore"
	OperationRestoreConfirm = "restore-confirm"
	OperationRestoreUndo    = "restore-undo"
	// A copy of a database from an app or an address, into a new one in it
	OperationImport = "import"
	// A newer minor version, on the same data
	OperationUpgrade = "upgrade"
	// A copy on another node that follows the primary
	OperationReplicaAdd = "replica-add"
	// The same once more, for one that can't catch up
	OperationReplicaRebuild = "replica-rebuild"
	OperationReplicaRemove  = "replica-remove"
	// A replica takes the primary's place
	OperationPromote = "promote"
)

// Statuses of an operation. Undoing is a failed create that still has to
// clean up, which is retried until the node lets it.
const (
	OperationRunning   = "running"
	OperationUndoing   = "undoing"
	OperationSucceeded = "succeeded"
	OperationFailed    = "failed"
)

// Roles of an instance.
const (
	RolePrimary = "primary"
	// It's being restored, beside the primary
	RoleRestoring = "restoring"
	// It was the primary before a restore, or before going back from one.
	// Only its volumes are left
	RoleRetired = "retired"
	// It follows the primary, on another node
	RoleReplica = "replica"
	// It was one. Its node didn't answer when it was removed, so what it has
	// there still has to go. It isn't among a database's instances
	RoleRemoved = "removed"
	// It was the primary until another one was promoted
	RoleFenced = "fenced"
)

var (
	ErrDatabaseExists = errors.New("there is a database with this name already")
	ErrDatabaseBusy   = errors.New("something else is being done to this database")
	ErrDatabaseState  = errors.New("the database's state doesn't allow this")
)

// ManagedDatabase is a database server Docktrine runs.
type ManagedDatabase struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Engine   string `json:"engine"`
	Version  string `json:"version"`
	Image    string `json:"image"`
	MemoryMB int    `json:"memory_mb"`
	// 0 for no limit
	CPUs float64 `json:"cpus"`
	// The engine's own settings that someone changed, by name
	Settings  map[string]string `json:"settings"`
	State     string            `json:"state"`
	Message   string            `json:"message,omitempty"`
	Stanza    string            `json:"-"`
	Epoch     int               `json:"-"`
	CreatedBy string            `json:"created_by"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
	Instances []ManagedInstance `json:"instances"`
	// The newer minor version that is out. Not stored
	Upgrade *ManagedUpgrade `json:"upgrade,omitempty"`
}

// ManagedUpgrade is a newer minor version than a database has.
type ManagedUpgrade struct {
	Version string `json:"version"`
	Image   string `json:"image"`
	// What changed in it, on the engine's own site
	Notes string `json:"notes"`
	// Why the database can't go to it
	Problem string `json:"problem,omitempty"`
}

// ManagedInstance is one container of a database, with its volume.
type ManagedInstance struct {
	ID     int64  `json:"-"`
	Number int    `json:"number"`
	Server string `json:"server"`
	Role   string `json:"role"`
	Volume string `json:"volume"`
	Bridge string `json:"-"`
	// Where it's published at the node's private address; 0 for nowhere
	NodePort int `json:"-"`
	// The moment its data was restored to
	RestoredTo *time.Time `json:"restored_to,omitempty"`
	// Since when another one has its place
	RetiredAt *time.Time `json:"retired_at,omitempty"`
	// Of a replica
	ReplicaStatus
	// Which config it runs with, as a sum
	Applied string `json:"-"`
	// Of an old primary (RoleFenced): whether it was seen stopped
	Fence string `json:"fence,omitempty"`
}

// Primary is the instance that takes writes.
func (d *ManagedDatabase) Primary() *ManagedInstance { return d.withRole(RolePrimary) }

// Retired is the instance a restore replaced, or one that was gone back
// from. Its data is kept until someone confirms.
func (d *ManagedDatabase) Retired() *ManagedInstance { return d.withRole(RoleRetired) }

func (d *ManagedDatabase) withRole(role string) *ManagedInstance {
	for i := range d.Instances {
		if d.Instances[i].Role == role {
			return &d.Instances[i]
		}
	}
	return nil
}

// WentBack says that what is retired isn't the data from before a restore,
// but what was restored, which going back couldn't take a snapshot of.
func (d *ManagedDatabase) WentBack() bool {
	old, now := d.Retired(), d.Primary()
	return old != nil && now != nil && old.Number > now.Number
}

// Instance is the one with a number, or nil.
func (d *ManagedDatabase) Instance(number int) *ManagedInstance {
	for i := range d.Instances {
		if d.Instances[i].Number == number {
			return &d.Instances[i]
		}
	}
	return nil
}

// ManagedOperation is one change of a database, done in phases.
type ManagedOperation struct {
	ID         int64  `json:"id"`
	DatabaseID int64  `json:"-"`
	Kind       string `json:"kind"`
	Phase      string `json:"phase"`
	// All of them, in order, while it isn't finished. Not stored
	Phases     []string        `json:"phases,omitempty"`
	Params     OperationParams `json:"params"`
	Status     string          `json:"status"`
	Message    string          `json:"message,omitempty"`
	Log        string          `json:"log"`
	CreatedBy  string          `json:"created_by"`
	CreatedAt  time.Time       `json:"created_at"`
	FinishedAt *time.Time      `json:"finished_at,omitempty"`
}

// OperationParams are what an operation was asked to do. Never a password:
// the API returns them.
type OperationParams struct {
	// Destroying or unlinking deletes the data too
	DeleteData bool `json:"delete_data,omitempty"`
	// Whose link it is about
	App         string `json:"app,omitempty"`
	Environment string `json:"environment,omitempty"`
	// What a configure changes it to, the names of the settings that differ,
	// and whether it restarts for them
	Config  *ManagedConfig `json:"config,omitempty"`
	Changed []string       `json:"changed,omitempty"`
	Restart bool           `json:"restart,omitempty"`
	// What a create or a restore takes the data from
	Restore *RestorePoint `json:"restore,omitempty"`
	// What an import copies, and once it's done what came of it
	Import *ImportParams `json:"import,omitempty"`
	// The number of the instance that takes the primary's place, or of the
	// replica it is about, which is on Node
	Instance int    `json:"instance,omitempty"`
	Node     string `json:"node,omitempty"`
	// What an upgrade goes from and to
	Upgrade *UpgradeStep `json:"upgrade,omitempty"`
	// What a promotion replaces
	Promotion *PromotionParams `json:"promotion,omitempty"`
	// The state before it, for when it fails and the node can't be asked
	Before string `json:"before,omitempty"`
}

// UpgradeStep is from one minor version to another, which is in Image.
type UpgradeStep struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Image string `json:"image"`
}

// RestorePoint is a moment of a database, and where its data then is.
type RestorePoint struct {
	DatabaseID int64  `json:"database_id"`
	Database   string `json:"database"`
	// The kind of target it's restored from
	Target string    `json:"target"`
	Moment time.Time `json:"moment"`
	// The snapshot to begin with, by its label
	Snapshot string `json:"snapshot"`
	// As it was at the end of that snapshot, without more of the log
	Exact bool `json:"exact,omitempty"`
}

// CreateManagedDatabase records a database with its first instance and the
// operation that creates it. It takes the place of one of the same name
// that couldn't be created.
func (db *DB) CreateManagedDatabase(d *ManagedDatabase, server, volume string, params OperationParams, by string) (*ManagedOperation, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var id int64
	var state string
	err = tx.QueryRow(`SELECT id, state FROM managed_databases WHERE name = ?`, d.Name).Scan(&id, &state)
	switch {
	case err == nil && state != ManagedFailed:
		return nil, ErrDatabaseExists
	case err == nil:
		if _, err := tx.Exec(`DELETE FROM managed_databases WHERE id = ?`, id); err != nil {
			return nil, err
		}
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	}

	if d.Settings == nil {
		d.Settings = map[string]string{}
	}
	settings, err := json.Marshal(d.Settings)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	res, err := tx.Exec(`INSERT INTO managed_databases
		(name, engine, version, image, memory_mb, cpus, settings, state, stanza, created_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.Name, d.Engine, d.Version, d.Image, d.MemoryMB, d.CPUs, string(settings), ManagedCreating, d.Stanza, by, now, now)
	if err != nil {
		return nil, err
	}
	if id, err = res.LastInsertId(); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO managed_database_instances (database_id, number, server, role, volume)
		VALUES (?, 1, ?, ?, ?)`, id, server, RolePrimary, volume); err != nil {
		return nil, err
	}
	op, err := insertOperation(tx, id, OperationCreate, params, by, now)
	if err != nil {
		return nil, err
	}
	return op, tx.Commit()
}

// BeginManagedOperation starts an operation on a database that is in one
// of the states from, and moves it to state. ErrDatabaseBusy when another
// one isn't finished.
func (db *DB) BeginManagedOperation(id int64, kind, state string, from []string, params OperationParams, by string) (*ManagedOperation, error) {
	return db.beginOperation(id, kind, state, from, &params, by, nil)
}

// beginOperation also makes a change of its own, in the same transaction,
// which may still fill in the parameters.
func (db *DB) beginOperation(id int64, kind, state string, from []string, params *OperationParams, by string, also func(*sql.Tx) error) (*ManagedOperation, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var busy bool
	if err := tx.QueryRow(`SELECT state, EXISTS (SELECT 1 FROM managed_database_operations
		WHERE database_id = managed_databases.id AND status IN (?, ?)) FROM managed_databases WHERE id = ?`,
		OperationRunning, OperationUndoing, id).Scan(&params.Before, &busy); err != nil {
		return nil, err
	}
	if busy {
		return nil, ErrDatabaseBusy
	}
	allowed := false
	for _, s := range from {
		allowed = allowed || s == params.Before
	}
	if !allowed {
		return nil, fmt.Errorf("%w: it is %s", ErrDatabaseState, params.Before)
	}
	if also != nil {
		if err := also(tx); err != nil {
			return nil, err
		}
	}
	now := time.Now().UTC()
	if _, err := tx.Exec(`UPDATE managed_databases SET state = ?, message = '', updated_at = ? WHERE id = ?`, state, now, id); err != nil {
		return nil, err
	}
	op, err := insertOperation(tx, id, kind, *params, by, now)
	if err != nil {
		return nil, err
	}
	return op, tx.Commit()
}

func insertOperation(tx *sql.Tx, id int64, kind string, params OperationParams, by string, now time.Time) (*ManagedOperation, error) {
	data, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	res, err := tx.Exec(`INSERT INTO managed_database_operations (database_id, kind, params, status, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, id, kind, string(data), OperationRunning, by, now)
	if err != nil {
		return nil, err
	}
	op := &ManagedOperation{DatabaseID: id, Kind: kind, Params: params, Status: OperationRunning, CreatedBy: by, CreatedAt: now}
	op.ID, err = res.LastInsertId()
	return op, err
}

// SetManagedOperationPhase saves the phase an operation is about to start.
func (db *DB) SetManagedOperationPhase(id int64, phase string) error {
	_, err := db.Exec(`UPDATE managed_database_operations SET phase = ? WHERE id = ?`, phase, id)
	return err
}

// UndoManagedOperation marks an operation as failed because of message,
// with what it did still to be undone.
func (db *DB) UndoManagedOperation(id int64, message string) error {
	_, err := db.Exec(`UPDATE managed_database_operations SET status = ?, message = ? WHERE id = ?`, OperationUndoing, message, id)
	return err
}

// AppendManagedOperationLog adds a line to an operation's log.
func (db *DB) AppendManagedOperationLog(id int64, line string) error {
	_, err := db.Exec(`UPDATE managed_database_operations SET log = log || ? WHERE id = ?`, line+"\n", id)
	return err
}

// FinishManagedOperation ends an operation, and with it leaves the
// database in state. The message is why it failed, if it did.
func (db *DB) FinishManagedOperation(op *ManagedOperation, status, message, state string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	if _, err := tx.Exec(`UPDATE managed_database_operations SET status = ?, message = ?, finished_at = ?, secret = NULL WHERE id = ?`,
		status, message, now, op.ID); err != nil {
		return err
	}
	if op.Kind == OperationConfigure && status == OperationSucceeded {
		if err := setManagedConfig(tx, op.DatabaseID, op.Params.Config); err != nil {
			return err
		}
	}
	if op.Kind == OperationUpgrade && status == OperationSucceeded {
		if _, err := tx.Exec(`UPDATE managed_databases SET image = ? WHERE id = ?`, op.Params.Upgrade.Image, op.DatabaseID); err != nil {
			return err
		}
	}
	switch op.Kind {
	case OperationLink, OperationUnlink, OperationRotate, OperationRestore, OperationRestoreConfirm, OperationRestoreUndo, OperationImport,
		OperationReplicaAdd, OperationReplicaRebuild, OperationReplicaRemove, OperationPromote:
		// About one app, or undone: nothing is wrong with the database
		message = ""
	case OperationConfigure, OperationUpgrade:
		if state == ManagedRunning {
			message = ""
		}
	}
	if op.Kind == OperationCreate && status == OperationSucceeded {
		message = "" // About what was restored
	}
	if _, err := tx.Exec(`UPDATE managed_databases SET state = ?, message = ?, updated_at = ? WHERE id = ?`,
		state, message, now, op.DatabaseID); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteManagedDatabase forgets a database, its instances and operations.
func (db *DB) DeleteManagedDatabase(id int64) error {
	_, err := db.Exec(`DELETE FROM managed_databases WHERE id = ?`, id)
	return err
}

// SetManagedInstanceBridge records the bridge of an instance's network.
func (db *DB) SetManagedInstanceBridge(id int64, bridge string) error {
	_, err := db.Exec(`UPDATE managed_database_instances SET bridge = ? WHERE id = ?`, bridge, id)
	return err
}

// GetManagedDatabase returns a database by name, or nil.
func (db *DB) GetManagedDatabase(name string) (*ManagedDatabase, error) {
	return firstManaged(db.queryManagedDatabases(`WHERE name = ?`, name))
}

// GetManagedDatabaseByID returns a database, or nil.
func (db *DB) GetManagedDatabaseByID(id int64) (*ManagedDatabase, error) {
	return firstManaged(db.queryManagedDatabases(`WHERE id = ?`, id))
}

func firstManaged(list []ManagedDatabase, err error) (*ManagedDatabase, error) {
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// ListManagedDatabases returns every database, by name.
func (db *DB) ListManagedDatabases() ([]ManagedDatabase, error) {
	return db.queryManagedDatabases(``)
}

func (db *DB) queryManagedDatabases(where string, args ...any) ([]ManagedDatabase, error) {
	rows, err := db.Query(`SELECT id, name, engine, version, image, memory_mb, cpus, settings, state, message, stanza, epoch,
		created_by, created_at, updated_at FROM managed_databases `+where+` ORDER BY name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []ManagedDatabase{}
	index := map[int64]int{}
	for rows.Next() {
		d := ManagedDatabase{Instances: []ManagedInstance{}}
		var settings string
		if err := rows.Scan(&d.ID, &d.Name, &d.Engine, &d.Version, &d.Image, &d.MemoryMB, &d.CPUs, &settings, &d.State, &d.Message,
			&d.Stanza, &d.Epoch, &d.CreatedBy, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(settings), &d.Settings); err != nil {
			return nil, fmt.Errorf("database %s: reading its settings: %w", d.Name, err)
		}
		index[d.ID] = len(list)
		list = append(list, d)
	}
	if err := rows.Err(); err != nil || len(list) == 0 {
		return list, err
	}
	rows.Close()

	instances, err := db.Query(`SELECT id, database_id, number, server, role, volume, bridge, node_port, restored_to, retired_at,
		state, message, lag_bytes, lag_seconds, lag_at, streamed_at, held_bytes, held_limit, reads, applied, fence
		FROM managed_database_instances WHERE role != ? ORDER BY database_id, number`, RoleRemoved)
	if err != nil {
		return nil, err
	}
	defer instances.Close()
	for instances.Next() {
		var in ManagedInstance
		var id int64
		var restored, retired, lag, streamed sql.NullTime
		if err := instances.Scan(&in.ID, &id, &in.Number, &in.Server, &in.Role, &in.Volume, &in.Bridge, &in.NodePort, &restored, &retired,
			&in.State, &in.Message, &in.LagBytes, &in.LagSeconds, &lag, &streamed, &in.HeldBytes, &in.HeldLimit, &in.Reads, &in.Applied, &in.Fence); err != nil {
			return nil, err
		}
		in.RestoredTo, in.RetiredAt, in.LagAt, in.StreamedAt = timeOrNil(restored), timeOrNil(retired), timeOrNil(lag), timeOrNil(streamed)
		if i, ok := index[id]; ok {
			list[i].Instances = append(list[i].Instances, in)
		}
	}
	return list, instances.Err()
}

const operationColumns = `id, database_id, kind, phase, params, status, message, log, created_by, created_at, finished_at`

// ListManagedOperations returns a database's operations, newest first.
func (db *DB) ListManagedOperations(databaseID int64, limit int) ([]ManagedOperation, error) {
	return db.queryOperations(`WHERE database_id = ? ORDER BY id DESC LIMIT ?`, databaseID, limit)
}

// UnfinishedManagedOperations returns those of every database that still
// have something to do.
func (db *DB) UnfinishedManagedOperations() ([]ManagedOperation, error) {
	return db.queryOperations(`WHERE status IN (?, ?) ORDER BY id`, OperationRunning, OperationUndoing)
}

func (db *DB) queryOperations(where string, args ...any) ([]ManagedOperation, error) {
	rows, err := db.Query(`SELECT `+operationColumns+` FROM managed_database_operations `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []ManagedOperation{}
	for rows.Next() {
		var op ManagedOperation
		var params string
		var finished sql.NullTime
		if err := rows.Scan(&op.ID, &op.DatabaseID, &op.Kind, &op.Phase, &params, &op.Status, &op.Message, &op.Log,
			&op.CreatedBy, &op.CreatedAt, &finished); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(params), &op.Params); err != nil {
			return nil, fmt.Errorf("operation %d: reading its parameters: %w", op.ID, err)
		}
		if finished.Valid {
			op.FinishedAt = &finished.Time
		}
		list = append(list, op)
	}
	return list, rows.Err()
}
