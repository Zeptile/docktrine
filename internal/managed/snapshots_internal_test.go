package managed

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/volume"
)

func at(s string) time.Time {
	t, err := time.Parse("2006-01-02 15:04", s)
	if err != nil {
		panic(err)
	}
	return t
}

func try(status, kind, started string) database.ManagedSnapshot {
	end := at(started).Add(time.Minute)
	return database.ManagedSnapshot{Status: status, Type: kind, StartedAt: at(started), FinishedAt: &end}
}

func TestSnapshotDue(t *testing.T) {
	const ok, failed, cancelled = database.SnapshotOK, database.SnapshotFailed, database.SnapshotCancelled
	created := at("2026-12-01 10:00")
	paused := at("2026-12-10 08:00")
	for name, c := range map[string]struct {
		now    string
		list   []database.ManagedSnapshot
		paused *time.Time
		due    bool
		late   bool
	}{
		"new, before its first night":    {now: "2026-12-01 23:00"},
		"new, its first night":           {now: "2026-12-02 03:00", due: true},
		"taken":                          {now: "2026-12-10 09:00", list: []database.ManagedSnapshot{try(ok, "full", "2026-12-10 03:00")}},
		"yesterday's":                    {now: "2026-12-10 03:01", list: []database.ManagedSnapshot{try(ok, "full", "2026-12-09 03:00")}, due: true},
		"by hand after it was due":       {now: "2026-12-10 09:00", list: []database.ManagedSnapshot{try(ok, "full", "2026-12-10 04:00")}},
		"failed just now":                {now: "2026-12-10 03:30", list: []database.ManagedSnapshot{try(failed, "full", "2026-12-10 03:00")}},
		"failed an hour ago":             {now: "2026-12-10 04:02", list: []database.ManagedSnapshot{try(failed, "full", "2026-12-10 03:00")}, due: true},
		"cancelled":                      {now: "2026-12-10 03:30", list: []database.ManagedSnapshot{try(cancelled, "full", "2026-12-10 03:00")}, due: true},
		"nothing for hours":              {now: "2026-12-10 05:30", due: true, late: true},
		"being taken, though late":       {now: "2026-12-10 09:00", list: []database.ManagedSnapshot{try(database.SnapshotRunning, "full", "2026-12-10 08:59")}, due: true},
		"archiving was paused after it":  {now: "2026-12-10 09:00", list: []database.ManagedSnapshot{try(ok, "full", "2026-12-10 03:00")}, paused: &paused, due: true},
		"paused, and the one after fell": {now: "2026-12-10 09:00", list: []database.ManagedSnapshot{try(failed, "full", "2026-12-10 08:30")}, paused: &paused, late: true},
	} {
		place := &database.ManagedTarget{DailyAt: "03:00", PausedAt: c.paused}
		if got := snapshotDue(c.list, place, created, at(c.now)); got != c.due {
			t.Errorf("%s: due %t", name, got)
		}
		d := &database.ManagedDatabase{State: database.ManagedRunning, CreatedAt: created, UpdatedAt: created}
		if got := overdue(d, place, c.list, at(c.now)); got != c.late {
			t.Errorf("%s: overdue %t", name, got)
		}
		// Stopped, or started a moment ago: nobody could have taken it
		d.UpdatedAt = at(c.now)
		if overdue(d, place, c.list, at(c.now)) {
			t.Errorf("%s: overdue though it just started", name)
		}
		d.State, d.UpdatedAt = database.ManagedStopped, created
		if overdue(d, place, c.list, at(c.now)) {
			t.Errorf("%s: overdue though it's stopped", name)
		}
	}
}

