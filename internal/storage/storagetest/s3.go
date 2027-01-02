package storagetest

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/storage"
)

// S3 is a small S3 server in memory with one bucket, for tests that need one
// without Docker, or one that misbehaves. It checks signatures. How real ones
// behave is for the tests against them: see docs/development.md.
type S3 struct {
	*httptest.Server
	Keys storage.S3Keys

	mu      sync.Mutex
	objects map[string]stored
	uploads map[string]*upload
	next    int
	// Before is asked first about each request, and answers it if it says so
	before func(http.ResponseWriter, *http.Request) bool
	// Lies are what it says yes to and doesn't do
	lies map[storage.Feature]bool
}

type stored struct {
	data     []byte
	modified time.Time
}

type upload struct {
	key   string
	begun time.Time
	parts map[int]stored
}

const (
	bucket = "bucket"
	region = "test-1"
)

// NewS3 starts one. It can do everything but versions and locks.
func NewS3(t testing.TB, lies ...storage.Feature) *S3 { return newS3(t, httptest.NewServer, lies) }

// NewSecureS3 is NewS3 with HTTPS and a private certificate, which Place has.
func NewSecureS3(t testing.TB, lies ...storage.Feature) *S3 {
	return newS3(t, httptest.NewTLSServer, lies)
}

// NewS3For is NewSecureS3 on every address of this machine, and says that it's
// at ip: for containers, which can't reach 127.0.0.1.
func NewS3For(t testing.TB, ip string, lies ...storage.Feature) *S3 {
	at := net.ParseIP(ip)
	if at == nil {
		t.Fatalf("not an address: %q", ip)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	is := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, IPAddresses: []net.IP{at, net.IPv4(127, 0, 0, 1)}}
	der, err := x509.CreateCertificate(rand.Reader, is, is, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	f := newS3(t, func(h http.Handler) *httptest.Server {
		s := httptest.NewUnstartedServer(h)
		s.Listener.Close()
		if s.Listener, err = net.Listen("tcp", ":0"); err != nil {
			t.Fatal(err)
		}
		s.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
		s.StartTLS()
		return s
	}, lies)
	f.URL = fmt.Sprintf("https://%s:%d", ip, f.Listener.Addr().(*net.TCPAddr).Port)
	return f
}

func newS3(t testing.TB, start func(http.Handler) *httptest.Server, lies []storage.Feature) *S3 {
	f := &S3{
		Keys:    storage.S3Keys{AccessKey: "AKTEST", SecretKey: "secret/key+test"},
		objects: map[string]stored{}, uploads: map[string]*upload{}, lies: map[storage.Feature]bool{},
	}
	for _, l := range lies {
		f.lies[l] = true
	}
	f.Server = start(f)
	t.Cleanup(func() {
		f.CloseClientConnections()
		f.Close()
	})
	return f
}

// Place is where its bucket is.
func (f *S3) Place(prefix string) storage.S3Place {
	p := storage.S3Place{Endpoint: f.URL, Region: region, Bucket: bucket, Prefix: prefix}
	if c := f.Certificate(); c != nil {
		p.CACert = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw}))
	}
	return p
}

// Before is asked about each request from now on, and answers it itself when
// it returns true.
func (f *S3) Before(do func(http.ResponseWriter, *http.Request) bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.before = do
}

// Names is every object in it, whoever put it there.
func (f *S3) Names() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(maps.Keys(f.objects))
}

// Set puts an object in it past every check.
func (f *S3) Set(name string, data []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[name] = stored{data, time.Now()}
}

// Data is what an object holds, as it's stored.
func (f *S3) Data(name string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.objects[name].data
}

// Remove takes an object away.
func (f *S3) Remove(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.objects, name)
}

// Uploads is how many aren't finished.
func (f *S3) Uploads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.uploads)
}

// Age makes all that is unfinished older.
func (f *S3) Age(by time.Duration, partsToo bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, u := range f.uploads {
		u.begun = u.begun.Add(-by)
		for n, p := range u.parts {
			if partsToo {
				p.modified = p.modified.Add(-by)
				u.parts[n] = p
			}
		}
	}
}

// Fail answers with an error as S3 does.
func Fail(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, "<?xml version=\"1.0\"?>\n<Error><Code>%s</Code><Message>m</Message></Error>", code)
}

