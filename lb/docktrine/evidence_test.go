package docktrine

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

var sqli = "id=" + url.QueryEscape("1' OR '1'='1' UNION SELECT password FROM users--")

// newAnswered gives a test counters of its own, with a clock.
func newAnswered(t testing.TB, size int) *time.Duration {
	old, now := theAnswered, new(time.Duration)
	theAnswered = newLimitStore(size)
	theAnswered.now = func() time.Duration { return *now }
	t.Cleanup(func() { theAnswered = old })
	return now
}

func answering(status int) caddyhttp.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) error {
		w.WriteHeader(status)
		return nil
	}
}

// evidenceOf sends a request and returns its events' evidence.
func evidenceOf(t *testing.T, w *WAF, r *http.Request, next caddyhttp.Handler) *Evidence {
	t.Helper()
	theEvents = newEvents(100)
	func() {
		defer func() { _ = recover() }()
		_ = w.ServeHTTP(httptest.NewRecorder(), r, next)
	}()
	evs := theEvents.since(0, 100).Events
	if len(evs) == 0 {
		return nil
	}
	for _, e := range evs {
		if e.Evidence == nil || *e.Evidence != *evs[0].Evidence {
			t.Fatalf("a request's events differ: %+v", evs)
		}
	}
	return evs[0].Evidence
}

func TestEvidence(t *testing.T) {
	now := newAnswered(t, 1000)
	w := newWAF(t, &WAF{Mode: ModeDetect})
	const me = "203.0.113.1"
	visit := func(client string, status int) {
		t.Helper()
		if ev := evidenceOf(t, w, from(get("/products"), client), answering(status)); ev != nil {
			t.Fatalf("an ordinary request made an event: %+v", ev)
		}
	}
	attack := func(w *WAF, client string, status int) Evidence {
		t.Helper()
		ev := evidenceOf(t, w, from(get("/products?"+sqli), client), answering(status))
		if ev == nil {
			t.Fatal("no event")
		}
		return *ev
	}

	if ev := attack(w, me, 200); ev != (Evidence{Status: 200}) {
		t.Fatalf("a stranger: %+v", ev)
	}
	// Answered well or not, one that matched doesn't count, nor do
	// redirects and refusals
	for _, status := range []int{200, 204, 304, 301, 302, 400, 404, 500, 101} {
		visit(me, status)
	}
	if ev := attack(w, me, 404); ev != (Evidence{Status: 404, ClientOK: 3}) {
		t.Fatalf("after 3: %+v", ev)
	}
	if ev := attack(w, "203.0.113.2", 200); ev.ClientOK != 0 {
		t.Fatalf("someone else: %+v", ev)
	}
	other := newWAF(t, &WAF{Route: "8", Mode: ModeDetect})
	if ev := attack(other, me, 200); ev.ClientOK != 0 {
		t.Fatalf("another route: %+v", ev)
	}
	// An IPv6 visitor is a /64
	visit("2001:db8::1", 200)
	if ev := attack(w, "2001:db8::2", 200); ev.ClientOK != 1 {
		t.Fatalf("the same /64: %+v", ev)
	}
	// The same route in block goes on from there; refused never got there
	block := newWAF(t, &WAF{Mode: ModeBlock})
	if ev := attack(block, me, 200); ev != (Evidence{ClientOK: 3}) {
		t.Fatalf("blocked: %+v", ev)
	}

	// Over the last hour, and capped
	*now += 2 * time.Hour
	if ev := attack(w, me, 200); ev.ClientOK != 0 {
		t.Fatalf("2 hours later: %+v", ev)
	}
	for range answeredCap + 50 {
		theAnswered.count(w.answeredKey(me), answeredCap, answeredFor)
	}
	if ev := attack(w, me, 200); ev.ClientOK != answeredCap {
		t.Fatalf("capped: %+v", ev)
	}
	*now += 90 * time.Minute
	if ev := attack(w, me, 200); ev.ClientOK != answeredCap/2 {
		t.Fatalf("half of the last window: %+v", ev)
	}
}

func TestEvidenceCredentials(t *testing.T) {
	newAnswered(t, 1000)
	w := newWAF(t, &WAF{Mode: ModeDetect})
	for name, want := range map[string]bool{"Cookie": true, "Authorization": true, "X-Api-Key": false} {
		r := get("/products?" + sqli)
		r.Header.Set(name, "session=hunter2")
		if ev := evidenceOf(t, w, r, answering(200)); ev == nil || ev.Credentials != want {
			t.Errorf("%s: %+v", name, ev)
		}
		b, _ := json.Marshal(theEvents.since(0, 100))
		if strings.Contains(string(b), "hunter2") {
			t.Errorf("%s: its value is in the events: %s", name, b)
		}
	}
}

