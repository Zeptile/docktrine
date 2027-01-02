package deploy

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/limits"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/secrets"
	"github.com/Zeptile/docktrine/internal/storage"
	"github.com/Zeptile/docktrine/internal/storage/destinations"
	"github.com/Zeptile/docktrine/internal/storage/storagetest"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
)

func TestExpiredCopies(t *testing.T) {
	now := time.Now()
	ok, failed, running, deleting := database.CopySucceeded, database.CopyFailed, database.CopyRunning, database.CopyDeleting
	// Newest first, one a day
	list := func(statuses ...string) []database.BackupCopy {
		copies := []database.BackupCopy{}
		for i, s := range statuses {
			copies = append(copies, database.BackupCopy{BackupID: int64(len(statuses) - i), Status: s, CreatedAt: now.Add(-time.Duration(i)*24*time.Hour - time.Hour)})
		}
		return copies
	}
	for _, c := range []struct {
		name       string
		copies     []database.BackupCopy
		keep, days int
		want       []int64
	}{
		{"under the limit", list(ok, ok), 2, 0, nil},
		{"over it", list(ok, ok, ok, ok), 2, 0, []int64{2, 1}},
		{"days keep more", list(ok, ok, ok, ok), 1, 3, []int64{1}},
		{"old ones stay when they are the newest", list(ok, ok), 2, 1, nil},
		{"never the newest good one", list(failed, running, ok, ok), 0, 0, []int64{1}},
		{"failed ones older than a good one", list(failed, ok, failed), 5, 30, []int64{1}},
		{"only failed ones stay", list(failed, failed), 1, 0, nil},
		{"those on their way out are left alone", list(ok, deleting, running), 1, 0, nil},
	} {
		var got []int64
		for _, e := range expiredCopies(c.copies, c.keep, c.days, now) {
			got = append(got, e.BackupID)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// copyBed is a Docktrine, this machine's Docker as its node, and destinations
// in memory.
type copyBed struct {
	*testing.T
	d   *Deployer
	cli *client.Client
	// This program, as containers see it
	ip string
}

// The whole way, with real containers and volumes. A destination that fails
// or lies is easier to have in memory than with a real server; those are for
// scripts/storage-bed/s3.sh.
func TestBackupCopies(t *testing.T) {
	image := os.Getenv("DOCKTRINE_BACKUPS_TEST")
	if image == "" {
		t.Skip("run scripts/storage-bed/backups.sh to back up volumes of the local Docker")
	}
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close() })
	ip := os.Getenv("DOCKTRINE_BACKUPS_TEST_IP")
	kept, err := cli.VolumeCreate(context.Background(), volume.CreateOptions{Name: cmp.Or(os.Getenv("NAME"), "docktrine-copies-test")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.VolumeRemove(context.Background(), kept.Name, true) })
	dir := t.TempDir()
	t.Setenv("CONFIG_PATH", dir)
	// Below the volume: root's files, which this test couldn't remove
	t.Setenv("DOCKTRINE_BACKUPS_DIR", kept.Mountpoint+"/backups")
	t.Setenv("DOCKTRINE_BACKUPS_KEEP", "2")
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	box, err := secrets.LoadBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	servers, err := db.GetServers()
	if err != nil || len(servers) == 0 {
		if err := db.CreateServer(&database.Server{Name: "here", Host: "unix:///var/run/docker.sock", IsDefault: true}); err != nil {
			t.Fatal(err)
		}
	}
	d := New(db, box, Config{AgentImage: image})

	t.Run("all", func(t *testing.T) {
		for name, test := range map[string]func(*copyBed){
			"node-and-elsewhere": testNodeAndElsewhere, "only-elsewhere": testOnlyElsewhere, "through-docktrine": testThroughDocktrine,
			"breaks": testBreaks, "no-room": testNoRoom, "damaged": testDamaged, "restart": testRestart, "deleting": testDeleting,
			"every-day": testEveryDay,
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				test(&copyBed{T: t, d: d, cli: cli, ip: ip})
			})
		}
	})
	d.Wait()
}

