package database

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/access"
)

// Kinds of alerts about who can do what, and about Docktrine's own upkeep.
// The first four are events, recorded with the change itself; the others
// are opened and resolved by the API's watch (handlers/watch.go).
const (
	// Someone can do everything now, or give themselves that; the subject is
	// the username
	AlertNewAdmin = "new-admin"
	// Access given in any other way; the subject is the username, "team
	// <name>" or "role <name>"
	AlertNewGrant = "new-grant"
	// An API key was made, renewed or allowed from more addresses; the
	// subject is its name
	AlertNewKey = "new-key"
	// One of someone's second factors was removed or reset (the subject is
	// the username), or not everyone needs one any more ("everyone")
	AlertFactorRemoved = "second-factor-removed"
	// An API key expires soon, or has; the subject is its name
	AlertKeyExpiry = "key-expiry"
	// An API key without an owner, once there are users; the subject is its
	// name
	AlertKeyNoOwner = "key-no-owner"
	// Wrong passwords and codes from one address, or for one user from many; the
	// subject is the address or "user <name>"
	AlertSignIn = "sign-in-failures"
	// An environment's newest backup failed; the subject is "<app>/<env>"
	// or didn't get to one of the places it should be in
	AlertBackupFailed = "backup-failed"
	// An environment's daily backup wasn't taken; the subject is "<app>/<env>"
	AlertBackupLate = "backup-late"
	// A node's Docker doesn't answer; the subject is the node's name
	AlertNodeUnreachable = "node-unreachable"
	// A serious finding of a node's checks (internal/nodechecks), or of the
	// gateway's; the subject is "<node> <check>"
	AlertNodeSecurity = "node-security"
	// A running container has more than its deployment gave it; the subject
	// is "<node> <app>/<env>"
	AlertContainerLooser = "container-looser"
	// The audit log doesn't match its hashes
	AlertAuditChain = "audit-chain"
	// A managed database's last snapshot failed, or none was taken when it
	// was due; the subject is the database's name
	AlertDatabaseSnapshot = "database-snapshot"
	// A managed database's log isn't archived: it waits, or was paused as
	// the disk is nearly full. The subject is the database's name
	AlertDatabaseArchive = "database-archive"
	// A managed database's replica stopped, is behind, or can't go on. The
	// subject is the database's name
	AlertDatabaseReplica = "database-replica"
	// A managed database that should run doesn't answer. The subject of this
	// and the next two is the database's name
	AlertDatabaseDown = "database-down"
	// The disk a managed database is on is full within days, as it grows
	AlertDatabaseDisk = "database-disk"
	// Most of the connections a managed database can have are taken
	AlertDatabaseConnections = "database-connections"
	// The primary that a managed database had before a promotion hasn't been
	// seen stopped. The subject is the database's name
	AlertDatabaseFence = "database-fence"
	// Docktrine is about to be updated, or was: an event. The subject is
	// "Docktrine"
	AlertDocktrineUpdate = "docktrine-update"
)

// SourceAlertKinds are the kinds above.
var SourceAlertKinds = []string{AlertNewAdmin, AlertNewGrant, AlertNewKey, AlertFactorRemoved, AlertKeyExpiry, AlertKeyNoOwner, AlertSignIn, AlertBackupFailed, AlertBackupLate, AlertNodeUnreachable, AlertNodeSecurity, AlertContainerLooser, AlertAuditChain,
	AlertDatabaseSnapshot, AlertDatabaseArchive, AlertDatabaseReplica, AlertDatabaseFence,
	AlertDatabaseDown, AlertDatabaseDisk, AlertDatabaseConnections, AlertDocktrineUpdate}

// gain is access that a change gives: to whom, and in a sentence.
type gain struct{ subject, message string }

// managers returns who can give access everywhere, which is as good as
// being an admin, and whether each is one, by username. Suspended users
// count: suspending and reinstating doesn't make a new admin.
func managers(tx *sql.Tx) (map[string]bool, error) {
	all, err := accessFor(tx, nil)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(`SELECT id, username FROM users`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		if all[id].CanGlobally(access.UsersManage) {
			out[name] = all[id].Admin()
		}
	}
	return out, rows.Err()
}

