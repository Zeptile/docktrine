package lb

import (
	"bufio"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestAgainstCaddyDynamic checks the docktrine module in a real
// docktrine-lb container. Under load, it adds, drains, removes and weighs
// a dynamic route's backends through the admin socket, and checks that no
// request fails, that the config is never loaded again, and that a
// WebSocket and a TCP connection on other routes stay open. Then, with no
// more pushes (Docktrine down), it kills a backend and restarts the
// gateway: the module takes the backend out and the gateway comes back
// with its last list from the state file. lb/test-render.sh sets it up.
func TestAgainstCaddyDynamic(t *testing.T) {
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

	web := httpRoute(31, "dynamic", "dynamic.example.com")
	web.TLS, web.Backends, web.Dynamic = TLSNone, []Backend{{Address: "app1:80"}}, true
	web.Options.Health = &Health{Path: "/health", Interval: Duration(time.Second), Timeout: Duration(time.Second)}
	ws := httpRoute(32, "ws", "ws.example.com")
	ws.TLS, ws.Backends = TLSNone, []Backend{{Address: "app3:80"}}
	tcp := l4Route(33, "tcp", KindTCP, 7001, "app3:80")
	routes := []Route{web, ws, tcp}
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
	running := func() string {
		t.Helper()
		c, err := admin.Config(ctx)
		if err != nil {
			t.Fatal(err)
		}
		h, _ := Hash(c)
		return h
	}
	loaded := running()

	put := func(backends ...Backend) UpstreamList {
		t.Helper()
		r := web
		r.Backends = backends
		draining := map[string]bool{}
		for i, b := range backends {
			if b.Weight < 0 {
				draining[b.Address] = true
				r.Backends[i].Weight = 0
			}
		}
		l := UpstreamListFor(&r, draining)
		if err := admin.PutUpstreams(ctx, "31", l); err != nil {
			t.Fatal(err)
		}
		return l
	}
	put(Backend{Address: "app1:80"})

	webClient := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, lbHost+":80")
			},
		},
	}
	nameRE := regexp.MustCompile(`(?m)^Name: (\S+)`)
	get := func() (string, error) {
		resp, err := webClient.Get("http://" + web.Hostnames[0] + "/")
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			return "", fmt.Errorf("status %d", resp.StatusCode)
		}
		if m := nameRE.FindSubmatch(b); m != nil {
			return string(m[1]), nil
		}
		return "", fmt.Errorf("no Name in %q", b)
	}
	for i := 0; ; i++ {
		if _, err := get(); err == nil {
			break
		} else if i == 20 {
			t.Fatal(err)
		}
		time.Sleep(250 * time.Millisecond)
	}

	// A WebSocket and a TCP connection on other routes, open throughout
	sock := openWebSocket(t, lbHost+":80", ws.Hostnames[0])
	defer sock.Close()
	conn := openTCP(t, lbHost+":7001")
	defer conn.Close()
	alive := func(when string) {
		t.Helper()
		if err := sock.echo(when); err != nil {
			t.Fatalf("WebSocket %s: %v", when, err)
		}
		if err := conn.request(); err != nil {
			t.Fatalf("TCP connection %s: %v", when, err)
		}
	}
	alive("at the start")

	type result struct {
		start time.Time
		name  string
		err   error
	}
	var mu sync.Mutex
	var results []result
	stop := make(chan struct{})
	var wg sync.WaitGroup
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
				start := time.Now()
				name, err := get()
				mu.Lock()
				results = append(results, result{start, name, err})
				mu.Unlock()
				time.Sleep(10 * time.Millisecond)
			}
		}()
	}
	// The results of requests started in [from, to)
	window := func(from, to time.Time) (names map[string]int, failed []string, n int) {
		mu.Lock()
		defer mu.Unlock()
		names = map[string]int{}
		for _, r := range results {
			if r.start.Before(from) || !r.start.Before(to) {
				continue
			}
			n++
			if r.err != nil {
				failed = append(failed, r.err.Error())
			} else {
				names[r.name]++
			}
		}
		return names, failed, n
	}

	type phase struct {
		name     string
		backends []Backend
		check    func(names map[string]int) error
	}
	only := func(want ...string) func(map[string]int) error {
		return func(names map[string]int) error {
			for name := range names {
				if !strings.Contains(" "+strings.Join(want, " ")+" ", " "+name+" ") {
					return fmt.Errorf("reached %s", name)
				}
			}
			if len(names) != len(want) {
				return fmt.Errorf("reached %v, want %v", names, want)
			}
			return nil
		}
	}
	phases := []phase{
		{"app2 added", []Backend{{Address: "app1:80"}, {Address: "app2:80"}}, only("app1", "app2")},
		{"app3 added", []Backend{{Address: "app1:80"}, {Address: "app2:80"}, {Address: "app3:80"}}, only("app1", "app2", "app3")},
		{"app1 draining", []Backend{{Address: "app1:80", Weight: -1}, {Address: "app2:80"}, {Address: "app3:80"}}, only("app2", "app3")},
		{"app1 removed", []Backend{{Address: "app2:80"}, {Address: "app3:80"}}, only("app2", "app3")},
		{"app2 weighs 3", []Backend{{Address: "app2:80", Weight: 3}, {Address: "app3:80"}}, func(names map[string]int) error {
			if err := only("app2", "app3")(names); err != nil {
				return err
			}
			ratio := float64(names["app2"]) / float64(names["app3"])
			if ratio < 2.5 || ratio > 3.5 {
				return fmt.Errorf("app2:app3 is %.2f, want about 3", ratio)
			}
			return nil
		}},
	}
	time.Sleep(2 * time.Second)
	for _, p := range phases {
		put(p.backends...)
		from := time.Now()
		time.Sleep(4 * time.Second)
		names, failed, n := window(from, time.Now())
		alive("after " + p.name)
		t.Logf("%-14s %4d requests, %d failed, backends %v", p.name+":", n, len(failed), names)
		if len(failed) > 0 {
			t.Errorf("%s: %d requests failed: %s", p.name, len(failed), strings.Join(uniq(failed), "; "))
		}
		if err := p.check(names); err != nil {
			t.Errorf("%s: %v", p.name, err)
		}
	}
	if h := running(); h != loaded {
		t.Errorf("the config changed while only lists did")
	} else {
		t.Log("ok   no config load; the WebSocket and the TCP connection stayed open")
	}
	all, failed, n := window(time.Time{}, time.Now())
	if len(failed) > 0 {
		t.Errorf("%d of %d requests failed while lists changed", len(failed), n)
	}
	t.Logf("ok   %d requests while lists changed, %d failed (%v)", n, len(failed), all)

	// Docktrine is down from here: nothing more is put. app2 dies.
	list := put(Backend{Address: "app2:80"}, Backend{Address: "app3:80"})
	docker := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", dockerSock)
		},
	}}
	dockerPost := func(name, action string) {
		t.Helper()
		resp, err := docker.Post("http://docker/v1.41/containers/"+prefix+name+"/"+action, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			t.Fatalf("docker %s %s: %s", action, name, resp.Status)
		}
	}
	time.Sleep(time.Second)
	killed := time.Now()
	dockerPost("app2", "kill")
	// fall 2 × interval 1s, plus a check's 1s timeout
	caught := killed.Add(4 * time.Second)
	time.Sleep(10 * time.Second)
	names, failed, n := window(caught, time.Now())
	t.Logf("app2 killed:   %4d requests once the checks caught it, %d failed, backends %v", n, len(failed), names)
	if len(failed) > 0 || names["app2"] > 0 || n == 0 {
		t.Errorf("with Docktrine down, app2's death wasn't handled: %d failed, %d reached app2: %s", len(failed), names["app2"], strings.Join(uniq(failed), "; "))
	}
	_, during, nDuring := window(killed, caught)
	t.Logf("               %4d requests while the checks caught it, %d failed", nDuring, len(during))

	// The gateway restarts, still without Docktrine
	restarted := time.Now()
	dockerPost("lb", "restart")
	t.Log("restarted the gateway")
	var up time.Time
	for i := 0; i < 100; i++ {
		if st, err := admin.Upstreams(ctx); err == nil {
			if got, ok := st["31"]; ok {
				up = time.Now()
				if got.Hash != list.Hash || len(got.Backends) != 2 {
					t.Errorf("after the restart the list is %+v, want the last one put", got)
				}
				break
			}
			t.Fatalf("after the restart there's no list for route 31: %v", st)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if up.IsZero() {
		t.Fatal("the gateway didn't come back")
	}
	// Requests cut by the restart time out (10 s) before their visitors
	// send new ones
	time.Sleep(20 * time.Second)
	close(stop)
	wg.Wait()
	// Requests started once Caddy was back
	names, failed, n = window(up, time.Now())
	t.Logf("restarted:     %4d requests after the gateway was back (%s after the restart), %d failed, backends %v", n, up.Sub(restarted).Round(time.Millisecond), len(failed), names)
	_, cut, nCut := window(restarted, up)
	t.Logf("               %4d requests sent while it restarted, %d failed", nCut, len(cut))
	if n == 0 || len(failed) > 0 || names["app3"] == 0 {
		t.Errorf("after the restart: %d failed: %s", len(failed), strings.Join(uniq(failed), "; "))
	}
	st, err := admin.Upstreams(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range st["31"].Backends {
		t.Logf("               %s healthy=%v %s", b.Address, b.Healthy, b.Error)
		if (b.Address == "app2:80") == b.Healthy {
			t.Errorf("%s healthy=%v after the restart", b.Address, b.Healthy)
		}
	}
	dockerPost("app2", "start")
	if err := admin.DeleteUpstreams(ctx, "31"); err != nil {
		t.Error(err)
	}
}

// wsConn is a WebSocket client, just enough to send and read text.
type wsConn struct {
	net.Conn
	r *bufio.Reader
}

func openWebSocket(t *testing.T, addr, host string) *wsConn {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(c, "GET /echo HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"+
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n", host)
	r := bufio.NewReader(c)
	resp, err := http.ReadResponse(r, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("WebSocket upgrade: %s", resp.Status)
	}
	return &wsConn{c, r}
}

// echo sends a text message and reads it back.
func (c *wsConn) echo(msg string) error {
	c.SetDeadline(time.Now().Add(5 * time.Second))
	mask := make([]byte, 4)
	rand.Read(mask)
	frame := append([]byte{0x81, 0x80 | byte(len(msg))}, mask...)
	for i := range len(msg) {
		frame = append(frame, msg[i]^mask[i%4])
	}
	if _, err := c.Write(frame); err != nil {
		return err
	}
	head := make([]byte, 2)
	if _, err := io.ReadFull(c.r, head); err != nil {
		return err
	}
	body := make([]byte, head[1]&0x7f)
	if _, err := io.ReadFull(c.r, body); err != nil {
		return err
	}
	if string(body) != msg {
		return fmt.Errorf("echoed %q, sent %q", body, msg)
	}
	return nil
}

// tcpConn is one connection through a tcp route to whoami, kept open.
type tcpConn struct {
	net.Conn
	r *bufio.Reader
}

func openTCP(t *testing.T, addr string) *tcpConn {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return &tcpConn{c, bufio.NewReader(c)}
}

// request sends an HTTP request on the open connection.
func (c *tcpConn) request() error {
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(c, "GET / HTTP/1.1\r\nHost: tcp\r\n\r\n"); err != nil {
		return err
	}
	resp, err := http.ReadResponse(c.r, nil)
	if err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if err == nil && resp.StatusCode != 200 {
		err = fmt.Errorf("status %d", resp.StatusCode)
	}
	return err
}
