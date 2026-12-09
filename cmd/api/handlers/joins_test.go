package handlers

import (
	"io"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/docker"
	"github.com/gofiber/fiber/v2"
	_ "github.com/mattn/go-sqlite3"
)

func TestJoinCandidates(t *testing.T) {
	r := &nodeReport{
		clientIP:  "203.0.113.7",
		addresses: []string{"10.0.0.5", "203.0.113.7", "127.0.0.1", "fe80::1", "bad host!"},
	}
	want := []string{"203.0.113.7", "10.0.0.5", "127.0.0.1", "fe80::1"}
	if got := r.candidates(""); !reflect.DeepEqual(got, want) {
		t.Errorf("candidates() = %v, want %v", got, want)
	}
	if got := r.candidates("node.lan"); !reflect.DeepEqual(got, []string{"node.lan"}) {
		t.Errorf("an address chosen in Docktrine is the only one tried, got %v", got)
	}
	r.preferred = "192.168.1.9"
	if got := r.candidates(""); !reflect.DeepEqual(got, []string{"192.168.1.9"}) {
		t.Errorf("--address is the only one tried, got %v", got)
	}

	// Tailscale SSH: the tailnet address the request came from is skipped
	ts := &nodeReport{
		clientIP:  "100.109.30.111",
		addresses: []string{"192.168.1.45", "fd7a:115c::1"},
		skip:      []string{"100.109.30.111", "fd7a:115c::1"},
	}
	if got := ts.candidates(""); !reflect.DeepEqual(got, []string{"192.168.1.45"}) {
		t.Errorf("skipped addresses were tried: %v", got)
	}
	ts.preferred = "100.109.30.111"
	if got := ts.candidates(""); !reflect.DeepEqual(got, []string{"100.109.30.111"}) {
		t.Errorf("--address wins over skip, got %v", got)
	}
}

func testJoinHandler(t *testing.T) (*Handler, *fiber.App) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CONFIG_PATH", dir)
	t.Setenv("HOME", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := docker.SetupSSH(dir); err != nil {
		t.Fatal(err)
	}
	h := &Handler{db: db}
	app := fiber.New()
	app.Get("/join/:token", h.JoinScript)
	app.Get("/api/join/:token", h.JoinInfo)
	return h, app
}

func get(t *testing.T, app *fiber.App, path string) (int, string) {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest("GET", path, nil))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestJoinScriptAndInfo(t *testing.T) {
	h, app := testJoinHandler(t)
	join := &database.NodeJoin{Name: "prd2", IngressPort: 8880, BaseURL: "https://docktrine.example.com", CreatedBy: "alex"}
	token, err := h.db.CreateNodeJoin(join)
	if err != nil {
		t.Fatal(err)
	}

	status, script := get(t, app, "/join/"+token)
	if status != 200 || !strings.Contains(script, "DOCKTRINE_URL='https://docktrine.example.com'") ||
		!strings.Contains(script, "JOIN_TOKEN='"+token+"'") || !strings.HasSuffix(script, "main \"$@\"\n") {
		t.Fatalf("script not filled in (status %d)", status)
	}

	status, info := get(t, app, "/api/join/"+token)
	if status != 200 || !strings.Contains(info, "name=prd2\n") || !strings.Contains(info, "ingress_port=8880\n") ||
		!strings.Contains(info, "public_key=ssh-ed25519 ") || !strings.Contains(info, "ssh_user=docktrine\n") {
		t.Fatalf("info = %d %q", status, info)
	}

	// A bad token still gets a script, one that only explains
	status, script = get(t, app, "/join/dkj_"+strings.Repeat("0", 64))
	if status != 200 || !strings.Contains(script, "exit 1") || strings.Contains(script, "install_docker") {
		t.Fatalf("bad token script = %d %q", status, script)
	}
	if status, _ := get(t, app, "/api/join/nonsense"); status != 404 {
		t.Errorf("bad token info status = %d", status)
	}

	// Used: the script can tell a re-run apart
	if err := h.db.FinishNodeJoin(join.ID, "prd2", ""); err != nil {
		t.Fatal(err)
	}
	status, info = get(t, app, "/api/join/"+token)
	if status != 409 || !strings.Contains(info, "joined=prd2\n") || !strings.Contains(info, "public_key=") {
		t.Errorf("used token info = %d %q", status, info)
	}
}

