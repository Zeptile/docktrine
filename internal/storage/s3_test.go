package storage_test

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/storage"
	"github.com/Zeptile/docktrine/internal/storage/storagetest"
)

var everything = storage.Provides{Ranges: true, Large: true, Links: true, PutNew: true}

// newS3 uses the server's bucket, and doesn't wait long for it.
func newS3(t *testing.T, f *storagetest.S3, prefix string) *storage.S3 {
	t.Helper()
	s, err := storage.NewS3(f.Place(prefix), f.Keys, everything)
	if err != nil {
		t.Fatal(err)
	}
	s.Hurry(time.Millisecond, 5*time.Second)
	return s
}

func TestS3(t *testing.T) {
	storagetest.Run(t, func(t *testing.T) storage.Store { return newS3(t, storagetest.NewS3(t), "") })
}

// Encrypted, as most things are in outside S3.
func TestS3Encrypted(t *testing.T) {
	storagetest.Run(t, func(t *testing.T) storage.Store {
		return storage.EncryptAll(newS3(t, storagetest.NewS3(t), "docktrine"), oneKey())
	})
}

func oneKey() storage.Keys {
	key := storage.NewKey()
	return storage.Keys{All: map[storage.KeyID]storage.Key{key.ID: key}, Write: key.ID}
}

// standIn is a real server on this machine that scripts/storage-bed/s3.sh
// started, and what it should turn out to be able to do.
func standIn(t *testing.T) (place storage.S3Place, keys storage.S3Keys, want string) {
	t.Helper()
	place = storage.S3Place{Endpoint: os.Getenv("DOCKTRINE_STORAGE_S3_TEST"), Region: os.Getenv("AWS_REGION")}
	if place.Endpoint == "" {
		t.Skip("DOCKTRINE_STORAGE_S3_TEST isn't set")
	}
	return place, storage.S3Keys{AccessKey: os.Getenv("AWS_ACCESS_KEY_ID"), SecretKey: os.Getenv("AWS_SECRET_ACCESS_KEY")}, os.Getenv("DOCKTRINE_STORAGE_S3_CAN")
}

// bucket makes a new one on the stand-in.
func bucket(t *testing.T, place storage.S3Place, keys storage.S3Keys, can storage.Provides, lock bool) *storage.S3 {
	t.Helper()
	place.Bucket = "test-" + strings.ToLower(rand.Text())
	s, err := storage.NewS3(place, keys, can)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MakeBucket(t.Context(), lock); err != nil {
		t.Fatal(err)
	}
	return s
}

func canDo(p storage.Provides) string {
	var can []string
	for _, f := range []storage.Feature{storage.Ranges, storage.Large, storage.Links, storage.PutNew, storage.Versions, storage.Lock} {
		if p.Has(f) {
			can = append(can, string(f))
		}
	}
	return strings.Join(can, " ")
}

// The suite on a real server, with what Try finds there.
func TestS3StandIn(t *testing.T) {
	place, keys, want := standIn(t)
	can, err := bucket(t, place, keys, storage.Provides{}, false).Try(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := canDo(can); got != want {
		t.Errorf("it can do %q, not %q", got, want)
	}
	for what, wrap := range map[string]func(storage.Store) storage.Store{
		"plain":     func(s storage.Store) storage.Store { return s },
		"encrypted": func(s storage.Store) storage.Store { return storage.EncryptAll(s, oneKey()) },
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			storagetest.Run(t, func(t *testing.T) storage.Store { return wrap(bucket(t, place, keys, can, false)) })
		})
	}
}

