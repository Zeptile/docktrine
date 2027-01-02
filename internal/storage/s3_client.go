package storage

import (
	"bytes"
	"cmp"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
)

const (
	// How often a request is tried, and the pause after the first try, which
	// then doubles
	s3Tries = 4
	s3Pause = 500 * time.Millisecond
	// A request in which nothing moves for this long is given up
	s3Stall = time.Minute
	// Putting together an upload of thousands of parts takes some providers
	// minutes, without a word meanwhile
	s3Finish = 10 * time.Minute
	// The longest answer that isn't an object: a page of a listing
	maxAnswer = 16 << 20
)

// call is a request to S3.
type call struct {
	method string
	// The whole name in the bucket; empty for the bucket itself
	key    string
	query  url.Values
	header map[string]string
	body   []byte
	// Done twice, it may not do the same: it's only tried again after an
	// answer that says nothing was done
	once bool
	// In place of s3Stall
	stall time.Duration
	// Counts the tries, for who wants to know
	tries *int
	// In place of s3Tries
	most int
	// Where to, in place of key and query. It says itself who may
	link string
}

// answerError is an answer of the server that isn't a yes.
type answerError struct {
	status       int
	code         string
	host, bucket string
}

// Error leaves out what else the server said: it can have parts of the
// request in it, and whoever sets the address would read what servers inside
// the network say.
func (e *answerError) Error() string {
	what := strings.TrimSpace(fmt.Sprintf("%d %s", e.status, e.code))
	switch {
	case e.code == "InvalidAccessKeyId":
		return e.host + " doesn't know the access key"
	case e.code == "SignatureDoesNotMatch":
		return e.host + " says that the secret key is wrong"
	case e.code == "NoSuchBucket":
		return e.host + " has no bucket " + e.bucket
	case e.code == "RequestTimeTooSkewed":
		return e.host + " refuses requests because this machine's clock, or its own, is wrong"
	case e.code == "AuthorizationHeaderMalformed", e.status >= 300 && e.status < 400:
		return fmt.Sprintf("%s wants another region or address for the bucket %s (%s)", e.host, e.bucket, what)
	case e.status == 401, e.status == 403:
		return fmt.Sprintf("%s refuses the access key, or what it does in the bucket %s (%s)", e.host, e.bucket, what)
	}
	return fmt.Sprintf("%s answers with an error: %s", e.host, what)
}

// again: the server had trouble, or too much to do. The codes also come with
// 200, in an answer that began before it was known.
func (e *answerError) again() bool {
	switch e.code {
	case "InternalError", "SlowDown", "ServiceUnavailable", "RequestTimeout", "OperationAborted", "ConditionalRequestConflict":
		return true
	}
	return e.status == 429 || e.status >= 500 && e.status != 501
}

// nothingDone: the server didn't begin with it.
func (e *answerError) nothingDone() bool {
	return e.status == 429 || e.code == "SlowDown" || e.code == "ConditionalRequestConflict"
}

func isCode(err error, codes ...string) bool {
	var e *answerError
	if !errors.As(err, &e) {
		return false
	}
	for _, code := range codes {
		if e.code == code {
			return true
		}
	}
	return false
}

var errStalled = errors.New("nothing moved for too long")

// open sends a request until there is an answer, which is a yes. Its body
// must be closed.
func (s *S3) open(ctx context.Context, c call) (resp *http.Response, err error) {
	err = s.repeat(ctx, c, func() error {
		resp, err = s.send(ctx, c)
		return err
	})
	return resp, err
}

// read is open for answers that fit in memory. One that breaks off is none.
func (s *S3) read(ctx context.Context, c call) (body []byte, header http.Header, err error) {
	err = s.repeat(ctx, c, func() error {
		resp, err := s.send(ctx, c)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		header = resp.Header
		body, err = io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
		if err != nil {
			return err
		}
		// Some requests are answered with 200 before they're done
		if code := errorCode(body); code != "" {
			return s.refused(resp.StatusCode, code)
		}
		return nil
	})
	return body, header, err
}

func (s *S3) repeat(ctx context.Context, c call, try func() error) error {
	for n := 0; ; n++ {
		if c.tries != nil {
			*c.tries = n + 1
		}
		err := try()
		if err == nil || ctx.Err() != nil {
			return err
		}
		var answer *answerError
		if errors.As(err, &answer) {
			if !answer.again() || c.once && !answer.nothingDone() {
				return err
			}
		} else if c.once || errors.Is(err, errForbidden) || errors.Is(err, errUntrusted) {
			return err
		}
		if n == cmp.Or(c.most, s3Tries)-1 {
			return err
		}
		// Not all at the same moment
		pause := s.pause << n
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause/2 + rand.N(pause)):
		}
	}
}

