// Package postgres is the driver for PostgreSQL, in the official images.
package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/console"
	"github.com/Zeptile/docktrine/internal/managed"
)

const (
	configDir  = "/etc/docktrine"
	runtimeDir = "/run/docktrine"
	toolsDir   = "/opt/docktrine"
	snapshots  = "/snapshots"

	// postgres in the official Debian images
	user = "postgres"
	uid  = 999
)

// Images are pinned to a minor version, a Debian release and a digest (the
// index's, for every platform): a tag like postgres:18 moves to a new Debian
// now and then, whose C library can sort text differently, and that breaks
// indexes without a word.
var versions = []managed.Version{
	{Major: "19", Minor: "19.0", EndOfLife: date(2031, 11), Image: "postgres:19.0-trixie@sha256:a3b48114862b375a73475637947e96ac529f8833eb805f85e9b3c7257e5f03e8"},
	{Major: "18", Minor: "18.7", EndOfLife: date(2030, 11), Default: true, Image: "postgres:18.7-trixie@sha256:5bf055c7e002b432aea71501b03b09c53097f68e4456a87529efb48637fae579"},
	{Major: "17", Minor: "17.12", EndOfLife: date(2029, 11), Image: "postgres:17.12-trixie@sha256:00bac32e99d4924150fa2a55aa5ae7ef0cea493b04f9484af55219ca20152a57"},
	{Major: "16", Minor: "16.16", EndOfLife: date(2028, 11), Image: "postgres:16.16-trixie@sha256:8c56a5f8982cf54400049fdfa1887ac6c3894f9a3c2e1c96646a69a7b9751084"},
	{Major: "15", Minor: "15.20", EndOfLife: date(2027, 11), Image: "postgres:15.20-trixie@sha256:dc4093953f104054d485ef4829eb20b7e72d7aec8851de75408333d4002f9dcd"},
}

func date(year int, month time.Month) time.Time {
	return time.Date(year, month, 1, 0, 0, 0, 0, time.UTC)
}

type Driver struct{}

func New() Driver { return Driver{} }

func (Driver) Versions() []managed.Version { return versions }

func major(version string) int {
	n, _ := strconv.Atoi(version)
	return n
}

// dataMount is where the image declares its volume. Anywhere else, and
// Docker adds an anonymous one there.
func dataMount(version string) string {
	if major(version) >= 18 {
		return "/var/lib/postgresql"
	}
	return "/var/lib/postgresql/data"
}

// dataDir is the image's own PGDATA.
func dataDir(version string) string {
	if major(version) >= 18 {
		return "/var/lib/postgresql/" + version + "/docker"
	}
	return "/var/lib/postgresql/data"
}

func binds(db managed.Spec, in managed.Instance) []string {
	return []string{
		in.Data + ":" + dataMount(db.Version),
		in.Config + ":" + configDir + ":ro",
		in.Runtime + ":" + runtimeDir,
		in.Tools + ":" + toolsDir + ":ro",
		in.Snapshots + ":" + snapshots,
	}
}

func (Driver) Container(db managed.Spec, in managed.Instance) managed.Container {
	return managed.Container{
		Image: db.Image,
		User:  user,
		// A second socket, for the helpers that take snapshots. Not in the
		// config: another server started with that, to try it, would take
		// the socket away from this one
		Cmd: []string{"postgres", "-c", "config_file=" + configDir + "/postgresql.conf",
			"-c", "unix_socket_directories=/var/run/postgresql," + runtimeDir},
		Env:   []string{"PGDATA=" + dataDir(db.Version)},
		Binds: binds(db, in),
		Hosts: hosts(in),
		// Parallel queries share memory here; Docker's 64 MB is too little
		ShmSize:     int64(max(db.MemoryMB/4, 128)) << 20,
		StopTimeout: 2 * time.Minute,
	}
}

// tuning is what depends on the memory, all in MB but the connections.
type tuning struct {
	sharedBuffers, effectiveCache, maintenance, workMem, maxWAL int
	connections                                                 int
}

func tune(memoryMB int) tuning {
	t := tuning{
		sharedBuffers:  memoryMB / 4,
		effectiveCache: memoryMB * 3 / 4,
		maintenance:    min(max(memoryMB/16, 32), 2048),
		maxWAL:         1024,
		connections:    100,
	}
	switch {
	case memoryMB < 1024:
		t.connections = 50
	case memoryMB >= 8192:
		t.connections, t.maxWAL = 200, 4096
	case memoryMB >= 4096:
		t.connections, t.maxWAL = 200, 2048
	}
	// A query can use it several times over
	t.workMem = max((memoryMB-t.sharedBuffers)/(t.connections*3), 1)
	return t
}

// DiskMB: the log grows to max_wal_size between checkpoints, and a snapshot
// is about as large as the data, for which a gigabyte is a start.
func (Driver) DiskMB(memoryMB int) int {
	return tune(memoryMB).maxWAL + 2*1024
}