func (f *S3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	before := f.before
	f.mu.Unlock()
	if before != nil && before(w, r) {
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	if code := f.check(r, body); code != "" {
		Fail(w, 403, code)
		return
	}
	name, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if name != bucket {
		Fail(w, 404, "NoSuchBucket")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	q := r.URL.Query()
	switch {
	case key == "" && r.Method == http.MethodGet && q.Has("uploads"):
		f.listUploads(w, q)
	case key == "" && r.Method == http.MethodGet && q.Get("list-type") == "2":
		f.list(w, q)
	case key == "":
		Fail(w, 501, "NotImplemented")
	case q.Has("uploads") && r.Method == http.MethodPost:
		f.next++
		// It has to be escaped in a query
		id := fmt.Sprintf("up/load+%d ==", f.next)
		f.uploads[id] = &upload{key: key, begun: time.Now(), parts: map[int]stored{}}
		answer(w, struct {
			XMLName  xml.Name `xml:"InitiateMultipartUploadResult"`
			UploadId string
		}{UploadId: id})
	case q.Has("uploadId"):
		f.upload(w, r, q, key, body)
	case r.Method == http.MethodPut:
		if f.taken(r, key) {
			Fail(w, 412, "PreconditionFailed")
			return
		}
		f.objects[key] = stored{body, time.Now()}
		w.Header().Set("ETag", etag(body))
	case r.Method == http.MethodDelete:
		delete(f.objects, key)
		w.WriteHeader(204)
	case r.Method == http.MethodGet, r.Method == http.MethodHead:
		o, ok := f.objects[key]
		if !ok {
			Fail(w, 404, "NoSuchKey")
			return
		}
		if f.lies[storage.Ranges] {
			r.Header.Del("Range")
		}
		w.Header().Set("ETag", etag(o.data))
		http.ServeContent(w, r, "", o.modified, bytes.NewReader(o.data))
	default:
		Fail(w, 405, "MethodNotAllowed")
	}
}

func (f *S3) taken(r *http.Request, key string) bool {
	_, there := f.objects[key]
	return there && r.Header.Get("If-None-Match") == "*" && !f.lies[storage.PutNew]
}

func (f *S3) upload(w http.ResponseWriter, r *http.Request, q url.Values, key string, body []byte) {
	u := f.uploads[q.Get("uploadId")]
	if u == nil || u.key != key {
		Fail(w, 404, "NoSuchUpload")
		return
	}
	switch r.Method {
	case http.MethodPut:
		n, _ := strconv.Atoi(q.Get("partNumber"))
		u.parts[n] = stored{body, time.Now()}
		w.Header().Set("ETag", etag(body))
	case http.MethodGet:
		type part struct {
			PartNumber   int
			Size         int
			ETag         string
			LastModified time.Time
		}
		var l struct {
			XMLName     xml.Name `xml:"ListPartsResult"`
			IsTruncated bool
			Part        []part
		}
		after, _ := strconv.Atoi(q.Get("part-number-marker"))
		for _, n := range slices.Sorted(maps.Keys(u.parts)) {
			// Two to a page, so that there are some
			if n > after && len(l.Part) == 2 {
				l.IsTruncated = true
			} else if n > after {
				l.Part = append(l.Part, part{n, len(u.parts[n].data), etag(u.parts[n].data), u.parts[n].modified.UTC()})
			}
		}
		answer(w, l)
	case http.MethodDelete:
		delete(f.uploads, q.Get("uploadId"))
		w.WriteHeader(204)
	case http.MethodPost:
		var list struct {
			Part []struct {
				PartNumber int
				ETag       string
			}
		}
		xml.Unmarshal(body, &list)
		var whole []byte
		for i, p := range list.Part {
			got, ok := u.parts[p.PartNumber]
			if !ok || etag(got.data) != p.ETag {
				Fail(w, 400, "InvalidPart")
				return
			}
			if i < len(list.Part)-1 && len(got.data) < storage.MinPart {
				Fail(w, 400, "EntityTooSmall")
				return
			}
			whole = append(whole, got.data...)
		}
		if f.taken(r, key) {
			Fail(w, 412, "PreconditionFailed")
			return
		}
		f.objects[key] = stored{whole, time.Now()}
		delete(f.uploads, q.Get("uploadId"))
		answer(w, struct {
			XMLName xml.Name `xml:"CompleteMultipartUploadResult"`
			ETag    string
		}{ETag: etag(whole)})
	}
}

func (f *S3) list(w http.ResponseWriter, q url.Values) {
	type object struct {
		Key          string
		Size         int
		LastModified time.Time
	}
	l := struct {
		XMLName      xml.Name `xml:"ListBucketResult"`
		EncodingType string
		IsTruncated  bool
		Contents     []object
	}{EncodingType: "url"}
	most, _ := strconv.Atoi(q.Get("max-keys"))
	for _, name := range slices.Sorted(maps.Keys(f.objects)) {
		if !strings.HasPrefix(name, q.Get("prefix")) || name <= q.Get("start-after") {
			continue
		}
		if len(l.Contents) == most {
			l.IsTruncated = true
			break
		}
		l.Contents = append(l.Contents, object{url.QueryEscape(name), len(f.objects[name].data), f.objects[name].modified.UTC()})
	}
	answer(w, l)
}

// listUploads gives one at a time.
func (f *S3) listUploads(w http.ResponseWriter, q url.Values) {
	type item struct {
		Key, UploadId string
		Initiated     time.Time
	}
	l := struct {
		XMLName                           xml.Name `xml:"ListMultipartUploadsResult"`
		EncodingType                      string
		IsTruncated                       bool
		NextKeyMarker, NextUploadIdMarker string
		Upload                            []item
	}{EncodingType: "url"}
	at := func(key, id string) string { return key + "\x00" + id }
	ids := slices.SortedFunc(maps.Keys(f.uploads), func(a, b string) int {
		return strings.Compare(at(f.uploads[a].key, a), at(f.uploads[b].key, b))
	})
	for _, id := range ids {
		u := f.uploads[id]
		if !strings.HasPrefix(u.key, q.Get("prefix")) || at(u.key, id) <= at(q.Get("key-marker"), q.Get("upload-id-marker")) {
			continue
		}
		if len(l.Upload) == 1 {
			l.IsTruncated = true
			l.NextKeyMarker, l.NextUploadIdMarker = l.Upload[0].Key, l.Upload[0].UploadId
			break
		}
		l.Upload = append(l.Upload, item{url.QueryEscape(u.key), id, u.begun.UTC()})
	}
	answer(w, l)
}

func answer(w http.ResponseWriter, v any) {
	b, err := xml.Marshal(v)
	if err != nil {
		panic(err)
	}
	w.Header().Set("Content-Type", "application/xml")
	w.Write(append([]byte(xml.Header), b...))
}

func etag(b []byte) string { return fmt.Sprintf(`"%x"`, md5.Sum(b)) }

// check is what is wrong with a request's signature and sums, or empty. It is
// written apart from the one that signs.
func (f *S3) check(r *http.Request, body []byte) string {
	q := r.URL.Query()
	var credential, signed, signature, stamp, sum string
	if f.lies[storage.Links] && q.Has("X-Amz-Signature") {
		return ""
	}
	if q.Has("X-Amz-Signature") {
		credential, signed, signature = q.Get("X-Amz-Credential"), q.Get("X-Amz-SignedHeaders"), q.Get("X-Amz-Signature")
		stamp, sum = q.Get("X-Amz-Date"), "UNSIGNED-PAYLOAD"
		q.Del("X-Amz-Signature")
	} else {
		auth, ok := strings.CutPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ")
		if !ok {
			return "AccessDenied"
		}
		for field := range strings.SplitSeq(auth, ", ") {
			switch name, value, _ := strings.Cut(field, "="); name {
			case "Credential":
				credential = value
			case "SignedHeaders":
				signed = value
			case "Signature":
				signature = value
			}
		}
		stamp, sum = r.Header.Get("X-Amz-Date"), r.Header.Get("X-Amz-Content-Sha256")
		if fmt.Sprintf("%x", sha256.Sum256(body)) != sum {
			return "XAmzContentSHA256Mismatch"
		}
	}
	if want := r.Header.Get("Content-MD5"); want != "" {
		if got := md5.Sum(body); base64.StdEncoding.EncodeToString(got[:]) != want {
			return "BadDigest"
		}
	}
	at, err := time.Parse("20060102T150405Z", stamp)
	if err != nil || time.Until(at) > 15*time.Minute {
		return "AccessDenied"
	}
	lasts := 15 * time.Minute
	if q.Has("X-Amz-Expires") {
		n, _ := strconv.Atoi(q.Get("X-Amz-Expires"))
		lasts = time.Duration(n) * time.Second
	}
	if time.Since(at) > lasts {
		return "AccessDenied"
	}
	scope := at.Format("20060102") + "/" + region + "/s3/aws4_request"
	if credential != f.Keys.AccessKey+"/"+scope {
		return "InvalidAccessKeyId"
	}
	headers := ""
	for name := range strings.SplitSeq(signed, ";") {
		value := r.Header.Get(name)
		if name == "host" {
			value = r.Host
		}
		headers += name + ":" + value + "\n"
	}
	var pairs []string
	for name, values := range q {
		pairs = append(pairs, url.PathEscape(name)+"="+strings.NewReplacer("+", "%20", "%7E", "~").Replace(url.QueryEscape(values[0])))
	}
	slices.Sort(pairs)
	canonical := fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n%s", r.Method, r.URL.EscapedPath(), strings.Join(pairs, "&"), headers, signed, sum)
	mac := func(key []byte, text string) []byte {
		h := hmac.New(sha256.New, key)
		io.WriteString(h, text)
		return h.Sum(nil)
	}
	key := mac(mac(mac(mac([]byte("AWS4"+f.Keys.SecretKey), at.Format("20060102")), region), "s3"), "aws4_request")
	want := mac(key, fmt.Sprintf("AWS4-HMAC-SHA256\n%s\n%s\n%x", stamp, scope, sha256.Sum256([]byte(canonical))))
	if hex.EncodeToString(want) != signature {
		return "SignatureDoesNotMatch"
	}
	return ""
}
