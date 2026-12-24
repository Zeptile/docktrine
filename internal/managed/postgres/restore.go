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

// Restoring (docs/roadmap/managed-databases.md#restore). One helper does all
// of it: pgBackRest puts the files back, a PostgreSQL that nobody can connect
// to replays the log up to the moment, and pg_amcheck looks at the result.

const (
	// Only while a restore runs: they can have S3's keys in them
	sourceConf  = "pgbackrest-restore.conf"
	sourceCA    = "restore-ca.crt"
	restoreConf = "restore.conf"
	getScript   = "restore-get.sh"

	source   = "/source"
	fullMark = "docktrine: the disk is nearly full"
)

func sourceFile(db managed.Spec, from managed.Source) string {
	where := "repo1-path=" + source + "\n"
	if from.S3 != nil {
		where = s3Lines(1, *from.S3, sourceCA)
	}
	return "# Written by Docktrine: removed after the restore\n[global]\n" + where + common(runtimeDir+"/lock", ioTimeout) + stanzaLines(db, from.Stanza)
}

// getFile fetches a piece of the log for PostgreSQL, which takes every
// failure for the end of the log. So one that isn't "there is none" is tried
// again, and then ends the restore: 255 does that.
//
// PostgreSQL looks for the next free timeline by asking for their files. A
// place may not have those of all: any in use is said to be there, or the
// restored one could write over another's log.
func getFile(from managed.Source) string {
	return `# Written by Docktrine: removed after the restore
for wait in 1 2 4 8 0; do
	` + pgbackrest + ` --config=` + configDir + `/` + sourceConf + ` --stanza=` + from.Stanza + ` archive-get "$1" "$2" 2>/tmp/get.try && exit 0 || code=$?
	if [ $code = 1 ]; then
		case $1 in *.history) if [ $((0x${1%.history})) -le ` + strconv.Itoa(from.Epoch) + ` ]; then echo '# in use' >"$2"; exit 0; fi;; esac
		exit 1
	fi
	sleep $wait
done
tr '\n' ' ' </tmp/get.try | cut -c1-6000 >/tmp/get.err
exit 255
`
}

// restoreFile is the config of the server that replays the log. It archives
// nothing: the pieces wait, for the server that is started on the data later.
const restoreFile = `# Written by Docktrine: removed after the restore
include 'postgresql.conf'
listen_addresses = ''
unix_socket_directories = '/tmp'
hot_standby = 'off'
archive_command = 'false'
restore_command = 'sh ` + configDir + `/` + getScript + ` "%f" "%p"'
recovery_target_action = 'promote'
# The snapshot's own: what came after a restore in place is on another
recovery_target_timeline = 'current'
include '/tmp/target.conf'
`

