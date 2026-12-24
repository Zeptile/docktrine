package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/managed"
)

// Importing (docs/roadmap/managed-databases.md#import): this version's
// pg_dump reads the source, and pg_restore writes what comes out of it. When
// the source is on another node each runs on its own, and Docktrine carries
// the stream.
//
// Whatever is in the source may run code while it's restored: a function in
// an index, for example. So it's never restored as the superuser, but by a
// role that can do no more than the database's owner.

const (
	importRole = "docktrine_import"
	// The comment on that role, and the start of the one on a database
	importRoleMark = "Docktrine: an import that is running"
	importMark     = "Docktrine import: "

	// The oldest that PostgreSQL's tools and the queries here are tried with
	oldestSource = 10
)

// ParseSource passes on the parameters that matter to libpq. Many frameworks
// add their own, which mean nothing here.
func (Driver) ParseSource(connection string) (*managed.ImportSource, error) {
	like := errors.New("the connection string has to be like postgres://user:password@host:5432/name")
	// Its own error has the string in it, with the password
	u, err := url.Parse(strings.TrimSpace(connection))
	if err != nil || strings.ContainsAny(strings.TrimPrefix(u.Path, "/"), "/@") {
		// With a slash in the password, the rest of it is taken for the name
		return nil, fmt.Errorf("%w. Special characters in the password have to be percent-encoded, like %%40 for @", like)
	}
	if u.Scheme != "postgres" && u.Scheme != "postgresql" || u.Opaque != "" || u.User == nil {
		return nil, like
	}
	s := &managed.ImportSource{Host: u.Hostname(), Port: 5432, User: u.User.Username(), Database: strings.TrimPrefix(u.Path, "/")}
	s.Password, _ = u.User.Password()
	if u.Port() != "" {
		if s.Port, err = strconv.Atoi(u.Port()); err != nil || s.Port < 1 || s.Port > 65535 {
			return nil, like
		}
	}
	if s.Database == "" {
		s.Database = s.User
	}
	q := u.Query()
	s.SSLMode, s.ChannelBinding, s.Options = q.Get("sslmode"), q.Get("channel_binding"), q.Get("options")
	switch {
	case s.Host == "" || s.User == "":
		return nil, like
	case strings.HasPrefix(s.Host, "/") || strings.Contains(s.Host, ","):
		return nil, errors.New("the connection string has to name one host")
	case !slices.Contains([]string{"", "disable", "allow", "prefer", "require", "verify-ca", "verify-full"}, s.SSLMode):
		return nil, errors.New("sslmode is disable, allow, prefer, require, verify-ca or verify-full")
	}
	return s, checkSource(*s)
}

// checkSource refuses what a line of libpq's files can't have.
func checkSource(s managed.ImportSource) error {
	for _, v := range []string{s.Host, s.User, s.Password, s.Database, s.ChannelBinding, s.Options} {
		if strings.ContainsAny(v, "\r\n\x00") {
			return errors.New("there can't be line breaks in how to sign in to the source")
		}
	}
	return nil
}

func (Driver) SourceIn(env []string) (s managed.ImportSource, passwordFile string, ok bool) {
	set := map[string]string{}
	for _, e := range env {
		name, value, _ := strings.Cut(e, "=")
		set[name] = value
	}
	first := func(names ...string) string {
		for _, n := range names {
			if set[n] != "" {
				return set[n]
			}
		}
		return ""
	}
	// The official images and what is made from them, and Bitnami's
	if first("PG_MAJOR", "PGDATA") == "" && set["BITNAMI_APP_NAME"] != "postgresql" {
		return s, "", false
	}
	s = managed.ImportSource{Host: "127.0.0.1", Port: 5432, SSLMode: "prefer",
		User: first("POSTGRES_USER", "POSTGRESQL_USERNAME"), Password: first("POSTGRES_PASSWORD", "POSTGRESQL_PASSWORD")}
	if s.User == "" {
		s.User = "postgres"
	}
	if s.Database = first("POSTGRES_DB", "POSTGRESQL_DATABASE"); s.Database == "" {
		s.Database = s.User
	}
	if port, err := strconv.Atoi(first("PGPORT", "POSTGRESQL_PORT_NUMBER")); err == nil && port > 0 {
		s.Port = port
	}
	if s.Password == "" {
		passwordFile = first("POSTGRES_PASSWORD_FILE", "POSTGRESQL_PASSWORD_FILE")
	}
	return s, passwordFile, true
}

