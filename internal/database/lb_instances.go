package database

import (
	"database/sql"
	"strconv"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
)

// KeepLBConfigVersions is how many config versions an instance keeps; the
// last accepted one is kept as well, however old.
const KeepLBConfigVersions = 100

// LBInstance is a row of lb_instances.
type LBInstance struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// nil for the gateway Docktrine runs on
	ServerID     *int64 `json:"server_id,omitempty"`
	AdminAddress string `json:"admin_address"`
	Status       string `json:"status"`
	// The hash of the config the instance last reported running
	ConfigHash string `json:"config_hash,omitempty"`
	// Set while the instance is pinned to a version: reverted, paused or in
	// safe mode. The reconcile loop leaves it alone.
	PinnedVersion *int64     `json:"pinned_version,omitempty"`
	LastSeenAt    *time.Time `json:"last_seen_at,omitempty"`
}

// LBConfigVersion is a row of lb_config_versions.
type LBConfigVersion struct {
	ID         int64  `json:"id"`
	InstanceID int64  `json:"instance_id"`
	ConfigJSON string `json:"config_json,omitempty"`
	Hash       string `json:"hash"`
	Cause      string `json:"cause"`
	// nil until the instance answered
	Accepted  *bool     `json:"accepted"`
	Error     string    `json:"error,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

func scanLBInstance(row interface{ Scan(...any) error }) (*LBInstance, error) {
	var i LBInstance
	var hash, pinned sql.NullString
	var seen sql.NullTime
	if err := row.Scan(&i.ID, &i.Name, &i.ServerID, &i.AdminAddress, &i.Status, &hash, &pinned, &seen); err != nil {
		return nil, err
	}
	i.ConfigHash = hash.String
	if pinned.Valid {
		if id, err := strconv.ParseInt(pinned.String, 10, 64); err == nil {
			i.PinnedVersion = &id
		}
	}
	if seen.Valid {
		t := seen.Time
		i.LastSeenAt = &t
	}
	return &i, nil
}

const lbInstanceColumns = `id, name, server_id, admin_address, status, config_hash, pinned_version, last_seen_at`

// EnsureLBInstance returns the instance named name, creating it on the
// gateway (no server) with the admin address given when it doesn't exist.
func (db *DB) EnsureLBInstance(name, adminAddress string) (*LBInstance, error) {
	if _, err := db.Exec(`INSERT INTO lb_instances (name, admin_address) VALUES (?, ?)
		ON CONFLICT(name) DO NOTHING`, name, adminAddress); err != nil {
		return nil, err
	}
	return db.GetLBInstance(name)
}

// GetLBInstance returns the instance named name, or nil.
func (db *DB) GetLBInstance(name string) (*LBInstance, error) {
	i, err := scanLBInstance(db.QueryRow(`SELECT `+lbInstanceColumns+` FROM lb_instances WHERE name = ?`, name))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return i, err
}

// SetLBInstanceSeen records what an instance reported: its status, and the
// hash of the config it runs ("" when it couldn't be read).
func (db *DB) SetLBInstanceSeen(id int64, status, hash string) error {
	var h any
	if hash != "" {
		h = hash
	}
	if status == lb.InstanceUnreachable {
		_, err := db.Exec(`UPDATE lb_instances SET status = ? WHERE id = ?`, status, id)
		return err
	}
	_, err := db.Exec(`UPDATE lb_instances SET status = ?, config_hash = ?, last_seen_at = ? WHERE id = ?`,
		status, h, time.Now().UTC(), id)
	return err
}

// SetLBInstancePin pins an instance to a config version, or unpins it
// (version nil).
func (db *DB) SetLBInstancePin(id int64, version *int64) error {
	var v any
	if version != nil {
		v = strconv.FormatInt(*version, 10)
	}
	_, err := db.Exec(`UPDATE lb_instances SET pinned_version = ? WHERE id = ?`, v, id)
	return err
}

// AddLBConfigVersion records a config about to be loaded, then trims the
// instance's history to the last KeepLBConfigVersions, keeping the last
// accepted version too. It sets v.ID.
func (db *DB) AddLBConfigVersion(v *LBConfigVersion) error {
	v.CreatedAt = time.Now().UTC()
	res, err := db.Exec(`INSERT INTO lb_config_versions (instance_id, config_json, hash, cause, accepted, error, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, v.InstanceID, v.ConfigJSON, v.Hash, v.Cause, v.Accepted, nullString(v.Error), v.CreatedAt)
	if err != nil {
		return err
	}
	if v.ID, err = res.LastInsertId(); err != nil {
		return err
	}
	// A pinned version is kept too, or a revert could lose what it runs
	_, err = db.Exec(`DELETE FROM lb_config_versions WHERE instance_id = ?
		AND id NOT IN (SELECT id FROM lb_config_versions WHERE instance_id = ? ORDER BY id DESC LIMIT ?)
		AND id != COALESCE((SELECT MAX(id) FROM lb_config_versions WHERE instance_id = ? AND accepted = 1), 0)
		AND id != COALESCE((SELECT CAST(pinned_version AS INTEGER) FROM lb_instances WHERE id = ?), 0)`,
		v.InstanceID, v.InstanceID, KeepLBConfigVersions, v.InstanceID, v.InstanceID)
	return err
}