// The watch reads which snapshots run, and one may be finished by the time
// it starts them.
func TestFinishedSnapshotIsLeftAlone(t *testing.T) {
	db := openDB(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	d := &database.ManagedDatabase{Name: "shop-db", Engine: "postgres", Version: "18", Image: "postgres:18", MemoryMB: 512, Stanza: "abc"}
	_, err := db.CreateManagedDatabase(d, "local", "volume", database.OperationParams{}, "test")
	must(err)
	if d, err = db.GetManagedDatabase("shop-db"); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`UPDATE managed_databases SET state = ?`, database.ManagedRunning)
	must(err)
	place, err := db.EnsureManagedTarget(d.ID, database.TargetNode)
	must(err)
	stale, err := db.BeginManagedSnapshot(place, database.SnapshotManual, "", "test")
	must(err)
	done, now := *stale, time.Now()
	done.Status, done.Label, done.FinishedAt = database.SnapshotOK, "20261224-030000F", &now
	must(db.SaveManagedSnapshot(&done))
	// So that taking it again ends at once
	_, err = db.Exec(`UPDATE managed_databases SET state = ?`, database.ManagedStopped)
	must(err)

	m := New(db, nil)
	m.startSnapshot(d.ID, stale)
	m.wg.Wait()
	list, err := db.ListManagedSnapshots(d.ID)
	must(err)
	if len(list) != 1 || list[0].Status != database.SnapshotOK || list[0].Label != done.Label {
		t.Errorf("a finished snapshot was taken again: %+v", list)
	}
}

func TestNeedsFull(t *testing.T) {
	now := at("2026-12-10 03:00")
	for name, c := range map[string]struct {
		list []database.ManagedSnapshot
		full bool
	}{
		"none":              {nil, true},
		"only a failed one": {[]database.ManagedSnapshot{try(database.SnapshotFailed, "full", "2026-12-09 03:00")}, true},
		"yesterday":         {[]database.ManagedSnapshot{try(database.SnapshotOK, "full", "2026-12-09 03:00")}, false},
		"a week ago": {[]database.ManagedSnapshot{try(database.SnapshotOK, "incremental", "2026-12-09 03:00"),
			try(database.SnapshotOK, "full", "2026-12-03 03:01")}, true},
	} {
		if got := needsFull(c.list, now); got != c.full {
			t.Errorf("%s: %t", name, got)
		}
	}
}

func TestJudge(t *testing.T) {
	const gb = int64(1 << 30)
	m := New(nil, nil)
	now := at("2026-12-10 03:00")
	disk := func(free int64) Disk { return Disk{free * gb, 100 * gb} }
	for name, c := range map[string]struct {
		a       Archiving
		since   time.Duration // the first sample, with nothing waiting
		paused  bool
		next    int64
		state   string
		message string
	}{
		"fine":                      {a: Archiving{Data: disk(50), Store: disk(50)}, state: database.TargetOK},
		"a little behind":           {a: Archiving{Data: disk(50), Store: disk(50), Backlog: Backlog{Waiting: 1, WaitingBytes: 16 << 20, Behind: 10 * time.Minute}}, state: database.TargetOK},
		"behind":                    {a: Archiving{Data: disk(90), Store: disk(90), Backlog: Backlog{Waiting: 1, WaitingBytes: 16 << 20, Behind: 16 * time.Minute, Error: "no route"}}, state: database.TargetBehind, message: "16 minutes already, 16 MB of it: no route"},
		"piling up fast":            {a: Archiving{Data: disk(50), Store: disk(50), Backlog: Backlog{Waiting: 64, WaitingBytes: gb, Behind: 6 * time.Minute}}, since: 6 * time.Minute, state: database.TargetFilling, message: "nearly full in 4 hours"},
		"fast, but only for a bit":  {a: Archiving{Data: disk(50), Store: disk(50), Backlog: Backlog{Waiting: 64, WaitingBytes: gb, Behind: 2 * time.Minute}}, since: 2 * time.Minute, state: database.TargetOK},
		"nearly full":               {a: Archiving{Data: disk(9), Store: disk(9)}, state: database.TargetPaused, message: "9.0 GB free of 100.0 GB"},
		"the data's disk, waiting":  {a: Archiving{Data: disk(9), Store: disk(50), Backlog: Backlog{Waiting: 1}}, state: database.TargetPaused, message: "9.0 GB free"},
		"the data's disk, archived": {a: Archiving{Data: disk(9), Store: disk(50)}, state: database.TargetOK},
		"paused, a bit of room":     {a: Archiving{Data: disk(14), Store: disk(14)}, paused: true, state: database.TargetPaused},
		"paused, room":              {a: Archiving{Data: disk(16), Store: disk(16)}, paused: true, state: database.TargetOK},
		"paused, not for the next":  {a: Archiving{Data: disk(16), Store: disk(16)}, paused: true, next: 5 * gb, state: database.TargetPaused},
	} {
		samples := []sample{{now, c.a.WaitingBytes}}
		if c.since > 0 {
			samples = append([]sample{{now.Add(-c.since), 0}}, samples...)
		}
		state, message := m.judge(&c.a, samples, c.paused, c.next, "eu-1")
		if state != c.state || !strings.Contains(message, c.message) {
			t.Errorf("%s: %s %q", name, state, message)
		}
	}
	if got := diskReserve(4000 * gb); got != 10*gb {
		t.Errorf("of a large disk %d stay free", got)
	}
}