func (b *copyBed) must(err error) {
	b.Helper()
	if err != nil {
		b.Fatal(err)
	}
}

// app is an environment with a volume, and a container that uses it.
func (b *copyBed) app(name string, places ...database.BackupPlace) *database.Environment {
	b.Helper()
	ctx := context.Background()
	env, err := b.d.db.UpsertEnvironment(&manifest.Spec{App: name, Environment: "t", Image: "busybox"})
	b.must(err)
	server, err := b.d.db.ResolveServer("")
	b.must(err)
	env.Server = server.Name
	b.must(b.d.db.SetBackupPlaces(env.ID, places))
	labels := map[string]string{LabelApp: name, LabelEnv: "t"}
	_, err = b.cli.VolumeCreate(ctx, volume.CreateOptions{Name: b.volume(name), Labels: labels})
	b.must(err)
	b.must(ensureImage(ctx, b.cli, helperImage))
	b.Cleanup(func() {
		removeContainer(b.cli, name+"-t-app")
		b.cli.VolumeRemove(ctx, b.volume(name), true)
	})
	_, err = b.cli.ContainerCreate(ctx, &container.Config{Image: helperImage, Cmd: []string{"sh", "-c", "trap exit TERM; while :; do sleep 0.1; done"}, Labels: labels},
		limits.Elsewhere(&container.HostConfig{Binds: []string{b.volume(name) + ":/data"}}, "an app of a test"), nil, nil, name+"-t-app")
	b.must(err)
	b.must(b.cli.ContainerStart(ctx, name+"-t-app", container.StartOptions{}))
	b.write(name, "first")
	return env
}

func (b *copyBed) volume(app string) string { return app + "-t-data" }

func (b *copyBed) sh(app, script string) string {
	b.Helper()
	out, err := runHelper(context.Background(), b.cli, restoresFiles, []string{b.volume(app) + ":/data"}, "sh", "-ec", script)
	b.must(err)
	return out
}

// write changes the app's files: some that are easy to lose on the way.
func (b *copyBed) write(app, text string) {
	b.Helper()
	b.sh(app, `cd /data; mkdir -p sub; echo `+text+` >sub/text; chown 1000:2000 sub/text; chmod 600 sub/text; ln -sf text sub/link`)
}

func (b *copyBed) files(app string) string {
	b.Helper()
	return b.sh(app, `cd /data; find . | sort | while read -r f; do stat -c '%n %u:%g %a %F' "$f"; done; cat sub/text; cat big 2>/dev/null | sha256sum`)
}

// runs: the app is up.
func (b *copyBed) runs(app string) bool {
	b.Helper()
	is, err := b.cli.ContainerInspect(context.Background(), app+"-t-app")
	b.must(err)
	return is.State.Running
}

func (b *copyBed) started(app string) string {
	is, err := b.cli.ContainerInspect(context.Background(), app+"-t-app")
	b.must(err)
	return is.State.StartedAt
}

// destination adds one in memory.
func (b *copyBed) destination(name string) (*storagetest.S3, *database.StorageDestination) {
	b.Helper()
	server := storagetest.NewS3For(b, b.ip)
	return server, b.add(name, server)
}

func (b *copyBed) add(name string, server *storagetest.S3) *database.StorageDestination {
	b.Helper()
	dest, err := destinations.AddS3(context.Background(), b.d.db, b.d.box, name, server.Place("p"), server.Keys, "test")
	b.must(err)
	return dest
}

// backup takes one, and waits for all its copies.
func (b *copyBed) backup(env *database.Environment) *database.Backup {
	b.Helper()
	started, err := b.d.BackupNow(env, "test")
	b.must(err)
	return b.ended(started.ID)
}