// announceAccess runs a change to who can do what, and records an event for
// each new admin, whichever way they became one, and for each other gain
// that change returns.
func announceAccess(tx *sql.Tx, by string, change func() ([]gain, error)) error {
	before, err := managers(tx)
	if err != nil {
		return err
	}
	gains, err := change()
	if err != nil {
		return err
	}
	after, err := managers(tx)
	if err != nil {
		return err
	}
	if by = strings.TrimSpace(by); by == "" {
		by = "unknown"
	}
	added := []string{}
	for name, admin := range after {
		// Someone who managed access and is now a full admin counts too
		if was, managed := before[name]; !managed || admin && !was {
			added = append(added, name)
		}
	}
	slices.Sort(added)
	for _, name := range added {
		msg := name + " is an admin now, and can do everything"
		if !after[name] {
			msg = name + " can manage everyone's access now, their own included"
		}
		for _, g := range gains {
			if g.subject == name {
				msg += ": " + g.message
			}
		}
		if err := recordEvent(tx, AlertNewAdmin, name, AlertWarning, msg+". Changed by "+by); err != nil {
			return err
		}
	}
	for _, g := range gains {
		if slices.Contains(added, g.subject) {
			continue
		}
		if err := recordEvent(tx, AlertNewGrant, g.subject, AlertInfo, g.subject+" "+g.message+". Changed by "+by); err != nil {
			return err
		}
	}
	return nil
}

func scopeText(scope string) string {
	if scope == "*" {
		return "everywhere"
	}
	return "on " + scope
}

// grantGain describes grants, just made, to a user or a team.
func grantGain(tx *sql.Tx, userID, teamID *int64, grants []NewGrant) (gain, error) {
	var g gain
	var err error
	if userID != nil {
		err = tx.QueryRow(`SELECT username FROM users WHERE id = ?`, *userID).Scan(&g.subject)
	} else {
		err = tx.QueryRow(`SELECT 'team ' || name FROM teams WHERE id = ?`, *teamID).Scan(&g.subject)
	}
	parts := []string{}
	for _, n := range grants {
		scope := strings.TrimSpace(n.Scope)
		if s, err := access.ParseScope(n.Scope); err == nil {
			scope = s.String()
		}
		parts = append(parts, strings.ToLower(strings.TrimSpace(n.Role))+" "+scopeText(scope))
	}
	g.message = "was given " + strings.Join(parts, ", ")
	return g, err
}

// teamGain describes what joining a team gives; false when it has no
// grants.
func teamGain(tx *sql.Tx, teamID, userID int64) (gain, bool, error) {
	var g gain
	var team string
	if err := tx.QueryRow(`SELECT u.username, t.name FROM users u, teams t WHERE u.id = ? AND t.id = ?`,
		userID, teamID).Scan(&g.subject, &team); err != nil {
		return g, false, err
	}
	rows, err := tx.Query(`SELECT r.name, g.scope FROM grants g JOIN roles r ON r.id = g.role_id WHERE g.team_id = ? ORDER BY g.id`, teamID)
	if err != nil {
		return g, false, err
	}
	defer rows.Close()
	parts := []string{}
	for rows.Next() {
		var role, scope string
		if err := rows.Scan(&role, &scope); err != nil {
			return g, false, err
		}
		parts = append(parts, role+" "+scopeText(scope))
	}
	g.message = "joined team " + team + ", which has " + strings.Join(parts, ", ")
	return g, len(parts) > 0, rows.Err()
}

