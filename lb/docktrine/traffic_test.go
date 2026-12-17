package docktrine

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

func TestTrafficCounts(t *testing.T) {
	h := &Traffic{Route: "count"}
	if err := h.Provision(caddy.Context{}); err != nil {
		t.Fatal(err)
	}
	defer h.Cleanup()
	send := func(next caddyhttp.HandlerFunc) {
		defer func() { _ = recover() }()
		repl := caddy.NewReplacer()
		repl.Set("http.reverse_proxy.upstream.hostport", "10.0.0.2:80")
		r := httptest.NewRequest("GET", "/", nil)
		r = r.WithContext(context.WithValue(r.Context(), caddy.ReplacerCtxKey, repl))
		_ = h.ServeHTTP(httptest.NewRecorder(), r, next)
	}
	status := func(codes ...int) caddyhttp.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) error {
			for _, c := range codes {
				w.WriteHeader(c)
			}
			return nil
		}
	}
	send(status(200))
	send(status(103, 404)) // early hints aren't the answer
	send(status(503))
	send(status(101))
	send(func(http.ResponseWriter, *http.Request) error { return nil })
	send(func(w http.ResponseWriter, _ *http.Request) error { _, err := w.Write([]byte("x")); return err })
	send(func(http.ResponseWriter, *http.Request) error { return caddyhttp.Error(502, fmt.Errorf("dial")) })
	send(func(http.ResponseWriter, *http.Request) error { return fmt.Errorf("other") })
	send(func(http.ResponseWriter, *http.Request) error { panic(http.ErrAbortHandler) })
	// A long body after a quick start isn't slow
	send(func(w http.ResponseWriter, _ *http.Request) error {
		w.WriteHeader(200)
		time.Sleep(80 * time.Millisecond)
		return nil
	})
	s := h.counters.status()
	if s.Requests != 10 || s.Err4xx != 1 || s.Err5xx != 4 || s.InFlight != 0 {
		t.Fatalf("%+v", s)
	}
	if b := s.Backends["10.0.0.2:80"]; b.Requests != 10 || b.Err5xx != 4 {
		t.Fatalf("backend: %+v", b)
	}
	var total, slow uint64
	for i, n := range s.Latency {
		total += n
		if i > 0 && latencyBounds[i-1] >= 50 {
			slow += n
		}
	}
	if total != 10 || slow != 0 {
		t.Fatalf("latency: %d requests, %d slow: %v", total, slow, s.Latency)
	}
}

// Counters go on while a config replaces another, and go with the last
// one that has the route.
func TestTrafficAcrossLoads(t *testing.T) {
	provision := func() *Traffic {
		h := &Traffic{Route: "loads"}
		if err := h.Provision(caddy.Context{}); err != nil {
			t.Fatal(err)
		}
		return h
	}
	old := provision()
	old.counters.count(200, time.Millisecond, "")
	next := provision()
	_ = old.Cleanup()
	if n := next.counters.requests.Load(); n != 1 {
		t.Fatalf("%d requests after a load, want 1", n)
	}
	_ = next.Cleanup()
	again := provision()
	defer again.Cleanup()
	if n := again.counters.requests.Load(); n != 0 {
		t.Fatalf("%d requests on a route that was gone, want 0", n)
	}
}

func TestBackendsAreBounded(t *testing.T) {
	c := &counters{}
	for i := range maxBackends * 3 {
		c.count(200, 0, fmt.Sprintf("10.0.0.%d:80", i))
	}
	if len(c.backends) > maxBackends {
		t.Fatalf("%d backends", len(c.backends))
	}
}
