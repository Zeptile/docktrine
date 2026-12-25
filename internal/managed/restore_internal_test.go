package managed

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types/network"
)

func TestRestorePoint(t *testing.T) {
	db := openDB(t)
	op, err := db.CreateManagedDatabase(&database.ManagedDatabase{Name: "shop-db", Engine: PostgreSQL, Version: "18", Image: "x", MemoryMB: 512, Stanza: "s"},
		"local", "volume", database.OperationParams{}, "test")
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	m := New(db, nil)
	d, err := db.GetManagedDatabaseByID(op.DatabaseID)
	must(err)
	now := at("2026-12-24 12:00")
	none := now.Add(-time.Hour)
	if _, _, err := m.restorePoint(d, &RestoreRequest{Time: &none}, now); err == nil || !strings.Contains(err.Error(), "no snapshot") {
		t.Errorf("without a snapshot: %v", err)
	}
	node, err := db.EnsureManagedTarget(d.ID, database.TargetNode)
	must(err)
	snap := func(label, stop string) database.ManagedSnapshot {
		end := at(stop)
		return database.ManagedSnapshot{Label: label, Type: "full", Status: database.SnapshotOK, StartedAt: end.Add(-time.Minute), FinishedAt: &end}
	}
	back := at("2026-12-23 03:00")
	must(db.SyncManagedTarget(node, []database.ManagedSnapshot{snap("one", "2026-12-22 03:00"), snap("two", "2026-12-23 03:00")},
		[]database.ManagedGap{{From: at("2026-12-22 20:00"), To: &back}}, 1, now.AddDate(0, 0, -7)))
	must(db.SetManagedArchivedTo(node.ID, now.Add(-time.Minute)))

	for _, c := range []struct {
		time, snapshot string
		exact          bool
		refused        string
	}{
		{"2026-12-22 19:00:00", "one", false, ""},
		{"2026-12-22 03:00:00", "one", true, ""},
		{"2026-12-23 03:00:00", "two", true, ""},
		{"2026-12-23 03:00:01", "two", false, ""},
		{"2026-12-24 11:58:59", "two", false, ""},
		{"2026-12-22 02:59:59", "", false, "too long ago: the oldest that can be restored is 2026-12-22 03:00:00 UTC"},
		{"2026-12-22 23:00:00", "", false, "nearest that can are 2026-12-22 20:00:00 UTC and 2026-12-23 03:00:00 UTC"},
		{"2026-12-24 11:59:30", "", false, "try again in a minute"},
		{"2026-12-24 12:00:30", "", false, "hasn't come yet"},
	} {
		moment, err := time.Parse(time.DateTime, c.time)
		must(err)
		p, _, err := m.restorePoint(d, &RestoreRequest{Time: &moment}, now)
		if c.refused != "" {
			if err == nil || !strings.Contains(err.Error(), c.refused) {
				t.Errorf("%s: %v", c.time, err)
			}
			continue
		}
		if err != nil || p.Snapshot != c.snapshot || p.Exact != c.exact || !p.Moment.Equal(moment) {
			t.Errorf("%s: %+v %v", c.time, p, err)
		}
	}
	list, err := db.ListManagedSnapshots(d.ID)
	must(err)
	if p, _, err := m.restorePoint(d, &RestoreRequest{Snapshot: list[1].ID}, now); err != nil || p.Snapshot != "one" || !p.Exact {
		t.Errorf("a snapshot: %+v %v", p, err)
	}
	for _, r := range []RestoreRequest{{}, {Time: &none, Snapshot: 1}, {Snapshot: 99}, {Time: &none, From: "tape"}, {Time: &none, From: "s3"}, {Snapshot: list[0].ID, From: "s3"}} {
		var bad *InvalidError
		if _, _, err := m.restorePoint(d, &r, now); !errors.As(err, &bad) {
			t.Errorf("%+v: %v", r, err)
		}
	}
}

