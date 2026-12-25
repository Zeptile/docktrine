package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/managed"
)

// Read replicas (docs/roadmap/managed-databases.md#replication), by
// PostgreSQL's own streaming. Each has a slot on the primary, which keeps the
// log for it, and a role of its own: removing the one shuts out only that
// replica, and nobody has to keep a password.

const (
	// What makes a server follow another, and how. Empty on a primary
	replicaConf = "replica.conf"
	replicaPass = "replica.pass"
	// How much of the log is kept for replicas. Only on a primary
	keepConf = "keep.conf"
	// Fetches the log from S3 when it has something in it, as archiveScript
	fetchScript  = "replica-get.sh"
	fetchCommand = "if [ -s " + configDir + "/" + fetchScript + ` ]; then exec sh ` + configDir + "/" + fetchScript + ` "%f" "%p"; fi; exit 1`

	slotPrefix    = "docktrine_"
	replicaPrefix = "docktrine_replica_"
	// Until there are replicas, and at least
	leastKept = 1 << 30
)

func slotName(number int) string    { return slotPrefix + strconv.Itoa(number) }
func replicaRole(number int) string { return replicaPrefix + strconv.Itoa(number) }

func isReplicaRole(name string) bool {
	_, err := strconv.Atoi(strings.TrimPrefix(name, replicaPrefix))
	return strings.HasPrefix(name, replicaPrefix) && err == nil
}

// conninfo is how a replica reaches its primary. The password is in a file.
//
// The timeout is for the primary's end of the connection: with a node that
// froze, its process there waits to write to it for a quarter of an hour, in
// which no checkpoint ends as that waits for the slot, and the log grows past
// any limit. wal_sender_timeout doesn't help then. For every connection it
// would also cut off apps that are slow to read.
func conninfo(in managed.Instance) string {
	return fmt.Sprintf("host=%s port=%d user=%s passfile=%s application_name=%s sslmode=disable connect_timeout=10 options=-ctcp_user_timeout=60000",
		in.Upstream.Host, in.Upstream.Port, replicaRole(in.Number), configDir+"/"+replicaPass, slotName(in.Number))
}

// followed are the settings a replica needs as much of as its primary has,
// or it doesn't start. All are numbers, whose own values are Docktrine's or
// PostgreSQL's.
func followed(db managed.Spec) map[string]int {
	return map[string]int{"max_connections": tune(db.MemoryMB).connections, "max_worker_processes": 8, "max_wal_senders": 10,
		"max_prepared_transactions": 0, "max_locks_per_transaction": 64}
}

func replicaFile(db managed.Spec, in managed.Instance) string {
	if in.Upstream == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("# Written by Docktrine: changes here are lost\n")
	fmt.Fprintf(&b, "primary_conninfo = '%s'\nprimary_slot_name = '%s'\nrestore_command = '%s'\n", conninfo(in), slotName(in.Number), fetchCommand)
	own := followed(db)
	for _, name := range slices.Sorted(maps.Keys(own)) {
		value := own[name]
		if s, ok := db.Settings[name]; ok {
			n, err := strconv.Atoi(s)
			if err != nil {
				continue // Written in some other way: PostgreSQL reads it
			}
			value = n
		}
		if in.Least[name] > value {
			fmt.Fprintf(&b, "# What the primary had, which counts until its log says otherwise\n%s = %d\n", name, in.Least[name])
		}
	}
	return b.String()
}

func (Driver) AllowReplica(ctx context.Context, n managed.Node, in managed.Instance, number int, password string) error {
	v, err := verifier(password)
	if err != nil {
		return err
	}
	role, slot := replicaRole(number), slotName(number)
	if err := dropSlot(ctx, n, in, slot); err != nil {
		return err
	}
	there, err := sql(ctx, n, in, "SELECT count(*) FROM pg_roles WHERE rolname = "+literal(role))
	if err != nil {
		return err
	}
	statements := []string{}
	if there == "0" {
		statements = append(statements, "CREATE ROLE "+ident(role))
	}
	_, err = sql(ctx, n, in, append(statements, "ALTER ROLE "+ident(role)+" LOGIN REPLICATION PASSWORD "+literal(v),
		"SELECT pg_create_physical_replication_slot("+literal(slot)+", true)\n\\g /dev/null\nSELECT")...)
	return err
}

