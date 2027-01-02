// Package storagetest is the one test suite for every storage.Store. A
// backend's own tests call Run, and add only what is special about it.
package storagetest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Zeptile/docktrine/internal/storage"
)

// Run tests a store. open gives an empty one each time.
func Run(t *testing.T, open func(t *testing.T) storage.Store) {
	for _, test := range []struct {
		name string
		run  func(*testing.T, storage.Store)
	}{
		{"what was written is read", written},
		{"parts of an object", ranges},
		{"what isn't there", missing},
		{"the wrong size", wrongSize},
		{"a write that breaks off", brokenOff},
		{"called off", calledOff},
		{"written again", again},
		{"read while it's written again", whileWritten},
		{"names that are refused", names},
		{"listing", listing},
		{"listing in pages", pages},
		{"deleting", deleting},
		{"writing and deleting side by side", sideBySide},
		{"only if it isn't there", putNew},
		{"sweeping", sweeping},
		{"links", links},
		{"an upload in parts", inParts},
		{"of any size", streamed},
	} {
		t.Run(test.name, func(t *testing.T) { test.run(t, open(t)) })
	}
}

// data is always the same for a seed.
func data(seed uint64, size int) []byte {
	var key [32]byte
	key[0], key[1] = byte(seed), byte(seed>>8)
	b := make([]byte, size)
	rand.NewChaCha8(key).Read(b)
	return b
}

// plain hides everything but Read, as the body of a request does.
func plain(b []byte) io.Reader { return struct{ io.Reader }{bytes.NewReader(b)} }

func put(t *testing.T, s storage.Store, name string, b []byte) {
	t.Helper()
	if err := s.Put(t.Context(), name, int64(len(b)), plain(b)); err != nil {
		t.Fatalf("Put %s: %v", name, err)
	}
}

func get(ctx context.Context, s storage.Store, name string, from, to int64) ([]byte, storage.Object, error) {
	r, o, err := s.Get(ctx, name, from, to)
	if err != nil {
		return nil, o, err
	}
	b, err := io.ReadAll(r)
	return b, o, errors.Join(err, r.Close())
}

