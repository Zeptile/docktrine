package docktrine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/caddyserver/caddy/v2"
)

func newWAF(t testing.TB, w *WAF) *WAF {
	t.Helper()
	if w.Route == "" {
		w.Route = "7"
	}
	if err := w.Provision(caddy.Context{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Cleanup() })
	return w
}

// backend answers with what it got, so a test sees the request it passed on.
type backend struct {
	called bool
	body   []byte
}

func (b *backend) ServeHTTP(w http.ResponseWriter, r *http.Request) error {
	b.called = true
	b.body, _ = io.ReadAll(r.Body)
	w.Header().Set("X-Backend", "yes")
	w.WriteHeader(http.StatusTeapot)
	w.Write([]byte("from the backend"))
	return nil
}

type served struct {
	rec     *httptest.ResponseRecorder
	err     error
	backend *backend
	events  []Event
}

func serve(t testing.TB, w *WAF, r *http.Request) served {
	t.Helper()
	theEvents = newEvents(EventRingSize)
	b := &backend{}
	rec := httptest.NewRecorder()
	err := w.ServeHTTP(rec, r, b)
	return served{rec, err, b, theEvents.since(0, maxEventPage).Events}
}

func browser(r *http.Request) *http.Request {
	r.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0")
	r.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	r.Header.Set("Accept-Language", "en-CA,en;q=0.5")
	r.Header.Set("Accept-Encoding", "gzip, deflate, br")
	return r
}

func get(target string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, target, nil)
	r.Host = "shop.example.com"
	return browser(r)
}

func post(target, contentType string, body []byte) *http.Request {
	r := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	r.Host = "shop.example.com"
	r.Header.Set("Content-Type", contentType)
	return browser(r)
}

func ruleIDs(events []Event) []int {
	var ids []int
	for _, e := range events {
		ids = append(ids, e.RuleID)
	}
	return ids
}

func TestAttacksAreSeen(t *testing.T) {
	w := newWAF(t, &WAF{Mode: ModeDetect})
	for name, tc := range map[string]struct {
		r      *http.Request
		family int // the rule file's number: 942 for 942100 and the like
	}{
		"sql injection":  {get("/products?id=" + url.QueryEscape("1' OR '1'='1' UNION SELECT username, password FROM users--")), 942},
		"path traversal": {get("/download?file=" + url.QueryEscape("../../../../etc/passwd")), 930},
		"remote command": {post("/ping", "application/x-www-form-urlencoded", []byte("host="+url.QueryEscape("127.0.0.1; cat /etc/passwd"))), 932},
		"sqli in json":   {post("/api/login", "application/json", []byte(`{"user":"admin' OR 1=1--","password":"x"}`)), 942},
	} {
		t.Run(name, func(t *testing.T) {
			s := serve(t, w, tc.r)
			if s.err != nil || !s.backend.called || s.rec.Code != http.StatusTeapot {
				t.Fatalf("detect changed the response: %v, %d", s.err, s.rec.Code)
			}
			found := false
			for _, e := range s.events {
				if e.RuleID/1000 == tc.family {
					found = true
				}
				if e.Blocked || !e.WouldBlock || e.Route != "7" || e.RequestID == "" || e.Host != "shop.example.com" || e.Client == "" {
					t.Errorf("event %+v", e)
				}
				if anomalyRule(e.RuleID) {
					t.Errorf("anomaly rule %d is an event", e.RuleID)
				}
			}
			if !found {
				t.Fatalf("no %dxxx rule among %v", tc.family, ruleIDs(s.events))
			}
			t.Logf("%v: %s", ruleIDs(s.events), s.events[0].Message)
		})
	}
}

func TestOrdinaryRequestsPass(t *testing.T) {
	w := newWAF(t, &WAF{Mode: ModeBlock})
	var upload bytes.Buffer
	mw := multipart.NewWriter(&upload)
	mw.WriteField("title", "Holiday photos, Québec 2026")
	f, _ := mw.CreateFormFile("photo", "IMG_0042.jpg")
	png := make([]byte, 64<<10)
	for i := range png {
		png[i] = byte(i * 31)
	}
	f.Write(png)
	mw.Close()

	cases := map[string]*http.Request{
		"page":       get("/en/products/blue-shirt?size=m&colour=navy&page=2"),
		"assets":     get("/_next/static/chunks/app/page-4c1e2f.js"),
		"search":     get("/search?q=" + url.QueryEscape("what's the best espresso machine?")),
		"form":       post("/contact", "application/x-www-form-urlencoded", []byte("name=Jane+O%27Neil&email=jane%40example.com&message=Hello%2C+could+you+call+me+back+tomorrow%3F+Thanks%21")),
		"json":       post("/api/orders", "application/json", []byte(`{"items":[{"sku":"A-12","qty":2}],"note":"Leave it at the door, please.","coupon":null,"gift":false}`)),
		"upload":     post("/photos", mw.FormDataContentType(), upload.Bytes()),
		"binary put": post("/files/backup.bin", "application/octet-stream", png),
	}
	for name, r := range cases {
		t.Run(name, func(t *testing.T) {
			s := serve(t, w, r)
			if s.err != nil || !s.backend.called {
				t.Fatalf("refused: %v; events %+v", s.err, s.events)
			}
			if len(s.events) > 0 {
				t.Fatalf("events for an ordinary request: %+v", s.events)
			}
		})
	}
}