func (d *dockerTest) watch() {
	d.Helper()
	d.must(d.m.WatchSnapshots(context.Background(), time.Now()))
}

func (d *dockerTest) summary() *SnapshotSummary {
	d.Helper()
	s, _, err := d.m.Snapshots(d.get(), time.Now())
	d.must(err)
	return s
}

func (d *dockerTest) snapshot() database.ManagedSnapshot {
	d.Helper()
	s, err := d.m.Snapshot(d.get(), "a note", "test")
	d.must(err)
	d.m.wg.Wait()
	_, list, err := d.m.Snapshots(d.get(), time.Now())
	d.must(err)
	for _, x := range list {
		if x.ID == s.ID {
			return x
		}
	}
	d.Fatal("the snapshot has no row")
	return *s
}

func (d *dockerTest) alerts() string {
	d.Helper()
	list, err := d.db.ListAlerts(false, 0)
	d.must(err)
	out := []string{}
	for _, a := range list {
		if a.Subject == d.name {
			out = append(out, a.Kind+" "+a.Severity+": "+a.Message)
		}
	}
	return strings.Join(out, "\n")
}

// writer commits rows one by one until it's stopped, and fails if one
// commit fails.
func (d *dockerTest) writer() (stop func()) {
	d.sql(`CREATE TABLE IF NOT EXISTS log (id bigserial PRIMARY KEY, at timestamptz NOT NULL DEFAULT clock_timestamp(), v text DEFAULT md5(random()::text))`)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	name := containerName(d.name, d.get().Primary().Number)
	go func() {
		_, err := d.n.Exec(ctx, name, "postgres", "sh", "-c",
			`echo 'INSERT INTO log DEFAULT VALUES;' > /tmp/w.sql; rm -f /tmp/stop
while [ ! -f /tmp/stop ]; do pgbench -n -c 4 -T 1 -f /tmp/w.sql postgres >/dev/null || exit 1; done`)
		done <- err
	}()
	return func() {
		d.Helper()
		defer cancel()
		_, err := d.n.Exec(ctx, name, "postgres", "touch", "/tmp/stop")
		d.must(err)
		if err := <-done; err != nil {
			logs, _ := d.n.logs(ctx, name, "60")
			d.Fatalf("writing: %v\nPostgreSQL's log:\n%s", err, logs)
		}
	}
}

