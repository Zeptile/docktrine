package storagetest

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Zeptile/docktrine/internal/storage"
)

// follow uses a link as anyone would.
func follow(t *testing.T, method, link string, body []byte, header ...string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, link, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, b
}

func links(t *testing.T, s storage.Store) {
	if !s.Provides().Links {
		t.Skip("the store says it can't")
	}
	l, ok := s.(storage.Linker)
	if !ok {
		t.Fatal("the store says it can, and has no Link")
	}
	link := func(name, method string, lasts time.Duration) string {
		t.Helper()
		a, err := l.Link(name, method, lasts)
		if err != nil {
			t.Fatalf("Link %s %s: %v", method, name, err)
		}
		return a
	}
	refused := func(what, method, link string) {
		t.Helper()
		if status, _ := follow(t, method, link, []byte("not allowed")); status < 400 || status > 499 {
			t.Errorf("%s: %d", what, status)
		}
	}
	want := data(1, 100_000)
	put(t, s, "a/file", want)
	put(t, s, "a/other", []byte("other"))

	get := link("a/file", http.MethodGet, time.Hour)
	for range 2 {
		if status, got := follow(t, http.MethodGet, get, nil); status != 200 || !bytes.Equal(got, want) {
			t.Errorf("GET by link: %d, %d bytes", status, len(got))
		}
	}
	if status, got := follow(t, http.MethodGet, get, nil, "Range", "bytes=70000-79999"); status != 206 || !bytes.Equal(got, want[70_000:80_000]) {
		t.Errorf("a part by link: %d, %d bytes", status, len(got))
	}
	// For this object and this method only
	_, query, _ := strings.Cut(get, "?")
	other, _, _ := strings.Cut(link("a/other", http.MethodGet, time.Hour), "?")
	refused("another object", http.MethodGet, other+"?"+query)
	refused("no signature", http.MethodGet, other)
	refused("PUT with a link for GET", http.MethodPut, get)
	refused("DELETE with a link for GET", http.MethodDelete, get)
	refused("for longer than it says", http.MethodGet, strings.Replace(get, "X-Amz-Expires=3600", "X-Amz-Expires=7200", 1))
	refused("what isn't there", http.MethodGet, link("a/none", http.MethodGet, time.Hour))

	in := link("a/new", http.MethodPut, time.Hour)
	refused("GET with a link for PUT", http.MethodGet, in)
	if status, text := follow(t, http.MethodPut, in, want); status != 200 {
		t.Errorf("PUT by link: %d %s", status, text)
	}
	wantData(t, s, "a/new", want)
	wantData(t, s, "a/file", want)
	wantData(t, s, "a/other", []byte("other"))

	short := link("a/file", http.MethodGet, time.Second)
	time.Sleep(2500 * time.Millisecond)
	refused("one that ran out", http.MethodGet, short)

	_, err := l.Link("../x", http.MethodGet, time.Hour)
	wantErr(t, "a link for a bad name", err, storage.ErrName)
	for _, bad := range []struct {
		method string
		lasts  time.Duration
	}{{http.MethodDelete, time.Hour}, {http.MethodGet, 0}, {http.MethodGet, -time.Hour}, {http.MethodGet, 8 * 24 * time.Hour}} {
		if _, err := l.Link("a/file", bad.method, bad.lasts); err == nil {
			t.Errorf("there is a link for %s and %s", bad.method, bad.lasts)
		}
	}
}

