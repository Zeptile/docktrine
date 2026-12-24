package postgres

import (
	"cmp"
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

// Snapshots with pgBackRest (docs/roadmap/managed-databases.md#snapshots).
// archive_command runs it in the database's container, snapshots run in a
// helper with the same volumes: killing that doesn't hurt the database.

const (
	pgbackrest   = toolsDir + "/pgbackrest"
	backrestConf = "pgbackrest.conf"
	// With the tool's name: it refuses an archive_command without
	archiveScript  = "pgbackrest-archive.sh"
	helperMemoryMB = 512
	segmentBytes   = 16 << 20

	// Archiving is on when the script has something in it. The command never
	// changes, so turning it on or off changes nothing in PostgreSQL
	archiveCommand = "if [ -s " + configDir + "/" + archiveScript + " ]; then exec sh " + configDir + "/" + archiveScript + " %p; fi"
)

func backrest(in managed.Instance, args string) string {
	return pgbackrest + " --config=" + configDir + "/" + backrestConf + " --stanza=" + in.Stanza + " " + args
}

func archiveFile(in managed.Instance) string {
	return "# Written by Docktrine. Empty while archiving is paused\nexec " + backrest(in, `archive-push "$1"`) + "\n"
}

func backrestFile(db managed.Spec, in managed.Instance, keepDays int) string {
	return fmt.Sprintf(`# Written by Docktrine: changes here are lost
[global]
repo1-path=%s
repo1-retention-full-type=time
repo1-retention-full=%d
repo1-bundle=y
repo1-block=y
compress-type=zst
process-max=2
start-fast=y
# One place that doesn't answer must not hold up another. Never set
# archive-push-queue-max: over it the log is dropped without a word
archive-async=y
spool-path=%[3]s/spool
lock-path=%[3]s/lock
log-level-file=off
log-level-console=off
log-level-stderr=error

[%[4]s]
pg1-path=%[5]s
pg1-socket-path=%[3]s
pg1-user=%[6]s
`, snapshots, keepDays, runtimeDir, in.Stanza, dataDir(db.Version), user)
}

func configFile(name, data string) managed.File {
	return managed.File{Name: name, Data: data, Mode: 0o640, UID: 0, GID: uid}
}

func snapshotHelper(db managed.Spec, in managed.Instance, script string) managed.Helper {
	h := helper(db, in, script)
	h.Snapshot, h.MemoryMB = true, helperMemoryMB
	return h
}

func (Driver) SetUpSnapshots(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance, keepDays int) error {
	if err := n.WriteFiles(ctx, in.Config, []managed.File{configFile(backrestConf, backrestFile(db, in, keepDays))}); err != nil {
		return fmt.Errorf("writing the config for snapshots: %w", err)
	}
	// Before archiving is on: every push fails without it. Not again once
	// it's there: a snapshot may be running, and has the lock
	if _, err := n.Helper(ctx, snapshotHelper(db, in, `s=`+snapshots+`
if [ ! -f $s/archive/`+in.Stanza+`/archive.info ] || [ ! -f $s/backup/`+in.Stanza+`/backup.info ]; then
	exec gosu postgres `+backrest(in, "stanza-create")+`
fi`)); err != nil {
		return fmt.Errorf("preparing the place for snapshots: %w", err)
	}
	// Only when it was off: while a file is replaced there is a moment
	// without one, in which the log would be thrown away
	if _, err := n.Exec(ctx, in.Container, user, "test", "-s", configDir+"/"+archiveScript); err == nil {
		return nil
	}
	if err := n.WriteFiles(ctx, in.Config, []managed.File{configFile(archiveScript, archiveFile(in))}); err != nil {
		return fmt.Errorf("turning archiving on: %w", err)
	}
	return nil
}

func (Driver) PauseArchiving(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance) error {
	if err := n.WriteFiles(ctx, in.Config, []managed.File{configFile(archiveScript, "")}); err != nil {
		return fmt.Errorf("pausing archiving: %w", err)
	}
	// One cut short is kept to go on from. It has a copy of the manifest,
	// and the manifest itself only once it's complete
	_, err := n.Helper(ctx, snapshotHelper(db, in, `for d in `+snapshots+`/backup/`+in.Stanza+`/*/; do
	if [ -f "$d/backup.manifest.copy" ] && [ ! -f "$d/backup.manifest" ]; then rm -rf "$d"; fi
done`))
	if err != nil {
		return fmt.Errorf("removing an unfinished snapshot: %w", err)
	}
	return nil
}

const separator = "=docktrine="

// A segment that waits has a .ready file, from when it was finished
const waitingQuery = `SELECT json_build_object('command', current_setting('archive_command'), 'waiting', count(*),
	'behind', COALESCE(extract(epoch FROM clock_timestamp() - min(modification)), 0))
	FROM pg_ls_archive_statusdir() WHERE name ~ '^[0-9A-F]{24}\.ready$'`

func (Driver) Archiving(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance, keepDays int) (*managed.Archiving, error) {
	out, err := n.Exec(ctx, in.Container, user, "sh", "-c", `cd `+configDir+`
cat `+backrestConf+` `+archiveScript+` 2>/dev/null; echo `+separator+`
test -x `+pgbackrest+` && echo tools; cat /proc/1/comm; echo `+separator+`
for d in `+dataMount(db.Version)+` `+snapshots+`; do df -B1 --output=avail,size $d | tail -n 1; done; echo `+separator+`
cat `+runtimeDir+`/spool/archive/`+in.Stanza+`/out/*.error 2>/dev/null | head -c 1000; echo; echo `+separator+`
exec psql -XAtq -v ON_ERROR_STOP=1 -d postgres -c "$1"`, "sh", waitingQuery)
	if err != nil {
		return nil, err
	}
	return parseArchiving(out, backrestFile(db, in, keepDays)+archiveFile(in))
}

func parseArchiving(out, config string) (*managed.Archiving, error) {
	parts := strings.Split(out, separator+"\n")
	if len(parts) != 5 {
		return nil, errors.New("couldn't read how archiving goes")
	}
	a := &managed.Archiving{}
	disks := strings.Fields(parts[2])
	if len(disks) != 4 {
		return nil, errors.New("couldn't read how much room there is")
	}
	for i, to := range []*int64{&a.Data.Free, &a.Data.Total, &a.Store.Free, &a.Store.Total} {
		var err error
		if *to, err = strconv.ParseInt(disks[i], 10, 64); err != nil {
			return nil, fmt.Errorf("reading how much room there is: %w", err)
		}
	}
	var waiting struct {
		Command string
		Waiting int
		Behind  float64
	}
	if err := json.Unmarshal([]byte(parts[4]), &waiting); err != nil {
		return nil, fmt.Errorf("reading what waits to be archived: %w", err)
	}
	about := strings.Fields(parts[1])
	a.Outdated = waiting.Command != archiveCommand || slices.Contains(about, "postgres")
	a.On = !a.Outdated && parts[0] == config && slices.Contains(about, "tools")
	a.Waiting, a.WaitingBytes = waiting.Waiting, int64(waiting.Waiting)*segmentBytes
	a.Behind = time.Duration(waiting.Behind * float64(time.Second))
	if a.Waiting > 0 {
		a.Error = pushError(parts[3])
	}
	return a, nil
}

// pushError is the first line of what pgBackRest left: a code, then why.
func pushError(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" && strings.Trim(line, "0123456789") != "" {
			return line
		}
	}
	return ""
}