// roleGain describes permissions added to a role that someone has.
func roleGain(tx *sql.Tx, id int64, name string, before, after []access.Permission) (gain, bool, error) {
	added := []string{}
	for _, p := range after {
		if !slices.Contains(before, p) {
			added = append(added, string(p))
		}
	}
	var grants int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM grants WHERE role_id = ?`, id).Scan(&grants); err != nil {
		return gain{}, false, err
	}
	return gain{"role " + name, fmt.Sprintf("(granted %d time(s)) now also allows %s", grants, strings.Join(added, ", "))},
		grants > 0 && len(added) > 0, nil
}

// announceKey records the event of a new API key. One that can do
// everything, or give itself that, is a warning.
func announceKey(tx *sql.Tx, name string, userID *int64) error {
	return announceKeyMade(tx, name, userID, false)
}

// announceServerKey is announceKey for one made on the server's command
// line, which its owner may know nothing about.
func announceServerKey(tx *sql.Tx, name string, userID *int64) error {
	return announceKeyMade(tx, name, userID, true)
}

func announceKeyMade(tx *sql.Tx, name string, userID *int64, onServer bool) error {
	if userID == nil {
		return recordEvent(tx, AlertNewKey, name, AlertWarning, "An API key was made that has no owner, so it can do everything")
	}
	var owner string
	if err := tx.QueryRow(`SELECT username FROM users WHERE id = ?`, *userID).Scan(&owner); err != nil {
		return err
	}
	all, err := accessFor(tx, []int64{*userID})
	if err != nil {
		return err
	}
	msg, severity := owner+" made an API key, which can do what they can", AlertInfo
	if all[*userID].CanGlobally(access.UsersManage) {
		severity = AlertWarning
		msg += ": manage everyone's access"
		if all[*userID].Admin() {
			msg = owner + ", an admin, made an API key, which can do everything"
		}
	}
	if onServer {
		msg = strings.Replace(msg, " made an API key,", " was given an API key, made on the server's command line,", 1)
	}
	return recordEvent(tx, AlertNewKey, name, severity, msg)
}

// announceLoosened records that a key works for longer or from more
// addresses than before, which is as good as a new one.
func announceLoosened(tx *sql.Tx, k *APIKey, how []string, by string) error {
	severity, whose := AlertWarning, "The API key, which has no owner and can do everything,"
	if k.UserID != nil {
		all, err := accessFor(tx, []int64{*k.UserID})
		if err != nil {
			return err
		}
		whose = k.Owner + "'s API key"
		if !all[*k.UserID].CanGlobally(access.UsersManage) {
			severity = AlertInfo
		}
	}
	return recordEvent(tx, AlertNewKey, k.Name, severity, whose+" "+strings.Join(how, " and ")+". Changed by "+by)
}

// FailedSignIn is wrong passwords and codes, also those given to confirm a
// sensitive action, and sign-ins refused after too many, from one address for
// one username.
type FailedSignIn struct {
	IP, Username string
	Count        int
	// The username is someone's
	Exists bool
}

// FailedSignIns returns the failed sign-ins since a time.
func (db *DB) FailedSignIns(since time.Time) ([]FailedSignIn, error) {
	rows, err := db.Query(`SELECT ip, actor, COUNT(*), EXISTS (SELECT 1 FROM users WHERE username = actor) FROM audit_events
		WHERE at >= ? AND action IN ('auth.login_failed', 'auth.login_blocked', 'auth.confirm_failed') GROUP BY ip, actor`, since.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FailedSignIn{}
	for rows.Next() {
		var f FailedSignIn
		if err := rows.Scan(&f.IP, &f.Username, &f.Count, &f.Exists); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// FailedBackup is an environment whose newest finished backup failed.
type FailedBackup struct {
	ID               int64
	App, Environment string
	Message          string
	// Its last good backup, if there's one
	LastGood *time.Time
}

// FailedBackups returns the environments whose newest finished backup
// failed. Those that were destroyed don't count.
func (db *DB) FailedBackups() ([]FailedBackup, error) {
	rows, err := db.Query(`SELECT b.id, b.app, b.environment, COALESCE(b.message, '') FROM backups b
		JOIN apps a ON a.name = b.app JOIN environments e ON e.app_id = a.id AND e.name = b.environment
		WHERE b.status = ? AND NOT EXISTS (SELECT 1 FROM backups n
			WHERE n.app = b.app AND n.environment = b.environment AND n.id > b.id AND n.status != ?)
		ORDER BY b.app, b.environment`, BackupFailed, BackupRunning)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FailedBackup{}
	for rows.Next() {
		var f FailedBackup
		if err := rows.Scan(&f.ID, &f.App, &f.Environment, &f.Message); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		var at time.Time
		err := db.QueryRow(`SELECT created_at FROM backups WHERE app = ? AND environment = ? AND status IN (?, ?) ORDER BY id DESC LIMIT 1`,
			out[i].App, out[i].Environment, BackupSucceeded, BackupElsewhere).Scan(&at)
		if err == nil {
			out[i].LastGood = &at
		} else if err != sql.ErrNoRows {
			return nil, err
		}
	}
	return out, nil
}