// SetLBConfigVersionResult records whether the instance accepted a version;
// accepted stays NULL when it didn't answer.
func (db *DB) SetLBConfigVersionResult(id int64, accepted *bool, errMsg string) error {
	_, err := db.Exec(`UPDATE lb_config_versions SET accepted = ?, error = ? WHERE id = ?`, accepted, nullString(errMsg), id)
	return err
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func scanLBConfigVersion(row interface{ Scan(...any) error }, withConfig bool) (*LBConfigVersion, error) {
	var v LBConfigVersion
	var accepted sql.NullBool
	var errMsg sql.NullString
	dest := []any{&v.ID, &v.InstanceID, &v.Hash, &v.Cause, &accepted, &errMsg, &v.CreatedAt}
	if withConfig {
		dest = append(dest, &v.ConfigJSON)
	}
	if err := row.Scan(dest...); err != nil {
		return nil, err
	}
	if accepted.Valid {
		v.Accepted = &accepted.Bool
	}
	v.Error = errMsg.String
	return &v, nil
}

const lbVersionColumns = `id, instance_id, hash, cause, accepted, error, created_at`

// ListLBConfigVersions returns an instance's versions, newest first,
// without their configs.
func (db *DB) ListLBConfigVersions(instanceID int64, limit int) ([]LBConfigVersion, error) {
	rows, err := db.Query(`SELECT `+lbVersionColumns+` FROM lb_config_versions
		WHERE instance_id = ? ORDER BY id DESC LIMIT ?`, instanceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := []LBConfigVersion{}
	for rows.Next() {
		v, err := scanLBConfigVersion(rows, false)
		if err != nil {
			return nil, err
		}
		versions = append(versions, *v)
	}
	return versions, rows.Err()
}

// GetLBConfigVersion returns one of an instance's versions with its
// config, or nil.
func (db *DB) GetLBConfigVersion(instanceID, id int64) (*LBConfigVersion, error) {
	v, err := scanLBConfigVersion(db.QueryRow(`SELECT `+lbVersionColumns+`, config_json FROM lb_config_versions
		WHERE instance_id = ? AND id = ?`, instanceID, id), true)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return v, err
}

// LatestLBConfigVersion returns an instance's newest version with its
// config, or nil.
func (db *DB) LatestLBConfigVersion(instanceID int64) (*LBConfigVersion, error) {
	v, err := scanLBConfigVersion(db.QueryRow(`SELECT `+lbVersionColumns+`, config_json FROM lb_config_versions
		WHERE instance_id = ? ORDER BY id DESC LIMIT 1`, instanceID), true)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return v, err
}

// ListLBSystemRoutes returns the system routes, for safe mode.
func (db *DB) ListLBSystemRoutes() ([]lb.Route, error) {
	all, err := db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	system := []lb.Route{}
	for _, r := range all {
		if r.Source == lb.SourceSystem {
			system = append(system, r)
		}
	}
	return system, nil
}
