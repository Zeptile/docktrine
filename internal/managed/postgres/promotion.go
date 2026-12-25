package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/managed"
)

// Promotion (docs/roadmap/managed-databases.md#promotion). What tells a
// replica's data from a primary's is standby.signal: PostgreSQL itself
// removes it when it's promoted, and Least refuses data without one.

// How long PostgreSQL gets to stop following. It replays what it has first
const promoteWait = 5 * time.Minute

func (d Driver) PreparePromotion(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance, to managed.Places, followers []int) error {
	// What is there is from when it was the primary before. Its log has a
	// hole since, which nothing would know of
	if _, err := n.Helper(ctx, helper(db, in, `[ -f "$PGDATA/standby.signal" ] || { echo "its data isn't a replica's" >&2; exit 1; }
rm -rf `+snapshots+`/archive `+snapshots+`/backup
chown postgres:postgres `+snapshots+`; chmod 700 `+snapshots)); err != nil {
		return err
	}
	if err := d.SetUpSnapshots(ctx, n, db, in, to); err != nil {
		return err
	}
	for _, number := range followers {
		slot := literal(slotName(number))
		if _, err := sql(ctx, n, in, "SELECT pg_create_physical_replication_slot("+slot+", true) WHERE NOT EXISTS (SELECT 1 FROM pg_replication_slots WHERE slot_name = "+slot+")\n\\g /dev/null\nSELECT"); err != nil {
			return fmt.Errorf("keeping its log for the replicas: %w", err)
		}
	}
	return nil
}

// noPlaces turns archiving off, and leaves none of S3's keys behind.
func noPlaces() []managed.File {
	return []managed.File{configFile(archiveScript, ""), configFile(backrestConf, ""), configFile(nodeConf, "")}
}

func (Driver) CancelPromotion(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance) error {
	if err := n.WriteFiles(ctx, in.Config, noPlaces()); err != nil {
		return err
	}
	// It would keep its log for them for good
	_, err := sql(ctx, n, in, "SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots WHERE pg_is_in_recovery() AND NOT active AND slot_name ~ '^"+slotPrefix+"[0-9]+$'\n\\g /dev/null\nSELECT")
	return err
}

func (Driver) Ended(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance) (at int64, clean bool, err error) {
	out, err := n.Helper(ctx, helper(db, in, `gosu postgres pg_controldata`))
	if err != nil {
		return 0, false, fmt.Errorf("reading where its log ends: %w", err)
	}
	return parseEnded(out)
}

func parseEnded(out string) (at int64, clean bool, err error) {
	for line := range strings.SplitSeq(out, "\n") {
		name, value, _ := strings.Cut(line, ":")
		switch value = strings.TrimSpace(value); name {
		case "Database cluster state":
			clean = value == "shut down"
		case "Latest checkpoint location":
			if at, err = parseLSN(value); err != nil {
				return 0, false, err
			}
		}
	}
	if at == 0 {
		return 0, false, errors.New("couldn't read where its log ends")
	}
	return at, clean, nil
}

func parseLSN(s string) (int64, error) {
	high, low, ok := strings.Cut(s, "/")
	h, herr := strconv.ParseUint(high, 16, 32)
	l, lerr := strconv.ParseUint(low, 16, 32)
	if !ok || herr != nil || lerr != nil {
		return 0, fmt.Errorf("%q isn't a place in the log", s)
	}
	return int64(h<<32 | l), nil
}

const (
	timelineQuery = `('x' || left(pg_walfile_name(pg_current_wal_lsn()), 8))::bit(32)::int`
	// Where the timeline began, from the last line of its history; nothing on
	// the first one
	forkQuery = `COALESCE(((regexp_match(pg_read_file('pg_wal/' || left(pg_walfile_name(pg_current_wal_lsn()), 8) || '.history', true),
		'\t([0-9A-F]+/[0-9A-F]+)\t[^\n]*\s*$'))[1]::pg_lsn - '0/0')::bigint, 0)`
)

