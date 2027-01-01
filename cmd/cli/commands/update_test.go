package commands

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/version"
)

func TestCLIName(t *testing.T) {
	if got := cliName("linux", "amd64"); got != "docktrine-linux-amd64" {
		t.Errorf("linux: %s", got)
	}
	if got := cliName("windows", "arm64"); got != "docktrine-windows-arm64.exe" {
		t.Errorf("windows: %s", got)
	}
}

func TestReplaceBinary(t *testing.T) {
	for _, moveAside := range []bool{false, true} {
		dir := t.TempDir()
		exe := filepath.Join(dir, "docktrine.exe")
		newPath := filepath.Join(dir, ".docktrine-update-1.exe")
		os.WriteFile(exe, []byte("old"), 0o755)
		os.WriteFile(newPath, []byte("new"), 0o755)
		// Left behind by an earlier Windows update
		os.WriteFile(exe+".old", []byte("older"), 0o755)

		if err := replaceBinary(newPath, exe, moveAside); err != nil {
			t.Fatalf("moveAside=%v: %v", moveAside, err)
		}
		if got, _ := os.ReadFile(exe); string(got) != "new" {
			t.Errorf("moveAside=%v: exe is %q", moveAside, got)
		}
		if _, err := os.Stat(newPath); !os.IsNotExist(err) {
			t.Errorf("moveAside=%v: the download is still there", moveAside)
		}
		if moveAside {
			if _, err := os.Stat(exe + ".old"); !os.IsNotExist(err) {
				t.Errorf("the old binary wasn't removed")
			}
		}
	}

	// If the new binary can't move in, the old one goes back
	dir := t.TempDir()
	exe := filepath.Join(dir, "docktrine.exe")
	os.WriteFile(exe, []byte("old"), 0o755)
	if err := replaceBinary(filepath.Join(dir, "missing.exe"), exe, true); err == nil {
		t.Fatal("no error")
	}
	if got, _ := os.ReadFile(exe); string(got) != "old" {
		t.Errorf("old binary not restored: %q", got)
	}
}

func TestUpdateAdvice(t *testing.T) {
	t.Cleanup(func() { executable = os.Executable })
	for _, tc := range []struct{ exe, server, want string }{
		{"/usr/local/bin/docktrine", "v0.5.4", `"docktrine update"`},
		{"/nix/store/abc-docktrine-0.5.6/bin/docktrine", "v0.6.0", "github:Zeptile/docktrine/v0.6.0"},
		{"/nix/store/abc-docktrine-0.5.6/bin/docktrine", firstFlake, "github:Zeptile/docktrine/" + firstFlake},
		{"/nix/store/abc-docktrine-0.5.6/bin/docktrine", "v0.5.5", "no package of v0.5.5"},
		{"/nix/store/abc-docktrine-0.5.6/bin/docktrine", "v0.6.0-3-gabc1234", "update it there."},
	} {
		executable = func() (string, error) { return tc.exe, nil }
		if got := updateAdvice(tc.server); !strings.Contains(got, tc.want) {
			t.Errorf("%s, server %s: %q doesn't have %q", tc.exe, tc.server, got, tc.want)
		}
	}
}

// A CLI in the Nix store is never replaced, and with the server's version
// there's nothing to do.
func TestUpdateOnNix(t *testing.T) {
	downloads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/cli/") {
			downloads++
		}
		w.Write([]byte(`{"version":"v0.6.0","min_cli":"v0.1.0"}`))
	}))
	defer srv.Close()
	update, _, err := rootCmd.Find([]string{"update"})
	if err != nil {
		t.Fatal(err)
	}
	baseURL = srv.URL
	executable = func() (string, error) { return "/nix/store/abc-docktrine/bin/docktrine", nil }
	t.Cleanup(func() {
		version.Version, baseURL, executable = "dev", "", os.Executable
		update.Flags().Set("force", "false")
	})
	for _, tc := range []struct{ cli, force, wantErr string }{
		{"v0.6.0", "false", ""},
		{"v0.6.0", "true", ""},
		{"v0.5.6", "false", "github:Zeptile/docktrine/v0.6.0"},
		{"v0.5.6", "true", "github:Zeptile/docktrine/v0.6.0"},
	} {
		version.Version = tc.cli
		update.Flags().Set("force", tc.force)
		err := update.RunE(update, nil)
		if (err != nil) != (tc.wantErr != "") || (err != nil && !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("CLI %s, --force=%s: %v", tc.cli, tc.force, err)
		}
	}
	if downloads != 0 {
		t.Errorf("%d downloads", downloads)
	}
}
