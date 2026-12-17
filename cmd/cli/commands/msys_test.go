package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setMsysRoot(t *testing.T, root string) {
	saved := msysRoot
	msysRoot = func() string { return root }
	t.Cleanup(func() { msysRoot = saved })
}

func TestUndoMsys(t *testing.T) {
	const git = "C:/Program Files/Git"
	for _, c := range []struct {
		arrived, original string
		ok                bool
	}{
		{"", "", true},
		{"tcp", "tcp", true},
		{git + "/healthz", "/healthz", true},
		{git + "/", "/", true},
		{git + "/abc+d/e==", "/abc+d/e==", true},
		{"postgres://u:p@db:5432/app", "postgres://u:p@db:5432/app", true},
		{"10.0.0.0/8", "10.0.0.0/8", true},
		// Changed, with no telling from what
		{git + "/usr/bin/sh", "/usr/bin/sh", false},
		{"C:/data", "C:/data", false},
		{`C:\Program Files\Git\a;C:\Program Files\Git\b`, `C:\Program Files\Git\a;C:\Program Files\Git\b`, false},
		{`fd00;C:\Program Files\Git\8`, `fd00;C:\Program Files\Git\8`, false},
	} {
		setMsysRoot(t, git)
		if got, ok := undoMsys(c.arrived); got != c.original || ok != c.ok {
			t.Errorf("%q: got %q, %v", c.arrived, got, ok)
		}
		// Anywhere else it's what was typed
		setMsysRoot(t, "")
		if got, ok := undoMsys(c.arrived); got != c.arrived || !ok {
			t.Errorf("outside Git Bash, %q: got %q, %v", c.arrived, got, ok)
		}
	}

	setMsysRoot(t, git)
	if _, err := msysSecret("TOKEN", "C:/hunter2"); err == nil || strings.Contains(err.Error(), "hunter2") || !strings.Contains(err.Error(), "MSYS_NO_PATHCONV=1") {
		t.Errorf("secret: %v", err)
	}
	if p, err := msysURLPath("--path", git+"/usr/bin/x"); p != "/usr/bin/x" || err != nil {
		t.Errorf("path: %q %v", p, err)
	}
}

func TestReplaceBinaryWhileOldOneRuns(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "docktrine.exe")
	os.WriteFile(exe, []byte("two"), 0o755)
	os.WriteFile(exe+".new", []byte("three"), 0o755)
	// A directory that isn't empty can't be removed, like a running .exe
	os.MkdirAll(filepath.Join(exe+".old", "busy"), 0o755)
	if err := replaceBinary(exe+".new", exe, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(exe); string(got) != "three" {
		t.Errorf("got %q", got)
	}
}