// Every way a handler can end gives a status.
func TestEvidenceStatus(t *testing.T) {
	newAnswered(t, 1000)
	w := newWAF(t, &WAF{Mode: ModeDetect})
	for name, tc := range map[string]struct {
		next caddyhttp.HandlerFunc
		want int
	}{
		"early hints": {func(w http.ResponseWriter, _ *http.Request) error {
			w.WriteHeader(103)
			w.WriteHeader(404)
			return nil
		}, 404},
		"websocket":   {answering(101), 101},
		"only a body": {func(w http.ResponseWriter, _ *http.Request) error { _, err := w.Write([]byte("x")); return err }, 200},
		"copied": {func(w http.ResponseWriter, _ *http.Request) error {
			_, err := io.Copy(w, struct{ io.Reader }{strings.NewReader("x")})
			return err
		}, 200},
		"nothing":     {func(http.ResponseWriter, *http.Request) error { return nil }, 200},
		"no backend":  {func(http.ResponseWriter, *http.Request) error { return caddyhttp.Error(502, fmt.Errorf("dial")) }, 502},
		"other error": {func(http.ResponseWriter, *http.Request) error { return fmt.Errorf("other") }, 500},
		"cut":         {func(http.ResponseWriter, *http.Request) error { panic(http.ErrAbortHandler) }, 502},
		"failed later": {func(w http.ResponseWriter, _ *http.Request) error {
			w.WriteHeader(200)
			return fmt.Errorf("the client left")
		}, 200},
	} {
		if ev := evidenceOf(t, w, get("/?"+sqli), tc.next); ev == nil || ev.Status != tc.want {
			t.Errorf("%s: %+v, want %d", name, ev, tc.want)
		}
	}
}

// Limits, bans and patch tests have no evidence: the fields aren't there,
// instead of zero.
func TestNoEvidenceIsLeftOut(t *testing.T) {
	b, _ := json.Marshal(Event{RuleID: RuleRateLimit})
	for _, f := range []string{"status", "client_ok", "credentials"} {
		if strings.Contains(string(b), `"`+f+`"`) {
			t.Errorf("%s in %s", f, b)
		}
	}
	b, _ = json.Marshal(Event{Evidence: &Evidence{}})
	if !strings.Contains(string(b), `"status":0,"client_ok":0,"credentials":false`) {
		t.Errorf("zero isn't said: %s", b)
	}
	newAnswered(t, 1000)
	w := newWAF(t, &WAF{Mode: ModeDetect})
	w.sink = newEvents(10)
	for _, target := range []string{"/", "/?" + sqli} {
		if err := w.ServeHTTP(httptest.NewRecorder(), get(target), answering(200)); err != nil {
			t.Fatal(err)
		}
	}
	evs := w.sink.since(0, 10).Events
	if len(evs) == 0 || evs[0].Evidence != nil || theAnswered.len() != 0 {
		t.Errorf("a test's: %+v, %d counted", evs, theAnswered.len())
	}
}

// Full, the visitors not seen for longest are forgotten, not those still
// coming, and asking about a stranger doesn't push anyone out.
func TestAnsweredFull(t *testing.T) {
	const size = 16 * limitShards
	now := newAnswered(t, size)
	w := newWAF(t, &WAF{Mode: ModeDetect})
	customer := w.answeredKey("203.0.113.1")
	count := func(k limitKey) { theAnswered.count(k, answeredCap, answeredFor) }
	for i := range 50 * size {
		*now += time.Millisecond
		count(limitKey{w.answered, uint64(i)})
		if i%10 == 0 {
			count(customer)
		}
	}
	if n := theAnswered.len(); n > size {
		t.Fatalf("%d counters in a store of %d", n, size)
	}
	for i := range 10 * size {
		theAnswered.seen(limitKey{w.answered, uint64(1<<40 + i)})
	}
	ev := evidenceOf(t, w, from(get("/?"+sqli), "203.0.113.1"), answering(200))
	if ev == nil || ev.ClientOK != answeredCap {
		t.Fatalf("a customer still coming: %+v", ev)
	}
	if n := theAnswered.seen(limitKey{w.answered, 1}); n != 0 {
		t.Fatalf("the oldest is still there: %d", n)
	}
}

