package lb

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestAgainstCaddyFailover loads routes with health checks into a real
// docktrine-lb container, sends requests through an HTTP and a TCP route
// to three whoami backends (app1, app2, app3), kills one with Docker, and
// checks that no request fails once the checks have caught it, and that
// it's back once it starts again. lb/test-render.sh sets it up: it also
// needs Docker's socket and the backends' container prefix.
func TestAgainstCaddyFailover(t *testing.T) {
	socket, lbHost := os.Getenv("DOCKTRINE_LB_TEST_SOCKET"), os.Getenv("DOCKTRINE_LB_TEST_HOST")
	dockerSock, prefix := os.Getenv("DOCKTRINE_LB_TEST_DOCKER"), os.Getenv("DOCKTRINE_LB_TEST_PREFIX")
	if socket == "" || lbHost == "" || dockerSock == "" || prefix == "" {
		t.Skip("needs a docktrine-lb container and Docker: see lb/test-render.sh")
	}
	ctx := context.Background()
	admin := NewAdminClient(socket)
	s := DefaultSettings()
	s.ACMECA = ACMEStaging
	s.Traffic = true
	s.StickyKey = "0123456789abcdef"

	load := func(routes []Route) {
		t.Helper()
		for i := range routes {
			if err := Validate(&routes[i]); err != nil {
				t.Fatalf("route %q: %v", routes[i].Name, err)
			}
		}
		config, err := Render(routes, nil, s)
		if err != nil {
			t.Fatal(err)
		}
		if config, err = Fill(config, nil, s); err != nil {
			t.Fatal(err)
		}
		if err := admin.Load(ctx, config); err != nil {
			t.Fatal(err)
		}
	}

	// Caddy and caddy-l4 accept every policy
	load(policyRoutes())
	t.Log("ok   every policy loads")

	three := []Backend{{Address: "app1:80"}, {Address: "app2:80"}, {Address: "app3:80"}}
	web := httpRoute(1, "failover", "failover.example.com")
	web.TLS, web.Backends = TLSNone, three
	web.Options.Health = &Health{Path: "/health"}
	sticky := httpRoute(2, "sticky", "sticky.example.com")
	sticky.TLS, sticky.Backends = TLSNone, three
	sticky.Options.Sticky = StickyCookie
	tcp := l4Route(3, "tcp", KindTCP, 7000, "app1:80")
	tcp.Backends = three
	tcp.Options.Health = &Health{}
	load([]Route{web, sticky, tcp})

	// New connections for every request, as many visitors would make
	client := func(port string) *http.Client {
		return &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, network, lbHost+":"+port)
				},
			},
		}
	}
	webClient, tcpClient := client("80"), client("7000")
	nameRE := regexp.MustCompile(`(?m)^Name: (\S+)`)
	get := func(c *http.Client, host string, cookie *http.Cookie) (string, *http.Response, error) {
		req, _ := http.NewRequest(http.MethodGet, "http://"+host+"/", nil)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		resp, err := c.Do(req)
		if err != nil {
			return "", nil, err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			return "", resp, fmt.Errorf("status %d", resp.StatusCode)
		}
		m := nameRE.FindSubmatch(b)
		if m == nil {
			return "", resp, fmt.Errorf("no Name in %q", b)
		}
		return string(m[1]), resp, nil
	}

	// Caddy starts the new servers just after /load answers
	for i := 0; ; i++ {
		if _, _, err := get(webClient, web.Hostnames[0], nil); err == nil {
			break
		} else if i == 20 {
			t.Fatal(err)
		}
		time.Sleep(250 * time.Millisecond)
	}

	// Sticky: the cookie keeps a visitor on one backend
	first, resp, err := get(webClient, sticky.Hostnames[0], nil)
	if err != nil {
		t.Fatal(err)
	}
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == StickyCookieName {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatalf("no %s cookie: %v", StickyCookieName, resp.Header)
	}
	for range 10 {
		if name, _, err := get(webClient, sticky.Hostnames[0], cookie); err != nil || name != first {
			t.Fatalf("sticky: got %q (%v), want %q", name, err, first)
		}
	}
	t.Logf("ok   sticky cookie keeps a visitor on %s", first)

	docker := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", dockerSock)
		},
	}}
	dockerPost := func(path string) {
		t.Helper()
		resp, err := docker.Post("http://docker/v1.41/containers/"+prefix+"app2/"+path, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			t.Fatalf("docker %s: %s", path, resp.Status)
		}
	}

	type result struct {
		at   time.Time
		name string
		err  error
	}
	var mu sync.Mutex
	results := map[string][]result{}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for _, c := range []struct {
		route  string
		client *http.Client
	}{{"http", webClient}, {"tcp", tcpClient}} {
		// A few visitors at once on each route
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-stop:
						return
					default:
					}
					name, _, err := get(c.client, web.Hostnames[0], nil)
					mu.Lock()
					results[c.route] = append(results[c.route], result{time.Now(), name, err})
					mu.Unlock()
					time.Sleep(20 * time.Millisecond)
				}
			}()
		}
	}

	time.Sleep(3 * time.Second)
	killed := time.Now()
	dockerPost("kill")
	t.Log("killed app2")
	// interval 2s × fall 2, plus the 2s timeout of the check in flight
	caught := killed.Add(8 * time.Second)
	time.Sleep(15 * time.Second)
	started := time.Now()
	dockerPost("start")
	t.Log("started app2 again")
	// rise 2 × interval 2s, plus one interval for the check to start;
	// and the passive checks' failures (until the active ones caught it)
	// last fail_duration
	back := started.Add(8 * time.Second)
	if t := caught.Add(passiveFailDuration); t.After(back) {
		back = t
	}
	time.Sleep(time.Until(back) + 5*time.Second)
	close(stop)
	wg.Wait()

	for _, route := range []string{"http", "tcp"} {
		rs := results[route]
		var before, during, after, again int
		var failedDuring, failedAfter []string
		seenBefore, seenAgain := map[string]bool{}, map[string]bool{}
		for _, r := range rs {
			switch {
			case r.at.Before(killed):
				before++
				if r.err == nil {
					seenBefore[r.name] = true
				}
			case r.at.Before(caught):
				during++
				if r.err != nil {
					failedDuring = append(failedDuring, r.err.Error())
				}
			case r.at.Before(started):
				after++
				if r.err != nil || r.name == "app2" {
					failedAfter = append(failedAfter, fmt.Sprintf("%s %v", r.name, r.err))
				}
			case r.at.After(back):
				again++
				if r.err == nil {
					seenAgain[r.name] = true
				}
			}
		}
		t.Logf("%s: %d requests before the kill (backends %s), %d while the checks catch it (%d failed), %d after (%d failed or reached app2), %d once app2 is back (backends %s)",
			route, before, keys(seenBefore), during, len(failedDuring), after, len(failedAfter), again, keys(seenAgain))
		if len(failedDuring) > 0 {
			t.Logf("%s: failures while the checks caught it: %s", route, strings.Join(uniq(failedDuring), "; "))
		}
		if len(seenBefore) != 3 {
			t.Errorf("%s: before the kill, requests should reach all three backends: %s", route, keys(seenBefore))
		}
		if after == 0 || len(failedAfter) > 0 {
			t.Errorf("%s: after the checks caught it, %d of %d requests failed or reached app2: %s", route, len(failedAfter), after, strings.Join(uniq(failedAfter), "; "))
		}
		if !seenAgain["app2"] {
			t.Errorf("%s: app2 should be back in the pool once it passes its checks: %s", route, keys(seenAgain))
		}
	}
}

func keys(m map[string]bool) string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

func uniq(list []string) []string {
	seen := map[string]int{}
	var out []string
	for _, s := range list {
		if seen[s] == 0 {
			out = append(out, s)
		}
		seen[s]++
	}
	for i, s := range out {
		if n := seen[s]; n > 1 {
			out[i] = fmt.Sprintf("%s (×%d)", s, n)
		}
	}
	return out
}
