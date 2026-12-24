package postgres

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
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

// Snapshots with pgBackRest, S3 in s3.go (docs/roadmap/managed-databases.md#snapshots).
// archive_command runs it in the database's container, snapshots run in a
// helper with the same volumes: killing that doesn't hurt the database.

const (
	pgbackrest   = toolsDir + "/pgbackrest"
	backrestConf = "pgbackrest.conf"
	// The node alone: what is done there must not depend on S3
	nodeConf = "pgbackrest-node.conf"
	// With the tool's name: it refuses an archive_command without
	archiveScript = "pgbackrest-archive.sh"
	helperMemory  = 512 << 20
	segmentBytes  = 16 << 20
	// Seconds a place gets to answer. While S3 is down the log gets to the
	// node only once in about three of these, so archiving is impatient
	ioTimeout, pushTimeout = 30, 10

	// Archiving is on when the script has something in it. The command never
	// changes, so turning it on or off changes nothing in PostgreSQL
	archiveCommand = "if [ -s " + configDir + "/" + archiveScript + " ]; then exec sh " + configDir + "/" + archiveScript + " %p; fi"
)

func backrest(in managed.Instance, conf, args string) string {
	return pgbackrest + " --config=" + configDir + "/" + conf + " --stanza=" + in.Stanza + " " + args
}

func archiveFile(in managed.Instance) string {
	return "# Written by Docktrine. Empty while archiving is paused\nexec " + backrest(in, backrestConf, `archive-push "$1"`) + "\n"
}

// common is what every config has.
func common(lock string, timeout int) string {
	return `compress-type=zst
process-max=2
start-fast=y
io-timeout=` + strconv.Itoa(timeout) + `
# One place that doesn't answer must not hold up another. Never set
# archive-push-queue-max: over it the log is dropped without a word
archive-async=y
spool-path=` + runtimeDir + `/spool
lock-path=` + lock + `
log-level-file=off
log-level-console=off
log-level-stderr=error
`
}

func stanzaLines(db managed.Spec, stanza string) string {
	return fmt.Sprintf(`
[%s]
pg1-path=%s
pg1-socket-path=%s
pg1-user=%s
`, stanza, dataDir(db.Version), runtimeDir, user)
}

// backrestFile is the config that archives to the node, and to S3 as the
// second repository.
func backrestFile(db managed.Spec, in managed.Instance, to managed.Places) string {
	s := fmt.Sprintf(`# Written by Docktrine: changes here are lost
[global]
repo1-path=%s
repo1-retention-full-type=time
repo1-retention-full=%d
repo1-bundle=y
repo1-block=y
`, snapshots, to.KeepDays)
	if to.S3 != nil {
		s += s3Lines(2, *to.S3, s3CA)
	}
	return s + common(runtimeDir+"/lock", pushTimeout) + stanzaLines(db, in.Stanza)
}

// placeFiles are the configs that say where the log and snapshots go.
// Without S3 its keys don't stay behind.
func placeFiles(db managed.Spec, in managed.Instance, to managed.Places) []managed.File {
	alone, ca := "", ""
	if to.S3 != nil {
		alone, ca = s3File(db, in, *to.S3), to.S3.CACert
	}
	// A snapshot waits for its log, which S3 may hold up for a while
	node := strings.Replace(backrestFile(db, in, managed.Places{KeepDays: to.KeepDays}), "[global]\n", "[global]\narchive-timeout=180\n", 1)
	return []managed.File{configFile(s3CA, ca), configFile(s3Conf, alone), configFile(nodeConf, node), configFile(backrestConf, backrestFile(db, in, to))}
}

func configFile(name, data string) managed.File {
	return managed.File{Name: name, Data: data, Mode: 0o640, UID: 0, GID: uid}
}

func snapshotHelper(db managed.Spec, in managed.Instance, script string) managed.Helper {
	h := helper(db, in, script)
	h.Snapshot, h.Memory = true, helperMemory
	return h
}

