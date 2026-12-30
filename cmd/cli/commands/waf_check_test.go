package commands

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const checkList = `{"requests": [
  {"name": "book", "method": "POST", "target": "/api/bookings", "headers": {"Host": "api.example.com", "Content-Type": "application/json"},
   "body": "{\"sessionId\": \"c1a9f00dc1a9f00d\", \"seat\": 4}"},
  {"name": "list", "method": "GET", "target": "/api/classes", "headers": {"Host": "api.example.com"}},
  {"name": "tracker", "method": "GET", "target": "/t", "headers": {"Host": "stats.example.net"}}]}`

const (
	checkPassed = `{"route_id": 3, "route_name": "shop/prod", "app": "shop", "env": "prod", "mode": "detect", "passed": true, "total": 2}`
	checkFailed = `{"route_id": 3, "route_name": "shop/prod", "app": "shop", "env": "prod", "mode": "block", "passed": false, "total": 2, "refused": 1,
  "requests": [{"index": 0, "name": "book", "method": "POST", "path": "/api/bookings", "status": 403, "rules": [
    {"rule": 943110, "message": "Possible Session Fixation Attack", "variable": "ARGS_NAMES:json.sessionId", "value": "a-value"}]}],
  "exclusions": [{"rule": 943110, "message": "Possible Session Fixation Attack", "path": "/api/bookings", "paths": ["/api/bookings"], "also": []}]}`
)

type checkRun struct {
	// What was sent, nil when nothing was
	sent  map[string]any
	out   string
	after string
	dir   string
	code  int
}