// restored restores to a moment, in a volume of the test's, and answers a
// query there.
func (d *dockerTest) restored(moment, query string) string {
	d.Helper()
	ctx, db := context.Background(), d.get()
	t := targetOf(db, db.Primary())
	vol := t.in.Data + ".restored"
	_, err := d.n.cli.VolumeCreate(ctx, volume.CreateOptions{Name: vol})
	d.must(err)
	defer func() { d.must(d.n.cli.VolumeRemove(ctx, vol, true)) }()
	c := d.m.driver.Container(t.spec, t.in)
	binds := append([]string{vol + ":/restored"}, c.Binds[1:]...)
	out, err := d.n.Helper(ctx, Helper{Stanza: db.Stanza, Image: db.Image, Binds: binds, Snapshot: true, Cmd: []string{"bash", "-euc", `
mkdir /restored/data; chown -R postgres /restored; chmod 700 /restored/data; cd /restored
gosu postgres /opt/docktrine/pgbackrest --config=/etc/docktrine/pgbackrest.conf --stanza=$1 --pg1-path=/restored/data \
	--type=time --target="$2" --target-action=promote restore
gosu postgres "$(ls -d /usr/lib/postgresql/*/bin)/pg_ctl" -D /restored/data -s -w -t 120 -l /restored/log -o "-c config_file=/etc/docktrine/postgresql.conf \
	-c data_directory=/restored/data -c archive_command=true -c unix_socket_directories=/tmp -c listen_addresses=" start || { cat /restored/log; exit 1; }
until [ "$(gosu postgres psql -XAtq -h /tmp -c 'SELECT pg_is_in_recovery()')" = f ]; do sleep 0.2; done
gosu postgres psql -XAtq -h /tmp -v ON_ERROR_STOP=1 -c "$3"`, "sh", db.Stanza, moment, query}})
	d.must(err)
	return out
}

func (d *dockerTest) snapshots(version string) {
	d.create(version)
	d.expect(database.ManagedRunning)
	// Not before 03:00, and archiving from the first look on
	d.watch()
	if s := d.summary(); s.Targets[0].State != database.TargetOK || s.Last != nil || s.Running != nil || s.Targets[0].From != nil {
		d.Fatalf("after the first look: %+v", s)
	}
	d.write()
	stop := d.writer()
	first := d.snapshot()
	if first.Status != database.SnapshotOK || first.Type != "full" || first.Label == "" || first.SizeBytes == 0 || first.DataBytes < first.SizeBytes ||
		first.Note != "a note" || first.CreatedBy != "test" {
		d.Fatalf("the first: %+v", first)
	}
	time.Sleep(time.Second)
	second := d.snapshot()
	if second.Status != database.SnapshotOK || second.Type != "incremental" || second.SizeBytes >= first.SizeBytes {
		d.Fatalf("the second: %+v, after %+v", second, first)
	}
	// After the last snapshot: what only the log has
	time.Sleep(2 * time.Second)
	moment := d.sql(`SELECT clock_timestamp()`)
	time.Sleep(time.Second)
	d.sql(`DROP TABLE t`)
	time.Sleep(time.Second)
	stop()
	const query = `SELECT count(*) || ' ' || md5(string_agg(id || v, '' ORDER BY id)) FROM log`
	// By when they were written: a commit just after the moment isn't there
	want := d.sql(query + ` WHERE at < '` + moment + `'::timestamptz - interval '100 ms'`)
	pause := d.sql(`SELECT max(gap) < interval '2 seconds' FROM (SELECT at - lag(at) OVER (ORDER BY at) AS gap FROM log) g`)
	if pause != "t" {
		d.Errorf("writing stood still for over 2 seconds")
	}
	d.sql(`SELECT pg_switch_wal()`)
	for i := 0; ; i++ {
		d.watch()
		if d.summary().Targets[0].WaitingBytes == 0 {
			break
		}
		if i == 30 {
			d.Fatal("the log isn't archived")
		}
		time.Sleep(time.Second)
	}
	got := d.restored(moment, query+` WHERE at < '`+moment+`'::timestamptz - interval '100 ms'`)
	if got != want || strings.HasPrefix(want, "0 ") {
		d.Errorf("restored %s, want %s", got, want)
	}
	if n := d.restored(moment, `SELECT count(*) FROM t`); n != fmt.Sprint(rows) {
		d.Errorf("the table dropped later has %s rows", n)
	}
	s := d.summary()
	if at := s.Targets[0]; at.State != database.TargetOK || !at.From.Equal(*first.FinishedAt) || time.Since(*at.To) > 2*time.Minute ||
		len(at.Gaps) != 0 || at.UsedBytes < first.SizeBytes || at.DiskTotal == 0 {
		d.Errorf("target %+v", at)
	}
	if a := d.alerts(); a != "" {
		d.Errorf("alerts: %s", a)
	}

	// Destroyed with its data, its snapshots go too
	db := d.get()
	plan, err := d.m.PlanDestroy(db, true)
	d.must(err)
	if !strings.Contains(strings.Join(plan.Removes, ";"), "snapshots "+SnapshotsDir()+"/"+db.Stanza) {
		d.Errorf("plan %+v", plan)
	}
	_, _, err = d.m.Destroy(db, true, "test")
	d.must(err)
	d.m.wg.Wait()
	d.noSnapshots(db.Stanza)
}

