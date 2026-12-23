package docktrine

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

// limited is a limit with a store and a clock of its own.
type limited struct {
	*Limit
	clock time.Duration
}

func newLimit(t testing.TB, size int, limits ...RateLimit) *limited {
	t.Helper()
	l := &limited{Limit: &Limit{Route: "7", Limits: limits, store: newLimitStore(size), sink: newEvents(EventRingSize)}}
	l.store.now = func() time.Duration { return l.clock }
	if err := l.Provision(caddy.Context{}); err != nil {
		t.Fatal(err)
	}
	return l
}

func from(r *http.Request, client string) *http.Request {
	vars := map[string]any{caddyhttp.ClientIPVarKey: client}
	return r.WithContext(context.WithValue(r.Context(), caddyhttp.VarsCtxKey, vars))
}

func (l *limited) send(t testing.TB, method, target, client string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	b := &backend{}
	if err := l.ServeHTTP(rec, from(httptest.NewRequest(method, target, nil), client), b); err != nil {
		t.Fatal(err)
	}
	if b.called == (rec.Code == http.StatusTooManyRequests) {
		t.Fatalf("status %d, backend called: %v", rec.Code, b.called)
	}
	return rec
}

func (l *limited) logged() []Event { return l.sink.since(0, maxEventPage).Events }

func per(d time.Duration) caddy.Duration { return caddy.Duration(d) }

func login(mode string) RateLimit {
	return RateLimit{Path: "/login", Methods: []string{"POST"}, Requests: 3, Per: per(time.Minute), Mode: mode}
}

