package storagekeys

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/secrets"
	"github.com/Zeptile/docktrine/internal/storage"
)

func TestKeys(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_PATH", dir)
	t.Setenv("DOCKTRINE_SECRET_KEY", "")
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	box, err := secrets.LoadBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	load := func() storage.Keys {
		t.Helper()
		keys, err := Load(db, box)
		if err != nil {
			t.Fatal(err)
		}
		return keys
	}
	add := func() storage.KeyID {
		t.Helper()
		id, err := Add(db, box)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	var none storage.KeyID

	if keys := load(); len(keys.All) != 0 || keys.Write != none {
		t.Errorf("at the start: %v", keys)
	}
	first := add()
	if keys := load(); len(keys.All) != 1 || keys.Write != none {
		t.Errorf("a key that waits is used: %v", keys)
	}
	for range 2 {
		if err := db.UseStorageKey(first.String()); err != nil {
			t.Fatal(err)
		}
	}
	secret := load().All[first].Secret
	if keys := load(); keys.Write != first || secret == [32]byte{} || keys.All[first].ID != first {
		t.Errorf("after using it: %v", keys)
	}

	// The next one: the first stays, for reading
	second := add()
	if keys := load(); keys.Write != first {
		t.Errorf("writes with %s before the change", keys.Write)
	}
	if err := db.UseStorageKey(second.String()); err != nil {
		t.Fatal(err)
	}
	if keys := load(); keys.Write != second || keys.All[first].Secret != secret || keys.All[second].Secret == secret {
		t.Errorf("after the change: %v", keys)
	}
	if err := db.UseStorageKey(first.String()); err == nil {
		t.Error("an old key is used again")
	}
	if err := db.UseStorageKey("00"); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("using one that isn't there: %v", err)
	}
	if keys := load(); keys.Write != second {
		t.Errorf("after refusing, it writes with %s", keys.Write)
	}

	// Only encrypted in the files of the database
	paths, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, path := range paths {
		if b, err := os.ReadFile(path); err == nil && bytes.Contains(b, secret[:]) {
			t.Errorf("the key is readable in %s", path)
		}
	}
	t.Setenv("DOCKTRINE_SECRET_KEY", "00000000000000000000000000000000000000000000000000000000000000ff")
	other, err := secrets.LoadBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Load(db, other); err == nil {
		t.Error("the keys open with another secret.key")
	}
}

// Backups can start before there is a recovery kit. A key that is to replace
// one in use still waits.
func TestFirstKey(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_PATH", dir)
	t.Setenv("DOCKTRINE_SECRET_KEY", "")
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	box, err := secrets.LoadBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan storage.KeyID)
	for range 4 {
		go func() {
			keys, err := LoadForWriting(db, box)
			if err != nil {
				t.Error(err)
			}
			got <- keys.Write
		}()
	}
	first := <-got
	for range 3 {
		if id := <-got; id != first || id == (storage.KeyID{}) {
			t.Errorf("%s and %s both came first", first, id)
		}
	}
	if _, err := Add(db, box); err != nil {
		t.Fatal(err)
	}
	keys, err := LoadForWriting(db, box)
	if err != nil || keys.Write != first || len(keys.All) != 2 {
		t.Errorf("the next one is used at once: %v, %v", keys.Write, err)
	}
}