func (d *dockerTest) noSnapshots(stanza string) {
	d.Helper()
	out, err := deploy.RunHelper(context.Background(), d.n.cli, []string{SnapshotsDir() + ":/s"}, "ls", "/s")
	d.must(err)
	if strings.Contains(out, stanza) {
		d.Errorf("its snapshots are still there: %s", out)
	}
}

// helper waits for the container that takes a snapshot.
func (d *dockerTest) helper() string {
	d.Helper()
	for range 600 {
		list, err := d.n.cli.ContainerList(context.Background(), container.ListOptions{Filters: filters.NewArgs(
			filters.Arg("label", labelSnapshot), filters.Arg("label", LabelID+"="+d.get().Stanza))})
		d.must(err)
		for _, c := range list {
			if strings.Contains(c.Command, " backup") {
				return c.ID
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	d.Fatal("no snapshot is taken")
	return ""
}

// heldDriver keeps the next snapshot from finishing: pgBackRest reads the list
// of tablespaces, which a transaction has locked.
type heldDriver struct {
	Driver
	hold func()
}

func (h *heldDriver) Snapshot(ctx context.Context, n Node, s Spec, in Instance, s3 *S3, full bool) error {
	if h.hold != nil {
		h.hold()
		h.hold = nil
	}
	return h.Driver.Snapshot(ctx, n, s, in, s3, full)
}

// holdNext makes the next snapshot wait until release, or until PostgreSQL stops.
func (d *dockerTest) holdNext() (release func()) {
	d.Helper()
	ctx, name := context.Background(), containerName(d.name, 1)
	_, err := d.n.Exec(ctx, name, "postgres", "rm", "-f", "/tmp/held", "/tmp/release")
	d.must(err)
	d.m.driver = &heldDriver{Driver: d.m.driver, hold: func() {
		go func() {
			_, _ = d.n.Exec(ctx, name, "postgres", "sh", "-c", `printf '%s\n' 'BEGIN;' 'LOCK TABLE pg_catalog.pg_tablespace;' \
	'\! touch /tmp/held; while [ ! -f /tmp/release ]; do sleep 0.1; done' 'COMMIT;' | psql -XAtq -v ON_ERROR_STOP=1 -d postgres`)
		}()
		if _, err := d.n.Exec(ctx, name, "postgres", "sh", "-c", `i=0; while [ ! -f /tmp/held ]; do i=$((i+1)); [ $i -lt 600 ] || exit 1; sleep 0.1; done`); err != nil {
			d.Errorf("holding the snapshot: %v", err)
		}
	}}
	return func() {
		d.Helper()
		_, err := d.n.Exec(ctx, name, "postgres", "touch", "/tmp/release")
		d.must(err)
	}
}

func (d *dockerTest) snapshotCutShort() {
	d.create("")
	d.expect(database.ManagedRunning)
	d.watch()
	// Large enough that it takes a moment
	d.sql(`CREATE TABLE big AS SELECT i, md5(random()::text) || md5(random()::text) AS v FROM generate_series(1, 3000000) i`)
	ctx := context.Background()

	// Its helper killed: PostgreSQL doesn't notice
	stop := d.writer()
	started := d.sql(`SELECT pg_postmaster_start_time()`)
	release := d.holdNext()
	_, err := d.m.Snapshot(d.get(), "", "test")
	d.must(err)
	if _, err := d.m.Snapshot(d.get(), "", "test"); !errors.Is(err, database.ErrSnapshotRunning) {
		d.Errorf("a second at once: %v", err)
	}
	d.must(d.n.cli.ContainerKill(ctx, d.helper(), "KILL"))
	release()
	d.m.wg.Wait()
	d.watch()
	if s := d.summary(); s.Failed == nil || !strings.Contains(s.Failed.Message, "137") || s.Last != nil {
		d.Errorf("after its helper was killed: %+v", s)
	}
	if a := d.alerts(); !strings.Contains(a, "database-snapshot warning") || !strings.Contains(a, "It has no good one") {
		d.Errorf("alerts: %s", a)
	}
	stop()
	if got := d.sql(`SELECT pg_postmaster_start_time()`); got != started {
		d.Errorf("PostgreSQL started again")
	}

	// Docktrine killed with one going: the next one goes on
	d.m.beforeSnapshot = func(*database.ManagedSnapshot) error { return errKilled }
	s, err := d.m.Snapshot(d.get(), "", "test")
	d.must(err)
	d.m.wg.Wait()
	if d.summary().Running == nil {
		d.Fatal("its row isn't running")
	}
	d.m = New(d.db, d.m.driver)
	d.watch()
	d.m.wg.Wait()
	if last := d.summary().Last; last == nil || last.ID != s.ID {
		d.Errorf("after a restart: %+v", d.summary())
	}
	d.watch()
	if a := d.alerts(); a != "" {
		d.Errorf("still open: %s", a)
	}

	// Stopped with one going: that isn't a failure
	d.sql(`UPDATE big SET v = md5(v) || md5(random()::text)`)
	d.holdNext()
	_, err = d.m.Snapshot(d.get(), "", "test")
	d.must(err)
	d.helper()
	_, _, err = d.m.Stop(d.get(), "test")
	d.must(err)
	d.m.wg.Wait()
	d.expect(database.ManagedStopped)
	d.watch()
	_, list, err := d.m.Snapshots(d.get(), time.Now())
	d.must(err)
	if list[0].Status != database.SnapshotCancelled || d.alerts() != "" {
		d.Errorf("after stopping: %+v, alerts %q", list[0], d.alerts())
	}
	if _, err := d.m.Snapshot(d.get(), "", "test"); !errors.Is(err, database.ErrDatabaseState) {
		d.Errorf("of a stopped one: %v", err)
	}
	_, _, err = d.m.Start(d.get(), "test")
	d.must(err)
	d.m.wg.Wait()
	if s := d.snapshot(); s.Status != database.SnapshotOK || s.Type != "incremental" {
		d.Errorf("after starting again: %+v", s)
	}

	// New settings that restart it end one too, and none is taken meanwhile
	d.holdNext()
	cut, err := d.m.Snapshot(d.get(), "", "test")
	d.must(err)
	d.helper()
	var meanwhile error
	d.m.before = func(_ *database.ManagedOperation, p string) error {
		if p == "ready" {
			_, meanwhile = d.m.Snapshot(d.get(), "", "test")
		}
		return nil
	}
	_, why := d.configure(ConfigureRequest{Settings: map[string]*string{"max_connections": ptr("60")}})
	d.m.before = nil
	d.m.wg.Wait()
	if got := d.sql("SHOW max_connections"); why != "" || got != "60" {
		d.Errorf("new settings: %q, max_connections %s", why, got)
	}
	if !errors.Is(meanwhile, database.ErrDatabaseBusy) {
		d.Errorf("a snapshot while they're applied: %v", meanwhile)
	}
	_, list, err = d.m.Snapshots(d.get(), time.Now())
	d.must(err)
	if list[0].ID != cut.ID || list[0].Status != database.SnapshotCancelled {
		d.Errorf("the one it cut short: %+v", list[0])
	}
	// Those that don't restart it leave one alone, and archiving stays on
	release = d.holdNext()
	kept, err := d.m.Snapshot(d.get(), "", "test")
	d.must(err)
	d.helper()
	db, op, err := d.m.Configure(ctx, d.get(), ConfigureRequest{Settings: map[string]*string{"work_mem": ptr("5MB")}}, "test")
	release()
	if why := d.done(db, op, err); why != "" {
		d.Errorf("without a restart: %s", why)
	}
	d.watch()
	if s := d.summary(); s.Last == nil || s.Last.ID != kept.ID || s.Targets[0].State != database.TargetOK || len(s.Targets[0].Gaps) > 0 {
		d.Errorf("after new settings: %+v", s)
	}
}

// waiting looks until some of the log waits, or none does.
func (d *dockerTest) waiting(want bool) {
	d.Helper()
	for range 80 {
		d.watch()
		if (d.summary().Targets[0].WaitingBytes > 0) == want {
			return
		}
		time.Sleep(time.Second)
	}
	d.Fatalf("waiting isn't %t: %+v", want, d.summary().Targets[0])
}

// The place for them can't be written: the log waits, nothing is lost, and
// PostgreSQL isn't bothered.
func (d *dockerTest) snapshotNoPlace() {
	d.create("")
	d.expect(database.ManagedRunning)
	d.watch()
	d.write()
	if s := d.snapshot(); s.Status != database.SnapshotOK {
		d.Fatalf("%+v", s)
	}
	root := func(script string) {
		d.Helper()
		_, err := deploy.RunHelper(context.Background(), d.n.cli, []string{SnapshotsDir() + "/" + d.get().Stanza + ":/s"}, "sh", "-ec", script)
		d.must(err)
	}
	started := d.sql(`SELECT pg_postmaster_start_time()`)
	stop := d.writer()
	root(`chmod 0 /s/archive`)
	d.sql(`SELECT pg_switch_wal()`)
	d.waiting(true)
	if s := d.snapshot(); s.Status != database.SnapshotFailed || s.Message == "" {
		d.Errorf("without a place: %+v", s)
	}
	root(`chmod 750 /s/archive`)
	d.waiting(false)
	if s := d.snapshot(); s.Status != database.SnapshotOK || len(d.summary().Targets[0].Gaps) != 0 {
		d.Errorf("with it back: %+v %+v", s, d.summary().Targets[0])
	}
	stop()
	if crashed := d.sql(`SELECT pg_postmaster_start_time()`); crashed != started {
		d.Errorf("PostgreSQL started again")
	}
}

// No room: refused at first, then paused, while the database runs on.
func (d *dockerTest) snapshotNoRoom() {
	d.create("")
	d.expect(database.ManagedRunning)
	d.watch()
	d.m.reserve = diskReserveForTests
	d.write()
	if s := d.snapshot(); s.Status != database.SnapshotOK {
		d.Fatalf("%+v", s)
	}
	stop := d.writer()
	free := d.summary().Targets[0].DiskFree
	d.m.reserve = func(int64) int64 { return free * 2 }
	if s := d.snapshot(); s.Status != database.SnapshotFailed || !strings.Contains(s.Message, "not enough room") {
		d.Errorf("without room: %+v", s)
	}
	d.watch()
	s := d.summary().Targets[0]
	if s.State != database.TargetPaused || s.PausedAt == nil || !strings.Contains(d.alerts(), "database-archive critical") {
		d.Errorf("without room: %+v, alerts %q", s, d.alerts())
	}
	if _, err := d.m.Snapshot(d.get(), "", "test"); !errors.Is(err, database.ErrDatabaseState) {
		d.Errorf("a snapshot while paused: %v", err)
	}
	for range 3 {
		d.sql(`SELECT pg_switch_wal()`)
		time.Sleep(500 * time.Millisecond)
	}
	d.waiting(false)
	if to := d.summary().Targets[0].To; to.After(*s.PausedAt) {
		d.Errorf("paused at %s, and can be restored to %s", s.PausedAt, to)
	}

	// Room again: it goes on with a snapshot, and the hole is known
	d.m.reserve = diskReserveForTests
	d.watch()
	d.m.wg.Wait()
	d.watch()
	stop()
	s = d.summary().Targets[0]
	if s.State != database.TargetOK || s.PausedAt != nil || len(s.Gaps) != 1 || s.Gaps[0].To == nil || !s.Gaps[0].To.After(s.Gaps[0].From) {
		d.Errorf("with room again: %+v", s)
	}
	if a := d.alerts(); a != "" {
		d.Errorf("still open: %s", a)
	}
}

// The machine that runs the tests may have little room itself.
func diskReserveForTests(int64) int64 { return 1 << 20 }
