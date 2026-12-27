package docktrine

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

// POST /docktrine/waf/patch-test runs one patch against the handler, as
// the harness does (lb/patches/test), without applying anything: a WAF in
// block mode with the Core Rule Set and only that patch, built for the
// test and thrown away, whose events stay out of the ring. Docktrine sends
// the patch's own tests and the corpus of ordinary traffic, and judges the
// results (docktrine waf patch test).

// PatchTest is the request.
type PatchTest struct {
	Patch    PatchSetEntry `json:"patch"`
	Requests []TestRequest `json:"requests"`
}

// TestRequest is a request as a client sends it: Target is the raw
// request target, encodings and all.
type TestRequest struct {
	Name    string            `json:"name"`
	Method  string            `json:"method"`
	Target  string            `json:"target"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
}

// Request parses it as Go's HTTP server would: a target the server
// refuses fails here too. Its Host is shop.example.com unless its headers
// set one.
func (tr TestRequest) Request() (*http.Request, error) {
	var b strings.Builder
	host := "shop.example.com"
	for k, v := range tr.Headers {
		if strings.EqualFold(k, "Host") {
			host = v
		}
	}
	fmt.Fprintf(&b, "%s %s HTTP/1.1\r\nHost: %s\r\n", tr.Method, tr.Target, host)
	for k, v := range tr.Headers {
		if !strings.EqualFold(k, "Host") {
			fmt.Fprintf(&b, "%s: %s\r\n", k, v)
		}
	}
	if tr.Body != "" {
		fmt.Fprintf(&b, "Content-Length: %d\r\n", len(tr.Body))
	}
	b.WriteString("\r\n" + tr.Body)
	r, err := http.ReadRequest(bufio.NewReader(strings.NewReader(b.String())))
	if err != nil {
		return nil, err
	}
	r.RemoteAddr = "203.0.113.9:40000"
	return r, nil
}

// PatchTestResult is the answer: one result per request, in order.
type PatchTestResult struct {
	Results []TestResult `json:"results"`
	// Building the WAF and running the requests
	Millis int64 `json:"duration_ms"`
}

// TestResult is what one request got in block mode.
type TestResult struct {
	Name string `json:"name"`
	// The request couldn't be parsed
	Error  string `json:"error,omitempty"`
	Status int    `json:"status"`
	// It reached the backend
	Passed bool `json:"passed"`
	// The patch's events
	Events []Event `json:"events"`
}

const (
	maxTestBody     = 8 << 20
	maxTestRequests = 1000
)

// One patch test or check (wafcheck.go) at a time: each builds a WAF with
// the whole rule set
var patchTesting sync.Mutex

var errTestRunning = errors.New("another patch test or check is running: try again in a moment")

func (a *Admin) patchTest(w http.ResponseWriter, r *http.Request) error {
	if r.Method != http.MethodPost {
		return apiError(http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
	}
	var t PatchTest
	dec := json.NewDecoder(io.LimitReader(r.Body, maxTestBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&t); err != nil {
		return apiError(http.StatusBadRequest, fmt.Errorf("decoding the test: %w", err))
	}
	if !patchTesting.TryLock() {
		return apiError(http.StatusTooManyRequests, errTestRunning)
	}
	defer patchTesting.Unlock()
	res, err := RunPatchTest(t)
	if err != nil {
		return apiError(http.StatusBadRequest, err)
	}
	w.Header().Set("Content-Type", "application/json")
	return writeJSON(w, res)
}

// RunPatchTest builds a WAF with the patch and runs the requests through it.
func RunPatchTest(t PatchTest) (*PatchTestResult, error) {
	start := time.Now()
	if len(t.Requests) == 0 || len(t.Requests) > maxTestRequests {
		return nil, fmt.Errorf("1 to %d requests", maxTestRequests)
	}
	p := &Patch{ID: t.Patch.ID, CVEs: t.Patch.CVEs, Title: t.Patch.Title, rules: t.Patch.Rules}
	if err := p.check(); err != nil {
		return nil, fmt.Errorf("patch %s: %w", p.ID, err)
	}
	set, err := newPatchSet("test", []*Patch{p})
	if err != nil {
		return nil, err
	}
	waf := &WAF{Route: "patch-test", Mode: ModeBlock, set: set}
	done, err := waf.buildTest()
	if err != nil {
		// A rule Coraza can't parse
		return nil, fmt.Errorf("patch %s: %w", p.ID, err)
	}
	defer done()
	out := &PatchTestResult{Results: make([]TestResult, len(t.Requests))}
	for i, tr := range t.Requests {
		req, err := tr.Request()
		if err != nil {
			out.Results[i] = TestResult{Name: tr.Name, Error: err.Error(), Events: []Event{}}
			continue
		}
		res := waf.runTest(tr.Name, req)
		res.Events = slices.DeleteFunc(res.Events, func(e Event) bool { return e.Patch != p.ID })
		out.Results[i] = res
	}
	out.Millis = time.Since(start).Milliseconds()
	return out, nil
}

// buildTest makes w a WAF of its own, whose events stay out of the ring
// and whose requests are nobody's. done throws it away.
func (w *WAF) buildTest() (done func(), err error) {
	if err := w.Validate(); err != nil {
		return nil, err
	}
	built, err := buildWAF(w.Directives())
	if err != nil {
		return nil, err
	}
	w.waf, w.sink = built, newEvents(maxEventPage)
	return func() { built.Destruct() }, nil
}

// runTest is what a request gets from w, which buildTest made.
func (w *WAF) runTest(name string, req *http.Request) TestResult {
	res := TestResult{Name: name}
	after := w.sink.since(0, 0).Last
	rec := httptest.NewRecorder()
	err := w.ServeHTTP(rec, req, caddyhttp.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) error {
		res.Passed = true
		rw.WriteHeader(http.StatusOK)
		return nil
	}))
	res.Status = rec.Code
	var he caddyhttp.HandlerError
	if errors.As(err, &he) {
		res.Status = he.StatusCode
	}
	res.Events = w.sink.since(after, maxEventPage).Events
	return res
}
