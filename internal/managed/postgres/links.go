package postgres

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Zeptile/docktrine/internal/managed"
)

// Apps' databases. Each has an owner role of its name that can't sign in,
// and two that can, <name>_a and <name>_b. Those act as the owner, so what
// one makes the other may change, and the password can move from one to the
// other while both work.

// owned marks the roles Docktrine made, so that one made by hand is never
// taken over.
const owned = "Docktrine: a linked app"

var databasePattern = regexp.MustCompile(`^[a-z0-9_][a-z0-9_-]*$`)

// CheckDatabase says why an app's database can't be called name, or nil.
func (Driver) CheckDatabase(name string) error {
	switch {
	case len(name) > 60: // PostgreSQL cuts names off at 63
		return errors.New("a database's name can have 60 characters at most")
	case !databasePattern.MatchString(name):
		return fmt.Errorf("the database name %q can have lowercase letters, digits, dashes and underscores, and doesn't start with a dash", name)
	case slices.Contains([]string{"postgres", "template0", "template1", "public", "none"}, name),
		strings.HasPrefix(name, "pg_"), strings.HasPrefix(name, "docktrine_"):
		return fmt.Errorf("the database name %q is taken by PostgreSQL or Docktrine: choose another one", name)
	case strings.HasSuffix(name, "_a"), strings.HasSuffix(name, "_b"):
		return fmt.Errorf("the database name %q can't end in _a or _b: those are the roles that sign in", name)
	}
	return nil
}

func (Driver) Port() int { return 5432 }

func (Driver) LoginRole(database, slot string) string { return database + "_" + slot }

// URL is a connection string. The network encrypts between machines, and
// the server has no certificate: clients that would insist on one are told.
func (Driver) URL(host string, port int, database, role, password string) string {
	u := url.URL{Scheme: "postgresql", User: url.UserPassword(role, password), Host: host + ":" + strconv.Itoa(port),
		Path: "/" + database, RawQuery: "sslmode=disable"}
	return u.String()
}