func TestLimitBlocks(t *testing.T) {
	l := newLimit(t, 1000, login(ModeBlock))
	for i := range 3 {
		if rec := l.send(t, "POST", "/login", "203.0.113.1"); rec.Code != http.StatusTeapot {
			t.Fatalf("request %d: %d", i+1, rec.Code)
		}
	}
	l.clock += 20 * time.Second
	rec := l.send(t, "POST", "/login", "203.0.113.1")
	if rec.Code != 429 || rec.Header().Get("Retry-After") != "41" {
		t.Fatalf("%d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	// Another visitor, method or path isn't limited
	for _, r := range [][3]string{{"POST", "/login", "203.0.113.2"}, {"GET", "/login", "203.0.113.1"}, {"POST", "/", "203.0.113.1"}, {"POST", "/loginx", "203.0.113.1"}} {
		if rec := l.send(t, r[0], r[1], r[2]); rec.Code == 429 {
			t.Errorf("%v was limited", r)
		}
	}
	evs := l.logged()
	if len(evs) != 1 {
		t.Fatalf("events: %+v", evs)
	}
	e := evs[0]
	if e.RuleID != RuleRateLimit || !e.Blocked || !e.WouldBlock || e.Route != "7" || e.Client != "203.0.113.1" ||
		e.Message != "Over 3 requests per 1m to POST /login" || e.RequestID != rec.Header().Get(RequestIDHeader) {
		t.Errorf("event %+v", e)
	}
	// Whoever waits as long as told gets through
	l.clock += 41 * time.Second
	if rec := l.send(t, "POST", "/login", "203.0.113.1"); rec.Code == 429 {
		t.Error("refused after Retry-After")
	}
}

func TestLimitDetectAndOff(t *testing.T) {
	l := newLimit(t, 1000, login(ModeDetect), RateLimit{Requests: 1, Per: per(time.Hour), Mode: ModeOff})
	for range 10 {
		if rec := l.send(t, "POST", "/login", "203.0.113.1"); rec.Code != http.StatusTeapot || rec.Header().Get("Retry-After") != "" {
			t.Fatalf("detect changed the response: %d %v", rec.Code, rec.Header())
		}
	}
	if evs := l.logged(); len(evs) != 1 || evs[0].Blocked || !evs[0].WouldBlock {
		t.Errorf("events: %+v", evs)
	}
}

// Every matching limit counts, and the longest wait is the one told.
func TestLimitsTogether(t *testing.T) {
	l := newLimit(t, 1000, RateLimit{Requests: 2, Per: per(time.Second), Mode: ModeBlock},
		RateLimit{Requests: 2, Per: per(time.Hour), Mode: ModeBlock})
	l.send(t, "GET", "/a", "203.0.113.1")
	l.send(t, "GET", "/b", "203.0.113.1")
	if rec := l.send(t, "GET", "/c", "203.0.113.1"); rec.Code != 429 || rec.Header().Get("Retry-After") != "3601" {
		t.Errorf("%d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
}

func TestLimitPathsCantBeDodged(t *testing.T) {
	for _, target := range []string{"/login", "/login/", "//login", "/./login", "/x/../login", "/LOGIN", "/%6cogin",
		"/login;a=b", "/;x/login", "/login/step", "/login?x=1", "/x/..%2flogin", "/.//login"} {
		l := newLimit(t, 1000, RateLimit{Path: "/login/", Requests: 1, Per: per(time.Minute), Mode: ModeBlock})
		l.send(t, "GET", "/login", "203.0.113.1")
		if rec := l.send(t, "GET", target, "203.0.113.1"); rec.Code != 429 {
			t.Errorf("%s: %d", target, rec.Code)
		}
	}
}

func TestVisitors(t *testing.T) {
	same := [][2]string{{"2001:db8:1:2::1", "2001:db8:1:2:ffff::9"}, {"203.0.113.1", "::ffff:203.0.113.1"}, {"fe80::1%eth0", "fe80::2"}}
	for _, s := range same {
		if visitorOf(s[0]) != visitorOf(s[1]) {
			t.Errorf("%v are two visitors", s)
		}
	}
	other := [][2]string{{"2001:db8:1:2::1", "2001:db8:1:3::1"}, {"203.0.113.1", "203.0.113.2"}, {"::1", "127.0.0.1"}, {"0.0.0.0", "ffff::"}}
	for _, s := range other {
		if visitorOf(s[0]) == visitorOf(s[1]) {
			t.Errorf("%v are one visitor", s)
		}
	}
}

// Whatever the limit and the moment, the wait told is enough, and not much
// more than needed; and no more than the limit pass at a steady pace.
func TestLimitWaits(t *testing.T) {
	for _, n := range []int{1, 2, 3, 10, 97} {
		s := newLimitStore(100)
		var now time.Duration
		s.now = func() time.Duration { return now }
		k, period := limitKey{1, 1}, time.Minute
		passed, start := 0, now
		for i := range 5000 {
			got := s.take(k, n, period)
			if got.ok {
				passed++
				now += time.Duration(i%7) * period / time.Duration(3*n)
				continue
			}
			if got.wait <= 0 || got.wait > 2*period {
				t.Fatalf("limit %d: wait %s", n, got.wait)
			}
			at := now
			now = at + got.wait - 10*time.Microsecond
			if got.wait > 20*time.Microsecond && s.take(k, n, period).ok {
				t.Fatalf("limit %d: %s was too long", n, got.wait)
			}
			now = at + got.wait
			if !s.take(k, n, period).ok {
				t.Fatalf("limit %d: %s wasn't enough", n, got.wait)
			}
			passed++
		}
		if most := (float64(now-start)/float64(period) + 2) * float64(n); float64(passed) > most {
			t.Errorf("limit %d: %d passed in %s", n, passed, now)
		}
	}
}

// A new config's handler goes on from the old one's counters, also when the
// number of requests changed; a new limit starts from nothing.
func TestLimitSurvivesReload(t *testing.T) {
	old := newLimit(t, 1000, login(ModeBlock))
	for range 3 {
		old.send(t, "POST", "/login", "203.0.113.1")
	}
	reload := func(rl RateLimit) *limited {
		l := &limited{Limit: &Limit{Route: "7", Limits: []RateLimit{rl}, store: old.store, sink: newEvents(100)}}
		if err := l.Provision(caddy.Context{}); err != nil {
			t.Fatal(err)
		}
		return l
	}
	if rec := reload(login(ModeBlock)).send(t, "POST", "/login", "203.0.113.1"); rec.Code != 429 {
		t.Errorf("the reload reset the counter: %d", rec.Code)
	}
	more := login(ModeBlock)
	more.Requests = 4
	l := reload(more)
	if rec := l.send(t, "POST", "/login", "203.0.113.1"); rec.Code == 429 {
		t.Error("raising the limit didn't let one more through")
	}
	if rec := l.send(t, "POST", "/login", "203.0.113.1"); rec.Code != 429 {
		t.Error("raising the limit reset the counter")
	}
	elsewhere := login(ModeBlock)
	elsewhere.Path = "/signin"
	if rec := reload(elsewhere).send(t, "POST", "/signin", "203.0.113.1"); rec.Code == 429 {
		t.Error("another limit shares the counter")
	}
	if fresh := new(Limit); fresh.Provision(caddy.Context{}) == nil {
		t.Error("no route was accepted")
	}
}

// The store never outgrows its size, and drops who was seen longest ago.
func TestLimitMemoryIsBounded(t *testing.T) {
	const size = 1600
	s := newLimitStore(size)
	var now time.Duration
	s.now = func() time.Duration { return now }
	keep := limitKey{1, 1 << 40}
	for range 2 {
		s.take(keep, 2, time.Hour)
	}
	for i := range 50 * size {
		now += time.Millisecond
		s.take(limitKey{1, uint64(i)}, 2, time.Hour)
		if i%10 == 0 && s.take(keep, 2, time.Hour).ok {
			t.Fatalf("a visitor still coming was forgotten after %d others", i)
		}
	}
	if n := s.len(); n > size {
		t.Errorf("%d counters in a store of %d", n, size)
	}
	for i := range s.shards {
		sh := &s.shards[i]
		n := 0
		for e := sh.newest; e != none; e = sh.entries[e].older {
			n++
		}
		if n != len(sh.index) || len(sh.entries) > sh.size {
			t.Errorf("shard %d: %d linked, %d indexed, %d entries", i, n, len(sh.index), len(sh.entries))
		}
	}
	// Counters that count nothing any more are used again before it grows
	s = newLimitStore(size)
	s.now = func() time.Duration { return now }
	for i := range 10 * size {
		now += time.Second
		s.take(limitKey{1, uint64(i)}, 2, time.Second)
	}
	if n := s.len(); n > 10*limitShards {
		t.Errorf("%d counters for visitors gone long ago", n)
	}
}

func TestLimitEventsAreThrottled(t *testing.T) {
	l := newLimit(t, 10000, RateLimit{Requests: 1, Per: per(time.Hour), Mode: ModeBlock})
	for range 1001 {
		l.send(t, "GET", "/", "203.0.113.1")
	}
	first := l.logged()
	if len(first) != 1 {
		t.Fatalf("%d events for one flood", len(first))
	}
	l.clock += limitEventEvery
	rec := l.send(t, "GET", "/", "203.0.113.1")
	evs := l.logged()
	if len(evs) != 2 || !strings.Contains(evs[1].Value, "999 more") || rec.Header().Get(RequestIDHeader) != evs[1].RequestID {
		t.Fatalf("after %s: %+v", limitEventEvery, evs)
	}
	// Many visitors at once share a budget
	for i := range 2000 {
		client := fmt.Sprintf("198.51.%d.%d", i/250, i%250)
		l.send(t, "GET", "/", client)
		if rec := l.send(t, "GET", "/", client); rec.Code != 429 || rec.Header().Get(RequestIDHeader) == strings.Repeat("0", 16) {
			t.Fatalf("%s: %d %v", client, rec.Code, rec.Header())
		}
	}
	if n := len(l.logged()); n > 2+limitEventBurst {
		t.Errorf("%d events", n)
	}
}

func TestLimitConcurrently(t *testing.T) {
	l := newLimit(t, 1000, RateLimit{Requests: 100, Per: per(time.Hour), Mode: ModeBlock})
	var mu sync.Mutex
	codes := map[int]int{}
	var wg sync.WaitGroup
	for g := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 50 {
				l.send(t, "GET", "/", fmt.Sprintf("10.%d.0.%d", g, i))
				rec := l.send(t, "GET", "/", "203.0.113.1")
				mu.Lock()
				codes[rec.Code]++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if codes[http.StatusTeapot] != 100 || codes[429] != 900 {
		t.Errorf("%v", codes)
	}
}

func TestLimitJSONAndRefusals(t *testing.T) {
	var l Limit
	if err := json.Unmarshal([]byte(`{"route":"1","limits":[{"path":"/a","methods":["POST","GET"],"requests":5,"per":"1h0m0s","mode":"detect"}]}`), &l); err != nil {
		t.Fatal(err)
	}
	if err := l.Provision(caddy.Context{}); err != nil || l.active[0].message != "Over 5 requests per 1h to GET, POST /a" {
		t.Errorf("%v %+v", err, l.active)
	}
	for name, rl := range map[string]RateLimit{
		"no mode":     {Requests: 1, Per: per(time.Minute)},
		"no requests": {Per: per(time.Minute), Mode: ModeBlock},
		"no time":     {Requests: 1, Mode: ModeBlock},
		"too long":    {Requests: 1, Per: per(25 * time.Hour), Mode: ModeBlock},
		"path":        {Path: "login", Requests: 1, Per: per(time.Minute), Mode: ModeBlock},
	} {
		if err := (&Limit{Route: "1", Limits: []RateLimit{rl}}).Provision(caddy.Context{}); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

type nothing struct{}

func (nothing) ServeHTTP(http.ResponseWriter, *http.Request) error { return nil }

// BenchmarkLimit is what the handler adds to a request that passes, with
// the store full of other visitors.
func BenchmarkLimit(b *testing.B) {
	for _, n := range []int{1, 3} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			var limits []RateLimit
			for i := range n {
				limits = append(limits, RateLimit{Path: "/api", Requests: maxLimitRequests, Per: per(time.Hour + time.Duration(i)*time.Minute), Mode: ModeBlock})
			}
			l := newLimit(b, maxCounters, limits...)
			for i := range l.active {
				l.active[i].Requests = math.MaxInt32
			}
			for i := range 2 * maxCounters {
				l.store.take(limitKey{1, uint64(i)}, 1, time.Hour)
			}
			b.ReportAllocs()
			b.RunParallel(func(pb *testing.PB) {
				r := from(httptest.NewRequest("GET", "/api/items/42", nil), "203.0.113.9")
				for pb.Next() {
					l.ServeHTTP(nil, r, nothing{})
				}
			})
		})
	}
}

// BenchmarkLimitMemory reports the full store's size.
func BenchmarkLimitMemory(b *testing.B) {
	for range b.N {
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		s := newLimitStore(maxCounters)
		for i := range 2 * maxCounters {
			s.take(limitKey{1, uint64(i)}, 1, time.Hour)
		}
		runtime.GC()
		runtime.ReadMemStats(&after)
		b.ReportMetric(float64(after.HeapAlloc-before.HeapAlloc)/(1<<20), "MiB")
		runtime.KeepAlive(s)
	}
}
