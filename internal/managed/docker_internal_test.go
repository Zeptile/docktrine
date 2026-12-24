package managed

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
)

type dockerTest struct {
	*testing.T
	m    *Manager
	db   *database.DB
	n    *node
	name string
	// Every database the test had, to find their helpers: other tests may
	// run at the same time, in other processes
	stanzas map[string]bool
}

// RunDockerTests is for docker_test.go, which has a driver: this package
// can't import one.
func RunDockerTests(t *testing.T, driver Driver) {
	t.Setenv("DOCKTRINE_DATABASES_DIR", "/var/lib/docktrine/databases-test")
	open := func(t *testing.T, name string) *dockerTest {
		db := openDB(t)
		d := &dockerTest{T: t, db: db, m: New(db, driver), name: name, stanzas: map[string]bool{}}
		s, err := db.ResolveServer("")
		d.must(err)
		d.n, err = connect(s)
		d.must(err)
		t.Cleanup(func() {
			d.m.wg.Wait()
			if m, _ := d.db.GetManagedDatabase(name); m != nil {
				for i := range m.Instances {
					d.n.removeContainer(context.Background(), targetOf(m, &m.Instances[i]))
				}
				for i := range m.Instances {
					j := &job{m: d.m, target: targetOf(m, &m.Instances[i])}
					if err := j.clean(); err != nil {
						t.Errorf("cleaning up: %v", err)
					}
				}
			}
			d.nothingLeft()
			d.n.Close()
		})
		return d
	}

	for _, v := range driver.Versions() {
		t.Run("lifecycle "+v.Major, func(t *testing.T) { open(t, "test-life-"+v.Major).lifecycle(v.Major) })
	}
	for _, p := range phasesOf(&database.ManagedOperation{Kind: database.OperationCreate}) {
		t.Run("create fails at "+p.name, func(t *testing.T) { open(t, "test-fail-"+p.name).createFails(p.name) })
		t.Run("create killed at "+p.name, func(t *testing.T) { open(t, "test-kill-"+p.name).createKilled(p.name) })
	}
	t.Run("killed while initdb runs", func(t *testing.T) { open(t, "test-helper").helperLeftBehind() })
	t.Run("a config that can't start", func(t *testing.T) { open(t, "test-broken").brokenStart() })
	t.Run("someone else's volume", func(t *testing.T) { open(t, "test-theirs").theirVolume() })
	t.Run("linking", func(t *testing.T) { open(t, "test-link").linking() })
	t.Run("linking killed", func(t *testing.T) { open(t, "test-killed-link").linkKilled() })
	t.Run("contents", func(t *testing.T) { open(t, "test-contents").contents() })
	for _, v := range driver.Versions() {
		t.Run("settings "+v.Major, func(t *testing.T) { open(t, "test-settings-"+v.Major).settings(v.Major) })
	}
	t.Run("settings undone", func(t *testing.T) { open(t, "test-undone").settingsUndone() })
	t.Run("settings killed", func(t *testing.T) { open(t, "test-killed-settings").settingsKilled() })
	for _, v := range driver.Versions() {
		t.Run("snapshots "+v.Major, func(t *testing.T) { open(t, "test-snap-"+v.Major).snapshots(v.Major) })
	}
	t.Run("snapshot cut short", func(t *testing.T) { open(t, "test-snap-cut").snapshotCutShort() })
	t.Run("snapshots without a place", func(t *testing.T) { open(t, "test-snap-place").snapshotNoPlace() })
	t.Run("snapshots without room", func(t *testing.T) { open(t, "test-snap-room").snapshotNoRoom() })
	for _, v := range driver.Versions() {
		t.Run("S3 restored elsewhere "+v.Major, func(t *testing.T) { open(t, "test-s3-"+v.Major).s3Restore(v.Major) })
	}
	t.Run("S3 refused", func(t *testing.T) { open(t, "test-s3-refused").s3Refused() })
	t.Run("S3 down", func(t *testing.T) { open(t, "test-s3-down").s3Down() })
	t.Run("S3 hangs", func(t *testing.T) { open(t, "test-s3-hangs").s3Hangs() })
	for _, v := range driver.Versions() {
		t.Run("restore "+v.Major, func(t *testing.T) {
			open(t, "test-restore-"+v.Major).restores(v.Major, open(t, "test-copy-"+v.Major))
		})
	}
	for _, p := range phasesOf(&database.ManagedOperation{Kind: database.OperationRestore}) {
		t.Run("restore fails at "+p.name, func(t *testing.T) { open(t, "test-rfail-"+p.name).restoreFails(p.name) })
		t.Run("restore killed at "+p.name, func(t *testing.T) { open(t, "test-rkill-"+p.name).restoreKilled(p.name) })
	}
	t.Run("restore refused", func(t *testing.T) { open(t, "test-restore-no").restoreRefused(open(t, "test-copy-no")) })
	t.Run("restore while stopped", func(t *testing.T) { open(t, "test-restore-off").restoreStopped() })
	t.Run("restore damaged", func(t *testing.T) { open(t, "test-restore-bad").restoreDamaged(open(t, "test-copy-bad")) })
	t.Run("restore with apps", func(t *testing.T) { open(t, "test-restore-apps").restoreLinked() })
	t.Run("restore from S3", func(t *testing.T) { open(t, "test-restore-s3").restoreS3(open(t, "test-copy-s3")) })
	importTests(t, open)
	for _, v := range (oldDriver{driver}).Versions() {
		t.Run("upgrade "+v.Major, func(t *testing.T) { open(t, "test-up-"+v.Major).upgrades(v.Major) })
	}
	for _, p := range phasesOf(&database.ManagedOperation{Kind: database.OperationUpgrade}) {
		t.Run("upgrade fails at "+p.name, func(t *testing.T) { open(t, "test-ufail-"+p.name).upgradeFails(p.name) })
		t.Run("upgrade killed at "+p.name, func(t *testing.T) { open(t, "test-ukill-"+p.name).upgradeKilled(p.name) })
	}
	t.Run("upgrade with apps", func(t *testing.T) { open(t, "test-up-apps").upgradeLinked(open(t, "test-up-copy")) })
	t.Run("upgrade broken", func(t *testing.T) { open(t, "test-up-broken").upgradeBroken() })
	t.Run("upgrade refused", func(t *testing.T) { open(t, "test-up-no").upgradeRefused() })
	t.Run("replicas", func(t *testing.T) { replicaTests(t, open) })
	for _, v := range driver.Versions() {
		t.Run("monitoring "+v.Major, func(t *testing.T) { open(t, "test-monitor-"+v.Major).monitored(v.Major) })
	}
	t.Run("promotion", func(t *testing.T) { promotionTests(t, open) })
	t.Run("destroy killed", func(t *testing.T) { open(t, "test-destroy").destroyKilled() })
}