// Runs in the source's container, as whatever user that has. Its password
// stays inside
const listScript = `f="${POSTGRES_PASSWORD_FILE:-${POSTGRESQL_PASSWORD_FILE:-}}"
export PGPASSWORD="${POSTGRES_PASSWORD:-${POSTGRESQL_PASSWORD:-}}" PGCONNECT_TIMEOUT=5
if [ -z "$PGPASSWORD" ] && [ -r "$f" ]; then PGPASSWORD="$(cat "$f")"; fi
user="${POSTGRES_USER:-${POSTGRESQL_USERNAME:-postgres}}"
for d in postgres "${POSTGRES_DB:-${POSTGRESQL_DATABASE:-$user}}"; do
	out="$(psql -XAtq -w -v ON_ERROR_STOP=1 -U "$user" -d "$d" -c "$1" 2>&1)" && { printf '%s\n' "$out"; exit 0; }
done
printf '%s\n' "$out" >&2
exit 1`

const listQuery = `SELECT json_build_object('version', split_part(current_setting('server_version'), ' ', 1),
	'databases', (SELECT COALESCE(json_agg(json_build_object('name', datname, 'size_bytes', size) ORDER BY size DESC, datname), '[]')
		FROM (SELECT datname, pg_database_size(oid) AS size FROM pg_database
			WHERE datallowconn AND NOT datistemplate AND has_database_privilege(oid, 'CONNECT')) d))`

func (Driver) ListSource(ctx context.Context, n managed.Node, container string) (string, []managed.SourceDatabase, error) {
	out, err := n.Exec(ctx, container, "", "sh", "-c", listScript, "sh", listQuery)
	if err != nil {
		if text := err.Error(); strings.Contains(text, "No such file or directory") || strings.Contains(text, "Connection refused") || strings.Contains(text, "not found") {
			return "", nil, managed.ErrNoServer
		}
		return "", nil, errors.New(sourceTrouble(err.Error()))
	}
	var got struct {
		Version   string
		Databases []managed.SourceDatabase
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		return "", nil, errors.New("couldn't read its answer")
	}
	return got.Version, got.Databases, nil
}

// own is a condition: what classid and objid say isn't part of an extension.
func own(class, oid string) string {
	return "NOT EXISTS (SELECT 1 FROM pg_depend x WHERE x.classid = '" + class + "'::regclass AND x.objid = " + oid + " AND x.deptype = 'e')"
}

const userSchemas = `nspname !~ '^pg_' AND nspname != 'information_schema'`

// The tables with rows of their own: partitions, not what they're part of
var ownTables = `pg_class c JOIN pg_namespace s ON s.oid = c.relnamespace
	WHERE c.relkind = 'r' AND c.relpersistence != 't' AND ` + userSchemas + ` AND ` + own("pg_class", "c.oid")

