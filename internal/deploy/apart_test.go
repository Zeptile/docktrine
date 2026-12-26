package deploy

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/manifest"
)

func TestSplitLogin(t *testing.T) {
	for _, c := range []struct{ in, repo, host, user, password string }{
		{"https://example.com/a/b.git", "https://example.com/a/b.git", "", "", ""},
		{"https://me:p%40ss@example.com:8443/a/b", "https://example.com:8443/a/b", "example.com:8443", "me", "p@ss"},
		{"https://token@example.com/a/b", "https://example.com/a/b", "example.com", "token", ""},
	} {
		repo, login, err := splitLogin(c.in)
		if err != nil || repo != c.repo {
			t.Errorf("%s: %q, %v", c.in, repo, err)
			continue
		}
		if login == nil {
			login = &gitLogin{}
		}
		if *login != (gitLogin{c.host, c.user, c.password}) {
			t.Errorf("%s: login %+v", c.in, *login)
		}
	}
	for _, bad := range []string{"https://me:a%0ab@example.com/x", "https://me:topsecret%zz@example.com/x"} {
		if _, _, err := splitLogin(bad); err == nil || strings.Contains(err.Error(), "topsecret") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

const testLogin = "me:p%40ss'$x"

// privateRepo serves a repository with files over https, to testLogin only,
// and returns its host. The repository is at /app.git, and has the one at
// /lib.git, which is as private, as a submodule at lib.
func privateRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	out, err := exec.Command("git", "--exec-path").Output()
	backend := filepath.Join(strings.TrimSpace(string(out)), "git-http-backend")
	if _, statErr := os.Stat(backend); err != nil || statErr != nil {
		if needsApart() {
			t.Fatal("git http-backend is needed")
		}
		t.Skip("git http-backend is not installed")
	}
	dir := t.TempDir()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, password, _ := r.BasicAuth(); user != "me" || password != "p@ss'$x" {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			http.Error(w, "who are you?", http.StatusUnauthorized)
			return
		}
		(&cgi.Handler{Path: backend, Env: []string{"GIT_PROJECT_ROOT=" + dir, "GIT_HTTP_EXPORT_ALL=1",
			"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=safe.directory", "GIT_CONFIG_VALUE_0=*"}}).ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if needsApart() {
		// The way to have the image trust a server of one's own
		f, err := os.OpenFile("/etc/ssl/certs/ca-certificates.crt", os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		f.Write(ca)
		f.Close()
	} else {
		home := t.TempDir()
		write(t, home, map[string]string{"ca.pem": string(ca), ".gitconfig": "[http]\n\tsslCAInfo = " + filepath.ToSlash(home) + "/ca.pem\n"})
		t.Setenv("HOME", home)
	}

	git := func(in string, args ...string) string {
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Dir = in
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(name string, files map[string]string, more func(work string)) string {
		work := t.TempDir()
		git(work, "init", "-q", "-b", "main")
		write(t, work, files)
		git(work, "add", "-A")
		if more != nil {
			more(work)
		}
		git(work, "commit", "-q", "-m", "x")
		git(dir, "clone", "-q", "--bare", work, name)
		return git(work, "rev-parse", "HEAD")
	}
	lib := commit("lib.git", map[string]string{"lib.txt": "from the library"}, nil)
	commit("app.git", files, func(work string) {
		write(t, work, map[string]string{".gitmodules": "[submodule \"lib\"]\n\tpath = lib\n\turl = ../lib.git\n"})
		git(work, "add", ".gitmodules")
		git(work, "update-index", "--add", "--cacheinfo", "160000,"+lib+",lib")
	})
	return strings.TrimPrefix(srv.URL, "https://")
}

// A login in the URL opens the repository and its submodules, and stays out
// of the checkout, git's arguments and its errors
func TestPrivateRepository(t *testing.T) {
	host := privateRepo(t, map[string]string{"compose.yml": "services: {a: {image: x}}"})
	repo := "https://" + testLogin + "@" + host + "/app.git"
	ctx := context.Background()

	_, dir, err := newWorkDir("docktrine-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(filepath.Dir(dir))
	commit, _, err := fetchRepo(ctx, &manifest.GitSource{Repo: repo, Ref: "main"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "lib", "lib.txt")); string(data) != "from the library" {
		t.Errorf("the submodule has %q", data)
	}
	if out, _ := exec.Command("grep", "-rlF", "p%40ss", dir).Output(); len(out) > 0 {
		t.Errorf("the password is in the checkout: %s", out)
	}

	refs, err := lsRemote(ctx, repo, "main")
	if err != nil || refs["refs/heads/main"] != commit {
		t.Errorf("ls-remote: %v, %v; want %s", refs, err, commit)
	}

	for _, login := range []string{"", "me:wrongpass@"} {
		_, empty, err := newWorkDir("docktrine-test-")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(filepath.Dir(empty))
		_, _, err = fetchRepo(ctx, &manifest.GitSource{Repo: "https://" + login + host + "/app.git", Ref: "main"}, empty)
		if err == nil || strings.Contains(err.Error(), "wrongpass") {
			t.Errorf("with login %q: %v", login, err)
		}
	}
}
