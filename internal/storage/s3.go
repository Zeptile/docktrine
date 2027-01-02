package storage

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// S3Place is where a bucket is. It's kept as JSON with the destination.
type S3Place struct {
	// https://s3.example.com, or with a port
	Endpoint string `json:"endpoint"`
	Region   string `json:"region"`
	Bucket   string `json:"bucket"`
	// The folder in it that everything goes to, without slashes around it
	Prefix string `json:"prefix,omitempty"`
	// The certificate authority to trust instead of the public ones, as PEM
	CACert string `json:"ca_cert,omitempty"`
}

// S3Keys open it. They are only ever kept encrypted.
type S3Keys struct {
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key"`
}

// S3 keeps objects in a bucket of anything that speaks S3.
//
// Data goes out in pieces that are in memory as a whole, with their SHA-256 in
// the signature: so the server refuses one that changed on the way, one can be
// sent again, and the size is known to be right before the last one goes.
type S3 struct {
	place    S3Place
	keys     S3Keys
	provides Provides

	scheme, host, path string
	// The folder, with a slash behind it, or empty
	prefix string
	client *http.Client
	// s3Pause and s3Stall, except in tests
	pause, stall time.Duration
}

var (
	_ NewPutter = (*S3)(nil)
	_ Linker    = (*S3)(nil)
	_ Uploader  = (*S3)(nil)
)

const (
	// The pieces of a large object. They grow with objects over 80 GB, as
	// there can't be more than MaxParts
	s3Part = 8 << 20
	// How many objects are deleted at the same time
	s3Deletes   = 8
	longestLink = 7 * 24 * time.Hour
)

var (
	bucketPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{1,62}$`)
	hostPattern   = regexp.MustCompile(`^([A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?|[0-9A-Fa-f:.]+)$`)
	regionPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,40}$`)
	accessPattern = regexp.MustCompile(`^[\x21-\x7e]{1,256}$`)
)

// NewS3 uses a bucket, and connects to nothing yet. can is what Try found;
// what isn't in it is refused here, since the server may say yes to it and do
// something else.
func NewS3(place S3Place, keys S3Keys, can Provides) (*S3, error) {
	u, err := url.Parse(place.Endpoint)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || !hostPattern.MatchString(u.Hostname()) ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
		return nil, errors.New("the address has to be like https://s3.example.com, without the bucket")
	}
	switch {
	case !bucketPattern.MatchString(place.Bucket):
		return nil, errors.New("give the bucket's name, as the storage has it")
	case !regionPattern.MatchString(place.Region):
		return nil, errors.New("the region has to be like us-east-1")
	case place.Prefix != "" && (len(place.Prefix) > 200 || CheckName(place.Prefix) != nil):
		return nil, errors.New("the folder can have letters, digits, dots, dashes and slashes")
	case !accessPattern.MatchString(keys.AccessKey) || !accessPattern.MatchString(keys.SecretKey):
		return nil, errors.New("give the access key and the secret key, without spaces")
	}
	if place.CACert != "" {
		if place.CACert, err = CheckCA(place.CACert); err != nil {
			return nil, err
		}
	}
	s := &S3{
		place: place, keys: keys, provides: can,
		scheme: u.Scheme, host: strings.ToLower(u.Host), path: "/" + place.Bucket,
		client: s3Client(place.CACert), pause: s3Pause, stall: s3Stall,
	}
	if place.Prefix != "" {
		s.prefix = place.Prefix + "/"
	}
	// Amazon wants the bucket in the name, others mostly don't know that. Its
	// certificate doesn't cover names with more dots
	if strings.HasSuffix(u.Hostname(), ".amazonaws.com") && !strings.Contains(place.Bucket, ".") {
		s.host, s.path = place.Bucket+"."+s.host, ""
	}
	return s, nil
}

// CheckCA is the certificates of an authority, as PEM, without what else is
// around them.
func CheckCA(text string) (string, error) {
	block, rest := pem.Decode([]byte(text))
	if block == nil || block.Type != "CERTIFICATE" || len(text) > 64<<10 {
		return "", errors.New("the certificate has to be PEM, beginning with -----BEGIN CERTIFICATE-----")
	}
	clean := ""
	for ; block != nil; block, rest = pem.Decode(rest) {
		// No private key that came along
		if block.Type != "CERTIFICATE" {
			return "", fmt.Errorf("the certificate's file has more than certificates in it: %s", strings.ToLower(block.Type))
		}
		if _, err := x509.ParseCertificate(block.Bytes); err != nil {
			return "", fmt.Errorf("the certificate can't be read: %w", err)
		}
		clean += string(pem.EncodeToMemory(&pem.Block{Type: block.Type, Bytes: block.Bytes}))
	}
	return clean, nil
}

