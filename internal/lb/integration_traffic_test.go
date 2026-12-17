package lb

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"testing"
	"time"
)

// TestAgainstCaddyTraffic checks what the gateway reports about itself in
// a real docktrine-lb container: requests by route (two share a hostname),
// statuses and latency, a backend that's down with and without checks,
// tcp connections, made-up hostnames, and counters going on through a
// load. lb/test-render.sh sets it up.
func TestAgainstCaddyTraffic(t *testing.T) {
	socket, lbHost := os.Getenv("DOCKTRINE_LB_TEST_SOCKET"), os.Getenv("DOCKTRINE_LB_TEST_HOST")
	if socket == "" || lbHost == "" {
		t.Skip("needs a docktrine-lb container: see lb/test-render.sh")
	}
	ctx := context.Background()
	admin := NewAdminClient(socket)
	s := DefaultSettings()
	s.ACMECA = ACMEStaging
	s.Traffic = true

	route := func(id int64, host string, backends ...string) Route {
		r := httpRoute(id, host, host)
		r.TLS, r.Backends = TLSNone, nil
		for _, b := range backends {
			r.Backends = append(r.Backends, Backend{Address: b})
		}
		return r
	}
	site := route(41, "site.example.com", "app1:80")
	api := route(42, "site.example.com", "app2:80")
	api.Name, api.Match.PathPrefixes = "api", []string{"/api"}
	checked := route(43, "checked.example.com", "app1:80", "app1:81")
	checked.Options.Health = &Health{Path: "/health", Interval: Duration(time.Second)}
	down := route(44, "down.example.com", "app1:81")
	tcp := l4Route(45, "tcp", KindTCP, 7011, "app3:80")
	tcp.Backends = append(tcp.Backends, Backend{Address: "app3:81"})
	tcp.Options.Health = &Health{Interval: Duration(time.Second)}
	load := func(routes ...Route) {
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
		time.Sleep(500 * time.Millisecond)
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, lbHost+":80")
		}}}
	get := func(n int, url string) {
		t.Helper()
		for range n {
			resp, err := client.Get(url)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}
	state := func() *GatewayState {
		t.Helper()
		st, err := admin.State(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}

	load(site, api, checked, down, tcp)
	get(7, "http://site.example.com/")
	get(3, "http://site.example.com/api/x")
	get(2, "http://down.example.com/")
	get(5, "http://made-up.example.com/")
	conn := openTCP(t, lbHost+":7011")
	defer conn.Close()
	if err := conn.request(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(4 * time.Second) // two failed checks

	st := state()
	if len(st.Traffic) != 4 {
		t.Errorf("%d series, want one per http route", len(st.Traffic))
	}
	for id, want := range map[string][2]uint64{"41": {7, 0}, "42": {3, 0}, "43": {0, 0}, "44": {2, 2}} {
		c := st.Traffic[id]
		if c.Requests != want[0] || c.Err5xx != want[1] {
			t.Errorf("route %s: %d requests, %d 5xx; want %v", id, c.Requests, c.Err5xx, want)
		}
	}
	if c := st.Traffic["41"]; c.Backends["app1:80"].Requests != 7 || Histogram(c.Latency).Quantile(0.95) == nil {
		t.Errorf("route 41: %+v", c)
	}
	healthy := map[string]bool{}
	for _, b := range st.Proxies["43"] {
		healthy[b.Address] = b.Healthy
	}
	if len(healthy) != 2 || !healthy["app1:80"] || healthy["app1:81"] {
		t.Errorf("checked backends: %v", healthy)
	}
	if b := st.L4["app3:80"]; b.Connections != 1 || b.Active != 1 || b.Healthy == nil || !*b.Healthy {
		t.Errorf("tcp backend: %+v", b)
	}
	if b := st.L4["app3:81"]; b.Healthy == nil || *b.Healthy {
		t.Errorf("dead tcp backend: %+v", b)
	}

	// Another config: the counters go on, a removed route's are gone, and
	// caddy-l4's start again, with a new loaded_at to tell
	load(site, api, tcp)
	get(1, "http://site.example.com/")
	next := state()
	if c := next.Traffic["41"]; c.Requests != 8 || !c.Since.Equal(st.Traffic["41"].Since) {
		t.Errorf("after a load: %+v", c)
	}
	if _, ok := next.Traffic["44"]; ok || len(next.Traffic) != 2 {
		t.Errorf("series after a load: %d", len(next.Traffic))
	}
	if next.LoadedAt.Equal(st.LoadedAt) || next.L4["app3:80"].Connections != 0 {
		t.Errorf("caddy-l4 after a load: %+v", next.L4["app3:80"])
	}
}
