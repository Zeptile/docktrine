package storage_test

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/storage"
	"github.com/Zeptile/docktrine/internal/storage/storagetest"
)

func newDisk(t *testing.T) (*storage.Disk, string) {
	t.Helper()
	dir := t.TempDir()
	d, err := storage.NewDisk(dir)
	if err != nil {
		t.Fatal(err)
	}
	return d, dir
}

// DOCKTRINE_STORAGE_TEST_DIR runs it on another disk than the one of /tmp.
func TestDisk(t *testing.T) {
	storagetest.Run(t, func(t *testing.T) storage.Store {
		parent := os.Getenv("DOCKTRINE_STORAGE_TEST_DIR")
		if parent == "" {
			d, _ := newDisk(t)
			return d
		}
		dir, err := os.MkdirTemp(parent, "storage-test-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		d, err := storage.NewDisk(dir)
		if err != nil {
			t.Fatal(err)
		}
		return d
	})
}

// files is everything below dir, without the directories.
func files(t *testing.T, dir string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			rel, _ := filepath.Rel(dir, path)
			found = append(found, rel)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// A disk that isn't mounted must not look like an empty one, and nothing may
// be written where it would be.
func TestDiskGone(t *testing.T) {
	d, dir := newDisk(t)
	if err := d.Put(t.Context(), "a/b", 1, strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+"-away"); err != nil {
		t.Fatal(err)
	}
	_, statErr := d.Stat(t.Context(), "a/b")
	_, _, getErr := d.Get(t.Context(), "a/b", 0, storage.End)
	_, _, listErr := d.List(t.Context(), "", "")
	_, sweepErr := d.Sweep(t.Context(), time.Now())
	for what, err := range map[string]error{
		"Put":    d.Put(t.Context(), "a/c", 1, strings.NewReader("x")),
		"PutNew": d.PutNew(t.Context(), "a/c", 1, strings.NewReader("x")),
		"Stat":   statErr, "Get": getErr, "List": listErr, "Sweep": sweepErr,
		"Delete": d.Delete(t.Context(), "a/b"),
	} {
		if err == nil || errors.Is(err, storage.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v, want an error that isn't about the object", what, err)
		}
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the directory was made again: %v", err)
	}
	if _, err := storage.NewDisk(dir); err == nil {
		t.Error("NewDisk takes a directory that isn't there")
	}
	if err := os.Rename(dir+"-away", dir); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Stat(t.Context(), "a/b"); err != nil {
		t.Errorf("after it's back: %v", err)
	}
}

func TestDiskLeavesNothing(t *testing.T) {
	d, dir := newDisk(t)
	d.Put(t.Context(), "a/b/c", 5, strings.NewReader("x"))
	d.PutNew(t.Context(), "a/b/c", 5, strings.NewReader("x"))
	if left := files(t, dir); len(left) != 0 {
		t.Errorf("failed writes left %q", left)
	}
	for range 2 {
		d.PutNew(t.Context(), "a/b/c", 1, strings.NewReader("x"))
	}
	if left := files(t, dir); len(left) != 1 {
		t.Errorf("one object, and these files: %q", left)
	}
	info, err := os.Stat(filepath.Join(dir, "a/b/c"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("others can read it: %v, %v", info.Mode(), err)
	}
	if err := d.Delete(t.Context(), "a/b/c"); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("empty directories stay: %v", entries)
	}
}

// What Docktrine didn't write is left alone: what a killed write left, files
// of a person or the file system, and links out of the directory.
func TestDiskForeignFiles(t *testing.T) {
	d, dir := newDisk(t)
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret")
	old := time.Now().Add(-48 * time.Hour)
	write := func(path string) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte("x"), 0o644),
			os.Chtimes(path, old, old)); err != nil {
			t.Fatal(err)
		}
	}
	write(secret)
	write(filepath.Join(dir, "a/.put-OLD"))
	write(filepath.Join(dir, "b/.put-ALONE"))
	write(filepath.Join(dir, "a/.hidden"))
	write(filepath.Join(dir, "lost+found/#123"))
	if err := errors.Join(os.Symlink(secret, filepath.Join(dir, "a/link")),
		os.Symlink(outside, filepath.Join(dir, "out")),
		os.WriteFile(filepath.Join(dir, "a/.put-NEW"), []byte("x"), 0o600),
		d.Put(t.Context(), "a/good", 1, strings.NewReader("x"))); err != nil {
		t.Fatal(err)
	}

	objects, more, err := d.List(t.Context(), "", "")
	if err != nil || more || len(objects) != 1 || objects[0].Name != "a/good" {
		t.Errorf("List: %v, %v, %v", objects, more, err)
	}
	for _, name := range []string{"a/link", "out/secret"} {
		if _, _, err := d.Get(t.Context(), name, 0, storage.End); err == nil {
			t.Errorf("Get %s leads out of the directory", name)
		}
		d.Delete(t.Context(), name)
	}
	if err := d.Put(t.Context(), "out/new", 1, strings.NewReader("x")); err == nil {
		t.Error("Put out/new leads out of the directory")
	}
	if got := files(t, outside); len(got) != 1 {
		t.Errorf("outside there are %q", got)
	}

	if n, err := d.Sweep(t.Context(), time.Now().Add(-24*time.Hour)); n != 2 || err != nil {
		t.Errorf("Sweep: %d, %v, want the 2 old ones", n, err)
	}
	if got := strings.Join(files(t, dir), " "); got != "a/.hidden a/.put-NEW a/good a/link lost+found/#123 out" {
		t.Errorf("after the sweep: %s", got)
	}
}