func (s *S3) Provides() Provides { return s.provides }

// key is an object's whole name in the bucket.
func (s *S3) key(name string) (string, error) {
	if err := CheckName(name); err != nil {
		return "", err
	}
	return s.prefix + name, nil
}

func (s *S3) Put(ctx context.Context, name string, size int64, data io.Reader) error {
	return s.put(ctx, name, size, data, false)
}

func (s *S3) PutNew(ctx context.Context, name string, size int64, data io.Reader) error {
	if !s.provides.PutNew {
		return errors.New("this storage can't write only if it isn't there")
	}
	return s.put(ctx, name, size, data, true)
}

func (s *S3) put(ctx context.Context, name string, size int64, data io.Reader, isNew bool) (err error) {
	key, err := s.key(name)
	if err != nil {
		return err
	}
	if size < 0 {
		return fmt.Errorf("%s: %w: %d", name, ErrSize, size)
	}
	defer func() {
		if err != nil {
			err = fmt.Errorf("writing %s: %w", name, err)
		}
	}()
	data = &reader{ctx: ctx, from: data}

	if size <= s3Part {
		body := make([]byte, size)
		if err := readAll(data, body, size); err != nil {
			return err
		}
		if err := atEnd(data, size); err != nil {
			return err
		}
		c := call{method: http.MethodPut, key: key, body: body}
		if isNew {
			c.once, c.header = true, map[string]string{"If-None-Match": "*"}
		}
		_, header, err := s.read(ctx, c)
		if err == nil && header.Get("ETag") == "" {
			err = fmt.Errorf("%s gives an answer that isn't S3's", s.host)
		}
		return taken(err)
	}

	upload, err := s.newUpload(ctx, key)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			// Also when ctx has ended. If it fails, Sweep finds the upload
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			s.giveUp(ctx, key, upload)
		}
	}()
	var parts []Part
	body := make([]byte, max(s3Part, (size+MaxParts-1)/MaxParts))
	for left := size; left > 0; left -= int64(len(body)) {
		body = body[:min(left, int64(len(body)))]
		if err := readAll(data, body, size); err != nil {
			return err
		}
		if left == int64(len(body)) {
			if err := atEnd(data, size); err != nil {
				return err
			}
		}
		p, err := s.putPart(ctx, key, upload, len(parts)+1, body)
		if err != nil {
			return err
		}
		parts = append(parts, p)
	}
	return s.finish(ctx, key, upload, parts, isNew)
}