func wantData(t *testing.T, s storage.Store, name string, want []byte) {
	t.Helper()
	got, o, err := get(t.Context(), s, name, 0, storage.End)
	if err != nil {
		t.Fatalf("Get %s: %v", name, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s has %d bytes that aren't the %d written", name, len(got), len(want))
	}
	if o.Name != name || o.Size != int64(len(want)) {
		t.Errorf("Get %s says it is %q with %d bytes, not %d", name, o.Name, o.Size, len(want))
	}
}

func wantErr(t *testing.T, what string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}

// wantNames checks a whole listing, and that it's in order.
func wantNames(t *testing.T, s storage.Store, prefix string, want ...string) {
	t.Helper()
	got := []string{}
	for o, err := range storage.All(t.Context(), s, prefix) {
		if err != nil {
			t.Fatalf("listing %q: %v", prefix, err)
		}
		got = append(got, o.Name)
	}
	if !slices.Equal(got, want) {
		t.Errorf("listing %q:\n got %q\nwant %q", prefix, got, want)
	}
}

func written(t *testing.T, s storage.Store) {
	for i, size := range []int{0, 1, 4096, 65535, 65536, 65537, 9<<20 + 1} {
		name := fmt.Sprintf("install/backups/uid-%d/1", i)
		want := data(uint64(i), size)
		before := time.Now()
		put(t, s, name, want)
		wantData(t, s, name, want)
		o, err := s.Stat(t.Context(), name)
		if err != nil {
			t.Fatalf("Stat: %v", err)
		}
		if o.Name != name || o.Size != int64(size) {
			t.Errorf("Stat says %q with %d bytes, want %q with %d", o.Name, o.Size, name, size)
		}
		// S3 rounds to seconds
		if o.Modified.Before(before.Add(-2*time.Second)) || o.Modified.After(time.Now().Add(2*time.Second)) {
			t.Errorf("Stat says it was changed at %s, and it was written at %s", o.Modified, before)
		}
	}
}

func ranges(t *testing.T, s storage.Store) {
	if !s.Provides().Ranges {
		t.Skip("the store says it can't")
	}
	const size = 200_000
	want := data(1, size)
	put(t, s, "a/file", want)
	for _, r := range []struct{ from, to, end int64 }{
		{0, 1, 1}, {0, size, size}, {0, size + 1, size}, {1, storage.End, size},
		{65535, 65537, 65537}, {70_000, 140_000, 140_000},
		{size - 1, size, size}, {size - 1, storage.End, size}, {size - 10, 2 * size, size},
	} {
		got, o, err := get(t.Context(), s, "a/file", r.from, r.to)
		if err != nil {
			t.Errorf("%d to %d: %v", r.from, r.to, err)
			continue
		}
		if !bytes.Equal(got, want[r.from:r.end]) {
			t.Errorf("%d to %d gives %d bytes that aren't that part", r.from, r.to, len(got))
		}
		if o.Name != "a/file" || o.Size != size {
			t.Errorf("%d to %d says the object is %q with %d bytes", r.from, r.to, o.Name, o.Size)
		}
	}
	for _, r := range [][2]int64{{size, storage.End}, {size, size + 1}, {size + 5, size + 9}, {5, 5}, {0, 0}, {9, 3}, {-1, 5}, {-5, storage.End}} {
		_, _, err := get(t.Context(), s, "a/file", r[0], r[1])
		wantErr(t, fmt.Sprintf("%d to %d of %d", r[0], r[1], size), err, storage.ErrRange)
	}

	put(t, s, "a/empty", nil)
	_, _, err := get(t.Context(), s, "a/empty", 0, 1)
	wantErr(t, "a part of an empty object", err, storage.ErrRange)
	_, _, err = get(t.Context(), s, "a/none", 0, 1)
	wantErr(t, "a part of nothing", err, storage.ErrNotFound)

	// Only some of it is read
	r, _, err := s.Get(t.Context(), "a/file", 0, storage.End)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(r, make([]byte, 10)); err != nil {
		t.Error(err)
	}
	if err := r.Close(); err != nil {
		t.Errorf("closing before the end: %v", err)
	}
}

func missing(t *testing.T, s storage.Store) {
	put(t, s, "a/b/c", []byte("x"))
	// Also where a part of a name is there, and below an object
	for _, name := range []string{"z", "a", "a/b", "a/b/d", "a/b/c/d", "a/b/cc"} {
		_, err := s.Stat(t.Context(), name)
		wantErr(t, "Stat "+name, err, storage.ErrNotFound)
		_, _, err = get(t.Context(), s, name, 0, storage.End)
		wantErr(t, "Get "+name, err, storage.ErrNotFound)
		if err := s.Delete(t.Context(), name); err != nil {
			t.Errorf("Delete %s, which isn't there: %v", name, err)
		}
	}
	wantNames(t, s, "nothing/here/")
	wantNames(t, s, "", "a/b/c")
}

func wrongSize(t *testing.T, s storage.Store) {
	want := data(1, 100_000)
	put(t, s, "old", want)
	for _, name := range []string{"old", "new"} {
		for _, size := range []int64{0, 1, 99_999, 100_001, 200_000, -1} {
			err := s.Put(t.Context(), name, size, plain(data(2, 100_000)))
			wantErr(t, fmt.Sprintf("100000 bytes as %d", size), err, storage.ErrSize)
		}
	}
	wantData(t, s, "old", want)
	wantNames(t, s, "", "old")
}

func brokenOff(t *testing.T, s storage.Store) {
	want := data(1, 1000)
	put(t, s, "old", want)
	broken := errors.New("the sender is gone")
	for _, name := range []string{"old", "new"} {
		// At the start, in the middle, and when all but the end was sent
		for _, sent := range []int{0, 300_000, 400_000} {
			err := s.Put(t.Context(), name, 400_000,
				io.MultiReader(plain(data(2, sent)), iotest.ErrReader(broken)))
			wantErr(t, fmt.Sprintf("broken off after %d bytes", sent), err, broken)
		}
	}
	wantData(t, s, "old", want)
	wantNames(t, s, "", "old")
}

func calledOff(t *testing.T, s storage.Store) {
	want := data(1, 300_000)
	put(t, s, "old", want)

	ctx, cancel := context.WithCancel(t.Context())
	body := io.MultiReader(plain(data(2, 150_000)), readerFunc(func([]byte) (int, error) {
		cancel()
		return 0, nil
	}), plain(data(3, 150_000)))
	wantErr(t, "a write that is called off", s.Put(ctx, "new", 300_000, body), context.Canceled)
	wantNames(t, s, "", "old")

	_, err := s.Stat(ctx, "old")
	wantErr(t, "Stat", err, context.Canceled)
	_, _, err = get(ctx, s, "old", 0, storage.End)
	wantErr(t, "Get", err, context.Canceled)
	_, _, err = s.List(ctx, "", "")
	wantErr(t, "List", err, context.Canceled)
	wantErr(t, "Delete", s.Delete(ctx, "old"), context.Canceled)
	wantData(t, s, "old", want)
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func again(t *testing.T, s storage.Store) {
	for _, size := range []int{500_000, 10, 0, 70_000} {
		want := data(uint64(size), size)
		put(t, s, "a/file", want)
		wantData(t, s, "a/file", want)
	}
	wantNames(t, s, "", "a/file")
}

// A reader gets one version or the other, never some of each.
func whileWritten(t *testing.T, s storage.Store) {
	versions := [][]byte{data(1, 300_000), data(2, 200_000)}
	put(t, s, "a/file", versions[0])
	var done atomic.Bool
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for !done.Load() {
				got, o, err := get(t.Context(), s, "a/file", 0, storage.End)
				if err != nil {
					t.Errorf("reading: %v", err)
					return
				}
				if !bytes.Equal(got, versions[0]) && !bytes.Equal(got, versions[1]) || o.Size != int64(len(got)) {
					t.Errorf("read %d bytes, of an object of %d, that are neither version", len(got), o.Size)
					return
				}
			}
		})
	}
	for i := range 40 {
		b := versions[(i+1)%2]
		if err := s.Put(t.Context(), "a/file", int64(len(b)), plain(b)); err != nil {
			t.Errorf("writing: %v", err)
		}
	}
	done.Store(true)
	wg.Wait()
}

