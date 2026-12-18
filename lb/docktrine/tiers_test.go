package docktrine

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	_ "github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

// The tests run Caddy itself, with real backends on local ports: an
// upstream's health can't be set from outside its package.

// tierBackend answers its name over HTTP. stop and start take it down and
// bring it back on the same port.
type tierBackend struct {
	t          *testing.T
	name, addr string
	srv        *http.Server
	// Requests to /hold wait for this
	release chan struct{}
	held    chan struct{}
}

func newTierBackend(t *testing.T, name string) *tierBackend {
	b := &tierBackend{t: t, name: name, addr: "127.0.0.1:0", release: make(chan struct{}), held: make(chan struct{}, 10)}
	b.start()
	t.Cleanup(b.stop)
	return b
}

func (b *tierBackend) start() {
	b.t.Helper()
	ln, err := net.Listen("tcp", b.addr)
	if err != nil {
		b.t.Fatal(err)
	}
	b.addr = ln.Addr().String()
	b.srv = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hold" {
			b.held <- struct{}{}
			<-b.release
		}
		_, _ = io.WriteString(w, b.name)
	})}
	go func(s *http.Server) { _ = s.Serve(ln) }(b.srv)
}

func (b *tierBackend) stop() { _ = b.srv.Close() }

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// tierClient makes a new connection per request, so that the TCP proxy picks
// each time.
var tierClient = &http.Client{
	Transport: &http.Transport{DisableKeepAlives: true},
	Timeout:   10 * time.Second,
}

// tierGet returns the name of the backend that answered, "" if none did.
func tierGet(addr, path string) string {
	res, err := tierClient.Get("http://" + addr + path)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		return ""
	}
	return string(body)
}

// waitAnswers waits until 12 requests in a row are answered by exactly
// these backends ("" for no backend).
func waitAnswers(t *testing.T, addr string, want ...string) {
	t.Helper()
	slices.Sort(want)
	var got []string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		got = nil
		for range 12 {
			if a := tierGet(addr, "/"); !slices.Contains(got, a) {
				got = append(got, a)
			}
		}
		slices.Sort(got)
		if slices.Equal(got, want) {
			return
		}
	}
	t.Fatalf("answers from %q, want %q", got, want)
}

const (
	tierHTTP = "http"
	tierTCP  = "tcp"
)

