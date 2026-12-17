package commands

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// No test may read, use or replace the login of whoever runs it.
func TestMain(m *testing.M) {
	os.Unsetenv("DOCKTRINE_API_URL")
	os.Unsetenv("DOCKTRINE_API_KEY")
	home, err := os.MkdirTemp("", "docktrine-cli-test")
	if err != nil {
		panic(err)
	}
	setHome(home, func(k, v string) { os.Setenv(k, v) })
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

func setHome(dir string, set func(k, v string)) {
	set("HOME", dir)
	set("USERPROFILE", dir)
	set("AppData", filepath.Join(dir, "AppData"))
	set("XDG_CONFIG_HOME", filepath.Join(dir, ".config"))
	set("DOCKER_CONFIG", filepath.Join(dir, ".docker"))
}

// fakeServer is a Docktrine server that knows one key and records every key
// it's sent.
type fakeServer struct {
	*httptest.Server
	seen []string
}

func newFakeServer(t *testing.T, key string) *fakeServer {
	f := &fakeServer{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if k := r.Header.Get("X-API-Key"); k != "" {
			f.seen = append(f.seen, k)
		}
		switch {
		case r.URL.Path == "/api/version":
			w.Write([]byte(`{"version":"v0.4.0","min_cli":"v0.3.0"}`))
		case r.Header.Get("X-API-Key") != key:
			w.WriteHeader(401)
			w.Write([]byte(`{"error":"Invalid API key"}`))
		case r.URL.Path == "/api/me":
			w.Write([]byte(`{"user":{"username":"vera"},"role":"admin","key_name":"laptop"}`))
		default:
			w.Write([]byte(`[]`))
		}
	}))
	t.Cleanup(f.Close)
	return f
}

// run runs the CLI as a fresh process would, with stdin as its input.
func run(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	apiURL, baseURL, apiKey, urlSource, keySource = "", "", "", "", ""
	var reset func(c *cobra.Command)
	reset = func(c *cobra.Command) {
		c.Flags().VisitAll(func(f *pflag.Flag) {
			if s, ok := f.Value.(pflag.SliceValue); ok {
				s.Replace(nil)
			} else {
				f.Value.Set(f.DefValue)
			}
			f.Changed = false
		})
		for _, sub := range c.Commands() {
			reset(sub)
		}
	}
	reset(rootCmd)

	dir := t.TempDir()
	in := filepath.Join(dir, "in")
	if err := os.WriteFile(in, []byte(stdin), 0o600); err != nil {
		t.Fatal(err)
	}
	inFile, err := os.Open(in)
	if err != nil {
		t.Fatal(err)
	}
	outFile, err := os.Create(filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	oldIn, oldOut, oldErr := os.Stdin, os.Stdout, os.Stderr
	os.Stdin, os.Stdout, os.Stderr = inFile, outFile, outFile
	defer func() {
		os.Stdin, os.Stdout, os.Stderr = oldIn, oldOut, oldErr
		inFile.Close()
		outFile.Close()
	}()
	rootCmd.SetArgs(args)
	runErr := rootCmd.Execute()
	outFile.Seek(0, io.SeekStart)
	out, _ := io.ReadAll(outFile)
	return string(out), runErr
}

func mustRun(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	out, err := run(t, stdin, args...)
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return out
}

func wantError(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want one with %q", parts)
	}
	for _, p := range parts {
		if !strings.Contains(err.Error(), p) {
			t.Errorf("error %q doesn't say %q", err, p)
		}
	}
}