// archived waits until all that was committed can be restored.
func (d *dockerTest) archived() {
	d.Helper()
	d.sql(`SELECT pg_switch_wal()`)
	// The range ends a minute ago
	now := time.Now()
	for i := 0; ; i++ {
		d.must(d.m.WatchSnapshots(context.Background(), now.Add(2*time.Minute)))
		s := d.summary()
		if s.Targets[0].WaitingBytes == 0 && s.Targets[0].State == database.TargetOK {
			break
		}
		if i == 30 {
			d.Fatalf("the log isn't archived: %+v", s.Targets[0])
		}
		time.Sleep(time.Second)
	}
	d.m.wg.Wait()
}

func (d *dockerTest) now() time.Time {
	d.Helper()
	time.Sleep(300 * time.Millisecond)
	at, err := time.Parse(time.RFC3339Nano, d.sql(`SELECT to_char(clock_timestamp() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')`))
	d.must(err)
	time.Sleep(300 * time.Millisecond)
	return at
}

// dropped is a database whose table t was dropped just after the moment.
func (d *dockerTest) dropped(version string) (moment time.Time, sum string) {
	d.Helper()
	d.create(version)
	d.expect(database.ManagedRunning)
	d.m.reserve = diskReserveForTests
	d.watch()
	d.sql(`CREATE TABLE early (i int PRIMARY KEY)`)
	if s := d.snapshot(); s.Status != database.SnapshotOK {
		d.Fatalf("%+v", s)
	}
	time.Sleep(time.Second)
	sum = d.write()
	moment = d.now()
	d.sql(`DROP TABLE t`)
	d.archived()
	return moment, sum
}

func (d *dockerTest) lastOp() database.ManagedOperation {
	d.Helper()
	ops, err := d.db.ListManagedOperations(d.get().ID, 1)
	d.must(err)
	return ops[0]
}

func (d *dockerTest) back(moment time.Time) {
	d.Helper()
	_, _, err := d.m.Restore(context.Background(), d.get(), RestoreRequest{Time: &moment, InPlace: true}, "test")
	d.must(err)
	d.m.wg.Wait()
}

func (d *dockerTest) has(table string) bool {
	d.Helper()
	return d.sql(`SELECT to_regclass('`+table+`') IS NOT NULL`) == "t"
}

// signsIn tries a password the way a client does.
func (d *dockerTest) signsIn(user, password, inner string) bool {
	d.Helper()
	_, err := d.n.Exec(context.Background(), containerName(d.name, d.get().Primary().Number), "postgres", "sh", "-c",
		`PGPASSWORD="$1" psql -XAtq -h "$(hostname -i)" -U "$2" -d "$3" -c 'SELECT 1'`, "sh", password, user, inner)
	return err == nil
}

// volumes are the numbers of the instances that have a data volume.
func (d *dockerTest) volumes() string {
	d.Helper()
	list := ""
	for _, x := range d.left() {
		if n, ok := strings.CutPrefix(x, "volume docktrine-db."+d.name+"."); ok && !strings.Contains(n, ".") {
			list += n
		}
	}
	numbers := []byte(list)
	slices.Sort(numbers)
	return string(numbers)
}

