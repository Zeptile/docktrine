package database

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/access"
)

var (
	ErrRoleNameTaken  = errors.New("a role with this name already exists")
	ErrInvalidName    = errors.New("names use lowercase letters, digits, dots, dashes and underscores, up to 32 characters")
	ErrBuiltinRole    = errors.New("built-in roles can't be changed or removed")
	ErrRoleInUse      = errors.New("this role is still granted; remove its grants first")
	ErrUnknownRole    = errors.New("no role has this name")
	ErrNoPermissions  = errors.New("a role needs at least one permission")
	ErrTeamNameTaken  = errors.New("a team with this name already exists")
	ErrGrantExists    = errors.New("this role is already granted on this scope")
	ErrUnknownTeam    = errors.New("no team has this ID")
	ErrUnknownUser    = errors.New("no user has this ID")
	ErrUnknownPerm    = errors.New("unknown permission")
	ErrNoSuchGrant    = errors.New("grant not found")
	ErrGrantNoSubject = errors.New("a grant goes to exactly one user or team")
)

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

type Role struct {
	ID          int64               `json:"id"`
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Builtin     bool                `json:"builtin"`
	Permissions []access.Permission `json:"permissions"`
	// Permissions a custom role doesn't have that didn't exist when it was
	// last saved. Built-in roles get new ones by themselves
	NewPermissions []access.Permission `json:"new_permissions,omitempty"`
	// How many users and teams hold it, on any scope
	Grants    int       `json:"grants"`
	CreatedAt time.Time `json:"created_at"`
}

type Team struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Members     []int64   `json:"members"`
	CreatedAt   time.Time `json:"created_at"`
}

// GrantRecord is a stored grant.
type GrantRecord struct {
	ID        int64        `json:"id"`
	UserID    *int64       `json:"user_id,omitempty"`
	TeamID    *int64       `json:"team_id,omitempty"`
	RoleID    int64        `json:"role_id"`
	Role      string       `json:"role"`
	Scope     access.Scope `json:"scope"`
	CreatedAt time.Time    `json:"created_at"`
	CreatedBy string       `json:"created_by"`
}

const accessTables = `CREATE TABLE IF NOT EXISTS roles (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT UNIQUE NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	builtin BOOLEAN NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS role_permissions (
	role_id INTEGER NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
	permission TEXT NOT NULL,
	PRIMARY KEY (role_id, permission)
);
CREATE TABLE IF NOT EXISTS teams (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT UNIQUE NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS team_members (
	team_id INTEGER NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	added_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (team_id, user_id)
);
CREATE TABLE IF NOT EXISTS grants (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER REFERENCES users(id) ON DELETE CASCADE,
	team_id INTEGER REFERENCES teams(id) ON DELETE CASCADE,
	role_id INTEGER NOT NULL REFERENCES roles(id),
	scope TEXT NOT NULL,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	created_by TEXT NOT NULL DEFAULT '',
	CHECK ((user_id IS NULL) != (team_id IS NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS grants_unique
	ON grants (COALESCE(user_id, 0), COALESCE(team_id, 0), role_id, scope);
CREATE INDEX IF NOT EXISTS team_members_user ON team_members (user_id);
CREATE TABLE IF NOT EXISTS schema_flags (name TEXT PRIMARY KEY)`

// setupAccess seeds the built-in roles and, once, turns each user's old
// single role into a grant of that role everywhere.
func (db *DB) setupAccess() error {
	for _, b := range access.Builtins {
		// Not an upsert: that would use up an ID on every start
		if _, err := db.Exec(`INSERT OR IGNORE INTO roles (name, description, builtin) VALUES (?, ?, 1)`,
			b.Name, b.Description); err != nil {
			return err
		}
		if _, err := db.Exec(`UPDATE roles SET description = ?, builtin = 1 WHERE name = ?`, b.Description, b.Name); err != nil {
			return err
		}
	}

	if err := db.fillKnownPermissions(); err != nil {
		return err
	}

	var done int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_flags WHERE name = 'roles_to_grants'`).Scan(&done); err != nil {
		return err
	}
	if done > 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`
		INSERT OR IGNORE INTO grants (user_id, role_id, scope, created_by)
		SELECT u.id, r.id, '*', 'upgrade' FROM users u JOIN roles r ON r.name = u.role AND r.builtin = 1`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO schema_flags (name) VALUES ('roles_to_grants')`); err != nil {
		return err
	}
	return tx.Commit()
}

