package docktrine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
)

// Patches of a config: one that refuses, and one in detect
const checkPatches = `{"local": [
	{"id": "LP-0001", "cves": ["CVE-2024-1234"], "title": "t", "rules": "SecRule ARGS:cmd \"@rx ^exploit-[0-9]+$\" \"id:4000100,phase:1,deny,status:403,log,msg:'test patch'\""},
	{"id": "LP-0002", "cves": ["CVE-2024-1235"], "title": "t", "detect": true, "rules": "SecRule ARGS:cmd \"@rx ^staged-[0-9]+$\" \"id:4000200,phase:1,deny,status:403,log,msg:'staged patch'\""}],
	"detect": ["VP-0002"]}`

var checkBrowser = map[string]string{
	"User-Agent": "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0",
	"Accept":     "*/*", "Accept-Language": "en-CA,en;q=0.5",
}

func checkRequest(name, method, target, body string, headers ...string) CheckRequest {
	h := maps.Clone(checkBrowser)
	for i := 0; i < len(headers); i += 2 {
		h[headers[i]] = headers[i+1]
	}
	return CheckRequest{TestRequest: TestRequest{Name: name, Method: method, Target: target, Headers: h, Body: body}}
}

// checkRequests are the patches' own tests, the ordinary corpus, and one of
// each thing a setting changes.
func checkRequests(t *testing.T) []CheckRequest {
	const form, js = "application/x-www-form-urlencoded", "application/json"
	sqli := "q=" + url.QueryEscape("1' OR '1'='1' UNION SELECT password FROM users--")
	list := []CheckRequest{
		checkRequest("sqli", "GET", "/products?"+sqli, ""),
		checkRequest("sqli under an excluded path", "GET", "/search?"+sqli, ""),
		checkRequest("sqli under it, encoded", "GET", "/%73earch/x?"+sqli, ""),
		checkRequest("sqli in a form", "POST", "/login", sqli, "Content-Type", form),
		checkRequest("sqli in json", "POST", "/api", `{"user":"admin' OR 1=1--"}`, "Content-Type", js),
		checkRequest("broken json", "POST", "/api", `{"user":`, "Content-Type", js),
		checkRequest("rce", "GET", "/x?file=../../../../etc/passwd&c="+url.QueryEscape("; cat /etc/passwd"), ""),
		checkRequest("json at the limit", "POST", "/api", `{"a":"`+strings.Repeat("a", 2048-8)+`"}`, "Content-Type", js),
		checkRequest("json over the limit", "POST", "/api", `{"a":"`+strings.Repeat("a", 2048-7)+`"}`, "Content-Type", js),
		checkRequest("json over the default limit", "POST", "/api", `{"a":"`+strings.Repeat("a", 140<<10)+`"}`, "Content-Type", js),
		checkRequest("upload over the limit", "POST", "/up", "--b\r\nContent-Disposition: form-data; name=\"f\"; filename=\"a.txt\"\r\nContent-Type: text/plain\r\n\r\n"+strings.Repeat("a", 4096)+"\r\n--b--\r\n", "Content-Type", "multipart/form-data; boundary=b"),
		checkRequest("upload of an attack", "POST", "/up", "--b\r\nContent-Disposition: form-data; name=\"f\"\r\n\r\n1' OR '1'='1' UNION SELECT password FROM users--\r\n--b--\r\n", "Content-Type", "multipart/form-data; boundary=b"),
		checkRequest("csv", "POST", "/up", "a,b\r\n1,2\r\n", "Content-Type", "text/csv"),
		checkRequest("patched", "GET", "/x?cmd=exploit-1", ""),
		checkRequest("staged patch", "GET", "/x?cmd=staged-1", ""),
		checkRequest("empty post", "POST", "/logout", "", "Content-Length", "0"),
		checkRequest("post without a length", "POST", "/logout", ""),
		checkRequest("method not allowed", "PUT", "/x", "a=b", "Content-Type", form),
		checkRequest("cookies", "GET", "/", "", "Cookie", "a=b; c="+url.QueryEscape("<script>alert(1)</script>")),
		checkRequest("lower-case headers", "GET", "/", "", "referer", "https://shop.example.com/?"+sqli),
		checkRequest("numeric host", "GET", "/", "", "Host", "192.0.2.1"),
		checkRequest("chunked", "POST", "/login", sqli, "Content-Type", form, "Transfer-Encoding", "chunked"),
		// Refused by Go's server, before the firewall
		checkRequest("a space in the target", "GET", "/a b c", ""),
		checkRequest("a bad host", "GET", "/", "", "Host", "a<b"),
		checkRequest("a control character", "GET", "/", "", "X-A", "a\x01b"),
		checkRequest("a bad header name", "GET", "/", "", "X A", "b"),
	}
	raw := checkRequest("binary", "POST", "/up", "", "Content-Type", "application/octet-stream")
	raw.BodyBase64 = []byte("\x00\xff\xfe\x89PNG\r\n\x1a\n' OR 1=1--\x80")
	list = append(list, raw)
	raw = checkRequest("binary form", "POST", "/login", "", "Content-Type", form)
	raw.BodyBase64 = []byte("a=\xff\xfe\x00&b=1")
	list = append(list, raw)
	for _, r := range readCorpus(t) {
		list = append(list, CheckRequest{TestRequest: r})
	}
	for _, p := range readPatchFiles(t) {
		for _, r := range slices.Concat(p.Tests.Caught, p.Tests.Pass) {
			list = append(list, CheckRequest{TestRequest: r})
		}
	}
	return list
}