func (b *copyBed) ended(id int64) *database.Backup {
	b.Helper()
	for range 600 {
		got, err := b.d.db.GetBackup(id)
		b.must(err)
		if got == nil {
			b.Fatal("the backup is gone")
		}
		got.Copies, err = b.d.db.CopiesOfBackup(id)
		b.must(err)
		busy := got.Status == database.BackupRunning || b.d.Busy(got.App, got.Environment) != ""
		for _, c := range got.Copies {
			busy = busy || c.Status == database.CopyRunning
		}
		if !busy {
			return got
		}
		time.Sleep(100 * time.Millisecond)
	}
	b.Fatal("the backup doesn't end")
	return nil
}

func (b *copyBed) is(got *database.Backup, status string, copies ...string) {
	b.Helper()
	has := []string{}
	for _, c := range got.Copies {
		has = append(has, c.Status)
	}
	if got.Status != status || strings.Join(has, " ") != strings.Join(copies, " ") {
		b.Fatalf("backup #%d is %s with copies %v, want %s and %v: %q %+v", got.ID, got.Status, has, status, copies, got.Message, got.Copies)
	}
}

func (b *copyBed) restore(got *database.Backup) error {
	b.Helper()
	got, err := b.d.db.GetBackup(got.ID)
	b.must(err)
	_, err = b.d.Restore(got, RestoreOptions{CreatedBy: "test", HostAccess: true})
	return err
}

// onNode: the backup's directory is on the node.
func (b *copyBed) onNode(got *database.Backup) bool {
	b.Helper()
	out, err := runHelper(context.Background(), b.cli, readsFiles, []string{path.Dir(BackupsDir()) + ":/v:ro"},
		"sh", "-c", `test -d "/v/backups/$1/$2" && echo yes || echo no`, "sh", path.Base(path.Dir(got.Path)), path.Base(got.Path))
	b.must(err)
	return out == "yes"
}

// objects are those of backups, without about.json.
func objects(s *storagetest.S3) []string {
	out := []string{}
	for _, n := range s.Names() {
		if strings.Contains(n, "/backups/") {
			out = append(out, n)
		}
	}
	return out
}

func testNodeAndElsewhere(b *copyBed) {
	const app = "dktcopies-both"
	server, dest := b.destination("both")
	env := b.app(app, database.BackupPlace{Keep: 1}, database.BackupPlace{Destination: dest.UID, Keep: 2})
	// Over two parts
	b.sh(app, "head -c 150000000 /dev/urandom >/data/big")
	was := b.files(app)

	// The app is up again before anything is sent, and the node sends it
	var down, passed atomic.Bool
	server.Before(func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/backups/") && !b.runs(app) {
			down.Store(true)
		}
		if r.URL.Query().Has("partNumber") && !r.URL.Query().Has("X-Amz-Signature") {
			passed.Store(true)
		}
		return false
	})
	first := b.backup(env)
	b.is(first, database.BackupSucceeded, database.CopySucceeded)
	if down.Load() {
		b.Error("the app was down while the backup was sent")
	}
	if passed.Load() {
		b.Error("it went through Docktrine, and the node can connect")
	}
	if size := first.Copies[0].Size; size < 150_000_000 {
		b.Errorf("the copy has %d bytes", size)
	}
	b.write(app, "second")
	b.must(b.restore(first))
	if now := b.files(app); now != was {
		b.Errorf("restored:\n%s\nwas:\n%s", now, was)
	}

	// The node keeps one, the destination two
	b.sh(app, "rm /data/big")
	b.write(app, "second")
	second := b.backup(env)
	first = b.ended(first.ID)
	b.is(first, database.BackupElsewhere, database.CopySucceeded)
	if b.onNode(first) || !b.onNode(second) {
		b.Error("the node has the wrong backups")
	}
	b.must(b.restore(first))
	if now := b.files(app); now != was || !b.runs(app) {
		b.Errorf("restored from the copy:\n%s\nwas:\n%s\nruns: %v", now, was, b.runs(app))
	}
	b.sh(app, "rm /data/big")
	third := b.backup(env)
	b.d.Wait()
	if got, err := b.d.db.GetBackup(first.ID); err != nil || got != nil {
		b.Errorf("the third leaves the first: %+v %v", got, err)
	}
	if n := len(objects(server)); n != 4 || server.Uploads() != 0 {
		b.Errorf("%d objects are there and %d uploads: %v", n, server.Uploads(), objects(server))
	}

	// Its files on the node were lost: the copy is used
	b.must(deleteBackupFiles(context.Background(), b.cli, third.Path))
	b.write(app, "fourth")
	b.must(b.restore(third))
	if !strings.Contains(b.files(app), "second\n") && !strings.Contains(b.files(app), "first\n") {
		b.Errorf("restored %s", b.files(app))
	}
}