func (s *S3) send(ctx context.Context, c call) (*http.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stall := s.stall
	if c.stall > 0 {
		stall = c.stall
	}
	w := &watch{outer: ctx, host: s.host, stall: stall}
	w.ctx, w.cancel = context.WithCancelCause(ctx)
	w.timer = time.AfterFunc(stall, func() { w.cancel(errStalled) })

	address := c.link
	if address == "" {
		address = s.address(c.key, c.query).String()
	}
	req, err := http.NewRequestWithContext(w.ctx, c.method, address, nil)
	if err != nil {
		w.end()
		return nil, errors.New("the address of the storage isn't valid")
	}
	for name, value := range c.header {
		req.Header.Set(name, value)
	}
	if len(c.body) > 0 {
		req.ContentLength = int64(len(c.body))
		req.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(&moving{w, bytes.NewReader(c.body)}), nil
		}
		req.Body, _ = req.GetBody()
	}
	if c.method == http.MethodPut {
		// A bucket that locks its objects insists on it
		sum := md5.Sum(c.body)
		req.Header.Set("Content-MD5", base64.StdEncoding.EncodeToString(sum[:]))
	}
	if c.link == "" {
		sum := sha256.Sum256(c.body)
		s.sign(req, hex.EncodeToString(sum[:]), time.Now())
	}

	resp, err := s.client.Do(req)
	if err != nil {
		err = w.explain(err)
		w.end()
		return nil, err
	}
	w.timer.Stop()
	w.body = resp.Body
	resp.Body = w
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}
	defer w.Close()
	text, _ := io.ReadAll(io.LimitReader(w, 64<<10))
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, s.refused(resp.StatusCode, errorCode(text))
}

func (s *S3) refused(status int, code string) error {
	return &answerError{status: status, code: code, host: s.host, bucket: s.place.Bucket}
}

var codePattern = regexp.MustCompile(`^[A-Za-z0-9.]{1,80}$`)

// errorCode is the one in an answer that is an S3 error, or empty.
func errorCode(text []byte) string {
	var e struct {
		XMLName xml.Name
		Code    string
	}
	if xml.Unmarshal(bytes.TrimSpace(text), &e) != nil || e.XMLName.Local != "Error" {
		return ""
	}
	if !codePattern.MatchString(e.Code) {
		return "unknown"
	}
	return e.Code
}

// watch gives a request up when nothing moves. It's also the body of the
// answer: only waiting for the server counts, not the time in between.
type watch struct {
	// outer is the caller's; ctx also ends when nothing moves
	outer, ctx context.Context
	cancel     context.CancelCauseFunc
	timer      *time.Timer
	stall      time.Duration
	host       string
	body       io.ReadCloser
}

func (w *watch) Read(p []byte) (int, error) {
	w.timer.Reset(w.stall)
	n, err := w.body.Read(p)
	w.timer.Stop()
	if err != nil && err != io.EOF {
		err = w.explain(err)
	}
	return n, err
}

func (w *watch) Close() error {
	w.end()
	w.body.Close()
	return nil
}

func (w *watch) end() {
	w.timer.Stop()
	w.cancel(nil)
}

// moving is the data of a request on its way.
type moving struct {
	w    *watch
	data io.Reader
}

func (m *moving) Read(p []byte) (int, error) {
	m.w.timer.Reset(m.w.stall)
	return m.data.Read(p)
}

var errUntrusted = errors.New("its certificate isn't trusted")

var errForbidden = errors.New("its address is link-local, multicast or a cloud's metadata service, which Docktrine doesn't connect to")

// explain says why there was no answer, without the address of a link.
func (w *watch) explain(err error) error {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var timeout net.Error
	switch {
	case w.outer.Err() != nil:
		return w.outer.Err()
	case context.Cause(w.ctx) == errStalled, errors.As(err, &timeout) && timeout.Timeout():
		return fmt.Errorf("%s doesn't answer: %w", w.host, errStalled)
	case errors.Is(err, errForbidden):
		return fmt.Errorf("%s isn't used: %w", w.host, errForbidden)
	case errors.As(err, &dns):
		return fmt.Errorf("%s can't be found: %s", w.host, dns.Err)
	case errors.As(err, &cert):
		return fmt.Errorf("%s isn't used: %w: %v. A private one needs the certificate of its authority", w.host, errUntrusted, cert.Err)
	// net/http says the latter in words only
	case errors.As(err, &record), strings.Contains(err.Error(), "server gave HTTP response to HTTPS client"):
		return fmt.Errorf("%s doesn't speak HTTPS", w.host)
	case errors.Is(err, syscall.ECONNREFUSED):
		return fmt.Errorf("%s refuses the connection", w.host)
	}
	var u *url.Error
	if errors.As(err, &u) {
		err = u.Err
	}
	return fmt.Errorf("the connection to %s broke: %w", w.host, err)
}

func s3Client(ca string) *http.Client {
	dialer := &net.Dialer{
		Timeout: 10 * time.Second,
		// The address it's about to connect to, whatever the name says
		Control: func(_, address string, _ syscall.RawConn) error {
			a, err := netip.ParseAddrPort(address)
			if err != nil || lb.IsMetadata(a.Addr()) || a.Addr().Unmap().IsMulticast() || a.Addr().Unmap().IsUnspecified() {
				return errForbidden
			}
			return nil
		},
	}
	trust := &tls.Config{MinVersion: tls.VersionTLS12}
	if ca != "" {
		trust.RootCAs = x509.NewCertPool()
		trust.RootCAs.AppendCertsFromPEM([]byte(ca))
	}
	return &http.Client{
		Transport: &http.Transport{
			// No proxy: it would connect where the dialer can't see
			DialContext:            dialer.DialContext,
			TLSClientConfig:        trust,
			TLSHandshakeTimeout:    10 * time.Second,
			MaxIdleConnsPerHost:    32,
			IdleConnTimeout:        time.Minute,
			MaxResponseHeaderBytes: 64 << 10,
			// Or an object that is a .gz could come unpacked
			DisableCompression: true,
		},
		// A signature is for one address
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
