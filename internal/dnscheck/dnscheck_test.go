package dnscheck

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeResolver answers from a table; names missing from it are NXDOMAIN.
type fakeResolver struct {
	mu      sync.Mutex
	records map[string][]string
	errs    map[string]error
	calls   map[string]int
}

func (f *fakeResolver) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[host]++
	if err, ok := f.errs[host]; ok {
		return nil, err
	}
	ips, ok := f.records[host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	var out []net.IPAddr
	for _, s := range ips {
		out = append(out, net.IPAddr{IP: net.ParseIP(s)})
	}
	return out, nil
}

func newChecker(records map[string][]string) (*Checker, *fakeResolver) {
	r := &fakeResolver{records: records}
	return &Checker{Resolver: r}, r
}

func one(t *testing.T, c *Checker, host string) Result {
	t.Helper()
	rep := c.Check(context.Background(), []string{host}, "", false)
	if len(rep.Results) != 1 {
		t.Fatalf("got %d results", len(rep.Results))
	}
	return rep.Results[0]
}

func TestStatuses(t *testing.T) {
	c, _ := newChecker(map[string][]string{
		"app.example.com":       {"203.0.113.10"},
		"both.example.com":      {"203.0.113.10", "198.51.100.7"},
		"old.example.com":       {"198.51.100.7"},
		"cf.example.com":        {"104.16.1.1", "2606:4700::1"},
		"v6.example.com":        {"203.0.113.10", "2001:db8::1"},
		"cname.example.com":     {"203.0.113.10"},
		"docktrine.example.com": {"203.0.113.10"},
	})
	c.PublicIP = "203.0.113.10"

	tests := []struct {
		host, status, detail string
	}{
		{"app.example.com", StatusOK, "resolves to 203.0.113.10"},
		{"both.example.com", StatusWarning, "also to 198.51.100.7"},
		{"old.example.com", StatusMismatch, "Point the A record for old.example.com at 203.0.113.10"},
		{"cf.example.com", StatusProxied, "Cloudflare"},
		{"new.example.com", StatusMissing, "Create an A record for new.example.com → 203.0.113.10"},
		{"v6.example.com", StatusWarning, "add it to DOCKTRINE_PUBLIC_IP"},
		{"not a host", StatusInvalid, ""},
	}
	for _, tt := range tests {
		r := one(t, c, tt.host)
		if r.Status != tt.status {
			t.Errorf("%s: status %q, want %q (%s)", tt.host, r.Status, tt.status, r.Detail)
		}
		if !strings.Contains(r.Detail, tt.detail) {
			t.Errorf("%s: detail %q doesn't mention %q", tt.host, r.Detail, tt.detail)
		}
	}
}

func TestLookupError(t *testing.T) {
	c, r := newChecker(nil)
	c.PublicIP = "203.0.113.10"
	r.errs = map[string]error{"slow.example.com": &net.DNSError{Err: "i/o timeout", IsTimeout: true}}
	res := one(t, c, "slow.example.com")
	if res.Status != StatusError || !strings.Contains(res.Detail, "timed out") {
		t.Fatalf("got %+v", res)
	}
	// Failures aren't cached
	one(t, c, "slow.example.com")
	if r.calls["slow.example.com"] != 2 {
		t.Errorf("looked up %d times, want 2", r.calls["slow.example.com"])
	}
}

func TestGatewayFromURL(t *testing.T) {
	c, _ := newChecker(map[string][]string{
		"docktrine.example.com": {"203.0.113.10", "2001:db8::10"},
		"app.example.com":       {"2001:db8::10", "203.0.113.10"},
	})
	c.PublicURL = "https://docktrine.example.com"
	rep := c.Check(context.Background(), []string{"app.example.com", "new.example.com"}, "", false)
	if rep.Gateway.Source != SourceURL || rep.Gateway.Host != "docktrine.example.com" || len(rep.Gateway.Addresses) != 2 {
		t.Fatalf("gateway %+v", rep.Gateway)
	}
	if rep.Results[0].Status != StatusOK {
		t.Errorf("app: %+v", rep.Results[0])
	}
	missing := rep.Results[1]
	if missing.Status != StatusMissing ||
		!strings.Contains(missing.Detail, "AAAA record for new.example.com → 2001:db8::10") ||
		!strings.Contains(missing.Detail, "CNAME record for new.example.com → docktrine.example.com") {
		t.Errorf("new: %+v", missing)
	}
}

