package docktrine

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
)

func newPool(t *testing.T) *pool {
	t.Helper()
	p := &pool{routes: map[string]*route{}, file: filepath.Join(t.TempDir(), "upstreams.json")}
	t.Cleanup(func() {
		for _, id := range p.routeIDs() {
			p.remove(id)
		}
	})
	return p
}

func addresses(bs []Backend) string {
	var out []string
	for _, b := range bs {
		out = append(out, b.Address)
	}
	return strings.Join(out, ",")
}

func TestRepeat(t *testing.T) {
	for _, c := range []struct {
		backends []Backend
		want     string
	}{
		{[]Backend{{Address: "a"}, {Address: "b"}}, "a,b"},
		{[]Backend{{Address: "a", Weight: 2}, {Address: "b", Weight: 2}}, "a,b"},
		{[]Backend{{Address: "a", Weight: 3}, {Address: "b"}, {Address: "c"}}, "a,b,a,c,a"},
		// Intermittent replicas weigh a quarter
		{[]Backend{{Address: "a", Weight: 4}, {Address: "b", Weight: 4}, {Address: "c", Weight: 1}}, "a,b,a,b,c,a,b,a,b"},
		{[]Backend{{Address: "a", Weight: 7}}, "a"},
	} {
		if got := addresses(repeat(c.backends)); got != c.want {
			t.Errorf("%v: %s, want %s", c.backends, got, c.want)
		}
	}
	// Big weights are scaled down, keeping every backend
	got := repeat([]Backend{{Address: "a", Weight: 1000}, {Address: "b", Weight: 1}})
	n := strings.Count(addresses(got), "b")
	if len(got) > maxRepeated+1 || n != 1 {
		t.Errorf("scaled: %d entries, b %d times", len(got), n)
	}
}

func TestCandidatesFailOpen(t *testing.T) {
	p := newPool(t)
	// A long interval: only the first round of checks runs
	h := Health{Interval: caddy.Duration(time.Hour)}
	p.set("1", List{Backends: []Backend{{Address: "a"}, {Address: "b"}, {Address: "c", Draining: true}}, Health: h}, false)
	time.Sleep(50 * time.Millisecond)
	r := p.routes["1"]
	set := func(addr string, healthy bool) {
		p.mu.Lock()
		r.health[addr].healthy = healthy
		p.mu.Unlock()
	}
	set("a", true)
	set("b", false)
	if _, got := p.candidates("1"); addresses(got) != "a" {
		t.Errorf("candidates %q, want a", addresses(got))
	}
	set("a", false)
	if _, got := p.candidates("1"); addresses(got) != "a,b" {
		t.Errorf("none healthy: %q, want every backend not draining", addresses(got))
	}
	if _, got := p.candidates("missing"); got != nil {
		t.Errorf("unknown route: %v", got)
	}
}

func TestSetKeepsHealthAndRecord(t *testing.T) {
	p := newPool(t)
	h := Health{Interval: caddy.Duration(time.Hour), Fall: 2, Rise: 3}
	p.set("1", List{Backends: []Backend{{Address: "a"}}, Health: h}, false)
	r := p.routes["1"]
	fail := errors.New("refused")
	p.record("1", r, "a", fail)
	if !r.health["a"].healthy {
		t.Fatal("out after one failure, fall is 2")
	}
	p.record("1", r, "a", fail)
	if r.health["a"].healthy {
		t.Fatal("still in after two failures")
	}
	p.record("1", r, "a", nil)
	p.record("1", r, "a", nil)
	if r.health["a"].healthy {
		t.Fatal("back after two passes, rise is 3")
	}
	// A new list keeps a's state and starts b healthy
	p.set("1", List{Backends: []Backend{{Address: "a"}, {Address: "b"}}, Health: h}, false)
	r2 := p.routes["1"]
	if r2.health["a"].healthy || r2.health["a"].passes != 2 || !r2.health["b"].healthy {
		t.Errorf("after set: a=%+v b=%+v", *r2.health["a"], *r2.health["b"])
	}
	select {
	case <-r.stop:
	default:
		t.Error("the old list's checker wasn't stopped")
	}
}