func TestLoginSavesPrivately(t *testing.T) {
	setHome(t.TempDir(), t.Setenv)
	srv := newFakeServer(t, "dkt_good")

	_, err := run(t, "", "whoami")
	wantError(t, err, "not logged in", "docktrine login")

	_, err = run(t, "dkt_bad\n", "login", srv.URL, "--key-stdin")
	wantError(t, err, "refused", "/#/account", "Nothing was saved")
	path, _ := loginPath()
	if _, err := os.Stat(path); err == nil {
		t.Fatal("a refused key was saved")
	}

	out := mustRun(t, "dkt_good\r\n", "login", srv.URL+"/#/account", "--key-stdin")
	if strings.Contains(out, "dkt_good") {
		t.Errorf("login shows the key:\n%s", out)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if info.Mode().Perm() != 0o600 {
			t.Errorf("login file is %v", info.Mode().Perm())
		}
		if dir, _ := os.Stat(filepath.Dir(path)); dir.Mode().Perm() != 0o700 {
			t.Errorf("login directory is %v", dir.Mode().Perm())
		}
		// Opened up by something else: closed again at the next use
		os.Chmod(path, 0o644)
		if out := mustRun(t, "", "whoami"); !strings.Contains(out, "warning") {
			t.Errorf("no warning about a readable login file:\n%s", out)
		}
		if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
			t.Errorf("login file stays %v", info.Mode().Perm())
		}
	}

	out = mustRun(t, "", "whoami")
	for _, want := range []string{srv.URL, "vera", "admin", "laptop", path} {
		if !strings.Contains(out, want) {
			t.Errorf("whoami doesn't say %q:\n%s", want, out)
		}
	}
	if out := mustRun(t, "", "version"); !strings.Contains(out, "v0.4.0 at "+srv.URL) {
		t.Errorf("version doesn't use the login:\n%s", out)
	}

	out = mustRun(t, "", "logout")
	if !strings.Contains(out, "Logged out of "+srv.URL) {
		t.Errorf("logout says:\n%s", out)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("logout left the file")
	}
}

func TestLoginRefusesKeysAsArguments(t *testing.T) {
	setHome(t.TempDir(), t.Setenv)
	srv := newFakeServer(t, "dkt_good")
	_, err := run(t, "", "login", srv.URL, "--api-key", "dkt_good")
	wantError(t, err, "--key-stdin")
	_, err = run(t, "", "login", "dkt_good")
	wantError(t, err, "API key, not an address")
	_, err = run(t, "", "login", srv.URL)
	wantError(t, err, "no terminal", "--key-stdin")
	_, err = run(t, "\n", "login", srv.URL, "--key-stdin")
	wantError(t, err, "no API key given")
	if len(srv.seen) > 0 {
		t.Errorf("keys were sent: %q", srv.seen)
	}
}

// The promise of a saved key: no other server ever sees it.
func TestSavedKeyStaysWithItsServer(t *testing.T) {
	setHome(t.TempDir(), t.Setenv)
	home := newFakeServer(t, "dkt_saved")
	other := newFakeServer(t, "dkt_other")
	mustRun(t, "dkt_saved", "login", home.URL, "--key-stdin")

	for _, args := range [][]string{
		{"whoami", "--api-url", other.URL},
		{"keys", "list", "--api-url", other.URL},
		{"nodes", "list", "--api-url", other.URL + "/"},
	} {
		_, err := run(t, "", args...)
		wantError(t, err, "not logged in to "+other.URL, "docktrine login "+other.URL)
	}
	mustRun(t, "", "version", "--api-url", other.URL)

	t.Setenv("DOCKTRINE_API_URL", other.URL)
	_, err := run(t, "", "whoami")
	wantError(t, err, "not logged in to "+other.URL)
	mustRun(t, "", "version")

	// The same port on another name, https instead of http, another path
	for _, u := range []string{
		strings.Replace(home.URL, "127.0.0.1", "localhost", 1),
		strings.Replace(home.URL, "http://", "https://", 1),
		home.URL + "/elsewhere",
		strings.Replace(home.URL, "http://", "http://someone@", 1),
	} {
		t.Setenv("DOCKTRINE_API_URL", u)
		if _, err := run(t, "", "whoami"); err == nil || !strings.Contains(err.Error(), "not logged in") {
			t.Errorf("%s: err = %v", u, err)
		}
	}
	if len(other.seen) > 0 {
		t.Errorf("the other server was sent %q", other.seen)
	}

	// Another spelling of the same server is the same server
	t.Setenv("DOCKTRINE_API_URL", strings.Replace(home.URL, "http://", "HTTP://", 1)+"/")
	mustRun(t, "", "whoami")
}