// A file that gets shorter while it's read is an error, not a short object.
func TestDiskCutShort(t *testing.T) {
	d, dir := newDisk(t)
	if err := d.Put(t.Context(), "a", 100_000, bytes.NewReader(make([]byte, 100_000))); err != nil {
		t.Fatal(err)
	}
	r, _, err := d.Get(t.Context(), "a", 0, storage.End)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := os.Truncate(filepath.Join(dir, "a"), 50_000); err != nil {
		t.Fatal(err)
	}
	if b, err := io.ReadAll(r); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("%d bytes and %v", len(b), err)
	}
}

// On a disk a name is a file or a directory. The layout never needs both.
func TestDiskNameInTheWay(t *testing.T) {
	d, _ := newDisk(t)
	if err := d.Put(t.Context(), "a/b", 1, strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "a/b/c"} {
		if err := d.Put(t.Context(), name, 1, strings.NewReader("y")); err == nil {
			t.Errorf("Put %s worked", name)
		}
	}
	if o, err := d.Stat(t.Context(), "a/b"); err != nil || o.Size != 1 {
		t.Errorf("a/b: %v, %v", o, err)
	}
}

// TestDiskFull needs an empty file system of 8 MB, as docs/development.md
// shows.
func TestDiskFull(t *testing.T) {
	dir := os.Getenv("DOCKTRINE_STORAGE_FULL_TEST")
	if dir == "" {
		t.Skip("DOCKTRINE_STORAGE_FULL_TEST isn't set")
	}
	d, err := storage.NewDisk(dir)
	if err != nil {
		t.Fatal(err)
	}
	const size = 3 << 20
	old, other := bytes.Repeat([]byte("o"), size), bytes.Repeat([]byte("n"), size)
	for _, name := range []string{"a/1", "a/2"} {
		if err := d.Put(t.Context(), name, size, bytes.NewReader(old)); err != nil {
			t.Fatal(err)
		}
	}
	// A new one, and one in place of another, which must stay
	for _, name := range []string{"b/3", "a/1"} {
		err := d.Put(t.Context(), name, size, bytes.NewReader(other))
		if !errors.Is(err, syscall.ENOSPC) {
			t.Errorf("Put %s on a full disk: %v", name, err)
		}
	}
	if got := strings.Join(files(t, dir), " "); got != "a/1 a/2" {
		t.Errorf("there are %s", got)
	}
	r, _, err := d.Get(t.Context(), "a/1", 0, storage.End)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if b, err := io.ReadAll(r); err != nil || !bytes.Equal(b, old) {
		t.Errorf("a/1 has changed: %d bytes, %v", len(b), err)
	}
	// Deleting needs no room, and makes some
	if err := d.Delete(t.Context(), "a/2"); err != nil {
		t.Fatal(err)
	}
	if err := d.Put(t.Context(), "b/3", size, bytes.NewReader(other)); err != nil {
		t.Errorf("after deleting one: %v", err)
	}
}