func testOnlyElsewhere(b *copyBed) {
	const app = "dktcopies-only"
	server, dest := b.destination("only-a")
	other, second := b.destination("only-b")
	env := b.app(app, database.BackupPlace{Destination: dest.UID}, database.BackupPlace{Destination: second.UID})
	was := b.files(app)
	got := b.backup(env)
	b.is(got, database.BackupElsewhere, database.CopySucceeded, database.CopySucceeded)
	if b.onNode(got) {
		b.Error("it's on the node too")
	}
	if len(got.Items) != 1 || got.Items[0].ArchiveSize == 0 {
		b.Errorf("its items: %+v", got.Items)
	}
	for _, name := range append(objects(server), objects(other)...) {
		if strings.Contains(name, app) {
			b.Errorf("the name %s says whose it is", name)
		}
	}
	b.write(app, "later")

	// One of them is gone: the other will do
	server.Before(func(w http.ResponseWriter, _ *http.Request) bool {
		storagetest.Fail(w, 403, "AccessDenied")
		return true
	})
	b.must(b.restore(got))
	if now := b.files(app); now != was {
		b.Errorf("restored:\n%s\nwas:\n%s", now, was)
	}
	// And a new backup is good with the one that answers
	half := b.backup(env)
	b.is(half, database.BackupElsewhere, database.CopyFailed, database.CopySucceeded)

	// Neither answers: the app isn't even stopped
	other.Before(func(w http.ResponseWriter, _ *http.Request) bool {
		storagetest.Fail(w, 403, "AccessDenied")
		return true
	})
	since := b.started(app)
	none := b.backup(env)
	b.is(none, database.BackupFailed, database.CopyFailed, database.CopyFailed)
	if !strings.Contains(none.Message, "refuses") {
		b.Errorf("the message: %s", none.Message)
	}
	if err := b.restore(got); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		b.Errorf("restoring from nowhere: %v", err)
	}
	if err := b.restore(none); err == nil {
		b.Error("a failed backup was restored")
	}
	if b.started(app) != since {
		b.Error("the app was stopped for nothing")
	}
}

// The destination is where only Docktrine can reach it.
func testThroughDocktrine(b *copyBed) {
	const app = "dktcopies-through"
	server := storagetest.NewSecureS3(b)
	dest := b.add("through", server)
	env := b.app(app, database.BackupPlace{Destination: dest.UID})
	b.sh(app, "head -c 70000000 /dev/urandom >/data/big")
	was := b.files(app)
	got := b.backup(env)
	b.is(got, database.BackupElsewhere, database.CopySucceeded)
	b.write(app, "later")
	b.must(b.restore(got))
	if now := b.files(app); now != was {
		b.Errorf("restored:\n%s\nwas:\n%s", now, was)
	}
}

