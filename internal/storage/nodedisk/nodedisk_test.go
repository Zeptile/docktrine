package nodedisk

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Zeptile/docktrine/internal/storage"
	"github.com/Zeptile/docktrine/internal/storage/sending"
	"github.com/Zeptile/docktrine/internal/storage/storagetest"
)

// bed is a store whose helpers are in this program.
type bed struct {
	*Store
	dir string
	// Between Docktrine and the helper
	in func(io.Writer) io.Writer
	// Cuts the last connection, as when the network goes
	cut     func()
	mu      sync.Mutex
	helpers sync.WaitGroup
}

func newBed(t *testing.T) *bed {
	b := &bed{dir: t.TempDir()}
	b.Store = &Store{Connect: func(context.Context) (sending.Conn, error) {
		in, toIn := io.Pipe()
		data, toData := io.Pipe()
		talk, toTalk := io.Pipe()
		b.helpers.Go(func() {
			Helper(b.dir, in, toData, toTalk)
			in.CloseWithError(io.ErrClosedPipe)
			toData.Close()
			toTalk.Close()
		})
		c := sending.Conn{In: toIn, Data: data, Talk: talk, Close: func() {
			toIn.Close()
			data.CloseWithError(io.ErrClosedPipe)
			talk.CloseWithError(io.ErrClosedPipe)
		}}
		b.mu.Lock()
		b.cut = c.Close
		b.mu.Unlock()
		if b.in != nil {
			c.In = b.in(c.In)
		}
		return c, nil
	}}
	t.Cleanup(b.helpers.Wait)
	return b
}

func (b *bed) files(t *testing.T) []string {
	t.Helper()
	b.helpers.Wait()
	found := []string{}
	if err := filepath.WalkDir(b.dir, func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			found = append(found, strings.TrimPrefix(p, b.dir+"/"))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return found
}

func TestMain(m *testing.M) {
	alive, silent = 20*time.Millisecond, time.Second
	os.Exit(m.Run())
}

func TestStore(t *testing.T) {
	storagetest.Run(t, func(t *testing.T) storage.Store { return newBed(t) })
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestPutBreaks(t *testing.T) {
	big := func() io.Reader { return io.LimitReader(rand{}, 20<<20) }
	for name, c := range map[string]struct {
		set  func(*bed)
		data func(*bed) io.Reader
		want string
	}{
		"the network is cut": {data: func(b *bed) io.Reader {
			return io.MultiReader(io.LimitReader(rand{}, 5<<20), readerFunc(func([]byte) (int, error) { b.cut(); return 0, io.EOF }))
		}, want: ""},
		"the source breaks": {data: func(b *bed) io.Reader {
			return io.MultiReader(io.LimitReader(rand{}, 5<<20), iotest.ErrReader(errors.New("the source is gone")))
		}, want: "the source is gone"},
		"data changes on the way": {set: func(b *bed) {
			sent := 0
			b.in = func(w io.Writer) io.Writer {
				return writerFunc(func(p []byte) (int, error) {
					if sent += len(p); sent > 1<<20 && len(p) > 1000 {
						p = bytes.Clone(p)
						p[500] ^= 1
					}
					return w.Write(p)
				})
			}
		}, want: "changed on its way"},
		"the disk is almost full": {set: func(*bed) { free = func(string) int64 { return keepFree - 1 } }, want: "almost full"},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() { free = room }()
			b := newBed(t)
			if c.set != nil {
				c.set(b)
			}
			data := big()
			if c.data != nil {
				data = c.data(b)
			}
			err := b.PutStream(t.Context(), "a/b", data)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%v, want %q", err, c.want)
			}
			if left := b.files(t); len(left) > 0 {
				t.Errorf("left behind: %v", left)
			}
		})
	}
}

