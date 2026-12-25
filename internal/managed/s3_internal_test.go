package managed

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
)

func TestCheckS3(t *testing.T) {
	good := S3{S3Settings: database.S3Settings{Endpoint: "https://S3.example.com:9000/", Region: "eu-1", Bucket: "backups", Path: "a/shop-db"},
		S3Keys: S3Keys{AccessKey: "a", SecretKey: "b/+=", Key: strings.Repeat("0a", 32)}, KeepDays: 30}
	s := good
	if err := checkS3(&s); err != nil || s.Endpoint != "https://s3.example.com:9000" {
		t.Errorf("%v %s", err, s.Endpoint)
	}
	for want, change := range map[string]func(*S3){
		"has to be HTTPS":    func(s *S3) { s.Endpoint = "http://s3.example.com" },
		"without the bucket": func(s *S3) { s.Endpoint = "https://s3.example.com/backups" },
		"address has to be":  func(s *S3) { s.Endpoint = "https://a:b@s3.example.com" },
		"like https://":      func(s *S3) { s.Endpoint = "s3.example.com" },
		"bucket's name":      func(s *S3) { s.Bucket = "a\nrepo1-path=/" },
		"region":             func(s *S3) { s.Region = "a b" },
		"folder":             func(s *S3) { s.Path = "../other" },
		"secret key":         func(s *S3) { s.SecretKey = "a\nb" },
		"access key":         func(s *S3) { s.AccessKey = "" },
		"encryption key":     func(s *S3) { s.Key = "short" },
		"between 1 and 365":  func(s *S3) { s.KeepDays = 0 },
		"PEM":                func(s *S3) { s.CACert = "x" },
		"more than cert":     func(s *S3) { cert, key := certificate(t); s.CACert = cert + key },
	} {
		s := good
		change(&s)
		var invalid *InvalidError
		if err := checkS3(&s); !errors.As(err, &invalid) || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q: %v", want, err)
		}
	}
	s = good
	s.CACert, _ = certificate(t)
	if err := checkS3(&s); err != nil {
		t.Error(err)
	}
}

func certificate(t testing.TB) (cert, key string) {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	about := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "s3.test"}, DNSNames: []string{"s3.test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, about, about, &private.PublicKey, private)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := x509.MarshalECPrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: raw}))
}

const (
	s3Image  = "versity/versitygw:v1.0.20"
	s3Secret = "a-secret-key"
)

// s3Server is a local S3 on the database's network, s3.test there.
type s3Server struct {
	d    *dockerTest
	id   string
	cert string
}

func (d *dockerTest) s3() *s3Server { return d.s3On(networkName(d.name)) }

func (d *dockerTest) s3On(net string) *s3Server {
	d.Helper()
	d.m.Connect(Outside{Encrypt: func(s string) ([]byte, error) { return []byte("box:" + s), nil },
		Decrypt: func(b []byte) (string, error) { return strings.TrimPrefix(string(b), "box:"), nil }})
	ctx := context.Background()
	d.must(deploy.EnsureImage(ctx, d.n.cli, s3Image))
	s := &s3Server{d: d}
	var key string
	s.cert, key = certificate(d)
	created, err := d.n.cli.ContainerCreate(ctx, &container.Config{Image: s3Image, User: "root", Entrypoint: []string{"sh"}, Cmd: []string{"-c",
		`mkdir -p /data/bucket; s=$(command -v versitygw || echo /usr/local/bin/versitygw)
while :; do [ -f /down ] || "$s" --port :443 --access access --secret ` + s3Secret + ` --cert /cert.pem --key /key.pem posix /data; sleep 0.2; done`}},
		&container.HostConfig{NetworkMode: container.NetworkMode(net)},
		&network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{net: {Aliases: []string{"s3.test"}}}}, nil, d.name+"-s3")
	d.must(err)
	s.id = created.ID
	d.Cleanup(func() { d.n.remove(s.id) })
	var files bytes.Buffer
	tw := tar.NewWriter(&files)
	for name, data := range map[string]string{"cert.pem": s.cert, "key.pem": key} {
		d.must(tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(data))}))
		_, err := tw.Write([]byte(data))
		d.must(err)
	}
	d.must(tw.Close())
	d.must(d.n.cli.CopyToContainer(ctx, s.id, "/", &files, container.CopyToContainerOptions{}))
	d.must(d.n.cli.ContainerStart(ctx, s.id, container.StartOptions{}))
	return s
}