var lookQuery = `SET search_path = pg_catalog;
SELECT current_setting('server_version_num')::int >= ` + strconv.Itoa(oldestSource*10000) + ` AS known \gset
\if :known
SELECT json_build_object(
	'version', split_part(current_setting('server_version'), ' ', 1),
	'major', current_setting('server_version_num')::int / 10000,
	'size_bytes', pg_database_size(d.oid), 'encoding', pg_encoding_to_char(d.encoding), 'collation', d.datcollate,
	'tables', (SELECT count(*) FROM ` + ownTables + `),
	'extensions', (SELECT COALESCE(json_agg(json_build_object('name', extname, 'schema', nspname) ORDER BY e.oid), '[]')
		FROM pg_extension e JOIN pg_namespace s ON s.oid = e.extnamespace WHERE extname != 'plpgsql'),
	'clients', (SELECT count(*) FROM pg_stat_activity WHERE datid = d.oid AND pid != pg_backend_pid() AND application_name != 'docktrine-import'),
	'unreadable', (SELECT COALESCE(json_agg(nspname || '.' || relname ORDER BY nspname, relname), '[]') FROM ` + ownTables + `
		AND NOT (has_schema_privilege(s.oid, 'USAGE') AND has_table_privilege(c.oid, 'SELECT'))),
	'special', (SELECT COALESCE(json_agg(what ORDER BY what), '[]') FROM (
		SELECT 'the function ' || proname || ' in ' || lanname AS what FROM pg_proc p JOIN pg_language l ON l.oid = p.prolang JOIN pg_namespace s ON s.oid = p.pronamespace
			WHERE lanname NOT IN ('sql', 'plpgsql') AND ` + userSchemas + ` AND ` + own("pg_proc", "p.oid") + `
		UNION ALL SELECT 'the event trigger ' || evtname FROM pg_event_trigger t WHERE ` + own("pg_event_trigger", "t.oid") + `
		UNION ALL SELECT 'the foreign server ' || srvname FROM pg_foreign_server f WHERE ` + own("pg_foreign_server", "f.oid") + `
		UNION ALL SELECT 'the operator class ' || opcname FROM pg_opclass o JOIN pg_namespace s ON s.oid = o.opcnamespace
			WHERE ` + userSchemas + ` AND ` + own("pg_opclass", "o.oid") + `) special),
	'policy_roles', (SELECT COALESCE(json_agg(DISTINCT rolname), '[]') FROM pg_policy, unnest(polroles) AS r(id) JOIN pg_roles ON pg_roles.oid = r.id),
	'settings', (SELECT COALESCE(json_agg(DISTINCT split_part(setting, '=', 1)), '[]') FROM pg_db_role_setting, unnest(setconfig) AS setting
		WHERE setdatabase = d.oid AND setrole IN (0, (SELECT oid FROM pg_roles WHERE rolname = current_user))
			OR setdatabase = 0 AND setrole = (SELECT oid FROM pg_roles WHERE rolname = current_user)))
FROM pg_database d WHERE datname = current_database();
\else
SELECT '{"version": "' || current_setting('server_version') || '", "major": ' || current_setting('server_version_num')::int / 10000 || '}';
\endif
`

// countQuery has a line for each table, and one for each other kind. Only
// what a dump has: it leaves out indexes that aren't valid
var countQuery = `SELECT format('SELECT json_build_object(''kind'', ''rows'', ''schema'', %L::text, ''table'', %L::text, ''n'', count(*)) FROM ONLY %I.%I', nspname, relname, nspname, relname)
	FROM ` + ownTables + ` ORDER BY nspname, relname
\gexec
SELECT json_build_object('kind', kind, 'n', n) FROM (
	SELECT 'large objects' AS kind, count(*) AS n FROM pg_largeobject_metadata
	UNION ALL SELECT 'indexes', count(*) FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid JOIN pg_namespace s ON s.oid = c.relnamespace
		WHERE indisvalid AND ` + userSchemas + ` AND ` + own("pg_class", "i.indrelid") + `
	UNION ALL SELECT 'views', count(*) FROM pg_class c JOIN pg_namespace s ON s.oid = c.relnamespace WHERE relkind IN ('v', 'm') AND ` + userSchemas + ` AND ` + own("pg_class", "c.oid") + `
	UNION ALL SELECT 'sequences', count(*) FROM pg_class c JOIN pg_namespace s ON s.oid = c.relnamespace WHERE relkind = 'S' AND relpersistence != 't' AND ` + userSchemas + ` AND ` + own("pg_class", "c.oid") + `
	UNION ALL SELECT 'functions', count(*) FROM pg_proc p JOIN pg_namespace s ON s.oid = p.pronamespace WHERE ` + userSchemas + ` AND ` + own("pg_proc", "p.oid") + `
) others`

// Which files a helper finds in its /tmp. They go with it
const (
	servicesFile = "services"
	sourcePass   = "source.pass"
	targetPass   = "target.pass"
	importFiles  = "/tmp/"
)

func service(name string, lines ...[2]string) string {
	s := "[" + name + "]\n"
	for _, l := range lines {
		if l[1] != "" {
			s += l[0] + "=" + l[1] + "\n"
		}
	}
	return s
}