// Go forwards custom headers across redirects, so the key needs its own rule.
func TestSavedKeyDoesNotFollowRedirects(t *testing.T) {
	setHome(t.TempDir(), t.Setenv)
	other := newFakeServer(t, "dkt_saved")
	moved := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if moved {
			http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
			return
		}
		if r.URL.Path == "/api/version" {
			w.Write([]byte(`{"version":"v0.4.0"}`))
			return
		}
		w.Write([]byte(`{"key_name":"laptop"}`))
	}))
	defer srv.Close()
	mustRun(t, "dkt_saved", "login", srv.URL, "--key-stdin")

	moved = true
	_, err := run(t, "", "whoami")
	wantError(t, err, "redirects to "+other.URL, "docktrine login "+other.URL)
	if len(other.seen) > 0 {
		t.Fatalf("the redirect took the key along: %q", other.seen)
	}

	// Set by hand, it goes where it went before
	t.Setenv("DOCKTRINE_API_URL", srv.URL)
	t.Setenv("DOCKTRINE_API_KEY", "dkt_saved")
	mustRun(t, "", "whoami")
}

func TestSettingsOrder(t *testing.T) {
	setHome(t.TempDir(), t.Setenv)
	saved := newFakeServer(t, "dkt_saved")
	env := newFakeServer(t, "dkt_env")
	flag := newFakeServer(t, "dkt_flag")
	mustRun(t, "dkt_saved", "login", saved.URL, "--key-stdin")

	t.Setenv("DOCKTRINE_API_URL", env.URL)
	t.Setenv("DOCKTRINE_API_KEY", "dkt_env")
	if out := mustRun(t, "", "whoami"); !strings.Contains(out, env.URL+" (from DOCKTRINE_API_URL)") || !strings.Contains(out, "(from DOCKTRINE_API_KEY)") {
		t.Errorf("the environment isn't used first:\n%s", out)
	}
	if out := mustRun(t, "", "whoami", "--api-url", flag.URL, "--api-key", "dkt_flag"); !strings.Contains(out, flag.URL+" (from --api-url)") {
		t.Errorf("the flags aren't used first:\n%s", out)
	}
	if out := mustRun(t, "", "servers"); !strings.Contains(out, "are set in this shell") {
		t.Errorf("servers doesn't say the environment wins:\n%s", out)
	}

	t.Setenv("DOCKTRINE_API_KEY", "dkt_revoked")
	_, err := run(t, "", "whoami")
	wantError(t, err, "refused", "DOCKTRINE_API_KEY")

	// With both set, a login file nobody can read doesn't matter: CI and
	// existing setups never touch it
	t.Setenv("DOCKTRINE_API_KEY", "dkt_env")
	path, _ := loginPath()
	os.WriteFile(path, []byte("{"), 0o600)
	mustRun(t, "", "whoami")
	os.Unsetenv("DOCKTRINE_API_URL")
	_, err = run(t, "", "whoami")
	wantError(t, err, "damaged", path)
}