// runCheck runs waf check against an API that answers with status and
// answer, next to file and requests.json.
func runCheck(t *testing.T, status int, answer, file string, args ...string) checkRun {
	t.Helper()
	r := checkRun{dir: t.TempDir()}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch q.URL.Path {
		case "/api/routes":
			io.WriteString(w, `[{"id": 7, "name": "nas.example.com", "kind": "http", "hostnames": ["nas.example.com"]},
				{"id": 3, "name": "shop/prod", "kind": "http", "app": "shop", "env": "prod", "hostnames": ["api.example.com"]}]`)
		case "/api/firewall/check":
			if err := json.NewDecoder(q.Body).Decode(&r.sent); err != nil {
				t.Error(err)
			}
			w.WriteHeader(status)
			io.WriteString(w, answer)
		default:
			w.WriteHeader(404)
			io.WriteString(w, `{"error": "no `+q.URL.Path+`"}`)
		}
	}))
	defer srv.Close()
	t.Setenv("DOCKTRINE_API_URL", srv.URL)
	t.Setenv("DOCKTRINE_API_KEY", "k")
	setHome(t.TempDir(), t.Setenv)
	path := filepath.Join(r.dir, "docktrine.yaml")
	if file != "" {
		if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	list := filepath.Join(r.dir, "requests.json")
	if err := os.WriteFile(list, []byte(checkList), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := range args {
		args[i] = strings.ReplaceAll(args[i], "DIR", r.dir)
	}
	defer func() { failCode = 1 }()
	out, err := run(t, "", append([]string{"waf", "check", "--file", path}, args...)...)
	r.out = out
	if err != nil {
		r.out += err.Error()
		r.code = ExitCode(err)
	}
	b, _ := os.ReadFile(path)
	r.after = string(b)
	return r
}

func TestCheckPasses(t *testing.T) {
	r := runCheck(t, 200, checkPassed, suggestManifest, "prod", "--requests", "DIR/requests.json", "--save", "DIR/tests/saved.json")
	if r.code != 0 || r.after != suggestManifest {
		t.Fatalf("exit %d\n%s", r.code, r.out)
	}
	fw, _ := r.sent["firewall"].(map[string]any)
	if r.sent["app"] != "shop" || r.sent["env"] != "prod" || fw["mode"] != "block" || len(r.sent["requests"].([]any)) != 2 {
		t.Errorf("sent %v", r.sent)
	}
	saved, _ := os.ReadFile(filepath.Join(r.dir, "tests", "saved.json"))
	sent, _ := json.Marshal(r.sent)
	for what, s := range map[string]string{"sent": string(sent), "saved": string(saved)} {
		if strings.Contains(s, "c1a9f00d") || !strings.Contains(s, "sessionId") {
			t.Errorf("%s with its secret, or without its name:\n%s", what, s)
		}
	}
	has(t, r.out, "2 requests, 0 refused, 0 not checked", "in detect there", "stats.example.net (1)", "sending: 1 secret.", "Saved 2 requests")
}

func TestCheckRefuses(t *testing.T) {
	r := runCheck(t, 200, checkFailed, suggestManifest, "prod", "--requests", "DIR/requests.json")
	if r.code != 1 || r.after != suggestManifest {
		t.Fatalf("exit %d\n%s", r.code, r.out)
	}
	has(t, r.out, "Refused (403)   POST /api/bookings   book", "943110 Possible Session", "Matched   ARGS_NAMES:json.sessionId",
		"--write does", "- { rule: 943110, path: /api/bookings }", "1 request of 2 refused")
	if strings.Contains(r.out, "a-value") {
		t.Errorf("printed what matched:\n%s", r.out)
	}

	r = runCheck(t, 200, checkFailed, suggestManifest, "prod", "--requests", "DIR/requests.json", "--write")
	want := strings.Replace(suggestManifest, "        mode: block\n", "        mode: block\n        exclusions:\n"+
		"          # Possible Session Fixation Attack\n          - { rule: 943110, path: /api/bookings }\n", 1)
	if r.code != 1 || r.after != want {
		t.Fatalf("exit %d\n%s\n%s", r.code, r.out, r.after)
	}
	has(t, r.out, "Check again")

	r = runCheck(t, 200, checkFailed, suggestManifest, "prod", "--requests", "DIR/requests.json", "--json")
	var out struct {
		Passed bool
		Files  struct{ Kept int }
	}
	if err := json.Unmarshal([]byte(r.out[:strings.LastIndex(r.out, "}")+1]), &out); err != nil || out.Passed || out.Files.Kept != 2 || r.code != 1 {
		t.Errorf("%v, exit %d\n%s", err, r.code, r.out)
	}
}

func TestCheckTargets(t *testing.T) {
	r := runCheck(t, 200, checkPassed, suggestManifest, "prod", "--requests", "DIR/requests.json", "--deployed")
	if r.code != 0 || r.sent["route"] != 3.0 || r.sent["firewall"] != nil {
		t.Errorf("--deployed: exit %d, sent %v\n%s", r.code, r.sent, r.out)
	}
	// No firewall in the file is the default's, not what runs now
	r = runCheck(t, 200, checkPassed, suggestManifest, "staging", "--requests", "DIR/requests.json", "--map", "api.example.com=staging.example.com")
	if fw, ok := r.sent["firewall"].(map[string]any); !ok || len(fw) != 0 || r.code != 0 {
		t.Errorf("staging: exit %d, sent %v\n%s", r.code, r.sent, r.out)
	}
	r = runCheck(t, 200, checkPassed, suggestManifest, "preview", "--branch", "Fix/Cart", "--requests", "DIR/requests.json", "--map", "api.example.com=fix-cart.example.com")
	if r.code != 0 || r.sent["env"] != "preview-fix-cart" {
		t.Errorf("preview: exit %d, sent %v\n%s", r.code, r.sent, r.out)
	}
	r = runCheck(t, 200, strings.ReplaceAll(strings.ReplaceAll(checkFailed, `"shop/prod", "app": "shop", "env": "prod"`, `"nas.example.com"`), `"route_id": 3`, `"route_id": 7`),
		"", "nas.example.com", "--requests", "DIR/requests.json", "--map", "api.example.com=nas.example.com")
	if r.code != 1 || r.sent["route"] != 7.0 {
		t.Errorf("custom: exit %d, sent %v", r.code, r.sent)
	}
	has(t, r.out, "docktrine waf exclude nas.example.com 943110:/api/bookings")
}

// Whatever keeps it from telling is a 2, never a 0 or a 1.
func TestCheckCantTell(t *testing.T) {
	away := `{"error": "the load balancer doesn't answer: no such file"}`
	for name, c := range map[string]struct {
		status       int
		answer, file string
		args         []string
		want         string
	}{
		"away":        {503, away, suggestManifest, []string{"prod", "--requests", "DIR/requests.json"}, "doesn't answer"},
		"no access":   {403, `{"error": "You need the \"apps.deploy\" permission"}`, suggestManifest, []string{"prod", "--requests", "DIR/requests.json"}, "apps.deploy"},
		"a proxy":     {502, `<html>`, suggestManifest, []string{"prod", "--requests", "DIR/requests.json"}, "HTTP 502"},
		"half":        {200, `{"total": 2, "passed": false, "unchecked": 1, "stopped": "the check took more than 30s", "requests": [{"index": 1, "name": "list", "method": "GET", "path": "/api/classes", "error": "the check took more than 30s"}]}`, suggestManifest, []string{"prod", "--requests", "DIR/requests.json"}, "more than 30s"},
		"empty":       {200, `{}`, suggestManifest, []string{"prod", "--requests", "DIR/requests.json"}, "0 requests of 2"},
		"no requests": {200, checkPassed, suggestManifest, []string{"staging", "--requests", "DIR/requests.json"}, "--map api.example.com=<hostname>"},
		"no flag":     {200, checkPassed, suggestManifest, []string{"prod"}, "--requests"},
		"bad flag":    {200, checkPassed, suggestManifest, []string{"prod", "--request", "x"}, "unknown flag"},
		"no env":      {200, checkPassed, suggestManifest, nil, "arg"},
		"no file":     {200, checkPassed, suggestManifest, []string{"prod", "--requests", "DIR/nope.har"}, "nope.har"},
		"not a list":  {200, checkPassed, suggestManifest, []string{"prod", "--requests", "DIR/docktrine.yaml"}, "neither"},
		"no manifest": {200, checkPassed, "", []string{"shop/prod", "--requests", "DIR/requests.json"}, "--deployed checks"},
		"over a file": {200, checkPassed, suggestManifest, []string{"prod", "--requests", "DIR/requests.json", "--save", "DIR/requests.json"}, "exists already"},
	} {
		if r := runCheck(t, c.status, c.answer, c.file, c.args...); r.code != 2 || !strings.Contains(r.out, c.want) {
			t.Errorf("%s: exit %d, want 2 and %q:\n%s", name, r.code, c.want, r.out)
		}
	}
	// A request that can't be read isn't a pass either, though the rest is
	har := `{"log": {"entries": [
	  {"request": {"method": "GET", "url": "https://api.example.com/api/classes", "headers": []}},
	  {"request": {"method": "GET", "url": "https://api.example.com/api/other", "headers": []}},
	  {"request": {"method": "POST", "url": "https://api.example.com/api/photo", "bodySize": 900, "headers": [{"name": "Content-Type", "value": "image/png"}, {"name": "Content-Length", "value": "900"}]}}]}}`
	path := filepath.Join(t.TempDir(), "a.har")
	os.WriteFile(path, []byte(har), 0o600)
	if r := runCheck(t, 200, checkPassed, suggestManifest, "prod", "--requests", path); r.code != 2 || !strings.Contains(r.out, "doesn't have its body") {
		t.Errorf("unread: exit %d\n%s", r.code, r.out)
	}
	// Not logged in
	t.Setenv("DOCKTRINE_API_URL", "")
	t.Setenv("DOCKTRINE_API_KEY", "")
	setHome(t.TempDir(), t.Setenv)
	defer func() { failCode = 1 }()
	if _, err := run(t, "", "waf", "check", "prod", "--requests", path); ExitCode(err) != 2 {
		t.Errorf("not logged in: %v, exit %d", err, ExitCode(err))
	}
}

func TestCheckDescription(t *testing.T) {
	const paths = `
paths:
  /api/bookings: { post: { requestBody: { content: { application/json: { schema: { properties: { sessionId: {}, seat: { type: integer } } } } } } } }
  /api/classes: { get: {} }
`
	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	whole := write("a.yaml", "openapi: 3.1.0"+paths)
	r := runCheck(t, 200, checkFailed, suggestManifest, "prod", "--requests", whole, "--from", "shop.example.com")
	if r.code != 1 || r.sent == nil {
		t.Fatalf("exit %d\n%s", r.code, r.out)
	}
	has(t, r.out, "- { rule: 943110, path: /api/bookings }", "examples or made up")
	if strings.Contains(r.out, "--from") {
		t.Errorf("asks for --from, which was given:\n%s", r.out)
	}
	first := r.sent["requests"].([]any)[0].(map[string]any)
	if h := first["headers"].(map[string]any); first["body"] != `{"sessionId":"redacted","seat":1}` || h["Referer"] != "https://shop.example.com/" || h["Host"] != "api.example.com" {
		t.Errorf("sent %v", first)
	}

	if r = runCheck(t, 200, checkPassed, suggestManifest, "prod", "--requests", whole); r.code != 0 {
		t.Errorf("exit %d\n%s", r.code, r.out)
	}
	has(t, r.out, "say which: --from")

	// An operation that can't be made isn't a pass, though the rest is
	part := write("b.yaml", "openapi: 3.1.0"+paths+"  /api/rooms: { put: { requestBody: { $ref: rooms.yaml } } }\n")
	if r = runCheck(t, 200, checkPassed, suggestManifest, "prod", "--requests", part); r.code != 2 {
		t.Errorf("exit %d\n%s", r.code, r.out)
	}
	has(t, r.out, "PUT /api/rooms: it refers to another file (rooms.yaml)", "1 request couldn't be checked")

	elsewhere := write("c.yaml", "openapi: 3.1.0\nservers: [{ url: http://localhost:3000 }]"+paths)
	for want, args := range map[string][]string{
		"--map localhost:3000=<hostname>": {"--requests", elsewhere},
		"none was given":                  {"--requests", "DIR/requests.json", "--from", "https://shop.example.com"},
		"isn't a site's address":          {"--requests", whole, "--from", "https://shop.example.com/cart"},
		"Swagger 2":                       {"--requests", write("d.yaml", "swagger: '2.0'"+paths)},
	} {
		if r := runCheck(t, 200, checkPassed, suggestManifest, append([]string{"prod"}, args...)...); r.code != 2 || r.sent != nil || !strings.Contains(r.out, want) {
			t.Errorf("exit %d, want 2 and %q:\n%s", r.code, want, r.out)
		}
	}
}
