package docker

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeSSH puts a script in ssh's place.
func fakeSSH(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func readAll(t *testing.T) (string, error) {
	t.Helper()
	dial, err := sshDialer("ssh://docktrine@node")
	if err != nil {
		t.Fatal(err)
	}
	conn, err := dial(context.Background(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	out, err := io.ReadAll(conn)
	return string(out), err
}

// ssh warns when the shared connection has no session left and opens one of
// its own: what was asked still worked.
func TestSSHWarningIsNotAnError(t *testing.T) {
	fakeSSH(t, "echo 'Session open refused by peer' >&2\necho answer\n")
	if out, err := readAll(t); err != nil || out != "answer\n" {
		t.Fatalf("got %q, %v", out, err)
	}
}

func TestSSHSaysWhyThereIsNoAnswer(t *testing.T) {
	fakeSSH(t, "echo 'Permission denied (publickey)' >&2\nexit 255\n")
	if _, err := readAll(t); err == nil || !strings.Contains(err.Error(), "Permission denied") {
		t.Fatalf("got %v", err)
	}
}