func (d *dockerTest) must(err error) {
	d.Helper()
	if err != nil {
		d.Fatal(err)
	}
}

func (d *dockerTest) create(version string) *database.ManagedDatabase {
	d.Helper()
	db, op, err := d.m.Create(context.Background(), CreateRequest{Name: d.name, Version: version, MemoryMB: 512}, "test")
	d.must(err)
	if db.State != database.ManagedCreating || op.Status != database.OperationRunning {
		d.Fatalf("just created: %+v %+v", db, op)
	}
	d.stanzas[db.Stanza] = true
	d.m.wg.Wait()
	return d.get()
}

func (d *dockerTest) get() *database.ManagedDatabase {
	d.Helper()
	db, err := d.db.GetManagedDatabase(d.name)
	d.must(err)
	return db
}

func (d *dockerTest) expect(state string) *database.ManagedDatabase {
	d.Helper()
	db := d.get()
	if db == nil || db.State != state {
		ops, _ := d.db.ListManagedOperations(db.ID, 1)
		d.Fatalf("%+v, want it %s; last operation: %+v", db, state, ops)
	}
	return db
}

func (d *dockerTest) sql(query string) string {
	d.Helper()
	out, err := d.n.Exec(context.Background(), containerName(d.name, d.get().Primary().Number), "postgres", "psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-d", "postgres", "-c", query)
	d.must(err)
	return out
}

// left is what the node has that is the test's, by label or name.
func (d *dockerTest) left() []string {
	d.Helper()
	ctx, found := context.Background(), []string{}
	cs, err := d.n.cli.ContainerList(ctx, container.ListOptions{All: true})
	d.must(err)
	for _, c := range cs {
		if c.Labels[LabelDatabase] == d.name || d.stanzas[c.Labels[LabelID]] {
			found = append(found, "container "+c.Names[0])
		}
	}
	vs, err := d.n.cli.VolumeList(ctx, volume.ListOptions{})
	d.must(err)
	for _, v := range vs.Volumes {
		if v.Labels[LabelDatabase] == d.name || strings.HasPrefix(v.Name, containerName(d.name, 1)) {
			found = append(found, "volume "+v.Name)
		}
	}
	ns, err := d.n.cli.NetworkList(ctx, network.ListOptions{Filters: filters.NewArgs(filters.Arg("name", networkName(d.name)))})
	d.must(err)
	for _, n := range ns {
		found = append(found, "network "+n.Name)
	}
	return found
}

