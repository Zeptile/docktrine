package handlers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/version"
	"github.com/gofiber/fiber/v2"
)

func cliApp(dir string) *fiber.App {
	app := fiber.New()
	cli := NewCLIFiles(dir)
	app.Get("/cli.sh", cli.InstallScript)
	app.Get("/cli.ps1", cli.InstallPowerShell)
	app.Get("/cli/:file", cli.Binary)
	app.Get("/api/version", GetVersion)
	return app
}

func cliGet(t *testing.T, app *fiber.App, path string, header ...string) (int, string, map[string][]string) {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		if header[i] == "Host" {
			req.Host = header[i+1]
		} else {
			req.Header.Set(header[i], header[i+1])
		}
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), resp.Header
}

func TestCLIBinary(t *testing.T) {
	dir := t.TempDir()
	content := []byte("#!fake linux binary\n")
	if err := os.WriteFile(filepath.Join(dir, "docktrine-linux-amd64"), content, 0o755); err != nil {
		t.Fatal(err)
	}
	// Outside the CLI directory, where ../ would lead
	if err := os.WriteFile(filepath.Join(filepath.Dir(dir), "secret.key"), []byte("nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	app := cliApp(dir)
	sum := sha256.Sum256(content)
	want := hex.EncodeToString(sum[:])

	status, body, header := cliGet(t, app, "/cli/docktrine-linux-amd64")
	if status != 200 || body != string(content) {
		t.Fatalf("got %d %q", status, body)
	}
	if got := header["X-Checksum-Sha256"]; len(got) != 1 || got[0] != want {
		t.Errorf("checksum header %v, want %s", got, want)
	}

	status, body, _ = cliGet(t, app, "/cli/checksums.txt")
	if status != 200 || body != want+"  docktrine-linux-amd64\n" {
		t.Errorf("checksums: %d %q", status, body)
	}

	// Built for this platform, but not here (e.g. from `go run`)
	status, body, _ = cliGet(t, app, "/cli/docktrine-darwin-arm64")
	if status != 404 || !strings.Contains(body, "build.sh cli") {
		t.Errorf("missing binary: %d %q", status, body)
	}

	// Windows builds are .exe, and download as docktrine.exe
	exe := []byte("MZ fake windows binary")
	if err := os.WriteFile(filepath.Join(dir, "docktrine-windows-arm64.exe"), exe, 0o755); err != nil {
		t.Fatal(err)
	}
	status, body, header = cliGet(t, app, "/cli/docktrine-windows-arm64.exe")
	if status != 200 || body != string(exe) {
		t.Fatalf("windows: got %d %q", status, body)
	}
	if got := header["Content-Disposition"]; len(got) != 1 || !strings.Contains(got[0], `"docktrine.exe"`) {
		t.Errorf("windows download name %v", got)
	}
	exeSum := sha256.Sum256(exe)
	status, body, _ = cliGet(t, app, "/cli/checksums.txt")
	if status != 200 || !strings.Contains(body, hex.EncodeToString(exeSum[:])+"  docktrine-windows-arm64.exe\n") {
		t.Errorf("checksums with windows: %d %q", status, body)
	}

	for _, path := range []string{
		"/cli/docktrine-windows-amd64",
		"/cli/docktrine-linux-amd64.exe",
		"/cli/..%2Fsecret.key",
		"/cli/..%2f..%2fetc%2fpasswd",
		"/cli/docktrine-linux-amd64.sig",
		"/cli/secret.key",
	} {
		status, body, _ := cliGet(t, app, path)
		if status != 404 || strings.Contains(body, "nope") {
			t.Errorf("%s: got %d %q", path, status, body)
		}
	}
}

func TestCLIMissingDir(t *testing.T) {
	app := cliApp(filepath.Join(t.TempDir(), "none"))
	if status, body, _ := cliGet(t, app, "/cli/checksums.txt"); status != 404 || !strings.Contains(body, "no CLI builds") {
		t.Errorf("got %d %q", status, body)
	}
}

func TestCLIInstallScript(t *testing.T) {
	app := cliApp(t.TempDir())

	t.Setenv("DOCKTRINE_URL", "https://docktrine.example.com/")
	_, body, _ := cliGet(t, app, "/cli.sh")
	if !strings.Contains(body, "\nDOCKTRINE_URL='https://docktrine.example.com'\n") {
		t.Errorf("DOCKTRINE_URL not filled in")
	}

	// Without DOCKTRINE_URL, the address the request came to
	t.Setenv("DOCKTRINE_URL", "")
	_, body, _ = cliGet(t, app, "/cli.sh", "Host", "10.0.0.2:3000")
	if !strings.Contains(body, "\nDOCKTRINE_URL='http://10.0.0.2:3000'\n") {
		t.Errorf("request address not filled in")
	}

	// Nothing that could break out of the quotes
	_, body, _ = cliGet(t, app, "/cli.sh", "X-Forwarded-Host", "evil';rm -rf ~;'")
	if !strings.Contains(body, "\nDOCKTRINE_URL=''\n") {
		t.Errorf("bad host was filled in")
	}
	if !strings.HasPrefix(body, "#!/bin/sh") {
		t.Errorf("not a script")
	}
}

func TestCLIInstallPowerShell(t *testing.T) {
	app := cliApp(t.TempDir())

	t.Setenv("DOCKTRINE_URL", "https://docktrine.example.com/")
	_, body, _ := cliGet(t, app, "/cli.ps1")
	if !strings.Contains(body, "\n\t$DocktrineUrl = 'https://docktrine.example.com'\n") {
		t.Errorf("$DocktrineUrl not filled in")
	}

	// Nothing that could break out of the quotes
	t.Setenv("DOCKTRINE_URL", "")
	_, body, _ = cliGet(t, app, "/cli.ps1", "X-Forwarded-Host", "evil';rm -rf ~;'")
	if !strings.Contains(body, "\n\t$DocktrineUrl = ''\n") {
		t.Errorf("bad host was filled in")
	}
	if got := psQuote("it's"); got != "'it''s'" {
		t.Errorf("psQuote: %s", got)
	}
}

func TestGetVersion(t *testing.T) {
	version.Version, version.Commit = "v0.4.0", "abc1234"
	t.Cleanup(func() { version.Version, version.Commit = "dev", "" })
	_, body, _ := cliGet(t, cliApp(t.TempDir()), "/api/version")
	var v map[string]string
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatal(err)
	}
	if v["version"] != "v0.4.0" || v["commit"] != "abc1234" || v["min_cli"] != version.MinCLI {
		t.Errorf("got %v", v)
	}
}