func testBreaks(b *copyBed) {
	const app = "dktcopies-breaks"
	server, dest := b.destination("breaks")
	env := b.app(app, database.BackupPlace{Destination: dest.UID})
	b.sh(app, "head -c 70000000 /dev/urandom >/data/big")
	for what, fails := range map[string]func(*http.Request) bool{
		"the second part": func(r *http.Request) bool { return r.URL.Query().Get("partNumber") == "2" },
		"the list": func(r *http.Request) bool {
			return r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/list")
		},
		"the end of the upload": func(r *http.Request) bool {
			return r.Method == http.MethodPost && r.URL.Query().Has("uploadId")
		},
	} {
		server.Before(func(w http.ResponseWriter, r *http.Request) bool {
			if fails(r) {
				storagetest.Fail(w, 403, "AccessDenied")
				return true
			}
			return false
		})
		got := b.backup(env)
		b.is(got, database.BackupFailed, database.CopyFailed)
		if !b.runs(app) {
			b.Errorf("%s: the app is down", what)
		}
		if left := objects(server); len(left) > 0 || server.Uploads() > 0 || got.Copies[0].Leftovers {
			b.Errorf("%s: left behind: %v, %d uploads, %v", what, left, server.Uploads(), got.Copies[0].Leftovers)
		}
	}
	// The next one works, and takes the failed ones along
	server.Before(nil)
	b.is(b.backup(env), database.BackupElsewhere, database.CopySucceeded)
	b.d.Wait()
	all, err := b.d.db.ListBackups(app, "t")
	b.must(err)
	if len(all) != 1 {
		b.Errorf("%d backups are listed", len(all))
	}
}

// The node can't keep it, and the destination can.
func testNoRoom(b *copyBed) {
	const app = "dktcopies-noroom"
	_, dest := b.destination("noroom")
	env := b.app(app, database.BackupPlace{}, database.BackupPlace{Destination: dest.UID})
	_, err := runHelper(context.Background(), b.cli, removesFiles, []string{path.Dir(BackupsDir()) + ":/v"}, "sh", "-c", "mkdir -p /v/backups && echo >/v/backups/"+app+"-t")
	b.must(err)
	got := b.backup(env)
	b.is(got, database.BackupElsewhere, database.CopySucceeded)
	if !strings.Contains(got.Message, "isn't on") {
		b.Errorf("nobody says so: %q", got.Message)
	}
	b.must(b.restore(got))
}

func testDamaged(b *copyBed) {
	const app = "dktcopies-damaged"
	server, dest := b.destination("damaged")
	env := b.app(app, database.BackupPlace{Destination: dest.UID})
	// Of several pieces, the last of them damaged
	b.sh(app, "head -c 3000000 /dev/urandom >/data/big")
	got := b.backup(env)
	b.is(got, database.BackupElsewhere, database.CopySucceeded)
	b.write(app, "later")
	was, since := b.files(app), b.started(app)
	names := objects(server)
	whole := map[string][]byte{}
	for _, n := range names {
		whole[n] = server.Data(n)
	}
	archive, list := names[0], names[1]
	changed := append([]byte(nil), whole[archive]...)
	changed[len(changed)-100] ^= 1
	for what, do := range map[string]func(){
		"changed":      func() { server.Set(archive, changed) },
		"cut short":    func() { server.Set(archive, whole[archive][:1_000_000]) },
		"gone":         func() { server.Remove(archive) },
		"another":      func() { server.Set(archive, whole[list]) },
		"no list":      func() { server.Remove(list) },
		"another list": func() { server.Set(list, whole[archive]) },
	} {
		do()
		if err := b.restore(got); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
			b.Errorf("%s: %v", what, err)
		}
		for n, data := range whole {
			server.Set(n, data)
		}
	}
	if now := b.files(app); now != was || b.started(app) != since {
		b.Errorf("the app's data was touched, or the app stopped:\n%s\nwas:\n%s", now, was)
	}
	b.must(b.restore(got))
}