func (d *dockerTest) nothingLeft() {
	d.Helper()
	if found := d.left(); len(found) > 0 {
		d.Errorf("left on the node: %v", found)
	}
}

const rows = 20000

func (d *dockerTest) write() string {
	d.sql(fmt.Sprintf(`CREATE TABLE t AS SELECT i, md5(i::text) AS v FROM generate_series(1, %d) i`, rows))
	return d.sum()
}

func (d *dockerTest) sum() string {
	return d.sql(`SELECT count(*) || ' ' || md5(string_agg(v, '' ORDER BY i)) FROM t`)
}

func (d *dockerTest) lifecycle(version string) {
	d.create(version)
	db := d.expect(database.ManagedRunning)

	st := d.m.Status(context.Background(), db)
	if len(st) != 1 || !st[0].Healthy || !st[0].Health.Primary || !strings.HasPrefix(st[0].Health.Version, version+".") {
		d.Fatalf("status %+v", st)
	}
	if db.Primary().Bridge == "" {
		d.Error("its bridge isn't recorded")
	}
	for setting, want := range map[string]string{"archive_mode": "on", "archive_timeout": "1min", "wal_log_hints": "on",
		"data_checksums": "on", "shared_preload_libraries": "pg_stat_statements", "shared_buffers": "128MB",
		"config_file": "/etc/docktrine/postgresql.conf", "hba_file": "/etc/docktrine/pg_hba.conf", "server_encoding": "UTF8"} {
		if got := d.sql("SHOW " + setting); got != want {
			d.Errorf("%s = %q, want %q", setting, got, want)
		}
	}
	if bad := d.sql(`SELECT count(*) FROM pg_hba_file_rules WHERE error IS NOT NULL`); bad != "0" {
		d.Errorf("%s lines of pg_hba.conf are wrong", bad)
	}
	if n := d.sql(`SELECT count(*) FROM pg_authid WHERE rolpassword IS NOT NULL`); n != "0" {
		d.Errorf("%s roles have a password", n)
	}
	ctx := context.Background()
	c, err := d.n.cli.ContainerInspect(ctx, containerName(d.name, 1))
	d.must(err)
	for _, mt := range c.Mounts {
		if mt.Type == "volume" && !strings.HasPrefix(mt.Name, containerName(d.name, 1)) && mt.Name != toolsVolume {
			d.Errorf("an anonymous volume at %s", mt.Destination)
		}
	}
	if len(c.Mounts) != 5 {
		d.Errorf("%d mounts, want 5: %+v", len(c.Mounts), c.Mounts)
	}

	// Over the network the superuser is refused, whatever the password
	_, err = d.n.Exec(ctx, containerName(d.name, 1), "postgres", "sh", "-c", `PGPASSWORD=x psql -h "$(hostname -i)" -U postgres -c 'SELECT 1'`)
	if err == nil || !strings.Contains(err.Error(), "pg_hba.conf rejects") {
		d.Errorf("the superuser over the network: %v", err)
	}

	sum := d.write()
	if !strings.HasPrefix(sum, fmt.Sprint(rows, " ")) {
		d.Fatalf("wrote %s", sum)
	}

	d.console(db)

	if _, _, err := d.m.Create(ctx, CreateRequest{Name: d.name, Version: version, MemoryMB: 512}, "test"); err == nil || !strings.Contains(err.Error(), "already") {
		d.Errorf("creating it twice: %v", err)
	}

	_, _, err = d.m.Stop(db, "test")
	d.must(err)
	if _, _, err := d.m.Destroy(db, false, "test"); !errors.Is(err, database.ErrDatabaseBusy) {
		d.Errorf("destroying it while it stops: %v", err)
	}
	d.m.wg.Wait()
	db = d.expect(database.ManagedStopped)
	if c, _ := d.n.cli.ContainerInspect(ctx, containerName(d.name, 1)); c.State.Running || c.State.ExitCode != 0 {
		d.Errorf("stopped: %+v", c.State)
	}
	_, _, err = d.m.Start(db, "test")
	d.must(err)
	d.m.wg.Wait()
	db = d.expect(database.ManagedRunning)
	if got := d.sum(); got != sum {
		d.Errorf("after a restart %s, want %s", got, sum)
	}

	// Destroyed: only the volumes stay, and starting brings it back
	_, _, err = d.m.Destroy(db, false, "test")
	d.must(err)
	d.m.wg.Wait()
	db = d.expect(database.ManagedDestroyed)
	if _, err := d.m.Console(ctx, db, 80, 24); !errors.Is(err, ErrNoContainer) {
		d.Errorf("a console without a container: %v", err)
	}
	if _, err := d.m.Logs(ctx, db, deploy.LogsOptions{Tail: 10}); !errors.Is(err, ErrNoContainer) {
		d.Errorf("logs without a container: %v", err)
	}
	if found := d.left(); len(found) != 3 || !strings.HasPrefix(found[0], "volume ") {
		d.Errorf("after destroying it: %v, want its volumes", found)
	}
	if _, _, err := d.m.Create(ctx, CreateRequest{Name: d.name, Version: version, MemoryMB: 512}, "test"); err == nil || !strings.Contains(err.Error(), "still there") {
		d.Errorf("creating over kept data: %v", err)
	}
	_, _, err = d.m.Start(db, "test")
	d.must(err)
	d.m.wg.Wait()
	db = d.expect(database.ManagedRunning)
	if got := d.sum(); got != sum {
		d.Errorf("after bringing it back %s, want %s", got, sum)
	}

	_, _, err = d.m.Destroy(db, true, "test")
	d.must(err)
	d.m.wg.Wait()
	if db := d.get(); db != nil {
		d.Errorf("still there: %+v", db)
	}
	d.nothingLeft()
}