func (d *dockerTest) restores(version string, copied *dockerTest) {
	ctx := context.Background()
	d.create(version)
	source := d.expect(database.ManagedRunning)
	d.m.reserve = diskReserveForTests
	d.watch()
	d.must(d.m.AddInner(ctx, d.get(), "shop"))
	user := func(name string) *NewPassword {
		p, err := d.m.AddUser(ctx, d.get(), UserRequest{Name: name, Database: "shop", Rights: "read"})
		d.must(err)
		return p
	}
	sam, kim := user("sam"), user("kim")
	d.snapshot()
	time.Sleep(time.Second)
	sum := d.write()
	stop := d.writer()
	time.Sleep(time.Second)
	moment := d.now()
	d.sql(`DROP TABLE t`)
	time.Sleep(time.Second)
	stop()
	const logged = `SELECT count(*) || ' ' || md5(string_agg(id || v, '' ORDER BY id)) FROM log`
	before := ` WHERE at < '` + moment.Format(time.RFC3339Nano) + `'::timestamptz - interval '100 ms'`
	want := d.sql(logged + before)
	// Since then: another password, one user removed and one added
	again, err := d.m.SetUserPassword(ctx, d.get(), "sam")
	d.must(err)
	d.must(d.m.RemoveUser(ctx, d.get(), "kim"))
	user("new")
	d.archived()

	// Into a new database, while the first goes on
	copied.m = d.m
	copied.db = d.db
	plan, err := d.m.PlanRestore(ctx, d.get(), RestoreRequest{Time: &moment, Name: copied.name})
	d.must(err)
	if failed(plan.Checks) || plan.From != database.TargetNode || !plan.Moment.Equal(moment) {
		d.Fatalf("plan %+v", plan)
	}
	stop = d.writer()
	db, op, err := d.m.Restore(ctx, d.get(), RestoreRequest{Time: &moment, Name: copied.name}, "test")
	d.must(err)
	copied.stanzas[db.Stanza] = true
	if !slices.Contains(op.Phases, "restore") || slices.Contains(op.Phases, "init") {
		d.Errorf("phases %v", op.Phases)
	}
	d.m.wg.Wait()
	stop()
	copied.expect(database.ManagedRunning)
	if got := copied.sum(); got != sum {
		d.Errorf("the dropped table: %s, want %s", got, sum)
	}
	if got := copied.sql(logged + before); got != want || strings.HasPrefix(want, "0 ") {
		d.Errorf("the log: %s, want %s", got, want)
	}
	if n := copied.sql(`SELECT count(*) FROM log WHERE at > '` + moment.Format(time.RFC3339Nano) + `'`); n != "0" {
		d.Errorf("%s rows are from after the moment", n)
	}
	if d.has("t") || copied.has("pg_catalog.bt_metap") || copied.sql(`SELECT count(*) FROM pg_extension WHERE extname = 'amcheck'`) != "0" {
		d.Error("the first got the table back, or the copy an extension")
	}
	if !copied.signsIn("sam", sam.Password, "shop") || !copied.signsIn("kim", kim.Password, "shop") {
		d.Error("the copy has other passwords than at that moment")
	}
	if db := copied.get(); db.Epoch != 2 || db.Primary().RestoredTo == nil || !db.Primary().RestoredTo.Equal(moment) || db.Retired() != nil {
		d.Errorf("the copy %+v", db)
	}
	// It has snapshots of its own, apart from the first one's
	inventory := func() int { _, list, err := d.m.Snapshots(d.get(), time.Now()); d.must(err); return len(list) }
	had := inventory()
	copied.archived()
	if s := copied.snapshot(); s.Status != database.SnapshotOK {
		d.Errorf("the copy's snapshot: %+v", s)
	}
	if inventory() != had {
		d.Error("the copy's snapshots are among the first one's")
	}

	// In place
	d.sql(`CREATE TABLE late (i int)`)
	d.back(moment)
	d.expect(database.ManagedRunning)
	if o := d.lastOp(); o.Status != database.OperationSucceeded {
		d.Fatalf("%s: %s\n%s", o.Status, o.Message, o.Log)
	} else if !strings.Contains(o.Log, "new") {
		d.Errorf("nobody says that a user is gone:\n%s", o.Log)
	}
	if got := d.sum(); got != sum || d.has("late") || d.sql(logged+before) != want {
		d.Errorf("in place: %s, want %s", got, sum)
	}
	if !d.signsIn("sam", again.Password, "shop") || d.signsIn("sam", sam.Password, "shop") || d.signsIn("kim", kim.Password, "shop") {
		d.Error("who signs in isn't as it was before the restore")
	}
	db = d.get()
	if db.Primary().Number != 2 || db.Retired() == nil || db.Retired().Number != 1 || db.Epoch != 2 || d.volumes() != "12" {
		d.Fatalf("after it: %+v, volumes %s", db, d.volumes())
	}
	if _, _, err := d.m.Restore(ctx, db, RestoreRequest{Time: &moment, InPlace: true}, "test"); !errors.Is(err, database.ErrRestoreOpen) {
		d.Errorf("again without confirming: %v", err)
	}
	// A new snapshot at once, and the time without one is a gap
	d.m.wg.Wait()
	d.archived()
	s := d.summary().Targets[0]
	if len(s.Gaps) != 1 || s.Gaps[0].To == nil || !s.Gaps[0].To.After(*db.Retired().RetiredAt) || s.PausedAt != nil {
		d.Errorf("what can be restored now: %+v", s)
	}
	time.Sleep(time.Second)
	d.sql(`CREATE TABLE second (i int)`)
	second := d.now()
	d.sql(`DROP TABLE second`)
	d.archived()

	if _, _, err := d.m.ConfirmRestore(d.get(), "test"); err != nil {
		d.Fatal(err)
	}
	d.m.wg.Wait()
	if db := d.expect(database.ManagedRunning); db.Retired() != nil || d.volumes() != "2" || !d.has("t") {
		d.Errorf("confirmed: %+v, volumes %s", db, d.volumes())
	}
	if _, _, err := d.m.UndoRestore(d.get(), "test"); !errors.Is(err, database.ErrNoRestore) {
		d.Errorf("back after confirming: %v", err)
	}

	// Again, to after the first restore and then to before it: each on its
	// own timeline
	d.back(second)
	if !d.has("second") || !d.has("t") || d.get().Epoch != 3 {
		d.Errorf("to after the first restore: %+v\n%s", d.get(), d.lastOp().Log)
	}
	d.sql(`CREATE TABLE lost (i int)`)
	if _, _, err := d.m.UndoRestore(d.get(), "test"); err != nil {
		d.Fatal(err)
	}
	d.m.wg.Wait()
	if db := d.expect(database.ManagedRunning); d.has("second") || d.has("lost") || !d.has("t") || db.Primary().Number != 2 || db.Retired() != nil || d.volumes() != "2" {
		d.Errorf("gone back: %+v, volumes %s\n%s", db, d.volumes(), d.lastOp().Log)
	}
	d.archived()
	if s := d.summary(); s.Targets[0].State != database.TargetOK || s.Failed != nil {
		d.Errorf("snapshots after going back: %+v", s)
	}
	d.back(moment)
	if db := d.expect(database.ManagedRunning); d.sum() != sum || db.Epoch != 4 || db.Primary().Number != 4 {
		d.Errorf("to the first moment again: %+v\n%s", db, d.lastOp().Log)
	}
	d.archived()
	if a := d.alerts(); a != "" {
		d.Errorf("alerts: %s", a)
	}
	// What was restored destroyed, with what it replaced
	if _, _, err := d.m.Destroy(d.get(), true, "test"); err != nil {
		d.Fatal(err)
	}
	d.m.wg.Wait()
	d.nothingLeft()
	d.noSnapshots(source.Stanza)
}