func TestGatewayUnknown(t *testing.T) {
	c, _ := newChecker(map[string][]string{
		"docktrine.lan":     {"192.168.1.5"},
		"app.example.com":   {"203.0.113.10"},
		"cf-ui.example.com": {"104.16.1.1"},
	})
	for _, tt := range []struct{ url, request string }{
		{"", ""},
		{"http://docktrine.lan:3000", ""},
		{"", "localhost:5173"},
		{"", "127.0.0.1"},
		{"https://cf-ui.example.com", ""},
	} {
		c.PublicURL = tt.url
		rep := c.Check(context.Background(), []string{"app.example.com", "nope.example.com"}, tt.request, false)
		if rep.Gateway.Known() || !strings.Contains(rep.Gateway.Note, "DOCKTRINE_PUBLIC_IP") {
			t.Errorf("%+v: gateway %+v", tt, rep.Gateway)
		}
		if rep.Results[0].Status != StatusUnknown {
			t.Errorf("%+v: %+v", tt, rep.Results[0])
		}
		// A missing record is missing wherever the gateway is
		if rep.Results[1].Status != StatusMissing {
			t.Errorf("%+v: %+v", tt, rep.Results[1])
		}
	}
}

func TestGatewayFromRequest(t *testing.T) {
	c, _ := newChecker(map[string][]string{
		"panel.example.com": {"203.0.113.10"},
		"app.example.com":   {"203.0.113.10"},
	})
	rep := c.Check(context.Background(), []string{"app.example.com"}, "panel.example.com:3000", false)
	if rep.Gateway.Source != SourceRequest || rep.Results[0].Status != StatusOK {
		t.Fatalf("%+v", rep)
	}
	rep = c.Check(context.Background(), []string{"app.example.com"}, "203.0.113.10", false)
	if rep.Gateway.Source != SourceRequest || rep.Results[0].Status != StatusOK {
		t.Fatalf("%+v", rep)
	}
}

func TestPublicIPList(t *testing.T) {
	c, _ := newChecker(map[string][]string{"app.example.com": {"2001:db8::10"}})
	c.PublicIP = " 203.0.113.10, 2001:db8::10 ,bogus"
	rep := c.Check(context.Background(), []string{"app.example.com"}, "", false)
	if len(rep.Gateway.Addresses) != 2 || !strings.Contains(rep.Gateway.Note, "bogus") {
		t.Fatalf("gateway %+v", rep.Gateway)
	}
	if rep.Results[0].Status != StatusOK {
		t.Errorf("%+v", rep.Results[0])
	}
}

func TestWildcardsAndTemplates(t *testing.T) {
	c, r := newChecker(map[string][]string{
		SampleLabel + ".example.com":           {"203.0.113.10"},
		SampleLabel + ".myapp.dev.example.com": {"203.0.113.10"},
	})
	c.PublicIP = "203.0.113.10"

	res := one(t, c, "*.example.com")
	if res.Status != StatusOK || res.Checked != SampleLabel+".example.com" || !strings.Contains(res.Detail, "wildcard") {
		t.Errorf("*: %+v", res)
	}
	res = one(t, c, "{branch}.myapp.dev.example.com")
	if res.Status != StatusOK || res.Checked != SampleLabel+".myapp.dev.example.com" {
		t.Errorf("{branch}: %+v", res)
	}
	res = one(t, c, "{branch}-api.preview.example.com")
	if res.Status != StatusMissing || !strings.Contains(res.Detail, "A record for *.preview.example.com → 203.0.113.10") {
		t.Errorf("{branch}-api: %+v", res)
	}
	if r.calls[SampleLabel+"-api.preview.example.com"] != 1 {
		t.Errorf("calls %v", r.calls)
	}
}