func TestDetectPassesTheBodyOn(t *testing.T) {
	big := bytes.Repeat([]byte(`{"k":"0123456789"},`), 1<<12) // 76 KiB
	for _, limit := range []int64{1 << 10, 1 << 20} {
		w := newWAF(t, &WAF{Mode: ModeDetect, BodyLimit: limit})
		body := append(append([]byte(`[`), big...), []byte(`{}]`)...)
		s := serve(t, w, post("/api/bulk", "application/json", body))
		if s.err != nil || !bytes.Equal(s.backend.body, body) || s.rec.Body.String() != "from the backend" || s.rec.Header().Get("X-Backend") != "yes" {
			t.Fatalf("limit %d: the body or response changed (%d of %d bytes, %v)", limit, len(s.backend.body), len(body), s.err)
		}
	}
}

func TestBlock(t *testing.T) {
	w := newWAF(t, &WAF{Mode: ModeBlock})
	s := serve(t, w, get("/products?id="+url.QueryEscape("1' UNION SELECT password FROM users--")))
	if s.err != nil || s.rec.Code != http.StatusForbidden || s.backend.called {
		t.Fatalf("not blocked: %d %v", s.rec.Code, s.err)
	}
	if len(s.events) == 0 || !s.events[0].Blocked || !s.events[0].WouldBlock {
		t.Fatalf("events %+v", s.events)
	}
	id := s.events[0].RequestID
	if s.rec.Header().Get(RequestIDHeader) != id || !strings.Contains(s.rec.Body.String(), "<code>"+id+"</code>") ||
		!strings.HasPrefix(s.rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("page %v %q", s.rec.Header(), s.rec.Body)
	}

	// An API client gets JSON
	r := get("/products?id=" + url.QueryEscape("1' UNION SELECT password FROM users--"))
	r.Header.Set("Accept", "application/json")
	s = serve(t, w, r)
	var body struct {
		Status    int    `json:"status"`
		RequestID string `json:"request_id"`
	}
	if err := json.Unmarshal(s.rec.Body.Bytes(), &body); err != nil || body.Status != 403 ||
		body.RequestID != s.events[0].RequestID || s.rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("json %v %q", err, s.rec.Body)
	}
}

func TestWantsJSON(t *testing.T) {
	for accept, want := range map[string]bool{
		"application/json": true, "application/problem+json, */*": true, "": false, "*/*": false,
		"text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8": false,
		"text/html, application/json":                                     false,
	} {
		if wantsJSON(accept) != want {
			t.Errorf("%q: %v", accept, !want)
		}
	}
}