// readAll fills b, which is a part of size bytes.
func readAll(data io.Reader, b []byte, size int64) error {
	for n := 0; n < len(b); {
		m, err := data.Read(b[n:])
		n += m
		if n == len(b) {
			return nil
		}
		if err == io.EOF {
			return fmt.Errorf("%w: less than %d bytes", ErrSize, size)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// taken is the answer to a write that wanted to be the first.
func taken(err error) error {
	var e *answerError
	if errors.As(err, &e) && e.status == http.StatusPreconditionFailed {
		return ErrExists
	}
	return err
}

func (s *S3) Get(ctx context.Context, name string, from, to int64) (io.ReadCloser, Object, error) {
	key, err := s.key(name)
	if err != nil {
		return nil, Object{}, err
	}
	whole := from == 0 && to == End
	if from < 0 || to != End && from >= to {
		// S3 has no way to ask for it
		if _, err := s.Stat(ctx, name); err != nil {
			return nil, Object{}, err
		}
		return nil, Object{}, fmt.Errorf("%s: %w", name, ErrRange)
	}
	c := call{method: http.MethodGet, key: key}
	if !whole {
		ask := fmt.Sprintf("bytes=%d-", from)
		if to != End {
			ask += strconv.FormatInt(to-1, 10)
		}
		c.header = map[string]string{"Range": ask}
	}
	resp, err := s.open(ctx, c)
	if err != nil {
		var e *answerError
		if isCode(err, "NoSuchKey") {
			err = ErrNotFound
		} else if errors.As(err, &e) && e.status == http.StatusRequestedRangeNotSatisfiable {
			err = ErrRange
		}
		return nil, Object{}, fmt.Errorf("reading %s: %w", name, err)
	}
	size, length := resp.ContentLength, resp.ContentLength
	if !whole {
		size, err = s.partOf(resp, from, to)
	}
	var o Object
	if err == nil {
		o, err = s.object(name, size, resp.Header)
	}
	if err != nil {
		resp.Body.Close()
		return nil, Object{}, fmt.Errorf("reading %s: %w", name, err)
	}
	return &part{Closer: resp.Body, data: resp.Body, left: length}, o, nil
}

var (
	errNoParts   = errors.New("the storage doesn't give parts of an object")
	contentRange = regexp.MustCompile(`^bytes (\d{1,18})-(\d{1,18})/(\d{1,18})$`)
)

// partOf checks that an answer is the part that was asked for, and returns
// the size of the whole object.
func (s *S3) partOf(resp *http.Response, from, to int64) (int64, error) {
	if resp.StatusCode != http.StatusPartialContent {
		// Some say so of an empty object
		if resp.ContentLength == 0 {
			return 0, ErrRange
		}
		return 0, errNoParts
	}
	m := contentRange.FindStringSubmatch(resp.Header.Get("Content-Range"))
	if m == nil {
		return 0, errNoParts
	}
	first, _ := strconv.ParseInt(m[1], 10, 64)
	last, _ := strconv.ParseInt(m[2], 10, 64)
	size, _ := strconv.ParseInt(m[3], 10, 64)
	if to == End || to > size {
		to = size
	}
	if first != from || last != to-1 || resp.ContentLength != to-from {
		return 0, errNoParts
	}
	return size, nil
}

func (s *S3) object(name string, size int64, header http.Header) (Object, error) {
	modified, err := http.ParseTime(header.Get("Last-Modified"))
	if err != nil || size < 0 {
		return Object{}, fmt.Errorf("%s doesn't say how large the object is, or from when", s.host)
	}
	return Object{Name: name, Size: size, Modified: modified}, nil
}

func (s *S3) Stat(ctx context.Context, name string) (Object, error) {
	key, err := s.key(name)
	if err != nil {
		return Object{}, err
	}
	resp, err := s.open(ctx, call{method: http.MethodHead, key: key})
	if err == nil {
		resp.Body.Close()
		o, err := s.object(name, resp.ContentLength, resp.Header)
		if err != nil {
			return Object{}, fmt.Errorf("looking for %s: %w", name, err)
		}
		return o, nil
	}
	// The answer to HEAD has no text, and a bucket that is gone is a 404 too
	var e *answerError
	if errors.As(err, &e) && e.status == http.StatusNotFound {
		if _, err = s.page(ctx, key, "", 1); err == nil {
			err = ErrNotFound
		}
	}
	return Object{}, fmt.Errorf("looking for %s: %w", name, err)
}

// listed is an answer to ListObjectsV2.
type listed struct {
	EncodingType string
	IsTruncated  bool
	Contents     []struct {
		Key          string
		Size         int64
		LastModified time.Time
	}
}

func (s *S3) page(ctx context.Context, prefix, after string, most int) (*listed, error) {
	// Names of others can have characters that XML has no way to write
	query := url.Values{"list-type": {"2"}, "encoding-type": {"url"}, "max-keys": {strconv.Itoa(most)}, "prefix": {prefix}}
	if after != "" {
		query.Set("start-after", after)
	}
	var l listed
	if err := s.ask(ctx, call{method: http.MethodGet, query: query}, "ListBucketResult", &l); err != nil {
		return nil, err
	}
	for i := range l.Contents {
		if err := unescape(l.EncodingType, &l.Contents[i].Key); err != nil {
			return nil, err
		}
	}
	return &l, nil
}

// ask is read for an answer in XML, which has to be a root. into has its
// fields.
func (s *S3) ask(ctx context.Context, c call, root string, into any) error {
	body, _, err := s.read(ctx, c)
	if err != nil {
		return err
	}
	// A web page to log in on, say, has no fields and would be an empty list
	var is struct{ XMLName xml.Name }
	if xml.Unmarshal(body, &is) != nil || is.XMLName.Local != root || xml.Unmarshal(body, into) != nil {
		return fmt.Errorf("%s gives an answer that isn't S3's", s.host)
	}
	return nil
}

func unescape(encoding string, names ...*string) error {
	if encoding != "url" {
		return nil
	}
	for _, name := range names {
		plain, err := url.QueryUnescape(*name)
		if err != nil {
			return errors.New("the storage lists a name that can't be read")
		}
		*name = plain
	}
	return nil
}

func (s *S3) List(ctx context.Context, prefix, after string) ([]Object, bool, error) {
	if err := checkPrefix(prefix); err != nil {
		return nil, false, err
	}
	start := ""
	if after != "" {
		start = s.prefix + after
	}
	for {
		l, err := s.page(ctx, s.prefix+prefix, start, PageSize)
		if err != nil {
			return nil, false, fmt.Errorf("listing %q: %w", prefix, err)
		}
		var objects []Object
		for _, c := range l.Contents {
			if c.Key <= start || !strings.HasPrefix(c.Key, s.prefix+prefix) {
				return nil, false, fmt.Errorf("listing %q: %s doesn't list in order, or lists what wasn't asked for", prefix, s.host)
			}
			start = c.Key
			name := c.Key[len(s.prefix):]
			// Others may have put something there
			if CheckName(name) == nil {
				objects = append(objects, Object{Name: name, Size: c.Size, Modified: c.LastModified})
			}
		}
		if l.IsTruncated && len(l.Contents) == 0 {
			return nil, false, fmt.Errorf("listing %q: %s says there are more objects, and gives none", prefix, s.host)
		}
		if len(objects) > 0 || !l.IsTruncated {
			return objects, l.IsTruncated, nil
		}
	}
}

// Delete asks for each object by itself. There is a request for a thousand,
// but not every provider has it, and its answer hides failures in a 200.
func (s *S3) Delete(ctx context.Context, names ...string) error {
	keys := make([]string, len(names))
	for i, name := range names {
		var err error
		if keys[i], err = s.key(name); err != nil {
			return err
		}
	}
	// After a failure the others would mostly fail too
	inner, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(s3Deletes, len(keys)) {
		wg.Go(func() {
			for i := range next {
				if err := s.remove(inner, keys[i], nil); err != nil {
					cancel(fmt.Errorf("deleting %s: %w", names[i], err))
				}
			}
		})
	}
	for i := range keys {
		if inner.Err() != nil {
			break
		}
		next <- i
	}
	close(next)
	wg.Wait()
	return context.Cause(inner)
}

func (s *S3) remove(ctx context.Context, key string, query url.Values) error {
	_, _, err := s.read(ctx, call{method: http.MethodDelete, key: key, query: query})
	if isCode(err, "NoSuchKey") {
		return nil
	}
	return err
}

func (s *S3) Link(name, method string, lasts time.Duration) (string, error) {
	key, err := s.key(name)
	if err != nil {
		return "", err
	}
	if method != http.MethodGet && method != http.MethodPut {
		return "", fmt.Errorf("a link is for GET or PUT, not %q", method)
	}
	return s.mayLink(method, key, nil, lasts)
}

func (s *S3) mayLink(method, key string, query url.Values, lasts time.Duration) (string, error) {
	if !s.provides.Links {
		return "", errors.New("this storage has no links that run out")
	}
	if lasts < time.Second || lasts > longestLink {
		return "", fmt.Errorf("a link lasts between a second and 7 days, not %s", lasts)
	}
	return s.link(method, key, query, lasts, time.Now()), nil
}

func (s *S3) NewUpload(ctx context.Context, name string) (string, error) {
	key, err := s.key(name)
	if err != nil {
		return "", err
	}
	upload, err := s.newUpload(ctx, key)
	if err != nil {
		return "", fmt.Errorf("beginning to write %s: %w", name, err)
	}
	return upload, nil
}

func (s *S3) newUpload(ctx context.Context, key string) (string, error) {
	// Tried again, it may begin two. Sweep ends the other
	var begun struct{ UploadId string }
	err := s.ask(ctx, call{method: http.MethodPost, key: key, query: url.Values{"uploads": {""}}}, "InitiateMultipartUploadResult", &begun)
	if err != nil {
		return "", err
	}
	if begun.UploadId == "" {
		return "", fmt.Errorf("%s doesn't take uploads in parts", s.host)
	}
	return begun.UploadId, nil
}

func partQuery(upload string, number int) url.Values {
	return url.Values{"uploadId": {upload}, "partNumber": {strconv.Itoa(number)}}
}

// partKey checks what is said about a part.
func (s *S3) partKey(name, upload string, number int) (string, error) {
	if upload == "" {
		return "", ErrNoUpload
	}
	if number < 1 || number > MaxParts {
		return "", fmt.Errorf("parts count from 1 to %d, not %d", MaxParts, number)
	}
	return s.key(name)
}

func (s *S3) PutPart(ctx context.Context, name, upload string, number int, size int64, data io.Reader) (Part, error) {
	key, err := s.partKey(name, upload, number)
	if err != nil {
		return Part{}, err
	}
	if size < 0 {
		return Part{}, fmt.Errorf("%s: %w: %d", name, ErrSize, size)
	}
	data = &reader{ctx: ctx, from: data}
	body := make([]byte, size)
	if err = readAll(data, body, size); err == nil {
		err = atEnd(data, size)
	}
	var p Part
	if err == nil {
		p, err = s.putPart(ctx, key, upload, number, body)
	}
	if err != nil {
		return Part{}, fmt.Errorf("writing part %d of %s: %w", number, name, err)
	}
	return p, nil
}

func (s *S3) putPart(ctx context.Context, key, upload string, number int, body []byte) (Part, error) {
	_, header, err := s.read(ctx, call{method: http.MethodPut, key: key, query: partQuery(upload, number), body: body})
	if err != nil {
		return Part{}, noUpload(err)
	}
	p := Part{Number: number, Size: int64(len(body)), ETag: header.Get("ETag")}
	if p.ETag == "" {
		return Part{}, fmt.Errorf("%s took a part and doesn't say its name", s.host)
	}
	return p, nil
}

func noUpload(err error) error {
	if isCode(err, "NoSuchUpload") {
		return ErrNoUpload
	}
	return err
}

func (s *S3) LinkPart(name, upload string, number int, lasts time.Duration) (string, error) {
	key, err := s.partKey(name, upload, number)
	if err != nil {
		return "", err
	}
	return s.mayLink(http.MethodPut, key, partQuery(upload, number), lasts)
}

func (s *S3) Parts(ctx context.Context, name, upload string) ([]Part, error) {
	key, err := s.partKey(name, upload, 1)
	if err != nil {
		return nil, err
	}
	var parts []Part
	err = s.eachPart(ctx, key, upload, func(p Part, _ time.Time) bool {
		parts = append(parts, p)
		return true
	})
	if err != nil {
		return nil, fmt.Errorf("looking for the parts of %s: %w", name, err)
	}
	return parts, nil
}

// eachPart goes through the parts of an upload in order, until yield says no.
func (s *S3) eachPart(ctx context.Context, key, upload string, yield func(Part, time.Time) bool) error {
	for last := 0; ; {
		query := url.Values{"uploadId": {upload}}
		if last > 0 {
			query.Set("part-number-marker", strconv.Itoa(last))
		}
		var l struct {
			IsTruncated bool
			Part        []struct {
				PartNumber   int
				Size         int64
				ETag         string
				LastModified time.Time
			}
		}
		if err := s.ask(ctx, call{method: http.MethodGet, key: key, query: query}, "ListPartsResult", &l); err != nil {
			return noUpload(err)
		}
		for _, p := range l.Part {
			if p.PartNumber <= last {
				return fmt.Errorf("%s doesn't list parts in order", s.host)
			}
			last = p.PartNumber
			if !yield(Part{Number: p.PartNumber, Size: p.Size, ETag: p.ETag}, p.LastModified) {
				return nil
			}
		}
		if !l.IsTruncated {
			return nil
		}
		if len(l.Part) == 0 {
			return fmt.Errorf("%s says there are more parts, and gives none", s.host)
		}
	}
}

func (s *S3) Finish(ctx context.Context, name, upload string, parts []Part) error {
	key, err := s.partKey(name, upload, 1)
	if err != nil {
		return err
	}
	if len(parts) == 0 {
		return fmt.Errorf("writing %s: there are no parts", name)
	}
	for i, p := range parts {
		if i > 0 && p.Number <= parts[i-1].Number {
			return fmt.Errorf("writing %s: the parts aren't in order", name)
		}
	}
	if err := s.finish(ctx, key, upload, parts, false); err != nil {
		return fmt.Errorf("writing %s: %w", name, err)
	}
	return nil
}

func (s *S3) finish(ctx context.Context, key, upload string, parts []Part, isNew bool) error {
	type part struct {
		PartNumber int
		ETag       string
	}
	list := struct {
		XMLName xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ CompleteMultipartUpload"`
		Part    []part
	}{}
	for _, p := range parts {
		list.Part = append(list.Part, part{p.Number, p.ETag})
	}
	body, err := xml.Marshal(list)
	if err != nil {
		return err
	}
	c := call{method: http.MethodPost, key: key, query: url.Values{"uploadId": {upload}}, body: body, stall: max(s.stall, s3Finish)}
	if isNew {
		c.once, c.header = true, map[string]string{"If-None-Match": "*"}
	}
	// If the answer to the first try was lost, the second finds no upload.
	// That is an error, as the object may be there or not
	tries := 0
	c.tries = &tries
	var done struct{ ETag string }
	if err := s.ask(ctx, c, "CompleteMultipartUploadResult", &done); err != nil || tries == 1 {
		return taken(noUpload(err))
	}
	// Or the second is a yes because the first had begun. Versity Gateway says
	// so when it was killed in the middle, and has no object
	resp, err := s.open(ctx, call{method: http.MethodHead, key: key})
	if err != nil {
		return fmt.Errorf("%s says that it has the object, and then: %w", s.host, err)
	}
	resp.Body.Close()
	size := int64(0)
	for _, p := range parts {
		size += p.Size
	}
	if is := resp.Header.Get("ETag"); resp.ContentLength != size || strings.Trim(done.ETag, `"`) != strings.Trim(is, `"`) {
		return fmt.Errorf("%s says that it has the object, and has another", s.host)
	}
	return nil
}

func (s *S3) GiveUp(ctx context.Context, name, upload string) error {
	key, err := s.partKey(name, upload, 1)
	if err != nil {
		return err
	}
	if err := s.giveUp(ctx, key, upload); err != nil {
		return fmt.Errorf("giving up writing %s: %w", name, err)
	}
	return nil
}

func (s *S3) giveUp(ctx context.Context, key, upload string) error {
	err := noUpload(s.remove(ctx, key, url.Values{"uploadId": {upload}}))
	if err == ErrNoUpload {
		return nil
	}
	return err
}

// Sweep ends the uploads below the folder that began before then and got no
// part since. Without a folder that is the whole bucket, also what others
// upload there.
func (s *S3) Sweep(ctx context.Context, before time.Time) (int, error) {
	swept := 0
	failed := func(err error) (int, error) {
		return swept, fmt.Errorf("looking for unfinished uploads: %w", err)
	}
	for key, id := "", ""; ; {
		query := url.Values{"uploads": {""}, "encoding-type": {"url"}, "prefix": {s.prefix}}
		if key != "" {
			query.Set("key-marker", key)
			query.Set("upload-id-marker", id)
		}
		var l struct {
			EncodingType       string
			IsTruncated        bool
			NextKeyMarker      string
			NextUploadIdMarker string
			Upload             []struct {
				Key, UploadId string
				Initiated     time.Time
			}
		}
		if err := s.ask(ctx, call{method: http.MethodGet, query: query}, "ListMultipartUploadsResult", &l); err != nil {
			return failed(err)
		}
		for _, u := range l.Upload {
			if err := unescape(l.EncodingType, &u.Key); err != nil {
				return failed(err)
			}
			if !strings.HasPrefix(u.Key, s.prefix) || CheckName(u.Key[len(s.prefix):]) != nil || !u.Initiated.Before(before) {
				continue
			}
			still := false
			err := s.eachPart(ctx, u.Key, u.UploadId, func(_ Part, at time.Time) bool {
				still = !at.Before(before)
				return !still
			})
			if err == nil && !still {
				if err = s.giveUp(ctx, u.Key, u.UploadId); err == nil {
					swept++
				}
			}
			// Finished meanwhile
			if err != nil && err != ErrNoUpload {
				return failed(err)
			}
		}
		if !l.IsTruncated {
			return swept, nil
		}
		if err := unescape(l.EncodingType, &l.NextKeyMarker); err != nil {
			return failed(err)
		}
		if l.NextKeyMarker == "" || l.NextKeyMarker == key && l.NextUploadIdMarker == id {
			return failed(fmt.Errorf("%s says there are more, and doesn't say where", s.host))
		}
		key, id = l.NextKeyMarker, l.NextUploadIdMarker
	}
}