// Versions and locks are turned on for a bucket.
func TestS3StandInVersions(t *testing.T) {
	place, keys, want := standIn(t)
	if os.Getenv("DOCKTRINE_STORAGE_S3_LOCKS") == "" {
		t.Skip("DOCKTRINE_STORAGE_S3_LOCKS isn't set")
	}
	for _, lock := range []bool{false, true} {
		t.Run(fmt.Sprintf("locks %v", lock), func(t *testing.T) {
			t.Parallel()
			s := bucket(t, place, keys, storage.Provides{}, lock)
			if !lock {
				if err := s.KeepVersions(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			can, err := s.Try(t.Context())
			expect := want + " versions"
			if lock {
				expect += " lock"
			}
			if got := canDo(can); err != nil || got != expect {
				t.Errorf("it can do %q, not %q: %v", got, expect, err)
			}
		})
	}
}

// What a killed Docktrine left is found again.
func TestS3StandInSweep(t *testing.T) {
	place, keys, _ := standIn(t)
	place.Prefix = "docktrine/main"
	s := bucket(t, place, keys, everything, false)
	for _, name := range []string{"a/1", "a/2"} {
		id, err := s.NewUpload(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		if name == "a/1" {
			if _, err := s.PutPart(t.Context(), name, id, 1, 1, strings.NewReader("x")); err != nil {
				t.Fatal(err)
			}
		}
	}
	if n, err := s.Sweep(t.Context(), time.Now().Add(-time.Hour)); n != 0 || err != nil {
		t.Errorf("new ones: %d, %v", n, err)
	}
	if n, err := s.Sweep(t.Context(), time.Now().Add(time.Hour)); n != 2 || err != nil {
		t.Errorf("old ones: %d, %v", n, err)
	}
}

// Wrong keys and a bucket that isn't there are refused, never "not found".
func TestS3StandInRefusals(t *testing.T) {
	place, keys, _ := standIn(t)
	refusals(t, place, keys, os.Getenv("DOCKTRINE_STORAGE_S3_MAKES_BUCKETS") != "")
}

func TestS3Refusals(t *testing.T) {
	f := storagetest.NewS3(t)
	refusals(t, f.Place(""), f.Keys, false)
}

// makesBuckets: writing to a bucket that isn't there makes it, as SeaweedFS
// does for a key that may do everything.
func refusals(t *testing.T, place storage.S3Place, keys storage.S3Keys, makesBuckets bool) {
	place.Bucket = "not-there"
	for what, c := range map[string]struct {
		keys storage.S3Keys
		says string
	}{
		"bucket":     {keys, "has no bucket not-there"},
		"secret key": {storage.S3Keys{AccessKey: keys.AccessKey, SecretKey: "wrong"}, ""},
		"access key": {storage.S3Keys{AccessKey: "wrong", SecretKey: keys.SecretKey}, ""},
	} {
		s, err := storage.NewS3(place, c.keys, everything)
		if err != nil {
			t.Fatal(err)
		}
		_, statErr := s.Stat(t.Context(), "a")
		_, _, getErr := s.Get(t.Context(), "a", 0, storage.End)
		_, _, partErr := s.Get(t.Context(), "a", 5, 5)
		_, _, listErr := s.List(t.Context(), "", "")
		_, sweepErr := s.Sweep(t.Context(), time.Now())
		errs := map[string]error{"Stat": statErr, "Get": getErr, "Get a part": partErr, "List": listErr, "Sweep": sweepErr}
		if what != "bucket" || !makesBuckets {
			errs["Put"] = s.Put(t.Context(), "a", 1, strings.NewReader("x"))
			errs["PutNew"] = s.PutNew(t.Context(), "a", 1, strings.NewReader("x"))
			errs["Delete"] = s.Delete(t.Context(), "a")
			_, errs["Try"] = s.Try(t.Context())
		}
		for call, err := range errs {
			if err == nil || errors.Is(err, storage.ErrNotFound) || errors.Is(err, storage.ErrExists) || !strings.Contains(err.Error(), c.says) {
				t.Errorf("wrong %s, %s: %v", what, call, err)
			} else if strings.Contains(err.Error(), keys.SecretKey) {
				t.Errorf("wrong %s, %s: the secret key is in the error", what, call)
			}
			if call == "Put" {
				t.Logf("wrong %s: %v", what, err)
			}
		}
	}
}

// The examples of Amazon's documentation.
func TestS3Signature(t *testing.T) {
	s, err := storage.NewS3(storage.S3Place{Endpoint: "https://s3.amazonaws.com", Region: "us-east-1", Bucket: "examplebucket"},
		storage.S3Keys{AccessKey: "AKIAIOSFODNN7EXAMPLE", SecretKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"}, everything)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	link := s.LinkAt("GET", "test.txt", 24*time.Hour, at)
	if !strings.HasPrefix(link, "https://examplebucket.s3.amazonaws.com/test.txt?") ||
		!strings.HasSuffix(link, "&X-Amz-Signature=aeeed9bbccd4d02ee5c0109b86d86835f995330da4c265957d157751f604d404") {
		t.Errorf("the link is %s", link)
	}
	empty := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	for _, c := range []struct{ address, name, value, want string }{
		{"https://examplebucket.s3.amazonaws.com/test.txt", "Range", "bytes=0-9", "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"},
		{"https://examplebucket.s3.amazonaws.com/?max-keys=2&prefix=J", "", "", "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7"},
	} {
		req, _ := http.NewRequest("GET", c.address, nil)
		if c.name != "" {
			req.Header.Set(c.name, c.value)
		}
		s.SignAt(req, empty, at)
		if got := req.Header.Get("Authorization"); !strings.HasSuffix(got, "Signature="+c.want) {
			t.Errorf("%s: %s", c.address, got)
		}
	}
}

func TestS3Settings(t *testing.T) {
	good := storage.S3Place{Endpoint: "https://s3.example.com:8443/", Region: "eu-1", Bucket: "b.c-d", Prefix: "docktrine/main"}
	keys := storage.S3Keys{AccessKey: "a", SecretKey: "b"}
	if _, err := storage.NewS3(good, keys, everything); err != nil {
		t.Error(err)
	}
	for what, change := range map[string]func(*storage.S3Place, *storage.S3Keys){
		"no address":           func(p *storage.S3Place, _ *storage.S3Keys) { p.Endpoint = "" },
		"no scheme":            func(p *storage.S3Place, _ *storage.S3Keys) { p.Endpoint = "s3.example.com" },
		"another scheme":       func(p *storage.S3Place, _ *storage.S3Keys) { p.Endpoint = "file://s3.example.com" },
		"the bucket in it":     func(p *storage.S3Place, _ *storage.S3Keys) { p.Endpoint = "https://s3.example.com/b" },
		"a user in it":         func(p *storage.S3Place, _ *storage.S3Keys) { p.Endpoint = "https://u:p@s3.example.com" },
		"a query in it":        func(p *storage.S3Place, _ *storage.S3Keys) { p.Endpoint = "https://s3.example.com?x" },
		"no region":            func(p *storage.S3Place, _ *storage.S3Keys) { p.Region = "" },
		"a line in the region": func(p *storage.S3Place, _ *storage.S3Keys) { p.Region = "a\nb" },
		"no bucket":            func(p *storage.S3Place, _ *storage.S3Keys) { p.Bucket = "" },
		"a path as bucket":     func(p *storage.S3Place, _ *storage.S3Keys) { p.Bucket = "../other" },
		"a folder with ..":     func(p *storage.S3Place, _ *storage.S3Keys) { p.Prefix = "a/../b" },
		"a folder with /":      func(p *storage.S3Place, _ *storage.S3Keys) { p.Prefix = "/a" },
		"no access key":        func(_ *storage.S3Place, k *storage.S3Keys) { k.AccessKey = "" },
		"a line in a key":      func(_ *storage.S3Place, k *storage.S3Keys) { k.SecretKey = "a\nb" },
		"no certificate":       func(p *storage.S3Place, _ *storage.S3Keys) { p.CACert = "hello" },
	} {
		p, k := good, keys
		change(&p, &k)
		if _, err := storage.NewS3(p, k, everything); err == nil {
			t.Errorf("%s is taken", what)
		}
	}
}

// Objects are below the folder, and what others have around it and in it is
// left alone.
func TestS3Folder(t *testing.T) {
	f := storagetest.NewS3(t)
	others := []string{"docktrine", "docktrine/", "docktrine/.hidden", "docktrine/a b", "docktrine/a/", "docktrine/line\nbreak\x01", "docktrine2/x", "x"}
	for _, name := range others {
		f.Set(name, []byte("theirs"))
	}
	// More than a page of them, before and after the one that is wanted
	for i := range 1500 {
		f.Set(fmt.Sprintf("docktrine/b b/%d", i), nil)
	}
	s := newS3(t, f, "docktrine")
	for _, name := range []string{"a/1", "z"} {
		if err := s.Put(t.Context(), name, 1, strings.NewReader("x")); err != nil {
			t.Fatal(err)
		}
	}
	got := []string{}
	for o, err := range storage.All(t.Context(), s, "") {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, o.Name)
	}
	if strings.Join(got, " ") != "a/1 z" {
		t.Errorf("listed %q", got)
	}
	if err := s.Delete(t.Context(), got...); err != nil {
		t.Fatal(err)
	}
	if left := f.Names(); len(left) != len(others)+1500 {
		t.Errorf("%d are left, not %d", len(left), len(others)+1500)
	}
}

func TestS3Sweep(t *testing.T) {
	f := storagetest.NewS3(t)
	s, other := newS3(t, f, "docktrine"), newS3(t, f, "docktrine2")
	begin := func(s *storage.S3, name string, parts int) {
		id, err := s.NewUpload(t.Context(), name)
		for n := 1; n <= parts && err == nil; n++ {
			_, err = s.PutPart(t.Context(), name, id, n, 1, strings.NewReader("x"))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	begin(s, "a", 0)
	begin(s, "a", 5)
	begin(s, "b", 3)
	begin(other, "a", 1)
	day := time.Now().Add(-24 * time.Hour)
	f.Age(48*time.Hour, false)
	if n, err := s.Sweep(t.Context(), day); n != 1 || err != nil {
		t.Errorf("those without a new part: %d, %v, want 1", n, err)
	}
	f.Age(48*time.Hour, true)
	if n, err := s.Sweep(t.Context(), day); n != 2 || err != nil {
		t.Errorf("the others: %d, %v, want 2", n, err)
	}
	if n := f.Uploads(); n != 1 {
		t.Errorf("%d are left, and only another folder's should be", n)
	}
}

func TestS3LeavesNoUploads(t *testing.T) {
	f := storagetest.NewS3(t)
	s := newS3(t, f, "")
	size := int64(storage.S3Part + 10)
	for what, c := range map[string]struct {
		size int64
		data io.Reader
		want error
	}{
		"too short": {size + 1, bytes.NewReader(make([]byte, size)), storage.ErrSize},
		"too long":  {size - 1, bytes.NewReader(make([]byte, size)), storage.ErrSize},
		"broken":    {size, io.MultiReader(bytes.NewReader(make([]byte, size-1)), errReader{}), io.ErrUnexpectedEOF},
	} {
		if err := s.Put(t.Context(), "a", c.size, c.data); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", what, err, c.want)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	f.Before(func(_ http.ResponseWriter, r *http.Request) bool {
		if r.URL.Query().Get("partNumber") == "2" {
			cancel()
		}
		return false
	})
	if err := s.Put(ctx, "a", size, bytes.NewReader(make([]byte, size))); !errors.Is(err, context.Canceled) {
		t.Errorf("called off: %v", err)
	}
	if f.Uploads() != 0 || len(f.Names()) != 0 {
		t.Errorf("%d uploads and %q are left", f.Uploads(), f.Names())
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

// A server that has trouble now and then, in every way it can.
func TestS3TriesAgain(t *testing.T) {
	for what, trouble := range map[string]func(http.ResponseWriter, *http.Request){
		"500":     func(w http.ResponseWriter, _ *http.Request) { storagetest.Fail(w, 500, "InternalError") },
		"503":     func(w http.ResponseWriter, _ *http.Request) { storagetest.Fail(w, 503, "SlowDown") },
		"429":     func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(429) },
		"hung up": func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"hung up in the middle": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "1000")
			w.WriteHeader(500)
			w.Write([]byte("<Err"))
			panic(http.ErrAbortHandler)
		},
	} {
		t.Run(what, func(t *testing.T) {
			f := storagetest.NewS3(t)
			s := newS3(t, f, "")
			var n atomic.Int32
			f.Before(func(w http.ResponseWriter, r *http.Request) bool {
				// Two of three
				if n.Add(1)%3 != 0 {
					io.Copy(io.Discard, r.Body)
					trouble(w, r)
				}
				return n.Load()%3 != 0
			})
			size := int64(storage.S3Part + 1000)
			want := make([]byte, size)
			rand.Read(want)
			if err := s.Put(t.Context(), "a/large", size, bytes.NewReader(want)); err != nil {
				t.Fatal(err)
			}
			if err := s.Put(t.Context(), "a/small", 5, strings.NewReader("small")); err != nil {
				t.Fatal(err)
			}
			r, _, err := s.Get(t.Context(), "a/large", 0, storage.End)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := io.ReadAll(r); err != nil || !bytes.Equal(got, want) {
				t.Errorf("read %d bytes, %v", len(got), err)
			}
			if objects, _, err := s.List(t.Context(), "", ""); err != nil || len(objects) != 2 {
				t.Errorf("List: %v, %v", objects, err)
			}
			if _, err := s.Stat(t.Context(), "b"); !errors.Is(err, storage.ErrNotFound) {
				t.Errorf("Stat: %v", err)
			}
			if err := s.Delete(t.Context(), "a/large", "a/small"); err != nil {
				t.Error(err)
			}
		})
	}
}

// When the answer to "only if it isn't there" is lost, nobody may be told
// that someone else was first.
func TestS3PutNewAnswerLost(t *testing.T) {
	f := storagetest.NewS3(t)
	s := newS3(t, f, "")
	f.Before(func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPut {
			return false
		}
		b, _ := io.ReadAll(r.Body)
		f.Set("a", b)
		panic(http.ErrAbortHandler)
	})
	if err := s.PutNew(t.Context(), "a", 1, strings.NewReader("x")); err == nil || errors.Is(err, storage.ErrExists) {
		t.Errorf("PutNew: %v", err)
	}
}

// A server that is killed while it puts an object together, and then says that
// all is well.
func TestS3FinishedTwice(t *testing.T) {
	for what, c := range map[string]struct {
		there string
		ok    bool
	}{"nothing": {"", false}, "another object": {"old", false}, "the object": {"new", true}} {
		t.Run(what, func(t *testing.T) {
			f := storagetest.NewS3(t)
			s := newS3(t, f, "")
			data := make([]byte, storage.S3Part+1)
			switch c.there {
			case "old":
				f.Set("a", []byte("old"))
			case "new":
				f.Set("a", data)
			}
			tries := 0
			f.Before(func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method != http.MethodPost || !r.URL.Query().Has("uploadId") {
					return false
				}
				if tries++; tries == 1 {
					panic(http.ErrAbortHandler)
				}
				fmt.Fprintf(w, "<CompleteMultipartUploadResult><ETag>&#34;%x&#34;</ETag></CompleteMultipartUploadResult>", md5.Sum(data))
				return true
			})
			if err := s.Put(t.Context(), "a", int64(len(data)), bytes.NewReader(data)); (err == nil) != c.ok || tries != 2 {
				t.Errorf("after %d tries: %v", tries, err)
			}
		})
	}
}

// A server that takes the request and then says nothing, or stops in the
// middle of an object.
func TestS3Stalls(t *testing.T) {
	f := storagetest.NewS3(t)
	s := newS3(t, f, "")
	s.Hurry(time.Millisecond, 200*time.Millisecond)
	f.Set("a", []byte("x"))
	f.Before(func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/bucket/half" {
			w.Header().Set("Content-Length", "1000")
			w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
			w.Write(make([]byte, 500))
			w.(http.Flusher).Flush()
		}
		io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
		return true
	})
	_, statErr := s.Stat(t.Context(), "a")
	_, _, getErr := s.Get(t.Context(), "a", 0, storage.End)
	for what, err := range map[string]error{
		"Stat": statErr, "Get": getErr, "Put": s.Put(t.Context(), "b", 1, strings.NewReader("x")), "Delete": s.Delete(t.Context(), "a"),
	} {
		if err == nil || errors.Is(err, storage.ErrNotFound) || !strings.Contains(err.Error(), "doesn't answer") {
			t.Errorf("%s: %v", what, err)
		}
	}
	r, _, err := s.Get(t.Context(), "half", 0, storage.End)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	// Who reads may take their time
	io.ReadFull(r, make([]byte, 100))
	time.Sleep(400 * time.Millisecond)
	if b, err := io.ReadAll(r); err == nil || len(b) != 400 {
		t.Errorf("%d bytes and %v", len(b), err)
	}
}