func TestOverLimit(t *testing.T) {
	var upload bytes.Buffer
	mw := multipart.NewWriter(&upload)
	f, _ := mw.CreateFormFile("file", "video.mp4")
	f.Write(bytes.Repeat([]byte{0, 1, 2, 3, 0xff}, 1<<12))
	mw.Close()
	jsonBody := []byte(`{"pad":"` + strings.Repeat("a", 4<<10) + `"}`)

	for _, tc := range []struct {
		name, mode, contentType string
		body                    []byte
		over                    OverLimit
		passed                  bool
		events                  int
		overLimit               string
	}{
		{"upload passes in block", ModeBlock, mw.FormDataContentType(), upload.Bytes(), OverLimit{}, true, 0, ""},
		{"json refused in block", ModeBlock, "application/json", jsonBody, OverLimit{}, false, 1, OverRefuse},
		{"json logged in detect", ModeDetect, "application/json", jsonBody, OverLimit{}, true, 1, OverRefuse},
		{"json passes when set", ModeBlock, "application/json", jsonBody, OverLimit{Others: OverPass}, true, 0, ""},
		{"upload refused when set", ModeBlock, mw.FormDataContentType(), upload.Bytes(), OverLimit{Uploads: OverRefuse}, false, 1, OverRefuse},
		{"own upload types", ModeBlock, "application/json", jsonBody, OverLimit{UploadTypes: []string{"application/json"}}, true, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWAF(t, &WAF{Mode: tc.mode, BodyLimit: 1 << 10, OverLimit: tc.over})
			s := serve(t, w, post("/x", tc.contentType, tc.body))
			if s.backend.called != tc.passed {
				t.Fatalf("passed %v, want %v (%v)", s.backend.called, tc.passed, s.err)
			}
			if tc.passed && !bytes.Equal(s.backend.body, tc.body) {
				t.Fatalf("got %d of %d bytes", len(s.backend.body), len(tc.body))
			}
			if !tc.passed && (s.err != nil || s.rec.Code != http.StatusRequestEntityTooLarge ||
				s.rec.Header().Get(RequestIDHeader) != s.events[0].RequestID) {
				t.Fatalf("refused with %d %v", s.rec.Code, s.err)
			}
			if len(s.events) != tc.events {
				t.Fatalf("events %+v", s.events)
			}
			if tc.events > 0 && (s.events[0].OverLimit != tc.overLimit || s.events[0].RuleID != 0 || !s.events[0].WouldBlock) {
				t.Fatalf("event %+v", s.events[0])
			}
		})
	}
}

func TestExclusions(t *testing.T) {
	attack := "/search?q=" + url.QueryEscape("1' UNION SELECT password FROM users--")
	s := serve(t, newWAF(t, &WAF{Mode: ModeDetect}), get(attack))
	if len(s.events) == 0 {
		t.Fatal("no events")
	}
	var excl []Exclusion
	for _, e := range s.events {
		excl = append(excl, Exclusion{Rule: e.RuleID})
	}

	if s := serve(t, newWAF(t, &WAF{Mode: ModeBlock, Exclusions: excl}), get(attack)); len(s.events) > 0 || !s.backend.called {
		t.Fatalf("excluded everywhere: %v, %v", ruleIDs(s.events), s.err)
	}
	for i := range excl {
		excl[i].Path = "/search"
	}
	w := newWAF(t, &WAF{Mode: ModeBlock, Exclusions: excl})
	if s := serve(t, w, get(attack)); len(s.events) > 0 || !s.backend.called {
		t.Fatalf("excluded under /search: %v, %v", ruleIDs(s.events), s.err)
	}
	if s := serve(t, w, get(strings.Replace(attack, "/search", "/other", 1))); len(s.events) == 0 || s.backend.called {
		t.Fatalf("excluded outside /search too")
	}
}

func TestExclusionOfARange(t *testing.T) {
	attack := "/search?q=" + url.QueryEscape("1' UNION SELECT password FROM users--")
	w := newWAF(t, &WAF{Mode: ModeBlock, Exclusions: []Exclusion{{Rule: 930000, To: 944999, Path: "/search"}}})
	if s := serve(t, w, get(attack)); len(s.events) > 0 || !s.backend.called {
		t.Fatalf("under /search: %v, %v", ruleIDs(s.events), s.err)
	}
	if s := serve(t, w, get(strings.Replace(attack, "/search", "/other", 1))); len(s.events) == 0 || s.backend.called {
		t.Fatal("excluded outside /search too")
	}
	// What's outside the range still runs there
	r := get("/search")
	r.Method = http.MethodDelete
	if s := serve(t, w, r); s.backend.called {
		t.Fatal("911100 is off too")
	}
	w = newWAF(t, &WAF{Mode: ModeBlock, Exclusions: []Exclusion{{Rule: 930000, To: 944999}}})
	if s := serve(t, w, get(attack)); len(s.events) > 0 || !s.backend.called {
		t.Fatalf("everywhere: %v, %v", ruleIDs(s.events), s.err)
	}
	if err := (&WAF{Mode: ModeBlock, Exclusions: []Exclusion{{Rule: 944999, To: 930000}}}).Validate(); err == nil {
		t.Fatal("a range that ends before it starts is valid")
	}
}

func TestParanoia(t *testing.T) {
	// 942430 (restricted characters) is paranoia level 2
	target := "/?q=" + url.QueryEscape("a()b()c()d()e()f()g()h()i()j()k()l()m()n()")
	if s := serve(t, newWAF(t, &WAF{Mode: ModeDetect, Paranoia: 1}), get(target)); len(s.events) != 0 {
		t.Fatalf("paranoia 1: %v", ruleIDs(s.events))
	}
	if s := serve(t, newWAF(t, &WAF{Mode: ModeDetect, Paranoia: 2}), get(target)); len(s.events) == 0 {
		t.Fatal("paranoia 2: nothing")
	}
}

