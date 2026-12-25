package commands

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/console"
	"github.com/fasthttp/websocket"
)

func TestParseMemory(t *testing.T) {
	for in, want := range map[string]int{"512": 512, "512MB": 512, "2GB": 2048, "2g": 2048, "1.5 GiB": 1536, "768m": 768} {
		if got, err := parseMemory(in); err != nil || got != want {
			t.Errorf("%s: %d, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "GB", "0", "-1GB", "lots", "1TB", "NaN", "Inf", "0x10", "1e3"} {
		if got, err := parseMemory(in); err == nil {
			t.Errorf("%q: %d", in, got)
		}
	}
}

// fakeAPI answers from answers, in order for each method and path; the last
// one stays.
func fakeAPI(t *testing.T, answers map[string][]string) *[]string {
	t.Helper()
	setHome(t.TempDir(), t.Setenv)
	poll := databasePoll
	databasePoll = time.Millisecond
	t.Cleanup(func() { databasePoll = poll })
	var mu sync.Mutex
	sent := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		call := r.Method + " " + r.URL.RequestURI()
		*sent = append(*sent, strings.TrimSpace(call+" "+string(body)))
		list := answers[call]
		if len(list) == 0 {
			w.WriteHeader(404)
			w.Write([]byte(`{"error":"database not found"}`))
			return
		}
		if len(list) > 1 {
			answers[call] = list[1:]
		}
		code, text, _ := strings.Cut(list[0], " ")
		var status int
		fmt.Sscan(code, &status)
		w.WriteHeader(status)
		w.Write([]byte(text))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("DOCKTRINE_API_URL", srv.URL)
	t.Setenv("DOCKTRINE_API_KEY", "k")
	return sent
}

const change = `202 {"database":{"name":"shop-db"},"operation":{"id":3,"kind":"%s","status":"running"}}`

func operation(kind, status, message, log string) string {
	data, _ := json.Marshal(map[string]any{"name": "shop-db", "operations": []any{
		map[string]any{"id": 4, "kind": "later", "status": "failed"},
		map[string]any{"id": 3, "kind": kind, "status": status, "message": message, "log": log}}})
	return "200 " + string(data)
}

func TestCreateDatabase(t *testing.T) {
	ok := `200 {"checks":[{"status":"ok","title":"4 GB free"},{"status":"warning","title":"Network off","detail":"Turn it on"}]}`
	answers := map[string][]string{
		"POST /api/databases/preflight": {ok},
		"POST /api/databases":           {fmt.Sprintf(change, "create")},
		"GET /api/databases/shop-db": {operation("create", "running", "", "one\n"), operation("create", "running", "", "one\ntwo\n"),
			operation("create", "succeeded", "", "one\ntwo\nReady\n")},
	}
	sent := fakeAPI(t, answers)
	out := mustRun(t, "", "db", "create", "shop-db", "--memory", "2GB", "--version", "17", "--cpus", "1.5")
	if !strings.Contains(out, "one\ntwo\nReady\nshop-db is running") || !strings.Contains(out, "warning  Network off\n         Turn it on") {
		t.Errorf("printed %q", out)
	}
	want := `{"name":"shop-db","node":"","version":"17","memory_mb":2048,"cpus":1.5}`
	if len(*sent) != 5 || (*sent)[0] != "POST /api/databases/preflight "+want || (*sent)[1] != "POST /api/databases "+want {
		t.Errorf("sent %q", *sent)
	}

	// A failed check: nothing is asked for
	answers["POST /api/databases/preflight"] = []string{`200 {"checks":[{"status":"failed","title":"Not enough memory"}]}`}
	*sent = nil
	if out, err := run(t, "", "db", "create", "shop-db"); err == nil || !strings.Contains(out, "failed   Not enough memory") || len(*sent) != 1 {
		t.Errorf("%q, %v, sent %q", out, err, *sent)
	}
}

func TestDatabaseOperationFails(t *testing.T) {
	cleanup := databaseCleanup
	t.Cleanup(func() { databaseCleanup = cleanup })
	answers := map[string][]string{
		"POST /api/databases/shop-db/start": {fmt.Sprintf(change, "start")},
		"GET /api/databases/shop-db":        {operation("start", "failed", "no room", "Failed: no room\n")},
	}
	fakeAPI(t, answers)
	if out, err := run(t, "", "db", "start", "shop-db"); err == nil || !strings.Contains(err.Error(), "start of shop-db failed: no room") || strings.Contains(out, "is running") {
		t.Errorf("%q, %v", out, err)
	}
	// The node can't be reached to clean up: this doesn't wait for ever
	databaseCleanup = 0
	answers["GET /api/databases/shop-db"] = []string{operation("start", "undoing", "no room", "")}
	if _, err := run(t, "", "db", "start", "shop-db"); err == nil || !strings.Contains(err.Error(), "keeps trying") {
		t.Errorf("undoing: %v", err)
	}
	delete(answers, "GET /api/databases/shop-db")
	if _, err := run(t, "", "db", "start", "shop-db"); err == nil || !strings.Contains(err.Error(), "destroyed meanwhile") {
		t.Errorf("gone: %v", err)
	}
}

func TestDestroyDatabase(t *testing.T) {
	keep, all := "DELETE /api/databases/shop-db?delete_data=false", "DELETE /api/databases/shop-db?delete_data=true"
	plan := `200 {"node":"eu-1","removes":["container c"],"keeps":["volume v"]}`
	answers := map[string][]string{
		keep + "&dry_run=true": {plan},
		all + "&dry_run=true":  {`200 {"node":"eu-1","removes":["container c","volume v"],"keeps":[]}`},
		all:                    {fmt.Sprintf(change, "destroy")},
	}
	sent := fakeAPI(t, answers)
	// What it does comes first, and a no changes nothing
	out, err := run(t, "n\n", "db", "destroy", "shop-db")
	if err == nil || !strings.Contains(out, "Removes from eu-1:\n  container c\nKeeps on eu-1:\n  volume v\n") || len(*sent) != 1 {
		t.Errorf("%q, %v, sent %q", out, err, *sent)
	}
	*sent = nil
	if out := mustRun(t, "", "db", "destroy", "shop-db", "--delete-data", "--dry-run"); !strings.Contains(out, "nothing changed") || len(*sent) != 1 {
		t.Errorf("%q, sent %q", out, *sent)
	}
	// With its data, its operations are gone too when it's done
	if out := mustRun(t, "", "db", "destroy", "shop-db", "--delete-data", "--yes"); !strings.Contains(out, "its data are gone") {
		t.Errorf("%q", out)
	}
	answers[keep+"&dry_run=true"] = []string{`200 {"node":"eu-1","removes":[],"keeps":["volume v"]}`}
	if _, err := run(t, "", "db", "destroy", "shop-db", "--yes"); err == nil || !strings.Contains(err.Error(), "destroyed already") {
		t.Errorf("twice: %v", err)
	}
}

// The socket waits for approval as other requests do, and asks for exactly
// what was approved.
func TestConsoleSocket(t *testing.T) {
	setHome(t.TempDir(), t.Setenv)
	poll := approvalPoll
	approvalPoll = time.Millisecond
	t.Cleanup(func() { approvalPoll = poll })
	var sizes, typed []string
	upgrader := websocket.Upgrader{Subprotocols: []string{"docktrine"}}
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/approvals/abc":
			w.Write([]byte(`{"id":"abc","status":"approved"}`))
			return
		case r.Header.Get("X-API-Key") != "k" || r.URL.RequestURI() != "/api/databases/shop-db/console":
			w.WriteHeader(404)
			w.Write([]byte(`{"error":"database not found"}`))
			return
		}
		if asked++; asked == 1 {
			w.WriteHeader(403)
			w.Write([]byte(`{"error":"x","approval":{"id":"abc","url":"https://x/#/approve/abc","expires_at":"2099-01-01T00:00:00Z","why":"y"}}`))
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		send := func(m console.Message) {
			data, _ := json.Marshal(m)
			conn.WriteMessage(websocket.TextMessage, data)
		}
		send(console.Message{Type: console.TypeReady, Shell: "psql"})
		conn.WriteMessage(websocket.BinaryMessage, []byte("shop-db:postgres=# "))
		for len(typed) == 0 || len(sizes) == 0 {
			kind, data, err := conn.ReadMessage()
			if err != nil {
				t.Error(err)
				return
			}
			if kind == websocket.BinaryMessage {
				typed = append(typed, string(data))
			} else {
				sizes = append(sizes, string(data))
			}
		}
		code := 2
		send(console.Message{Type: console.TypeExit, Code: &code})
	}))
	defer srv.Close()
	apiURL, baseURL, apiKey = srv.URL+"/api", srv.URL, "k"

	conn, err := dialSocket("/databases/shop-db/console")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var out bytes.Buffer
	err = bridgeTerminal(conn, strings.NewReader("\\q\r"), &out, func() (int, int, error) { return 120, 40, nil })
	if err == nil || !strings.Contains(err.Error(), "exit code 2") {
		t.Errorf("ended with %v", err)
	}
	if out.String() != "shop-db:postgres=# " || typed[0] != "\\q\r" || sizes[0] != `{"type":"resize","cols":120,"rows":40}` {
		t.Errorf("out %q, typed %q, sizes %q", out.String(), typed, sizes)
	}
	if _, err := dialSocket("/databases/nope/console"); err == nil || err.Error() != "database not found" {
		t.Errorf("a missing one: %v", err)
	}
	if err := openDatabaseConsole("shop-db"); err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Errorf("without a terminal: %v", err)
	}
}

