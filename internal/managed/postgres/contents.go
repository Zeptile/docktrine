package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/managed"
)

// userMark starts the comment on a person's role. The rest says what it is
// for, as JSON: so it goes wherever the roles go, into a restore as well.
const userMark = "Docktrine user: "

type userNote struct {
	Database   string     `json:"database"`
	Rights     string     `json:"rights"`
	PasswordAt *time.Time `json:"password_at,omitempty"`
}

func (n userNote) comment(role string) string {
	data, _ := json.Marshal(n)
	return "COMMENT ON ROLE " + ident(role) + " IS " + literal(userMark+string(data))
}

// usersOf is a condition on pg_roles: the people's of one database.
func usersOf(database string) string {
	mark := literal(userMark)
	return `CASE WHEN starts_with(shobj_description(oid, 'pg_authid'), ` + mark + `)
		THEN substr(shobj_description(oid, 'pg_authid'), length(` + mark + `) + 1)::json->>'database' = ` + literal(database) + ` ELSE false END`
}

// The ones that are safe to hand out: none reads files, runs programs or
// connects elsewhere. The console can turn on any other.
var extensions = []managed.Extension{
	{Name: "pg_trgm", About: "Finds similar text, and makes LIKE fast"},
	{Name: "pgcrypto", About: "Hashes and encrypts"},
	{Name: "citext", About: "Text that ignores upper and lower case"},
	{Name: "unaccent", About: "Searches without accents"},
	{Name: "uuid-ossp", About: "Makes UUIDs, in the older ways"},
	{Name: "hstore", About: "Keys and values in a column"},
	{Name: "btree_gin", About: "Plain columns in GIN indexes"},
	{Name: "btree_gist", About: "Constraints on ranges, such as no overlaps"},
	{Name: "fuzzystrmatch", About: "Compares how words sound"},
	{Name: "intarray", About: "Searches in lists of numbers"},
	{Name: "ltree", About: "Labels in a tree"},
	{Name: "cube", About: "Points in several dimensions"},
	{Name: "earthdistance", About: "Distances on the globe; turns on cube too"},
	{Name: "tablefunc", About: "Pivot tables"},
	{Name: "isn", About: "ISBN, EAN and other product numbers"},
	{Name: "bloom", About: "Small indexes on many columns"},
	{Name: "pg_stat_statements", About: "What each query costs"},
	{Name: "postgis", About: "Maps and places", Missing: true},
	{Name: "vector", About: "Embeddings", Missing: true},
}

func (Driver) Extensions() []managed.Extension { return extensions }

// CheckUser says why a person's user can't be called name, or nil. Roles are
// the server's, so it can't be what a database's owner could be called.
func (d Driver) CheckUser(name string) error {
	if name == "" {
		return errors.New("give the user a name")
	}
	if err := d.CheckDatabase(name); err != nil {
		return errors.New(strings.NewReplacer("a database's name", "a user's name", "the database name", "the user name").Replace(err.Error()))
	}
	return nil
}

var psqlError = regexp.MustCompile(`(?m)^(?:psql:<stdin>:\d+: )?ERROR:\s+(.*)$`)

// refused tells what PostgreSQL has against a statement from a connection
// that broke.
func refused(err error) error {
	if err == nil {
		return nil
	}
	if m := psqlError.FindStringSubmatch(err.Error()); m != nil {
		return managed.Refused(errors.New(m[1]))
	}
	return err
}

const contentsQuery = `SELECT json_build_object(
	'max', current_setting('max_connections')::int,
	'databases', (SELECT COALESCE(json_agg(json_build_object('name', datname, 'owner', pg_get_userbyid(datdba),
			'size_bytes', pg_database_size(oid), 'extensions', '[]'::json,
			'comment', COALESCE(shobj_description(oid, 'pg_database'), ''),
			'ours', pg_get_userbyid(datdba) = datname AND COALESCE(shobj_description(datdba, 'pg_authid'), '') = '` + owned + `') ORDER BY datname), '[]')
		FROM pg_database WHERE NOT datistemplate AND datallowconn AND datname != 'postgres'),
	'roles', (SELECT COALESCE(json_agg(json_build_object('name', rolname, 'login', rolcanlogin, 'limit', GREATEST(rolconnlimit, 0),
			'comment', COALESCE(shobj_description(oid, 'pg_authid'), ''),
			'connections', (SELECT count(*) FROM pg_stat_activity WHERE usesysid = r.oid)) ORDER BY rolname), '[]')
		FROM pg_roles r WHERE NOT rolsuper AND NOT starts_with(rolname, 'pg_')))`