// console types in psql, and finds the mistake in the logs.
func (d *dockerTest) console(db *database.ManagedDatabase) {
	d.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	sh, err := d.m.Console(ctx, db, 120, 40)
	d.must(err)
	defer sh.Close()
	stop := context.AfterFunc(ctx, func() { sh.Close() })
	defer stop()
	// Typed before psql is there, it would be echoed in front of the marker
	first := make([]byte, 4096)
	n, err := sh.Read(first)
	d.must(err)
	if m := sh.Started(); m == nil || m.Shell != "psql" {
		d.Errorf("started %+v", m)
	}
	_, err = sh.Write([]byte("SELECT current_user || '-' || 6*7;\nSELECT nonsense_here;\n\\q\n"))
	d.must(err)
	rest, _ := io.ReadAll(sh)
	out := string(first[:n]) + string(rest)
	code, err := sh.Wait()
	if err != nil || code != 0 || !strings.Contains(out, "postgres-42") || !strings.Contains(out, d.name+":postgres=# ") {
		d.Errorf("the console ended with %d, %v: %q", code, err, out)
	}
	if found := d.sql(`SELECT count(*) FROM pg_ls_dir('/var/lib/postgresql') f WHERE f LIKE '%history%'`); found != "0" {
		d.Error("psql left its history in the data volume")
	}
	logs, err := d.m.Logs(ctx, db, deploy.LogsOptions{Tail: 50})
	d.must(err)
	var text strings.Builder
	d.must(logs.Copy(&text))
	if !strings.Contains(text.String(), "SELECT nonsense_here") {
		d.Errorf("logs: %q", text.String())
	}
}

func (d *dockerTest) at(phase string, err error) {
	d.m.before = func(_ *database.ManagedOperation, p string) error {
		if p == phase {
			return err
		}
		return nil
	}
}

func (d *dockerTest) createFails(phase string) {
	d.at(phase, errors.New("no room"))
	db := d.create("18")
	if db.State != database.ManagedFailed || db.Message != "no room" {
		d.Fatalf("%+v", db)
	}
	d.nothingLeft()
	// The name can be used again at once
	if phase == "ready" {
		d.m.before = nil
		if db := d.create("18"); db.State != database.ManagedRunning {
			d.Fatalf("again: %+v", db)
		}
	}
}

// restart is a new Docktrine on the same data.
func (d *dockerTest) restart() {
	net := d.m.net
	d.m = New(d.db, d.m.driver)
	d.m.Connect(net)
	d.m.Resume()
	d.m.Resume()
	d.m.wg.Wait()
}

func (d *dockerTest) createKilled(phase string) {
	d.at(phase, errKilled)
	if db := d.create("18"); db.State != database.ManagedCreating {
		d.Fatalf("killed: %+v", db)
	}
	if busy, err := d.db.InProgress(); err != nil || len(busy) != 1 {
		d.Errorf("in progress: %v, %v", busy, err)
	}
	d.restart()
	d.expect(database.ManagedRunning)
	d.write()
}

