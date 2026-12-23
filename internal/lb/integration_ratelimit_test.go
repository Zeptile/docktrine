package lb

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestAgainstCaddyRateLimits loads rate limits into a real docktrine-lb
// container: a sign-in path is limited while the rest isn't, visitors
// behind a trusted proxy are counted apart, nobody else can claim an
// address, and a reload doesn't reset the counters. lb/test-render.sh
// sets it up.
func TestAgainstCaddyRateLimits(t *testing.T) {
	socket, lbHost := os.Getenv("DOCKTRINE_LB_TEST_SOCKET"), os.Getenv("DOCKTRINE_LB_TEST_HOST")
	if socket == "" || lbHost == "" {
		t.Skip("needs a docktrine-lb container: see lb/test-render.sh")
	}
	ctx := context.Background()
	admin := NewAdminClient(socket)
	st, err := admin.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !st.RateLimits {
		t.Fatal(`the image doesn't say "rate_limits": true`)
	}
	s := DefaultSettings()
	s.ACMECA, s.WAF, s.RateLimits, s.Traffic = ACMEStaging, true, true, true
	s.Firewall = Firewall{Mode: FirewallBlock}

	limit := func(mode string) []RateLimit {
		return []RateLimit{{Path: "/login", Requests: 3, Per: Duration(time.Hour), Mode: mode}}
	}
	route := func(id int64, host string, o Options) Route {
		r := httpRoute(id, host, host)
		r.TLS, r.Backends, r.Options = TLSNone, []Backend{{Address: "app1:80"}}, o
		return r
	}
	off := route(82, "nofirewall.example.com", Options{RateLimits: limit(FirewallBlock)})
	off.Firewall = &Firewall{Mode: FirewallOff}
	routes := []Route{
		route(81, "limited.example.com", Options{RateLimits: limit(FirewallBlock)}),
		off,
		route(83, "logged.example.com", Options{RateLimits: limit(FirewallDetect)}),
		route(84, "auth.example.com", Options{RateLimits: limit(FirewallBlock), BasicAuth: []BasicAuthUser{{Username: "me", PasswordHash: secretHash}}}),
		route(85, "denied.example.com", Options{DenyIPs: []string{"198.51.100.0/24"}}),
	}
	load := func() {
		t.Helper()
		for i := range routes {
			if err := Validate(&routes[i]); err != nil {
				t.Fatal(err)
			}
		}
		config, err := Render(routes, nil, s)
		if err != nil {
			t.Fatal(err)
		}
		if err := admin.Load(ctx, config); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
	}
	load()
	page, err := admin.WAFEvents(ctx, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	last := page.Last
	events := func() map[string][]WAFEvent {
		t.Helper()
		p, err := admin.WAFEvents(ctx, last, 1000)
		if err != nil {
			t.Fatal(err)
		}
		last = p.Last
		out := map[string][]WAFEvent{}
		for _, e := range p.Events {
			out[e.Route] = append(out[e.Route], e)
		}
		return out
	}

	var self string
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, network, lbHost+":80")
			if err == nil {
				self, _, _ = net.SplitHostPort(c.LocalAddr().String())
			}
			return c, err
		}}}
	do := func(host, path, forwarded string) (*http.Response, string) {
		t.Helper()
		req, err := http.NewRequest("GET", "http://"+host+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) limit test")
		req.Header.Set("Accept", "text/html")
		if forwarded != "" {
			req.Header.Set("X-Forwarded-For", forwarded)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, strings.ReplaceAll(string(b), "\r", "")
	}
	codes := func(host, path, forwarded string, n int) string {
		t.Helper()
		var out []string
		for range n {
			resp, _ := do(host, path, forwarded)
			out = append(out, strconv.Itoa(resp.StatusCode))
		}
		return strings.Join(out, " ")
	}
	want := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %s, want %s", what, got, want)
		}
	}

	want("sign-ins", codes("limited.example.com", "/login", "", 5), "200 200 200 429 429")
	want("the rest of the app", codes("limited.example.com", "/", "", 6), "200 200 200 200 200 200")
	want("firewall off", codes("nofirewall.example.com", "/login", "", 4), "200 200 200 429")
	want("detect", codes("logged.example.com", "/login", "", 5), "200 200 200 200 200")
	want("ahead of basic auth", codes("auth.example.com", "/login", "", 4), "401 401 401 429")
	resp, body := do("limited.example.com", "/login", "")
	if n, _ := strconv.Atoi(resp.Header.Get("Retry-After")); n < 3500 || n > 3601 || !strings.Contains(body, "Too many requests") {
		t.Errorf("Retry-After %q, body %s", resp.Header.Get("Retry-After"), body)
	}
	// Ahead of the OWASP rules: they don't see what's over the limit
	sqli := "?id=" + url.QueryEscape("1' OR '1'='1")
	want("attack over the limit", codes("limited.example.com", "/login"+sqli, "", 1), "429")
	want("attack under it", codes("limited.example.com", "/"+sqli, "", 1), "403")
	// Nobody is trusted: a made-up address changes nothing
	want("made-up address, no proxies", codes("limited.example.com", "/login", "203.0.113.50", 1), "429")
	evs := events()
	for id, blocked := range map[string]bool{"81": true, "82": true, "83": false, "84": true} {
		if len(evs[id]) == 0 {
			t.Errorf("route %s: no event", id)
			continue
		}
		e := evs[id][0]
		if e.RuleID != RuleRateLimit || e.Blocked != blocked || !e.WouldBlock || e.Client != self || e.Path != "/login" {
			t.Errorf("route %s: %+v", id, e)
		}
	}
	t.Logf("event: %+v", evs["81"])

	// A reload with other routes keeps the counters
	routes = append(routes, route(86, "new.example.com", Options{}))
	load()
	want("after a reload", codes("limited.example.com", "/login", "", 1), "429")

	// This container as a trusted proxy: its visitors are counted apart
	s.TrustedProxies = []string{self}
	load()
	want("visitor A", codes("limited.example.com", "/login", "203.0.113.1", 4), "200 200 200 429")
	want("visitor B", codes("limited.example.com", "/login", "203.0.113.2", 3), "200 200 200")
	// What a visitor put in the header themselves is to the left of what
	// the proxy added
	want("a visitor claiming another address", codes("limited.example.com", "/login", "203.0.113.99, 203.0.113.1", 1), "429")
	want("IPv6, one /64", codes("limited.example.com", "/login", "2001:db8::1", 3)+" "+codes("limited.example.com", "/login", "2001:db8::ffff", 1), "200 200 200 429")
	want("denied visitor", codes("denied.example.com", "/", "198.51.100.7", 1), "403")
	want("allowed visitor", codes("denied.example.com", "/", "203.0.113.1", 1), "200")
	if _, body := do("denied.example.com", "/", "203.0.113.1"); !strings.Contains(body, "X-Real-Ip: 203.0.113.1\n") ||
		!strings.Contains(body, "X-Forwarded-For: 203.0.113.1, "+self) {
		t.Errorf("what the backend gets: %s", body)
	}
	if e := events()["81"]; len(e) == 0 || e[0].Client != "203.0.113.1" {
		t.Errorf("events behind the proxy: %+v", e)
	}

	// Another proxy is trusted, not this one: its header counts for nothing
	s.TrustedProxies = []string{"192.0.2.1"}
	load()
	want("an address not trusted", codes("limited.example.com", "/login", "203.0.113.77", 1), "429")
	if _, body := do("denied.example.com", "/", "198.51.100.7"); !strings.Contains(body, "X-Real-Ip: "+self+"\n") {
		t.Errorf("an untrusted header reached the backend: %s", body)
	}
}