func (Driver) SetUpSnapshots(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance, to managed.Places) error {
	if err := n.WriteFiles(ctx, in.Config, placeFiles(db, in, to)); err != nil {
		return fmt.Errorf("writing the config for snapshots: %w", err)
	}
	// Before archiving is on: every push fails without it. Not again once
	// it's there: a snapshot may be running, and has the lock
	if _, err := n.Helper(ctx, snapshotHelper(db, in, `s=`+snapshots+`
if [ ! -f $s/archive/`+in.Stanza+`/archive.info ] || [ ! -f $s/backup/`+in.Stanza+`/backup.info ]; then
	# A replica can't be asked about its data, but the files say it
	online=; [ ! -f "$PGDATA/standby.signal" ] || online=--no-online
	exec gosu postgres `+backrest(in, nodeConf, "stanza-create")+` $online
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

// checked are the files whose sum says that archiving is set up as it should
// be. Only the sum is read: they have the keys of S3 in them.
func checked(db managed.Spec, in managed.Instance, to managed.Places) string {
	h := sha256.New()
	for _, f := range placeFiles(db, in, to) {
		h.Write([]byte(f.Data))
	}
	h.Write([]byte(archiveFile(in)))
	return hex.EncodeToString(h.Sum(nil))
}

func (Driver) Archiving(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance, to managed.Places) (*managed.Archiving, error) {
	// How many waiting pieces the node has already, and for how long the
	// first it hasn't waits
	out, err := n.Exec(ctx, in.Container, user, "sh", "-c", `query=$1; cd `+configDir+`
cat `+s3CA+` `+s3Conf+` `+nodeConf+` `+backrestConf+` `+archiveScript+` 2>/dev/null | sha256sum; echo `+separator+`
test -x `+pgbackrest+` && echo tools; cat /proc/1/comm; echo `+separator+`
for d in `+dataMount(db.Version)+` `+snapshots+`; do df -B1 --output=avail,size $d | tail -n 1; done; echo `+separator+`
cat `+runtimeDir+`/spool/archive/`+in.Stanza+`/out/*.error 2>/dev/null | head -c 6000; echo; echo `+separator+`
has=0; since=-1; cd `+dataDir(db.Version)+`/pg_wal/archive_status
for f in *.ready; do
	s=${f%.ready}
	case $s in *[!0-9A-F]*) continue;; esac
	set -- `+snapshots+`/archive/`+in.Stanza+`/*/${s%????????}/$s-*
	if [ ! -e "$1" ]; then
		at=$(stat -c %Y $f 2>/dev/null) && since=$(($(date +%s) - at)) || since=0
		break
	fi
	has=$((has + 1))
done
echo $has $since; echo `+separator+`
exec psql -XAtq -v ON_ERROR_STOP=1 -d postgres -c "$query"`, "sh", waitingQuery)
	if err != nil {
		return nil, err
	}
	return parseArchiving(out, checked(db, in, to), to.S3)
}

func parseArchiving(out, sum string, s3 *managed.S3) (*managed.Archiving, error) {
	parts := strings.Split(out, separator+"\n")
	if len(parts) != 6 {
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
	var has, since int
	if _, err := fmt.Sscan(parts[4], &has, &since); err != nil {
		return nil, fmt.Errorf("reading what the node has of the log: %w", err)
	}
	var waiting struct {
		Command string
		Waiting int
		Behind  float64
	}
	if err := json.Unmarshal([]byte(parts[5]), &waiting); err != nil {
		return nil, fmt.Errorf("reading what waits to be archived: %w", err)
	}
	about := strings.Fields(parts[1])
	a.Outdated = waiting.Command != archiveCommand || slices.Contains(about, "postgres")
	a.On = !a.Outdated && strings.HasPrefix(parts[0], sum+" ") && slices.Contains(about, "tools")
	a.Waiting, a.WaitingBytes = waiting.Waiting, int64(waiting.Waiting)*segmentBytes
	a.Behind = time.Duration(waiting.Behind * float64(time.Second))
	if a.Waiting == 0 {
		return a, nil
	}
	node, remote := pushErrors(parts[3], s3)
	a.Error = cmp.Or(remote, node)
	a.Node = a.Backlog
	a.Node.Error = node
	if s3 != nil {
		// Read a moment before the rest: what is new since then isn't late
		if a.Node.Waiting = max(0, a.Waiting-has); since < 0 || a.Node.Waiting == 0 {
			a.Node = managed.Backlog{}
		} else {
			a.Node.WaitingBytes = int64(a.Node.Waiting) * segmentBytes
			a.Node.Behind = time.Duration(since) * time.Second
		}
	}
	return a, nil
}

func (Driver) Snapshot(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance, s3 *managed.S3, full bool) error {
	kind := "incr"
	if full {
		kind = "full"
	}
	if s3 != nil {
		_, err := n.Helper(ctx, s3Helper(db, in, s3Conf, "run --stanza="+in.Stanza+" --type="+kind+" backup"))
		return explain(err, *s3)
	}
	_, err := n.Helper(ctx, snapshotHelper(db, in, "exec gosu postgres "+backrest(in, nodeConf, "--type="+kind+" backup")))
	return plain(err)
}

var errorCode = regexp.MustCompile(`^(ERROR: \[\d+\]: )?(\w+Error: )?`)

// plain leaves out pgBackRest's codes and its hints, which are about
// setting it up by hand.
func plain(err error) error {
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

func (Driver) Inventory(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance, s3 *managed.S3) (*managed.Inventory, error) {
	if s3 != nil {
		out, err := n.Helper(ctx, s3Helper(db, in, s3Conf, `run --stanza=`+in.Stanza+` --output=json info
echo; echo `+separator+`
for d in backup archive; do
	run --stanza=`+in.Stanza+` --recurse --output=json repo-ls $d/`+in.Stanza+` >/tmp/$d.json
	tr '}' '\n' </tmp/$d.json | sed -nE 's#^,?"([^"]*/)?([^"/]*)":\{"type":"file","size":([0-9]+),"time":([0-9]+).*#\2 \4 \3#p' >/tmp/$d
done
cat /tmp/backup /tmp/archive | awk '{ sum += $3 } END { printf "%.0f\n", sum }'; echo `+separator+`
cut -d ' ' -f 1,2 /tmp/archive`))
		if err != nil {
			return nil, explain(err, *s3)
		}
		return parseInventory(out)
	}
	out, err := n.Helper(ctx, snapshotHelper(db, in, `gosu postgres `+backrest(in, nodeConf, "--output=json info")+`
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
//
// A restore only follows the timeline of its snapshot. So one that is left,
// for a restore in place or a promotion, ends what can be restored until the
// first snapshot on the next one.
func gaps(snapshots []managed.StoredSnapshot, files string) ([]managed.Gap, error) {
	type piece struct {
		n  int64
		at time.Time
	}
	pieces := map[string][]piece{} // by timeline
	newest := time.Time{}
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
		at := time.UnixMilli(int64(seconds * 1000)).UTC()
		pieces[name[:8]] = append(pieces[name[:8]], piece{n, at})
		if at.After(newest) {
			newest = at
		}
	}
	for _, list := range pieces {
		slices.SortFunc(list, func(a, b piece) int { return cmp.Or(cmp.Compare(a.n, b.n), a.at.Compare(b.at)) })
	}

	type start struct {
		timeline string
		n        int64
		stop     time.Time
	}
	var starts []start
	for _, s := range snapshots {
		n, err := segment(s.WALStart)
		if err != nil {
			return nil, err
		}
		starts = append(starts, start{s.WALStart[:8], n, s.Stop})
	}
	slices.SortFunc(starts, func(a, b start) int { return a.stop.Compare(b.stop) })

	var list []managed.Gap
	for i := 0; i < len(starts); {
		// How far the log goes on from this snapshot without a hole
		s, own := starts[i], pieces[starts[i].timeline]
		first, _ := slices.BinarySearchFunc(own, s.n, func(p piece, n int64) int { return cmp.Compare(p.n, n) })
		last := first
		for last+1 < len(own) && own[last+1].n <= own[last].n+1 {
			last++
		}
		next := i + 1
		for next < len(starts) && last < len(own) && starts[next].timeline == s.timeline && starts[next].n <= own[last].n {
			next++
		}
		// Until the next snapshot that needs something else. A timeline that
		// was gone back to went on after that
		end := s.stop
		for k := first; k <= last && k < len(own); k++ {
			if own[k].at.After(end) && (next == len(starts) || own[k].at.Before(starts[next].stop)) {
				end = own[k].at
			}
		}
		if next < len(starts) {
			list = append(list, managed.Gap{From: end, To: &starts[next].stop})
		} else if last+1 < len(own) || newest.After(end) {
			list = append(list, managed.Gap{From: end})
		}
		i = next
	}
	return list, nil
}