// start and stop are of the server alone: its name stays, and connections are
// refused.
func (s *s3Server) start() {
	s.d.Helper()
	s.sh("rm -f /down")
}

func (s *s3Server) stop() {
	s.d.Helper()
	s.sh("touch /down; kill $(pidof versitygw)")
}

func (s *s3Server) sh(script string) string {
	s.d.Helper()
	out, err := s.d.n.Exec(context.Background(), s.id, "root", "sh", "-c", script)
	s.d.must(err)
	return out
}

func (s *s3Server) request() S3Request {
	return S3Request{Endpoint: "https://s3.test", Bucket: "bucket", AccessKey: "access", SecretKey: s3Secret, CACert: s.cert}
}

// join sets S3 up and waits for the first snapshot in it.
func (s *s3Server) join() *NewS3Key {
	d := s.d
	d.Helper()
	var key *NewS3Key
	var err error
	for i := 0; ; i++ {
		if key, err = d.m.SetS3(context.Background(), d.get(), s.request()); err == nil || i == 5 {
			break
		}
		time.Sleep(time.Second) // It may not listen yet
	}
	d.must(err)
	d.must(d.m.ConfirmS3(d.get(), key.Key))
	d.m.wg.Wait()
	if at := s.target(); at.State != database.TargetOK || at.From == nil || at.UsedBytes == 0 {
		d.Fatalf("after joining: %+v", at)
	}
	return key
}

func (s *s3Server) target() TargetStatus {
	s.d.Helper()
	all := s.d.summary().Targets
	if len(all) != 2 || all[1].Kind != database.TargetS3 {
		s.d.Fatalf("targets %+v", all)
	}
	return all[1]
}

// until looks each second until ok says so.
func (s *s3Server) until(what string, ok func(node, s3 TargetStatus) bool) {
	d := s.d
	d.Helper()
	for began := time.Now(); time.Since(began) < 150*time.Second; {
		d.watch()
		if ok(d.summary().Targets[0], s.target()) {
			d.m.wg.Wait()
			return
		}
		time.Sleep(time.Second)
	}
	d.Fatalf("never %s: %+v", what, d.summary().Targets)
}

const logged = `SELECT count(*) || ' ' || md5(string_agg(id || v, '' ORDER BY id)) FROM log`

