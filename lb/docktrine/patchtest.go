package docktrine

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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

// One test at a time: each builds a WAF with the whole rule set
var patchTesting sync.Mutex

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
		return apiError(http.StatusTooManyRequests, errors.New("another patch test is running: try again in a moment"))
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
	waf := &WAF{Route: "patch-test", Mode: ModeBlock, set: set, sink: newEvents(EventRingSize)}
	if err := waf.Validate(); err != nil {
		return nil, err
	}
	built, err := buildWAF(waf.Directives())
	if err != nil {
		// A rule Coraza can't parse
		return nil, fmt.Errorf("patch %s: %w", p.ID, err)
	}
	defer built.Destruct()
	waf.waf = built
	out := &PatchTestResult{Results: make([]TestResult, len(t.Requests))}
	for i, tr := range t.Requests {
		res := TestResult{Name: tr.Name, Events: []Event{}}
		req, err := tr.Request()
		if err != nil {
			res.Error = err.Error()
			out.Results[i] = res
			continue
		}
		after := waf.sink.since(0, 0).Last
		rec := httptest.NewRecorder()
		herr := waf.ServeHTTP(rec, req, caddyhttp.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) error {
			res.Passed = true
			w.WriteHeader(http.StatusOK)
			return nil
		}))
		res.Status = rec.Code
		var he caddyhttp.HandlerError
		if errors.As(herr, &he) {
			res.Status = he.StatusCode
		}
		for _, e := range waf.sink.since(after, maxEventPage).Events {
			if e.Patch == p.ID {
				res.Events = append(res.Events, e)
			}
		}
		out.Results[i] = res
	}
	out.Millis = time.Since(start).Milliseconds()
	return out, nil
}