// overHTTP1 sends the request's bytes to a real server.
func overHTTP1(t *testing.T, addr string, cr CheckRequest) (status int, passed bool) {
	t.Helper()
	body := cr.Body + string(cr.BodyBase64)
	var b strings.Builder
	host, length, chunked := "shop.example.com", body != "", false
	for k, v := range cr.Headers {
		switch strings.ToLower(k) {
		case "host":
			host = v
		case "content-length":
			length = true
		case "transfer-encoding":
			chunked = true
		}
	}
	fmt.Fprintf(&b, "%s %s HTTP/1.1\r\nHost: %s\r\n", cr.Method, cr.Target, host)
	for k, v := range cr.Headers {
		if !strings.EqualFold(k, "Host") && !strings.EqualFold(k, "Content-Length") {
			fmt.Fprintf(&b, "%s: %s\r\n", k, v)
		}
	}
	if chunked {
		body = fmt.Sprintf("%x\r\n%s\r\n0\r\n\r\n", len(body), body)
	} else if length {
		fmt.Fprintf(&b, "Content-Length: %d\r\n", len(body))
	}
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(20 * time.Second))
	// A refused body may not be read to its end
	go io.WriteString(c, b.String()+"\r\n"+body)
	res, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: cr.Method})
	if err != nil {
		t.Fatalf("%s: %v", cr.Name, err)
	}
	return res.StatusCode, res.Header.Get("X-Backend") != ""
}

