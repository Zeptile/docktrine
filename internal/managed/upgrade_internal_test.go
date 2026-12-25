package managed

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
)

// oldMinors are a version behind the ones Docktrine comes with. 19 has none.
var oldMinors = map[string]string{"15": "15.19", "16": "16.15", "17": "17.11", "18": "18.6"}

// oldDriver comes with those.
type oldDriver struct{ Driver }

func (o oldDriver) Versions() []Version {
	list := []Version{}
	for _, v := range o.Driver.Versions() {
		if minor := oldMinors[v.Major]; minor != "" {
			v.Minor, v.Image = minor, "postgres:"+minor+"-trixie"
			list = append(list, v)
		}
	}
	return list
}

// behind makes a database with an older minor version than is out, with data.
func (d *dockerTest) behind(version string) (sum string) {
	d.Helper()
	now := d.m.driver
	d.m.driver = oldDriver{now}
	d.create(version)
	d.expect(database.ManagedRunning)
	d.m.driver = now
	d.m.reserve = diskReserveForTests
	if got := d.sql("SHOW server_version"); !strings.HasPrefix(got, oldMinors[version]+" ") {
		d.Fatalf("it begins with %s", got)
	}
	return d.write()
}

func (d *dockerTest) runs(minor string) {
	d.Helper()
	db := d.expect(database.ManagedRunning)
	if got := d.sql("SHOW server_version"); !strings.HasPrefix(got, minor+" ") {
		d.Errorf("it runs %s, want %s", got, minor)
	}
	if got := d.m.driver.Minor(db.Image); got != minor {
		d.Errorf("it's said to have %s, want %s", got, minor)
	}
	c, err := d.n.cli.ContainerInspect(context.Background(), containerName(d.name, 1))
	d.must(err)
	if c.Config.Image != db.Image || len(c.Mounts) != 5 {
		d.Errorf("the container has %s and %d mounts, the database %s", c.Config.Image, len(c.Mounts), db.Image)
	}
}