// elsewhere restores from S3 on a machine that never had the database: a new
// container with the tools, what was saved, and the bucket's keys.
func (s *s3Server) elsewhere(version, image, recovery, key, moment, query string) (string, error) {
	d := s.d
	d.Helper()
	ctx, value := context.Background(), func(name string) string {
		_, rest, _ := strings.Cut(recovery, name+":")
		line, _, _ := strings.Cut(rest, "\n")
		return strings.TrimSpace(line)
	}
	vol := d.name + "-elsewhere"
	_, err := d.n.cli.VolumeCreate(ctx, volume.CreateOptions{Name: vol})
	d.must(err)
	defer func() { d.must(d.n.cli.VolumeRemove(ctx, vol, true)) }()
	d.must(d.n.WriteFiles(ctx, vol, []File{{Name: "ca.crt", Data: s.cert, Mode: 0o644}, {Name: "pgbackrest.conf", Mode: 0o644, Data: `[global]
repo1-type=s3
repo1-s3-uri-style=path
repo1-s3-endpoint=` + strings.TrimPrefix(value("Address"), "https://") + `
repo1-s3-region=` + value("Region") + `
repo1-s3-bucket=` + value("Bucket") + `
repo1-path=/` + value("Folder") + `
repo1-s3-key=access
repo1-s3-key-secret=` + s3Secret + `
repo1-storage-ca-file=/restored/ca.crt
repo1-cipher-type=aes-256-cbc
repo1-cipher-pass=` + key + `
lock-path=/tmp/lock
spool-path=/tmp/spool
log-level-file=off
log-level-console=off
[` + value("Stanza") + `]
pg1-path=/restored/data
`}}))
	return d.n.Helper(ctx, Helper{Stanza: "elsewhere", Image: image, Snapshot: true, Network: d.name + "-net", Binds: []string{vol + ":/restored", toolsVolume + ":/opt/docktrine:ro"},
		Cmd: []string{"bash", "-euc", `
mkdir /restored/data; chown postgres /restored /restored/data; chmod 700 /restored/data; cd /restored
gosu postgres /opt/docktrine/pgbackrest --config=/restored/pgbackrest.conf --stanza=$1 --type=time --target="$2" --target-action=promote restore
printf 'local all all trust\n' >/restored/hba; touch /restored/data/postgresql.conf
gosu postgres "$(ls -d /usr/lib/postgresql/*/bin)/pg_ctl" -D /restored/data -s -w -t 120 -l /restored/log -o "-c hba_file=/restored/hba -c listen_addresses= \
	-c unix_socket_directories=/tmp" start || { cat /restored/log; exit 1; }
until [ "$(gosu postgres psql -XAtq -h /tmp -c 'SELECT pg_is_in_recovery()')" = f ]; do sleep 0.2; done
gosu postgres psql -XAtq -h /tmp -v ON_ERROR_STOP=1 -c "$3"`, "sh", value("Stanza"), moment, query}})
}

func (d *dockerTest) s3Restore(version string) {
	d.create(version)
	db := d.expect(database.ManagedRunning)
	d.m.reserve = diskReserveForTests
	d.watch()
	ctx := context.Background()
	s := d.s3()
	d.sql(`CREATE TABLE secret AS SELECT 'plain-words-to-look-for' || i AS v FROM generate_series(1, 1000) i`)
	stop := d.writer()
	key := s.join()
	if !strings.Contains(key.Recovery, key.Key) || !strings.Contains(key.Recovery, db.Stanza) || strings.Contains(key.Recovery, s3Secret) {
		d.Errorf("to save: %s", key.Recovery)
	}

	// On demand: one in each place
	d.snapshot()
	_, list, err := d.m.Snapshots(d.get(), time.Now())
	d.must(err)
	count := map[string]int{}
	for _, x := range list {
		if x.Status != database.SnapshotOK {
			d.Errorf("%+v", x)
		}
		count[x.Target]++
	}
	if count["node"] != 1 || count["s3"] != 2 {
		d.Errorf("snapshots %v", count)
	}
	time.Sleep(2 * time.Second)
	moment := d.sql(`SELECT clock_timestamp()`)
	time.Sleep(time.Second)
	d.sql(`DROP TABLE secret`)
	stop()
	want := d.sql(logged + ` WHERE at < '` + moment + `'::timestamptz - interval '100 ms'`)
	d.sql(`SELECT pg_switch_wal()`)
	s.until("archived", func(node, s3 TargetStatus) bool { return node.WaitingBytes+s3.WaitingBytes == 0 && len(s3.Gaps) == 0 })
	if a := d.alerts(); a != "" {
		d.Errorf("alerts: %s", a)
	}
	if n := s.sh(`grep -rl plain-words /data | wc -l; find /data -type f | wc -l`); !strings.HasPrefix(n, "0\n") || strings.HasSuffix(n, "\n0") {
		d.Errorf("in the bucket, readable and all: %q", n)
	}
	// Its keys: not in a command, an environment or PostgreSQL's log
	c, err := d.n.cli.ContainerInspect(ctx, containerName(d.name, 1))
	d.must(err)
	logs, err := d.n.logs(ctx, containerName(d.name, 1), "all")
	d.must(err)
	for _, x := range []string{key.Key, s3Secret} {
		if strings.Contains(fmt.Sprintf("%v %v %v", c.Config.Env, c.Config.Cmd, c.Args), x) || strings.Contains(logs, x) {
			d.Error("a key can be read where it shouldn't")
		}
	}

	// The node is lost: the database, its volumes and its own snapshots
	_, err = d.n.cli.NetworkCreate(ctx, d.name+"-net", network.CreateOptions{})
	d.must(err)
	defer func() { d.n.remove(s.id); d.must(d.n.cli.NetworkRemove(ctx, d.name+"-net")) }()
	d.must(d.n.cli.NetworkConnect(ctx, d.name+"-net", s.id, &network.EndpointSettings{Aliases: []string{"s3.test"}}))
	d.must(d.n.cli.NetworkDisconnect(ctx, networkName(d.name), s.id, true))
	plan, err := d.m.PlanDestroy(d.get(), true)
	d.must(err)
	if !strings.Contains(strings.Join(plan.Keeps, ";"), "snapshots in S3 https://s3.test/bucket/"+d.name) {
		d.Errorf("plan %+v", plan)
	}
	_, _, err = d.m.Destroy(d.get(), true, "test")
	d.must(err)
	d.m.wg.Wait()
	d.noSnapshots(db.Stanza)

	got, err := s.elsewhere(version, db.Image, key.Recovery, key.Key, moment, logged+` WHERE at < '`+moment+`'::timestamptz - interval '100 ms'`)
	d.must(err)
	if got != want || strings.HasPrefix(want, "0 ") {
		d.Errorf("restored %s, want %s", got, want)
	}
	if n, err := s.elsewhere(version, db.Image, key.Recovery, key.Key, moment, `SELECT count(*) FROM secret`); err != nil || n != "1000" {
		d.Errorf("the table dropped later: %s %v", n, err)
	}
	if out, err := s.elsewhere(version, db.Image, key.Recovery, strings.Repeat("0", 64), moment, "SELECT 1"); err == nil {
		d.Errorf("restored with a wrong key: %s", out)
	}
}