// What changes is checked first, a restart asked about, and a refusal sends
// nothing.
func TestDatabaseSettings(t *testing.T) {
	const url = "/api/databases/shop-db/settings"
	plan := `200 {"checks":[{"id":"restart","status":"warning","title":"max_connections needs a restart"}],"changed":["max_connections","work_mem"],"restart":true}`
	answers := map[string][]string{
		"POST " + url + "/preflight": {plan},
		"PATCH " + url:               {fmt.Sprintf(change, "configure")},
		"GET /api/databases/shop-db": {operation("configure", "succeeded", "", "Trying them on an empty server\nReady\n")},
		"GET " + url:                 {`200 {"memory_mb":1024,"cpus":0,"changed":[{"name":"work_mem","value":"16MB","preset":"10MB","about":"Memory"}]}`},
	}
	sent := fakeAPI(t, answers)
	args := []string{"db", "settings", "shop-db", "max_connections=200", "log_line_prefix=a=b", "--reset", "work_mem", "--memory", "2GB"}
	if out, err := run(t, "n\n", args...); err == nil || len(*sent) != 1 || !strings.Contains(out, "needs a restart") {
		t.Errorf("a no: %q, %v, sent %q", out, err, *sent)
	}
	*sent = nil
	out := mustRun(t, "", append(args, "-y")...)
	var body struct {
		Memory   int                `json:"memory_mb"`
		CPUs     *float64           `json:"cpus"`
		Settings map[string]*string `json:"settings"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix((*sent)[1], "PATCH "+url)), &body); err != nil {
		t.Fatal(err)
	}
	if v, ok := body.Settings["work_mem"]; !ok || v != nil || *body.Settings["max_connections"] != "200" || *body.Settings["log_line_prefix"] != "a=b" || body.Memory != 2048 || body.CPUs != nil {
		t.Errorf("sent %q", *sent)
	}
	if !strings.Contains(out, "Ready") {
		t.Errorf("printed %q", out)
	}
	if out := mustRun(t, "", "db", "settings", "shop-db"); !strings.Contains(out, "16MB") || !strings.Contains(out, "10MB") {
		t.Errorf("the list: %q", out)
	}
	*sent = nil
	if _, err := run(t, "", "db", "settings", "shop-db", "work_mem"); err == nil || len(*sent) != 0 {
		t.Errorf("without a value: %v, sent %q", err, *sent)
	}
	answers["POST "+url+"/preflight"] = []string{`200 {"checks":[{"status":"failed","title":"wal_level is Docktrine's own"}],"changed":["wal_level"]}`}
	if out, err := run(t, "", "db", "settings", "shop-db", "wal_level=minimal", "-y"); err == nil || !strings.Contains(out, "Docktrine's own") || len(*sent) != 1 {
		t.Errorf("a failed check: %q, %v, sent %q", out, err, *sent)
	}
}

func TestDatabaseUsers(t *testing.T) {
	const users = "/api/databases/shop-db/users"
	contents := `200 {"databases":[{"name":"shop","ours":true}],"users":[],"extensions":[]}`
	answers := map[string][]string{
		"GET /api/databases/shop-db/contents":                       {contents},
		"POST " + users:                                             {`201 {"user":"maria","database":"shop","password":"s3cret","url":"postgresql://maria:s3cret@shop-db.internal:5432/shop"}`},
		"POST " + users + "/maria/password":                         {`200 {"user":"maria","database":"shop","password":"other"}`},
		"PATCH " + users + "/maria":                                 {"204 "},
		"DELETE " + users + "/maria":                                {"204 "},
		"DELETE /api/databases/shop-db/databases/shop?dry_run=true": {`200 {"size_bytes":2048,"users":["maria"]}`},
	}
	sent := fakeAPI(t, answers)
	// Its only database is the one meant
	if out := mustRun(t, "", "db", "user", "add", "shop-db", "maria"); !strings.Contains(out, "s3cret@shop-db.internal") || !strings.Contains(out, "isn't shown again") {
		t.Errorf("add: %q", out)
	}
	if last := (*sent)[len(*sent)-1]; !strings.Contains(last, `"database":"shop"`) || !strings.Contains(last, `"rights":"read"`) || !strings.Contains(last, `"limit":5`) {
		t.Errorf("sent %q", last)
	}
	if out := mustRun(t, "", "db", "user", "password", "shop-db", "maria"); !strings.Contains(out, "other") || !strings.Contains(out, "no address yet") {
		t.Errorf("password: %q", out)
	}
	mustRun(t, "", "db", "user", "limit", "shop-db", "maria", "0")
	if last := (*sent)[len(*sent)-1]; last != "PATCH "+users+`/maria {"limit":0}` {
		t.Errorf("sent %q", last)
	}
	*sent = nil
	if _, err := run(t, "n\n", "db", "user", "remove", "shop-db", "maria"); err == nil || len(*sent) != 0 {
		t.Errorf("a no: %v, sent %q", err, *sent)
	}
	out, err := run(t, "n\n", "db", "database", "drop", "shop-db", "shop")
	if err == nil || !strings.Contains(out, "maria") || len(*sent) != 1 {
		t.Errorf("drop, a no: %q, %v, sent %q", out, err, *sent)
	}
	// With more than one, it has to be said
	answers["GET /api/databases/shop-db/contents"] = []string{`200 {"databases":[{"name":"a","ours":true},{"name":"b","ours":true}]}`}
	if _, err := run(t, "", "db", "user", "add", "shop-db", "bo"); err == nil || !strings.Contains(err.Error(), "--database") {
		t.Errorf("which one: %v", err)
	}
}
