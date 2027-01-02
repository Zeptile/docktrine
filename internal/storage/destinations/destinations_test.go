package destinations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/secrets"
	"github.com/Zeptile/docktrine/internal/storage"
	"github.com/Zeptile/docktrine/internal/storage/storagetest"
)

func setUp(t *testing.T) (*database.DB, *secrets.Box, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CONFIG_PATH", dir)
	t.Setenv("DOCKTRINE_SECRET_KEY", "")
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	box, err := secrets.LoadBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	return db, box, dir
}

func TestS3(t *testing.T) {
	db, box, dir := setUp(t)
	// It says yes to writing only if it isn't there, and overwrites
	f := storagetest.NewSecureS3(t, storage.PutNew)
	place := f.Place(" /backups/ ")
	place.Endpoint += "/"
	if _, err := AddS3(t.Context(), db, box, "offsite", place, f.Keys, "me"); err != nil {
		t.Fatal(err)
	}
	d, err := db.GetStorageDestination("offsite")
	if err != nil || d.State != database.DestinationOK || d.CheckedAt == nil || d.CreatedBy != "me" || len(d.UID) != 32 {
		t.Fatalf("%+v, %v", d, err)
	}
	if got := string(d.Provides); got != `{"ranges":true,"large":true,"links":true,"put_new":false,"versions":false,"lock":false}` {
		t.Errorf("it can do %s", got)
	}
	if len(f.Names()) != 0 {
		t.Errorf("trying it left %q", f.Names())
	}

	s, err := Open(box, d)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(t.Context(), "a", 5, strings.NewReader("hello")); err != nil {
		t.Fatal(err)
	}
	r, _, err := s.Get(t.Context(), "a", 1, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if b, err := io.ReadAll(r); string(b) != "el" || err != nil {
		t.Errorf("read %q, %v", b, err)
	}
	if got := strings.Join(f.Names(), " "); got != "backups/a" {
		t.Errorf("the bucket has %s", got)
	}

	// The keys are nowhere to be read: not in the files, not in an answer
	shown, _ := json.Marshal(d)
	files := shown
	for _, name := range []string{"docktrine.db", "docktrine.db-wal", "docktrine.db-journal"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		files = append(files, b...)
	}
	for _, key := range []string{f.Keys.AccessKey, f.Keys.SecretKey} {
		if bytes.Contains(files, []byte(key)) {
			t.Errorf("%s is readable", key)
		}
	}
	t.Setenv("DOCKTRINE_SECRET_KEY", strings.Repeat("ab", 32))
	other, err := secrets.LoadBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := Open(other, d); err == nil || s != nil {
		t.Errorf("opened with another secret key: %v", err)
	}
}

func TestAddS3Refuses(t *testing.T) {
	db, box, _ := setUp(t)
	f := storagetest.NewSecureS3(t)
	add := func(name string, change func(*storage.S3Place, *storage.S3Keys)) error {
		place, keys := f.Place(""), f.Keys
		change(&place, &keys)
		_, err := AddS3(t.Context(), db, box, name, place, keys, "me")
		return err
	}
	none := func(*storage.S3Place, *storage.S3Keys) {}
	var wg sync.WaitGroup
	for what, c := range map[string]struct {
		name    string
		change  func(*storage.S3Place, *storage.S3Keys)
		invalid bool
		says    string
	}{
		"a bad name":      {"Off site", none, true, "lowercase"},
		"no HTTPS":        {"a", func(p *storage.S3Place, _ *storage.S3Keys) { p.Endpoint = "http://127.0.0.1" }, true, "HTTPS"},
		"no bucket":       {"a", func(p *storage.S3Place, _ *storage.S3Keys) { p.Bucket = "" }, true, "bucket"},
		"no certificate":  {"a", func(p *storage.S3Place, _ *storage.S3Keys) { p.CACert = "" }, false, "isn't trusted"},
		"a bad one":       {"a", func(p *storage.S3Place, _ *storage.S3Keys) { p.CACert = "x" }, true, "PEM"},
		"another bucket":  {"a", func(p *storage.S3Place, _ *storage.S3Keys) { p.Bucket = "other" }, false, "has no bucket other"},
		"a wrong secret":  {"a", func(_ *storage.S3Place, k *storage.S3Keys) { k.SecretKey = "wrong" }, false, "secret key is wrong"},
		"a wrong access":  {"a", func(_ *storage.S3Place, k *storage.S3Keys) { k.AccessKey = "wrong" }, false, "doesn't know the access key"},
		"nobody is there": {"a", func(p *storage.S3Place, _ *storage.S3Keys) { p.Endpoint = "https://127.0.0.1:1" }, false, "refuses the connection"},
	} {
		wg.Go(func() {
			err := add(c.name, c.change)
			var bad *InvalidError
			if err == nil || errors.As(err, &bad) != c.invalid || !strings.Contains(err.Error(), c.says) {
				t.Errorf("%s: %v, want %q", what, err, c.says)
			}
		})
	}
	wg.Wait()
	if all, err := db.ListStorageDestinations(); err != nil || len(all) != 0 {
		t.Fatalf("saved all the same: %v, %v", all, err)
	}

	if err := add("offsite", none); err != nil {
		t.Fatal(err)
	}
	if err := add("offsite", func(p *storage.S3Place, _ *storage.S3Keys) { p.Prefix = "other" }); !errors.Is(err, database.ErrDestinationExists) {
		t.Errorf("the same name: %v", err)
	}
	if err := add("second", func(p *storage.S3Place, _ *storage.S3Keys) { p.Prefix = "docktrine" }); err == nil || !strings.Contains(err.Error(), "offsite is that folder") {
		t.Errorf("the same folder: %v", err)
	}
	if err := add("second", func(p *storage.S3Place, _ *storage.S3Keys) { p.Prefix = "other" }); err != nil {
		t.Errorf("another folder: %v", err)
	}
}

func TestCheck(t *testing.T) {
	db, box, _ := setUp(t)
	f := storagetest.NewSecureS3(t)
	d, err := AddS3(t.Context(), db, box, "offsite", f.Place(""), f.Keys, "me")
	if err != nil {
		t.Fatal(err)
	}
	saved := func() *database.StorageDestination {
		t.Helper()
		d, err := db.GetStorageDestination("offsite")
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	before := saved()

	f.Before(func(w http.ResponseWriter, r *http.Request) bool {
		storagetest.Fail(w, 403, "AccessDenied")
		return true
	})
	if err := Check(t.Context(), db, box, d); err == nil {
		t.Error("the check is fine with a server that refuses")
	}
	if got := saved(); got.State != database.DestinationFailing || !strings.Contains(got.Message, "AccessDenied") ||
		string(got.Provides) != string(before.Provides) || !got.CheckedAt.After(*before.CheckedAt) {
		t.Errorf("recorded %+v", got)
	}
	f.Before(nil)

	// Called off says nothing about it
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Check(ctx, db, box, saved()); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	if got := saved(); got.State != database.DestinationFailing {
		t.Errorf("recorded %+v", got)
	}

	// Its keys were changed while it was checked
	old := saved()
	if _, err := db.Exec(`UPDATE storage_destinations SET credentials = ?`, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if err := Check(t.Context(), db, box, old); err != nil {
		t.Error(err)
	}
	if got := saved(); got.State != database.DestinationFailing {
		t.Errorf("the check of the old keys was recorded: %+v", got)
	}
	if _, err := db.Exec(`UPDATE storage_destinations SET credentials = ?`, old.Credentials); err != nil {
		t.Fatal(err)
	}
	if err := Check(t.Context(), db, box, old); err != nil {
		t.Error(err)
	}
	if got := saved(); got.State != database.DestinationOK || got.Message != "" {
		t.Errorf("recorded %+v", got)
	}
}

func TestChangeS3(t *testing.T) {
	db, box, _ := setUp(t)
	f, other := storagetest.NewSecureS3(t), storagetest.NewSecureS3(t)
	d, err := AddS3(t.Context(), db, box, "offsite", f.Place("one"), f.Keys, "me")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(box, d)
	if err != nil {
		t.Fatal(err)
	}
	const kept = "x/backups/y/list"
	if err := s.Put(t.Context(), kept, 5, strings.NewReader("hello")); err != nil {
		t.Fatal(err)
	}
	p := func(s string) *string { return &s }
	same := func(what string, err error, want string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", what, err, want)
		}
		now, err := db.GetStorageDestination("offsite")
		if err != nil || !bytes.Equal(now.Credentials, d.Credentials) || string(now.Settings) != string(d.Settings) {
			t.Errorf("%s: it was saved", what)
		}
	}
	try := func(to S3Change) error {
		_, err := ChangeS3(t.Context(), db, box, d, to, kept)
		return err
	}
	there := other.Place("one")
	same("another server with the old keys", try(S3Change{Endpoint: &there.Endpoint, CACert: &there.CACert}), "needs its access key and secret key")
	same("half a key", try(S3Change{AccessKey: p("a")}), "changed together")
	same("a wrong key", try(S3Change{AccessKey: &f.Keys.AccessKey, SecretKey: p("wrong")}), "")
	same("a folder without what was kept", try(S3Change{Prefix: p("two")}), "what offsite has isn't there")
	same("another server without it", try(S3Change{Endpoint: &there.Endpoint, CACert: &there.CACert, AccessKey: &other.Keys.AccessKey, SecretKey: &other.Keys.SecretKey}), "isn't there")
	if _, err := ChangeS3(t.Context(), db, box, &database.StorageDestination{Name: "disk", Kind: database.DestinationNode}, S3Change{}, ""); err == nil {
		t.Error("a node's disk was changed")
	}

	changed, err := ChangeS3(t.Context(), db, box, d, S3Change{AccessKey: &f.Keys.AccessKey, SecretKey: &f.Keys.SecretKey}, kept)
	if err != nil {
		t.Fatal(err)
	}
	// Someone who read it before that is told
	if _, err := ChangeS3(t.Context(), db, box, d, S3Change{}, kept); !errors.Is(err, database.ErrDestinationChanged) {
		t.Errorf("changed twice: %v", err)
	}
	if bytes.Equal(changed.Credentials, d.Credentials) {
		t.Error("the keys weren't saved")
	}
	d = changed
	if _, err := ChangeS3(t.Context(), db, box, d, S3Change{Prefix: p("two")}, ""); err != nil {
		t.Errorf("an empty one to another folder: %v", err)
	}
	if err := CheckName(OwnNode); err == nil {
		t.Error("a destination can be called own-node")
	}
}