// What is refused before anything is saved, and a key from before.
func (d *dockerTest) s3Refused() {
	d.create("")
	d.expect(database.ManagedRunning)
	d.m.reserve = diskReserveForTests
	d.watch()
	ctx, s := context.Background(), d.s3()
	key := s.join()
	d.must(d.m.RemoveS3(d.get()))
	d.m.wg.Wait()
	if len(d.summary().Targets) != 1 {
		d.Errorf("removed: %+v", d.summary())
	}
	if out := d.conf(); strings.Contains(out, s3Secret) || strings.Contains(out, key.Key) {
		d.Error("the keys stay on the node")
	}
	for want, change := range map[string]func(*S3Request){
		"has to be HTTPS":            func(r *S3Request) { r.Endpoint = "http://s3.test" },
		"no.test can't be found":     func(r *S3Request) { r.Endpoint = "https://no.test" },
		"s3.test:444 doesn't answer": func(r *S3Request) { r.Endpoint += ":444" },
		"isn't trusted":              func(r *S3Request) { r.CACert = "" },
		"refuses the access key":     func(r *S3Request) { r.SecretKey = "wrong" },
		"no bucket other":            func(r *S3Request) { r.Bucket = "other" },
		// It has the snapshots from before
		"Give their encryption key": func(r *S3Request) {},
		"that key doesn't open":     func(r *S3Request) { r.Key = strings.Repeat("0", 64) },
	} {
		r := s.request()
		change(&r)
		_, err := d.m.SetS3(ctx, d.get(), r)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "***") || strings.Contains(err.Error(), s3Secret) {
			d.Errorf("want %q: %v", want, err)
		}
		if len(d.summary().Targets) != 1 {
			d.Fatalf("%s: it was saved", want)
		}
	}
	if n := s.sh(`find /data -name 'try-*' | wc -l`); n != "0" {
		d.Errorf("%s of the tests are left in the bucket", n)
	}

	// Another folder: nothing is sent before the key comes back
	r := s.request()
	r.Path = "another/folder"
	other, err := d.m.SetS3(ctx, d.get(), r)
	d.must(err)
	d.watch()
	d.m.wg.Wait()
	if at := s.target(); !at.Unconfirmed || at.State != database.TargetSetup || at.UsedBytes != 0 || s.sh(`ls /data/bucket`) != d.name {
		d.Errorf("before it's confirmed: %+v", at)
	}
	if err := d.m.ConfirmS3(d.get(), key.Key); err == nil || strings.Contains(err.Error(), other.Key) {
		d.Errorf("confirmed with another key: %v", err)
	}
	// Set up again: a new key, and the last one is no good
	again, err := d.m.SetS3(ctx, d.get(), S3Request{})
	d.must(err)
	if again == nil || again.Key == other.Key || d.m.ConfirmS3(d.get(), other.Key) == nil {
		d.Error("the key that wasn't confirmed still works")
	}
	d.must(d.m.RemoveS3(d.get()))
	d.m.wg.Wait()

	// The key from before opens what is there, and there is no new one
	r = s.request()
	r.Key = " " + strings.ToUpper(key.Key) + "\n"
	if made, err := d.m.SetS3(ctx, d.get(), r); err != nil || made != nil {
		d.Fatalf("with the key from before: %v %v", made, err)
	}
	d.m.wg.Wait()
	d.watch()
	d.m.wg.Wait()
	n := 0
	_, list, err := d.m.Snapshots(d.get(), time.Now())
	d.must(err)
	for _, x := range list {
		if x.Target == "s3" && x.Status == database.SnapshotOK {
			n++
		}
	}
	if at := s.target(); at.State != database.TargetOK || at.Unconfirmed || n != 2 {
		d.Errorf("%d snapshots, with the one from before: %+v", n, at)
	}

	// Changed while it's used: tested first, and only where its snapshots are
	if _, err := d.m.SetS3(ctx, d.get(), S3Request{SecretKey: "wrong"}); err == nil {
		d.Error("a wrong secret key is saved")
	}
	if _, err := d.m.SetS3(ctx, d.get(), S3Request{Path: "elsewhere"}); err == nil || !strings.Contains(err.Error(), "aren't in") {
		d.Errorf("moved away from its snapshots: %v", err)
	}
	if made, err := d.m.SetS3(ctx, d.get(), S3Request{KeepDays: 60}); err != nil || made != nil {
		d.Errorf("%v %v", made, err)
	}
	d.m.wg.Wait()
	if out := d.conf(); !strings.Contains(out, "repo2-retention-full=60") {
		d.Error("the node doesn't know of the new days")
	}
	d.must(d.m.TestS3(ctx, d.get()))
	s.stop()
	var failed *S3Error
	if err := d.m.TestS3(ctx, d.get()); !errors.As(err, &failed) {
		d.Errorf("tested while it's down: %v", err)
	}
}

