package commands

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/version"
	"github.com/spf13/cobra"
)

func TestCheckServerVersion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("User-Agent"); !strings.HasPrefix(got, "docktrine-cli/") {
			t.Errorf("User-Agent %q", got)
		}
		w.Header().Set(version.Header, "v0.4.0")
		w.Write([]byte(`{"version":"v0.4.0","commit":"abc1234","min_cli":"v0.3.0"}`))
	}))
	defer srv.Close()
	baseURL = srv.URL
	exited := false
	exit = func(int) { exited = true }
	t.Cleanup(func() { version.Version = "dev"; baseURL = ""; exit = os.Exit })

	for _, tc := range []struct {
		cli     string
		refused bool
	}{
		{"v0.4.0", false},
		{"v0.3.2", false}, // behind, but supported: a warning
		{"v0.5.0", false}, // ahead: a warning
		{"v0.2.9", true},
		{"dev", false},
		{"v0.2.0-3-gabc1234", false},
	} {
		version.Version = tc.cli
		versionChecked, exited = false, false
		resp, err := makeRequest("GET", srv.URL+"/api/version", nil)
		if tc.refused != (err != nil) || tc.refused != exited {
			t.Errorf("CLI %s: err = %v, exited = %v", tc.cli, err, exited)
		}
		if err == nil {
			resp.Body.Close()
		} else if !strings.Contains(err.Error(), "docktrine update") {
			t.Errorf("refusal doesn't say how to fix it: %v", err)
		}
	}
}

// A CLI too old for the server must be refused before its first change
// reaches the server, not after.
func TestTooOldCLIRefusedBeforeWrite(t *testing.T) {
	writes := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(version.Header, "v0.4.0")
		if r.Method != http.MethodGet {
			writes++
		}
		w.Write([]byte(`{"version":"v0.4.0","commit":"abc1234","min_cli":"v0.3.0"}`))
	}))
	defer srv.Close()
	baseURL = srv.URL
	exited := false
	exit = func(int) { exited = true }
	t.Cleanup(func() { version.Version = "dev"; baseURL = ""; exit = os.Exit })

	for _, tc := range []struct {
		cli     string
		refused bool
	}{
		{"v0.2.9", true},
		{"v0.3.2", false},
		{"dev", false},
	} {
		version.Version = tc.cli
		versionChecked, exited, writes = false, false, 0
		resp, err := makeRequest("POST", srv.URL+"/api/apps", nil)
		if tc.refused {
			if err == nil || !exited || writes != 0 {
				t.Errorf("CLI %s: err = %v, exited = %v, writes = %d; want refused with no write", tc.cli, err, exited, writes)
			}
			continue
		}
		if err != nil || writes != 1 {
			t.Errorf("CLI %s: err = %v, writes = %d", tc.cli, err, writes)
		}
		if resp != nil {
			resp.Body.Close()
		}
	}
}

// Packages make the completion scripts where nobody is logged in.
func TestCompletionNeedsNoLogin(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AppData", t.TempDir())
	t.Setenv("DOCKTRINE_API_URL", "")
	t.Setenv("DOCKTRINE_API_KEY", "")
	reset := func() { apiURL, apiKey, baseURL, urlSource, keySource = "", "", "", "", "" }
	reset() // what other tests left
	t.Cleanup(reset)
	for name, wantErr := range map[string]bool{"completion": false, "__complete": false, "status": true} {
		root := &cobra.Command{Use: "docktrine"}
		cmd := &cobra.Command{Use: name}
		root.AddCommand(cmd)
		if err := rootCmd.PersistentPreRunE(cmd, nil); (err != nil) != wantErr {
			t.Errorf("%s, not logged in: %v", name, err)
		}
	}
}

// The warning says what to do about it, which isn't "docktrine update" for a
// CLI from Nix.
func TestVersionWarningAdvice(t *testing.T) {
	stderr := os.Stderr
	t.Cleanup(func() {
		version.Version, versionChecked, executable, os.Stderr = "dev", false, os.Executable, stderr
	})
	version.Version = "v0.7.0" // ahead, so the server isn't asked anything
	for exe, want := range map[string]string{
		"/usr/local/bin/docktrine":               `Run "docktrine update".`,
		"/nix/store/abc-docktrine/bin/docktrine": "github:Zeptile/docktrine/v0.6.0",
	} {
		executable = func() (string, error) { return exe, nil }
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		os.Stderr = w
		err = compareWithServer("v0.6.0", nil)
		os.Stderr = stderr
		w.Close()
		got, _ := io.ReadAll(r)
		if err != nil || !strings.Contains(string(got), want) {
			t.Errorf("%s: %q, %v; want %q", exe, got, err, want)
		}
	}
}
