package database

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Copies of backups in destinations, one row for each. The one on the app's
// own node has none: that is the backup's own row and its status.
//
// backup_id has no foreign key: a copy may outlive its backup's row until its
// objects are deleted, and an older release deletes backups without knowing
// about copies.
const backupCopyTables = `
CREATE TABLE IF NOT EXISTS backup_copies (
	uid TEXT PRIMARY KEY,
	backup_id INTEGER NOT NULL,
	destination_id INTEGER NOT NULL REFERENCES storage_destinations(id),
	status TEXT NOT NULL CHECK (status IN ('running', 'succeeded', 'failed', 'deleting')),
	-- JSON: name, size and SHA-256 of each archive, in the order of the
	-- backup's items. Saved before the copy's list is written, so a running
	-- copy without any was never finished
	objects TEXT NOT NULL DEFAULT '[]',
	size INTEGER NOT NULL DEFAULT 0,
	message TEXT NOT NULL DEFAULT '',
	-- A failed copy that may have left objects behind
	leftovers BOOLEAN NOT NULL DEFAULT 0,
	checked_at DATETIME,
	created_at DATETIME NOT NULL,
	finished_at DATETIME
);
CREATE INDEX IF NOT EXISTS backup_copies_backup ON backup_copies (backup_id)`

const (
	// BackupElsewhere is the status of a backup that isn't on its app's own
	// node, and is in a destination. Older releases don't offer to restore it.
	BackupElsewhere = "elsewhere"

	CopyRunning   = "running"
	CopySucceeded = "succeeded"
	CopyFailed    = "failed"
	CopyDeleting  = "deleting"
)

// BackupCopy is a backup in a destination.
type BackupCopy struct {
	UID           string `json:"-"`
	BackupID      int64  `json:"-"`
	DestinationID int64  `json:"-"`
	// The destination's name
	Destination string          `json:"destination"`
	Status      string          `json:"status"`
	Objects     json.RawMessage `json:"-"`
	// Bytes of its objects
	Size       int64      `json:"size"`
	Message    string     `json:"message,omitempty"`
	Leftovers  bool       `json:"-"`
	CheckedAt  *time.Time `json:"checked_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

const selectCopies = `SELECT c.uid, c.backup_id, c.destination_id, d.name, c.status, c.objects, c.size, c.message,
	c.leftovers, c.checked_at, c.created_at, c.finished_at
	FROM backup_copies c JOIN storage_destinations d ON d.id = c.destination_id `

func (db *DB) backupCopies(where string, args ...any) ([]BackupCopy, error) {
	// The newest backup first
	rows, err := db.Query(selectCopies+where+` ORDER BY c.backup_id DESC, d.name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	copies := []BackupCopy{}
	for rows.Next() {
		var c BackupCopy
		var objects string
		var checked, finished sql.NullTime
		if err := rows.Scan(&c.UID, &c.BackupID, &c.DestinationID, &c.Destination, &c.Status, &objects, &c.Size, &c.Message,
			&c.Leftovers, &checked, &c.CreatedAt, &finished); err != nil {
			return nil, err
		}
		c.Objects, c.CheckedAt, c.FinishedAt = json.RawMessage(objects), timeOrNil(checked), timeOrNil(finished)
		copies = append(copies, c)
	}
	return copies, rows.Err()
}

// AddBackupCopy records a copy that is starting.
func (db *DB) AddBackupCopy(c *BackupCopy) error {
	c.Status, c.CreatedAt = CopyRunning, time.Now().UTC()
	_, err := db.Exec(`INSERT INTO backup_copies (uid, backup_id, destination_id, status, created_at) VALUES (?, ?, ?, ?, ?)`,
		c.UID, c.BackupID, c.DestinationID, c.Status, c.CreatedAt)
	return err
}

// CopiesOfBackup returns the copies of one backup, by destination.
func (db *DB) CopiesOfBackup(id int64) ([]BackupCopy, error) {
	return db.backupCopies(`WHERE c.backup_id = ?`, id)
}

// CopiesOf returns the copies of an environment's backups, the newest backup
// first.
func (db *DB) CopiesOf(app, env string) ([]BackupCopy, error) {
	return db.backupCopies(`JOIN backups b ON b.id = c.backup_id WHERE b.app = ? AND b.environment = ?`, app, env)
}

