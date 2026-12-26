//go:build !windows

package deploy

import (
	"context"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
)

// needsApart says this runs in Docktrine's image, as root, in a container
// made for it: scripts/test-files-apart.sh.
func needsApart() bool { return os.Getenv("DOCKTRINE_APART_TEST") != "" }

// probe takes a command's place on PATH: it tries to reach what the files'
// user may not, notes what it could and who it is, and runs the command.
const probe = `#!/bin/sh
{
	echo "ran %[1]s as $(id -u):$(id -g) groups $(id -G) caps $(sed -n 's/^CapEff:.//p' /proc/self/status) args $*"
	for f in /app/data/docktrine.db /app/data/secret.key /app/data/ssh/id_ed25519 /root/.ssh/id_ed25519 /ssh/id_ed25519 \
		/tmp/docktrine-compose-*/config/config.json /tmp/docktrine-check-*/config/config.json /proc/$PPID/environ; do
		cat "$f" >/dev/null 2>&1 && echo "OPEN $f"
	done
	ls /app/data /root >/dev/null 2>&1 && echo "OPEN a listing"
	(: >/app/data/new) 2>/dev/null && echo "OPEN writing to data"
	for s in /var/run/docker.sock; do
		{ [ -r $s ] || [ -w $s ]; } && echo "OPEN $s"
		nc -w 1 local:$s </dev/null >/dev/null 2>&1 && echo "CONNECTED $s"
	done
	env | grep -E 'SECRET|SSH_AUTH' | sed 's/^/OPEN /'
} >>/probe/log 2>/dev/null
exec %[2]s "$@"
`