func (Driver) Snapshot(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance, full bool) error {
	kind := "incr"
	if full {
		kind = "full"
	}
	_, err := n.Helper(ctx, snapshotHelper(db, in, "exec gosu postgres "+backrest(in, "--type="+kind+" backup")))
	return readable(err)
}

var errorCode = regexp.MustCompile(`^(ERROR: \[\d+\]: )?(\w+Error: )?`)

// readable leaves out pgBackRest's codes and its hints, which are about
// setting it up by hand.
func readable(err error) error {
	if err == nil {
		return nil
	}
	text, _, _ := strings.Cut(err.Error(), "HINT:")
	text = errorCode.ReplaceAllString(strings.TrimRight(text, " ;"), "")
	switch text {
	case err.Error():
		return err
	case "":
		return errors.New("pgBackRest failed without saying why")
	}
	return errors.New(text)
}

func (Driver) Inventory(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance) (*managed.Inventory, error) {
	out, err := n.Helper(ctx, snapshotHelper(db, in, `gosu postgres `+backrest(in, "--output=json info")+`
echo; echo `+separator+`
du -s -B1 `+snapshots+` | cut -f1; echo `+separator+`
find `+snapshots+`/archive/`+in.Stanza+` -type f -name '????????????????????????-*' -printf '%f %T@\n'`))
	if err != nil {
		return nil, err
	}
	return parseInventory(out)
}

