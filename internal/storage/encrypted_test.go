package storage_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/Zeptile/docktrine/internal/storage"
	"github.com/Zeptile/docktrine/internal/storage/storagetest"
)

const (
	install = "0123456789abcdef0123456789abcdef"
	piece   = 64 << 10
	sealed  = piece + 16
)

func newKeys() storage.Keys {
	k := storage.NewKey()
	return storage.Keys{All: map[storage.KeyID]storage.Key{k.ID: k}, Write: k.ID}
}

func encrypted(t *testing.T, s storage.Store, keys storage.Keys) *storage.Encrypted {
	t.Helper()
	e, err := storage.NewEncrypted(s, install, keys)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func random(seed uint64, size int) []byte {
	b := make([]byte, size)
	rand.NewChaCha8([32]byte{byte(seed)}).Read(b)
	return b
}

func read(t *testing.T, r io.ReadCloser, err error) ([]byte, error) {
	t.Helper()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}

func getPart(t *testing.T, s storage.Store, name string, from, to int64) ([]byte, error) {
	t.Helper()
	r, _, err := s.Get(t.Context(), name, from, to)
	return read(t, r, err)
}

func TestEncrypted(t *testing.T) {
	storagetest.Run(t, func(t *testing.T) storage.Store {
		d, _ := newDisk(t)
		return storage.EncryptAll(d, newKeys())
	})
}

// The vector of the design.
func TestEncryptedFormat(t *testing.T) {
	var key storage.Key
	for i := range key.Secret {
		key.Secret[i] = byte(i)
	}
	for i := range key.ID {
		key.ID[i] = byte(i + 1)
	}
	data := []byte(strings.Repeat("docktrine", 10000)[:65539])
	k, err := key.WithSalt([32]byte(bytes.Repeat([]byte{0xa0}, 32)), "backups/0000/1")
	if err != nil {
		t.Fatal(err)
	}
	// As a node gets it
	asJSON, err := json.Marshal(k)
	if err != nil {
		t.Fatal(err)
	}
	var onNode storage.ObjectKey
	if err := json.Unmarshal(asJSON, &onNode); err != nil {
		t.Fatal(err)
	}
	sealer, err := onNode.Seal(iotest.HalfReader(bytes.NewReader(data)))
	if err != nil {
		t.Fatal(err)
	}
	object, err := io.ReadAll(sealer)
	if err != nil {
		t.Fatal(err)
	}
	const sum = "82d5ef00063a6472f18f7166fac77f7eb42a8c8bb6035f6329d5dbcbcf2962c0"
	if got := sha256.Sum256(object); hex.EncodeToString(got[:]) != sum {
		t.Errorf("SHA-256 %x", got)
	}
	if end := hex.EncodeToString(object[len(object)-19:]); end != "9abec7232e674d247d72066bfb27eecffb2336" {
		t.Errorf("it ends with %s", end)
	}
	if got, want := sealer.Stored("x"), (storage.Stored{Name: "x", Size: 65619, SHA256: sum}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}

	d, dir := newDisk(t)
	e := encrypted(t, d, storage.Keys{All: map[storage.KeyID]storage.Key{key.ID: key}})
	writeFile(t, filepath.Join(dir, install, "backups/0000/1"), object)
	if got, err := getPart(t, e, install+"/backups/0000/1", 0, storage.End); err != nil || !bytes.Equal(got, data) {
		t.Errorf("reading it: %d bytes, %v", len(got), err)
	}
}

func writeFile(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestEncryptedSizes(t *testing.T) {
	good := map[int64]bool{}
	for _, size := range []int64{0, 1, piece - 1, piece, piece + 1, 2 * piece, 2*piece + 1, 1 << 50} {
		whole := storage.SealedSize(size)
		good[whole] = true
		if got, err := storage.DataSize(whole); err != nil || got != size {
			t.Errorf("%d bytes are %d encrypted, and %d again, %v", size, whole, got, err)
		}
	}
	// Too short for a header and a tag, or the last piece is empty or has
	// only a part of its tag
	for _, size := range []int64{-1, 0, 1, 47, 48, 63, 48 + sealed + 1, 48 + sealed + 16, 48 + 2*sealed + 15} {
		if got, err := storage.DataSize(size); !errors.Is(err, storage.ErrDamaged) || good[size] {
			t.Errorf("an object of %d bytes has %d, %v", size, got, err)
		}
	}
}

// Whatever is done to an object, a reader gets what was written, or an error
// after the start of it.
func TestEncryptedDamage(t *testing.T) {
	d, dir := newDisk(t)
	e := encrypted(t, d, newKeys())
	refusedAs := func(err error) bool {
		// The header's key ID was changed
		return errors.Is(err, storage.ErrDamaged) || errors.Is(err, storage.ErrNoKey)
	}
	for _, size := range []int{0, 100, piece, piece + 1, 3*piece + 500} {
		name := fmt.Sprintf("%s/a/%d", install, size)
		path := filepath.Join(dir, name)
		data := random(1, size)
		kept, err := e.PutStored(t.Context(), name, int64(size), bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		object, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		damaged := map[string][]byte{"emptied": {}, "a byte more": append(slices.Clone(object), 0)}
		flip := func(at int) {
			b := slices.Clone(object)
			b[at] ^= 1 << (at % 8)
			damaged[fmt.Sprintf("byte %d changed", at)] = b
		}
		for at := range min(len(object), 300) {
			flip(at)
		}
		for at := 300; at < len(object); at += 4099 {
			flip(at)
		}
		for at := max(0, len(object)-20); at < len(object); at++ {
			flip(at)
		}
		for _, n := range []int{1, 47, 48, 63, 64, 65, 48 + sealed, 48 + 2*sealed, 48 + 2*sealed + 100, len(object) - 16, len(object) - 1} {
			if n < len(object) {
				damaged[fmt.Sprintf("cut to %d", n)] = object[:n]
			}
		}
		if size > 2*piece {
			a, b := object[48:48+sealed], object[48+sealed:48+2*sealed]
			damaged["two pieces swapped"] = slices.Concat(object[:48], b, a, object[48+2*sealed:])
			damaged["a piece is missing"] = slices.Concat(object[:48], b, object[48+2*sealed:])
			damaged["a piece twice"] = slices.Concat(object[:48], a, a, object[48+2*sealed:])
		}

		for what, b := range damaged {
			writeFile(t, path, b)
			what = fmt.Sprintf("%d bytes, %s", size, what)
			got, err := getPart(t, e, name, 0, storage.End)
			if !refusedAs(err) || !bytes.HasPrefix(data, got) || size > 0 && len(got) == size {
				t.Errorf("%s: gives %d bytes, %v", what, len(got), err)
			}
			if err := storage.Check(t.Context(), d, kept); !errors.Is(err, storage.ErrDamaged) {
				t.Errorf("%s: Check says %v", what, err)
			}
			r, _, err := e.GetStored(t.Context(), kept, 0, storage.End)
			if got, err := read(t, r, err); !refusedAs(err) || !bytes.HasPrefix(data, got) {
				t.Errorf("%s: GetStored gives %d bytes, %v", what, len(got), err)
			}
			// A part may be whole while another isn't, but no part is wrong,
			// and none is said to be missing because the object was cut
			for _, p := range [][2]int{{0, 1}, {10, 50}, {piece - 1, piece + 1}, {piece, 2 * piece}, {2*piece + 5, 2*piece + 9}, {size - 1, size}, {size, size + 1}} {
				if p[0] < 0 {
					continue
				}
				got, err := getPart(t, e, name, int64(p[0]), int64(p[1]))
				switch {
				case refusedAs(err):
				case strings.Contains(what, "cut") || strings.Contains(what, "missing"):
					t.Errorf("%s: %d to %d gives %d bytes, %v", what, p[0], p[1], len(got), err)
				case p[0] >= size && errors.Is(err, storage.ErrRange):
				case err != nil || !bytes.Equal(got, data[p[0]:min(size, p[1])]):
					t.Errorf("%s: %d to %d gives %d bytes, %v", what, p[0], p[1], len(got), err)
				}
			}
		}

		writeFile(t, path, object)
		if err := storage.Check(t.Context(), d, kept); err != nil {
			t.Errorf("Check of the right one: %v", err)
		}
		r, o, err := e.GetStored(t.Context(), kept, 0, storage.End)
		if got, err := read(t, r, err); err != nil || !bytes.Equal(got, data) || o.Size != int64(size) {
			t.Errorf("GetStored of the right one: %d bytes, %v", len(got), err)
		}
	}
}

func TestEncryptedSwapped(t *testing.T) {
	d, dir := newDisk(t)
	keys := newKeys()
	e := encrypted(t, d, keys)
	one, two := install+"/a/1", install+"/a/2"
	put := func(name string, seed uint64) storage.Stored {
		s, err := e.PutStored(t.Context(), name, 1000, bytes.NewReader(random(seed, 1000)))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	old := put(one, 1)
	oldFile, err := os.ReadFile(filepath.Join(dir, one))
	if err != nil {
		t.Fatal(err)
	}
	put(two, 2)

	// Another object in its place
	if err := os.Rename(filepath.Join(dir, two), filepath.Join(dir, one)); err != nil {
		t.Fatal(err)
	}
	if _, err := getPart(t, e, one, 0, storage.End); !errors.Is(err, storage.ErrDamaged) {
		t.Errorf("another object: %v", err)
	}

	// An older one of its own: only what was kept tells
	kept := put(one, 3)
	writeFile(t, filepath.Join(dir, one), oldFile)
	r, _, err := e.GetStored(t.Context(), kept, 0, storage.End)
	if got, err := read(t, r, err); !errors.Is(err, storage.ErrDamaged) || len(got) != 0 {
		t.Errorf("an older one: %d bytes, %v", len(got), err)
	}
	if err := storage.Check(t.Context(), d, kept); !errors.Is(err, storage.ErrDamaged) {
		t.Errorf("Check of an older one: %v", err)
	}
	if err := storage.Check(t.Context(), d, old); err != nil {
		t.Errorf("Check with what was kept of it: %v", err)
	}
	if err := storage.Check(t.Context(), d, storage.Stored{Name: two}); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("Check of one that is gone: %v", err)
	}

	// In another store, under the same name, it opens as it is
	d2, dir2 := newDisk(t)
	writeFile(t, filepath.Join(dir2, one), oldFile)
	e2 := encrypted(t, d2, keys)
	if got, err := getPart(t, e2, one, 0, storage.End); err != nil || !bytes.Equal(got, random(1, 1000)) {
		t.Errorf("copied to another store: %d bytes, %v", len(got), err)
	}
}

// A store that says what was asked of it, and can do something before.
type watched struct {
	storage.Store
	gets   []string
	before func(get int)
}

func (w *watched) Get(ctx context.Context, name string, from, to int64) (io.ReadCloser, storage.Object, error) {
	w.gets = append(w.gets, fmt.Sprintf("%d-%d", from, to))
	if w.before != nil {
		w.before(len(w.gets))
	}
	return w.Store.Get(ctx, name, from, to)
}

func TestEncryptedReadsOnlyPieces(t *testing.T) {
	d, _ := newDisk(t)
	w := &watched{Store: d}
	e := encrypted(t, w, newKeys())
	name := install + "/a"
	data := random(1, 10*piece+5)
	kept, err := e.PutStored(t.Context(), name, int64(len(data)), bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	at := func(n int) int { return 48 + n*sealed }
	end := fmt.Sprintf("%d-%d", at(10), len(data)+48+11*16)
	for _, c := range []struct {
		from, to int64
		kept     bool
		want     []string
	}{
		{0, storage.End, false, []string{"0--1"}},
		{5, 10, false, []string{fmt.Sprintf("0-%d", at(1)), end}},
		{5, 10, true, []string{fmt.Sprintf("0-%d", at(1))}},
		{3*piece - 1, 3*piece + 1, false, []string{"0-48", end, fmt.Sprintf("%d-%d", at(2), at(4))}},
		{3 * piece, 4 * piece, true, []string{"0-48", fmt.Sprintf("%d-%d", at(3), at(4))}},
		{10 * piece, storage.End, false, []string{"0-48", end}},
	} {
		w.gets = nil
		var r io.ReadCloser
		var err error
		if c.kept {
			r, _, err = e.GetStored(t.Context(), kept, c.from, c.to)
		} else {
			r, _, err = e.Get(t.Context(), name, c.from, c.to)
		}
		got, err := read(t, r, err)
		to := c.to
		if to == storage.End {
			to = int64(len(data))
		}
		if err != nil || !bytes.Equal(got, data[c.from:to]) {
			t.Errorf("%d to %d: %d bytes, %v", c.from, c.to, len(got), err)
		}
		if !slices.Equal(w.gets, c.want) {
			t.Errorf("%d to %d asks for %v, want %v", c.from, c.to, w.gets, c.want)
		}
	}
}

// Litestream may send a file again while a part of it is read.
func TestEncryptedWrittenAgainMeanwhile(t *testing.T) {
	for when := 1; when <= 3; when++ {
		for _, size := range []int{5 * piece, 7*piece + 9, 3 * piece} {
			d, _ := newDisk(t)
			w := &watched{Store: d}
			e := encrypted(t, w, newKeys())
			name := install + "/a"
			write := func(b []byte) {
				if err := e.Put(t.Context(), name, int64(len(b)), bytes.NewReader(b)); err != nil {
					t.Fatal(err)
				}
			}
			before, after := random(1, 5*piece), random(2, size)
			write(before)
			w.before = func(get int) {
				if get == when {
					write(after)
				}
			}
			got, err := getPart(t, e, name, 2*piece+1, 2*piece+100)
			if err != nil || !bytes.Equal(got, after[2*piece+1:2*piece+100]) {
				t.Errorf("before request %d, with %d bytes: %d bytes, %v", when, size, len(got), err)
			}
		}
	}
}

// Half the data must never pass for all of it.
func TestSealBrokenOff(t *testing.T) {
	key := storage.NewKey()
	for _, broken := range []error{io.ErrUnexpectedEOF, errors.New("gone"), context.Canceled} {
		for _, sent := range []int{0, 10, piece, piece + 1, 3 * piece} {
			k, err := key.ForObject("a")
			if err != nil {
				t.Fatal(err)
			}
			s, err := k.Seal(io.MultiReader(bytes.NewReader(random(1, sent)), iotest.ErrReader(broken)))
			if err != nil {
				t.Fatal(err)
			}
			object, err := io.ReadAll(s)
			if !errors.Is(err, broken) {
				t.Errorf("broken off after %d with %v: %v", sent, broken, err)
			}
			d, dir := newDisk(t)
			writeFile(t, filepath.Join(dir, install, "a"), object)
			e := encrypted(t, d, storage.Keys{All: map[storage.KeyID]storage.Key{key.ID: key}})
			if _, err := getPart(t, e, install+"/a", 0, storage.End); !errors.Is(err, storage.ErrDamaged) {
				t.Errorf("what was written of %d opens: %v", sent, err)
			}
		}
	}
	if _, err := (storage.ObjectKey{}).Seal(strings.NewReader("x")); err == nil {
		t.Error("encrypts without a key")
	}
}

// A store that takes the data, and then says something else than it should.
type careless struct {
	storage.Store
	take int64
	err  error
}

func (c careless) Put(_ context.Context, _ string, _ int64, data io.Reader) error {
	io.CopyN(io.Discard, data, c.take)
	return c.err
}

func TestEncryptedCarelessStore(t *testing.T) {
	gone := errors.New("gone")
	for _, c := range []struct {
		what string
		s    careless
		data io.Reader
		want error
	}{
		{"it hides why the data ended", careless{take: 1 << 20, err: errors.New("bad request")}, iotest.ErrReader(gone), gone},
		{"it ignores that the data ended", careless{take: 1 << 20}, iotest.ErrReader(gone), gone},
		{"it ignores that there is more", careless{take: 1 << 20}, strings.NewReader("12345678901"), storage.ErrSize},
		{"it takes only some", careless{take: 60}, strings.NewReader("1234567890"), nil},
	} {
		if err := encrypted(t, c.s, newKeys()).Put(t.Context(), install+"/a", 10, c.data); err == nil || c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s: %v", c.what, err)
		}
	}
	// One that stops reading at the size it was given, as an HTTP client does
	if err := encrypted(t, careless{take: 48 + 10 + 16}, newKeys()).Put(t.Context(), install+"/a", 10, strings.NewReader("1234567890")); err != nil {
		t.Error(err)
	}
}

func TestEncryptedKeys(t *testing.T) {
	d, dir := newDisk(t)
	first, second := storage.NewKey(), storage.NewKey()
	all := map[storage.KeyID]storage.Key{first.ID: first}
	name := install + "/a"
	data := []byte(strings.Repeat("plain words ", 100))
	put := func(e *storage.Encrypted, name string) error {
		return e.Put(t.Context(), name, int64(len(data)), bytes.NewReader(data))
	}
	if err := put(encrypted(t, d, storage.Keys{All: all, Write: first.ID}), name); err != nil {
		t.Fatal(err)
	}
	file, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(file, []byte("plain")) {
		t.Error("the data is in the file")
	}

	// After a change of the key, both open
	both := encrypted(t, d, storage.Keys{All: map[storage.KeyID]storage.Key{first.ID: first, second.ID: second}, Write: second.ID})
	if err := put(both, install+"/b"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{name, install + "/b"} {
		if got, err := getPart(t, both, name, 0, storage.End); err != nil || !bytes.Equal(got, data) {
			t.Errorf("%s: %d bytes, %v", name, len(got), err)
		}
	}
	old := encrypted(t, d, storage.Keys{All: all})
	if _, err := getPart(t, old, install+"/b", 0, storage.End); !errors.Is(err, storage.ErrNoKey) || !strings.Contains(err.Error(), second.ID.String()) {
		t.Errorf("without its key: %v", err)
	}
	if err := put(old, install+"/c"); !errors.Is(err, storage.ErrNoKey) {
		t.Errorf("writing without a key for it: %v", err)
	}
	// Another secret under the same ID
	wrong := storage.Key{ID: first.ID, Secret: second.Secret}
	if _, err := getPart(t, encrypted(t, d, storage.Keys{All: map[storage.KeyID]storage.Key{wrong.ID: wrong}}), name, 0, storage.End); !errors.Is(err, storage.ErrDamaged) {
		t.Errorf("with a wrong key: %v", err)
	}
	if s := fmt.Sprintf("%v %+v %s", first, first, first); strings.Count(s, first.ID.String()) != 3 || len(s) > 100 {
		t.Errorf("a key prints as %s", s)
	}
}

func TestEncryptedInstall(t *testing.T) {
	d, dir := newDisk(t)
	e := encrypted(t, d, newKeys())
	for _, name := range []string{"a", strings.Repeat("f", 32) + "/a", install, install + "x/a"} {
		if err := e.Put(t.Context(), name, 1, strings.NewReader("x")); !errors.Is(err, storage.ErrName) {
			t.Errorf("Put %s: %v", name, err)
		}
		if err := e.Delete(t.Context(), name); !errors.Is(err, storage.ErrName) {
			t.Errorf("Delete %s: %v", name, err)
		}
	}
	for _, id := range []string{"", "x", install + "/", strings.ToUpper(install)} {
		if _, err := storage.NewEncrypted(d, id, newKeys()); err == nil {
			t.Errorf("takes %q as an install", id)
		}
	}

	// What isn't encrypted is listed, and doesn't open
	writeFile(t, filepath.Join(dir, install, "about.json"), []byte(`{"version": 1}`))
	objects, _, err := e.List(t.Context(), install+"/", "")
	if err != nil || len(objects) != 1 || objects[0].Size != -1 {
		t.Errorf("List: %+v, %v", objects, err)
	}
	if _, err := e.Stat(t.Context(), install+"/about.json"); !errors.Is(err, storage.ErrDamaged) {
		t.Errorf("Stat: %v", err)
	}
	if _, err := getPart(t, e, install+"/about.json", 0, storage.End); !errors.Is(err, storage.ErrDamaged) {
		t.Errorf("Get: %v", err)
	}
}

func BenchmarkEncrypted(b *testing.B) {
	key := storage.NewKey()
	data := random(1, 16<<20)
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		k, _ := key.ForObject("a")
		s, _ := k.Seal(bytes.NewReader(data))
		io.Copy(io.Discard, s)
	}
}
