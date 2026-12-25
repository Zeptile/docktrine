package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const inspectAnswer = `{"Id":"abc","Name":"/shop","Created":"2026-01-01T00:00:00Z","Path":"/bin/app","Args":["--token=hidden-arg"],
"State":{"Status":"running","Running":true,"Pid":42,"Health":{"Status":"healthy","Log":[{"Output":"hidden-output"}]}},
"Config":{"Env":["PASSWORD=hidden-env"],"Cmd":["hidden-cmd"],"Labels":{"traefik.enable":"true"},"Healthcheck":{"Test":["hidden-test"]}},
"HostConfig":{"NetworkMode":"shop","Binds":["/hidden-bind:/x"]},
"Mounts":[{"Source":"/hidden-mount"}],
"NetworkSettings":{"Ports":{"80/tcp":[{"HostIp":"0.0.0.0","HostPort":"8080"}],"81/tcp":null},
"Networks":{"shop":{"IPAddress":"172.20.0.2","GlobalIPv6Address":"fd00::2","NetworkID":"n1","MacAddress":"hidden-mac"}}}}`

// filterFor starts a filter in front of a stand-in for Docker, and returns
// a client of the filter and what Docker was asked.
func filterFor(t *testing.T, docker http.HandlerFunc) (*http.Client, func() []string) {
	t.Helper()
	dir := t.TempDir()
	var mu sync.Mutex
	asked := []string{}
	l, err := net.Listen("unix", filepath.Join(dir, "docker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	up := &httptest.Server{Listener: l, Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		if r.Header.Get("X-Registry-Auth") != "" {
			t.Error("the client's headers reached Docker")
		}
		docker(w, r)
	})}}
	up.Start()
	t.Cleanup(up.Close)

	path := filepath.Join(dir, "filter", "docker.sock")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveSocket(ctx, path, l.Addr().String()) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("the filter ended with %v", err)
		}
	})
	for i := 0; ; i++ {
		if fi, err := os.Stat(path); err == nil {
			if c, err := net.Dial("unix", path); err == nil {
				c.Close()
				if fi, _ = os.Stat(path); fi.Mode().Perm() == 0o600 {
					break
				}
			}
		}
		if i > 200 {
			t.Fatal("the filter never listened, for its owner only")
		}
		time.Sleep(10 * time.Millisecond)
	}
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}}
	t.Cleanup(c.CloseIdleConnections)
	return c, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(asked)
	}
}

func fakeDocker(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Api-Version", "1.54")
	w.Header().Set("Server", "hidden-server")
	switch p := r.URL.Path; {
	case strings.HasSuffix(p, "/_ping"):
		io.WriteString(w, "OK")
	case strings.HasSuffix(p, "/version"):
		io.WriteString(w, `{"Version":"29.1","ApiVersion":"1.54","KernelVersion":"hidden-kernel"}`)
	case strings.HasSuffix(p, "/containers/json"):
		io.WriteString(w, `[{"Id":"abc","Names":["/shop"],"Command":"hidden-cmd","Mounts":[{"Source":"/hidden-mount"}]}]`)
	case strings.HasSuffix(p, "/containers/gone/json"):
		w.WriteHeader(404)
		io.WriteString(w, `{"message":"No such container: gone","detail":"hidden-detail"}`)
	default:
		io.WriteString(w, inspectAnswer)
	}
}