func (d *dockerTest) conf() string {
	d.Helper()
	out, err := d.n.Exec(context.Background(), containerName(d.name, 1), "postgres", "sh", "-c", "cat /etc/docktrine/pgbackrest*.conf")
	d.must(err)
	return out
}

// S3 is down, for a moment and until the disk is short: the database and the
// node's own copy go on.
func (d *dockerTest) s3Down() {
	d.create("")
	d.expect(database.ManagedRunning)
	d.m.reserve = diskReserveForTests
	d.watch()
	s := d.s3()
	stop := d.writer()
	started := d.sql(`SELECT pg_postmaster_start_time()`)
	s.join()

	s.stop()
	d.m.behindFor = 45 * time.Second
	d.sql(`SELECT pg_switch_wal()`)
	s.until("behind", func(node, s3 TargetStatus) bool {
		return node.State == database.TargetOK && node.WaitingBytes < s3.WaitingBytes && s3.State == database.TargetBehind && strings.Contains(s3.Message, "s3.test doesn't answer")
	})
	if a := d.alerts(); !strings.Contains(a, "database-archive warning") || !strings.Contains(a, "aren't in S3") {
		d.Errorf("alerts: %s", a)
	}
	// The node's own go on, S3's says why not
	d.snapshot()
	_, list, err := d.m.Snapshots(d.get(), time.Now())
	d.must(err)
	if list[0].Target != "s3" || list[0].Status != database.SnapshotFailed || list[1].Target != "node" || list[1].Status != database.SnapshotOK {
		d.Errorf("snapshots with S3 down: %+v %+v", list[0], list[1])
	}
	s.start()
	s.until("caught up", func(_, s3 TargetStatus) bool { return s3.State == database.TargetOK && s3.WaitingBytes == 0 })
	d.snapshot()
	d.watch() // which closes the alert
	if at := s.target(); len(at.Gaps) != 0 || at.State != database.TargetOK || d.alerts() != "" {
		d.Errorf("back: %+v, alerts %q", at, d.alerts())
	}

	// Again, and the disk is nearly full
	s.stop()
	d.sql(`SELECT pg_switch_wal()`)
	s.until("behind again", func(_, s3 TargetStatus) bool { return s3.State == database.TargetBehind })
	free := d.summary().Targets[0].DiskFree
	d.m.reserve = func(int64) int64 { return free + free/4 }
	d.watch()
	node, at := d.summary().Targets[0], s.target()
	if node.State != database.TargetOK || at.State != database.TargetPaused || at.PausedAt == nil || !strings.Contains(d.alerts(), "to S3 are paused") {
		d.Errorf("short of room: %+v %+v, alerts %q", node, at, d.alerts())
	}
	paused := *at.PausedAt
	d.m.reserve = diskReserveForTests
	d.sql(`SELECT pg_switch_wal()`)
	d.waiting(false)
	s.until("still paused", func(node, s3 TargetStatus) bool {
		return node.State == database.TargetOK && s3.State == database.TargetPaused
	})
	if to := s.target().To; to.After(paused) {
		d.Errorf("paused at %s, and can be restored from S3 to %s", paused, to)
	}
	for range 3 {
		d.sql(`SELECT pg_switch_wal()`)
		time.Sleep(time.Second)
	}
	s.start()
	s.until("resumed", func(_, s3 TargetStatus) bool { return s3.State == database.TargetOK && s3.PausedAt == nil })
	stop()
	node, at = d.summary().Targets[0], s.target()
	if len(node.Gaps) != 0 || len(at.Gaps) != 1 || at.Gaps[0].To == nil || !at.Gaps[0].To.After(paused) || d.alerts() != "" {
		d.Errorf("resumed: %+v %+v, alerts %q", node, at, d.alerts())
	}
	if got := d.sql(`SELECT pg_postmaster_start_time()`); got != started {
		d.Error("PostgreSQL started again")
	}
}