func TestJoinClaim(t *testing.T) {
	h, _ := testJoinHandler(t)
	join := &database.NodeJoin{IngressPort: 8880, BaseURL: "http://localhost:3000"}
	if _, err := h.db.CreateNodeJoin(join); err != nil {
		t.Fatal(err)
	}
	if err := h.db.ClaimNodeJoin(join.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.db.ClaimNodeJoin(join.ID); err != database.ErrJoinBusy {
		t.Fatalf("second claim = %v, want ErrJoinBusy", err)
	}
	// A failed join can be retried
	if err := h.db.FinishNodeJoin(join.ID, "", "no route"); err != nil {
		t.Fatal(err)
	}
	if err := h.db.ClaimNodeJoin(join.ID); err != nil {
		t.Fatalf("retry after failure: %v", err)
	}
}

func TestJoinName(t *testing.T) {
	h, _ := testJoinHandler(t)
	r := &nodeReport{hostname: "Web-01.prod.example.com", sshPort: 22, addresses: []string{"10.0.0.5"}}
	name, err := h.joinName(&database.NodeJoin{}, r)
	if err != nil || name != "web-01" {
		t.Fatalf("joinName = %q, %v", name, err)
	}

	// Taken by another machine: a new name
	h.db.CreateServer(&database.Server{Name: "web-01", Host: "ssh://docktrine@10.9.9.9"})
	if name, _ := h.joinName(&database.NodeJoin{}, r); name != "web-01-2" {
		t.Errorf("joinName with web-01 taken = %q", name)
	}
	// Taken by this machine (a re-run): the same name
	h.db.CreateServer(&database.Server{Name: "web-01-2", Host: "ssh://docktrine@10.0.0.5"})
	if name, _ := h.joinName(&database.NodeJoin{}, r); name != "web-01-2" {
		t.Errorf("rejoin name = %q", name)
	}
	if name, _ := h.joinName(&database.NodeJoin{Name: "chosen"}, r); name != "chosen" {
		t.Errorf("chosen name = %q", name)
	}
}

func TestCreateJoinBaseURL(t *testing.T) {
	h, app := testJoinHandler(t)
	app.Post("/api/joins", h.CreateNodeJoin)
	app.Get("/api/joins/defaults", h.JoinDefaults)
	create := func(body string) (int, string) {
		req := httptest.NewRequest("POST", "/api/joins", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(out)
	}

	t.Setenv("DOCKTRINE_URL", "")
	if status, body := create(`{}`); status != 400 || !strings.Contains(body, "DOCKTRINE_URL") {
		t.Errorf("no address anywhere = %d %s", status, body)
	}
	if status, _ := create(`{"base_url":"http://x; rm -rf /"}`); status != 400 {
		t.Errorf("a URL that isn't plain must be refused, got %d", status)
	}

	t.Setenv("DOCKTRINE_URL", "https://docktrine.example.com/")
	status, body := create(`{}`)
	if status != 201 || !strings.Contains(body, "curl -fsSL https://docktrine.example.com/join/dkj_") {
		t.Errorf("DOCKTRINE_URL fallback = %d %s", status, body)
	}
	// What the person typed in the dialog wins
	status, body = create(`{"base_url":"http://10.0.0.2:3000"}`)
	if status != 201 || !strings.Contains(body, "curl -fsSL http://10.0.0.2:3000/join/") {
		t.Errorf("explicit base_url = %d %s", status, body)
	}

	status, body = get(t, app, "/api/joins/defaults")
	if status != 200 || !strings.Contains(body, `"public_url":"https://docktrine.example.com"`) {
		t.Errorf("defaults = %d %s", status, body)
	}
}