// Docktrine dies while initdb runs: its helper goes on without it.
func (d *dockerTest) helperLeftBehind() {
	d.at("init", errKilled)
	db := d.create("18")
	t := targetOf(db, db.Primary())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	slow := Helper{Stanza: db.Stanza, Image: db.Image, Binds: []string{t.in.Data + ":/var/lib/postgresql"},
		Cmd: []string{"sh", "-c", `mkdir -p /var/lib/postgresql/18/docker; while :; do echo junk >> /var/lib/postgresql/18/docker/PG_VERSION; sleep 0.1; done`}}
	go func() { _, err := d.n.Helper(ctx, slow); done <- err }()
	for running := false; !running; time.Sleep(200 * time.Millisecond) {
		list, err := d.n.cli.ContainerList(ctx, container.ListOptions{Filters: filters.NewArgs(filters.Arg("label", LabelID+"="+db.Stanza))})
		d.must(err)
		running = len(list) == 1
	}
	time.Sleep(500 * time.Millisecond)
	d.restart()
	d.expect(database.ManagedRunning)
	if got := d.sql(`SELECT pg_read_file('PG_VERSION')`); got != "18" {
		d.Errorf("PG_VERSION is %q", got)
	}
	cancel()
	<-done
}

func (d *dockerTest) brokenStart() {
	d.create("18")
	db := d.expect(database.ManagedRunning)
	sum := d.write()
	in := targetOf(db, db.Primary()).in
	ctx := context.Background()
	files := d.m.driver.Files(targetOf(db, db.Primary()).spec, in)
	broken := files[0]
	broken.Data += "shared_buffers = '900GB'\n"
	d.must(d.n.WriteFiles(ctx, in.Config, []File{broken}))
	_, _, err := d.m.Stop(db, "test")
	d.must(err)
	d.m.wg.Wait()
	_, _, err = d.m.Start(d.expect(database.ManagedStopped), "test")
	d.must(err)
	d.m.wg.Wait()
	db = d.expect(database.ManagedStopped)
	if !strings.Contains(db.Message, "could not map anonymous shared memory") {
		d.Errorf("message %q", db.Message)
	}
	d.must(d.n.WriteFiles(ctx, in.Config, files))
	_, _, err = d.m.Start(db, "test")
	d.must(err)
	d.m.wg.Wait()
	d.expect(database.ManagedRunning)
	if got := d.sum(); got != sum {
		d.Errorf("%s, want %s", got, sum)
	}
}

// A volume with the database's name that isn't its own is never used, nor
// removed: not when it's there before, nor when it appears during a create.
func (d *dockerTest) theirVolume() {
	ctx, name := context.Background(), containerName(d.name, 1)
	theirs := func() {
		_, err := d.n.cli.VolumeCreate(ctx, volume.CreateOptions{Name: name})
		d.must(err)
	}
	theirs()
	var refused *PreflightError
	if _, _, err := d.m.Create(ctx, CreateRequest{Name: d.name, MemoryMB: 512}, "test"); !errors.As(err, &refused) || !strings.Contains(err.Error(), "volume "+name) {
		d.Fatalf("create over a volume: %v", err)
	}
	d.must(d.n.cli.VolumeRemove(ctx, name, false))
	d.m.before = func(_ *database.ManagedOperation, p string) error {
		if p == "volumes" {
			theirs()
		}
		return nil
	}
	if db := d.create("18"); db.State != database.ManagedFailed || !strings.Contains(db.Message, "isn't this database's") {
		d.Errorf("%+v", db)
	}
	if _, err := d.n.cli.VolumeInspect(ctx, name); err != nil {
		d.Errorf("their volume: %v", err)
	}
	d.must(d.n.cli.VolumeRemove(ctx, name, false))
}

func (d *dockerTest) destroyKilled() {
	d.create("18")
	for _, phase := range []string{"container", "network"} {
		db := d.expect(database.ManagedRunning)
		d.at(phase, errKilled)
		_, _, err := d.m.Destroy(db, false, "test")
		d.must(err)
		d.m.wg.Wait()
		d.expect(database.ManagedDestroying)
		d.restart()
		_, _, err = d.m.Start(d.expect(database.ManagedDestroyed), "test")
		d.must(err)
		d.m.wg.Wait()
	}
	// The container is gone when the rest fails: it can't be called running
	db := d.expect(database.ManagedRunning)
	d.at("network", errors.New("no"))
	_, _, err := d.m.Destroy(db, true, "test")
	d.must(err)
	d.m.wg.Wait()
	db = d.expect(database.ManagedDestroyed)
	d.m.before = nil
	_, _, err = d.m.Destroy(db, true, "test")
	d.must(err)
	d.m.wg.Wait()
	if d.get() != nil {
		d.Error("still there")
	}
}

func helpersOf(stanza string) container.ListOptions {
	return container.ListOptions{Filters: filters.NewArgs(filters.Arg("label", LabelID+"="+stanza))}
}