func TestSocketAnswers(t *testing.T) {
	c, asked := filterFor(t, fakeDocker)
	for _, tt := range []struct{ method, target, docker, want string }{
		{"HEAD", "/_ping", "/_ping", ""},
		{"GET", "/_ping", "/_ping", "OK"},
		{"GET", "/v1.54/version", "/v1.54/version", `{"Version":"29.1","ApiVersion":"1.54","MinAPIVersion":"","Os":"","Arch":""}`},
		{"GET", "/containers/json", "/containers/json", `[{"Id":"abc"}]`},
		{"GET", "/v1.44/containers/json?all=1", "/v1.44/containers/json?all=1", `[{"Id":"abc"}]`},
		{"GET", "/v1.54/containers/abc/json", "/v1.54/containers/abc/json",
			`{"Id":"abc","Name":"/shop","Created":"2026-01-01T00:00:00Z","State":{"Status":"running","Running":true,"Health":{"Status":"healthy"}},` +
				`"Config":{"Labels":{"traefik.enable":"true"}},"HostConfig":{"NetworkMode":"shop"},` +
				`"NetworkSettings":{"Ports":{"80/tcp":[{"HostIp":"0.0.0.0","HostPort":"8080"}],"81/tcp":null},` +
				`"Networks":{"shop":{"IPAddress":"172.20.0.2","GlobalIPv6Address":"fd00::2","NetworkID":"n1"}}}}`},
	} {
		req, _ := http.NewRequest(tt.method, "http://docker"+tt.target, strings.NewReader("ignored"))
		req.Header.Set("X-Registry-Auth", "x")
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if got := strings.TrimSpace(string(body)); res.StatusCode != 200 || got != tt.want {
			t.Errorf("%s %s: %d %s\nwant %s", tt.method, tt.target, res.StatusCode, got, tt.want)
		}
		if res.Header.Get("Server") != "" {
			t.Errorf("%s %s passed on Docker's headers", tt.method, tt.target)
		}
		if strings.HasSuffix(tt.target, "_ping") && res.Header.Get("Api-Version") != "1.54" {
			t.Errorf("%s %s has no Api-Version, so clients can't agree on one", tt.method, tt.target)
		}
		if got := asked(); got[len(got)-1] != tt.method+" "+tt.docker {
			t.Errorf("%s %s asked Docker %q", tt.method, tt.target, got[len(got)-1])
		}
	}

	res, err := c.Get("http://docker/v1.54/containers/gone/json")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if got := strings.TrimSpace(string(body)); res.StatusCode != 404 || got != `{"message":"No such container: gone"}` {
		t.Errorf("a container that's gone: %d %s", res.StatusCode, got)
	}
}

func TestSocketRefuses(t *testing.T) {
	c, asked := filterFor(t, fakeDocker)
	refused := []string{
		"GET /", "GET /info", "GET /images/json", "GET /networks", "GET /volumes", "GET /secrets", "GET /system/df",
		"GET /containers/abc/logs?stdout=1", "GET /containers/abc/top", "GET /containers/abc/stats", "GET /containers/abc/export",
		"GET /containers/abc/changes", "GET /containers/abc/archive?path=/etc", "GET /containers/abc/attach/ws", "GET /exec/abc/json",
		"POST /containers/create", "POST /containers/abc/start", "POST /containers/abc/exec", "POST /exec/abc/start",
		"POST /containers/abc/json", "PUT /containers/abc/archive?path=/", "DELETE /containers/abc", "DELETE /containers/abc/json",
		"POST /build", "POST /images/create?fromImage=x", "POST /session", "POST /grpc", "POST /auth", "POST /_ping", "POST /version",
		"HEAD /version", "HEAD /containers/json", "HEAD /containers/abc/json", "OPTIONS /containers/json", "PATCH /containers/json",
		"POST /containers/json", "POST /events", "FOO /version",
		// Options Traefik doesn't use
		"GET /containers/json?all=0", "GET /containers/json?all=1&size=1", "GET /containers/json?all=1&all=1", "GET /containers/json?size=1",
		"GET /containers/abc/json?size=1", "GET /version?x=1", "GET /_ping?x=1", "GET /containers/json?all=1;size=1",
		"GET /events", "GET /events?since=1", `GET /events?filters={}`, `GET /events?filters={"type":{"image":true}}`,
		`GET /events?filters={"type":{"container":false}}`, `GET /events?filters={"type":{"container":true,"image":true}}`,
		`GET /events?filters={"type":{"container":true}}&since=1`, `GET /events?filters={"type":["container","image"]}`,
		`GET /events?filters={"type":{"container":true},"event":{"start":true}}`,
		// Other ways to write a path
		"GET /containers/abc/../../info", "GET /containers/../info/json", "GET /containers/%2e%2e/json", "GET /containers/a%2Fb/json",
		"GET //containers/json", "GET /containers/json/", "GET /containers//json", "GET /containers/abc/json/", "GET /./version",
		"GET /v1.54/v1.54/version", "GET /v2/version", "GET /v1.54version", "GET /v1.9999/version", "GET /V1.54/version", "GET /Containers/json",
		"GET /containers/abc%0a/json", "GET /version%00", "GET /containers/json%3Fall=1",
	}
	for _, r := range refused {
		method, target, _ := strings.Cut(r, " ")
		for _, prefix := range []string{"", "/v1.54"} {
			if got := rawStatus(t, c, method, prefix+target); got != 403 {
				t.Errorf("%s %s%s: %d, want 403", method, prefix, target, got)
			}
		}
	}
	for _, target := range []string{"*"} {
		if got := rawStatus(t, c, "OPTIONS", target); got != 403 {
			t.Errorf("OPTIONS %s: %d, want 403", target, got)
		}
	}
	if got := asked(); len(got) > 0 {
		t.Errorf("Docker was asked %q", got)
	}
}