func (d *dockerTest) restoreFails(phase string) {
	moment, sum := d.dropped("18")
	d.at(phase, errors.New("no luck"))
	d.back(moment)
	d.m.before = nil
	db, op := d.expect(database.ManagedRunning), d.lastOp()
	if op.Status != database.OperationFailed || !strings.Contains(op.Message, "no luck") {
		d.Fatalf("%s: %s", op.Status, op.Message)
	}
	if slices.Contains([]string{"publish", "container", "ready", "refuse", "tidy"}, phase) {
		// It has the name already, and what it replaced is there to go back to
		if db.Primary().Number != 2 || db.Retired() == nil || d.volumes() != "12" {
			d.Errorf("%+v, volumes %s", db, d.volumes())
		}
		if phase != "publish" && d.sum() != sum {
			d.Error("the table isn't back")
		}
		return
	}
	if db.Primary().Number != 1 || len(db.Instances) != 1 || d.volumes() != "1" || d.has("t") || !strings.Contains(op.Message, "Nothing was changed") {
		d.Errorf("%+v, volumes %s: %s", db, d.volumes(), op.Message)
	}
	// And then it works
	d.archived()
	d.back(moment)
	if op := d.lastOp(); op.Status != database.OperationSucceeded || d.sum() != sum {
		d.Errorf("again: %s\n%s", op.Message, op.Log)
	}
}