// UnsettledCopies are those that something is left to do for: running,
// deleting, failed with objects left behind, or without their backup.
func (db *DB) UnsettledCopies() ([]BackupCopy, error) {
	return db.backupCopies(`WHERE c.status IN (?, ?) OR (c.status = ? AND c.leftovers)
		OR NOT EXISTS (SELECT 1 FROM backups b WHERE b.id = c.backup_id)`, CopyRunning, CopyDeleting, CopyFailed)
}

// SetCopyObjects records what was written, before the copy's list is.
func (db *DB) SetCopyObjects(uid string, objects any, size int64) error {
	data, err := json.Marshal(objects)
	if err != nil {
		return err
	}
	return db.changeCopy(uid, CopyRunning, `objects = ?, size = ?`, string(data), size)
}

// SetCopySucceeded ends a running copy. checked says when its objects were
// read again, if they were.
func (db *DB) SetCopySucceeded(uid string, checked *time.Time) error {
	return db.changeCopy(uid, CopyRunning, `status = ?, message = '', checked_at = COALESCE(?, checked_at), finished_at = ?`,
		CopySucceeded, utcOrNil(checked), time.Now().UTC())
}

// SetCopyFailed ends a running copy that can't be used. leftovers says that
// its objects may still be there.
func (db *DB) SetCopyFailed(uid, message string, leftovers bool) error {
	return db.changeCopy(uid, CopyRunning, `status = ?, message = ?, leftovers = ?, finished_at = ?`, CopyFailed, message, leftovers, time.Now().UTC())
}

// SetCopyClean records that a failed copy left nothing behind.
func (db *DB) SetCopyClean(uid string) error { return db.changeCopy(uid, CopyFailed, `leftovers = 0`) }

// SetCopyMessage says what a copy waits for.
func (db *DB) SetCopyMessage(uid, message string) error {
	return db.changeCopy(uid, "", `message = ?`, message)
}

// SetCopyDeleting is before any of its objects is deleted: it's never offered
// again.
func (db *DB) SetCopyDeleting(uid string) error {
	return db.changeCopy(uid, "", `status = ?`, CopyDeleting)
}

// changeCopy changes a copy with the status from, or any if that's empty. It
// gives an error when there is none: nobody goes on with one that was deleted,
// and what was given up never becomes good again, as its objects may be gone.
func (db *DB) changeCopy(uid, from, set string, args ...any) error {
	res, err := db.Exec(`UPDATE backup_copies SET `+set+` WHERE uid = ? AND (? = '' OR status = ?)`, append(args, uid, from, from)...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return fmt.Errorf("there is no copy %s of a backup, or it isn't %s any more", uid, cmp.Or(from, "there"))
	}
	return nil
}

// DeleteBackupCopy forgets a copy, once its objects are gone.
func (db *DB) DeleteBackupCopy(uid string) error {
	_, err := db.Exec(`DELETE FROM backup_copies WHERE uid = ?`, uid)
	return err
}

// SetBackupElsewhere is for a backup that is only in destinations from now
// on: its archives on the node were deleted.
func (db *DB) SetBackupElsewhere(id int64) error {
	_, err := db.Exec(`UPDATE backups SET status = ? WHERE id = ?`, BackupElsewhere, id)
	return err
}

// SetBackupStopped records the containers a backup stops, before it does, and
// with none that they were started again. A restart in between would leave
// the app down.
func (db *DB) SetBackupStopped(id int64, containers []string) error {
	_, err := db.Exec(`UPDATE backups SET stopped = ? WHERE id = ?`, strings.Join(containers, " "), id)
	return err
}

// StoppedByBackup are containers that an interrupted backup left stopped.
type StoppedByBackup struct {
	BackupID                 int64
	App, Environment, Server string
	Containers               []string
}

func (db *DB) StoppedByBackups() ([]StoppedByBackup, error) {
	rows, err := db.Query(`SELECT id, app, environment, server, stopped FROM backups WHERE stopped <> '' AND status <> ?`, BackupRunning)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []StoppedByBackup{}
	for rows.Next() {
		var s StoppedByBackup
		var containers string
		if err := rows.Scan(&s.BackupID, &s.App, &s.Environment, &s.Server, &containers); err != nil {
			return nil, err
		}
		s.Containers = strings.Fields(containers)
		all = append(all, s)
	}
	return all, rows.Err()
}