// $1 snapshot, $2 moment or empty, $3 bytes to leave free, $4 stanza, $5 the
// directory of the data volume
const restoreScript = `label=$1 moment=$2 reserve=$3 stanza=$4 volume=$5
trap '[ ! -e /tmp/full ] || echo "` + fullMark + `" >&2' EXIT
( while sleep 3; do
	if [ "$(df -B1 --output=avail $volume | tail -n 1)" -lt "$reserve" ]; then touch /tmp/full; kill -9 -1; fi
done ) &
ctl() { gosu postgres pg_ctl -D "$PGDATA" -s -w "$@" >/dev/null 2>&1; }
q() { d=$1; shift; gosu postgres env PGDATABASE="$d" PGHOST=/tmp PGOPTIONS='-c search_path=pg_catalog,pg_temp -c statement_timeout=0' psql -XAtq -v ON_ERROR_STOP=1 "$@" </dev/null; }
# pg_ctl doesn't wait for the end of the log
start() {
	rm -f /tmp/log /tmp/get.err
	ctl -l /tmp/log -o "-c config_file=` + configDir + `/` + restoreConf + `" start || return 1
	until q postgres -c 'SELECT 1' >/dev/null 2>&1; do
		ctl status || return 1
		sleep 0.5
	done
}
fail() {
	if [ -s /tmp/get.err ]; then cat /tmp/get.err >&2; else { grep -E 'FATAL|PANIC' /tmp/log || tail -n 3 /tmp/log; } | tail -n 3 >&2; fi
	exit 1
}
files() {
	rm -rf ` + runtimeDir + `/spool ` + runtimeDir + `/lock
	mkdir -p "$PGDATA"
	find "$PGDATA" -mindepth 1 -delete
	chown -R postgres:postgres $volume
	chmod 700 "$PGDATA"
	# If the storage doesn't answer, restore says that there is no snapshot
	run --stanza=$stanza repo-ls backup/$stanza >/dev/null
	# Damaged pages come back as they are: pg_amcheck finds them afterwards
	run --stanza=$stanza --set=$label --type=default --no-checksum-page-error restore
	# It would win over the config
	sed -i -E '/^(# Recovery settings generated|restore_command|recovery_target|archive_mode)/d' "$PGDATA/postgresql.auto.conf"
}
# A log that ends where a later piece of it exists has a hole
hole() {
	at=$(tail -n 1 "$PGDATA/pg_wal/$(printf %08X $epoch).history")
	tli=$(echo "$at" | cut -f1); lsn=$(echo "$at" | cut -f2)
	end=$(printf '%08X%08X%08X' $tli 0x${lsn%/*} $((0x${lsn#*/} >> 24)))
	run --stanza=$stanza --recurse repo-ls archive/$stanza >/tmp/ls
	newest=$(grep -oE '[0-9A-F]{24}-[0-9a-f]{40}' /tmp/ls | cut -c1-24 | grep "^$(printf %08X $tli)" | sort | tail -n 1)
	[ -n "$newest" ] && [ "$(printf '%s\n%s\n' $end $newest | sort | tail -n 1)" != $end ]
}
look() {
	q postgres -c CHECKPOINT
	epoch=$(q postgres -c 'SELECT timeline_id FROM pg_control_checkpoint()')
	last=$(q postgres -c "SELECT to_char(pg_last_xact_replay_timestamp() AT TIME ZONE 'UTC', 'YYYY-MM-DD\"T\"HH24:MI:SS.US\"Z\"')")
}

ok=
for try in 1 2 3; do
	files
	if [ -z "$moment" ]; then echo "recovery_target = 'immediate'"; else echo "recovery_target_time = '$moment'"; fi >/tmp/target.conf
	if start; then look; ok=1; break; fi
	[ -n "$moment" ] && [ ! -s /tmp/get.err ] && grep -q 'recovery ended before configured recovery target was reached' /tmp/log || fail
	# Nothing was committed after the moment, so there is nothing to stop at.
	# Then it's the end of the log, unless more of it came meanwhile
	: >/tmp/target.conf
	start || fail
	look
	if [ "$(q postgres -c "SELECT COALESCE(pg_last_xact_replay_timestamp() <= '$moment', true)")" = t ] && ! hole; then ok=1; break; fi
	ctl -t 3600 -m fast stop
done
if [ -z "$ok" ]; then echo "a piece of its log is missing before that moment" >&2; exit 1; fi

# pg_amcheck needs its extension in each database
: >/tmp/without
q postgres -c 'SELECT datname FROM pg_database WHERE datallowconn' >/tmp/databases
while IFS= read -r d; do
	[ "$(q "$d" -c "SELECT count(*) FROM pg_extension WHERE extname = 'amcheck'")" != 0 ] || printf '%s\n' "$d" >>/tmp/without
done </tmp/databases
code=0
gosu postgres pg_amcheck -h /tmp --all --install-missing --jobs=2 >/tmp/check 2>&1 </dev/null || code=$?
if [ $code != 0 ] && [ $code != 2 ]; then echo "checking the data: $(tail -n 3 /tmp/check | tr '\n' ' ')" >&2; exit 1; fi
while IFS= read -r d; do q "$d" -c 'DROP EXTENSION amcheck'; done </tmp/without
ctl -t 3600 -m fast stop || fail
rm -rf ` + runtimeDir + `/spool ` + runtimeDir + `/lock
echo ` + separator + `
echo "$epoch"
echo "$last"
if [ $code = 2 ]; then head -n 3 /tmp/check; fi
`