func (d *dockerTest) restoreKilled(phase string) {
	moment, sum := d.dropped("18")
	d.at(phase, errKilled)
	d.back(moment)
	if op := d.lastOp(); op.Status != database.OperationRunning || op.Phase != phase {
		d.Fatalf("killed: %+v", op)
	}
	reserve := d.m.reserve
	d.restart()
	d.m.reserve = reserve
	if op := d.lastOp(); op.Status != database.OperationSucceeded {
		d.Fatalf("%s\n%s", op.Message, op.Log)
	}
	if db := d.expect(database.ManagedRunning); db.Primary().Number != 2 || d.sum() != sum || d.volumes() != "12" {
		d.Errorf("%+v, volumes %s", db, d.volumes())
	}

	// Going back as well, where it has such a phase
	d.m.wg.Wait()
	d.at(phase, errKilled)
	_, begun, err := d.m.UndoRestore(d.get(), "test")
	d.must(err)
	d.m.wg.Wait()
	d.restart()
	if db, op := d.expect(database.ManagedRunning), d.lastOp(); begun.ID != op.ID || op.Status != database.OperationSucceeded || db.Primary().Number != 1 || d.has("t") || d.volumes() != "1" {
		d.Errorf("gone back: %+v, volumes %s\n%s", db, d.volumes(), op.Log)
	}
}

func (d *dockerTest) restoreStopped() {
	moment, sum := d.dropped("18")
	_, _, err := d.m.Stop(d.get(), "test")
	d.must(err)
	d.m.wg.Wait()
	d.back(moment)
	if op := d.lastOp(); op.Status != database.OperationSucceeded || d.expect(database.ManagedRunning).Primary().Number != 2 || d.sum() != sum {
		d.Fatalf("%s\n%s", op.Message, op.Log)
	}
	// Stopped again, going back starts it
	_, _, err = d.m.Stop(d.get(), "test")
	d.must(err)
	d.m.wg.Wait()
	_, _, err = d.m.UndoRestore(d.get(), "test")
	d.must(err)
	d.m.wg.Wait()
	db, op := d.expect(database.ManagedRunning), d.lastOp()
	// No snapshot could be taken of it, so it's kept
	if db.Primary().Number != 1 || db.Retired() == nil || d.has("t") || d.volumes() != "12" {
		d.Errorf("%+v\n%s", db, op.Log)
	}
}

// restoreDamaged: a page that the disk broke, before the snapshot. In place
// the database keeps what it has; a new one may be all there is left.
func (d *dockerTest) restoreDamaged(copied *dockerTest) {
	ctx := context.Background()
	d.create("18")
	d.m.reserve = diskReserveForTests
	d.watch()
	d.write()
	d.sql(`CREATE TABLE fine AS SELECT 7 AS n`)
	d.sql(`CHECKPOINT`)
	_, err := d.n.Exec(ctx, containerName(d.name, 1), "postgres", "sh", "-c",
		`printf 'broken by a disk' | dd of="$PGDATA/$1" bs=1 seek=12000 conv=notrunc 2>&1`, "sh", d.sql(`SELECT pg_relation_filepath('t')`))
	d.must(err)
	if s := d.snapshot(); s.Status != database.SnapshotOK || s.Message == "" {
		d.Fatalf("the snapshot doesn't say it: %+v", s)
	}
	_, list, err := d.m.Snapshots(d.get(), time.Now())
	d.must(err)
	_, _, err = d.m.Restore(ctx, d.get(), RestoreRequest{Snapshot: list[0].ID, InPlace: true}, "test")
	d.must(err)
	d.m.wg.Wait()
	if op := d.lastOp(); op.Status != database.OperationFailed || !strings.Contains(op.Message, "is damaged") || d.volumes() != "1" || d.expect(database.ManagedRunning).Primary().Number != 1 {
		d.Errorf("in place: %s %s\n%s", op.Status, op.Message, op.Log)
	}

	copied.m, copied.db = d.m, d.db
	db, _, err := d.m.Restore(ctx, d.get(), RestoreRequest{Snapshot: list[0].ID, Name: copied.name}, "test")
	d.must(err)
	copied.stanzas[db.Stanza] = true
	d.m.wg.Wait()
	db = copied.expect(database.ManagedRunning)
	if op := copied.lastOp(); op.Status != database.OperationSucceeded || !strings.Contains(op.Message, "damaged") || !strings.Contains(op.Log, "WARNING") || db.Message != "" || copied.sql(`SELECT n FROM fine`) != "7" {
		d.Errorf("into a new one: %s %q\n%s", op.Status, op.Message, op.Log)
	}
}