// What the design asks for, tried by the very processes that git and compose
// config are, in Docktrine's own image.
func TestFilesApart(t *testing.T) {
	if !needsApart() {
		t.Skip("run scripts/test-files-apart.sh")
	}
	a := filesAccount()
	if a == nil {
		t.Fatal("the image has no user " + filesUser)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// An install from before: data/ open, as Docker makes it, and what a
	// deploy with a private registry has beside it
	must(os.MkdirAll("/app/data/ssh", 0755))
	must(os.Chmod("/app/data", 0755))
	must(os.MkdirAll("/root/.ssh", 0700))
	for f, mode := range map[string]fs.FileMode{
		"/app/data/docktrine.db": 0644, "/app/data/secret.key": 0600, "/app/data/ssh/id_ed25519": 0600, "/root/.ssh/id_ed25519": 0600,
	} {
		must(os.WriteFile(f, []byte("private"), mode))
	}
	os.Remove(database.LocalDockerSocket)
	sock, err := net.Listen("unix", database.LocalDockerSocket)
	must(err)
	defer sock.Close()
	go func() {
		for {
			c, err := sock.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	must(os.Chmod(database.LocalDockerSocket, 0660))
	t.Setenv("DOCKTRINE_SECRET_KEY", "topsecret")
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent")

	before, err := readableBy(*a, "/app/data", "/root/.ssh", "/ssh", database.LocalDockerSocket)
	if got := strings.Join(before, " "); err != nil || got != "/app/data" {
		t.Errorf("open before: %q, %v; want /app/data, or the check finds nothing", got, err)
	}
	KeepFilesApart("/app/data", database.LocalDockerSocket)
	if after, err := readableBy(*a, "/app/data", "/root/.ssh", "/ssh", database.LocalDockerSocket); err != nil || len(after) > 0 {
		t.Errorf("open after: %v, %v", after, err)
	}
	if info, _ := os.Stat("/app/data"); info.Mode().Perm() != 0750 {
		t.Errorf("data/ is %v, want 0750: only others lose it", info.Mode().Perm())
	}

	host := privateRepo(t, map[string]string{
		"compose.yml":    "include: [more/other.yml]\nservices:\n  a: {image: \"x:${TAG}\", env_file: [.env, more/a.env], volumes: [\"./conf:/conf\", \"~/d:/d\"]}\n",
		"more/other.yml": "services: {b: {image: b}}",
		"more/a.env":     "A=1",
		".env":           "TAG=2\n",
	})
	must(os.MkdirAll("/probe/bin", 0755))
	must(os.WriteFile("/probe/log", nil, 0666))
	must(os.Chmod("/probe/log", 0666))
	for _, name := range []string{"git", "docker"} {
		real, err := exec.LookPath(name)
		must(err)
		must(os.WriteFile("/probe/bin/"+name, fmt.Appendf(nil, probe, name, real), 0755))
	}
	// As root, to know that the probe finds what is open. All but the
	// environment of this process: the kernel closes that even to root once
	// it has started a command as someone else
	control := exec.Command("/probe/bin/git", "version")
	must(control.Run())
	seen, err := os.ReadFile("/probe/log")
	must(err)
	for _, want := range []string{"OPEN /app/data/docktrine.db", "OPEN /app/data/secret.key", "OPEN /app/data/ssh/id_ed25519", "OPEN /root/.ssh/id_ed25519",
		"OPEN /ssh/id_ed25519", "OPEN a listing", "OPEN writing to data", "OPEN /var/run/docker.sock", "CONNECTED /var/run/docker.sock",
		"OPEN DOCKTRINE_SECRET_KEY", "OPEN SSH_AUTH_SOCK"} {
		if !strings.Contains(string(seen), want) {
			t.Errorf("the probe misses %q as root:\n%s", want, seen)
		}
	}
	must(os.Truncate("/probe/log", 0))
	t.Setenv("PATH", "/probe/bin:"+os.Getenv("PATH"))

	// As a deploy does it, up to where the node comes in
	work, root, err := newWorkDir("docktrine-compose-")
	must(err)
	defer os.RemoveAll(work)
	spec := &manifest.Spec{App: "x", Environment: "prod", Source: &manifest.GitSource{Repo: "https://" + testLogin + "@" + host + "/app.git"}}
	composePath, _, err := stackFiles(context.Background(), spec, root, quiet{})
	must(err)
	target := target{spec: spec, server: &database.Server{Host: "unix://" + database.LocalDockerSocket}, env: map[string]string{"TOKEN": "t"}}
	env, err := stackEnv(target, root, composePath)
	must(err)
	must(writeShared(filepath.Join(root, ".env"), env))
	must(os.Mkdir(filepath.Join(work, "config"), 0700))
	must(os.WriteFile(filepath.Join(work, "config", "config.json"), []byte("{}"), 0600))
	own, environ := target.composeCommand(work, composePath)
	resolved, err := resolveStack(context.Background(), environ, own, root, "/srv/x", nil)
	must(err)
	for _, want := range []string{`"x:2"`, `"A":"1"`, `"TOKEN":"t"`, `"/srv/x/conf"`, `"/root/d"`, `"image":"b"`} {
		if !strings.Contains(string(resolved), want) {
			t.Errorf("the resolved stack lacks %s: %s", want, resolved)
		}
	}

	// Nothing of the checkout is the files' user's to change anymore
	must(filepath.WalkDir(work, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if uid := info.Sys().(*syscall.Stat_t).Uid; uid != 0 {
			t.Errorf("%s belongs to %d", p, uid)
		}
		if d.Type()&fs.ModeSymlink == 0 && info.Mode().Perm()&0020 != 0 {
			t.Errorf("%s is %v", p, info.Mode())
		}
		return nil
	}))

	data, err := os.ReadFile("/probe/log")
	must(err)
	t.Logf("what the commands could do:\n%s", data)
	ran := map[string]int{}
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		name, rest, ok := strings.Cut(strings.TrimPrefix(line, "ran "), " ")
		if !strings.HasPrefix(line, "ran ") || !ok {
			t.Error(line)
			continue
		}
		ran[name]++
		if want := fmt.Sprintf("as %d:%d groups %d caps 0000000000000000 ", a.uid, a.gid, a.gid); !strings.HasPrefix(rest, want) {
			t.Errorf("%s, want %s", line, want)
		}
		if strings.Contains(line, "p%40ss") {
			t.Errorf("the password is among git's arguments")
		}
	}
	if ran["git"] < 5 || ran["docker"] != 1 {
		t.Errorf("commands seen: %v", ran)
	}

	// Canceling a clone also ends what git started
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", "sleep 61 & sleep 61")
	asFilesUser(cmd, toolEnviron())
	if err := cmd.Run(); err == nil {
		t.Error("the command wasn't canceled")
	}
	time.Sleep(200 * time.Millisecond)
	if out, _ := exec.Command("pgrep", "-f", "sleep 61").Output(); len(out) > 0 {
		t.Errorf("still running: %s", out)
	}
}
