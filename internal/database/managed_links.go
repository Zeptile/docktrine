package database

import (
	"database/sql"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// A managed database's name on the private network, and the apps linked to
// it (docs/roadmap/managed-databases.md#names-and-links).
//
// A link is kept by the consumer's name, as app_links are: a refusal has to
// outlive the environment, and so does the data an app left behind. What is
// in the unlinking state is cleaned up in the database by an operation, now
// or once the database runs again; its secret and its way in are gone at
// once.
const managedLinkTables = `
CREATE TABLE IF NOT EXISTS managed_database_endpoints (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	database_id INTEGER NOT NULL REFERENCES managed_databases(id) ON DELETE CASCADE,
	kind TEXT NOT NULL,
	address TEXT UNIQUE NOT NULL,
	port INTEGER NOT NULL,
	-- Where the load balancer listens for it
	gateway_port INTEGER UNIQUE NOT NULL,
	UNIQUE (database_id, kind)
);
-- As private_services_release
CREATE TRIGGER IF NOT EXISTS managed_database_endpoints_release AFTER DELETE ON managed_database_endpoints
BEGIN
	UPDATE network_addresses SET last_used_at = CURRENT_TIMESTAMP WHERE address = OLD.address;
END;
CREATE TABLE IF NOT EXISTS managed_database_links (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	database_id INTEGER NOT NULL REFERENCES managed_databases(id) ON DELETE CASCADE,
	app TEXT NOT NULL,
	-- Or preview: whether every preview may have a link of its own
	environment TEXT NOT NULL,
	-- One preview: its data goes with it
	preview BOOLEAN NOT NULL DEFAULT 0,
	-- The database in the server, and the role that owns it. Empty for one
	-- that nobody chose yet
	dbname TEXT NOT NULL DEFAULT '',
	secret_key TEXT NOT NULL,
	-- The secret with the replicas' name in it, if it wants one
	replicas_key TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL,
	-- Which of the two roles that sign in is in the secret: a or b
	active TEXT NOT NULL DEFAULT '',
	-- The other one still works, as the app may not have the new password
	retiring BOOLEAN NOT NULL DEFAULT 0,
	-- Unlinked by someone: a deploy doesn't link it again
	revoked BOOLEAN NOT NULL DEFAULT 0,
	-- When the active role got its password
	password_at DATETIME,
	-- Unlinking deletes the data too
	drop_data BOOLEAN NOT NULL DEFAULT 0,
	decided_by TEXT NOT NULL DEFAULT '',
	decided_at DATETIME NOT NULL,
	UNIQUE (database_id, app, environment)
);
CREATE INDEX IF NOT EXISTS managed_database_links_consumer ON managed_database_links (app, environment);
`

// Kinds of endpoint.
const (
	// The name writes go to
	EndpointPrimary = "primary"
	// The one that is only to read, and leads to replicas. Once there it
	// stays: without a replica it leads to the primary
	EndpointReplicas = "replicas"
)

// ManagedHostname is the name of a kind of endpoint on the private network.
func ManagedHostname(database, kind string) string {
	if kind == EndpointReplicas {
		database += "-ro"
	}
	return database + ".internal"
}

// States of a link.
const (
	// A deploy asked for it, by someone who may not decide for the database
	LinkPending = "pending"
	// On an app's preview environment: each preview gets a link
	LinkApproved  = "approved"
	LinkLinking   = "linking"
	LinkLinked    = "linked"
	LinkUnlinking = "unlinking"
	// Its data is still there
	LinkUnlinked = "unlinked"
)

// ErrSecretManaged is for changing a secret that a link to a managed
// database keeps.
var ErrSecretManaged = errors.New("it's the connection string of a linked database, which Docktrine keeps: rotate its password or unlink it with docktrine db")

// LinkError is why a link can't be made, for whoever asked.
type LinkError struct{ msg string }

func (e *LinkError) Error() string { return e.msg }

func linkErrorf(format string, args ...any) error { return &LinkError{fmt.Sprintf(format, args...)} }

// ManagedEndpoint is a name's address on the private network.
type ManagedEndpoint struct {
	Kind    string `json:"kind"`
	Address string `json:"address"`
	Port    int    `json:"port"`
	// The gateway's, that the address is redirected to
	GatewayPort int `json:"gateway_port"`
}

// ManagedLink is an app's environment and its database in a server.
type ManagedLink struct {
	ID          int64  `json:"-"`
	DatabaseID  int64  `json:"-"`
	Database    string `json:"database"`
	App         string `json:"app"`
	Environment string `json:"environment"`
	Preview     bool   `json:"preview,omitempty"`
	// The database in the server, and the role that owns it
	DBName string `json:"dbname,omitempty"`
	// The secret with the connection string
	SecretKey string `json:"secret"`
	// The one with the replicas' name, if it has one
	ReplicasKey string `json:"replicas_secret,omitempty"`
	State       string `json:"state"`
	Active      string `json:"-"`
	// The password before the last rotation still works
	Retiring bool `json:"old_password_works,omitempty"`
	// Unlinked by someone: a deploy doesn't link it again
	Revoked  bool      `json:"revoked,omitempty"`
	DropData bool      `json:"-"`
	By       string    `json:"by,omitempty"`
	At       time.Time `json:"at"`
	// When its user got the password it has now
	PasswordAt *time.Time `json:"password_at,omitempty"`
}

// Consumer is the environment, as app/environment.
func (l *ManagedLink) Consumer() string { return l.App + "/" + l.Environment }

const linkColumns = `l.id, l.database_id, d.name, l.app, l.environment, l.preview, l.dbname, l.secret_key, l.replicas_key, l.state,
	l.active, l.retiring, l.revoked, l.drop_data, l.decided_by, l.decided_at, l.password_at`

func queryLinks(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, where string, args ...any) ([]ManagedLink, error) {
	rows, err := q.Query(`SELECT `+linkColumns+` FROM managed_database_links l
		JOIN managed_databases d ON d.id = l.database_id `+where+` ORDER BY d.name, l.app, l.environment`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []ManagedLink{}
	for rows.Next() {
		var l ManagedLink
		if err := rows.Scan(&l.ID, &l.DatabaseID, &l.Database, &l.App, &l.Environment, &l.Preview, &l.DBName, &l.SecretKey, &l.ReplicasKey,
			&l.State, &l.Active, &l.Retiring, &l.Revoked, &l.DropData, &l.By, &l.At, &l.PasswordAt); err != nil {
			return nil, err
		}
		list = append(list, l)
	}
	return list, rows.Err()
}

func firstLink(list []ManagedLink, err error) (*ManagedLink, error) {
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

// ListManagedLinks returns a database's links, by app and environment.
func (db *DB) ListManagedLinks(databaseID int64) ([]ManagedLink, error) {
	return queryLinks(db, `WHERE l.database_id = ?`, databaseID)
}

// ListAllManagedLinks returns every database's links.
func (db *DB) ListAllManagedLinks() ([]ManagedLink, error) { return queryLinks(db, "") }

// ListEnvironmentManagedLinks returns the links of an environment.
func (db *DB) ListEnvironmentManagedLinks(app, env string) ([]ManagedLink, error) {
	return queryLinks(db, `WHERE l.app = ? AND l.environment = ?`, app, env)
}

// GetManagedLink returns the link of an environment to a database, or nil.
func (db *DB) GetManagedLink(databaseID int64, app, env string) (*ManagedLink, error) {
	return firstLink(queryLinks(db, `WHERE l.database_id = ? AND l.app = ? AND l.environment = ?`, databaseID, app, env))
}

// ManagedLinksToClean returns the links whose roles still have to go.
func (db *DB) ManagedLinksToClean() ([]ManagedLink, error) {
	return queryLinks(db, `WHERE l.state = ?`, LinkUnlinking)
}

func upsertLink(tx *sql.Tx, l *ManagedLink) error {
	l.At = time.Now().UTC()
	_, err := tx.Exec(`INSERT INTO managed_database_links
		(database_id, app, environment, preview, dbname, secret_key, replicas_key, state, active, revoked, decided_by, decided_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)
		ON CONFLICT (database_id, app, environment) DO UPDATE SET preview = excluded.preview, dbname = excluded.dbname,
			secret_key = excluded.secret_key, replicas_key = excluded.replicas_key, state = excluded.state, revoked = 0, drop_data = 0,
			decided_by = excluded.decided_by, decided_at = excluded.decided_at`,
		l.DatabaseID, l.App, l.Environment, l.Preview, l.DBName, l.SecretKey, l.ReplicasKey, l.State, l.Active, l.By, l.At)
	return err
}

// RequestManagedLink records that an environment wants a database, for
// someone who may manage it to decide. It changes nothing for one that is
// linked or was refused.
func (db *DB) RequestManagedLink(l *ManagedLink) (*ManagedLink, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	was, err := firstLink(queryLinks(tx, `WHERE l.database_id = ? AND l.app = ? AND l.environment = ?`, l.DatabaseID, l.App, l.Environment))
	if err != nil {
		return nil, err
	}
	if was != nil && (was.Revoked || was.State != LinkPending && was.State != LinkUnlinked) {
		return was, nil
	}
	if was != nil && was.State == LinkUnlinked {
		// Its data has a name already
		l.DBName = was.DBName
	}
	l.State = LinkPending
	if err := upsertLink(tx, l); err != nil {
		return nil, err
	}
	return l, tx.Commit()
}

// ApproveManagedPreviews lets every preview of an app have a link.
func (db *DB) ApproveManagedPreviews(databaseID int64, app, key, replicasKey, by string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := upsertLink(tx, &ManagedLink{DatabaseID: databaseID, App: app, Environment: manifest.PreviewEnvironment,
		SecretKey: key, ReplicasKey: replicasKey, State: LinkApproved, By: by}); err != nil {
		return err
	}
	return tx.Commit()
}

// RefuseManagedLink refuses a request, or takes back an approval for
// previews. Nothing was made for either.
func (db *DB) RefuseManagedLink(id int64, by string) error {
	_, err := db.Exec(`UPDATE managed_database_links SET state = ?, revoked = 1, decided_by = ?, decided_at = ?
		WHERE id = ? AND state IN (?, ?)`, LinkUnlinked, by, time.Now().UTC(), id, LinkPending, LinkApproved)
	return err
}

// BeginManagedLink starts the operation that links an environment. The
// link's dbname may be empty for the one it had, or fallback. Naming one
// takes over what another app left there.
func (db *DB) BeginManagedLink(l *ManagedLink, fallback, by string) (*ManagedOperation, error) {
	params := OperationParams{App: l.App, Environment: l.Environment}
	return db.beginOperation(l.DatabaseID, OperationLink, ManagedRunning, []string{ManagedRunning}, &params, by, func(tx *sql.Tx) error {
		all, err := queryLinks(tx, `WHERE l.database_id = ?`, l.DatabaseID)
		if err != nil {
			return err
		}
		named := l.DBName != ""
		for _, o := range all {
			if o.App != l.App || o.Environment != l.Environment {
				continue
			}
			switch {
			case o.State == LinkUnlinking:
				return ErrDatabaseBusy
			case o.State == LinkLinked:
				return linkErrorf("%s is linked to %s already", l.Consumer(), o.Database)
			case o.State == LinkUnlinked && o.DBName != "":
				if named && o.DBName != l.DBName {
					return linkErrorf("%s's data in %s is in the database %s: link it with that one, or delete its data first", l.Consumer(), o.Database, o.DBName)
				}
				l.DBName = o.DBName
			case !named && o.DBName != "":
				l.DBName, named = o.DBName, true
			}
		}
		if l.DBName == "" {
			l.DBName = fallback
		}
		for _, o := range all {
			if o.DBName != l.DBName || o.App == l.App && o.Environment == l.Environment || o.State == LinkPending {
				continue
			}
			if o.State != LinkUnlinked {
				return linkErrorf("the database %s in %s is %s's: choose another name for this one", o.DBName, o.Database, o.Consumer())
			}
			if !named {
				return linkErrorf("the database %s in %s still has the data of %s: give its name to take it over, or another one", o.DBName, o.Database, o.Consumer())
			}
			if _, err := tx.Exec(`DELETE FROM managed_database_links WHERE id = ?`, o.ID); err != nil {
				return err
			}
		}
		for _, key := range l.secrets() {
			if err := freeSecret(tx, l.App, l.Environment, key); err != nil {
				return err
			}
		}
		l.State, l.By = LinkLinking, by
		return upsertLink(tx, l)
	})
}

// freeSecret refuses a name that has a value: it could be the only copy.
func freeSecret(tx *sql.Tx, app, env, key string) error {
	var there bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM secrets WHERE app = ? AND environment = ? AND key = ?)`, app, env, key).Scan(&there); err != nil {
		return err
	}
	if there {
		return linkErrorf("%s/%s has a secret %s already: delete it first, or choose another name for the connection string", app, env, key)
	}
	return nil
}

// secrets are the names of those a link keeps.
func (l *ManagedLink) secrets() []string {
	if l.ReplicasKey == "" {
		return []string{l.SecretKey}
	}
	return []string{l.SecretKey, l.ReplicasKey}
}

// LinkConnection are a link's connection strings, encrypted. The replicas'
// is nil when it has none.
type LinkConnection struct{ Primary, Replicas []byte }

func (c LinkConnection) of(l *ManagedLink, key string) []byte {
	if key == l.ReplicasKey {
		return c.Replicas
	}
	return c.Primary
}

// FinishManagedLink opens a link, with its connection strings.
func (db *DB) FinishManagedLink(l *ManagedLink, active string, connection LinkConnection) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE managed_database_links SET state = ?, active = ?, retiring = 0, password_at = ? WHERE id = ? AND state = ?`,
		LinkLinked, active, time.Now().UTC(), l.ID, LinkLinking)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%s was destroyed or unlinked meanwhile", l.Consumer())
	}
	for _, key := range l.secrets() {
		if err := addSecret(tx, l, key, connection.of(l, key)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func addSecret(tx *sql.Tx, l *ManagedLink, key string, value []byte) error {
	if err := freeSecret(tx, l.App, l.Environment, key); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO secrets (app, environment, key, value, managed_by) VALUES (?, ?, ?, ?, ?)`, l.App, l.Environment, key, value, l.ID)
	return err
}

// SetManagedLinkReplicas gives a link a second secret, called key, for the
// replicas' name, or renames it. An empty key takes it away.
func (db *DB) SetManagedLinkReplicas(l *ManagedLink, key string, connection []byte) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if l.ReplicasKey != "" {
		if _, err := tx.Exec(`DELETE FROM secrets WHERE managed_by = ? AND key = ?`, l.ID, l.ReplicasKey); err != nil {
			return err
		}
	}
	if key != "" {
		if err := addSecret(tx, l, key, connection); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE managed_database_links SET replicas_key = ? WHERE id = ? AND state = ?`, key, l.ID, LinkLinked); err != nil {
		return err
	}
	return tx.Commit()
}

// FailManagedLink leaves a link that couldn't be made as unlinked: what was
// made of it in the server is used again the next time.
func (db *DB) FailManagedLink(id int64) error {
	_, err := db.Exec(`UPDATE managed_database_links SET state = ? WHERE id = ? AND state = ?`, LinkUnlinked, id, LinkLinking)
	return err
}

// ForgetManagedLinkName leaves a link that is being made without a database:
// the name it asked for is someone else's in the server.
func (db *DB) ForgetManagedLinkName(id int64) error {
	_, err := db.Exec(`UPDATE managed_database_links SET dbname = '' WHERE id = ? AND state = ?`, id, LinkLinking)
	return err
}

// RenameManagedLinkSecret gives a link's connection string another name.
func (db *DB) RenameManagedLinkSecret(l *ManagedLink, key string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := freeSecret(tx, l.App, l.Environment, key); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE secrets SET key = ?, updated_at = CURRENT_TIMESTAMP WHERE managed_by = ? AND key = ?`, key, l.ID, l.SecretKey); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE managed_database_links SET secret_key = ? WHERE id = ?`, key, l.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// BeginManagedRotation starts giving a link a new password.
func (db *DB) BeginManagedRotation(l *ManagedLink, by string) (*ManagedOperation, error) {
	params := OperationParams{App: l.App, Environment: l.Environment}
	return db.beginOperation(l.DatabaseID, OperationRotate, ManagedRunning, []string{ManagedRunning}, &params, by, func(tx *sql.Tx) error {
		var state string
		if err := tx.QueryRow(`SELECT state FROM managed_database_links WHERE id = ?`, l.ID).Scan(&state); err != nil {
			return err
		}
		if state != LinkLinked {
			return linkErrorf("%s isn't linked to %s (%s)", l.Consumer(), l.Database, state)
		}
		return nil
	})
}

// SwitchManagedLink makes active the role in the link's secret. The other
// one works until RetiredManagedLink.
func (db *DB) SwitchManagedLink(l *ManagedLink, active string, connection LinkConnection) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE managed_database_links SET active = ?, retiring = 1, password_at = ? WHERE id = ? AND state = ?`, active, time.Now().UTC(), l.ID, LinkLinked)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%s was destroyed or unlinked meanwhile", l.Consumer())
	}
	for _, key := range l.secrets() {
		if _, err := tx.Exec(`UPDATE secrets SET value = ?, updated_at = CURRENT_TIMESTAMP WHERE managed_by = ? AND key = ?`, connection.of(l, key), l.ID, key); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RetiredManagedLink records that a link's old password works no more.
func (db *DB) RetiredManagedLink(id int64) error {
	_, err := db.Exec(`UPDATE managed_database_links SET retiring = 0 WHERE id = ?`, id)
	return err
}

// closeLinks takes the secret and the way in from the links where matches,
// and leaves the rest to an unlink operation.
func closeLinks(tx *sql.Tx, set, where string, args ...any) error {
	if _, err := tx.Exec(`DELETE FROM secrets WHERE managed_by IN (SELECT id FROM managed_database_links WHERE `+where+`)`, args...); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE managed_database_links SET state = '`+LinkUnlinking+`'`+set+` WHERE `+where, args...)
	return err
}

// BeginManagedUnlink closes a link and starts the operation that takes its
// roles away, and with dropData its data. For an app's preview environment
// it is every preview's.
func (db *DB) BeginManagedUnlink(l *ManagedLink, dropData bool, by string) (*ManagedOperation, error) {
	params := OperationParams{App: l.App, Environment: l.Environment, DeleteData: dropData}
	return db.beginOperation(l.DatabaseID, OperationUnlink, ManagedRunning, []string{ManagedRunning}, &params, by, func(tx *sql.Tx) error {
		where := `database_id = ? AND app = ? AND (environment = ? OR ? AND preview) AND dbname != '' AND state NOT IN ('` + LinkPending + `')`
		previews := l.Environment == manifest.PreviewEnvironment
		args := []any{l.DatabaseID, l.App, l.Environment, previews}
		if _, err := tx.Exec(`UPDATE managed_database_links SET revoked = 1, decided_by = ?, decided_at = ?
			WHERE database_id = ? AND app = ? AND (environment = ? OR ? AND preview)`,
			append([]any{by, time.Now().UTC()}, args...)...); err != nil {
			return err
		}
		if previews {
			if _, err := tx.Exec(`UPDATE managed_database_links SET state = ? WHERE id = ?`, LinkUnlinked, l.ID); err != nil {
				return err
			}
		}
		return closeLinks(tx, fmt.Sprintf(`, drop_data = drop_data OR %t`, dropData), where, args...)
	})
}

// BeginManagedCleanup starts the operation for links that closed by
// themselves: their environment was destroyed.
func (db *DB) BeginManagedCleanup(databaseID int64, by string) (*ManagedOperation, error) {
	return db.beginOperation(databaseID, OperationUnlink, ManagedRunning, []string{ManagedRunning}, &OperationParams{}, by, nil)
}

// UnlinkedManagedLink records that a link's roles are gone, and forgets one
// whose data is gone too.
func (db *DB) UnlinkedManagedLink(l *ManagedLink) error {
	if l.DropData {
		// A refusal stays, without a database
		if _, err := db.Exec(`UPDATE managed_database_links SET state = ?, dbname = '', drop_data = 0, retiring = 0, active = ''
			WHERE id = ? AND revoked AND NOT preview`, LinkUnlinked, l.ID); err != nil {
			return err
		}
		_, err := db.Exec(`DELETE FROM managed_database_links WHERE id = ? AND state = ?`, l.ID, LinkUnlinking)
		return err
	}
	_, err := db.Exec(`UPDATE managed_database_links SET state = ?, retiring = 0, active = '' WHERE id = ? AND state = ?`,
		LinkUnlinked, l.ID, LinkUnlinking)
	return err
}

// releaseManagedLinks closes the links of an environment that is being
// deleted. A preview's data goes with it, anyone else's stays. Refusals
// stay too, and approvals until the app is gone.
func releaseManagedLinks(tx *sql.Tx, app, env string) error {
	if err := closeLinks(tx, `, drop_data = preview`, `app = ? AND environment = ? AND state IN ('`+LinkLinking+`', '`+LinkLinked+`')`, app, env); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM managed_database_links WHERE app = ? AND (environment = ? AND state = ?
		OR NOT revoked AND state IN (?, ?) AND NOT EXISTS (SELECT 1 FROM apps WHERE name = ?))`,
		app, env, LinkPending, LinkPending, LinkApproved, app)
	return err
}

// ManagedLinkSecrets returns the encrypted connection strings of an
// environment's links, by secret name.
func (db *DB) ManagedLinkSecrets(app, env string) (map[string][]byte, error) {
	rows, err := db.Query(`SELECT key, value FROM secrets WHERE app = ? AND environment = ? AND managed_by IS NOT NULL`, app, env)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := map[string][]byte{}
	for rows.Next() {
		var key string
		var value []byte
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		values[key] = value
	}
	return values, rows.Err()
}

// ManagedAccess is a port of a database that an environment may open.
type ManagedAccess struct {
	Database, App, Environment string
	// Which of its names: EndpointPrimary or EndpointReplicas
	Kind    string
	Address string
	Port    int
}

// ListManagedAccess returns who may open which database's address now.
func (db *DB) ListManagedAccess() ([]ManagedAccess, error) {
	return db.queryManagedAccess(``)
}

// EnvironmentManagedAccess returns what one environment may open.
func (db *DB) EnvironmentManagedAccess(app, env string) ([]ManagedAccess, error) {
	return db.queryManagedAccess(`AND l.app = ? AND l.environment = ?`, app, env)
}

func (db *DB) queryManagedAccess(and string, args ...any) ([]ManagedAccess, error) {
	rows, err := db.Query(`SELECT d.name, l.app, l.environment, e.kind, e.address, e.port FROM managed_database_links l
		JOIN managed_databases d ON d.id = l.database_id
		JOIN managed_database_endpoints e ON e.database_id = l.database_id
		WHERE l.state = ? `+and+` ORDER BY d.name, l.app, l.environment, e.kind`, append([]any{LinkLinked}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []ManagedAccess{}
	for rows.Next() {
		var a ManagedAccess
		if err := rows.Scan(&a.Database, &a.App, &a.Environment, &a.Kind, &a.Address, &a.Port); err != nil {
			return nil, err
		}
		list = append(list, a)
	}
	return list, rows.Err()
}

// GetManagedEndpoint returns a database's address, or nil if it has none.
func (db *DB) GetManagedEndpoint(databaseID int64, kind string) (*ManagedEndpoint, error) {
	e := &ManagedEndpoint{Kind: kind}
	err := db.QueryRow(`SELECT address, port, gateway_port FROM managed_database_endpoints WHERE database_id = ? AND kind = ?`,
		databaseID, kind).Scan(&e.Address, &e.Port, &e.GatewayPort)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return e, err
}

// EnsureManagedEndpoint gives a database its address and a port on the
// gateway, once.
func (db *DB) EnsureManagedEndpoint(databaseID int64, kind string, port int) (*ManagedEndpoint, error) {
	if e, err := db.GetManagedEndpoint(databaseID, kind); err != nil || e != nil {
		return e, err
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	addr, err := nextPrivateAddress(tx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(`SELECT gateway_port FROM private_service_ports UNION SELECT gateway_port FROM managed_database_endpoints
		UNION SELECT listen_port FROM lb_routes WHERE listen_port IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	taken := map[int]bool{}
	for rows.Next() {
		var p int
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		taken[p] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	gatewayPort, err := wgnet.ServicePort(taken)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO managed_database_endpoints (database_id, kind, address, port, gateway_port) VALUES (?, ?, ?, ?, ?)`,
		databaseID, kind, addr.String(), port, gatewayPort); err != nil {
		return nil, err
	}
	if err := recordAddress(tx, addr, time.Now().UTC()); err != nil {
		return nil, err
	}
	return &ManagedEndpoint{kind, addr.String(), port, gatewayPort}, tx.Commit()
}

// EnsureManagedNodePort gives an instance the port it's published on at
// address, its node's, from lo to hi. It keeps the one it has, and avoids
// those of apps' routes and other databases there.
func (db *DB) EnsureManagedNodePort(in *ManagedInstance, address string, lo, hi int) error {
	if in.NodePort != 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	taken := map[int]bool{}
	routes, err := listLBRoutes(tx)
	if err != nil {
		return err
	}
	for _, r := range routes {
		for _, b := range r.Backends {
			if host, port, err := net.SplitHostPort(b.Address); err == nil && host == address {
				n, _ := strconv.Atoi(port)
				taken[n] = true
			}
		}
	}
	rows, err := tx.Query(`SELECT node_port FROM managed_database_instances WHERE server = ?`, in.Server)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return err
		}
		taken[n] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for p := lo; p <= hi; p++ {
		if taken[p] {
			continue
		}
		if _, err := tx.Exec(`UPDATE managed_database_instances SET node_port = ? WHERE id = ?`, p, in.ID); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		in.NodePort = p
		return nil
	}
	return fmt.Errorf("node %s has no free port left in %d-%d (DOCKTRINE_ROUTE_NODE_PORTS)", in.Server, lo, hi)
}

// SetManagedRoutes makes routes a database's only ones, and says whether
// that changed anything.
func (db *DB) SetManagedRoutes(databaseID int64, routes []lb.Route) (bool, error) {
	previous, err := db.replaceLBRoutes(func(r lb.Route) bool {
		return r.ManagedDatabaseID != nil && *r.ManagedDatabaseID == databaseID
	}, routes, nil)
	return err == nil && !sameRoutes(previous, slices.Clone(routes)), err
}

// DropManagedEndpoints takes a database's names and routes away, as when it
// couldn't be created.
func (db *DB) DropManagedEndpoints(databaseID int64) error {
	for _, q := range []string{`DELETE FROM lb_routes WHERE managed_database_id = ?`,
		`DELETE FROM managed_database_endpoints WHERE database_id = ?`} {
		if _, err := db.Exec(q, databaseID); err != nil {
			return err
		}
	}
	return nil
}
