package deploy

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/secrets"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
)

func TestPlacesFrom(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	uids := map[string]string{}
	for _, name := range []string{"n1", "n2"} {
		s := &database.Server{Name: name, Host: "ssh://root@" + name}
		if err := db.CreateServer(s); err != nil {
			t.Fatal(err)
		}
		s, _ = db.GetServerByName(name)
		dest := &database.StorageDestination{UID: database.NewUID(), Name: name + "-disk", Kind: database.DestinationNode, ServerID: &s.ID,
			State: database.DestinationOK, Settings: json.RawMessage(`{}`), Provides: json.RawMessage(`{}`)}
		if err := db.AddStorageDestination(dest); err != nil {
			t.Fatal(err)
		}
		uids[name] = dest.UID
	}
	d := New(db, nil, Config{})
	own, one, two := database.BackupPlace{Keep: 1}, database.BackupPlace{Destination: uids["n1"], Keep: 2}, database.BackupPlace{Destination: uids["n2"], Keep: 3}
	oneHere := database.BackupPlace{Keep: 2}
	for _, c := range []struct {
		name         string
		places, want []database.BackupPlace
	}{
		{"both disks", []database.BackupPlace{one, two}, []database.BackupPlace{oneHere, two}},
		{"the node and both disks", []database.BackupPlace{own, one, two}, []database.BackupPlace{own, two}},
		{"both disks and the node", []database.BackupPlace{one, own}, []database.BackupPlace{own}},
		{"another", []database.BackupPlace{two}, []database.BackupPlace{two}},
		{"its own alone", []database.BackupPlace{one}, []database.BackupPlace{oneHere}},
	} {
		if err := db.SetDefaultBackupPlaces(c.places); err != nil {
			t.Fatal(err)
		}
		got, err := d.placesFrom("app", "prod", "n1")
		if err != nil || fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%s: %v %v, want %v", c.name, got, err, c.want)
		}
	}
}

// pair is a Docktrine with two nodes, which a script started.
type pair struct {
	*testing.T
	d     *Deployer
	nodes map[string]*client.Client
	// A backup of the app on n1, which n2 has too, and what it was taken of
	one *database.Backup
	was string
}

func (p *pair) must(err error) {
	p.Helper()
	if err != nil {
		p.Fatal(err)
	}
}