// Half an object is an error, never a short object.
func TestS3CutShort(t *testing.T) {
	f := storagetest.NewS3(t)
	s := newS3(t, f, "")
	f.Before(func(w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("Content-Length", "1000")
		w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
		w.Write(make([]byte, 500))
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	})
	r, _, err := s.Get(t.Context(), "a", 0, storage.End)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if b, err := io.ReadAll(r); err == nil || len(b) > 500 {
		t.Errorf("%d bytes and %v", len(b), err)
	}
}

// Answers that aren't what was asked for.
func TestS3WrongAnswers(t *testing.T) {
	f := storagetest.NewS3(t)
	s := newS3(t, f, "")
	say := func(status int, header, text string) {
		f.Before(func(w http.ResponseWriter, r *http.Request) bool {
			io.Copy(io.Discard, r.Body)
			if name, value, ok := strings.Cut(header, ": "); ok {
				w.Header().Set(name, value)
			}
			w.WriteHeader(status)
			if r.Method != http.MethodHead {
				io.WriteString(w, text)
			}
			return true
		})
	}
	bad := func(what string, err error) {
		t.Helper()
		if err == nil || errors.Is(err, storage.ErrNotFound) {
			t.Errorf("%s: %v", what, err)
		}
	}
	// A proxy in front, say
	say(404, "", "<html>not here</html>")
	_, err := s.Stat(t.Context(), "a")
	bad("Stat of a web page", err)
	_, _, err = s.Get(t.Context(), "a", 0, storage.End)
	bad("Get of a web page", err)
	bad("Delete of a web page", s.Delete(t.Context(), "a"))

	say(200, "", "<html>log in first</html>")
	_, _, err = s.List(t.Context(), "", "")
	bad("List of a web page", err)
	_, _, err = s.Get(t.Context(), "a", 0, storage.End)
	bad("Get without a date", err)
	_, err = s.NewUpload(t.Context(), "a")
	bad("NewUpload of a web page", err)
	bad("Put to a web page", s.Put(t.Context(), "a", 1, strings.NewReader("x")))
	bad("Finish on a web page", s.Finish(t.Context(), "a", "id", []storage.Part{{Number: 1, Size: 1, ETag: "x"}}))

	// Away to another address, which gets nothing
	var followed atomic.Bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed.Store(true) }))
	defer elsewhere.Close()
	say(307, "Location: "+elsewhere.URL, "<Error><Code>TemporaryRedirect</Code></Error>")
	err = s.Put(t.Context(), "a", 1, strings.NewReader("x"))
	bad("Put with a redirect", err)
	if followed.Load() || !strings.Contains(err.Error(), "region") {
		t.Errorf("followed %v, %v", followed.Load(), err)
	}

	// 200, and then it didn't work out
	say(200, "", "\n\n<?xml version=\"1.0\"?><Error><Code>InvalidPart</Code></Error>")
	bad("Finish", s.Finish(t.Context(), "a", "id", []storage.Part{{Number: 1, Size: 1, ETag: "x"}}))

	for what, text := range map[string]string{
		"out of order":     "<ListBucketResult><Contents><Key>b</Key></Contents><Contents><Key>a</Key></Contents></ListBucketResult>",
		"before the start": "<ListBucketResult><Contents><Key>0</Key></Contents></ListBucketResult>",
		"more, and none":   "<ListBucketResult><IsTruncated>true</IsTruncated></ListBucketResult>",
	} {
		say(200, "", text)
		_, _, err = s.List(t.Context(), "", "1")
		bad("List "+what, err)
	}
	for what, header := range map[string]string{
		"another part": "Content-Range: bytes 0-4/9", "no range": "X: y", "more than it says": "Content-Range: bytes 2-9/10",
	} {
		say(206, header, "12345")
		_, _, err = s.Get(t.Context(), "a", 2, 7)
		bad("Get a part, and it's "+what, err)
	}
}

