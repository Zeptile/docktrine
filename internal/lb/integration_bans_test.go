package lb

import (
	"context"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestAgainstCaddyBans has a real docktrine-lb container ban visitors for
// rate limits and firewall blocks on some of its routes, through the
// rendered config and the admin client. lb/test-render.sh sets it up.
func TestAgainstCaddyBans(t *testing.T) {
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
	if !st.Bans {
		t.Fatal(`the image doesn't say "bans": true`)
	}

	// This container's address is a trusted proxy's, to be anyone
	c, err := net.Dial("tcp", lbHost+":80")
	if err != nil {
		t.Fatal(err)
	}
	self, _, _ := net.SplitHostPort(c.LocalAddr().String())
	c.Close()
	s := DefaultSettings()
	s.ACMECA, s.WAF, s.RateLimits, s.Traffic, s.CanBan = ACMEStaging, true, true, true, true
	s.TrustedProxies = []string{self + "/32"}
	s.Bans = BanSettings{Enabled: true, Hits: 4, Window: Duration(10 * time.Minute), First: Duration(time.Hour), Longest: Duration(24 * time.Hour), Allow: []string{"203.0.113.8/32"}}
	route := func(id int64, host, source string) Route {
		r := httpRoute(id, host, host)
		r.TLS, r.Backends, r.Source, r.Firewall = TLSNone, []Backend{{Address: "app1:80"}}, source, &Firewall{Mode: FirewallBlock}
		r.Options = Options{RateLimits: []RateLimit{{Path: "/login", Requests: 1, Per: Duration(time.Hour), Mode: FirewallBlock}}}
		return r
	}
	routes := []Route{route(91, "banlimit.example.com", SourceCustom), route(92, "banwaf.example.com", SourceCustom), route(93, "bandocktrine.example.com", SourceSystem)}
	config, err := Render(routes, nil, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := admin.Load(ctx, config); err != nil {
		t.Fatal(err)
	}
	policy := MakeBanPolicy(s)
	if err := admin.PutBans(ctx, &policy, nil); err != nil {
		t.Fatal(err)
	}
	defer admin.PutBans(ctx, &BanPolicy{Hash: "off", Never: []string{}}, nil)

	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, lbHost+":80")
		}}}
	codes := func(host, path, visitor string, n int) string {
		t.Helper()
		var out []string
		for range n {
			req, _ := http.NewRequest("GET", "http://"+host+path, nil)
			req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) ban test")
			req.Header.Set("Accept", "text/html")
			req.Header.Set("X-Forwarded-For", visitor)
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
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
	const attack = "/?id=1%27%20OR%20%271%27=%271%27%20--%20"
	want("over the limit", codes("banlimit.example.com", "/login", "203.0.113.1", 6), "200 429 429 429 429 403")
	want("the other route too", codes("banwaf.example.com", "/", "203.0.113.1", 1), "403")
	want("not Docktrine's own", codes("bandocktrine.example.com", "/", "203.0.113.1", 1), "200")
	// Firewall blocks are 403s as well: the ban shows on an innocent path
	want("firewall blocks", codes("banwaf.example.com", attack, "2001:db8:7::1", 3), "403 403 403")
	want("not yet", codes("banwaf.example.com", "/", "2001:db8:7::1", 1), "200")
	codes("banwaf.example.com", attack, "2001:db8:7::1", 1)
	want("banned, its /64 too", codes("banwaf.example.com", "/", "2001:db8:7::99", 1), "403")
	codes("bandocktrine.example.com", attack, "203.0.113.2", 8)
	want("hits on Docktrine's own don't count", codes("banwaf.example.com", "/", "203.0.113.2", 1), "200")
	codes("banwaf.example.com", attack, "203.0.113.8", 8)
	want("the allowlist", codes("banwaf.example.com", "/", "203.0.113.8", 1), "200")

	p, err := admin.Bans(ctx, 0)
	if err != nil || p.Policy != policy.Hash || len(p.Bans) != 2 {
		t.Fatalf("%+v %v", p, err)
	}
	if b := p.Bans[1]; b.Address != "2001:db8:7::/64" || b.Route != "92" || b.Count != 1 || b.Until.Sub(b.Since) != time.Hour || b.Manual {
		t.Errorf("ban %+v", b)
	}
	if err := admin.LiftBan(ctx, "2001:db8:7::/64"); err != nil {
		t.Fatal(err)
	}
	want("lifted", codes("banwaf.example.com", "/", "2001:db8:7::1", 1), "200")
	now := time.Now()
	if err := admin.PutBans(ctx, nil, []Ban{{Address: "203.0.113.3", Since: now, Until: now.Add(3 * time.Second), Reason: "by hand", RequestID: "abc", Manual: true}}); err != nil {
		t.Fatal(err)
	}
	want("by hand", codes("banwaf.example.com", "/", "203.0.113.3", 1), "403")
	time.Sleep(3 * time.Second)
	want("over", codes("banwaf.example.com", "/", "203.0.113.3", 1), "200")
}
