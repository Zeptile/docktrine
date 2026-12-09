package database

import "testing"

func recordedVersion(t *testing.T, db *DB) string {
	t.Helper()
	var v string
	if err := db.QueryRow(`SELECT value FROM docktrine_meta WHERE key = ?`, metaHighestVersion).Scan(&v); err != nil {
		return ""
	}
	return v
}

func TestCheckVersion(t *testing.T) {
	db, _ := openTestDB(t)

	// Dev builds never record or block
	if w, err := db.CheckVersion("dev", false, false); err != nil || w != "" {
		t.Fatalf("dev: %q %v", w, err)
	}
	if v := recordedVersion(t, db); v != "" {
		t.Fatalf("dev build recorded %q", v)
	}

	// A fresh database records the first release to open it
	if _, err := db.CheckVersion("v0.2.0", true, false); err != nil {
		t.Fatal(err)
	}
	if v := recordedVersion(t, db); v != "v0.2.0" {
		t.Fatalf("recorded %q", v)
	}

	// The same version is fine; a newer one raises the record
	if _, err := db.CheckVersion("v0.2.0", true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CheckVersion("v0.10.0", true, false); err != nil {
		t.Fatal(err)
	}
	if v := recordedVersion(t, db); v != "v0.10.0" {
		t.Fatalf("recorded %q", v)
	}

	// An older release is refused, and leaves the record alone
	if _, err := db.CheckVersion("v0.9.0", true, false); err == nil {
		t.Fatal("older release was allowed")
	}
	if v := recordedVersion(t, db); v != "v0.10.0" {
		t.Fatalf("recorded %q", v)
	}

	// Dev builds still don't block, or record
	if _, err := db.CheckVersion("dev", false, false); err != nil {
		t.Fatal(err)
	}
	if v := recordedVersion(t, db); v != "v0.10.0" {
		t.Fatalf("recorded %q", v)
	}

	// The override starts it with a warning and never lowers the record
	w, err := db.CheckVersion("v0.9.0", true, true)
	if err != nil || w == "" {
		t.Fatalf("override: %q %v", w, err)
	}
	if v := recordedVersion(t, db); v != "v0.10.0" {
		t.Fatalf("recorded %q", v)
	}
}
