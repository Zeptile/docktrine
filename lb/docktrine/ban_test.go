package docktrine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

// guarded is a route with bans over a limit of 1 a minute on /login, with
// a clock of its own.
type guarded struct {
	ban   *Ban
	limit *limited
	now   time.Time
}

func newBans(t testing.TB, mode string, p BanPolicy) *guarded {
	t.Helper()
	g := &guarded{now: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
	began := g.now
	g.limit = newLimit(t, 10000, RateLimit{Path: "/login", Requests: 1, Per: per(time.Hour), Mode: mode})
	g.ban = &Ban{Route: "7", store: newBanStore(), sink: newEvents(100)}
	g.ban.store.now = func() time.Time { return g.now }
	g.ban.store.hits.now = func() time.Duration { return g.now.Sub(began) }
	if err := g.ban.Provision(caddy.Context{}); err != nil {
		t.Fatal(err)
	}
	if err := g.ban.store.update(BanUpdate{Policy: &p}); err != nil {
		t.Fatal(err)
	}
	return g
}

func policy() BanPolicy {
	return BanPolicy{Enabled: true, Hits: 5, Window: per(10 * time.Minute), First: per(10 * time.Minute), Longest: per(time.Hour)}
}

func (g *guarded) send(t testing.TB, path, client string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	next := caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		return g.limit.ServeHTTP(w, r, &backend{})
	})
	if err := g.ban.ServeHTTP(rec, from(httptest.NewRequest("POST", path, nil), client), next); err != nil {
		t.Fatal(err)
	}
	return rec
}

// flood sends until the client is banned, and returns the requests refused
// before; -1 when it never is.
func (g *guarded) flood(t testing.TB, client string) int {
	t.Helper()
	refused := 0
	for range 50 {
		switch g.send(t, "/login", client).Code {
		case http.StatusTooManyRequests:
			refused++
		case http.StatusForbidden:
			return refused
		}
	}
	return -1
}

