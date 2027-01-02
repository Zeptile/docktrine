package main

import (
	"bytes"
	"database/sql"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckTellsOldFromDamaged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	var list bytes.Buffer
	if err := run([]string{"write", "-db", path, "-list", "-", "-count", "50", "-rate", "0"}, nil, &list, io.Discard); err != nil {
		t.Fatal(err)
	}
	look := func() (string, error) {
		var out bytes.Buffer
		err := run([]string{"check", "-db", path, "-list", "-"}, strings.NewReader(list.String()), &out, io.Discard)
		return out.String(), err
	}
	change := func(statement string) {
		t.Helper()
		db, err := sql.Open("sqlite3", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}

	if out, err := look(); err != nil || !strings.Contains(out, "confirmed=50 lost=0 ") {
		t.Fatalf("a whole database: %q, %v", out, err)
	}
	change(`DELETE FROM rows WHERE id > 40; UPDATE last SET id = 40`)
	if out, err := look(); err != nil || !strings.Contains(out, "newest=40 confirmed=50 lost=10 ") {
		t.Fatalf("an older database: %q, %v", out, err)
	}
	var out bytes.Buffer
	if err := run([]string{"check", "-db", path, "-list", "-"}, strings.NewReader("41 1000\n42 3500\n"), &out, io.Discard); err != nil || !strings.Contains(out.String(), "lost=2 lost_s=2.5 ") {
		t.Fatalf("nothing of the list was kept: %q, %v", out.String(), err)
	}
	change(`UPDATE last SET id = 41`)
	if out, err := look(); err == nil {
		t.Fatalf("half a transaction went unnoticed: %q", out)
	}
	change(`UPDATE last SET id = 40; UPDATE rows SET body = x'00' WHERE id = 7`)
	if out, err := look(); err == nil || !strings.Contains(out, "changed=1") {
		t.Fatalf("a changed row: %q, %v", out, err)
	}
	change(`DELETE FROM rows WHERE id = 7`)
	if out, err := look(); err == nil || !strings.Contains(out, "gaps=1") {
		t.Fatalf("a gap: %q, %v", out, err)
	}
}