// Each side gives up when the other says nothing, and not while it's only
// slow.
func TestSilence(t *testing.T) {
	t.Run("the node", func(t *testing.T) {
		in, out := io.Pipe()
		go io.Copy(io.Discard, in)
		s := &Store{Connect: func(context.Context) (sending.Conn, error) {
			data, _ := io.Pipe()
			talk, toTalk := io.Pipe()
			return sending.Conn{In: out, Data: data, Talk: talk, Close: func() { toTalk.Close(); out.Close(); data.Close() }}, nil
		}}
		if _, err := s.Stat(t.Context(), "a"); err == nil || !strings.Contains(err.Error(), "doesn't answer") {
			t.Error(err)
		}
	})
	t.Run("Docktrine", func(t *testing.T) {
		in, toIn := io.Pipe()
		go toIn.Write([]byte(`{"do":"put-stream","name":"a/b"}` + "\n"))
		dir := t.TempDir()
		if err := Helper(dir, in, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "doesn't answer") {
			t.Error(err)
		}
		if left, _ := os.ReadDir(filepath.Join(dir, "a")); len(left) > 0 {
			t.Error("left behind:", left)
		}
	})
	t.Run("slow", func(t *testing.T) {
		b := newBed(t)
		slow := func(r io.Reader) io.Reader {
			waited := false
			return readerFunc(func(p []byte) (int, error) {
				if !waited {
					waited = true
					time.Sleep(2 * silent)
				}
				return r.Read(p)
			})
		}
		if err := b.PutStream(t.Context(), "a/b", slow(io.LimitReader(rand{}, 3<<20))); err != nil {
			t.Fatal(err)
		}
		body, _, err := b.Get(t.Context(), "a/b", 0, storage.End)
		if err != nil {
			t.Fatal(err)
		}
		defer body.Close()
		if n, err := io.Copy(io.Discard, slow(body)); n != 3<<20 || err != nil {
			t.Errorf("%d bytes, %v", n, err)
		}
	})
}

// A disk that isn't mounted has nothing, and that says nothing about what is
// on it.
func TestNotMounted(t *testing.T) {
	b := newBed(t)
	if err := b.Put(t.Context(), "me/about.json", 1, strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	b.Marker = "me/about.json"
	if err := b.Put(t.Context(), "me/a", 1, strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(b.dir, "me"), filepath.Join(b.dir, "away")); err != nil {
		t.Fatal(err)
	}
	_, stat := b.Stat(t.Context(), "me/a")
	for what, err := range map[string]error{
		"stat": stat, "delete": b.Delete(t.Context(), "me/a"), "put": b.Put(t.Context(), "me/b", 1, strings.NewReader("x")),
	} {
		if err == nil || errors.Is(err, storage.ErrNotFound) || !strings.Contains(err.Error(), "mounted") {
			t.Errorf("%s: %v", what, err)
		}
	}
	if left := b.files(t); len(left) != 2 {
		t.Errorf("there are %v", left)
	}
}

// Docker can bring the two outputs in any order, over one connection. Data
// that nobody waits for yet would be in the way of everything else.
func TestDataWaits(t *testing.T) {
	b := newBed(t)
	if err := b.Put(t.Context(), "a/b", 3, strings.NewReader("abc")); err != nil {
		t.Fatal(err)
	}
	connect := b.Connect
	b.Connect = func(ctx context.Context) (sending.Conn, error) {
		c, err := connect(ctx)
		data, talk := c.Data, c.Talk
		first, toFirst := io.Pipe()
		said, toSaid := io.Pipe()
		// What is said comes late, and after any data
		go func() {
			early := make([]byte, 3)
			got := make(chan int)
			go func() { n, _ := io.ReadFull(data, early); got <- n }()
			select {
			case n := <-got:
				toFirst.Write(early[:n])
				io.Copy(toSaid, talk)
			case <-time.After(200 * time.Millisecond):
				go io.Copy(toSaid, talk)
				toFirst.Write(early[:<-got])
			}
		}()
		c.Data, c.Talk = first, said
		return c, err
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	body, _, err := b.Get(ctx, "a/b", 0, storage.End)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	if got, err := io.ReadAll(body); string(got) != "abc" || err != nil {
		t.Errorf("%q, %v", got, err)
	}
}

func TestGetBreaks(t *testing.T) {
	b := newBed(t)
	if err := b.PutStream(t.Context(), "a/b", io.LimitReader(rand{}, 20<<20)); err != nil {
		t.Fatal(err)
	}
	body, _, err := b.Get(t.Context(), "a/b", 0, storage.End)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	if _, err := io.CopyN(io.Discard, body, 1<<20); err != nil {
		t.Fatal(err)
	}
	b.cut()
	if n, err := io.Copy(io.Discard, body); err == nil || n >= 19<<20 {
		t.Errorf("%d bytes and %v after the connection was cut", n, err)
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// rand has no end. What is in it doesn't matter.
type rand struct{}

func (rand) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(i * 7)
	}
	return len(p), nil
}