// runTiers runs Caddy with one route over the backends, the first main of
// them main, and returns its address. With main 0 the inner policy is the
// route's own, without tiers.
func runTiers(t *testing.T, proto, inner string, main, maxRequests int, backends ...*tierBackend) string {
	t.Helper()
	addr := freeAddr(t)
	var ups []map[string]any
	for _, b := range backends {
		if proto == tierHTTP {
			up := map[string]any{"dial": b.addr}
			if maxRequests > 0 {
				up["max_requests"] = maxRequests
			}
			ups = append(ups, up)
		} else {
			ups = append(ups, map[string]any{"dial": []string{b.addr}})
		}
	}
	policy := map[string]any{"policy": "docktrine_tiers", "main": main, "inner": map[string]any{"policy": inner}}
	if main == 0 {
		policy = map[string]any{"policy": inner}
	}
	active := map[string]any{"interval": "50ms", "timeout": "1s"}
	apps := map[string]any{}
	if proto == tierHTTP {
		active["uri"] = "/"
		apps["http"] = map[string]any{"servers": map[string]any{"t": map[string]any{
			"listen":          []string{addr},
			"automatic_https": map[string]any{"disable": true},
			"routes": []any{map[string]any{"handle": []any{map[string]any{
				"handler":        "reverse_proxy",
				"upstreams":      ups,
				"load_balancing": map[string]any{"selection_policy": policy},
				"health_checks":  map[string]any{"active": active},
			}}}},
		}}}
	} else {
		apps["layer4"] = map[string]any{"servers": map[string]any{"t": map[string]any{
			"listen": []string{addr},
			"routes": []any{map[string]any{"handle": []any{map[string]any{
				"handler":        "proxy",
				"upstreams":      ups,
				"load_balancing": map[string]any{"selection": policy},
				"health_checks":  map[string]any{"active": active},
			}}}},
		}}}
	}
	cfg, err := json.Marshal(map[string]any{
		"admin":   map[string]any{"disabled": true, "config": map[string]any{"persist": false}},
		"logging": map[string]any{"logs": map[string]any{"default": map[string]any{"level": "PANIC"}}},
		"apps":    apps,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := caddy.Load(cfg, true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = caddy.Stop() })
	return addr
}

func TestTiersFailover(t *testing.T) {
	for _, c := range []struct{ proto, inner string }{
		{tierHTTP, "round_robin"}, {tierHTTP, "least_conn"}, {tierHTTP, "random"},
		{tierTCP, "round_robin"}, {tierTCP, "least_conn"}, {tierTCP, "random"},
		{tierTCP, "docktrine_random_choose"},
	} {
		t.Run(c.proto+"/"+c.inner, func(t *testing.T) {
			a, b := newTierBackend(t, "a"), newTierBackend(t, "b")
			x, y := newTierBackend(t, "x"), newTierBackend(t, "y")
			addr := runTiers(t, c.proto, c.inner, 2, 0, a, b, x, y)

			waitAnswers(t, addr, "a", "b") // all main up
			a.stop()
			waitAnswers(t, addr, "b") // one down
			b.stop()
			waitAnswers(t, addr, "x", "y") // all down: both backups
			x.stop()
			waitAnswers(t, addr, "y") // and one backup down
			b.start()
			waitAnswers(t, addr, "b") // one back
			b.stop()
			y.stop()
			waitAnswers(t, addr, "") // no backend left
			a.start()
			b.start()
			waitAnswers(t, addr, "a", "b")
		})
	}
}

// Main backends at max_requests are busy, not down: no backup.
func TestTiersFull(t *testing.T) {
	a, b, x := newTierBackend(t, "a"), newTierBackend(t, "b"), newTierBackend(t, "x")
	addr := runTiers(t, tierHTTP, "round_robin", 2, 1, a, b, x)
	waitAnswers(t, addr, "a", "b")

	held := make(chan string, 2)
	for range 2 {
		go func() { held <- tierGet(addr, "/hold") }()
	}
	<-a.held
	<-b.held
	for range 10 {
		if got := tierGet(addr, "/"); got != "" {
			t.Fatalf("with every main backend full, %q answered", got)
		}
	}

	// One full and one down: still not the backup's turn
	b.stop()
	for range 20 {
		if got := tierGet(addr, "/"); got != "" {
			t.Fatalf("with one main backend full and one down, %q answered", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(a.release)
	close(b.release)
	<-held
	<-held
	waitAnswers(t, addr, "a")
}

// With one main backend down, many visitors at once all get the other: none
// gets a backup, and none gets an error.
func TestTiersConcurrent(t *testing.T) {
	for _, c := range []struct{ proto, inner string }{
		{tierHTTP, "round_robin"}, {tierHTTP, "random_choose"},
		{tierTCP, "round_robin"}, {tierTCP, "least_conn"}, {tierTCP, "docktrine_random_choose"},
	} {
		t.Run(c.proto+"/"+c.inner, func(t *testing.T) {
			a, b, x := newTierBackend(t, "a"), newTierBackend(t, "b"), newTierBackend(t, "x")
			addr := runTiers(t, c.proto, c.inner, 2, 0, a, b, x)
			a.stop()
			waitAnswers(t, addr, "b")

			var mu sync.Mutex
			got := map[string]int{}
			var wg sync.WaitGroup
			for range 20 {
				wg.Go(func() {
					for range 50 {
						answer := tierGet(addr, "/")
						mu.Lock()
						got[answer]++
						mu.Unlock()
					}
				})
			}
			wg.Wait()
			if got["b"] != 1000 {
				t.Errorf("answers: %v, want 1000 from b", got)
			}
		})
	}
}

func TestTiersRefused(t *testing.T) {
	ctx, cancel := caddy.NewContext(caddy.Context{Context: t.Context()})
	defer cancel()
	for _, ns := range []string{"http.reverse_proxy.selection_policies", "layer4.proxy.selection_policies"} {
		for cfg, want := range map[string]string{
			`{"main": 1, "inner": {"policy": "round_robin"}}`: "",
			`{"inner": {"policy": "round_robin"}}`:            "main must be at least 1",
			`{"main": 1}`:                                     "inner is required",
			`{"main": 1, "inner": {"policy": "nope"}}`:        "unknown module",
		} {
			_, err := ctx.LoadModuleByID(ns+".docktrine_tiers", json.RawMessage(cfg))
			if (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
				t.Errorf("%s %s: %v, want %q", ns, cfg, err, want)
			}
		}
	}
	_, err := ctx.LoadModuleByID("layer4.proxy.selection_policies.docktrine_tiers",
		json.RawMessage(`{"main": 1, "inner": {"policy": "random_choose"}}`))
	if err == nil || !strings.Contains(err.Error(), "random_choose") {
		t.Errorf("TCP with random_choose: %v", err)
	}
}

// The tiers have their own copies of the inner policy, and more main
// upstreams than there are is all of them.
func TestTiersCopies(t *testing.T) {
	ctx, cancel := caddy.NewContext(caddy.Context{Context: t.Context()})
	defer cancel()
	cfg := json.RawMessage(`{"main": 3, "inner": {"policy": "round_robin"}}`)
	mod, err := ctx.LoadModuleByID("http.reverse_proxy.selection_policies.docktrine_tiers", cfg)
	if err != nil {
		t.Fatal(err)
	}
	h := mod.(*HTTPTiers)
	if h.main == h.backup {
		t.Error("HTTP: one policy for both tiers")
	}
	if u := h.Select(nil, httptest.NewRequest(http.MethodGet, "/", nil), nil); u != nil {
		t.Errorf("HTTP, no upstreams: %v", u)
	}
	if mod, err = ctx.LoadModuleByID("layer4.proxy.selection_policies.docktrine_tiers", cfg); err != nil {
		t.Fatal(err)
	}
	l := mod.(*L4Tiers)
	if l.main == l.backup {
		t.Error("TCP: one policy for both tiers")
	}
	if u := l.Select(nil, nil); u != nil {
		t.Errorf("TCP, no upstreams: %v", u)
	}
}

// The image is built with the Dockerfile's versions, whatever go.mod says,
// so the tests have to run with the same ones.
func TestVersionsMatchDockerfile(t *testing.T) {
	dockerfile, err := os.ReadFile("../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	mod, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	for arg, module := range map[string]string{
		"CADDY_VERSION":    "github.com/caddyserver/caddy/v2",
		"CADDY_L4_VERSION": "github.com/mholt/caddy-l4",
		"CORAZA_VERSION":   "github.com/corazawaf/coraza/v3",
		"CRS_VERSION":      "github.com/corazawaf/coraza-coreruleset/crs/v4",
	} {
		image := regexp.MustCompile(fmt.Sprintf(`(?m)^ARG %s=(\S+)$`, arg)).FindSubmatch(dockerfile)
		tests := regexp.MustCompile(fmt.Sprintf(`(?m)^\s*(?:require )?%s (\S+)`, regexp.QuoteMeta(module))).FindSubmatch(mod)
		if image == nil || tests == nil {
			t.Errorf("%s: not found in both the Dockerfile and go.mod", module)
			continue
		}
		if string(image[1]) != string(tests[1]) {
			t.Errorf("%s is %s in the Dockerfile (%s) and %s in go.mod", module, image[1], arg, tests[1])
		}
	}
}