func TestSeveralServers(t *testing.T) {
	setHome(t.TempDir(), t.Setenv)
	one := newFakeServer(t, "dkt_one")
	two := newFakeServer(t, "dkt_two")
	mustRun(t, "dkt_one", "login", one.URL, "--key-stdin")
	mustRun(t, "dkt_two", "login", two.URL, "--key-stdin")

	if out := mustRun(t, "", "whoami"); !strings.Contains(out, two.URL) {
		t.Errorf("the last login isn't used:\n%s", out)
	}
	mustRun(t, "", "servers", "use", strings.TrimPrefix(one.URL, "http://"))
	if out := mustRun(t, "", "whoami"); !strings.Contains(out, one.URL) {
		t.Errorf("didn't switch:\n%s", out)
	}
	// Both answer to 127.0.0.1
	_, err := run(t, "", "servers", "use", "127.0.0.1")
	wantError(t, err, "whole address")
	_, err = run(t, "", "servers", "use", "https://nope.example.com")
	wantError(t, err, "no saved login")
	// A flag for a server with a login uses that login
	mustRun(t, "", "whoami", "--api-url", two.URL)

	// Leaving one never switches to another by itself
	mustRun(t, "", "logout")
	_, err = run(t, "", "whoami")
	wantError(t, err, "no server is selected", "docktrine servers use")
	mustRun(t, "", "servers", "use", two.URL)
	mustRun(t, "", "whoami")

	mustRun(t, "dkt_one", "login", one.URL, "--key-stdin")
	mustRun(t, "", "logout", "--all")
	_, err = run(t, "", "whoami")
	wantError(t, err, "not logged in")
	for _, k := range append(one.seen, two.seen...) {
		if k != "dkt_one" && k != "dkt_two" {
			t.Errorf("sent %q", k)
		}
	}
	for _, k := range one.seen {
		if k == "dkt_two" {
			t.Error("server one was sent server two's key")
		}
	}
}

func TestUnreachableServer(t *testing.T) {
	setHome(t.TempDir(), t.Setenv)
	srv := newFakeServer(t, "dkt_good")
	mustRun(t, "dkt_good", "login", srv.URL, "--key-stdin")
	srv.Close()
	_, err := run(t, "", "whoami")
	wantError(t, err, "couldn't reach "+srv.URL, "docktrine login")
	_, err = run(t, "dkt_good", "login", srv.URL, "--key-stdin")
	wantError(t, err, "couldn't reach "+srv.URL)

	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("<html>")) }))
	defer web.Close()
	_, err = run(t, "dkt_good", "login", web.URL, "--key-stdin")
	wantError(t, err, "not as a Docktrine server")
}

// The first use of the built-in registry logs Docker in with the saved key.
func TestRegistryLoginUsesSavedKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script as docker")
	}
	setHome(t.TempDir(), t.Setenv)
	var host string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			w.Write([]byte(`{"version":"v0.4.0"}`))
		case "/api/registry":
			json.NewEncoder(w).Encode(map[string]any{"host": host})
		default:
			w.Write([]byte(`{"user":{"username":"vera"},"key_name":"laptop"}`))
		}
	}))
	defer srv.Close()
	host = strings.TrimPrefix(srv.URL, "http://")
	mustRun(t, "dkt_good", "login", srv.URL, "--key-stdin")

	bin := t.TempDir()
	got := filepath.Join(bin, "got")
	script := "#!/bin/sh\n{ echo \"$@\"; cat; } > " + got + "\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	mustRun(t, "", "registry")
	data, _ := os.ReadFile(got)
	if want := "login " + host + " --username vera --password-stdin\ndkt_good"; string(data) != want {
		t.Errorf("docker was run as %q, want %q", data, want)
	}
}

func TestServerAddress(t *testing.T) {
	for in, want := range map[string]string{
		"docktrine.example.com":                    "https://docktrine.example.com",
		"HTTPS://Docktrine.Example.com:443/":       "https://docktrine.example.com",
		"https://docktrine.example.com/#/account":  "https://docktrine.example.com",
		"http://docktrine.example.com:80":          "http://docktrine.example.com",
		"https://example.com:8443/docktrine/?a=b":  "https://example.com:8443/docktrine",
		"localhost:3000":                           "http://localhost:3000",
		"127.0.0.1:3000":                           "http://127.0.0.1:3000",
		"http://[::1]:80":                          "http://[::1]",
		"ftp://docktrine.example.com":              "",
		"https://user:pass@docktrine.example.com/": "",
		"": "",
	} {
		got, err := serverAddress(in)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("serverAddress(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}