func (Driver) Restore(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance, from managed.Source) (r *managed.Restored, err error) {
	ca, moment := "", ""
	if from.S3 != nil {
		ca = from.S3.CACert
	}
	if from.Moment != nil {
		moment = from.Moment.UTC().Format("2006-01-02 15:04:05.000000+00")
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if werr := n.WriteFiles(ctx, in.Config, []managed.File{configFile(sourceConf, ""), configFile(sourceCA, ""), configFile(restoreConf, ""), configFile(getScript, "")}); werr != nil && err == nil {
			err = fmt.Errorf("removing the config of the restore: %w", werr)
		}
	}()
	if err := n.WriteFiles(ctx, in.Config, []managed.File{configFile(sourceConf, sourceFile(db, from)), configFile(sourceCA, ca),
		configFile(restoreConf, restoreFile), configFile(getScript, getFile(from))}); err != nil {
		return nil, fmt.Errorf("writing the config of the restore: %w", err)
	}
	h := helper(db, in, s3Script(sourceConf, restoreScript))
	h.Cmd = append(h.Cmd, "sh", from.Snapshot, moment, strconv.FormatInt(from.Reserve, 10), from.Stanza, dataMount(db.Version))
	// What the server will have, and what fetching the log takes
	h.Memory, h.ShmSize = int64(db.MemoryMB)<<20+helperMemory, Driver{}.Container(db, in).ShmSize
	if from.S3 != nil {
		h.Network = in.Network
	} else {
		h.Binds = append(h.Binds, from.Snapshots+":"+source+":ro")
	}
	out, err := n.Helper(ctx, h)
	switch {
	case err != nil && strings.Contains(err.Error(), fullMark):
		return nil, managed.ErrDiskFull
	case err != nil && from.S3 != nil:
		return nil, explain(err, *from.S3)
	case err != nil:
		return nil, plain(err)
	}
	return parseRestored(out)
}

func parseRestored(out string) (*managed.Restored, error) {
	_, out, ok := strings.Cut(out, separator+"\n")
	epoch, rest, _ := strings.Cut(out, "\n")
	last, damage, _ := strings.Cut(rest, "\n")
	lines := strings.Split(strings.TrimSpace(damage), "\n")
	for i, l := range lines {
		lines[i] = strings.Join(strings.Fields(l), " ")
	}
	// What is damaged is on a line of its own, and how on the next
	r := &managed.Restored{Damage: strings.ReplaceAll(strings.Join(lines, "; "), ":; ", ": ")}
	var err error
	if r.Epoch, err = strconv.Atoi(epoch); err != nil || !ok || r.Epoch < 1 {
		return nil, errors.New("couldn't read what came of the restore")
	}
	if last != "" {
		at, err := time.Parse(time.RFC3339Nano, last)
		if err != nil {
			return nil, fmt.Errorf("reading the time of its last change: %w", err)
		}
		r.Last = &at
	}
	return r, nil
}

// The first superuser signs in by its socket alone, and pg_ roles not at all.
// Replicas are copied again after a restore, with roles of their own.
const logins = `FROM pg_authid WHERE oid != 10 AND rolname !~ '^(pg_|` + replicaPrefix + `[0-9]+$)'`

func (Driver) Access(ctx context.Context, n managed.Node, in managed.Instance) ([]managed.Login, error) {
	out, err := sql(ctx, n, in, `SELECT COALESCE(json_agg(json_build_object('name', rolname, 'verifier', COALESCE(rolpassword, ''),
		'may', rolcanlogin, 'limit', rolconnlimit)), '[]') `+logins)
	if err != nil {
		return nil, err
	}
	list := []managed.Login{}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		// Without what it was, which has the verifiers
		return nil, errors.New("couldn't read who signs in to it")
	}
	return list, nil
}

func (Driver) SetAccess(ctx context.Context, n managed.Node, in managed.Instance, list []managed.Login) (missing []string, err error) {
	out, err := sql(ctx, n, in, `SELECT COALESCE(json_agg(rolname), '[]') `+logins)
	if err != nil {
		return nil, err
	}
	var names []string
	if err := json.Unmarshal([]byte(out), &names); err != nil {
		return nil, fmt.Errorf("reading its users: %w", err)
	}
	there := map[string]bool{}
	for _, name := range names {
		there[name] = true
	}
	statements := []string{"BEGIN"}
	for _, l := range list {
		if !there[l.Name] {
			if l.May {
				missing = append(missing, l.Name)
			}
			continue
		}
		delete(there, l.Name)
		may, password := "NOLOGIN", "NULL"
		if l.May {
			may = "LOGIN"
		}
		if l.Verifier != "" {
			password = literal(l.Verifier)
		}
		statements = append(statements, fmt.Sprintf("ALTER ROLE %s %s CONNECTION LIMIT %d PASSWORD %s", ident(l.Name), may, l.Limit, password))
	}
	for name := range there {
		statements = append(statements, "ALTER ROLE "+ident(name)+" NOLOGIN PASSWORD NULL")
	}
	_, err = sql(ctx, n, in, append(statements, "COMMIT")...)
	return missing, err
}