// Through a real Caddy and its reverse_proxy: a stream and a websocket log
// their event while they're open, an app that never answers once the
// visitor leaves, and a config load neither loses a waiting event nor
// resets the counts.
func TestEvidenceThroughCaddy(t *testing.T) {
	newAnswered(t, 1000)
	theEvents = newEvents(100)
	asked, release := make(chan string, 10), make(chan struct{})
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/ws":
			c, rw, err := w.(http.Hijacker).Hijack()
			if err != nil {
				return
			}
			defer c.Close()
			rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\n\r\n")
			rw.Flush()
			io.Copy(c, rw)
		case "/never":
			asked <- r.URL.Path
			<-r.Context().Done()
		case "/slow":
			asked <- r.URL.Path
			<-release
			w.WriteHeader(201)
		}
	}))
	defer app.Close()
	addr := freeAddr(t)
	load := func(body string) {
		t.Helper()
		cfg := fmt.Sprintf(`{"admin": {"disabled": true, "config": {"persist": false}}, "apps": {"http": {"servers": {"main": {
			"listen": [%q], "automatic_https": {"disable": true}, "routes": [{"handle": [
				{"handler": "docktrine_traffic", "route": "ev"},
				{"handler": "docktrine_waf", "route": "ev", "mode": "detect", "body_limit": %s},
				{"handler": "reverse_proxy", "upstreams": [{"dial": %q}]}]}]}}}}}`, addr, body, app.Listener.Addr())
		if err := caddy.Load([]byte(cfg), true); err != nil {
			t.Fatal(err)
		}
	}
	load("131072")
	defer caddy.Stop()

	var after uint64
	// next waits for the next request's evidence
	next := func(path string) Evidence {
		t.Helper()
		for range 250 {
			if evs := theEvents.since(after, 100).Events; len(evs) > 0 {
				after = evs[len(evs)-1].Seq
				if evs[0].Path != path || evs[0].Evidence == nil {
					t.Fatalf("not %s: %+v", path, evs[0])
				}
				return *evs[0].Evidence
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("no event for %s", path)
		return Evidence{}
	}
	none := func(when string) {
		t.Helper()
		time.Sleep(100 * time.Millisecond)
		if evs := theEvents.since(after, 100).Events; len(evs) > 0 {
			t.Fatalf("%s: %+v", when, evs[0])
		}
	}
	// send leaves the connection open
	send := func(path, headers string) net.Conn {
		t.Helper()
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: shop.example.com\r\nUser-Agent: Mozilla/5.0\r\nAccept: */*\r\n%s\r\n", path, headers)
		return c
	}
	ordinary := func() {
		t.Helper()
		c := send("/", "")
		defer c.Close()
		if res, err := http.ReadResponse(bufio.NewReader(c), nil); err != nil || res.StatusCode != 200 {
			t.Fatalf("%v %v", res, err)
		}
	}

	ordinary()
	none("an ordinary request")

	stream := send("/stream?"+sqli, "Cookie: a=b\r\n")
	if ev := next("/stream"); ev != (Evidence{200, 1, true}) {
		t.Errorf("an open stream: %+v", ev)
	}
	stream.Close()

	ws := send("/ws?"+sqli, "Connection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n")
	if ev := next("/ws"); ev != (Evidence{101, 1, false}) {
		t.Errorf("an open websocket: %+v", ev)
	}
	// It still works both ways
	br := bufio.NewReader(ws)
	if res, err := http.ReadResponse(br, nil); err != nil || res.StatusCode != 101 {
		t.Fatalf("%v %v", res, err)
	}
	fmt.Fprint(ws, "ping")
	echo := make([]byte, 4)
	ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(br, echo); err != nil || string(echo) != "ping" {
		t.Errorf("the websocket's echo: %q %v", echo, err)
	}
	ws.Close()

	never := send("/never?"+sqli, "")
	<-asked
	none("before an answer")
	never.Close()
	if ev := next("/never"); ev.Status != 499 {
		t.Errorf("never answered: %+v", ev)
	}

	// A load while a request waits for its answer
	slow := send("/slow?"+sqli, "")
	<-asked
	load("65536")
	none("during the load")
	close(release)
	if ev := next("/slow"); ev != (Evidence{201, 1, false}) {
		t.Errorf("answered after a load: %+v", ev)
	}
	slow.Close()
	ordinary()
	again := send("/stream?"+sqli, "")
	if ev := next("/stream"); ev != (Evidence{200, 2, false}) {
		t.Errorf("counts after a load: %+v", ev)
	}
	again.Close()
}

// What an ordinary request pays: the firewall's own handler without the
// rules, full with visitors.
func BenchmarkEvidence(b *testing.B) {
	newAnswered(b, maxAnswered)
	began := time.Now()
	theAnswered.now = func() time.Duration { return time.Since(began) }
	w := &WAF{answered: limitID("answered", "7")}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for i := range 2 * maxAnswered {
		theAnswered.count(limitKey{w.answered, uint64(i)}, answeredCap, answeredFor)
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	r, rec, next := get("/"), httptest.NewRecorder(), answering(200)
	b.Run("without", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = next.ServeHTTP(rec, r)
		}
	})
	b.Run("with", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = w.serve(rec, r, next, "203.0.113.1", nil)
		}
		b.ReportMetric(float64(after.HeapAlloc-before.HeapAlloc)/(1<<20), "MiB-full")
	})
}
