package database

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Zeptile/docktrine/internal/manifest"
)

func defaultServerName(t *testing.T, db *DB) string {
	t.Helper()
	s, err := db.GetDefaultServer()
	if err != nil {
		t.Fatal(err)
	}
	if s == nil {
		return ""
	}
	return s.Name
}

func TestDefaultServerFollowsDeletes(t *testing.T) {
	db, _ := openTestDB(t)
	// The seeded "local" server is the default
	if got := defaultServerName(t, db); got != LocalServerName {
		t.Fatalf("default = %q, want local", got)
	}
	for _, name := range []string{"node1", "node2"} {
		if err := db.CreateServer(&Server{Name: name, Host: "ssh://docktrine@" + name}); err != nil {
			t.Fatal(err)
		}
	}
	if got := defaultServerName(t, db); got != LocalServerName {
		t.Fatalf("adding servers moved the default to %q", got)
	}

	// Deleting the default hands it to the oldest server left
	if err := db.DeleteServer(LocalServerName); err != nil {
		t.Fatal(err)
	}
	if got := defaultServerName(t, db); got != "node1" {
		t.Fatalf("default = %q, want node1", got)
	}
	// Deleting another leaves it alone
	if err := db.DeleteServer("node2"); err != nil {
		t.Fatal(err)
	}
	if got := defaultServerName(t, db); got != "node1" {
		t.Fatalf("default = %q, want node1", got)
	}

	// With no servers, the next one added becomes the default
	if err := db.DeleteServer("node1"); err != nil {
		t.Fatal(err)
	}
	if got := defaultServerName(t, db); got != "" {
		t.Fatalf("default = %q with no servers", got)
	}
	if err := db.CreateServer(&Server{Name: "node3", Host: "ssh://docktrine@node3"}); err != nil {
		t.Fatal(err)
	}
	if got := defaultServerName(t, db); got != "node3" {
		t.Fatalf("default = %q, want node3", got)
	}
}

func TestRemoveUnusableLocalServer(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "docker.sock")

	t.Run("socket missing", func(t *testing.T) {
		db, _ := openTestDB(t)
		if err := db.CreateServer(&Server{Name: "node1", Host: "ssh://docktrine@node1"}); err != nil {
			t.Fatal(err)
		}
		// Seeded with the real socket path; pretend it's this one
		if _, err := db.Exec(`UPDATE servers SET host = ? WHERE name = 'local'`, "unix://"+missing); err != nil {
			t.Fatal(err)
		}
		removed, err := db.RemoveUnusableLocalServer(missing, false)
		if err != nil || !removed {
			t.Fatalf("removed = %v, %v", removed, err)
		}
		if s, _ := db.GetServerByName(LocalServerName); s != nil {
			t.Fatal("local is still there")
		}
		if got := defaultServerName(t, db); got != "node1" {
			t.Fatalf("default = %q, want node1", got)
		}
	})

	t.Run("socket mounted", func(t *testing.T) {
		db, _ := openTestDB(t)
		present := filepath.Join(t.TempDir(), "docker.sock")
		if err := os.WriteFile(present, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE servers SET host = ? WHERE name = 'local'`, "unix://"+present); err != nil {
			t.Fatal(err)
		}
		if removed, err := db.RemoveUnusableLocalServer(present, false); err != nil || removed {
			t.Fatalf("removed = %v, %v", removed, err)
		}
	})

	t.Run("socket mounted, not wanted", func(t *testing.T) {
		db, _ := openTestDB(t)
		present := filepath.Join(t.TempDir(), "docker.sock")
		if err := os.WriteFile(present, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE servers SET host = ? WHERE name = 'local'`, "unix://"+present); err != nil {
			t.Fatal(err)
		}
		if removed, err := db.RemoveUnusableLocalServer(present, true); err != nil || !removed {
			t.Fatalf("removed = %v, %v", removed, err)
		}
	})

	t.Run("address changed", func(t *testing.T) {
		db, _ := openTestDB(t)
		if _, err := db.Exec(`UPDATE servers SET host = 'ssh://deploy@box' WHERE name = 'local'`); err != nil {
			t.Fatal(err)
		}
		if removed, err := db.RemoveUnusableLocalServer(missing, false); err != nil || removed {
			t.Fatalf("removed = %v, %v", removed, err)
		}
	})

	t.Run("in use", func(t *testing.T) {
		db, _ := openTestDB(t)
		if _, err := db.Exec(`UPDATE servers SET host = ? WHERE name = 'local'`, "unix://"+missing); err != nil {
			t.Fatal(err)
		}
		if _, err := db.UpsertEnvironment(&manifest.Spec{App: "shop", Environment: "prod", Node: "local"}); err != nil {
			t.Fatal(err)
		}
		if removed, err := db.RemoveUnusableLocalServer(missing, false); err != nil || removed {
			t.Fatalf("removed = %v, %v", removed, err)
		}
	})
}

func TestServerIsolation(t *testing.T) {
	db, _ := openTestDB(t)
	if err := db.CreateServer(&Server{Name: "node1", Host: "ssh://docktrine@node1"}); err != nil {
		t.Fatal(err)
	}
	isolated := func(name string) bool {
		t.Helper()
		s, err := db.GetServerByName(name)
		if err != nil {
			t.Fatal(err)
		}
		return s.Isolated
	}
	// New nodes start with it on
	if !isolated("node1") {
		t.Fatal("a new node isn't isolated")
	}
	if err := db.SetServerIsolated("node1", false); err != nil {
		t.Fatal(err)
	}
	if isolated("node1") {
		t.Fatal("still isolated")
	}
	// A node an upgrade finds has it off
	if _, err := db.Exec(`INSERT INTO servers (name, host) VALUES ('old', 'ssh://docktrine@old')`); err != nil {
		t.Fatal(err)
	}
	if isolated("old") {
		t.Fatal("an existing node became isolated")
	}
	if err := db.SetServerIsolated("nope", true); err == nil {
		t.Fatal("no error for an unknown node")
	}
}
