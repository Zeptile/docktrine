package sending

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/storage"
	"github.com/Zeptile/docktrine/internal/storage/storagetest"
)

// The smallest that S3 takes
const partSize = storage.MinPart

const install = "0123456789abcdef0123456789abcdef"

var all = storage.Provides{Ranges: true, Large: true, Links: true}

type bed struct {
	t      *testing.T
	server *storagetest.S3
	store  *storage.S3
	keys   storage.Keys
	// Cuts the connection to the helper
	cut func()
	// Its last words
	helper chan error
}

func newBed(t *testing.T, can storage.Provides) *bed {
	b := &bed{t: t, server: storagetest.NewSecureS3(t), helper: make(chan error, 1)}
	store, err := storage.NewS3(b.server.Place("p"), b.server.Keys, can)
	if err != nil {
		t.Fatal(err)
	}
	key := storage.NewKey()
	b.store, b.keys = store, storage.Keys{All: map[storage.KeyID]storage.Key{key.ID: key}, Write: key.ID}
	return b
}

func (b *bed) connect() Conn {
	in, toIn := io.Pipe()
	data, toData := io.Pipe()
	talk, toTalk := io.Pipe()
	b.cut = func() {
		in.CloseWithError(io.EOF)
		toIn.Close()
		data.CloseWithError(io.ErrClosedPipe)
		toData.CloseWithError(io.EOF)
		toTalk.CloseWithError(io.EOF)
		talk.Close()
	}
	go func() {
		err := Helper(in, toData, toTalk)
		toTalk.Close()
		toData.Close()
		b.helper <- err
	}()
	return Conn{In: toIn, Data: data, Talk: talk, Close: b.cut}
}

func (b *bed) send(ctx context.Context, o Order) (storage.Stored, error) {
	b.t.Helper()
	const inside = "backups/x/1"
	key, err := b.keys.All[b.keys.Write].ForObject(inside)
	if err != nil {
		b.t.Fatal(err)
	}
	o.Key, o.CACert = key, b.server.Place("").CACert
	if o.PartSize == 0 {
		o.PartSize = partSize
	}
	return Receive(ctx, b.connect(), b.store, install+"/"+inside, o)
}

func (b *bed) read(s storage.Stored) []byte {
	b.t.Helper()
	e, err := storage.NewEncrypted(b.store, install, b.keys)
	if err != nil {
		b.t.Fatal(err)
	}
	body, _, err := e.GetStored(context.Background(), s, 0, storage.End)
	if err != nil {
		b.t.Fatal(err)
	}
	defer body.Close()
	data, err := io.ReadAll(body)
	if err != nil {
		b.t.Fatal(err)
	}
	return data
}

// nothing: no object and no upload is left.
func (b *bed) nothing() {
	b.t.Helper()
	if names := b.server.Names(); len(names) > 0 || b.server.Uploads() > 0 {
		b.t.Errorf("left behind: %v and %d uploads", names, b.server.Uploads())
	}
}

func file(t *testing.T, size int) (string, []byte) {
	t.Helper()
	data := make([]byte, size)
	random := rand.NewChaCha8([32]byte{byte(size)})
	random.Read(data)
	name := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(name, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return name, data
}

func link(r *http.Request) bool { return r.URL.Query().Has("X-Amz-Signature") }

func TestSizes(t *testing.T) {
	t.Parallel()
	// Around the end of the first part, and some parts
	whole := partSize
	for storage.SealedSize(int64(whole)) > partSize {
		whole--
	}
	for _, size := range []int{0, 1, whole - 1, whole, whole + 1, 12_000_000} {
		for _, links := range []bool{true, false} {
			can := all
			can.Links = links
			b := newBed(t, can)
			var byLink, direct atomic.Int32
			b.server.Before(func(_ http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodPut && link(r) {
					byLink.Add(1)
				} else if r.Method == http.MethodPut {
					direct.Add(1)
				}
				return false
			})
			name, want := file(t, size)
			s, err := b.send(context.Background(), Order{File: name})
			if err != nil {
				t.Fatalf("%d bytes, links %v: %v", size, links, err)
			}
			if s.Size != storage.SealedSize(int64(size)) || !bytes.Equal(b.read(s), want) {
				t.Errorf("%d bytes, links %v: came back otherwise", size, links)
			}
			if links && direct.Load() > 0 || !links && byLink.Load() > 0 {
				t.Errorf("links %v: %d parts by link, %d through Docktrine", links, byLink.Load(), direct.Load())
			}
			if err := <-b.helper; err != nil {
				t.Errorf("the helper: %v", err)
			}
		}
	}
}

func TestDirectory(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("tar"); err != nil {
		t.Skip("no tar")
	}
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "sub"), 0o755)
	os.WriteFile(filepath.Join(dir, "sub", "a"), []byte("hello"), 0o600)
	b := newBed(t, all)
	s, err := b.send(context.Background(), Order{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	z, err := gzip.NewReader(bytes.NewReader(b.read(s)))
	if err != nil {
		t.Fatal(err)
	}
	found := ""
	for files := tar.NewReader(z); ; {
		f, err := files.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if f.Name == "./sub/a" {
			text, _ := io.ReadAll(files)
			found = string(text)
		}
	}
	if found != "hello" {
		t.Errorf("packed %q", found)
	}
}

// Half an archive must never pass for a whole one.
func TestTarFails(t *testing.T) {
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "tar"), []byte("#!/bin/sh\nhead -c 12000000 /dev/zero\necho no space >&2\nexit 1\n"), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	b := newBed(t, all)
	_, err := b.send(context.Background(), Order{Dir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "no space") {
		t.Errorf("tar failed, and: %v", err)
	}
	b.nothing()
}

func TestNothingToSend(t *testing.T) {
	t.Parallel()
	b := newBed(t, all)
	if _, err := b.send(context.Background(), Order{File: "/nowhere"}); err == nil || !strings.Contains(err.Error(), "/nowhere") {
		t.Errorf("got %v", err)
	}
	b.nothing()
}

func TestLinksDontWork(t *testing.T) {
	t.Parallel()
	b := newBed(t, all)
	var tried atomic.Int32
	b.server.Before(func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPut && link(r) {
			tried.Add(1)
			storagetest.Fail(w, 403, "AccessDenied")
			return true
		}
		return false
	})
	name, want := file(t, 22_000_000)
	s, err := b.send(context.Background(), Order{File: name})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b.read(s), want) {
		t.Error("came back otherwise")
	}
	if tried.Load() != brokenLinks {
		t.Errorf("%d links were tried", tried.Load())
	}
}