// node runs docker on this machine about a node, such as to kill it.
func (p *pair) node(do, name string) {
	p.Helper()
	if out, err := exec.Command("docker", do, os.Getenv("DOCKTRINE_RESTORE_TEST")+"-"+name).CombinedOutput(); err != nil {
		p.Fatalf("%s %s: %v %s", do, name, err, out)
	}
	for i := 0; do == "start"; i++ {
		if _, err := p.nodes[name].Ping(context.Background()); err == nil {
			return
		} else if i > 100 {
			p.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func (p *pair) sh(node, bind, script string) string {
	p.Helper()
	out, err := runHelper(context.Background(), p.nodes[node], restoresFiles, []string{bind}, "sh", "-ec", script)
	p.must(err)
	return out
}

func (p *pair) deployed(dep *database.Deployment) {
	p.Helper()
	got, err := p.d.WaitDeployment(context.Background(), dep.ID)
	p.must(err)
	if got.Status != database.DeploymentSucceeded {
		p.Fatalf("deployment #%d: %s %s\n%s", got.ID, got.Status, got.Message, got.Log)
	}
}

func (p *pair) backup(app string) *database.Backup {
	p.Helper()
	env, err := p.d.db.GetEnvironment(app, "t")
	p.must(err)
	b, err := p.d.BackupNow(env, "test")
	p.must(err)
	return (&copyBed{T: p.T, d: p.d}).ended(b.ID)
}

func (p *pair) running(node, app string) int {
	p.Helper()
	cs, err := listWorkload(context.Background(), p.nodes[node], newWorkload(app, "t", nil))
	p.must(err)
	return len(runningIDs(cs))
}

const seen = `cd /data; find . | sort | while read -r f; do stat -c '%n %u:%g %a %F' "$f"; done; cat text; sha256sum big`

// Two nodes keep each other's backups, and one of them dies.
func TestRestoreElsewhere(t *testing.T) {
	prefix := os.Getenv("DOCKTRINE_RESTORE_TEST")
	if prefix == "" {
		t.Skip("run scripts/storage-bed/restore.sh, which starts two nodes")
	}
	ctx := context.Background()
	dir := t.TempDir()
	t.Setenv("CONFIG_PATH", dir)
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	box, err := secrets.LoadBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	d := New(db, box, Config{AgentImage: os.Getenv("AGENT")})
	p := &pair{T: t, d: d, nodes: map[string]*client.Client{}}
	// A test that fails waits for what runs in the background too
	t.Cleanup(d.Wait)
	places := []database.BackupPlace{}
	for _, name := range []string{"n1", "n2"} {
		p.must(db.CreateServer(&database.Server{Name: name, Host: "tcp://" + os.Getenv(strings.ToUpper(name)) + ":2375"}))
		server, err := db.GetServerByName(name)
		p.must(err)
		p.nodes[name], err = connect(server)
		p.must(err)
		if _, err := d.AddNodeDisk(ctx, name+"-disk", server, "/not/there", "test"); err == nil || !strings.Contains(err.Error(), "/not/there") {
			t.Errorf("a directory that isn't there: %v", err)
		}
		dest, err := d.AddNodeDisk(ctx, name+"-disk", server, "", "test")
		p.must(err)
		p.must(d.CheckDestination(ctx, dest))
		if _, err := d.AddNodeDisk(ctx, name+"-again", server, "", "test"); err == nil {
			t.Error("the same node twice")
		}
		places = append(places, database.BackupPlace{Destination: dest.UID, Keep: 3})
	}
	p.must(db.SetDefaultBackupPlaces(places))

	started := []*database.Deployment{}
	for app, node := range map[string]string{"one": "n1", "two": "n2"} {
		dep, err := d.Start(&manifest.Spec{App: app, Environment: "t", Node: node, Image: helperImage,
			Command: []string{"sh", "-c", "trap exit TERM; while :; do sleep 0.1; done"}, Volumes: []string{"data:/data"}}, "test", true)
		p.must(err)
		started = append(started, dep)
	}
	for _, dep := range started {
		p.deployed(dep)
	}
	// Over two parts, and what is easy to lose
	p.sh("n1", data, `cd /data; head -c 80000000 /dev/urandom >big; echo secret-words >text; chown 1000:2000 text; chmod 600 text; ln -s text link; chmod 2770 .`)
	p.sh("n2", "two-t-data:/data", `echo other >/data/text; : >/data/big`)
	was := p.sh("n1", data, seen)
	one := p.backup("one")
	two := p.backup("two")
	for b, other := range map[*database.Backup]string{one: "n2", two: "n1"} {
		if b.Status != database.BackupSucceeded || len(b.Copies) != 1 || b.Copies[0].Status != database.CopySucceeded || b.Copies[0].Destination != other+"-disk" {
			t.Fatalf("%s: %s %q %+v", b.App, b.Status, b.Message, b.Copies)
		}
	}
	if out := p.sh("n2", disk, `cd /d; find . -type f | sort; grep -rl secret-words . || echo none`); strings.Count(out, "/backups/") != 2 || !strings.HasSuffix(out, "none") {
		t.Errorf("n2 has %s", out)
	}

	p.one, p.was = one, was
	for name, part := range map[string]func(*pair){"cut": testCut, "gone": testGone, "back": testBack, "unmounted": testUnmounted} {
		if name == os.Getenv("PART") {
			part(p)
		}
	}
}

const (
	data = "one-t-data:/data"
	disk = NodeDiskDir + ":/d"
)

func (p *pair) restore(b *database.Backup, o RestoreOptions) *RestoreResult {
	p.Helper()
	o.CreatedBy, o.HostAccess = "test", true
	res, err := p.d.Restore(b, o)
	p.must(err)
	p.Log(res.Message)
	if res.Deployment != nil {
		p.deployed(res.Deployment)
	}
	return res
}

// What is refused, what fails, and a node that dies while it gets a copy.
func testCut(p *pair) {
	ctx, d, db, one, was := context.Background(), p.d, p.d.db, p.one, p.was
	// A volume of something else has the same name there
	_, err := p.nodes["n2"].VolumeCreate(ctx, volume.CreateOptions{Name: "one-t-data"})
	p.must(err)
	p.sh("n2", data, "echo precious >/data/text")
	if _, err := d.Restore(one, RestoreOptions{Node: "n2", Redeploy: true, HostAccess: true}); err == nil || !strings.Contains(err.Error(), "isn't one/t's") {
		p.Errorf("over another's volume: %v", err)
	}
	if p.sh("n2", data, "cat /data/text") != "precious" || p.running("n1", "one") != 1 {
		p.Error("something was changed")
	}
	p.must(p.nodes["n2"].VolumeRemove(ctx, "one-t-data", false))

	// Only the data: the app stays where it is
	p.restore(one, RestoreOptions{Node: "n2"})
	if now := p.sh("n2", data, seen); now != was || p.running("n1", "one") != 1 || p.running("n2", "one") != 0 {
		p.Errorf("there is\n%s\nwas\n%s", now, was)
	}
	p.must(p.nodes["n2"].VolumeRemove(ctx, "one-t-data", false))
	// A volume that is half restored doesn't stay
	if err := d.unpack(ctx, p.nodes["n2"], "nothing-in-it", one, serverLog{}); err == nil {
		p.Error("unpacked nothing")
	}
	if _, err := p.nodes["n2"].VolumeInspect(ctx, "one-t-data"); err == nil {
		p.Error("half a volume stays")
	}
	p.must(p.nodes["n2"].VolumeRemove(ctx, "nothing-in-it", false))

	// The other node dies while it gets a copy, over a link that is slow enough
	// to hit that
	if out, err := exec.Command("docker", "exec", os.Getenv("DOCKTRINE_RESTORE_TEST")+"-n1", "docker", "run", "--rm", "--network=host", "--cap-add=NET_ADMIN", "--entrypoint=tc",
		os.Getenv("AGENT"), "qdisc", "add", "dev", "eth0", "root", "tbf", "rate", "100mbit", "burst", "1mb", "latency", "100ms").CombinedOutput(); err != nil {
		p.Fatalf("%v: %s", err, out)
	}
	env, err := db.GetEnvironment("one", "t")
	p.must(err)
	cut, err := d.BackupNow(env, "test")
	p.must(err)
	for i := 0; ; i++ {
		if out := p.sh("n2", disk, `find /d -name '.put-*' -size +20000k`); out != "" {
			break
		} else if i > 200 {
			p.Fatal("it never arrives")
		}
	}
	p.node("kill", "n2")
	cut = (&copyBed{T: p.T, d: d}).ended(cut.ID)
	if cut.Status != database.BackupSucceeded || cut.Copies[0].Status != database.CopyFailed || p.running("n1", "one") != 1 {
		p.Errorf("cut: %s %+v", cut.Status, cut.Copies)
	}
	p.Log("cut: ", cut.Copies[0].Message)
	p.node("start", "n2")
	d.settle(ctx, nil)
	store, err := d.openVault(cut.Copies[0].DestinationID)
	p.must(err)
	if n, err := store.store.Sweep(ctx, time.Now().Add(time.Minute)); err != nil || n > 1 {
		p.Errorf("swept %d, %v", n, err)
	}
	if out := p.sh("n2", disk, `find /d -type f -path '*/backups/*'`); strings.Count(out, "\n") != 1 || strings.Contains(out, cut.Copies[0].UID) {
		p.Errorf("after the cut n2 has %s", out)
	}

}

// One node dies for good, and comes back all the same.
func testGone(p *pair) {
	d, db, one, was := p.d, p.d.db, p.one, p.was
	env, err := db.GetEnvironment("one", "t")
	p.must(err)
	p.must(db.SetBackupPlaces(env.ID, []database.BackupPlace{{Keep: 3}}))
	alone := p.backup("one")
	p.must(db.SetBackupPlaces(env.ID, nil))

	p.node("kill", "n1")
	if _, err := d.Restore(one, RestoreOptions{Redeploy: true, HostAccess: true}); err == nil || !strings.Contains(err.Error(), "on another node") {
		p.Errorf("on the node that is gone: %v", err)
	}
	if _, err := d.Restore(alone, RestoreOptions{Node: "n2", Redeploy: true, HostAccess: true}); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		p.Errorf("a backup that only the lost node has: %v", err)
	}
	res := p.restore(one, RestoreOptions{Node: "n2", Redeploy: true})
	env, err = db.GetEnvironment("one", "t")
	p.must(err)
	if now := p.sh("n2", data, seen); now != was || p.running("n2", "one") != 1 || env.Server != "n2" || !strings.Contains(res.Message, "n1 doesn't answer") {
		p.Errorf("on %s there is\n%s\nwas\n%s", env.Server, now, was)
	}
	// From now on that is where it's restored
	p.sh("n2", data, "echo later >/data/text")
	p.restore(one, RestoreOptions{})
	if now := p.sh("n2", data, seen); now != was || p.running("n2", "one") != 1 {
		p.Errorf("again there is\n%s", now)
	}
	p.sh("n2", data, "echo newest >/data/text")
	newest := p.backup("one")
	if newest.Server != "n2" || newest.Status != database.BackupSucceeded || newest.Copies[0].Destination != "n1-disk" || newest.Copies[0].Status != database.CopyFailed {
		p.Errorf("a backup while n1 is gone: %+v", newest)
	}
}

// Both nodes are there, and the app goes to the other and back.
func testBack(p *pair) {
	ctx, d, db := context.Background(), p.d, p.d.db
	res := p.restore(p.one, RestoreOptions{Node: "n2", Redeploy: true})
	if now := p.sh("n2", data, seen); now != p.was || p.running("n1", "one") != 0 || p.running("n2", "one") != 1 || !strings.Contains(res.Message, "On n1 its containers are stopped") {
		p.Errorf("on n2 there is\n%s\nwas\n%s", now, p.was)
	}
	// What a backup stopped on n1 isn't started there any more
	p.must(d.startAgain(ctx, database.StoppedByBackup{BackupID: p.one.ID, App: "one", Environment: "t", Server: "n1", Containers: []string{"x"}}))

	// A backup that only n2 has, so the archives come from there
	env, err := db.GetEnvironment("one", "t")
	p.must(err)
	p.must(db.SetBackupPlaces(env.ID, []database.BackupPlace{{Keep: 3}}))
	p.sh("n2", data, "echo newest >/data/text")
	newest := p.backup("one")
	p.restore(newest, RestoreOptions{Node: "n1", Redeploy: true})
	if out := p.sh("n1", data, "cat /data/text"); out != "newest" || p.running("n1", "one") != 1 || p.running("n2", "one") != 0 {
		p.Errorf("back on n1 it says %s; %d and %d run", out, p.running("n1", "one"), p.running("n2", "one"))
	}
	p.node("restart", "n2")
	p.node("start", "n2")
	time.Sleep(2 * time.Second)
	if p.running("n2", "one") != 0 || p.running("n2", "two") != 1 {
		p.Error("the old app starts again with its node, or the other one doesn't")
	}

	// Removed from Docktrine: what it kept can be forgotten
	p.must(db.DeleteServer("n2"))
	p.must(d.DeleteBackup(newest))
}

// n2's disk isn't mounted.
func testUnmounted(p *pair) {
	ctx, d, db, one := context.Background(), p.d, p.d.db, p.one
	p.sh("n2", disk, "mkdir /d/.away; mv /d/[0-9a-f]* /d/.away/")
	lost := p.backup("one")
	if lost.Copies[0].Status != database.CopyFailed || !strings.Contains(lost.Copies[0].Message, "mounted") {
		p.Errorf("without its disk: %+v", lost.Copies)
	}
	p.must(d.DeleteBackup(one))
	if left, err := db.UnsettledCopies(); err != nil || len(left) == 0 {
		p.Errorf("the copy on the disk that is away is forgotten: %v %v", left, err)
	}
	p.sh("n2", disk, "mv /d/.away/* /d/")
	d.settle(ctx, nil)
	if out := p.sh("n2", disk, `find /d -type f -path '*/backups/*'`); out != "" {
		p.Errorf("deleted, and still there: %s", out)
	}
}