func (d Driver) Contents(ctx context.Context, n managed.Node, in managed.Instance) (*managed.Contents, error) {
	out, err := sql(ctx, n, in, contentsQuery)
	if err != nil {
		return nil, err
	}
	var got struct {
		Max       int
		Databases []struct {
			managed.InnerDatabase
			Comment string
		}
		Roles []struct {
			Name, Comment      string
			Login              bool
			Limit, Connections int
		}
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		return nil, fmt.Errorf("reading its answer: %w", err)
	}
	c := &managed.Contents{Databases: []managed.InnerDatabase{}, Users: []managed.User{}, MaxConnections: got.Max}
	for _, db := range got.Databases {
		if id, ok := strings.CutPrefix(db.Comment, importMark); ok {
			db.ImportedBy, _ = strconv.ParseInt(id, 10, 64)
		}
		c.Databases = append(c.Databases, db.InnerDatabase)
	}
	apps := map[string]int{}
	for _, r := range got.Roles {
		note, person := strings.CutPrefix(r.Comment, userMark)
		switch {
		case person:
			var about userNote
			if err := json.Unmarshal([]byte(note), &about); err != nil {
				return nil, fmt.Errorf("the comment on the role %s: %w", r.Name, err)
			}
			c.Users = append(c.Users, managed.User{Name: r.Name, Kind: managed.UserPerson, Database: about.Database, Rights: about.Rights,
				Connections: r.Connections, Limit: r.Limit, PasswordAt: about.PasswordAt})
		case r.Comment == owned && r.Login && len(r.Name) > 2:
			// While its password changes an app has both
			name := r.Name[:len(r.Name)-2]
			i, ok := apps[name]
			if !ok {
				i = len(c.Users)
				apps[name] = i
				c.Users = append(c.Users, managed.User{Name: name, Kind: managed.UserApp, Database: name, Limit: r.Limit})
			}
			c.Users[i].Connections += r.Connections
		case r.Comment != owned && r.Comment != importRoleMark && !isReplicaRole(r.Name) && r.Login:
			c.Users = append(c.Users, managed.User{Name: r.Name, Kind: managed.UserOther, Connections: r.Connections, Limit: r.Limit})
		}
	}
	// Extensions are each database's own, so each is asked
	script, asked := "", []int{}
	for i, db := range c.Databases {
		if databasePattern.MatchString(db.Name) {
			script += "\\connect " + ident(db.Name) + "\nSET search_path = pg_catalog, pg_temp;\nSELECT COALESCE(pg_catalog.json_agg(extname ORDER BY extname), '[]') FROM pg_catalog.pg_extension WHERE extname != 'plpgsql';\n"
			asked = append(asked, i)
		}
	}
	if len(asked) == 0 {
		return c, nil
	}
	if out, err = sql(ctx, n, in, script+"SELECT"); err != nil {
		return nil, err
	}
	lines := strings.Split(out, "\n")
	if len(lines) < len(asked) {
		return nil, fmt.Errorf("reading its extensions: %d answers of %d", len(lines), len(asked))
	}
	for k, i := range asked {
		if err := json.Unmarshal([]byte(lines[k]), &c.Databases[i].Extensions); err != nil {
			return nil, fmt.Errorf("reading the extensions of %s: %w", c.Databases[i].Name, err)
		}
	}
	return c, nil
}

// ChangeExtensions makes them the owner's where PostgreSQL lets it, so that
// the app's own migrations can update them.
func (Driver) ChangeExtensions(ctx context.Context, n managed.Node, in managed.Instance, database string, add, remove []string) error {
	statements := []string{"BEGIN"}
	for _, x := range remove {
		statements = append(statements, "DROP EXTENSION IF EXISTS "+ident(x))
	}
	if len(add) > 0 {
		names := []string{}
		for _, x := range add {
			names = append(names, literal(x))
		}
		out, err := sql(ctx, n, in, `SELECT COALESCE(json_agg(DISTINCT name), '[]') FROM pg_available_extension_versions WHERE trusted AND name IN (`+strings.Join(names, ", ")+`)`)
		if err != nil {
			return err
		}
		var trusted []string
		if err := json.Unmarshal([]byte(out), &trusted); err != nil {
			return fmt.Errorf("reading its answer: %w", err)
		}
		for _, x := range add {
			create := "CREATE EXTENSION IF NOT EXISTS " + ident(x) + " SCHEMA public CASCADE"
			if slices.Contains(trusted, x) {
				create = "SET LOCAL ROLE " + ident(database) + ";\n" + create + ";\nRESET ROLE"
			}
			statements = append(statements, create)
		}
	}
	_, err := sqlIn(ctx, n, in, database, append(statements, "COMMIT")...)
	return refused(err)
}