func overHTTP2(t *testing.T, client *http.Client, addr string, cr CheckRequest) (status int, passed bool) {
	t.Helper()
	req, err := cr.Request()
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(req.Body)
	out, err := http.NewRequest(cr.Method, "http://"+addr, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	out.URL.Path, out.URL.RawPath, out.URL.RawQuery = req.URL.Path, req.URL.RawPath, req.URL.RawQuery
	out.Host, out.Header = req.Host, req.Header.Clone()
	if out.Header.Get("User-Agent") == "" {
		// Or Go sends its own
		out.Header["User-Agent"] = nil
	}
	res, err := client.Do(out)
	if err != nil {
		t.Fatalf("%s: %v", cr.Name, err)
	}
	res.Body.Close()
	return res.StatusCode, res.Header.Get("X-Backend") != ""
}

// sameMatches compares what the events say of a request, without what
// differs from one sending to the next. Of several parameters a rule
// matched, Coraza names any one: values are compared when it's the same.
func sameMatches(a, b []Event) bool {
	key := func(e Event) string {
		collection, _, _ := strings.Cut(e.Variable, ":")
		return fmt.Sprintf("%d %s %s %s %s %s %v %v %s | %s %s %s", e.RuleID, e.Severity, collection, e.Patch, e.CVE,
			e.OverLimit, e.Blocked, e.WouldBlock, e.Message, e.Method, e.Host, e.Path)
	}
	byKey := func(x, y Event) int { return strings.Compare(key(x), key(y)) }
	slices.SortFunc(a, byKey)
	slices.SortFunc(b, byKey)
	return slices.EqualFunc(a, b, func(x, y Event) bool {
		return key(x) == key(y) && (x.Variable != y.Variable || x.Value == y.Value)
	})
}

func postCheck(t *testing.T, c any) (*WAFCheckResult, error) {
	t.Helper()
	body, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := new(Admin).wafCheck(rec, httptest.NewRequest(http.MethodPost, "/docktrine/waf/check", bytes.NewReader(body))); err != nil {
		return nil, err
	}
	var res WAFCheckResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	return &res, nil
}

// The same request gets the same answer, for the same reasons, from a check
// and from a route of a real Caddy with those settings.
func TestCheckAnswersAsTheRouteDoes(t *testing.T) {
	theEvents = newEvents(EventRingSize)
	settings := []string{
		`{}`,
		`{"paranoia": 3, "body_limit": 2048, "exclusions": [{"rule": 942100, "path": "/search"}, {"rule": 920350}]}`,
		`{"body_limit": 2048, "over_limit": {"uploads": "refuse", "others": "pass", "upload_types": ["multipart/form-data", "text/csv"]},
		  "exclusions": [{"rule": 942000, "to": 942999, "path": "/search"}, {"rule": 911100}]}`,
		`{"patches_off": ["VP-0001", "VP-0003"], "exclusions": [{"rule": 930000, "to": 932999}]}`,
	}
	var servers, addrs []string
	var firewalls []map[string]any
	for i, s := range settings {
		addr := freeAddr(t)
		var h map[string]any
		if err := json.Unmarshal([]byte(s), &h); err != nil {
			t.Fatal(err)
		}
		// What Docktrine has: a check ignores the route and the mode
		h["route"], h["mode"] = fmt.Sprint(i), ModeDetect
		firewalls = append(firewalls, maps.Clone(h))
		h["handler"], h["mode"] = "docktrine_waf", ModeBlock
		b, _ := json.Marshal(h)
		servers = append(servers, fmt.Sprintf(`"s%d": {"listen": [%q], "protocols": ["h1", "h2c"], "automatic_https": {"disable": true},
			"routes": [{"handle": [%s, {"handler": "static_response", "status_code": 200, "headers": {"X-Backend": ["yes"]}}]}]}`, i, addr, b))
		addrs = append(addrs, addr)
	}
	cfg := fmt.Sprintf(`{"admin": {"disabled": true, "config": {"persist": false}}, "apps": {"docktrine_patches": %s, "http": {"servers": {%s}}}}`,
		checkPatches, strings.Join(servers, ","))
	if err := caddy.Load([]byte(cfg), true); err != nil {
		t.Fatal(err)
	}
	defer caddy.Stop()
	h2 := &http.Transport{DisableCompression: true, Protocols: new(http.Protocols)}
	h2.Protocols.SetUnencryptedHTTP2(true)
	defer h2.CloseIdleConnections()

	one := checkRequests(t)
	var two []CheckRequest
	for _, r := range one {
		// Not what HTTP/2 can't send
		if parsed, err := r.Request(); err != nil || len(parsed.TransferEncoding) > 0 || parsed.Header.Get("Connection") != "" || parsed.Header.Get("Upgrade") != "" {
			continue
		}
		// Go's client leaves out an empty body's length
		if r.Body == "" && len(r.BodyBase64) == 0 {
			r.Headers = maps.Clone(r.Headers)
			delete(r.Headers, "Content-Length")
		}
		r.Protocol = "HTTP/2.0"
		two = append(two, r)
	}
	for i := range settings {
		codes := map[int]int{}
		for _, requests := range [][]CheckRequest{one, two} {
			before := theEvents.since(0, 0).Last
			res, err := postCheck(t, map[string]any{"firewall": firewalls[i], "requests": requests})
			if err != nil {
				t.Fatal(err)
			}
			if theEvents.since(0, 0).Last != before {
				t.Error("a check's events went to the ring")
			}
			if res.Stopped != "" || res.PatchSet != "bundled" || len(res.Results) != len(requests) {
				t.Fatalf("%+v", res)
			}
			for j, r := range requests {
				got := res.Results[j]
				after := theEvents.since(0, 0).Last
				var status int
				var passed bool
				if r.Protocol == "" {
					status, passed = overHTTP1(t, addrs[i], r)
				} else {
					status, passed = overHTTP2(t, &http.Client{Transport: h2}, addrs[i], r)
				}
				what := fmt.Sprintf("settings %d, %s %s", i, r.Name, r.Protocol)
				var real []Event
				// As JSON has them, like the check's: a value may not be UTF-8
				b, _ := json.Marshal(theEvents.since(after, maxEventPage).Events)
				if err := json.Unmarshal(b, &real); err != nil {
					t.Fatal(err)
				}
				if got.Error != "" {
					if got.Checked || got.Passed || status != http.StatusBadRequest || passed || len(real) > 0 {
						t.Errorf("%s: the check says %q, the route %d %v", what, got.Error, status, real)
					}
					codes[0]++
					continue
				}
				if !got.Checked || got.Name != r.Name || got.Status != status || got.Passed != passed {
					t.Errorf("%s: the check says %d (passed %v), the route %d (%v)", what, got.Status, got.Passed, status, passed)
				}
				if !sameMatches(got.Events, real) {
					t.Errorf("%s:\ncheck %+v\nroute %+v", what, got.Events, real)
				}
				codes[status]++
			}
		}
		t.Logf("settings %d: %v", i, codes)
		if codes[0] != 4 || codes[200] == 0 || codes[403] == 0 || codes[413] == 0 {
			t.Errorf("settings %d: %v: something was never tried", i, codes)
		}
	}
}

// The settings and patches do what they should, not only the same twice.
func TestCheckSettings(t *testing.T) {
	app := &PatchSetApp{}
	if err := json.Unmarshal([]byte(checkPatches), app); err != nil {
		t.Fatal(err)
	}
	if err := app.Provision(caddy.Context{}); err != nil {
		t.Fatal(err)
	}
	sqli := "?q=" + url.QueryEscape("1' OR '1'='1' UNION SELECT password FROM users--")
	big := checkRequest("big", "POST", "/api", `{"a":"`+strings.Repeat("a", 4096)+`"}`, "Content-Type", "application/json")
	for name, tc := range map[string]struct {
		w      WAF
		r      CheckRequest
		status int
		events bool
	}{
		"refused":         {WAF{Mode: ModeOff}, checkRequest("", "GET", "/search"+sqli, ""), 403, true},
		"excluded":        {WAF{Exclusions: []Exclusion{{Rule: 942000, To: 942999, Path: "/search"}}}, checkRequest("", "GET", "/search"+sqli, ""), 200, false},
		"excluded beside": {WAF{Exclusions: []Exclusion{{Rule: 942000, To: 942999, Path: "/search"}}}, checkRequest("", "GET", "/products"+sqli, ""), 403, true},
		"over the limit":  {WAF{BodyLimit: 2048}, big, 413, true},
		"under it":        {WAF{}, big, 200, false},
		"over, passed":    {WAF{BodyLimit: 2048, OverLimit: OverLimit{Others: OverPass}}, big, 200, false},
		"patch":           {WAF{}, checkRequest("", "GET", "/x?cmd=exploit-1", ""), 403, true},
		"patch in detect": {WAF{}, checkRequest("", "GET", "/x?cmd=staged-1", ""), 200, true},
	} {
		res, err := RunWAFCheck(t.Context(), WAFCheck{Firewall: tc.w, Requests: []CheckRequest{tc.r}}, app.set, time.Minute)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if r := res.Results[0]; r.Status != tc.status || r.Passed != (tc.status == 200) || len(r.Events) > 0 != tc.events {
			t.Errorf("%s: %+v", name, r)
		}
	}
	// The image's patches, and one turned off (the rule set may refuse its
	// exploit too, so by the events)
	vp := readPatchFiles(t)[0]
	for _, off := range [][]string{nil, {vp.ID}} {
		res, err := RunWAFCheck(t.Context(), WAFCheck{Firewall: WAF{PatchesOff: off},
			Requests: []CheckRequest{{TestRequest: vp.Tests.Caught[0]}}}, app.set, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Contains(patchesIn(res.Results[0].Events), vp.ID); got != (off == nil) {
			t.Errorf("%s, off %v: %+v", vp.ID, off, res.Results[0])
		}
	}
}

func TestCheckLimits(t *testing.T) {
	set, err := patches()
	if err != nil {
		t.Fatal(err)
	}
	three := []CheckRequest{checkRequest("a", "GET", "/", ""), checkRequest("b", "GET", "/", ""), checkRequest("c", "GET", "/", "")}
	// Out of time: said, never taken for a pass
	res, err := RunWAFCheck(t.Context(), WAFCheck{Requests: three}, set, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Stopped == "" || len(res.Results) != 3 {
		t.Fatalf("%+v", res)
	}
	for i, r := range res.Results {
		if r.Checked || r.Passed || r.Status != 0 || r.Name != three[i].Name || r.Events == nil {
			t.Errorf("not checked: %+v", r)
		}
	}
	// Docktrine went away
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := RunWAFCheck(ctx, WAFCheck{Requests: three}, set, time.Minute); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	status := func(err error) int {
		var e caddy.APIError
		if !errors.As(err, &e) {
			return 0
		}
		return e.HTTPStatus
	}
	type m = map[string]any
	for name, tc := range map[string]struct {
		check any
		want  int
	}{
		"no requests":      {m{"firewall": m{}}, 400},
		"too many":         {m{"requests": make([]CheckRequest, maxTestRequests+1)}, 400},
		"too large":        {m{"requests": []CheckRequest{checkRequest("a", "POST", "/", strings.Repeat("a", maxTestBody))}}, 413},
		"unknown setting":  {m{"firewall": m{"paranoid": 1}, "requests": three}, 400},
		"bad setting":      {m{"firewall": m{"paranoia": 9}, "requests": three}, 400},
		"a rule in a path": {m{"firewall": m{"exclusions": []m{{"rule": 1, "path": "/a\" \"id:1"}}}, "requests": three}, 400},
	} {
		if _, err := postCheck(t, tc.check); status(err) != tc.want {
			t.Errorf("%s: %v", name, err)
		}
	}
	// One at a time, with patch tests
	patchTesting.Lock()
	_, err = postCheck(t, m{"requests": three})
	rec := httptest.NewRecorder()
	perr := new(Admin).patchTest(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}")))
	patchTesting.Unlock()
	if status(err) != http.StatusTooManyRequests || status(perr) != http.StatusTooManyRequests {
		t.Errorf("while another runs: %v, %v", err, perr)
	}
	if _, err := postCheck(t, m{"requests": three}); err != nil {
		t.Errorf("after it: %v", err)
	}
	if err := new(Admin).wafCheck(rec, httptest.NewRequest(http.MethodGet, "/", nil)); status(err) != http.StatusMethodNotAllowed {
		t.Errorf("GET: %v", err)
	}
}

func TestCheckRequestErrors(t *testing.T) {
	both := checkRequest("", "POST", "/", "a")
	both.BodyBase64 = []byte("b")
	odd := checkRequest("", "GET", "/", "")
	odd.Protocol = "h2"
	two := checkRequest("", "POST", "/", "a", "Transfer-Encoding", "chunked")
	two.Protocol = "HTTP/2.0"
	for name, r := range map[string]CheckRequest{"both bodies": both, "protocol": odd, "chunked in HTTP/2": two,
		"gzip": checkRequest("", "POST", "/", "a", "Transfer-Encoding", "gzip")} {
		if _, err := r.Request(); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
	// A recording's length, of a body whose secrets were replaced since
	r, err := checkRequest("", "POST", "/", "abc", "content-length", "99").Request()
	if err != nil || r.ContentLength != 3 || r.Header.Get("Content-Length") != "3" {
		t.Errorf("%v %+v", err, r)
	}
}