func names(t *testing.T, s storage.Store) {
	good := []string{
		"A-z_0.9",
		strings.Repeat("d", 255),
		strings.Repeat(strings.Repeat("e", 99)+"/", 3) + strings.Repeat("e", 100),
		"self/0000000001-ab/0000/0000000000000001-0000000000000002.ltx",
	}
	for _, name := range good {
		put(t, s, name, []byte(name))
		wantData(t, s, name, []byte(name))
	}
	wantNames(t, s, "", good...)

	for _, name := range []string{
		"", "/", "/a", "a/", "a//b", ".", "..", "../a", "a/../b", "a/..", ".a", "a/.b",
		"a b", "a\\b", "a\x00b", "a\nb", "ä", "a%2fb", "a+b", "a:b", "a?b", "a*",
		strings.Repeat("a", 256), strings.Repeat("a/", 200) + "a",
	} {
		what := fmt.Sprintf(" %.20q", name)
		wantErr(t, "Put"+what, s.Put(t.Context(), name, 1, plain([]byte("x"))), storage.ErrName)
		_, err := s.Stat(t.Context(), name)
		wantErr(t, "Stat"+what, err, storage.ErrName)
		_, _, err = get(t.Context(), s, name, 0, storage.End)
		wantErr(t, "Get"+what, err, storage.ErrName)
		// With a good one, which must stay
		wantErr(t, "Delete"+what, s.Delete(t.Context(), good[0], name), storage.ErrName)
	}
	for _, prefix := range []string{"/", "../", "..", "a//", "a/../", "a b", "*"} {
		_, _, err := s.List(t.Context(), prefix, "")
		wantErr(t, fmt.Sprintf("List %q", prefix), err, storage.ErrName)
	}
	wantNames(t, s, "", good...)
}