// Storage that hangs holds up the node's own copy, until it's taken out.
func (d *dockerTest) s3Hangs() {
	d.create("")
	d.expect(database.ManagedRunning)
	d.m.reserve = diskReserveForTests
	d.watch()
	s := d.s3()
	stop := d.writer()
	s.join()
	d.must(d.n.cli.ContainerPause(context.Background(), s.id))
	d.m.behindFor = 20 * time.Second
	for range 3 {
		d.sql(`SELECT pg_switch_wal()`)
		time.Sleep(200 * time.Millisecond)
	}
	s.until("out of the way", func(_, s3 TargetStatus) bool { return s3.State == database.TargetPaused })
	if at := s.target(); !strings.Contains(at.Message, "s3.test doesn't answer, and that held up the node's own copy") {
		d.Errorf("paused: %q", at.Message)
	}
	s.until("on the node", func(node, _ TargetStatus) bool { return node.WaitingBytes == 0 && node.State == database.TargetOK })
	if got := d.snapshot(); got.Status != database.SnapshotOK || got.Target != "node" {
		d.Errorf("on the node: %+v", got)
	}
	d.must(d.n.cli.ContainerUnpause(context.Background(), s.id))
	s.until("resumed", func(_, s3 TargetStatus) bool { return s3.State == database.TargetOK && s3.PausedAt == nil })
	stop()
	if node := d.summary().Targets[0]; len(node.Gaps) != 0 {
		d.Errorf("on the node: %+v", node)
	}
}