func passLine(password string) string {
	return "*:*:*:*:" + strings.NewReplacer(`\`, `\\`, `:`, `\:`).Replace(password) + "\n"
}

func importFile(name, data string) managed.File {
	return managed.File{Name: name, Data: data, Mode: 0o600, UID: uid, GID: uid}
}

func sourceFiles(from managed.ImportSource) []managed.File {
	root := ""
	if strings.HasPrefix(from.SSLMode, "verify-") {
		root = publicCAs
	}
	return []managed.File{importFile(sourcePass, passLine(from.Password)), importFile(servicesFile, service("source",
		[2]string{"host", from.Host}, [2]string{"port", strconv.Itoa(from.Port)}, [2]string{"user", from.User}, [2]string{"dbname", from.Database},
		[2]string{"passfile", importFiles + sourcePass}, [2]string{"sslmode", from.SSLMode}, [2]string{"sslrootcert", root},
		[2]string{"channel_binding", from.ChannelBinding}, [2]string{"options", from.Options},
		[2]string{"connect_timeout", "10"}, [2]string{"application_name", "docktrine-import"}))}
}

// importHelper runs a script as postgres, with nothing of the database but
// its second socket: the source's side doesn't get even that.
func importHelper(db managed.Spec, in managed.Instance, files []managed.File, script string, args ...string) managed.Helper {
	return managed.Helper{Stanza: in.Stanza, Image: db.Image, Files: files, Memory: helperMemory,
		Env: []string{"PGSERVICEFILE=" + importFiles + servicesFile, "PGDATA=/tmp/none"},
		Cmd: append([]string{"gosu", "postgres", "bash", "-uo", "pipefail", "-c", script, "import"}, args...)}
}

func reach(h managed.Helper, in managed.Instance, from managed.ImportSource) managed.Helper {
	if h.Network = from.Network; h.Network == "" {
		h.Network = in.Network
	}
	h.Binds = append(h.Binds, in.Tools+":"+toolsDir+":ro")
	return h
}

func (Driver) LookAtSource(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance, from managed.ImportSource) (*managed.SourceFacts, error) {
	if err := checkSource(from); err != nil {
		return nil, err
	}
	h := reach(importHelper(db, in, append(sourceFiles(from), importFile("look.sql", lookQuery)),
		`psql service=source -XAtqw -v ON_ERROR_STOP=1 -v VERBOSITY=terse -f /tmp/look.sql 2>/tmp/err && exit 0
echo "<<source: $(tr '\n' '\t' </tmp/err | cut -c1-3000)>>"; exit 1`), in, from)
	// It may run beside an operation
	h.Snapshot = true
	out, err := n.Helper(ctx, h)
	if err != nil {
		return nil, importTrouble(err)
	}
	f := &managed.SourceFacts{}
	if err := json.Unmarshal([]byte(out), f); err != nil {
		return nil, errors.New("couldn't read the answer of the source")
	}
	return f, nil
}

// importScript is both sides. Theirs are joined by a pipe, here or through
// Docktrine: the parts before and after the data first, each with its size,
// and then the data.
//
// $1 both, source or target; $2 compression; $3 bytes to leave free on the
// disk; $4 the database here
const importScript = `mode=$1 compress=$2 reserve=$3 name=$4
source_failed() { echo "<<source: $(tr '\n' '\t' </tmp/source.err | cut -c1-3000)>>" >&2; exit 1; }
target_failed() { echo "<<target: $(tr '\n' '\t' </tmp/target.err | cut -c1-3000)>>" >&2; exit 1; }

source_side() {
	# One moment for all of it, held open by a session that waits
	mkfifo /tmp/ask /tmp/answer
	psql service=source -XAtqw -v ON_ERROR_STOP=1 </tmp/ask >/tmp/answer 2>/tmp/source.err &
	exec 8>/tmp/ask 9</tmp/answer
	( trap '' PIPE; cat /tmp/hold.sql >&8 ) 2>/dev/null
	read -r snapshot <&9 && read -r before <&9 || source_failed
	dump() {
		pg_dump -w --snapshot="$snapshot" --format=custom --no-owner --no-privileges --no-publications --no-subscriptions \
			--no-security-labels --no-tablespaces --lock-wait-timeout=60s "$@" service=source 2>/tmp/source.err || source_failed
	}
	dump --section=pre-data --file=/tmp/pre.out
	dump --section=post-data --file=/tmp/post.out
	psql service=source -XAtqw -v ON_ERROR_STOP=1 -v snapshot="$snapshot" -f /tmp/count.sql >/tmp/counts 2>/tmp/source.err || source_failed
	sed 's/^/count /' /tmp/counts >&2
	for f in /tmp/pre.out /tmp/post.out; do stat -c %s $f; cat $f; done
	dump --section=data --compress=$compress
	# What a session did is only counted a moment after it
	sleep 1
	after=$(psql service=source -XAtqw -f /tmp/written.sql 2>/dev/null)
	[ "$after" = "$before" ] || echo written >&2
	exec 8>&-
}

target_side() {
	for f in /tmp/pre /tmp/post; do
		read -r size && head -c "$size" >$f && [ "$(stat -c %s $f)" = "$size" ] || exit 1
	done
	restore() { pg_restore -w --dbname=service=target --exit-on-error --no-owner --no-privileges "$@" 2>/tmp/target.err || target_failed; }
	# Extensions are the superuser's to make, in the schemas they had
	entry='^[0-9]+; [0-9]+ [0-9]+'
	pg_restore --list /tmp/pre >/tmp/list 2>/tmp/target.err || target_failed
	grep -E "$entry SCHEMA " /tmp/list >/tmp/schemas
	grep -vE "$entry (SCHEMA|EXTENSION|COMMENT - EXTENSION) " /tmp/list >/tmp/rest
	restore --use-list=/tmp/schemas /tmp/pre
	psql -XAtqw -h ` + runtimeDir + ` -U postgres -d "$name" -v ON_ERROR_STOP=1 -v VERBOSITY=terse -f /tmp/extensions.sql >/dev/null 2>/tmp/target.err || target_failed
	restore --use-list=/tmp/rest /tmp/pre
	restore
	restore --jobs=2 /tmp/post
	PGOPTIONS='-c client_min_messages=error' psql service=target -XAtqw -c ANALYZE >/dev/null 2>&1
	return 0
}

if [ $mode != source ]; then
	( while sleep 3; do
		if [ "$(df -B1 --output=avail ` + runtimeDir + ` | tail -n 1)" -lt "$reserve" ]; then touch /tmp/full; kill -9 -1; fi
	done ) >/dev/null 2>&1 </dev/null &
fi
case $mode in
both) source_side | target_side ;;
source) source_side ;;
target) target_side ;;
esac
code=$?
if [ -e /tmp/full ]; then echo "` + fullMark + `" >&2; fi
exit $code
`

// Whatever would cut the waiting session short, by the names this version has
const holdQuery = `SELECT set_config(name, '0', false) FROM pg_settings WHERE name IN ('statement_timeout', 'lock_timeout', 'idle_in_transaction_session_timeout', 'idle_session_timeout', 'transaction_timeout') \g /dev/null
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SELECT pg_export_snapshot();
`

const writtenQuery = `SELECT COALESCE(sum(n_tup_ins + n_tup_upd + n_tup_del), 0) FROM pg_catalog.pg_stat_user_tables;
`

func (d Driver) CopyDatabase(ctx context.Context, n, away managed.Node, db managed.Spec, in managed.Instance, from managed.ImportSource, name string, extensions []managed.SourceExtension, reserve int64) (counts []managed.Count, written bool, err error) {
	if err := checkSource(from); err != nil {
		return nil, false, err
	}
	if err := d.EndImport(ctx, n, in, name); err != nil {
		return nil, false, err
	}
	random := make([]byte, 24)
	if _, err := rand.Read(random); err != nil {
		return nil, false, err
	}
	password := hex.EncodeToString(random)
	v, err := verifier(password)
	if err != nil {
		return nil, false, err
	}
	turnOn, err := extensionScript(ctx, n, in, name, extensions)
	if err != nil {
		return nil, false, err
	}
	if _, err := sql(ctx, n, in, "BEGIN", "CREATE ROLE "+importRole+" LOGIN PASSWORD "+literal(v)+" IN ROLE "+ident(name),
		"ALTER ROLE "+importRole+" SET role = "+literal(name), "COMMENT ON ROLE "+importRole+" IS "+literal(importRoleMark), "COMMIT"); err != nil {
		return nil, false, err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if eerr := d.EndImport(ctx, n, in, name); eerr != nil && err == nil {
			err = fmt.Errorf("removing what the import signed in with: %w", eerr)
		}
	}()

	hold := holdQuery + writtenQuery
	// All of it at the moment that the dump is of
	count := `SELECT set_config(name, '0', false) FROM pg_settings WHERE name IN ('statement_timeout', 'lock_timeout', 'transaction_timeout') \g /dev/null
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET TRANSACTION SNAPSHOT :'snapshot';
SET LOCAL search_path = pg_catalog;
SET LOCAL row_security = off;
` + countQuery + ";\n"
	sources := append(sourceFiles(from), importFile("hold.sql", hold), importFile("written.sql", writtenQuery), importFile("count.sql", count))
	target := service("target", [2]string{"host", runtimeDir}, [2]string{"port", "5432"}, [2]string{"user", importRole}, [2]string{"dbname", name},
		[2]string{"passfile", importFiles + targetPass}, [2]string{"application_name", "docktrine-import"})
	targets := []managed.File{importFile(targetPass, passLine(password)), importFile("extensions.sql", turnOn)}
	left := strconv.FormatInt(reserve, 10)
	socket := in.Runtime + ":" + runtimeDir

	var out string
	if away == nil {
		for i := range sources {
			if sources[i].Name == servicesFile {
				sources[i].Data += target
			}
		}
		h := reach(importHelper(db, in, append(sources, targets...), importScript, "both", "0", left, name), in, from)
		h.Binds = append(h.Binds, socket)
		out, err = n.Helper(ctx, h)
	} else {
		// Compressed, as it goes over the network twice
		read := reach(importHelper(db, in, sources, importScript, "source", "1", "0", name), in, from)
		write := importHelper(db, in, append(targets, importFile(servicesFile, target)), importScript, "target", "0", left, name)
		write.Binds = []string{socket}
		out, err = away.Pipe(ctx, read, n, write)
	}
	if err != nil {
		return nil, false, importTrouble(err)
	}
	return parseCounts(out)
}

func parseCounts(out string) (counts []managed.Count, written bool, err error) {
	for _, line := range strings.Split(out, "\n") {
		data, ok := strings.CutPrefix(line, "count ")
		if !ok {
			written = written || line == "written"
			continue
		}
		var c managed.Count
		if err := json.Unmarshal([]byte(data), &c); err != nil {
			return nil, false, errors.New("couldn't read how many rows the source has")
		}
		counts = append(counts, c)
	}
	if len(counts) == 0 {
		return nil, false, errors.New("the source didn't say how many rows it has")
	}
	return counts, written, nil
}

func (Driver) CountDatabase(ctx context.Context, n managed.Node, in managed.Instance, name string) ([]managed.Count, error) {
	out, err := sqlIn(ctx, n, in, name, countQuery)
	if err != nil {
		return nil, err
	}
	counts := []managed.Count{}
	for _, line := range strings.Split(out, "\n") {
		var c managed.Count
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			return nil, errors.New("couldn't read how many rows were copied")
		}
		counts = append(counts, c)
	}
	return counts, nil
}

// extensionScript makes a source's extensions, the owner's where PostgreSQL
// lets it, as ChangeExtensions does.
func extensionScript(ctx context.Context, n managed.Node, in managed.Instance, name string, extensions []managed.SourceExtension) (string, error) {
	trusted, err := trustedExtensions(ctx, n, in)
	if err != nil {
		return "", err
	}
	script := "SET search_path = pg_catalog, pg_temp;\nBEGIN;\n"
	for _, x := range extensions {
		create := "CREATE EXTENSION IF NOT EXISTS " + ident(x.Name) + " SCHEMA " + ident(x.Schema) + " CASCADE;\n"
		if slices.Contains(trusted, x.Name) {
			create = "SET LOCAL ROLE " + ident(name) + ";\n" + create + "RESET ROLE;\n"
		}
		script += create
	}
	return script + "COMMIT;\n", nil
}

func trustedExtensions(ctx context.Context, n managed.Node, in managed.Instance) ([]string, error) {
	out, err := sql(ctx, n, in, `SELECT COALESCE(json_agg(DISTINCT name), '[]') FROM pg_available_extension_versions WHERE trusted`)
	if err != nil {
		return nil, err
	}
	var list []string
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return nil, fmt.Errorf("reading its answer: %w", err)
	}
	return list, nil
}

// EndImport first gives the owner whatever the role has: something in the
// source may have given up being the owner.
func (Driver) EndImport(ctx context.Context, n managed.Node, in managed.Instance, name string) error {
	out, err := sql(ctx, n, in, `SELECT (SELECT count(*) FROM pg_roles WHERE rolname = '`+importRole+`') || ' ' || (SELECT count(*) FROM pg_database WHERE datname = `+literal(name)+`)`)
	if err != nil || strings.HasPrefix(out, "0") {
		return err
	}
	if _, err := sql(ctx, n, in, "ALTER ROLE "+importRole+" NOLOGIN PASSWORD NULL",
		"SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity WHERE usename = '"+importRole+"'"); err != nil {
		return err
	}
	if strings.HasSuffix(out, "1") {
		if _, err := sqlIn(ctx, n, in, name, "REASSIGN OWNED BY "+importRole+" TO "+ident(name), "DROP OWNED BY "+importRole); err != nil {
			return err
		}
	}
	_, err = sql(ctx, n, in, "DROP ROLE "+importRole)
	return err
}

func (Driver) MarkImported(ctx context.Context, n managed.Node, in managed.Instance, name string, operation int64) error {
	_, err := sql(ctx, n, in, "COMMENT ON DATABASE "+ident(name)+" IS "+literal(importMark+strconv.FormatInt(operation, 10)))
	return err
}

var (
	sideFailed   = regexp.MustCompile(`(?s)<<(source|target): (.*?)>>`)
	troubleStart = regexp.MustCompile(`^.*?(?:ERROR|FATAL|error|fatal):\s+`)
	// Of psql and pg_dump: which address it tried, in front of why not
	connecting = regexp.MustCompile(`connection to server (?:at|on socket) "[^"]*"(?: \([^)]*\))?(?:, port \d+)? failed:\s*`)
)

