package commands

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/version"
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