func listing(t *testing.T, s storage.Store) {
	// In the order of their bytes. A disk would put "a/1" before "a-b"
	all := []string{"B/1", "a-b", "a-b2/x", "a.b", "a/1", "a/10", "a/2/x/y", "a/2/z", "a0", "aa/1", "b"}
	for i, j := range rand.Perm(len(all)) {
		put(t, s, all[j], data(uint64(i), j))
	}
	wantNames(t, s, "", all...)
	wantNames(t, s, "a", all[1:10]...)
	wantNames(t, s, "a/", "a/1", "a/10", "a/2/x/y", "a/2/z")
	wantNames(t, s, "a/1", "a/1", "a/10")
	wantNames(t, s, "a/2", "a/2/x/y", "a/2/z")
	wantNames(t, s, "a/2/", "a/2/x/y", "a/2/z")
	wantNames(t, s, "a-", "a-b", "a-b2/x")
	wantNames(t, s, "b", "b")
	wantNames(t, s, "b/")
	wantNames(t, s, "c")

	objects, more, err := s.List(t.Context(), "", "")
	if err != nil || more {
		t.Fatalf("List: more %v, %v", more, err)
	}
	for i, o := range objects {
		if o.Size != int64(i) || time.Since(o.Modified).Abs() > time.Minute {
			t.Errorf("%s is listed with %d bytes from %s, and has %d", o.Name, o.Size, o.Modified, i)
		}
	}

	// From every object on, and from names that aren't there
	for _, prefix := range []string{"", "a", "a/"} {
		for _, after := range append([]string{"A", "a", "a/", "a/2", "a/2/x", "a/2/y", "a/3", "zz"}, all...) {
			want := []string{}
			for _, name := range all {
				if strings.HasPrefix(name, prefix) && name > after {
					want = append(want, name)
				}
			}
			objects, more, err := s.List(t.Context(), prefix, after)
			if err != nil || more {
				t.Fatalf("List %q after %q: more %v, %v", prefix, after, more, err)
			}
			got := []string{}
			for _, o := range objects {
				got = append(got, o.Name)
			}
			if !slices.Equal(got, want) {
				t.Errorf("List %q after %q:\n got %q\nwant %q", prefix, after, got, want)
			}
		}
	}
}

func pages(t *testing.T, s storage.Store) {
	const count = storage.PageSize + 5
	want := make([]string, count)
	var wg sync.WaitGroup
	turn := make(chan struct{}, 32)
	for i := range want {
		want[i] = fmt.Sprintf("p/%02d/%04d", i/100, i)
		turn <- struct{}{}
		wg.Go(func() {
			defer func() { <-turn }()
			if err := s.Put(t.Context(), want[i], 1, plain([]byte("x"))); err != nil {
				t.Errorf("Put: %v", err)
			}
		})
	}
	wg.Wait()
	wantNames(t, s, "p/", want...)

	first, more, err := s.List(t.Context(), "p/", "")
	if err != nil || !more || len(first) == 0 || len(first) > storage.PageSize {
		t.Fatalf("the first page has %d of %d, more %v, %v", len(first), count, more, err)
	}
	// A page that ends with the last one
	rest, more, err := s.List(t.Context(), "p/", want[count-storage.PageSize-1])
	if err != nil || more || len(rest) != storage.PageSize {
		t.Errorf("the last %d: %d, more %v, %v", storage.PageSize, len(rest), more, err)
	}

	// More at once than one request to S3 takes
	if err := s.Delete(t.Context(), want...); err != nil {
		t.Fatalf("deleting %d: %v", count, err)
	}
	wantNames(t, s, "")
}