// BackupPlace is where an environment's backups go, and for how long.
type BackupPlace struct {
	// The destination's uid; empty for the app's own node
	Destination string `json:"destination,omitempty"`
	// Always keep this many. 0: as many as the environment says
	Keep int `json:"keep,omitempty"`
	// Also keep all from this many days
	KeepDays int `json:"keep_days,omitempty"`
}

// What each kind of thing goes to, unless an app says otherwise. Backups may
// have several rows, the others one. Without a destination it's the app's own
// node, which only backups can have.
const storageUseTables = `
CREATE TABLE IF NOT EXISTS storage_uses (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	use TEXT NOT NULL CHECK (use IN ('self', 'streams', 'backups', 'images', 'databases')),
	destination_id INTEGER REFERENCES storage_destinations(id),
	keep INTEGER NOT NULL DEFAULT 0,
	keep_days INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS storage_uses_place ON storage_uses (use, COALESCE(destination_id, 0))`

const useBackups = "backups"

// checkPlaces refuses places that can't be used, and says which destinations
// they are.
func checkPlaces(tx *sql.Tx, places []BackupPlace) ([]any, error) {
	ids := []any{}
	seen := map[string]bool{}
	for _, p := range places {
		if seen[p.Destination] {
			return nil, errors.New("backups can't go to the same place twice")
		}
		seen[p.Destination] = true
		if p.Keep < 0 || p.Keep > 1000 || p.KeepDays < 0 || p.KeepDays > 3650 {
			return nil, errors.New("keep up to 1,000 backups, and up to 3,650 days")
		}
		if p.Destination == "" {
			ids = append(ids, nil)
			continue
		}
		var id int64
		err := tx.QueryRow(`SELECT id FROM storage_destinations WHERE uid = ? AND state <> ?`, p.Destination, DestinationRemoving).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNoDestination
		}
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// SetDefaultBackupPlaces sets where backups go unless an environment says
// otherwise. None: only to the app's own node.
func (db *DB) SetDefaultBackupPlaces(places []BackupPlace) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ids, err := checkPlaces(tx, places)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM storage_uses WHERE use = ?`, useBackups); err != nil {
		return err
	}
	for i, p := range places {
		if _, err := tx.Exec(`INSERT INTO storage_uses (use, destination_id, keep, keep_days) VALUES (?, ?, ?, ?)`,
			useBackups, ids[i], p.Keep, p.KeepDays); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetBackupPlaces sets where one environment's backups go. None: where
// everyone's do.
func (db *DB) SetBackupPlaces(environmentID int64, places []BackupPlace) error {
	return db.ChangeBackupPlan(environmentID, BackupPlanChange{Places: &places})
}

// BackupPlanChange is what to change; nil leaves it as it is.
type BackupPlanChange struct {
	// None: where everyone's go
	Places *[]BackupPlace
	// 15:04 in UTC; empty for not every day
	DailyAt *string
}

// ChangeBackupPlan changes where and when an environment is backed up.
func (db *DB) ChangeBackupPlan(environmentID int64, change BackupPlanChange) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if change.Places != nil {
		if _, err := checkPlaces(tx, *change.Places); err != nil {
			return err
		}
		var value any
		if len(*change.Places) > 0 {
			data, err := json.Marshal(*change.Places)
			if err != nil {
				return err
			}
			value = string(data)
		}
		if err := changeOne(tx, `UPDATE environments SET backup_places = ? WHERE id = ?`, value, environmentID); err != nil {
			return err
		}
	}
	if change.DailyAt != nil {
		if at := *change.DailyAt; at != "" {
			if t, err := time.Parse("15:04", at); err != nil || t.Format("15:04") != at {
				return fmt.Errorf("%q isn't a time of day like 03:00", at)
			}
		}
		// The same time again doesn't make a late one on time
		if err := changeOne(tx, `UPDATE environments SET backup_daily_since = CASE WHEN backup_daily_at = ?1 THEN backup_daily_since ELSE ?2 END,
			backup_daily_at = ?1 WHERE id = ?3`, *change.DailyAt, time.Now().UTC(), environmentID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func changeOne(tx *sql.Tx, query string, args ...any) error {
	res, err := tx.Exec(query, args...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// BackupPlan is what an environment says about its backups itself.
type BackupPlan struct {
	EnvironmentID    int64
	App, Environment string
	// It has places of its own, and doesn't follow everyone's
	OwnPlaces bool
	// 15:04 in UTC, and since when; empty for not every day
	DailyAt string
	Since   time.Time
}

// BackupPlans returns those of all environments.
func (db *DB) BackupPlans() ([]BackupPlan, error) {
	rows, err := db.Query(`SELECT e.id, a.name, e.name, COALESCE(e.backup_places, '') <> '', e.backup_daily_at, e.backup_daily_since
		FROM environments e JOIN apps a ON a.id = e.app_id ORDER BY a.name, e.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []BackupPlan{}
	for rows.Next() {
		var p BackupPlan
		var since sql.NullTime
		if err := rows.Scan(&p.EnvironmentID, &p.App, &p.Environment, &p.OwnPlaces, &p.DailyAt, &since); err != nil {
			return nil, err
		}
		p.Since = since.Time
		all = append(all, p)
	}
	return all, rows.Err()
}