func TestOneWAFPerSetting(t *testing.T) {
	a := newWAF(t, &WAF{Route: "1", Mode: ModeDetect})
	b := newWAF(t, &WAF{Route: "2", Mode: ModeDetect, Paranoia: 1, BodyLimit: DefaultBodyLimit})
	c := newWAF(t, &WAF{Route: "3", Mode: ModeDetect, Paranoia: 2})
	if a.waf != b.waf || a.waf == c.waf {
		t.Fatal("WAFs aren't shared by setting")
	}
	off := newWAF(t, &WAF{Mode: ModeOff})
	if off.waf != nil {
		t.Fatal("off built a WAF")
	}
}

func TestValidate(t *testing.T) {
	for _, w := range []WAF{
		{Mode: "on"},
		{Mode: ModeDetect, Paranoia: 5},
		{Mode: ModeDetect, BodyLimit: -1},
		{Mode: ModeDetect, BodyLimit: 2 << 30},
		{Mode: ModeDetect, OverLimit: OverLimit{Uploads: "drop"}},
		{Mode: ModeDetect, OverLimit: OverLimit{UploadTypes: []string{"video"}}},
		{Mode: ModeDetect, Exclusions: []Exclusion{{Rule: 0}}},
		{Mode: ModeDetect, Exclusions: []Exclusion{{Rule: 942100, Path: "search"}}},
		{Mode: ModeDetect, Exclusions: []Exclusion{{Rule: 942100, Path: `/x" "id:1,phase:1,allow`}}},
	} {
		if err := w.Validate(); err == nil {
			t.Errorf("%+v: no error", w)
		}
	}
}

func TestEventRing(t *testing.T) {
	ev := newEvents(4)
	add := func(n int) {
		for range n {
			ev.add([]Event{{Route: "1"}})
		}
	}
	if p := ev.since(0, 10); p.Last != 0 || len(p.Events) != 0 {
		t.Fatalf("empty: %+v", p)
	}
	add(3)
	if p := ev.since(1, 10); p.Last != 3 || len(p.Events) != 2 || p.Events[0].Seq != 2 || p.Lost != 0 {
		t.Fatalf("after 1: %+v", p)
	}
	add(4) // 7 in all; 4 to 7 kept
	p := ev.since(1, 3)
	if p.Lost != 2 || len(p.Events) != 3 || p.Events[0].Seq != 4 || !p.More {
		t.Fatalf("lapped: %+v", p)
	}
	if p := ev.since(6, 10); len(p.Events) != 1 || p.Events[0].Seq != 7 || p.More {
		t.Fatalf("after 6: %+v", p)
	}
	if p := ev.since(100, 10); len(p.Events) != 0 {
		t.Fatalf("after a restart: %+v", p)
	}
}

func TestTruncate(t *testing.T) {
	if got := truncate("ééé", 3); got != "é…" {
		t.Fatalf("got %q", got)
	}
	if got := truncate("abc", 3); got != "abc" {
		t.Fatalf("got %q", got)
	}
}

// BenchmarkInspect is what inspecting costs by request shape: a GET, and
// JSON bodies by number of fields and their length. Cost follows the text
// in arguments, not the bytes: lb/README.md has the numbers.
func BenchmarkInspect(b *testing.B) {
	w := newWAF(b, &WAF{Mode: ModeDetect, BodyLimit: 16 << 20})
	theEvents = newEvents(EventRingSize)
	b.Run("GET", func(b *testing.B) {
		for range b.N {
			w.ServeHTTP(httptest.NewRecorder(), get("/products?id=42&colour=navy&q=blue+shirt"), &backend{})
		}
	})
	for _, fields := range []int{10, 100, 1000} {
		for _, length := range []int{8, 1000} {
			var parts []string
			for i := range fields {
				parts = append(parts, fmt.Sprintf(`"k%d":"%s"`, i, strings.Repeat("abc def ", length/8)))
			}
			body := []byte("{" + strings.Join(parts, ",") + "}")
			b.Run(fmt.Sprintf("json_%d_fields_of_%d_bytes_%d_KiB", fields, length, len(body)>>10), func(b *testing.B) {
				for range b.N {
					w.ServeHTTP(httptest.NewRecorder(), post("/api", "application/json", body), &backend{})
				}
			})
		}
	}
}