// releasedAfterRoles is when the permissions added since custom roles began
// were first in a release. It's only for roles saved before roles recorded
// what they knew (known_permissions): a newer permission needs no line here.
var releasedAfterRoles = []struct {
	at          string
	permissions []access.Permission
}{
	{"2026-12-10T03:49:30Z", []access.Permission{access.RegistryPull, access.RegistryPush, access.RegistryDelete, access.ImportRun, access.DashboardView}}, // v0.2.0
	{"2026-12-10T15:19:29Z", []access.Permission{access.AppsDeployHost, access.DocktrineUpdate}},                                                           // v0.2.1
	{"2026-12-16T19:58:46Z", []access.Permission{access.RoutesManage, access.NetworkView, access.NetworkManage, access.NetworkRoute}},                      // v0.3.0
	{"9999-01-01T00:00:00Z", []access.Permission{access.RoutesView}},                                                                                       // with known_permissions itself
}

// knownPermissions is every permission there is now, as stored with a role.
func knownPermissions(except ...access.Permission) string {
	ids := []string{}
	for _, p := range access.Catalog {
		if !slices.Contains(except, p.ID) {
			ids = append(ids, string(p.ID))
		}
	}
	return strings.Join(ids, " ")
}

// fillKnownPermissions works out what custom roles saved by an older release
// knew, from when they were last saved: their last change in the audit log,
// or else their creation. A permission released after that is new to them.
func (db *DB) fillKnownPermissions() error {
	rows, err := db.Query(`
		SELECT r.id, r.created_at, (
			SELECT a.at FROM audit_events a
			WHERE a.action IN ('role.create', 'role.update') AND a.outcome = 'ok' AND a.target = 'role:' || r.name
			ORDER BY a.id DESC LIMIT 1)
		FROM roles r WHERE r.builtin = 0 AND r.known_permissions = ''`)
	if err != nil {
		return err
	}
	known := map[int64]string{}
	for rows.Next() {
		var id int64
		var saved time.Time
		var changed sql.NullTime
		if err := rows.Scan(&id, &saved, &changed); err != nil {
			rows.Close()
			return err
		}
		if changed.Valid && changed.Time.After(saved) {
			saved = changed.Time
		}
		unknown := []access.Permission{}
		for _, release := range releasedAfterRoles {
			if at, err := time.Parse(time.RFC3339, release.at); err == nil && saved.Before(at) {
				unknown = append(unknown, release.permissions...)
			}
		}
		known[id] = knownPermissions(unknown...)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for id, k := range known {
		if _, err := db.Exec(`UPDATE roles SET known_permissions = ? WHERE id = ?`, k, id); err != nil {
			return err
		}
	}
	return nil
}

// newPermissions are those that aren't known and that the role doesn't have.
func newPermissions(known string, has []access.Permission) []access.Permission {
	if known == "" {
		return nil
	}
	ids := strings.Fields(known)
	var out []access.Permission
	for _, p := range access.Catalog {
		if !slices.Contains(ids, string(p.ID)) && !slices.Contains(has, p.ID) {
			out = append(out, p.ID)
		}
	}
	return out
}

// rolePermissions maps every role ID to its permissions.
func rolePermissions(q querier) (map[int64][]access.Permission, map[int64]string, error) {
	perms := map[int64][]access.Permission{}
	names := map[int64]string{}
	rows, err := q.Query(`SELECT id, name, builtin FROM roles`)
	if err != nil {
		return nil, nil, err
	}
	custom := []int64{}
	for rows.Next() {
		var id int64
		var name string
		var builtin bool
		if err := rows.Scan(&id, &name, &builtin); err != nil {
			rows.Close()
			return nil, nil, err
		}
		names[id] = name
		if builtin {
			perms[id] = access.BuiltinPermissions(name)
		} else {
			custom = append(custom, id)
			perms[id] = []access.Permission{}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if len(custom) == 0 {
		return perms, names, nil
	}
	rows, err = q.Query(`SELECT rp.role_id, rp.permission FROM role_permissions rp JOIN roles r ON r.id = rp.role_id WHERE r.builtin = 0`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var p string
		if err := rows.Scan(&id, &p); err != nil {
			return nil, nil, err
		}
		if access.Known(access.Permission(p)) {
			perms[id] = append(perms[id], access.Permission(p))
		}
	}
	for _, id := range custom {
		perms[id] = access.Expand(perms[id])
	}
	return perms, names, rows.Err()
}

type querier interface {
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// accessFor builds the access of every user in ids (all users when nil).
func accessFor(q querier, ids []int64) (map[int64]*access.Set, error) {
	perms, names, err := rolePermissions(q)
	if err != nil {
		return nil, err
	}
	where, args := "", []any{}
	if ids != nil {
		if len(ids) == 0 {
			return map[int64]*access.Set{}, nil
		}
		where = " WHERE x.uid IN (?" + strings.Repeat(",?", len(ids)-1) + ")"
		for _, id := range ids {
			args = append(args, id)
		}
	}
	rows, err := q.Query(`
		SELECT x.uid, x.role_id, x.scope, x.team FROM (
			SELECT g.user_id AS uid, g.role_id, g.scope, '' AS team FROM grants g WHERE g.user_id IS NOT NULL
			UNION ALL
			SELECT m.user_id, g.role_id, g.scope, t.name FROM grants g
			JOIN teams t ON t.id = g.team_id JOIN team_members m ON m.team_id = g.team_id
		) x`+where+` ORDER BY x.uid, x.team, x.scope`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[int64]*access.Set{}
	for _, id := range ids {
		out[id] = &access.Set{Grants: []access.Grant{}}
	}
	for rows.Next() {
		var uid, roleID int64
		var scope, team string
		if err := rows.Scan(&uid, &roleID, &scope, &team); err != nil {
			return nil, err
		}
		s, err := access.ParseScope(scope)
		if err != nil {
			continue
		}
		set := out[uid]
		if set == nil {
			set = &access.Set{Grants: []access.Grant{}}
			out[uid] = set
		}
		set.Grants = append(set.Grants, access.Grant{
			Scope: s, Role: names[roleID], Permissions: perms[roleID], Team: team,
		})
	}
	return out, rows.Err()
}

// UserAccess returns what a user may do.
func (db *DB) UserAccess(userID int64) (*access.Set, error) {
	all, err := accessFor(db, []int64{userID})
	if err != nil {
		return nil, err
	}
	return all[userID], nil
}

// TeamAccess returns what a team's grants give each member.
func (db *DB) TeamAccess(teamID int64) (*access.Set, error) {
	perms, names, err := rolePermissions(db)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`
		SELECT g.role_id, g.scope, t.name FROM grants g JOIN teams t ON t.id = g.team_id
		WHERE g.team_id = ? ORDER BY g.scope`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	set := &access.Set{Grants: []access.Grant{}}
	for rows.Next() {
		var roleID int64
		var scope, team string
		if err := rows.Scan(&roleID, &scope, &team); err != nil {
			return nil, err
		}
		s, err := access.ParseScope(scope)
		if err != nil {
			continue
		}
		set.Grants = append(set.Grants, access.Grant{Scope: s, Role: names[roleID], Permissions: perms[roleID], Team: team})
	}
	return set, rows.Err()
}

// AllUserAccess returns every user's access, by user ID.
func (db *DB) AllUserAccess() (map[int64]*access.Set, error) {
	return accessFor(db, nil)
}

// countManagers counts active users who can manage access everywhere.
func countManagers(q querier) (int, error) {
	all, err := accessFor(q, nil)
	if err != nil {
		return 0, err
	}
	rows, err := q.Query(`SELECT id FROM users WHERE suspended_at IS NULL`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return 0, err
		}
		if all[id].CanGlobally(access.UsersManage) {
			n++
		}
	}
	return n, rows.Err()
}

// guardManagers runs change in a transaction and refuses it if it leaves
// nobody able to manage access, when somebody could before.
func (db *DB) guardManagers(change func(tx *sql.Tx) error) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	before, err := countManagers(tx)
	if err != nil {
		return err
	}
	if err := change(tx); err != nil {
		return err
	}
	after, err := countManagers(tx)
	if err != nil {
		return err
	}
	if before > 0 && after == 0 {
		return ErrLastAdmin
	}
	return tx.Commit()
}

// Roles

func (db *DB) ListRoles() ([]Role, error) {
	perms, _, err := rolePermissions(db)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`
		SELECT r.id, r.name, r.description, r.builtin, r.created_at, r.known_permissions,
			(SELECT COUNT(*) FROM grants g WHERE g.role_id = r.id)
		FROM roles r ORDER BY r.builtin DESC, r.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	roles := []Role{}
	rank := map[string]int{access.RoleViewer: 1, access.RoleDeployer: 2, access.RoleAdmin: 3}
	for rows.Next() {
		var r Role
		var known string
		if err := rows.Scan(&r.ID, &r.Name, &r.Description, &r.Builtin, &r.CreatedAt, &known, &r.Grants); err != nil {
			return nil, err
		}
		r.Permissions = perms[r.ID]
		if !r.Builtin {
			r.NewPermissions = newPermissions(known, r.Permissions)
		}
		roles = append(roles, r)
	}
	sort.SliceStable(roles, func(i, j int) bool {
		if roles[i].Builtin != roles[j].Builtin {
			return roles[i].Builtin
		}
		if roles[i].Builtin {
			return rank[roles[i].Name] < rank[roles[j].Name]
		}
		return roles[i].Name < roles[j].Name
	})
	return roles, rows.Err()
}

func (db *DB) GetRole(id int64) (*Role, error) {
	roles, err := db.ListRoles()
	if err != nil {
		return nil, err
	}
	for i := range roles {
		if roles[i].ID == id {
			return &roles[i], nil
		}
	}
	return nil, nil
}

func cleanPermissions(perms []access.Permission) ([]access.Permission, error) {
	seen := map[access.Permission]bool{}
	out := []access.Permission{}
	for _, p := range access.Expand(perms) {
		if !access.Known(p) {
			return nil, fmt.Errorf("%w %q", ErrUnknownPerm, p)
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, ErrNoPermissions
	}
	return out, nil
}

func setRolePermissions(tx *sql.Tx, id int64, perms []access.Permission) error {
	if _, err := tx.Exec(`DELETE FROM role_permissions WHERE role_id = ?`, id); err != nil {
		return err
	}
	// Saving is deciding about every permission there is now
	if _, err := tx.Exec(`UPDATE roles SET known_permissions = ? WHERE id = ?`, knownPermissions(), id); err != nil {
		return err
	}
	for _, p := range perms {
		if _, err := tx.Exec(`INSERT INTO role_permissions (role_id, permission) VALUES (?, ?)`, id, string(p)); err != nil {
			return err
		}
	}
	return nil
}

func (db *DB) CreateRole(name, description string, perms []access.Permission) (*Role, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !slugPattern.MatchString(name) {
		return nil, ErrInvalidName
	}
	perms, err := cleanPermissions(perms)
	if err != nil {
		return nil, err
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`INSERT INTO roles (name, description) VALUES (?, ?)`, name, strings.TrimSpace(description))
	if isUniqueViolation(err, "roles.name") {
		return nil, ErrRoleNameTaken
	}
	if err != nil {
		return nil, err
	}
	id, _ := result.LastInsertId()
	if err := setRolePermissions(tx, id, perms); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return db.GetRole(id)
}

// UpdateRole changes a custom role. Every grant of it changes with it.
func (db *DB) UpdateRole(id int64, name, description string, perms []access.Permission, by string) (*Role, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !slugPattern.MatchString(name) {
		return nil, ErrInvalidName
	}
	perms, err := cleanPermissions(perms)
	if err != nil {
		return nil, err
	}
	err = db.guardManagers(func(tx *sql.Tx) error {
		var builtin bool
		if err := tx.QueryRow(`SELECT builtin FROM roles WHERE id = ?`, id).Scan(&builtin); err != nil {
			return err
		}
		if builtin {
			return ErrBuiltinRole
		}
		_, err := tx.Exec(`UPDATE roles SET name = ?, description = ? WHERE id = ?`, name, strings.TrimSpace(description), id)
		if isUniqueViolation(err, "roles.name") {
			return ErrRoleNameTaken
		}
		if err != nil {
			return err
		}
		before, _, err := rolePermissions(tx)
		if err != nil {
			return err
		}
		return announceAccess(tx, by, func() ([]gain, error) {
			if err := setRolePermissions(tx, id, perms); err != nil {
				return nil, err
			}
			g, ok, err := roleGain(tx, id, name, before[id], perms)
			if err != nil || !ok {
				return nil, err
			}
			return []gain{g}, nil
		})
	})
	if err != nil {
		return nil, err
	}
	return db.GetRole(id)
}

func (db *DB) DeleteRole(id int64) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var builtin bool
	if err := tx.QueryRow(`SELECT builtin FROM roles WHERE id = ?`, id).Scan(&builtin); err != nil {
		return err
	}
	if builtin {
		return ErrBuiltinRole
	}
	var used int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM grants WHERE role_id = ?`, id).Scan(&used); err != nil {
		return err
	}
	if used > 0 {
		return ErrRoleInUse
	}
	if _, err := tx.Exec(`DELETE FROM roles WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// Teams

func (db *DB) ListTeams() ([]Team, error) {
	rows, err := db.Query(`SELECT id, name, description, created_at FROM teams ORDER BY name`)
	if err != nil {
		return nil, err
	}
	teams := []Team{}
	index := map[int64]int{}
	for rows.Next() {
		var t Team
		if err := rows.Scan(&t.ID, &t.Name, &t.Description, &t.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		t.Members = []int64{}
		index[t.ID] = len(teams)
		teams = append(teams, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = db.Query(`SELECT m.team_id, m.user_id FROM team_members m JOIN users u ON u.id = m.user_id ORDER BY u.username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var team, user int64
		if err := rows.Scan(&team, &user); err != nil {
			return nil, err
		}
		if i, ok := index[team]; ok {
			teams[i].Members = append(teams[i].Members, user)
		}
	}
	return teams, rows.Err()
}

func (db *DB) GetTeam(id int64) (*Team, error) {
	teams, err := db.ListTeams()
	if err != nil {
		return nil, err
	}
	for i := range teams {
		if teams[i].ID == id {
			return &teams[i], nil
		}
	}
	return nil, nil
}

func (db *DB) CreateTeam(name, description string) (*Team, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !slugPattern.MatchString(name) {
		return nil, ErrInvalidName
	}
	result, err := db.Exec(`INSERT INTO teams (name, description) VALUES (?, ?)`, name, strings.TrimSpace(description))
	if isUniqueViolation(err, "teams.name") {
		return nil, ErrTeamNameTaken
	}
	if err != nil {
		return nil, err
	}
	id, _ := result.LastInsertId()
	return db.GetTeam(id)
}

func (db *DB) UpdateTeam(id int64, name, description string) (bool, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !slugPattern.MatchString(name) {
		return false, ErrInvalidName
	}
	result, err := db.Exec(`UPDATE teams SET name = ?, description = ? WHERE id = ?`, name, strings.TrimSpace(description), id)
	if isUniqueViolation(err, "teams.name") {
		return false, ErrTeamNameTaken
	}
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

func (db *DB) DeleteTeam(id int64) (bool, error) {
	found := false
	err := db.guardManagers(func(tx *sql.Tx) error {
		result, err := tx.Exec(`DELETE FROM teams WHERE id = ?`, id)
		if err != nil {
			return err
		}
		n, _ := result.RowsAffected()
		found = n > 0
		return nil
	})
	return found, err
}

func addTeamMember(tx *sql.Tx, teamID, userID int64) error {
	var team, user int
	tx.QueryRow(`SELECT COUNT(*) FROM teams WHERE id = ?`, teamID).Scan(&team)
	if team == 0 {
		return ErrUnknownTeam
	}
	tx.QueryRow(`SELECT COUNT(*) FROM users WHERE id = ?`, userID).Scan(&user)
	if user == 0 {
		return ErrUnknownUser
	}
	_, err := tx.Exec(`INSERT OR IGNORE INTO team_members (team_id, user_id) VALUES (?, ?)`, teamID, userID)
	return err
}

func (db *DB) AddTeamMember(teamID, userID int64, by string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	err = announceAccess(tx, by, func() ([]gain, error) {
		var member bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM team_members WHERE team_id = ? AND user_id = ?)`,
			teamID, userID).Scan(&member); err != nil {
			return nil, err
		}
		if err := addTeamMember(tx, teamID, userID); err != nil || member {
			return nil, err
		}
		g, ok, err := teamGain(tx, teamID, userID)
		if err != nil || !ok {
			return nil, err
		}
		return []gain{g}, nil
	})
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (db *DB) RemoveTeamMember(teamID, userID int64) (bool, error) {
	found := false
	err := db.guardManagers(func(tx *sql.Tx) error {
		result, err := tx.Exec(`DELETE FROM team_members WHERE team_id = ? AND user_id = ?`, teamID, userID)
		if err != nil {
			return err
		}
		n, _ := result.RowsAffected()
		found = n > 0
		return nil
	})
	return found, err
}

// UserTeams maps each user ID to the IDs of their teams.
func (db *DB) UserTeams() (map[int64][]int64, error) {
	rows, err := db.Query(`SELECT m.user_id, m.team_id FROM team_members m JOIN teams t ON t.id = m.team_id ORDER BY t.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]int64{}
	for rows.Next() {
		var u, t int64
		if err := rows.Scan(&u, &t); err != nil {
			return nil, err
		}
		out[u] = append(out[u], t)
	}
	return out, rows.Err()
}

// Grants

func addGrant(tx *sql.Tx, userID, teamID *int64, g NewGrant, by string) (int64, error) {
	if (userID == nil) == (teamID == nil) {
		return 0, ErrGrantNoSubject
	}
	scope, err := access.ParseScope(g.Scope)
	if err != nil {
		return 0, err
	}
	var roleID int64
	err = tx.QueryRow(`SELECT id FROM roles WHERE name = ?`, strings.ToLower(strings.TrimSpace(g.Role))).Scan(&roleID)
	if err == sql.ErrNoRows {
		return 0, fmt.Errorf("%w: %q", ErrUnknownRole, g.Role)
	}
	if err != nil {
		return 0, err
	}
	if teamID != nil {
		var n int
		tx.QueryRow(`SELECT COUNT(*) FROM teams WHERE id = ?`, *teamID).Scan(&n)
		if n == 0 {
			return 0, ErrUnknownTeam
		}
	}
	result, err := tx.Exec(`INSERT INTO grants (user_id, team_id, role_id, scope, created_by) VALUES (?, ?, ?, ?, ?)`,
		userID, teamID, roleID, scope.String(), by)
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return 0, ErrGrantExists
	}
	if err != nil {
		if strings.Contains(err.Error(), "FOREIGN KEY") {
			return 0, ErrUnknownUser
		}
		return 0, err
	}
	return result.LastInsertId()
}

// AddGrant gives a role on a scope to a user or a team.
func (db *DB) AddGrant(userID, teamID *int64, g NewGrant, by string) (*GrantRecord, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var id int64
	err = announceAccess(tx, by, func() ([]gain, error) {
		var err error
		if id, err = addGrant(tx, userID, teamID, g, by); err != nil {
			return nil, err
		}
		given, err := grantGain(tx, userID, teamID, []NewGrant{g})
		return []gain{given}, err
	})
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return db.GetGrant(id)
}

// DeleteGrant removes a grant, refusing to remove the last access manager.
func (db *DB) DeleteGrant(id int64) (*GrantRecord, error) {
	g, err := db.GetGrant(id)
	if err != nil || g == nil {
		return nil, err
	}
	err = db.guardManagers(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM grants WHERE id = ?`, id)
		return err
	})
	return g, err
}

const grantSelect = `SELECT g.id, g.user_id, g.team_id, g.role_id, r.name, g.scope, g.created_at, g.created_by
	FROM grants g JOIN roles r ON r.id = g.role_id`

func scanGrant(row interface{ Scan(...any) error }) (*GrantRecord, error) {
	var g GrantRecord
	var user, team sql.NullInt64
	var scope string
	if err := row.Scan(&g.ID, &user, &team, &g.RoleID, &g.Role, &scope, &g.CreatedAt, &g.CreatedBy); err != nil {
		return nil, err
	}
	if user.Valid {
		g.UserID = &user.Int64
	}
	if team.Valid {
		g.TeamID = &team.Int64
	}
	g.Scope, _ = access.ParseScope(scope)
	return &g, nil
}

func (db *DB) GetGrant(id int64) (*GrantRecord, error) {
	g, err := scanGrant(db.QueryRow(grantSelect+` WHERE g.id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return g, err
}

// ListGrants returns every stored grant.
func (db *DB) ListGrants() ([]GrantRecord, error) {
	rows, err := db.Query(grantSelect + ` ORDER BY g.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GrantRecord{}
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *g)
	}
	return out, rows.Err()
}