// BackupBrief is a backup without what is in it, for looking at all of them.
type BackupBrief struct {
	ID                       int64
	App, Environment, Server string
	Status, Message          string
	// Bytes of its archives
	Size      int64
	CreatedAt time.Time
	// Without their objects
	Copies []BackupCopy
}

// BackupBriefs returns every backup, the newest first; of one environment
// when app isn't empty.
func (db *DB) BackupBriefs(app, env string) ([]BackupBrief, error) {
	rows, err := db.Query(`SELECT id, app, environment, server, status, COALESCE(message, ''), size, created_at FROM backups
		WHERE ?1 = '' OR app = ?1 AND environment = ?2 ORDER BY id DESC`, app, env)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []BackupBrief{}
	at := map[int64]int{}
	for rows.Next() {
		var b BackupBrief
		if err := rows.Scan(&b.ID, &b.App, &b.Environment, &b.Server, &b.Status, &b.Message, &b.Size, &b.CreatedAt); err != nil {
			return nil, err
		}
		at[b.ID] = len(all)
		all = append(all, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	copies, err := db.backupCopies(`JOIN backups b ON b.id = c.backup_id WHERE c.status <> ? AND (? = '' OR b.app = ? AND b.environment = ?)`,
		CopyDeleting, app, app, env)
	if err != nil {
		return nil, err
	}
	for _, c := range copies {
		if i, ok := at[c.BackupID]; ok {
			c.Objects = nil
			all[i].Copies = append(all[i].Copies, c)
		}
	}
	return all, nil
}

// DefaultBackupPlaces says where backups go unless an environment says
// otherwise. It's never empty.
func (db *DB) DefaultBackupPlaces() ([]BackupPlace, error) { return db.BackupPlaces("", "") }

// BackupPlaces says where an environment's backups go: what it says itself,
// or everyone's, or the app's own node.
func (db *DB) BackupPlaces(app, env string) ([]BackupPlace, error) {
	var own sql.NullString
	err := db.QueryRow(`SELECT e.backup_places FROM environments e JOIN apps a ON a.id = e.app_id WHERE a.name = ? AND e.name = ?`, app, env).Scan(&own)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	places := []BackupPlace{}
	if own.String != "" {
		if err := json.Unmarshal([]byte(own.String), &places); err != nil {
			return nil, fmt.Errorf("where the backups of %s/%s go can't be read: %w", app, env, err)
		}
		if len(places) > 0 {
			return places, nil
		}
	}
	rows, err := db.Query(`SELECT COALESCE(d.uid, ''), u.keep, u.keep_days FROM storage_uses u
		LEFT JOIN storage_destinations d ON d.id = u.destination_id WHERE u.use = ? ORDER BY u.id`, useBackups)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p BackupPlace
		if err := rows.Scan(&p.Destination, &p.Keep, &p.KeepDays); err != nil {
			return nil, err
		}
		places = append(places, p)
	}
	if len(places) == 0 {
		places = append(places, BackupPlace{})
	}
	return places, rows.Err()
}