// Files are the config, outside the data directory: pg_hba.conf there isn't
// replicated, and a restore would bring back an old one.
func (Driver) Files(db managed.Spec, in managed.Instance) []managed.File {
	t := tune(db.MemoryMB)
	var b strings.Builder
	set := func(name string, value any) { fmt.Fprintf(&b, "%s = '%v'\n", name, value) }
	b.WriteString("# Written by Docktrine: changes here are lost\n")
	set("cluster_name", db.Name)
	set("data_directory", dataDir(db.Version))
	set("hba_file", configDir+"/pg_hba.conf")
	set("ident_file", configDir+"/pg_ident.conf")
	set("listen_addresses", "*")
	set("port", 5432)
	set("password_encryption", "scram-sha-256")
	if major(db.Version) >= 17 {
		// It would win over this file
		set("allow_alter_system", "off")
	}
	set("timezone", "Etc/UTC")
	set("log_timezone", "Etc/UTC")
	set("default_text_search_config", "pg_catalog.english")

	b.WriteString("\n# By its memory\n")
	set("max_connections", t.connections)
	set("shared_buffers", fmt.Sprintf("%dMB", t.sharedBuffers))
	set("effective_cache_size", fmt.Sprintf("%dMB", t.effectiveCache))
	set("maintenance_work_mem", fmt.Sprintf("%dMB", t.maintenance))
	set("work_mem", fmt.Sprintf("%dMB", t.workMem))
	set("max_wal_size", fmt.Sprintf("%dMB", t.maxWAL))

	b.WriteString("\n# For snapshots, replicas and monitoring: each takes a restart to change,\n" +
		"# so they are on from the start. Until there are snapshots the command does\n" +
		"# nothing, which throws the log away: an empty one would keep it forever\n")
	set("wal_level", "replica")
	set("archive_mode", "on")
	set("archive_command", archiveCommand)
	// So that a quiet database can be restored to a minute ago as well
	set("archive_timeout", "60s")
	set("wal_log_hints", "on")
	set("max_wal_senders", 10)
	set("max_replication_slots", 10)
	set("hot_standby", "on")
	// Without a limit a replica that is gone fills the disk with its log
	set("max_slot_wal_keep_size", fmt.Sprintf("%dMB", leastKept>>20))
	b.WriteString("include_if_exists '" + keepConf + "'\n")
	set("shared_preload_libraries", "pg_stat_statements")

	b.WriteString("\n# What someone changed, last so that it counts\ninclude 'settings.conf'\n")
	b.WriteString("\n# On a replica, where its primary is\ninclude_if_exists '" + replicaConf + "'\n")

	hba := `# Written by Docktrine: changes here are lost
# The superuser only signs in inside the container, and has no password. The
# next line is for imports, whose helper has a socket but not the network
local all postgres peer
local all all scram-sha-256
host  all postgres all reject
host  replication all all scram-sha-256
host  all all all scram-sha-256
`
	file := func(name, data string) managed.File {
		return managed.File{Name: name, Data: data, Mode: 0o640, UID: 0, GID: uid}
	}
	return []managed.File{file("postgresql.conf", b.String()), file("pg_hba.conf", hba), file("pg_ident.conf", ""), file("settings.conf", settingsFile(db.Settings)), file(replicaConf, replicaFile(db, in))}
}

func helper(db managed.Spec, in managed.Instance, script string) managed.Helper {
	return managed.Helper{Stanza: in.Stanza, Image: db.Image, Binds: binds(db, in),
		Env: []string{"PGDATA=" + dataDir(db.Version)}, Cmd: []string{"sh", "-euc", script}}
}

func (Driver) Prepare(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance) error {
	_, err := n.Helper(ctx, helper(db, in, `for d in `+runtimeDir+` `+snapshots+`; do chown postgres:postgres $d; chmod 700 $d; done`))
	return err
}

// Init runs initdb itself, instead of leaving it to the image's entrypoint.
// That one takes a directory where initdb was cut short for a finished
// cluster, and it wants a password for the superuser.
func (Driver) Init(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance) error {
	_, err := n.Helper(ctx, helper(db, in, `mkdir -p "$PGDATA"
find "$PGDATA" -mindepth 1 -delete
chown -R postgres:postgres `+dataMount(db.Version)+`
chmod 700 "$PGDATA"
exec gosu postgres initdb --username=postgres --data-checksums --encoding=UTF8 --locale=en_US.utf8 \
	--auth-local=peer --auth-host=scram-sha-256 >/dev/null`))
	return err
}

// An app's two roles are its database's name and _a or _b (LoginRole).
const healthQuery = `SELECT json_build_object(
	'version', split_part(current_setting('server_version'), ' ', 1),
	'primary', NOT pg_is_in_recovery(),
	'started_at', pg_postmaster_start_time(),
	'size_bytes', (SELECT sum(pg_database_size(oid)) FROM pg_database),
	'connections', (SELECT count(*) FROM pg_stat_activity WHERE backend_type = 'client backend' AND pid != pg_backend_pid()),
	'max_connections', current_setting('max_connections')::int,
	'apps', (SELECT COALESCE(json_object_agg(name, n), '{}') FROM (
		SELECT left(r.rolname, -2) AS name, count(*) AS n FROM pg_stat_activity a JOIN pg_roles r ON r.oid = a.usesysid
		WHERE shobj_description(r.oid, 'pg_authid') = '` + owned + `' GROUP BY 1) apps))`

func (Driver) Health(ctx context.Context, n managed.Node, in managed.Instance) (*managed.Health, error) {
	out, err := n.Exec(ctx, in.Container, user, append(psql("postgres"), "-c", healthQuery)...)
	if err != nil {
		return nil, err
	}
	h := &managed.Health{}
	if err := json.Unmarshal([]byte(out), h); err != nil {
		return nil, fmt.Errorf("reading its answer: %w", err)
	}
	h.StartedAt = h.StartedAt.UTC()
	return h, nil
}

// Console is psql, whose prompt says which server it is on. Neither it nor
// its pager keeps a history: that would be in the data volume, with the
// passwords typed in it.
func (Driver) Console(db managed.Spec) console.Command {
	return console.Command{User: user, Env: []string{"PSQL_HISTORY=/dev/null", "LESSHISTFILE=-"},
		Cmd: []string{"psql", "-X", "-d", "postgres", "-v", "PROMPT1=" + db.Name + ":%/%R%x%# ", "-v", "PROMPT2=" + db.Name + ":%/%R%x%# "}}
}