func ident(s string) string   { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
func literal(s string) string { return `'` + strings.ReplaceAll(s, `'`, `''`) + `'` }

// sql runs statements as the superuser. They go in on standard input: a
// command line is seen by everyone on the node.
func sql(ctx context.Context, n managed.Node, in managed.Instance, statements ...string) (string, error) {
	return sqlIn(ctx, n, in, "postgres", statements...)
}

// psql is its command line. What someone set for every connection doesn't
// count for Docktrine's own: a statement_timeout would cut them short.
func psql(database string) []string {
	return []string{"env", "PGOPTIONS=-c statement_timeout=0 -c lock_timeout=0 -c default_transaction_read_only=off -c client_encoding=UTF8",
		"psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-v", "VERBOSITY=terse", "-d", database}
}

// sqlIn is sql in one of the databases. What is in an app's is the app's:
// nothing of it may run as the superuser, so names are only looked up in
// PostgreSQL's own schema.
func sqlIn(ctx context.Context, n managed.Node, in managed.Instance, database string, statements ...string) (string, error) {
	if database != "postgres" {
		statements = append([]string{"SET search_path = pg_catalog, pg_temp"}, statements...)
	}
	// Ends by itself, should closing the input not get through
	script := strings.Join(statements, ";\n") + ";\n\\q\n"
	return n.Input(ctx, in.Container, user, script, append(psql(database), "-f", "-")...)
}

func (d Driver) EnsureDatabase(ctx context.Context, n managed.Node, in managed.Instance, name string) error {
	out, err := sql(ctx, n, in, `SELECT json_build_object(
		'roles', (SELECT COALESCE(json_object_agg(rolname, COALESCE(shobj_description(oid, 'pg_authid'), '')), '{}') FROM pg_roles
			WHERE rolname IN (`+literal(name)+`, `+literal(d.LoginRole(name, "a"))+`, `+literal(d.LoginRole(name, "b"))+`)),
		'owner', (SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = `+literal(name)+`))`)
	if err != nil {
		return err
	}
	var there struct {
		Roles map[string]string
		Owner *string
	}
	if err := json.Unmarshal([]byte(out), &there); err != nil {
		return fmt.Errorf("reading its answer: %w", err)
	}
	for role, comment := range there.Roles {
		if strings.HasPrefix(comment, userMark) {
			return fmt.Errorf("%w a user %s: choose another name for the database", managed.ErrNameTaken, role)
		}
		if comment != owned {
			return fmt.Errorf("%w a role %s that Docktrine didn't make: choose another name for the database", managed.ErrNameTaken, role)
		}
	}
	if there.Owner != nil && *there.Owner != name {
		return fmt.Errorf("%w a database %s that belongs to %s: choose another name", managed.ErrNameTaken, name, *there.Owner)
	}

	statements := []string{"BEGIN",
		// Else every role could connect to these two
		"REVOKE ALL ON DATABASE postgres, template1 FROM PUBLIC"}
	if _, ok := there.Roles[name]; !ok {
		statements = append(statements, "CREATE ROLE "+ident(name)+" NOLOGIN", "COMMENT ON ROLE "+ident(name)+" IS "+literal(owned))
	}
	for _, slot := range []string{"a", "b"} {
		role := d.LoginRole(name, slot)
		if _, ok := there.Roles[role]; ok {
			continue
		}
		statements = append(statements, "CREATE ROLE "+ident(role)+" NOLOGIN IN ROLE "+ident(name),
			"ALTER ROLE "+ident(role)+" SET role = "+literal(name),
			"COMMENT ON ROLE "+ident(role)+" IS "+literal(owned))
	}
	statements = append(statements, "COMMIT")
	if there.Owner == nil {
		// Not in a transaction
		statements = append(statements, "CREATE DATABASE "+ident(name)+" OWNER "+ident(name))
	}
	statements = append(statements, "REVOKE ALL ON DATABASE "+ident(name)+" FROM PUBLIC")
	_, err = sql(ctx, n, in, statements...)
	return err
}

// verifier is what PostgreSQL stores of a password. It is sent in its
// place, as a statement that fails is logged whole.
func verifier(password string) (string, error) {
	const iterations = 4096
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	salted, err := pbkdf2.Key(sha256.New, password, salt, iterations, sha256.Size)
	if err != nil {
		return "", err
	}
	mac := func(message string) []byte {
		h := hmac.New(sha256.New, salted)
		h.Write([]byte(message))
		return h.Sum(nil)
	}
	stored := sha256.Sum256(mac("Client Key"))
	b64 := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", iterations, b64(salt), b64(stored[:]), b64(mac("Server Key"))), nil
}

func (Driver) EnableRole(ctx context.Context, n managed.Node, in managed.Instance, role, password string) error {
	v, err := verifier(password)
	if err != nil {
		return err
	}
	_, err = sql(ctx, n, in, "ALTER ROLE "+ident(role)+" LOGIN PASSWORD "+literal(v))
	return err
}

func (Driver) DisableRoles(ctx context.Context, n managed.Node, in managed.Instance, roles ...string) (int, error) {
	names := []string{}
	for _, r := range roles {
		names = append(names, literal(r))
	}
	list := strings.Join(names, ", ")
	// Those that are there: a link that failed may not have made any. psql
	// runs what the first query returns
	out, err := sql(ctx, n, in,
		`SELECT format('ALTER ROLE %I NOLOGIN PASSWORD NULL', rolname) FROM pg_roles WHERE rolname IN (`+list+`)
\gexec
SELECT count(*) FROM (SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename IN (`+list+`)) cut`)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(out)
}

func (Driver) Connections(ctx context.Context, n managed.Node, in managed.Instance, role string) (int, error) {
	out, err := sql(ctx, n, in, "SELECT count(*) FROM pg_stat_activity WHERE usename = "+literal(role))
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(out)
}

func (d Driver) DropDatabase(ctx context.Context, n managed.Node, in managed.Instance, name string) error {
	// Only roles of ours: with one made by hand of the same name, the
	// database was never ours either
	out, err := sql(ctx, n, in, `SELECT count(*) FROM pg_roles WHERE rolname = `+literal(name)+` AND shobj_description(oid, 'pg_authid') = `+literal(owned))
	if err != nil || out == "0" {
		return err
	}
	// With the users that were for it alone, once what they had in it is gone
	_, err = sql(ctx, n, in,
		"DROP DATABASE IF EXISTS "+ident(name)+" WITH (FORCE)",
		"DROP ROLE IF EXISTS "+ident(d.LoginRole(name, "a"))+", "+ident(d.LoginRole(name, "b"))+", "+ident(name),
		`SELECT format('DROP ROLE %I', rolname) FROM pg_roles WHERE `+usersOf(name)+"\n\\gexec\nSELECT")
	return err
}