// What a stopped Docktrine leaves, and the next one makes of it.
func testRestart(b *copyBed) {
	const app = "dktcopies-restart"
	server, dest := b.destination("restart")
	env := b.app(app, database.BackupPlace{Destination: dest.UID})
	was := b.files(app)
	good := b.backup(env)
	b.is(good, database.BackupElsewhere, database.CopySucceeded)
	sql := func(query string, args ...any) {
		b.Helper()
		_, err := b.d.db.Exec(query, args...)
		b.must(err)
	}
	uid := good.Copies[0].UID
	settle := func() *database.Backup {
		b.Helper()
		b.d.settle(context.Background(), map[string]bool{uid: true})
		got, err := b.d.db.GetBackup(good.ID)
		b.must(err)
		got.Copies, err = b.d.db.CopiesOfBackup(good.ID)
		b.must(err)
		return got
	}
	cut := func() {
		b.Helper()
		sql(`UPDATE backups SET status = 'failed', items = '[]', message = 'interrupted by server restart' WHERE id = ?`, good.ID)
		sql(`UPDATE backup_copies SET status = 'running', finished_at = NULL WHERE uid = ?`, uid)
	}

	// After the list was written. First the destination doesn't answer
	cut()
	server.Before(func(w http.ResponseWriter, _ *http.Request) bool {
		storagetest.Fail(w, 403, "AccessDenied")
		return true
	})
	got := settle()
	b.is(got, database.BackupFailed, database.CopyRunning)
	if b.restore(got) == nil {
		b.Error("one that isn't known to be whole was restored")
	}
	server.Before(nil)
	got = settle()
	b.is(got, database.BackupElsewhere, database.CopySucceeded)
	if got.Copies[0].CheckedAt == nil || len(got.Items) != 1 {
		b.Errorf("found again as %+v", got)
	}
	b.write(app, "later")
	b.must(b.restore(got))
	if now := b.files(app); now != was {
		b.Errorf("restored:\n%s\nwas:\n%s", now, was)
	}

	// Before the list was written
	cut()
	for _, n := range objects(server) {
		if strings.HasSuffix(n, "/list") {
			server.Remove(n)
		}
	}
	b.is(settle(), database.BackupFailed, database.CopyFailed)
	if left := objects(server); len(left) > 0 {
		b.Errorf("left behind: %v", left)
	}

	// The app was down for it
	b.must(b.cli.ContainerStop(context.Background(), app+"-t-app", container.StopOptions{}))
	is, err := b.cli.ContainerInspect(context.Background(), app+"-t-app")
	b.must(err)
	b.must(b.d.db.SetBackupStopped(good.ID, []string{is.ID, strings.Repeat("0", 64)}))
	b.d.startStopped(context.Background())
	if !b.runs(app) {
		b.Error("the app stays down")
	}
}

func testDeleting(b *copyBed) {
	const app = "dktcopies-deleting"
	server, dest := b.destination("deleting")
	env := b.app(app, database.BackupPlace{}, database.BackupPlace{Destination: dest.UID})
	b.sh(app, "head -c 70000000 /dev/urandom >/data/big")

	// While it's being sent
	sending, stop := make(chan struct{}), sync.Once{}
	server.Before(func(_ http.ResponseWriter, r *http.Request) bool {
		if r.URL.Query().Get("partNumber") == "1" {
			stop.Do(func() { close(sending) })
			time.Sleep(time.Second)
		}
		return false
	})
	started, err := b.d.BackupNow(env, "test")
	b.must(err)
	<-sending
	busy, err := b.d.db.InProgress()
	b.must(err)
	if !strings.Contains(strings.Join(busy, "\n"), app) {
		b.Errorf("the updater isn't told: %v", busy)
	}
	now, err := b.d.db.GetBackup(started.ID)
	b.must(err)
	if now.Status != database.BackupSucceeded {
		b.Errorf("on the node it's %s", now.Status)
	}
	b.must(b.d.DeleteBackup(now))
	if left := objects(server); len(left) > 0 || server.Uploads() > 0 || b.onNode(now) {
		b.Errorf("left behind: %v, %d uploads, on the node %v", left, server.Uploads(), b.onNode(now))
	}

	// The destination is away
	server.Before(nil)
	got := b.backup(env)
	b.is(got, database.BackupSucceeded, database.CopySucceeded)
	server.Before(func(w http.ResponseWriter, _ *http.Request) bool {
		storagetest.Fail(w, 403, "AccessDenied")
		return true
	})
	b.must(b.d.DeleteBackup(got))
	left, err := b.d.db.CopiesOfBackup(got.ID)
	b.must(err)
	if len(left) != 1 || left[0].Status != database.CopyDeleting {
		b.Fatalf("what is left to delete: %+v", left)
	}
	server.Before(nil)
	b.d.settle(context.Background(), nil)
	left, err = b.d.db.CopiesOfBackup(got.ID)
	if err != nil || len(left) > 0 || len(objects(server)) > 0 {
		b.Errorf("not deleted later: %+v %v %v", left, objects(server), err)
	}
}