func TestS3Address(t *testing.T) {
	try := func(endpoint, says string) {
		t.Helper()
		s, err := storage.NewS3(storage.S3Place{Endpoint: endpoint, Region: "r", Bucket: "bucket"}, storage.S3Keys{AccessKey: "a", SecretKey: "b"}, everything)
		if err != nil {
			t.Fatal(err)
		}
		s.Hurry(time.Millisecond, time.Second)
		if _, err := s.Try(t.Context()); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v, want %q", endpoint, err, says)
		}
	}
	try("http://169.254.169.254", "link-local")
	try("http://[::ffff:169.254.169.254]", "link-local")
	try("http://127.0.0.1:1", "refuses the connection")
	try("https://s3.invalid", "can't be found")
	try(strings.Replace(storagetest.NewS3(t).URL, "http:", "https:", 1), "doesn't speak HTTPS")
	secure := httptest.NewTLSServer(http.NotFoundHandler())
	defer secure.Close()
	try(secure.URL, "isn't trusted")
}

func TestS3Try(t *testing.T) {
	for _, c := range []struct {
		lies []storage.Feature
		want string
	}{
		{nil, "ranges large links put_new"},
		// It says yes and overwrites
		{[]storage.Feature{storage.PutNew}, "ranges large links"},
		{[]storage.Feature{storage.Ranges}, "large links put_new"},
		// Links that are good for everything and never run out
		{[]storage.Feature{storage.Links}, "ranges large put_new"},
	} {
		t.Run(c.want, func(t *testing.T) {
			t.Parallel()
			f := storagetest.NewS3(t, c.lies...)
			f.Set("docktrine/check", []byte("theirs"))
			s, err := storage.NewS3(f.Place("docktrine"), f.Keys, storage.Provides{})
			if err != nil {
				t.Fatal(err)
			}
			can, err := s.Try(t.Context())
			if got := canDo(can); err != nil || got != c.want {
				t.Errorf("it can do %q, not %q: %v", got, c.want, err)
			}
			if f.Uploads() != 0 || len(f.Names()) != 1 {
				t.Errorf("it left %d uploads and %q", f.Uploads(), f.Names())
			}
		})
	}
}