func deleting(t *testing.T, s storage.Store) {
	for _, name := range []string{"a/b/1", "a/b/2", "a/c/1", "d"} {
		put(t, s, name, []byte(name))
	}
	if err := s.Delete(t.Context()); err != nil {
		t.Errorf("deleting nothing: %v", err)
	}
	if err := s.Delete(t.Context(), "a/b/1", "a/b/none", "a/c/1", "a/b/1"); err != nil {
		t.Errorf("Delete: %v", err)
	}
	wantNames(t, s, "", "a/b/2", "d")
	_, err := s.Stat(t.Context(), "a/b/1")
	wantErr(t, "Stat of a deleted one", err, storage.ErrNotFound)

	// A name is free again, also for what was the start of others
	put(t, s, "a/c", []byte("new"))
	wantData(t, s, "a/c", []byte("new"))
	wantNames(t, s, "", "a/b/2", "a/c", "d")
}

// On a disk, the directory of one object goes while another is put in it.
func sideBySide(t *testing.T, s storage.Store) {
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Go(func() {
			name := fmt.Sprintf("a/b/c/%d", w)
			want := data(uint64(w), 100)
			for range 50 {
				if err := s.Put(t.Context(), name, 100, plain(want)); err != nil {
					t.Errorf("Put: %v", err)
					return
				}
				if got, _, err := get(t.Context(), s, name, 0, storage.End); err != nil || !bytes.Equal(got, want) {
					t.Errorf("Get: %d bytes, %v", len(got), err)
					return
				}
				if _, _, err := s.List(t.Context(), "a/", ""); err != nil {
					t.Errorf("List: %v", err)
				}
				if err := s.Delete(t.Context(), name); err != nil {
					t.Errorf("Delete: %v", err)
				}
			}
		})
	}
	wg.Wait()
	wantNames(t, s, "")
}

func putNew(t *testing.T, s storage.Store) {
	if !s.Provides().PutNew {
		t.Skip("the store says it can't")
	}
	n, ok := s.(storage.NewPutter)
	if !ok {
		t.Fatal("the store says it can, and has no PutNew")
	}
	for round := range 10 {
		name := fmt.Sprintf("counter/%010d", round)
		var won atomic.Int32
		var winner atomic.Int64
		var wg sync.WaitGroup
		for w := range 8 {
			wg.Go(func() {
				switch err := n.PutNew(t.Context(), name, 1000, plain(data(uint64(w), 1000))); {
				case err == nil:
					won.Add(1)
					winner.Store(int64(w))
				case !errors.Is(err, storage.ErrExists):
					t.Errorf("PutNew: %v, want %v", err, storage.ErrExists)
				}
			})
		}
		wg.Wait()
		if won.Load() != 1 {
			t.Fatalf("%d of 8 were told they wrote it", won.Load())
		}
		wantData(t, s, name, data(uint64(winner.Load()), 1000))
	}
	wantErr(t, "too short", n.PutNew(t.Context(), "short", 5, plain([]byte("x"))), storage.ErrSize)
	wantErr(t, "a bad name", n.PutNew(t.Context(), "../x", 1, plain([]byte("x"))), storage.ErrName)
	_, err := s.Stat(t.Context(), "short")
	wantErr(t, "Stat after a failure", err, storage.ErrNotFound)
}

// What an unfinished write leaves is the backend's own to test. Here: objects
// stay, whatever their age, and so does a write that is going on.
func sweeping(t *testing.T, s storage.Store) {
	put(t, s, "a/file", []byte("x"))
	want := data(1, 200_000)
	var swept int
	var sweepErr error
	body := io.MultiReader(plain(want[:100_000]), readerFunc(func([]byte) (int, error) {
		swept, sweepErr = s.Sweep(t.Context(), time.Now().Add(-time.Hour))
		return 0, io.EOF
	}), plain(want[100_000:]))
	if err := s.Put(t.Context(), "a/new", int64(len(want)), body); err != nil {
		t.Errorf("a write during a sweep: %v", err)
	}
	if swept != 0 || sweepErr != nil {
		t.Errorf("Sweep: %d, %v", swept, sweepErr)
	}
	wantData(t, s, "a/new", want)
	if n, err := s.Sweep(t.Context(), time.Now().Add(time.Hour)); n != 0 || err != nil {
		t.Errorf("Sweep of everything unfinished, when nothing is: %d, %v", n, err)
	}
	wantNames(t, s, "", "a/file", "a/new")
}