func TestBanAfterRefusedRequests(t *testing.T) {
	g := newBans(t, ModeBlock, policy())
	if n := g.flood(t, "203.0.113.1"); n != 5 {
		t.Fatalf("banned after %d refused requests", n)
	}
	// Everywhere, not only where it was refused
	rec := g.send(t, "/", "203.0.113.1")
	if rec.Code != 403 || rec.Header().Get("Retry-After") != "600" {
		t.Fatalf("%d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	if rec := g.send(t, "/", "203.0.113.2"); rec.Code != http.StatusTeapot {
		t.Errorf("another visitor got %d", rec.Code)
	}
	evs := g.ban.sink.since(0, 10).Events
	if len(evs) != 1 || evs[0].RuleID != RuleBan || evs[0].RequestID != rec.Header().Get(RequestIDHeader) ||
		evs[0].Message != "Banned for 10m: 5 refused requests in 10m" || !evs[0].Blocked {
		t.Errorf("events %+v", evs)
	}
	g.now = g.now.Add(10 * time.Minute)
	if rec := g.send(t, "/", "203.0.113.1"); rec.Code != http.StatusTeapot {
		t.Errorf("after the ban: %d", rec.Code)
	}
}

// Each ban is twice as long as the one before, to the longest; a week
// without starts again.
func TestBansGetLonger(t *testing.T) {
	g := newBans(t, ModeBlock, policy())
	const client = "203.0.113.1"
	g.send(t, "/login", client)
	for i, want := range []time.Duration{10, 20, 40, 60, 60} {
		if n := g.flood(t, client); n != 5 {
			t.Fatalf("ban %d after %d", i+1, n)
		}
		b := g.ban.store.since(0, 10).Bans[0]
		if got := b.Until.Sub(b.Since); got != want*time.Minute || b.Count != i+1 {
			t.Fatalf("ban %d: %s, count %d", i+1, got, b.Count)
		}
		g.now = b.Until
	}
	g.now = g.now.Add(banForget)
	g.flood(t, client)
	if b := g.ban.store.since(0, 10).Bans[0]; b.Count != 1 {
		t.Errorf("count %d after a week", b.Count)
	}
}

func TestBanNever(t *testing.T) {
	p := policy()
	p.Never = []string{"203.0.113.0/28", "2001:db8:1:1::5"}
	g := newBans(t, ModeBlock, p)
	for _, c := range []string{"203.0.113.9", "2001:db8:1:1::5", "10.88.0.4", "192.168.1.2", "127.0.0.1", "100.64.0.9", "fd00::1", "::ffff:10.0.0.1", "fe80::1", "nonsense"} {
		if n := g.flood(t, c); n != -1 {
			t.Errorf("%s was banned", c)
		}
	}
	// Its /64 is banned; the address on the list still isn't refused
	if n := g.flood(t, "2001:db8:1:1::6"); n == -1 {
		t.Error("a neighbour wasn't banned")
	}
	if rec := g.send(t, "/", "2001:db8:1:1::7"); rec.Code != 403 {
		t.Errorf("the same /64: %d", rec.Code)
	}
	if rec := g.send(t, "/", "2001:db8:1:1::5"); rec.Code == 403 {
		t.Error("the allowlist lost to a ban")
	}
}

// Log-only hits, and everything while bans are off, don't count.
func TestBanCountsOnlyRefused(t *testing.T) {
	g := newBans(t, ModeDetect, policy())
	if n := g.flood(t, "203.0.113.1"); n != -1 {
		t.Error("banned for log-only hits")
	}
	p := policy()
	p.Enabled = false
	g = newBans(t, ModeBlock, p)
	if n := g.flood(t, "203.0.113.1"); n != -1 {
		t.Error("banned while off")
	}
	if err := g.ban.store.update(BanUpdate{Bans: []BanRecord{{Address: "203.0.113.2", Until: g.now.Add(time.Hour)}}}); err != nil {
		t.Fatal(err)
	}
	if rec := g.send(t, "/", "203.0.113.2"); rec.Code == 403 {
		t.Error("refused while off")
	}
}

// A lifted ban counts from nothing.
func TestBanLift(t *testing.T) {
	g := newBans(t, ModeBlock, policy())
	g.flood(t, "2001:db8::1")
	if err := g.ban.store.lift("2001:db8::/64"); err != nil {
		t.Fatal(err)
	}
	if n := g.flood(t, "2001:db8::1"); n != 5 {
		t.Errorf("banned again after %d", n)
	}
	if b := g.ban.store.since(0, 10).Bans; len(b) != 1 || b[0].Count != 1 || b[0].Address != "2001:db8::/64" {
		t.Errorf("%+v", b)
	}
	for _, bad := range []string{"", "x", "203.0.113.0/24", "2001:db8::/48"} {
		if g.ban.store.lift(bad) == nil {
			t.Errorf("lifted %q", bad)
		}
	}
}

// What Docktrine gives back after a restart is enforced, counts go on from
// it, and a newer ban isn't undone.
func TestBansGivenBack(t *testing.T) {
	g := newBans(t, ModeBlock, policy())
	g.flood(t, "203.0.113.1")
	kept := g.ban.store.since(0, 10).Bans

	g2 := newBans(t, ModeBlock, policy())
	data, _ := json.Marshal(BanUpdate{Bans: kept})
	var u BanUpdate
	if err := json.Unmarshal(data, &u); err != nil {
		t.Fatal(err)
	}
	if err := g2.ban.store.update(u); err != nil {
		t.Fatal(err)
	}
	rec := g2.send(t, "/", "203.0.113.1")
	if rec.Code != 403 || rec.Header().Get(RequestIDHeader) != kept[0].RequestID {
		t.Fatalf("%d after a restart", rec.Code)
	}
	g2.now = kept[0].Until.Add(time.Minute)
	g2.flood(t, "203.0.113.1")
	newer := g2.ban.store.since(0, 10).Bans[0]
	if newer.Count != 2 {
		t.Errorf("count %d", newer.Count)
	}
	g2.ban.store.update(BanUpdate{Bans: kept})
	if b := g2.ban.store.since(0, 10).Bans[0]; !b.Until.Equal(newer.Until) {
		t.Errorf("an older ban replaced a newer one: %+v", b)
	}
	if p := g2.ban.store.since(newer.Seq, 10); len(p.Bans) != 0 {
		t.Errorf("nothing changed, yet %+v", p.Bans)
	}
}

// The firewall's refusals count too, and it stops being asked.
func TestBanForFirewallBlocks(t *testing.T) {
	g := newBans(t, ModeBlock, policy())
	w := newWAF(t, &WAF{Route: "7", Mode: ModeBlock})
	codes := map[int]int{}
	for range 8 {
		rec := httptest.NewRecorder()
		r := from(httptest.NewRequest("GET", "/?id=1%27%20OR%20%271%27=%271%27%20--%20", nil), "203.0.113.1")
		next := caddyhttp.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) error { return w.ServeHTTP(rw, r, &backend{}) })
		if err := g.ban.ServeHTTP(rec, r, next); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(rec.Body.String(), "Your address is blocked") {
			codes[RuleBan]++
		} else {
			codes[0]++
		}
	}
	if codes[0] != 5 || codes[RuleBan] != 3 {
		t.Errorf("firewall refused %d, the ban %d", codes[0], codes[RuleBan])
	}
}

// With every place taken by bans that go on, there are no new ones; ended
// ones make room.
func TestBansAreBounded(t *testing.T) {
	g := newBans(t, ModeBlock, policy())
	var u BanUpdate
	for i := range maxBans {
		u.Bans = append(u.Bans, BanRecord{Address: fmt.Sprintf("20.0.%d.%d", i>>8, i&255), Since: g.now, Until: g.now.Add(time.Minute)})
	}
	if err := g.ban.store.update(u); err != nil {
		t.Fatal(err)
	}
	if n := g.flood(t, "203.0.113.1"); n != -1 {
		t.Error("banned past the most there are")
	}
	g.now = g.now.Add(time.Hour)
	if n := g.flood(t, "203.0.113.1"); n == -1 {
		t.Error("ended bans made no room")
	}
	if n := len(g.ban.store.bans); n > maxBans {
		t.Errorf("%d bans", n)
	}
}

// One ban however many requests cross the line together.
func TestBanConcurrently(t *testing.T) {
	g := newBans(t, ModeBlock, policy())
	var wg sync.WaitGroup
	for range 200 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			g.send(t, "/login", "203.0.113.1")
		}()
	}
	wg.Wait()
	if evs := g.ban.sink.since(0, 10).Events; len(evs) != 1 {
		t.Errorf("%d bans", len(evs))
	}
}

func BenchmarkBanPasses(b *testing.B) {
	g := newBans(b, ModeBlock, policy())
	g.flood(b, "203.0.113.1")
	r := from(httptest.NewRequest("GET", "/", nil), "203.0.113.2")
	next := caddyhttp.HandlerFunc(func(http.ResponseWriter, *http.Request) error { return nil })
	b.ReportAllocs()
	for b.Loop() {
		g.ban.ServeHTTP(nil, r, next)
	}
}