// What a server refuses is a no; one that goes away in the middle isn't.
func TestS3TryParts(t *testing.T) {
	f := storagetest.NewS3(t)
	s := newS3(t, f, "")
	status := 501
	f.Before(func(w http.ResponseWriter, r *http.Request) bool {
		if !r.URL.Query().Has("uploads") || r.Method != http.MethodPost {
			return false
		}
		storagetest.Fail(w, status, "NotImplemented")
		return true
	})
	can, err := s.Try(t.Context())
	if got := canDo(can); err != nil || got != "ranges links" {
		t.Errorf("without uploads in parts it can do %q: %v", got, err)
	}
	status = 503
	if can, err := s.Try(t.Context()); err == nil {
		t.Errorf("while it's away it can do %q", canDo(can))
	}
	if len(f.Names()) != 0 {
		t.Errorf("it left %q", f.Names())
	}
}

// What the server wasn't seen to do isn't asked of it.
func TestS3NotProvided(t *testing.T) {
	f := storagetest.NewS3(t, storage.PutNew)
	s, err := storage.NewS3(f.Place(""), f.Keys, storage.Provides{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutNew(t.Context(), "a", 1, strings.NewReader("x")); err == nil || len(f.Names()) > 0 {
		t.Errorf("PutNew: %v", err)
	}
	if _, err := s.Link("a", "GET", time.Hour); err == nil {
		t.Error("there is a link")
	}
	if _, err := s.LinkPart("a", "id", 1, time.Hour); err == nil {
		t.Error("there is a link for a part")
	}
}

// A node has only links, and sends checksums that they don't name.
func TestS3StandInLinkSender(t *testing.T) {
	place, keys, _ := standIn(t)
	linkSender(t, bucket(t, place, keys, everything, false), place.CACert)
}

func TestS3LinkSender(t *testing.T) {
	f := storagetest.NewSecureS3(t)
	s, err := storage.NewS3(f.Place("p"), f.Keys, everything)
	if err != nil {
		t.Fatal(err)
	}
	linkSender(t, s, f.Place("").CACert)
}

func linkSender(t *testing.T, s storage.Uploader, ca string) {
	sender, err := storage.NewLinkSender(ca)
	if err != nil {
		t.Fatal(err)
	}
	const name = "sent/by-link"
	id, err := s.NewUpload(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	var parts []storage.Part
	for i, data := range [][]byte{bytes.Repeat([]byte("a"), storage.MinPart), []byte("b")} {
		link, err := s.LinkPart(name, id, i+1, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		etag, err := sender.Put(t.Context(), link, data)
		if err != nil {
			t.Fatal(err)
		}
		parts = append(parts, storage.Part{Number: i + 1, Size: int64(len(data)), ETag: etag})
		// It's for this part only
		other := strings.Replace(link, fmt.Sprintf("partNumber=%d", i+1), "partNumber=9", 1)
		if _, err := sender.Put(t.Context(), other, data); err == nil {
			t.Error("the link of one part wrote another")
		} else if strings.Contains(err.Error(), "Signature=") {
			t.Errorf("the error has the link in it: %v", err)
		}
	}
	there, err := s.Parts(t.Context(), name, id)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range there {
		if i >= len(parts) || p.Size != parts[i].Size || strings.Trim(p.ETag, `"`) != strings.Trim(parts[i].ETag, `"`) {
			t.Errorf("part %d: %+v, sent as %+v", i+1, p, parts)
		}
	}
	if err := s.Finish(t.Context(), name, id, parts); err != nil {
		t.Fatal(err)
	}
}