func inParts(t *testing.T, s storage.Store) {
	u, ok := s.(storage.Uploader)
	if !ok || !s.Provides().Large {
		t.Skip("the store doesn't take parts")
	}
	ctx := t.Context()
	want := data(1, 2*storage.MinPart+1000)
	piece := func(n int) []byte { return want[(n-1)*storage.MinPart : min(n*storage.MinPart, len(want))] }
	begin := func(name string) string {
		t.Helper()
		id, err := u.NewUpload(ctx, name)
		if err != nil || id == "" {
			t.Fatalf("NewUpload %s: %q, %v", name, id, err)
		}
		return id
	}
	send := func(name, id string, n int, b []byte) storage.Part {
		t.Helper()
		p, err := u.PutPart(ctx, name, id, n, int64(len(b)), plain(b))
		if err != nil || p.Number != n || p.Size != int64(len(b)) || p.ETag == "" {
			t.Fatalf("PutPart %d: %+v, %v", n, p, err)
		}
		return p
	}

	// Out of order, one twice, and one that fails in between
	put(t, s, "a/file", []byte("old"))
	id := begin("a/file")
	send("a/file", id, 3, piece(3))
	send("a/file", id, 1, piece(2))
	send("a/file", id, 1, piece(1))
	for _, size := range []int64{5, 15, -1} {
		_, err := u.PutPart(ctx, "a/file", id, 2, size, plain([]byte("ten bytes.")))
		wantErr(t, fmt.Sprintf("ten bytes as %d", size), err, storage.ErrSize)
	}
	broken := errors.New("the sender is gone")
	_, err := u.PutPart(ctx, "a/file", id, 2, 10, io.MultiReader(plain([]byte("ten")), readerFunc(func([]byte) (int, error) { return 0, broken })))
	wantErr(t, "a part that breaks off", err, broken)
	parts, err := u.Parts(ctx, "a/file", id)
	if err != nil || len(parts) != 2 || parts[0].Number != 1 || parts[1].Number != 3 || parts[0].Size != storage.MinPart || parts[1].Size != 1000 {
		t.Errorf("Parts: %+v, %v", parts, err)
	}
	if s.Provides().Links {
		link, err := u.LinkPart("a/file", id, 2, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		// For that part only. Few bytes: a server that refuses many may hang
		// up before it was asked for the reason
		if status, _ := follow(t, http.MethodPut, strings.Replace(link, "partNumber=2", "partNumber=1", 1), []byte("x")); status < 400 || status > 499 {
			t.Errorf("another part with its link: %d", status)
		}
		if status, text := follow(t, http.MethodPut, link, piece(2)); status != 200 {
			t.Errorf("a part by link: %d %s", status, text)
		}
	} else {
		send("a/file", id, 2, piece(2))
	}

	// Nobody sees it yet, and a sweep leaves it, as it isn't old
	wantData(t, s, "a/file", []byte("old"))
	wantNames(t, s, "", "a/file")
	if n, err := s.Sweep(ctx, time.Now().Add(-time.Hour)); n != 0 || err != nil {
		t.Errorf("Sweep: %d, %v", n, err)
	}
	if parts, err = u.Parts(ctx, "a/file", id); err != nil || len(parts) != 3 {
		t.Fatalf("Parts: %+v, %v", parts, err)
	}
	for what, wrong := range map[string][]storage.Part{
		"no parts": nil, "parts out of order": {parts[1], parts[0]}, "a part twice": {parts[0], parts[0]},
		"a part that isn't there": {parts[0], {Number: 9, Size: 5, ETag: parts[1].ETag}},
	} {
		if err := u.Finish(ctx, "a/file", id, wrong); err == nil {
			t.Fatalf("finished with %s", what)
		}
	}
	if err := u.Finish(ctx, "a/file", id, parts); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	wantData(t, s, "a/file", want)

	// Given up, nothing of it is left
	id = begin("a/other")
	p := send("a/other", id, 1, []byte("x"))
	for range 2 {
		if err := u.GiveUp(ctx, "a/other", id); err != nil {
			t.Errorf("GiveUp: %v", err)
		}
	}
	_, err = u.PutPart(ctx, "a/other", id, 2, 1, plain([]byte("x")))
	wantErr(t, "PutPart after it was given up", err, storage.ErrNoUpload)
	_, err = u.Parts(ctx, "a/other", id)
	wantErr(t, "Parts after it was given up", err, storage.ErrNoUpload)
	wantErr(t, "Finish after it was given up", u.Finish(ctx, "a/other", id, []storage.Part{p}), storage.ErrNoUpload)
	wantNames(t, s, "", "a/file")

	_, err = u.NewUpload(ctx, "../x")
	wantErr(t, "an upload with a bad name", err, storage.ErrName)
	for _, n := range []int{0, -1, storage.MaxParts + 1} {
		if _, err := u.PutPart(ctx, "a/other", id, n, 1, plain([]byte("x"))); err == nil {
			t.Errorf("there is a part %d", n)
		}
	}
}

// streamed is for stores that don't need to know the size.
func streamed(t *testing.T, s storage.Store) {
	to, ok := s.(storage.Streamer)
	if !ok {
		t.Skip("it needs the size, or parts")
	}
	for i, size := range []int{0, 1, 65536, 9<<20 + 1} {
		name := fmt.Sprintf("a/%d", i)
		want := data(uint64(i), size)
		if err := to.PutStream(t.Context(), name, plain(want)); err != nil {
			t.Fatalf("%d bytes: %v", size, err)
		}
		wantData(t, s, name, want)
	}
	broke := errors.New("broke off")
	if err := to.PutStream(t.Context(), "b/1", io.MultiReader(plain(data(1, 3<<20)), iotest.ErrReader(broke))); !errors.Is(err, broke) {
		t.Errorf("a source that breaks off: %v", err)
	}
	wantNames(t, s, "b/")
	wantErr(t, "a bad name", to.PutStream(t.Context(), "../x", plain(nil)), storage.ErrName)
}