// rawStatus writes the request line as it is, which http.Client would clean.
func rawStatus(t *testing.T, c *http.Client, method, target string) int {
	t.Helper()
	conn, err := c.Transport.(*http.Transport).DialContext(context.Background(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	io.WriteString(conn, method+" "+target+" HTTP/1.1\r\nHost: docker\r\nConnection: close\r\n\r\n")
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	res.Body.Close()
	return res.StatusCode
}

func TestSocketEvents(t *testing.T) {
	next := make(chan string)
	ended := make(chan struct{})
	c, _ := filterFor(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		for {
			select {
			case e := <-next:
				io.WriteString(w, e+"\n")
				w.(http.Flusher).Flush()
			case <-r.Context().Done():
				close(ended)
				return
			}
		}
	})
	// The headers come before the first event
	res, err := c.Get(`http://docker/v1.54/events?filters=%7B%22type%22%3A%7B%22container%22%3Atrue%7D%7D`)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 {
		t.Fatalf("status %d", res.StatusCode)
	}
	lines := make(chan string)
	go func() {
		s := bufio.NewScanner(res.Body)
		for s.Scan() {
			lines <- s.Text()
		}
		close(lines)
	}()
	event := func(action string) string {
		b, _ := json.Marshal(map[string]any{"Type": "container", "Action": action, "time": 1, "timeNano": 2,
			"Actor": map[string]any{"ID": "abc", "Attributes": map[string]string{"image": "hidden-image"}}})
		return string(b)
	}
	for _, action := range []string{"start", "health_status: healthy", "die"} {
		// Not passed on: what the ingress doesn't act on
		next <- event("exec_create: sh -c hidden-cmd")
		next <- event(action)
		select {
		case got := <-lines:
			want := `{"Type":"container","Action":"` + action + `","Actor":{"ID":"abc"},"time":1,"timeNano":2}`
			if got != want {
				t.Errorf("got %s\nwant %s", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s wasn't passed on as it came", action)
		}
	}
	// The ingress goes away: so does the request to Docker
	res.Body.Close()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("Docker's events are still open")
	}
}

func TestSocketDockerAway(t *testing.T) {
	path := filepath.Join(t.TempDir(), "docker.sock")
	w := httptest.NewRecorder()
	newSocketFilter(path).ServeHTTP(w, httptest.NewRequest("GET", "/containers/json", nil))
	if w.Code != 502 || strings.Contains(w.Body.String(), path) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if err := checkSocket(path); err == nil {
		t.Error("the check passes without a filter")
	}
}

// A filter that was killed leaves its socket behind; the next one replaces
// it, and nothing but a socket.
func TestSocketLeftBehind(t *testing.T) {
	path := filepath.Join(t.TempDir(), "docker.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	l.Close()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	if err := serveSocket(ctx, path, "/nowhere"); err != nil {
		t.Error(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := serveSocket(context.Background(), path, "/nowhere"); err == nil {
		t.Error("it replaced a file that isn't a socket")
	}
}