// importTrouble is why a copy failed. The side that failed first counts:
// the other one's trouble is then only that the pipe broke.
func importTrouble(err error) error {
	text := err.Error()
	if strings.Contains(text, fullMark) {
		return managed.ErrDiskFull
	}
	said := map[string]string{}
	for _, m := range sideFailed.FindAllStringSubmatch(text, -1) {
		said[m[1]] = m[2]
	}
	source, broke := said["source"]
	if broke && strings.TrimSpace(source) != "" && !strings.Contains(source, "Broken pipe") {
		return fmt.Errorf("the source: %s", sourceTrouble(source))
	}
	if target := said["target"]; strings.Contains(target, "unrecognized parameter") {
		// PostgreSQL 16.16 and 18.7 mark every column with a parameter that
		// a minor version from before them copies along but doesn't know
		return fmt.Errorf("putting it in: %s, which a newer minor version made: upgrade this database to its newest one, then import again", sourceTrouble(target))
	} else if strings.TrimSpace(target) != "" {
		return fmt.Errorf("putting it in: %s", sourceTrouble(target))
	}
	if len(said) > 0 {
		return errors.New("the copy was cut short")
	}
	// Killed, it had only counted
	if strings.HasPrefix(text, "count {") {
		return errors.New("the copy was cut short: what copies it was killed, by someone or for lack of memory")
	}
	return err
}

// sourceTrouble is the first error in what one of PostgreSQL's tools said,
// without the rows that some come with (their DETAIL and CONTEXT).
func sourceTrouble(text string) string {
	lines := strings.FieldsFunc(text, func(r rune) bool { return r == '\t' || r == '\n' })
	// The server's own words, or else the tool's
	for _, mark := range []string{"ERROR:", "FATAL:", "error:", "fatal:"} {
		for _, l := range lines {
			if !strings.Contains(l, mark) {
				continue
			}
			l = connecting.ReplaceAllString(l, "")
			for troubleStart.MatchString(l) {
				l = troubleStart.ReplaceAllString(l, "")
			}
			return strings.TrimSpace(l)
		}
	}
	return "PostgreSQL's tools stopped without saying why"
}
