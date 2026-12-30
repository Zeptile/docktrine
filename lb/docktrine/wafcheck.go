package docktrine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/caddyserver/caddy/v2"
)

// POST /docktrine/waf/check says what a route's firewall would do with
// requests, before any visitor sends them: a WAF with those settings and
// the running config's virtual patches, built for the check and thrown
// away. It always judges as block. No route's config is touched, nothing
// reaches an app, and no event, ban or count is kept. Rate limits and bans
// aren't checked. The endpoint is described in lb/README.md, the
// command in docs/firewall.md, "Checking before a release".

// WAFCheck is the request.
type WAFCheck struct {
	// The route's docktrine_waf handler, without "handler". Its route and
	// mode may be there, and are ignored
	Firewall WAF            `json:"firewall"`
	Requests []CheckRequest `json:"requests"`
}

// CheckRequest is a TestRequest with what a recording needs besides. Its
// Content-Length is always its body's own, whatever its headers say.
type CheckRequest struct {
	TestRequest
	// A body that isn't text, instead of body
	BodyBase64 []byte `json:"body_base64,omitempty"`
	// As Go names it: HTTP/1.1 (default), HTTP/2.0 or HTTP/3.0. Some rules
	// only apply to one
	Protocol string `json:"protocol,omitempty"`
}

// As golang.org/x/net/http/httpguts has them, for Go's server
var (
	headerName = regexp.MustCompile("^[0-9A-Za-z!#$%&'*+.^_`|~-]+$")
	hostHeader = regexp.MustCompile(`^[0-9A-Za-z!$%&'()*+,./:;=@\[\]_~-]*$`)
)

// Request is the request as Go's HTTP server gives it to a handler.
func (cr CheckRequest) Request() (*http.Request, error) {
	major := 1
	switch cr.Protocol {
	case "", "HTTP/1.1":
	case "HTTP/2.0":
		major = 2
	case "HTTP/3.0":
		major = 3
	default:
		return nil, fmt.Errorf("protocol must be HTTP/1.1, HTTP/2.0 or HTTP/3.0, not %q", truncate(cr.Protocol, 32))
	}
	tr := cr.TestRequest
	if len(cr.BodyBase64) > 0 {
		if tr.Body != "" {
			return nil, errors.New("body or body_base64, not both")
		}
		tr.Body = string(cr.BodyBase64)
	}
	tr.Headers = maps.Clone(tr.Headers)
	chunked, length := false, false
	for k, v := range tr.Headers {
		switch {
		case strings.EqualFold(k, "Content-Length"):
			length = true
			delete(tr.Headers, k)
		case strings.EqualFold(k, "Transfer-Encoding"):
			if major > 1 || !strings.EqualFold(strings.TrimSpace(v), "chunked") {
				return nil, fmt.Errorf("Transfer-Encoding %q: only chunked, and only in HTTP/1.1", truncate(v, 32))
			}
			chunked = true
			delete(tr.Headers, k)
		}
	}
	if length && tr.Body == "" && !chunked {
		tr.Headers["Content-Length"] = "0"
	}
	// What the server refuses and http.ReadRequest doesn't
	for k := range tr.Headers {
		if !headerName.MatchString(k) {
			return nil, fmt.Errorf("invalid header name %q", truncate(k, maxKey))
		}
	}
	r, err := tr.Request()
	if err != nil {
		return nil, err
	}
	if !hostHeader.MatchString(r.Host) {
		return nil, fmt.Errorf("malformed Host header %q", truncate(r.Host, maxHost))
	}
	if chunked {
		// What the server makes of one: the body is already decoded
		r.Header.Del("Content-Length")
		r.TransferEncoding, r.ContentLength = []string{"chunked"}, -1
	}
	if major > 1 {
		r.Proto, r.ProtoMajor, r.ProtoMinor = cr.Protocol, major, 0
	}
	return r, nil
}

// WAFCheckResult is the answer: one result per request, in order.
type WAFCheckResult struct {
	Results []CheckResult `json:"results"`
	// Why the requests after some point weren't checked; empty when all were
	Stopped string `json:"stopped,omitempty"`
	// The virtual patch set it ran, as GET /docktrine/state has it
	PatchSet string `json:"patch_set"`
	// Building the WAF and running the requests
	Millis int64 `json:"duration_ms"`
}

// CheckResult is what one request got. A route in block mode answers it
// the same. Events are every rule's that matched, also when it passed.
type CheckResult struct {
	// The firewall judged it. When not, the rest says nothing: error has
	// why, or stopped
	Checked bool `json:"checked"`
	TestResult
}

const (
	// Checks stop after this long, between two requests. It counts
	// building the WAF
	checkBudget = 30 * time.Second
	// They also stop once they have this many events, which bounds the
	// answer: Docktrine reads at most 64 MiB of one
	maxCheckEvents = 10000
)

func (a *Admin) wafCheck(w http.ResponseWriter, r *http.Request) error {
	if r.Method != http.MethodPost {
		return apiError(http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
	}
	var c WAFCheck
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxTestBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			return apiError(http.StatusRequestEntityTooLarge, fmt.Errorf("a check is at most %d MiB", maxTestBody>>20))
		}
		return apiError(http.StatusBadRequest, fmt.Errorf("decoding the check: %w", err))
	}
	if !patchTesting.TryLock() {
		return apiError(http.StatusTooManyRequests, errTestRunning)
	}
	defer patchTesting.Unlock()
	// The running config's: this module is provisioned before its apps
	set, err := patchesFor(caddy.ActiveContext())
	if err != nil {
		return apiError(http.StatusInternalServerError, fmt.Errorf("virtual patches: %w", err))
	}
	res, err := RunWAFCheck(r.Context(), c, set, checkBudget)
	if err != nil {
		return apiError(http.StatusBadRequest, err)
	}
	w.Header().Set("Content-Type", "application/json")
	return writeJSON(w, res)
}

// RunWAFCheck builds a WAF with the check's settings and set, and runs the
// requests through it until budget is used up or ctx is done.
func RunWAFCheck(ctx context.Context, c WAFCheck, set *patchSet, budget time.Duration) (*WAFCheckResult, error) {
	start := time.Now()
	if len(c.Requests) == 0 || len(c.Requests) > maxTestRequests {
		return nil, fmt.Errorf("1 to %d requests", maxTestRequests)
	}
	waf := c.Firewall
	waf.Route, waf.Mode, waf.set = "check", ModeBlock, set
	done, err := waf.buildTest()
	if err != nil {
		return nil, fmt.Errorf("firewall: %w", err)
	}
	defer done()
	out := &WAFCheckResult{Results: make([]CheckResult, len(c.Requests)), PatchSet: set.version}
	events := 0
	for i, cr := range c.Requests {
		res := &out.Results[i]
		res.TestResult = TestResult{Name: cr.Name, Events: []Event{}}
		if out.Stopped == "" {
			switch {
			case ctx.Err() != nil:
				return nil, ctx.Err()
			case time.Since(start) >= budget:
				out.Stopped = fmt.Sprintf("the check took more than %s", budget)
			case events >= maxCheckEvents:
				out.Stopped = fmt.Sprintf("the requests matched more than %d rules in all", maxCheckEvents)
			}
		}
		if out.Stopped != "" {
			continue
		}
		req, err := cr.Request()
		if err != nil {
			res.Error = err.Error()
			continue
		}
		res.Checked, res.TestResult = true, waf.runTest(cr.Name, req)
		events += len(res.Events)
	}
	out.Millis = time.Since(start).Milliseconds()
	return out, nil
}