// Another format than this one's is never written into.
func TestPrepare(t *testing.T) {
	server := storagetest.NewS3(t)
	store, err := storage.NewS3(server.Place("p"), server.Keys, storage.Provides{Ranges: true, Large: true})
	if err != nil {
		t.Fatal(err)
	}
	v := &vault{name: "x", store: store, install: strings.Repeat("a", 32)}
	for range 2 {
		if err := v.prepare(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	text, _ := json.Marshal(about{Version: 2, Install: v.install})
	server.Set("p/"+v.install+"/about.json", text)
	if err := v.prepare(context.Background()); err == nil {
		t.Error("a newer format was accepted")
	}
	if err := v.remove(context.Background(), ""); err == nil {
		t.Error("all copies were deleted at once")
	}
	if _, err := v.store.Stat(context.Background(), v.install+"/about.json"); errors.Is(err, storage.ErrNotFound) {
		t.Error("about.json is gone")
	}
}

// One that is taken every day, and restoring from a place that was chosen.
func testEveryDay(b *copyBed) {
	_, dest := b.destination("every-day")
	env := b.app("every-day", database.BackupPlace{}, database.BackupPlace{Destination: dest.UID})
	b.write("every-day", "one")
	now := time.Now().UTC()
	at := now.Format("15:04")
	b.must(b.d.db.ChangeBackupPlan(env.ID, database.BackupPlanChange{DailyAt: &at}))
	last := map[string]appEnv{}
	backups := func() []database.Backup {
		b.Helper()
		b.must(b.d.takeDaily(now, last))
		all, err := b.d.db.ListBackups(env.App, env.Name)
		b.must(err)
		return all
	}
	if all := backups(); len(all) != 0 {
		b.Fatalf("one was taken for a time before it was asked for: %+v", all)
	}
	dep, err := b.d.db.Exec(`INSERT INTO deployments (environment_id, image, spec, status) VALUES (?, 'x', '{}', 'succeeded')`, env.ID)
	b.must(err)
	id, err := dep.LastInsertId()
	b.must(err)
	_, err = b.d.db.Exec(`UPDATE environments SET current_deployment_id = ?, backup_daily_since = ? WHERE id = ?`, id, now.AddDate(0, 0, -1), env.ID)
	b.must(err)
	all := backups()
	if len(all) != 1 || all[0].Reason != "it's taken every day" {
		b.Fatalf("taken: %+v", all)
	}
	got := b.ended(all[0].ID)
	b.is(got, database.BackupSucceeded, database.CopySucceeded)
	if !b.runs("every-day") {
		b.Error("the app doesn't run after it")
	}
	if all = backups(); len(all) != 1 {
		b.Fatalf("it was taken again: %+v", all)
	}

	from := func(place string) error {
		b.Helper()
		b.write("every-day", "two")
		_, err := b.d.Restore(got, RestoreOptions{From: place, CreatedBy: "test", HostAccess: true})
		return err
	}
	if err := from("elsewhere"); err == nil || !strings.Contains(err.Error(), "isn't in elsewhere") {
		b.Errorf("from a place that doesn't have it: %v", err)
	}
	// Without the one on the node, which would be first
	b.must(deleteBackupFiles(context.Background(), b.cli, got.Path))
	if err := from("own-node"); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		b.Errorf("from the node, which lost it: %v", err)
	}
	if files := b.files("every-day"); !strings.Contains(files, "two") {
		b.Errorf("a refused restore left %q", files)
	}
	b.must(from("every-day"))
	if files := b.files("every-day"); !strings.Contains(files, "one") {
		b.Errorf("restored %q", files)
	}
}