func (Driver) Promote(ctx context.Context, n managed.Node, in managed.Instance, epoch int) (*managed.Promoted, error) {
	recovering, err := sql(ctx, n, in, "SELECT pg_is_in_recovery()")
	if err != nil {
		return nil, err
	}
	if recovering == "t" {
		// It takes the first timeline after its own that has no history. A
		// restore that was undone has used some it doesn't know of, and S3
		// may have their log
		if _, err := n.Exec(ctx, in.Container, user, "sh", "-euc", `cd "$PGDATA/pg_wal"
now=$((0x$(psql -XAtq -d postgres -c "SELECT lpad(to_hex(GREATEST(timeline_id, COALESCE((SELECT received_tli FROM pg_stat_wal_receiver), 0))), 8, '0') FROM pg_control_checkpoint()")))
for i in $(seq $((now + 1)) "$1"); do
	f=$(printf '%08X.history' $i)
	[ -e $f ] || echo '# in use' >$f
done`, "sh", strconv.Itoa(epoch)); err != nil {
			return nil, fmt.Errorf("looking for a timeline that wasn't used: %w", err)
		}
		if _, err := sql(ctx, n, in, "SELECT pg_promote(false)\n\\g /dev/null\nSELECT"); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, promoteWait)
	defer cancel()
	for {
		var out string
		if out, err = sql(ctx, n, in, "SELECT CASE WHEN pg_is_in_recovery() THEN '' ELSE 'out' END"); err == nil && out == "out" {
			break
		}
		select {
		case <-ctx.Done():
			return nil, errors.New("it still follows, long after it was told not to")
		case <-time.After(200 * time.Millisecond):
		}
	}
	out, err := sql(ctx, n, in, "SELECT json_build_object('timeline', "+timelineQuery+", 'at', "+forkQuery+")")
	if err != nil {
		return nil, err
	}
	p := &managed.Promoted{}
	if err := json.Unmarshal([]byte(out), p); err != nil || p.Timeline < 1 {
		return nil, errors.New("couldn't read where its log goes on")
	}
	return p, nil
}

func (Driver) Demote(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance) error {
	if err := n.WriteFiles(ctx, in.Config, append(noPlaces(), configFile(keepConf, ""))); err != nil {
		return err
	}
	// The slots are its old replicas': nobody would ever take what they keep
	_, err := n.Helper(ctx, helper(db, in, `rm -rf `+runtimeDir+`/spool `+runtimeDir+`/lock "$PGDATA"/pg_replslot/`+slotPrefix+`[0-9]*
[ ! -f "$PGDATA/postgresql.auto.conf" ] || sed -i -E '/^(restore_command|recovery_target|archive_mode|primary_)/d' "$PGDATA/postgresql.auto.conf"
gosu postgres touch "$PGDATA/standby.signal"
sync -f "$PGDATA"`))
	return err
}

func (Driver) Readmit(ctx context.Context, n managed.Node, in managed.Instance, number int, password string) error {
	v, err := verifier(password)
	if err != nil {
		return err
	}
	role := replicaRole(number)
	there, err := sql(ctx, n, in, "SELECT (SELECT count(*) FROM pg_roles WHERE rolname = "+literal(role)+") || ' ' || (SELECT count(*) FROM pg_replication_slots WHERE slot_name = "+literal(slotName(number))+")")
	if err != nil {
		return err
	}
	roles, slots, _ := strings.Cut(there, " ")
	if slots == "0" {
		return errors.New("the new primary didn't keep its log for it")
	}
	statements := []string{}
	if roles == "0" {
		statements = append(statements, "CREATE ROLE "+ident(role))
	}
	_, err = sql(ctx, n, in, append(statements, "ALTER ROLE "+ident(role)+" LOGIN REPLICATION PASSWORD "+literal(v))...)
	return err
}

func (Driver) Settle(ctx context.Context, n managed.Node, in managed.Instance) error {
	// Until the first one its files say that it's on the old timeline, and a
	// snapshot fails
	if _, err := sql(ctx, n, in, "CHECKPOINT"); err != nil {
		return err
	}
	return n.WriteFiles(ctx, in.Config, []managed.File{configFile(fetchScript, ""), {Name: replicaPass, Mode: 0o600, UID: uid, GID: uid}})
}