func TestProbe(t *testing.T) {
	code := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" || (r.Host != "web.example.com" && !strings.HasPrefix(r.Host, "127.0.0.1")) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(code)
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	ctx := t.Context()
	if err := probe(ctx, addr, Health{Path: "/health"}); err != nil {
		t.Errorf("200: %v", err)
	}
	// Through a node's Traefik, which routes by Host
	if err := probe(ctx, addr, Health{Path: "/health", Host: "web.example.com"}); err != nil {
		t.Errorf("with Host: %v", err)
	}
	if err := probe(ctx, addr, Health{Path: "/health", Host: "other.example.com"}); err == nil {
		t.Error("the wrong Host passed")
	}
	code = http.StatusServiceUnavailable
	if err := probe(ctx, addr, Health{Path: "/health"}); err == nil {
		t.Error("503 passed")
	}
	if err := probe(ctx, addr, Health{Path: "/health", Status: "5xx"}); err != nil {
		t.Errorf("503 with 5xx: %v", err)
	}
	if err := probe(ctx, addr, Health{}); err != nil {
		t.Errorf("tcp dial: %v", err)
	}
	if err := probe(ctx, "127.0.0.1:1", Health{}); err == nil {
		t.Error("dial to a closed port passed")
	}
	if got := checkAddress("10.0.0.1:80", Health{Port: 9000}); got != "10.0.0.1:9000" {
		t.Errorf("health port: %s", got)
	}
}

func TestChecksTakeBackendOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	addr := strings.TrimPrefix(srv.URL, "http://")
	p := newPool(t)
	h := Health{Path: "/", Interval: caddy.Duration(250 * time.Millisecond), Timeout: caddy.Duration(200 * time.Millisecond)}
	p.set("1", List{Backends: []Backend{{Address: addr}, {Address: "127.0.0.1:1"}}, Health: h}, false)
	time.Sleep(800 * time.Millisecond)
	if _, got := p.candidates("1"); addresses(got) != addr {
		t.Errorf("candidates %q, want only the live server", addresses(got))
	}
	srv.Close()
	time.Sleep(800 * time.Millisecond)
	st := p.status(nil)["1"]
	if st.Backends[0].Healthy || st.Backends[0].Error == "" || st.Backends[0].CheckedAt == nil {
		t.Errorf("closed server still healthy: %+v", st.Backends[0])
	}
}

func TestAdminAndStateFile(t *testing.T) {
	old := thePool
	thePool = newPool(t)
	defer func() { thePool = old }()
	a := &Admin{}
	handler := map[string]caddy.AdminHandler{}
	for _, rt := range a.Routes() {
		handler[rt.Pattern] = rt.Handler
	}
	do := func(method, path, body string) (*httptest.ResponseRecorder, error) {
		rec := httptest.NewRecorder()
		h := handler["/docktrine/upstreams/"]
		if path == "/docktrine/upstreams" {
			h = handler[path]
		}
		return rec, h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	}
	body := `{"hash":"abc","backends":[{"address":"127.0.0.1:1","weight":2},{"address":"127.0.0.1:2","draining":true}],"health":{"interval":"1h"},"max_requests":5}`
	if _, err := do(http.MethodPut, "/docktrine/upstreams/7", body); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{"backends":[{"address":"a:1"},{"address":"a:1"}]}`,
		`{"backends":[{"address":""}]}`,
		`{"backends":[],"health":{"status":"abc"}}`,
		`{"backends":[],"nope":1}`,
	} {
		if _, err := do(http.MethodPut, "/docktrine/upstreams/8", bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	rec, err := do(http.MethodGet, "/docktrine/upstreams", "")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Routes map[string]RouteStatus `json:"routes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	r := got.Routes["7"]
	if len(got.Routes) != 1 || r.Hash != "abc" || len(r.Backends) != 2 || !r.Backends[1].Draining || r.MaxRequests != 5 {
		t.Fatalf("GET: %s", rec.Body.String())
	}

	// The state file has the list, and a new process would load it
	data, err := os.ReadFile(thePool.file)
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]List
	if err := json.Unmarshal(data, &saved); err != nil || saved["7"].Hash != "abc" || saved["7"].Backends[0].Weight != 2 {
		t.Fatalf("state file: %s (%v)", data, err)
	}
	u := &Upstreams{Route: "7"}
	ups, _ := u.GetUpstreams(nil)
	if len(ups) != 1 || ups[0].Dial != "127.0.0.1:1" || ups[0].MaxRequests != 5 {
		t.Errorf("upstreams: %+v", ups)
	}

	if _, err := do(http.MethodDelete, "/docktrine/upstreams/7", ""); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(thePool.file)
	if strings.TrimSpace(string(data)) != "{}" {
		t.Errorf("state file after delete: %s", data)
	}
}