// The part was changed on its way from the node, or never arrived.
func TestOtherParts(t *testing.T) {
	t.Parallel()
	for what, do := range map[string]func(http.ResponseWriter, *http.Request) bool{
		"lost": func(w http.ResponseWriter, r *http.Request) bool {
			io.Copy(io.Discard, r.Body)
			w.Header().Set("ETag", `"00000000000000000000000000000000"`)
			return true
		},
		"another": func(w http.ResponseWriter, r *http.Request) bool {
			w.Header().Set("X-Changed", "1")
			data, _ := io.ReadAll(r.Body)
			r.Header.Del("Content-MD5")
			data[len(data)/2] ^= 1
			r.Body = io.NopCloser(bytes.NewReader(data))
			return false
		},
	} {
		t.Run(what, func(t *testing.T) {
			b := newBed(t, all)
			var once sync.Once
			b.server.Before(func(w http.ResponseWriter, r *http.Request) (done bool) {
				if r.Method == http.MethodPut && link(r) && r.URL.Query().Get("partNumber") == "3" {
					once.Do(func() { done = do(w, r) })
				}
				return done
			})
			name, _ := file(t, 22_000_000)
			s, err := b.send(context.Background(), Order{File: name})
			if what == "another" && err == nil {
				// The server has no way to know, but reading does
				e, _ := storage.NewEncrypted(b.store, install, b.keys)
				body, _, err := e.GetStored(context.Background(), s, 0, storage.End)
				if err == nil {
					_, err = io.Copy(io.Discard, body)
				}
				if !errors.Is(err, storage.ErrDamaged) {
					t.Errorf("read: %v", err)
				}
				return
			}
			if err == nil {
				t.Error("nobody noticed")
			}
			b.nothing()
		})
	}
}

func TestInterrupted(t *testing.T) {
	t.Parallel()
	name, _ := file(t, 22_000_000)
	for what, do := range map[string]func(b *bed, cancel func()){
		"the connection breaks": func(b *bed, _ func()) { b.cut() },
		"called off":            func(_ *bed, cancel func()) { cancel() },
	} {
		for _, links := range []bool{true, false} {
			can := all
			can.Links = links
			b := newBed(t, can)
			ctx, cancel := context.WithCancel(context.Background())
			b.server.Before(func(_ http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodPut && r.URL.Query().Get("partNumber") == "3" {
					do(b, cancel)
				}
				return false
			})
			_, err := b.send(ctx, Order{File: name})
			cancel()
			if err == nil {
				t.Errorf("%s: no error", what)
			}
			select {
			case <-b.helper:
			case <-time.After(10 * time.Second):
				t.Fatalf("%s: the helper goes on", what)
			}
			b.nothing()
		}
	}
}

// What a program that isn't the helper says ends up in the error.
func TestNoHelper(t *testing.T) {
	t.Parallel()
	b := newBed(t, all)
	in, toIn := io.Pipe()
	go io.Copy(io.Discard, in)
	c := Conn{In: toIn, Data: strings.NewReader(""), Talk: strings.NewReader("unknown command \"send\"\n"), Close: func() { toIn.Close() }}
	_, err := Receive(context.Background(), c, b.store, install+"/a", Order{PartSize: partSize})
	if err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Errorf("got %v", err)
	}
	b.nothing()
}

func TestPartSize(t *testing.T) {
	for _, size := range []int64{0, 1 << 30, 500 << 30, 5 << 40} {
		p := PartSize(size)
		if p < minPart || p%(1<<20) != 0 || size/p >= storage.MaxParts {
			t.Errorf("%d bytes in parts of %d", size, p)
		}
	}
}

func TestReach(t *testing.T) {
	t.Parallel()
	b := newBed(t, all)
	place := b.server.Place("")
	reach := func(address, ca string) error { return Reach(context.Background(), b.connect(), address, ca) }
	// It has no key, so the answer is a refusal
	if err := reach(place.Endpoint, place.CACert); err != nil {
		t.Errorf("there: %v", err)
	}
	if err := reach(place.Endpoint, ""); err == nil || !strings.Contains(err.Error(), "trusted") {
		t.Errorf("with another certificate: %v", err)
	}
	b.server.Close()
	if err := reach(place.Endpoint, place.CACert); err == nil {
		t.Error("gone, and it answers")
	}
}