// restoreLinked: the apps go on with the secrets they have.
func (d *dockerTest) restoreLinked() {
	o := &outside{db: d.db}
	o.connect(d.m)
	db := d.create("18")
	d.m.reserve = diskReserveForTests
	networkOn(d.T, d.db)
	runs(d.T, d.db, manifest.Spec{App: "shop", Environment: "prod"})
	link := func(app string) string {
		d.ok(d.m.Link(db, LinkRequest{App: app, Environment: "prod"}, "test"))
		return d.secret(app, "prod", "DATABASE_URL")
	}
	old, blog := link("shop"), link("blog")
	d.watch()
	d.snapshot()
	time.Sleep(time.Second)
	d.works(old, `CREATE TABLE orders AS SELECT 7 AS n; SELECT n FROM orders`, "7")
	moment := d.now()
	d.works(old, `DROP TABLE orders; SELECT 1`, "1")
	// Since then: another password, an app that is gone and one that is new
	d.ok(d.m.Rotate(db, "shop", "prod", "test"))
	shop := d.secret("shop", "prod", "DATABASE_URL")
	d.ok(d.m.Unlink(db, "blog", "prod", false, "test"))
	late := link("late")
	d.works(late, `CREATE TABLE mine AS SELECT 1 AS n; SELECT n FROM mine`, "1")
	d.archived()

	plan, err := d.m.PlanRestore(context.Background(), d.get(), RestoreRequest{Time: &moment, InPlace: true})
	d.must(err)
	if len(plan.Apps) != 2 || !slices.ContainsFunc(plan.Checks, func(c deploy.Check) bool { return strings.Contains(c.Title, "late/prod was linked after") }) {
		d.Errorf("plan %+v", plan)
	}
	routed := func() {
		d.Helper()
		routes, err := d.db.ListLBRoutes()
		d.must(err)
		if len(routes) != 1 || routes[0].Backends[0].Address != "127.0.0.1:"+strconv.Itoa(d.get().Primary().NodePort) {
			d.Errorf("its name doesn't lead to it: %+v", routes)
		}
		d.refused(old, "SELECT 1", "password authentication failed")
		d.refused(blog, "SELECT 1", "")
	}
	d.back(moment)
	if op := d.lastOp(); op.Status != database.OperationSucceeded {
		d.Fatalf("%s\n%s", op.Message, op.Log)
	}
	d.works(shop, `SELECT n FROM orders`, "7")
	d.works(shop, `ALTER TABLE orders ADD COLUMN more int; SELECT current_user`, "shop")
	d.works(late, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public'`, "0")
	d.works(late, `CREATE TABLE again (i int); SELECT 1`, "1")
	routed()

	// Stopped, it can't be asked: the passwords come from the secrets
	_, _, err = d.m.ConfirmRestore(d.get(), "test")
	d.must(err)
	d.m.wg.Wait()
	d.archived()
	_, _, err = d.m.Stop(d.get(), "test")
	d.must(err)
	d.m.wg.Wait()
	d.back(moment)
	if op := d.lastOp(); op.Status != database.OperationSucceeded {
		d.Fatalf("while stopped: %s\n%s", op.Message, op.Log)
	}
	d.works(shop, `SELECT n FROM orders`, "7")
	d.works(late, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public'`, "0")
	routed()

	ops, err := d.db.ListManagedOperations(db.ID, 50)
	d.must(err)
	for _, op := range ops {
		for _, url := range []string{old, shop, blog, late} {
			if password := strings.Split(strings.SplitN(url, ":", 3)[2], "@")[0]; strings.Contains(op.Log+op.Message, password) {
				d.Error("a password is in the log")
			}
		}
	}
}

func (d *dockerTest) restoreRefused(copied *dockerTest) {
	ctx := context.Background()
	moment, sum := d.dropped("18")
	copied.m, copied.db = d.m, d.db

	// Nothing is committed for a while: no commit to stop at
	quiet := time.Now()
	time.Sleep(2 * time.Second)
	d.archived()
	into := func(at time.Time) database.ManagedOperation {
		db, _, err := d.m.Restore(ctx, d.get(), RestoreRequest{Time: &at, Name: copied.name}, "test")
		d.must(err)
		copied.stanzas[db.Stanza] = true
		d.m.wg.Wait()
		return copied.lastOp()
	}
	if op := into(quiet); op.Status != database.OperationSucceeded || copied.has("t") || !copied.has("early") {
		d.Fatalf("a quiet time: %s\n%s", op.Message, op.Log)
	}
	_, _, err := d.m.Destroy(copied.get(), true, "test")
	d.must(err)
	d.m.wg.Wait()

	// No room: known before it, and found out during it
	d.m.reserve = func(total int64) int64 { return total }
	var refused *PreflightError
	if _, _, err := d.m.Restore(ctx, d.get(), RestoreRequest{Time: &moment, InPlace: true}, "test"); !errors.As(err, &refused) || !strings.Contains(err.Error(), "Not enough room") {
		d.Errorf("without room: %v", err)
	}
	d.m.reserve = diskReserveForTests
	d.m.before = func(_ *database.ManagedOperation, phase string) error {
		if phase == "restore" {
			d.m.reserve = func(total int64) int64 { return total }
			d.sql(`CREATE TABLE meanwhile (i int)`)
		}
		return nil
	}
	d.back(moment)
	d.m.before, d.m.reserve = nil, diskReserveForTests
	if op := d.lastOp(); op.Status == database.OperationFailed && (!strings.Contains(op.Message, ErrDiskFull.Error()) || d.volumes() != "1") {
		d.Errorf("the disk got full: %s, volumes %s", op.Message, d.volumes())
	} else if op.Status == database.OperationSucceeded {
		d.Error("it was restored on a full disk")
	}
	if !d.has("meanwhile") {
		d.Error("what was written during a restore that failed is gone")
	}

	// A killed helper
	d.m.before = func(_ *database.ManagedOperation, phase string) error {
		if phase == "restore" {
			go func() {
				for range 200 {
					if d.killRestore() {
						return
					}
					time.Sleep(20 * time.Millisecond)
				}
			}()
		}
		return nil
	}
	d.back(moment)
	d.m.before = nil
	if op := d.lastOp(); op.Status != database.OperationFailed || d.volumes() != "1" || !d.has("meanwhile") {
		d.Errorf("a killed helper: %s %s, volumes %s", op.Status, op.Message, d.volumes())
	}

	// A piece of the log is missing that nobody knew of
	d.sql(`CREATE TABLE a (i int)`)
	d.sql(`SELECT pg_switch_wal()`)
	d.sql(`CREATE TABLE b (i int)`)
	d.archived()
	hole := d.sql(`SELECT pg_walfile_name(pg_current_wal_lsn())`)
	d.sql(`CREATE TABLE c (i int)`)
	d.sql(`SELECT pg_switch_wal()`)
	time.Sleep(time.Second)
	d.sql(`CREATE TABLE d (i int)`)
	late := d.now()
	d.archived()
	_, err = deploy.RunHelper(ctx, d.n.cli, []string{SnapshotsDir() + "/" + d.get().Stanza + ":/s"}, "sh", "-c", "rm /s/archive/*/*/*/"+hole+"-*")
	d.must(err)
	d.back(late)
	if op := d.lastOp(); op.Status != database.OperationFailed || !strings.Contains(op.Message, "log is missing") || !d.has("d") {
		d.Errorf("a hole: %s\n%s", op.Message, op.Log)
	}
	d.archived()
	d.back(moment)
	if op := d.lastOp(); op.Status != database.OperationSucceeded || d.sum() != sum {
		d.Errorf("before the hole: %s\n%s", op.Message, op.Log)
	}
}

// killRestore kills the helper of a restore, if it's there.
func (d *dockerTest) killRestore() bool {
	list, err := d.n.cli.ContainerList(context.Background(), helpersOf(d.get().Stanza))
	if err != nil {
		return false
	}
	for _, c := range list {
		if c.Labels[labelSnapshot] == "" && strings.Contains(c.Command, "label=$1") {
			return d.n.cli.ContainerKill(context.Background(), c.ID, "KILL") == nil
		}
	}
	return false
}

func (d *dockerTest) restoreS3(copied *dockerTest) {
	ctx := context.Background()
	d.create("18")
	d.expect(database.ManagedRunning)
	d.m.reserve = diskReserveForTests
	d.watch()
	s := d.s3()
	key := s.join()
	copied.m, copied.db = d.m, d.db
	time.Sleep(time.Second)
	sum := d.write()
	moment := d.now()
	d.sql(`DROP TABLE t`)
	d.archived()
	connected := false
	d.m.before = func(_ *database.ManagedOperation, phase string) error {
		if phase == "restore" && !connected && copied.get() != nil {
			connected = true
			return d.n.cli.NetworkConnect(ctx, networkName(copied.name), s.id, &network.EndpointSettings{Aliases: []string{"s3.test"}})
		}
		return nil
	}
	// The node's snapshots are lost
	_, err := deploy.RunHelper(ctx, d.n.cli, []string{SnapshotsDir() + "/" + d.get().Stanza + ":/s"}, "sh", "-c", "rm -rf /s/*")
	d.must(err)
	db, _, err := d.m.Restore(ctx, d.get(), RestoreRequest{Time: &moment, Name: copied.name, From: "s3"}, "test")
	d.must(err)
	copied.stanzas[db.Stanza] = true
	d.m.wg.Wait()
	d.must(d.n.cli.NetworkDisconnect(ctx, networkName(copied.name), s.id, true))
	if op := copied.lastOp(); op.Status != database.OperationSucceeded || copied.sum() != sum {
		d.Fatalf("%s\n%s", op.Message, op.Log)
	}
	// S3's keys don't stay with it, nor in the log
	out, err := d.n.Exec(ctx, containerName(copied.name, 1), "postgres", "sh", "-c", "cat /etc/docktrine/* /var/lib/postgresql/18/docker/*.conf")
	d.must(err)
	for _, secret := range []string{key.Key, s3Secret} {
		if strings.Contains(out, secret) || strings.Contains(copied.lastOp().Log, secret) {
			d.Error("a key of S3 stayed with the restored database")
		}
	}
	if strings.Contains(out, "\nrestore_command") {
		d.Error("the restored database would still fetch its log")
	}

	// Storage that is away while the log is fetched isn't the end of the log
	s.stop()
	d.m.before = nil
	_, _, err = d.m.Restore(ctx, d.get(), RestoreRequest{Time: &moment, InPlace: true, From: "s3"}, "test")
	d.must(err)
	d.m.wg.Wait()
	if op := d.lastOp(); op.Status != database.OperationFailed || !strings.Contains(op.Message, "doesn't answer") || d.get().Primary().Number != 1 {
		d.Errorf("without S3: %s\n%s", op.Message, op.Log)
	}
	s.start()
}
