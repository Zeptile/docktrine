package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
)

// The helpers against a real Docker: what they do with other users' files
// still works, and what they have no use for is refused.
func TestHelperLimits(t *testing.T) {
	if os.Getenv("DOCKTRINE_HELPERS_TEST") == "" {
		t.Skip("set DOCKTRINE_HELPERS_TEST=1 to run helper containers on the local Docker")
	}
	ctx := context.Background()
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	const data, kept = "docktrine-helpers-test-data", "docktrine-helpers-test-backup"
	for _, name := range []string{data, kept} {
		cli.VolumeRemove(ctx, name, true)
		if _, err := cli.VolumeCreate(ctx, volume.CreateOptions{Name: name}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cli.VolumeRemove(context.Background(), name, true) })
	}
	run := func(capabilities, binds []string, cmd ...string) string {
		t.Helper()
		out, err := runHelper(ctx, cli, capabilities, binds, cmd...)
		if err != nil {
			t.Fatalf("%v: %v", cmd, err)
		}
		return out
	}

	// From inside. DAC_OVERRIDE is bit 1, FOWNER 3
	status := run(removesFiles, nil, "cat", "/proc/self/status")
	for _, want := range []string{"CapEff:\t000000000000000a", "CapBnd:\t000000000000000a", "NoNewPrivs:\t1"} {
		if !strings.Contains(status, want) {
			t.Errorf("no %q in:\n%s", want, status)
		}
	}
	if status := run(nil, nil, "cat", "/proc/self/status"); !strings.Contains(status, "CapEff:\t0000000000000000") {
		t.Errorf("a helper without capabilities has some:\n%s", status)
	}
	for what, cmd := range map[string]string{
		"writes to its own filesystem": "echo x > /here",
		"makes a device":               "mknod /data/dev c 1 3",
		"gives a file away":            "touch /data/mine && chown 1000 /data/mine",
	} {
		if out, err := runHelper(ctx, cli, removesFiles, []string{data + ":/data"}, "sh", "-c", cmd); err == nil {
			t.Errorf("it %s: %s", what, out)
		}
	}
	run(removesFiles, []string{data + ":/data"}, "rm", "-f", "/data/mine")

	// An app's files: closed to others, in a directory only its user may
	// delete from, setuid and setgid, and a device for a chroot
	// (busybox's tar gives links to root, with any capabilities)
	list := []string{"sh", "-c", `cd /data && find . | sort | while read -r f; do stat -c '%n %u:%g %a %F' "$f"; done; cat /data/app/secret`}
	run(restoresFiles, []string{data + ":/data"}, "sh", "-ec", `cd /data
mkdir app app/sticky && echo hidden >app/secret && echo x >app/sticky/file && echo x >app/setuid
mknod app/null c 1 3 && mkfifo app/pipe && ln -s /nowhere app/link
chown -R 1000:2000 app && chown 3000:3000 app/sticky/file
chown -h 0:0 app/link
chmod 600 app/secret && chmod 6755 app/setuid && chmod 1700 app/sticky && chmod 700 app`)
	before := run(readsFiles, []string{data + ":/data:ro"}, list...)
	if !strings.Contains(before, "./app/setuid 1000:2000 6755") || !strings.Contains(before, "hidden") {
		t.Fatalf("the test's files:\n%s", before)
	}
	// The commands of backup.go
	run(readsFiles, []string{data + ":/data:ro", kept + ":/backup"},
		"sh", "-c", `umask 077 && chmod 700 /backup && tar -czf "/backup/$1" -C /data . && stat -c %s "/backup/$1"`, "sh", "a.tar.gz")
	run(restoresFiles, []string{data + ":/data", kept + ":/backup:ro"},
		"sh", "-c", `gzip -t "/backup/$1" && find /data -mindepth 1 -maxdepth 1 -exec rm -rf {} + && tar -xzf "/backup/$1" -C /data`, "sh", "a.tar.gz")
	if after := run(readsFiles, []string{data + ":/data:ro"}, list...); after != before {
		t.Errorf("restored:\n%s\nwas:\n%s", after, before)
	}
	run(removesFiles, []string{data + ":/data"}, "rm", "-rf", "/data/app")
	if left := run(nil, []string{data + ":/data:ro"}, "ls", "-A", "/data"); left != "" {
		t.Errorf("not removed: %s", left)
	}

	// A stack's files go to the node and its links are checked there
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "compose.yml"), []byte("services: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := syncStack(ctx, cli, root, data); err != nil {
		t.Errorf("syncStack: %v", err)
	}
	if got := run(readsFiles, []string{data + ":/data:ro"}, "cat", "/data/compose.yml"); got != "services: {}" {
		t.Errorf("synced %q", got)
	}

	// The node's network, and its load
	if out, err := runHostHelper(ctx, cli, "cat", "/proc/net/route"); err != nil || !strings.Contains(out, "Iface") {
		t.Errorf("routes: %v %s", err, out)
	}
	if ports := hostListeners(ctx, cli); len(ports) == 0 {
		t.Error("no listening port seen on this machine")
	}
	info, err := cli.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	out := run(nil, []string{info.DockerRootDir + ":/data:ro"}, "sh", "-c", usageScript)
	if u, err := parseUsage(out); err != nil || u.MemTotal == 0 {
		t.Errorf("usage: %v from %s", err, out)
	}
}