// client writes rows one by one from outside the container, through errors,
// until it's stopped. It returns those that were acknowledged, and for how
// long at most nothing could be written.
func (d *dockerTest) client() (stop func() (ids []int, away time.Duration)) {
	d.sql(`CREATE TABLE acked (id int PRIMARY KEY)`)
	quit, done := make(chan struct{}), make(chan struct{})
	ids, away := []int{}, time.Duration(0)
	name := containerName(d.name, 1)
	go func() {
		defer close(done)
		last := time.Now()
		for i := 1; ; i++ {
			select {
			case <-quit:
				return
			default:
			}
			_, err := d.n.Exec(context.Background(), name, "postgres", "psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-c", fmt.Sprintf("INSERT INTO acked VALUES (%d)", i))
			if err != nil {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			ids, away, last = append(ids, i), max(away, time.Since(last)), time.Now()
		}
	}()
	return func() ([]int, time.Duration) { close(quit); <-done; return ids, away }
}

func (d *dockerTest) upgrade() string {
	d.Helper()
	return d.done(d.m.Upgrade(context.Background(), d.get(), UpgradeRequest{}, "test"))
}

func (d *dockerTest) upgradeSnapshots() (list []database.ManagedSnapshot) {
	d.Helper()
	all, err := d.db.ListManagedSnapshots(d.get().ID)
	d.must(err)
	for _, s := range all {
		if s.Reason == database.SnapshotUpgrade {
			list = append(list, s)
		}
	}
	return list
}

func (d *dockerTest) upgrades(version string) {
	ctx := context.Background()
	sum := d.behind(version)
	pin := d.m.version(version).Minor
	stop := d.client()

	p, err := d.m.PlanUpgrade(ctx, d.get(), UpgradeRequest{})
	d.must(err)
	if p.From != oldMinors[version] || p.To != pin || failed(p.Checks) || p.Notes == "" {
		d.Fatalf("plan %+v", p)
	}
	next := strconv.Itoa(1 + int(version[0]-'0')*10 + int(version[1]-'0'))
	for _, v := range []string{next, next + ".0"} {
		_, _, err = d.m.Upgrade(ctx, d.get(), UpgradeRequest{Version: v}, "test")
		d.invalid(err, "another major version than "+version)
	}
	_, _, err = d.m.Upgrade(ctx, d.get(), UpgradeRequest{Version: version + ".99"}, "test")
	d.invalid(err, "the newest of "+version+", which is "+pin)
	if d.lastOp().Kind != database.OperationCreate {
		d.Errorf("a refused one began: %+v", d.lastOp())
	}

	if why := d.upgrade(); why != "" {
		d.Fatal(why)
	}
	time.Sleep(time.Second)
	ids, away := stop()
	d.runs(pin)
	d.Logf("%s to %s: %d rows acknowledged, away for %s at most", p.From, pin, len(ids), away.Round(10*time.Millisecond))
	if got := d.sum(); got != sum {
		d.Errorf("%s, want %s", got, sum)
	}
	have := "," + d.sql(`SELECT string_agg(id::text, ',') FROM acked`) + ","
	for _, id := range ids {
		if !strings.Contains(have, fmt.Sprintf(",%d,", id)) {
			d.Errorf("row %d was acknowledged and is gone", id)
		}
	}
	if s := d.upgradeSnapshots(); len(s) != 1 || s[0].Status != database.SnapshotOK {
		d.Errorf("the snapshots before it: %+v", s)
	}
	if out := d.sql(`CREATE EXTENSION amcheck; SELECT count(bt_index_check(indexrelid, true)) > 50 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_am a ON a.oid = c.relam WHERE amname = 'btree' AND c.relpersistence = 'p' AND indisvalid`); out != "t" {
		d.Errorf("the indexes: %s", out)
	}

	// Once more there is nothing to do
	if _, op, err := d.m.Upgrade(ctx, d.get(), UpgradeRequest{Version: pin}, "test"); err != nil || op != nil {
		d.Errorf("again: %+v, %v", op, err)
	}
	_, _, err = d.m.Upgrade(ctx, d.get(), UpgradeRequest{Version: oldMinors[version]}, "test")
	d.invalid(err, "older than")
	// And it stops and starts with the new one
	d.ok(d.m.Restart(d.get(), "test"))
	d.runs(pin)
	if got := d.sum(); got != sum {
		d.Errorf("after a restart %s, want %s", got, sum)
	}
}

// A linked app keeps its password and address, and a moment from before the
// upgrade can be restored after it.
func (d *dockerTest) upgradeLinked(copied *dockerTest) {
	networkOn(d.T, d.db)
	(&outside{db: d.db}).connect(d.m)
	runs(d.T, d.db, manifest.Spec{App: "shop", Environment: "prod"})
	sum := d.behind("18")
	d.ok(d.m.Link(d.get(), LinkRequest{App: "shop", Environment: "prod"}, "test"))
	shop := d.secret("shop", "prod", "DATABASE_URL")
	d.works(shop, "CREATE TABLE orders (what text); INSERT INTO orders VALUES ('tea')", "")
	port := d.get().Primary().NodePort
	d.watch()
	if s := d.snapshot(); s.Status != database.SnapshotOK {
		d.Fatalf("%+v", s)
	}
	time.Sleep(time.Second)
	moment := d.now()
	d.sql("DROP TABLE t")

	p, err := d.m.PlanUpgrade(context.Background(), d.get(), UpgradeRequest{})
	if err != nil || strings.Join(p.Apps, " ") != "shop/prod" {
		d.Errorf("plan %+v, %v", p, err)
	}
	if why := d.upgrade(); why != "" {
		d.Fatal(why)
	}
	pin := d.m.version("18").Minor
	d.runs(pin)
	d.works(shop, "INSERT INTO orders VALUES ('milk'); SELECT count(*) FROM orders", "2")
	if got := d.get().Primary().NodePort; got != port || port == 0 {
		d.Errorf("its port was %d and is %d", port, got)
	}

	d.archived()
	copied.db, copied.m = d.db, d.m
	_, _, err = d.m.Restore(context.Background(), d.get(), RestoreRequest{Time: &moment, Name: copied.name}, "test")
	d.must(err)
	copied.stanzas[copied.get().Stanza] = true
	d.m.wg.Wait()
	copied.runs(pin)
	if got := copied.sum(); got != sum {
		d.Errorf("restored %s, want %s", got, sum)
	}
}

func (d *dockerTest) upgradeFails(phase string) {
	sum := d.behind("18")
	started := d.started()
	d.at(phase, errors.New("no luck"))
	why := d.upgrade()
	d.runs("18.6")
	want := "Nothing was changed"
	if upgradeBegan(phase) {
		want = "PostgreSQL 18.6 is back"
	} else if d.started() != started {
		d.Error("it was restarted")
	}
	if !strings.Contains(why, "no luck") || !strings.Contains(why, want) || d.get().Message != "" {
		d.Errorf("%q and %q, want %q", why, d.get().Message, want)
	}
	if got := d.sum(); got != sum {
		d.Errorf("%s, want %s", got, sum)
	}
	if phase == "check" {
		d.m.before = nil
		if why := d.upgrade(); why != "" {
			d.Fatal(why)
		}
		d.runs(d.m.version("18").Minor)
	}
}

func (d *dockerTest) upgradeKilled(phase string) {
	sum := d.behind("18")
	d.at(phase, errKilled)
	_, _, err := d.m.Upgrade(context.Background(), d.get(), UpgradeRequest{}, "test")
	d.must(err)
	d.m.wg.Wait()
	d.restart()
	d.runs(d.m.version("18").Minor)
	if got := d.sum(); got != sum {
		d.Errorf("%s, want %s", got, sum)
	}
	if op := d.lastOp(); op.Status != database.OperationSucceeded {
		d.Errorf("%+v", op)
	}
}

// brokenImage makes an image of a version that isn't out, of the one that is,
// whose server does something else when it has the database's own config.
func (d *dockerTest) brokenImage(minor, instead string, tooWhenTried bool) (tag, digest string) {
	d.Helper()
	ctx := context.Background()
	base, tag := d.m.version("18").Image, "postgres:"+minor+"-trixie"
	d.must(deploy.EnsureImage(ctx, d.n.cli, base))
	made, err := d.n.cli.ContainerCreate(ctx, &container.Config{Image: base}, &container.HostConfig{}, nil, nil, "")
	d.must(err)
	defer d.n.remove(made.ID)
	when := "*config_file=/etc/docktrine/*"
	if tooWhenTried {
		when = "*config_file=*"
	}
	script := "#!/bin/sh\ncase \"$*\" in " + when + ") " + instead + ";; esac\nexec /usr/lib/postgresql/18/bin/postgres \"$@\"\n"
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	d.must(tw.WriteHeader(&tar.Header{Name: "postgres", Mode: 0o755, Size: int64(len(script))}))
	_, err = tw.Write([]byte(script))
	d.must(err)
	d.must(tw.Close())
	d.must(d.n.cli.CopyToContainer(ctx, made.ID, "/usr/local/bin", &buf, container.CopyToContainerOptions{}))
	_, err = d.n.cli.ContainerCommit(ctx, made.ID, container.CommitOptions{Reference: tag})
	d.must(err)
	d.Cleanup(func() { d.n.cli.ImageRemove(ctx, tag, image.RemoveOptions{Force: true}) })
	found, _, err := d.n.cli.ImageInspectWithRaw(ctx, tag)
	d.must(err)
	return tag, found.ID
}

// The registry has a newer version, which doesn't work.
func (d *dockerTest) upgradeBroken() {
	sum := d.behind("18")
	id := d.sql(`CREATE TABLE kept (i int); INSERT INTO kept VALUES (1); SELECT system_identifier FROM pg_control_system()`)
	for _, c := range []struct {
		name, minor, instead string
		tooWhenTried         bool
		says                 []string
	}{
		{"doesn't start at all", "18.91", "echo 'FATAL: no such CPU' >&2; exit 1", true, []string{"18.91 doesn't start", "no such CPU", "Nothing was changed"}},
		{"crashes on the data", "18.92", "echo 'PANIC: cannot read it' >&2; exit 1", false, []string{"cannot read it", "PostgreSQL 18.6 is back"}},
		{"hangs", "18.93", "exec sleep 1000", false, []string{"didn't answer in time", "PostgreSQL 18.6 is back"}},
		{"is another version", "18.94", ":", false, []string{"answers instead of 18.94", "PostgreSQL 18.6 is back"}},
	} {
		tag, digest := d.brokenImage(c.minor, c.instead, c.tooWhenTried)
		d.must(d.db.SetManagedReleases(&database.ManagedReleases{CheckedAt: time.Now(), Images: []string{tag + "@" + digest}}))
		started, began := d.started(), time.Now()
		why := d.upgrade()
		d.Logf("%s, after %s: %s", c.name, time.Since(began).Round(time.Second), why)
		for _, says := range c.says {
			if !strings.Contains(why, says) {
				d.Errorf("%s: %q, want %q", c.name, why, says)
			}
		}
		if c.tooWhenTried && d.started() != started {
			d.Errorf("%s: it was restarted", c.name)
		}
		d.runs("18.6")
		if got := d.sum() + d.sql("SELECT count(*) FROM kept"); got != sum+"1" {
			d.Errorf("%s: %s, want %s", c.name, got, sum)
		}
	}
	if got := d.sql(`SELECT system_identifier FROM pg_control_system()`); got != id {
		d.Errorf("the cluster is %s, want %s", got, id)
	}

	// Killed while it goes back
	d.at("ready", errKilled)
	_, op, err := d.m.Upgrade(context.Background(), d.get(), UpgradeRequest{}, "test")
	d.must(err)
	d.m.wg.Wait()
	d.must(d.db.UndoManagedOperation(op.ID, "it was hopeless"))
	d.restart()
	d.runs("18.6")
	if op := d.lastOp(); op.Status != database.OperationFailed || !strings.Contains(op.Message, "it was hopeless. PostgreSQL 18.6 is back") {
		d.Errorf("%+v", op)
	}
	if got := d.sum(); got != sum {
		d.Errorf("in the end %s, want %s", got, sum)
	}
}

func (d *dockerTest) upgradeRefused() {
	ctx := context.Background()
	sum := d.behind("18")
	refused := func(what, says string) {
		d.Helper()
		var no *PreflightError
		if _, _, err := d.m.Upgrade(ctx, d.get(), UpgradeRequest{}, "test"); !errors.As(err, &no) || !strings.Contains(err.Error(), says) {
			d.Errorf("%s: %v, want %q", what, err, says)
		}
	}
	// Without room, before it and when it's found while the snapshot is taken
	full := func(int64) int64 { return 1 << 60 }
	d.m.reserve = full
	refused("a full disk", "Not enough room")
	d.m.reserve = diskReserveForTests
	started := d.started()
	d.m.before = func(_ *database.ManagedOperation, phase string) error {
		if phase == "snapshot" {
			d.m.reserve = full
		}
		return nil
	}
	why := d.upgrade()
	d.m.before, d.m.reserve = nil, diskReserveForTests
	if !strings.Contains(why, "no snapshot could be taken first") || !strings.Contains(why, "Nothing was changed") || d.started() != started {
		d.Errorf("a disk that fills up: %q", why)
	}
	d.runs("18.6")

	// One that was killed has its log to replay, which the old one does
	d.m.before = func(_ *database.ManagedOperation, phase string) error {
		if phase == "switch" {
			d.must(d.n.cli.ContainerKill(ctx, containerName(d.name, 1), "KILL"))
			for running := true; running; time.Sleep(100 * time.Millisecond) {
				c, err := d.n.cli.ContainerInspect(ctx, containerName(d.name, 1))
				d.must(err)
				running = c.State.Running
			}
		}
		return nil
	}
	why = d.upgrade()
	d.m.before = nil
	if !strings.Contains(why, "didn't stop cleanly") || !strings.Contains(why, "18.6 is back") {
		d.Errorf("killed: %q", why)
	}
	d.runs("18.6")
	if got := d.sum(); got != sum {
		d.Errorf("%s, want %s", got, sum)
	}

	// Not beside something else, nor while it's stopped
	d.at("snapshot", errKilled)
	_, _, err := d.m.Upgrade(ctx, d.get(), UpgradeRequest{}, "test")
	d.must(err)
	d.m.wg.Wait()
	if _, err := d.m.Snapshot(d.get(), "", "test"); !errors.Is(err, database.ErrDatabaseBusy) {
		d.Errorf("a snapshot beside it: %v", err)
	}
	if _, _, err := d.m.Upgrade(ctx, d.get(), UpgradeRequest{}, "test"); !errors.Is(err, database.ErrDatabaseBusy) {
		d.Errorf("two at once: %v", err)
	}
	d.restart()
	d.m.reserve = diskReserveForTests
	d.runs(d.m.version("18").Minor)

	_, _, err = d.m.Stop(d.get(), "test")
	d.must(err)
	d.m.wg.Wait()
	d.expect(database.ManagedStopped)
	_, err = d.db.Exec(`UPDATE managed_databases SET image = 'postgres:18.6-trixie' WHERE name = ?`, d.name)
	d.must(err)
	refused("stopped", "It's stopped")
}

func TestFailure(t *testing.T) {
	for output, want := range map[string]string{
		"PANIC: no\n\nSkipping initialization\n\nPANIC: no\n": "Skipping initialization; PANIC: no",
		"1\n2\n3\n4\n5\n6": "2; 3; 4; 5; 6",
		"\n":               "exited with 1",
	} {
		if got := failure(output, 1).Error(); got != want {
			t.Errorf("failure(%q) = %q, want %q", output, got, want)
		}
	}
}