type backrestInfo struct {
	Backup []struct {
		Label     string
		Type      string
		Error     *bool
		Timestamp struct{ Start, Stop int64 }
		Archive   struct{ Start, Stop string }
		Info      struct {
			Size       int64
			Repository struct{ Delta int64 }
		}
	}
	Status struct {
		Code    int
		Message string
	}
}

func parseInventory(out string) (*managed.Inventory, error) {
	parts := strings.Split(out, separator+"\n")
	if len(parts) != 3 {
		return nil, errors.New("couldn't read the list of snapshots")
	}
	var info []backrestInfo
	if err := json.Unmarshal([]byte(parts[0]), &info); err != nil || len(info) != 1 {
		return nil, fmt.Errorf("couldn't read the list of snapshots: %v", err)
	}
	// 2 is none yet
	if s := info[0].Status; s.Code != 0 && s.Code != 2 {
		return nil, fmt.Errorf("the list of snapshots: %s", s.Message)
	}
	inv := &managed.Inventory{}
	var err error
	if inv.UsedBytes, err = strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64); err != nil {
		return nil, fmt.Errorf("reading the snapshots' size: %w", err)
	}
	for _, b := range info[0].Backup {
		inv.Snapshots = append(inv.Snapshots, managed.StoredSnapshot{Label: b.Label, Full: b.Type == "full",
			Start: time.Unix(b.Timestamp.Start, 0).UTC(), Stop: time.Unix(b.Timestamp.Stop, 0).UTC(),
			SizeBytes: b.Info.Repository.Delta, DataBytes: b.Info.Size, WALStart: b.Archive.Start,
			Damaged: b.Error != nil && *b.Error})
	}
	inv.Gaps, err = gaps(inv.Snapshots, parts[2])
	return inv, err
}

var segmentName = regexp.MustCompile(`^[0-9A-F]{24}$`)

// segment is a piece of the log's place in it, whatever its timeline: a new
// timeline goes on where it left the old one.
func segment(name string) (int64, error) {
	if !segmentName.MatchString(name) {
		return 0, fmt.Errorf("%q isn't a piece of the log", name)
	}
	log, err := strconv.ParseInt(name[8:16], 16, 64)
	if err != nil {
		return 0, err
	}
	seg, err := strconv.ParseInt(name[16:], 16, 64)
	return log*((4<<30)/segmentBytes) + seg, err
}

// gaps finds what is missing from the archived log since the oldest
// snapshot: pgBackRest doesn't tell, and a restore stops there without an
// error. Lines are a file's name and when it was written.
func gaps(snapshots []managed.StoredSnapshot, files string) ([]managed.Gap, error) {
	type piece struct {
		n  int64
		at time.Time
	}
	var pieces []piece
	for _, line := range strings.Split(strings.TrimSpace(files), "\n") {
		name, written, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		name, _, _ = strings.Cut(name, "-")
		if !segmentName.MatchString(name) {
			continue
		}
		n, err := segment(name)
		if err != nil {
			return nil, err
		}
		seconds, err := strconv.ParseFloat(written, 64)
		if err != nil {
			return nil, fmt.Errorf("when %s was archived: %w", name, err)
		}
		pieces = append(pieces, piece{n, time.UnixMilli(int64(seconds * 1000)).UTC()})
	}
	slices.SortFunc(pieces, func(a, b piece) int { return cmp.Or(cmp.Compare(a.n, b.n), a.at.Compare(b.at)) })

	type start struct {
		n    int64
		stop time.Time
	}
	var starts []start
	for _, s := range snapshots {
		n, err := segment(s.WALStart)
		if err != nil {
			return nil, err
		}
		starts = append(starts, start{n, s.Stop})
	}
	slices.SortFunc(starts, func(a, b start) int { return cmp.Compare(a.n, b.n) })

	var list []managed.Gap
	for i := 1; i < len(pieces); i++ {
		before, after := pieces[i-1], pieces[i]
		if after.n <= before.n+1 || len(starts) == 0 || after.n <= starts[0].n {
			continue
		}
		g := managed.Gap{From: before.at}
		for _, s := range starts {
			// The first that needs nothing of what is missing
			if s.n >= after.n {
				g.To = &s.stop
				break
			}
		}
		// Until the same snapshot: one hole
		if last := len(list) - 1; last >= 0 && (list[last].To == nil || g.To != nil && list[last].To.Equal(*g.To)) {
			continue
		}
		list = append(list, g)
	}
	return list, nil
}