func (Driver) AddUser(ctx context.Context, n managed.Node, in managed.Instance, u managed.User, password string) error {
	note, login := userNote{Database: u.Database, Rights: u.Rights}, "NOLOGIN"
	if password != "" {
		v, err := verifier(password)
		if err != nil {
			return err
		}
		now := time.Now().UTC().Truncate(time.Second)
		note.PasswordAt, login = &now, "LOGIN PASSWORD "+literal(v)
	}
	tables, sequences := "SELECT", "SELECT"
	if u.Rights == managed.RightsWrite {
		tables, sequences = "SELECT, INSERT, UPDATE, DELETE", "SELECT, USAGE, UPDATE"
	}
	role, owner := ident(u.Name), ident(u.Database)
	// What the owner makes later first, so nothing falls in between
	later := "ALTER DEFAULT PRIVILEGES FOR ROLE " + owner + " GRANT "
	each := func(what string) string {
		return `SELECT format('GRANT ` + what + ` SCHEMA %I TO %I', nspname, ` + literal(u.Name) + `) FROM pg_namespace
			WHERE nspname !~ '^pg_' AND nspname != 'information_schema'` + "\n\\gexec\nSELECT"
	}
	_, err := sqlIn(ctx, n, in, u.Database, "BEGIN",
		"REVOKE ALL ON DATABASE postgres, template1 FROM PUBLIC",
		fmt.Sprintf("CREATE ROLE %s %s CONNECTION LIMIT %d", role, login, limitOf(u.Limit)),
		note.comment(u.Name),
		"GRANT CONNECT ON DATABASE "+owner+" TO "+role,
		later+"USAGE ON SCHEMAS TO "+role,
		later+tables+" ON TABLES TO "+role,
		later+sequences+" ON SEQUENCES TO "+role,
		each("USAGE ON"), each(tables+" ON ALL TABLES IN"), each(sequences+" ON ALL SEQUENCES IN"),
		"COMMIT")
	return refused(err)
}

// limitOf is PostgreSQL's, where 0 lets nobody in.
func limitOf(limit int) int {
	if limit == 0 {
		return -1
	}
	return limit
}

func (Driver) SetPassword(ctx context.Context, n managed.Node, in managed.Instance, u managed.User, password string) error {
	v, err := verifier(password)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Truncate(time.Second)
	_, err = sql(ctx, n, in, "BEGIN", "ALTER ROLE "+ident(u.Name)+" LOGIN PASSWORD "+literal(v),
		userNote{Database: u.Database, Rights: u.Rights, PasswordAt: &now}.comment(u.Name), "COMMIT")
	return refused(err)
}

func (d Driver) SetLimit(ctx context.Context, n managed.Node, in managed.Instance, u managed.User, limit int) error {
	roles := []string{u.Name}
	if u.Kind == managed.UserApp {
		roles = []string{d.LoginRole(u.Name, "a"), d.LoginRole(u.Name, "b")}
	}
	statements := []string{"BEGIN"}
	for _, r := range roles {
		statements = append(statements, fmt.Sprintf("ALTER ROLE %s CONNECTION LIMIT %d", ident(r), limitOf(limit)))
	}
	_, err := sql(ctx, n, in, append(statements, "COMMIT")...)
	return refused(err)
}

// RemoveUser can't sign in any more even if the rest fails, as it does when
// someone gave it more in the console.
func (d Driver) RemoveUser(ctx context.Context, n managed.Node, in managed.Instance, u managed.User) error {
	if _, err := d.DisableRoles(ctx, n, in, u.Name); err != nil {
		return err
	}
	role := ident(u.Name)
	there, err := sql(ctx, n, in, "SELECT count(*) FROM pg_database WHERE datname = "+literal(u.Database))
	if err != nil {
		return err
	}
	if there == "0" {
		_, err = sql(ctx, n, in, "DROP ROLE "+role)
		return refused(err)
	}
	// What it made, such as a large object, is the database's
	_, err = sqlIn(ctx, n, in, u.Database, "BEGIN", "REASSIGN OWNED BY "+role+" TO "+ident(u.Database), "DROP OWNED BY "+role, "DROP ROLE "+role, "COMMIT")
	return refused(err)
}