func TestCacheAndFresh(t *testing.T) {
	c, r := newChecker(map[string][]string{"app.example.com": {"203.0.113.10"}})
	c.PublicIP = "203.0.113.10"
	now := time.Unix(1000, 0)
	c.now = func() time.Time { return now }

	one(t, c, "app.example.com")
	one(t, c, "app.example.com")
	if r.calls["app.example.com"] != 1 {
		t.Fatalf("calls %d, want 1 (cached)", r.calls["app.example.com"])
	}
	// The record changes; fresh sees it
	r.records["app.example.com"] = []string{"198.51.100.7"}
	rep := c.Check(context.Background(), []string{"app.example.com"}, "", true)
	if rep.Results[0].Status != StatusMismatch {
		t.Errorf("fresh: %+v", rep.Results[0])
	}
	now = now.Add(31 * time.Second)
	one(t, c, "app.example.com")
	if r.calls["app.example.com"] != 3 {
		t.Errorf("calls %d, want 3 (expired)", r.calls["app.example.com"])
	}
}

func TestLimitAndDuplicates(t *testing.T) {
	c, _ := newChecker(nil)
	c.PublicIP = "203.0.113.10"
	var hosts []string
	for i := 0; i < 30; i++ {
		hosts = append(hosts, "a"+strings.Repeat("b", i)+".example.com")
	}
	hosts = append([]string{"A.example.com.", "a.example.com", "https://a.example.com/path"}, hosts...)
	rep := c.Check(context.Background(), hosts, "", false)
	if len(rep.Results) != MaxHostnames {
		t.Fatalf("got %d results", len(rep.Results))
	}
	if rep.Results[0].Hostname != "a.example.com" || rep.Results[1].Hostname == "a.example.com" {
		t.Errorf("not normalized: %s, %s", rep.Results[0].Hostname, rep.Results[1].Hostname)
	}
}

func TestCloudflareRanges(t *testing.T) {
	for _, s := range []string{"104.16.0.1", "172.67.1.1", "2606:4700:3030::1"} {
		if !isCloudflare(mustAddr(s)) {
			t.Errorf("%s should be Cloudflare's", s)
		}
	}
	for _, s := range []string{"203.0.113.10", "8.8.8.8", "2001:db8::1"} {
		if isCloudflare(mustAddr(s)) {
			t.Errorf("%s shouldn't be Cloudflare's", s)
		}
	}
}

func TestShortError(t *testing.T) {
	if got := shortError(&net.DNSError{Err: "server misbehaving"}); got != "server misbehaving" {
		t.Errorf("got %q", got)
	}
	if got := shortError(context.DeadlineExceeded); got != "it timed out" {
		t.Errorf("got %q", got)
	}
	if got := shortError(errors.New("boom")); got != "boom" {
		t.Errorf("got %q", got)
	}
}

func mustAddr(s string) netip.Addr {
	return netip.MustParseAddr(s)
}

// A private hostname whose certificate comes over DNS-01 needs no public
// address record; one that has a record is checked as any other.
func TestNoRecordNeeded(t *testing.T) {
	c, _ := newChecker(map[string][]string{"old.example.com": {"198.51.100.7"}})
	c.PublicIP = "203.0.113.10"
	c.NoRecord = func(host string) bool { return host == "admin.example.com" || host == "old.example.com" }
	if r := one(t, c, "admin.example.com"); r.Status != StatusOK || !strings.Contains(r.Title, "Private") {
		t.Errorf("private, no record: %+v", r)
	}
	if r := one(t, c, "new.example.com"); r.Status != StatusMissing {
		t.Errorf("public, no record: %+v", r)
	}
	if r := one(t, c, "old.example.com"); r.Status != StatusMismatch {
		t.Errorf("private with a record elsewhere: %+v", r)
	}
}