// dropSlot ends who uses a slot first: it can't be dropped before that. A
// replica that is still there connects again at once, so it may take a few
// tries.
func dropSlot(ctx context.Context, n managed.Node, in managed.Instance, slot string) error {
	for tries := 0; ; tries++ {
		left, err := sql(ctx, n, in,
			"SELECT pg_terminate_backend(active_pid, 5000) FROM pg_replication_slots WHERE active_pid IS NOT NULL AND slot_name = "+literal(slot)+"\n\\g /dev/null\nSELECT",
			"SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots WHERE NOT active AND slot_name = "+literal(slot)+"\n\\g /dev/null\nSELECT",
			"SELECT count(*) FROM pg_replication_slots WHERE slot_name = "+literal(slot))
		if err == nil && left == "0" {
			return nil
		}
		if tries == 10 {
			if err == nil {
				err = errors.New("the replica keeps connecting")
			}
			return fmt.Errorf("letting go of the log that was kept for it: %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func (Driver) ForgetReplicas(ctx context.Context, n managed.Node, in managed.Instance, keep []int) ([]int, error) {
	out, err := sql(ctx, n, in, `SELECT COALESCE(json_agg(DISTINCT name), '[]') FROM (
		SELECT slot_name::text AS name FROM pg_replication_slots WHERE slot_type = 'physical' AND slot_name ~ '^`+slotPrefix+`[0-9]+$'
		UNION ALL SELECT rolname FROM pg_roles WHERE rolname ~ '^`+replicaPrefix+`[0-9]+$') x`)
	if err != nil {
		return nil, err
	}
	var names []string
	if err := json.Unmarshal([]byte(out), &names); err != nil {
		return nil, fmt.Errorf("reading its answer: %w", err)
	}
	gone := []int{}
	for _, name := range names {
		number, _ := strconv.Atoi(name[strings.LastIndex(name, "_")+1:])
		if !slices.Contains(keep, number) && !slices.Contains(gone, number) {
			gone = append(gone, number)
		}
	}
	slices.Sort(gone)
	for _, number := range gone {
		role := replicaRole(number)
		// The role first, so that it can't connect again
		if _, err := sql(ctx, n, in, `SELECT format('ALTER ROLE %I NOLOGIN PASSWORD NULL', rolname) FROM pg_roles WHERE rolname = `+literal(role)+"\n\\gexec\nSELECT"); err != nil {
			return nil, err
		}
		if err := dropSlot(ctx, n, in, slotName(number)); err != nil {
			return nil, err
		}
		if _, err := sql(ctx, n, in, "DROP ROLE IF EXISTS "+ident(role)); err != nil {
			return nil, err
		}
	}
	return gone, nil
}

func keepFile(bytes int64) string {
	return fmt.Sprintf("# Written by Docktrine: changes here are lost\nmax_slot_wal_keep_size = '%dMB'\n", max(bytes, leastKept)>>20)
}

func (d Driver) KeepLog(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance, bytes int64) error {
	if err := n.WriteFiles(ctx, in.Config, []managed.File{configFile(keepConf, keepFile(bytes))}); err != nil {
		return fmt.Errorf("writing its config: %w", err)
	}
	return d.Reload(ctx, n, in, nil)
}

func (Driver) KeepAgain(ctx context.Context, n managed.Node, in managed.Instance, number int) error {
	slot := slotName(number)
	if err := dropSlot(ctx, n, in, slot); err != nil {
		return err
	}
	_, err := sql(ctx, n, in, "SELECT pg_create_physical_replication_slot("+literal(slot)+", true)\n\\g /dev/null\nSELECT",
		// What was kept goes at a checkpoint
		"CHECKPOINT")
	return err
}

// SetUpReplica: libpq only takes a password from a file that nobody else on
// the system can read.
func (Driver) SetUpReplica(ctx context.Context, n managed.Node, in managed.Instance, password string) error {
	err := n.WriteFiles(ctx, in.Config, []managed.File{{Name: replicaPass, Data: "*:*:*:" + replicaRole(in.Number) + ":" + password + "\n", Mode: 0o600, UID: uid, GID: uid}})
	if err != nil {
		return fmt.Errorf("writing what it signs in with: %w", err)
	}
	return nil
}

// $1 bytes to leave free, $2 the directory of the data volume, $3 how to
// connect, $4 the slot. The slot keeps the log while it's copied, and has it
// from there on.
const copyScript = `reserve=$1 volume=$2
trap '[ ! -e /tmp/full ] || echo "` + fullMark + `" >&2' EXIT
rm -rf ` + runtimeDir + `/spool ` + runtimeDir + `/lock
mkdir -p "$PGDATA"
find "$PGDATA" -mindepth 1 -delete
chown -R postgres:postgres $volume
chmod 700 "$PGDATA"
# Only now: what was there counts as free
( while :; do
	if [ "$(df -B1 --output=avail $volume | tail -n 1)" -lt "$reserve" ]; then touch /tmp/full; kill -9 -1; fi
	sleep 1
done ) &
gosu postgres pg_basebackup -d "$3" -D "$PGDATA" -X stream -S "$4" --checkpoint=fast --no-password >/tmp/log 2>&1 || {
	grep -v '^pg_basebackup: removing' /tmp/log | tail -n 5 >&2
	exit 1
}
# It would win over the config
sed -i -E '/^(restore_command|recovery_target|archive_mode|primary_)/d' "$PGDATA/postgresql.auto.conf"
gosu postgres touch "$PGDATA/standby.signal"
sync -f "$PGDATA"
`

func (Driver) CopyPrimary(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance, reserve int64) error {
	h := helper(db, in, copyScript)
	h.Cmd = append(h.Cmd, "sh", strconv.FormatInt(reserve, 10), dataMount(db.Version), conninfo(in), slotName(in.Number))
	h.Network, h.Hosts, h.Memory = in.Network, hosts(in), helperMemory
	_, err := n.Helper(ctx, h)
	if err != nil && strings.Contains(err.Error(), fullMark) {
		return managed.ErrDiskFull
	}
	return err
}

func hosts(in managed.Instance) []string {
	if in.Upstream == nil {
		return nil
	}
	return []string{in.Upstream.Host + ":" + in.Upstream.Address}
}

func (Driver) CopyProgress(ctx context.Context, n managed.Node, in managed.Instance) (done, total int64, err error) {
	out, err := sql(ctx, n, in, "SELECT COALESCE(max(backup_streamed), 0) || ' ' || COALESCE(max(backup_total), 0) FROM pg_stat_progress_basebackup")
	if err != nil {
		return 0, 0, err
	}
	_, err = fmt.Sscan(out, &done, &total)
	return done, total, err
}

// ReplicaS3 leaves out the histories of other timelines: after a restore was
// undone S3 has one that nobody follows, which a replica would try to. Its
// primary tells it about its own.
func (Driver) ReplicaS3(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance, s3 *managed.S3) error {
	conf, ca, script := "", "", ""
	if s3 != nil {
		conf, ca = s3File(db, in, *s3), s3.CACert
		// PostgreSQL ends when the command can't be run at all
		script = `# Written by Docktrine. Empty without S3
case $1 in *.history) exit 1;; esac
` + backrest(in, s3Conf, `archive-get "$1" "$2"`) + ` || exit 1
`
	}
	if err := n.WriteFiles(ctx, in.Config, []managed.File{configFile(s3CA, ca), configFile(s3Conf, conf), configFile(fetchScript, script)}); err != nil {
		return fmt.Errorf("writing the config for S3: %w", err)
	}
	return nil
}

func (Driver) Least(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance) (map[string]int, error) {
	out, err := n.Helper(ctx, helper(db, in, `[ -f "$PGDATA/standby.signal" ] || { echo "its data isn't a replica's, so it isn't started" >&2; exit 1; }
gosu postgres pg_controldata`))
	if err != nil {
		return nil, fmt.Errorf("reading what its primary had: %w", err)
	}
	least := map[string]int{}
	for _, line := range strings.Split(out, "\n") {
		name, value, _ := strings.Cut(line, " setting:")
		if name == "max_prepared_xacts" {
			name = "max_prepared_transactions"
		}
		if name == "max_locks_per_xact" {
			name = "max_locks_per_transaction"
		}
		if _, ok := followed(db)[name]; !ok {
			continue
		}
		if least[name], err = strconv.Atoi(strings.TrimSpace(value)); err != nil {
			return nil, fmt.Errorf("reading what its primary had: %w", err)
		}
	}
	if len(least) != len(followed(db)) {
		return nil, errors.New("couldn't read what its primary had")
	}
	return least, nil
}

const followingQuery = `SELECT json_build_object(
	'end', (pg_current_wal_lsn() - '0/0')::bigint,
	'timeline', ` + timelineQuery + `, 'fork', ` + forkQuery + `,
	'limit', pg_size_bytes(current_setting('max_slot_wal_keep_size')),
	'allowed', (SELECT COALESCE(json_agg(DISTINCT substring(name, '[0-9]+$')::int), '[]') FROM (
		SELECT slot_name::text AS name FROM pg_replication_slots WHERE slot_type = 'physical' AND slot_name ~ '^` + slotPrefix + `[0-9]+$'
		UNION ALL SELECT rolname FROM pg_roles WHERE rolname ~ '^` + replicaPrefix + `[0-9]+$') x),
	'replicas', (SELECT COALESCE(json_agg(json_build_object(
			'number', substring(slot_name, '[0-9]+$')::int,
			'streaming', COALESCE(r.state = 'streaming' AND r.application_name = slot_name, false),
			'lost', s.wal_status = 'lost' OR s.restart_lsn IS NULL,
			'held', COALESCE((pg_current_wal_lsn() - s.restart_lsn)::bigint, 0),
			'replayed', COALESCE((r.replay_lsn - '0/0')::bigint, 0),
			'delay', COALESCE(extract(epoch FROM r.replay_lag), 0))), '[]')
		FROM pg_replication_slots s LEFT JOIN pg_stat_replication r ON r.pid = s.active_pid
		WHERE s.slot_type = 'physical' AND s.slot_name ~ '^` + slotPrefix + `[0-9]+$'))`

// ReplicaURL: a transaction that would write is refused, wherever the name
// leads to.
func (d Driver) ReplicaURL(host string, port int, database, role, password string) string {
	return d.URL(host, port, database, role, password) + "&options=-c%20default_transaction_read_only%3Don"
}

func (Driver) Following(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance) (*managed.Following, error) {
	out, err := n.Exec(ctx, in.Container, user, append([]string{"sh", "-c", `df -B1 --output=avail,size ` + dataMount(db.Version) + ` | tail -n 1; exec "$@"`, "sh"},
		append(psql("postgres"), "-c", followingQuery)...)...)
	if err != nil {
		return nil, err
	}
	return parseFollowing(out)
}

func parseFollowing(out string) (*managed.Following, error) {
	disk, answer, _ := strings.Cut(out, "\n")
	f := &managed.Following{}
	if _, err := fmt.Sscan(disk, &f.Disk.Free, &f.Disk.Total); err != nil {
		return nil, fmt.Errorf("reading how much room there is: %w", err)
	}
	var got struct {
		End, Limit, Fork int64
		Timeline         int
		Allowed          []int
		Replicas         []struct {
			Number          int
			Streaming, Lost bool
			Held, Replayed  int64
			Delay           float64
		}
	}
	if err := json.Unmarshal([]byte(answer), &got); err != nil {
		return nil, fmt.Errorf("reading its answer: %w", err)
	}
	f.End, f.Limit, f.Allowed, f.Timeline, f.Fork = got.End, got.Limit, got.Allowed, got.Timeline, got.Fork
	for _, r := range got.Replicas {
		f.Replicas = append(f.Replicas, managed.Follower{Number: r.Number, Streaming: r.Streaming, Lost: r.Lost, Held: r.Held,
			Replayed: r.Replayed, Delay: time.Duration(r.Delay * float64(time.Second))})
	}
	return f, nil
}

func (Driver) Replayed(ctx context.Context, n managed.Node, in managed.Instance) (*managed.Replayed, error) {
	// Those that sign in go through the primary's roles, which are its own
	// here, but nobody ends who is connected already
	out, err := sql(ctx, n, in, `SELECT pg_terminate_backend(a.pid) FROM pg_stat_activity a LEFT JOIN pg_roles r ON r.oid = a.usesysid
		WHERE a.backend_type = 'client backend' AND a.usesysid IS NOT NULL AND NOT COALESCE(r.rolcanlogin, false)
\g /dev/null
SELECT json_build_object('to', COALESCE((pg_last_wal_replay_lsn() - '0/0')::bigint, 0),
		'received', GREATEST(COALESCE((pg_last_wal_receive_lsn() - '0/0')::bigint, 0), COALESCE((pg_last_wal_replay_lsn() - '0/0')::bigint, 0)),
		'timeline', (SELECT timeline_id FROM pg_control_checkpoint()),
		'streaming', EXISTS (SELECT 1 FROM pg_stat_wal_receiver WHERE status = 'streaming'),
		'restart', pg_get_wal_replay_pause_state() = 'paused' OR EXISTS (SELECT 1 FROM pg_settings WHERE pending_restart))`)
	if err != nil {
		return nil, err
	}
	r := &managed.Replayed{}
	if err := json.Unmarshal([]byte(out), r); err != nil {
		return nil, fmt.Errorf("reading its answer: %w", err)
	}
	return r, nil
}
