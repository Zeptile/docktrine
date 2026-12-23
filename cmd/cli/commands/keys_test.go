package commands

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// What the keys commands send.
func TestKeyLimits(t *testing.T) {
	setHome(t.TempDir(), t.Setenv)
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			body, _ := io.ReadAll(r.Body)
			sent = append(sent, r.Method+" "+r.URL.Path+" "+string(body))
		}
		switch {
		case r.URL.Path == "/api/keys/settings":
			w.Write([]byte(`{"expiry_days": 45}`))
		case r.Method == "GET":
			json.NewEncoder(w).Encode([]map[string]any{{"id": 7, "name": "ci"}})
		default:
			w.Write([]byte(`{"id": 7, "name": "ci", "key": "dkt_x"}`))
		}
	}))
	defer srv.Close()
	t.Setenv("DOCKTRINE_API_URL", srv.URL)
	t.Setenv("DOCKTRINE_API_KEY", "k")

	mustRun(t, "", "keys", "create", "plain")
	mustRun(t, "", "keys", "create", "ci", "--expires", "30d", "--allow", "203.0.113.0/24")
	mustRun(t, "", "keys", "renew", "ci")
	mustRun(t, "", "keys", "renew", "ci", "--expires", "never")
	mustRun(t, "", "keys", "allow", "ci", "203.0.113.7", "2001:db8::1")
	mustRun(t, "", "keys", "allow", "ci", "any")
	mustRun(t, "", "keys", "expiry", "never")
	mustRun(t, "", "keys", "create", "ci", "--unattended")
	mustRun(t, "", "keys", "unattended", "ci")
	mustRun(t, "", "keys", "unattended", "ci", "--off")
	want := []string{
		`POST /api/keys {"name":"plain"}`,
		`POST /api/keys {"allowed_addresses":["203.0.113.0/24"],"expires_in_days":30,"name":"ci"}`,
		`PATCH /api/keys/7 {"expires_in_days":45}`,
		`PATCH /api/keys/7 {"expires_in_days":0}`,
		`PATCH /api/keys/7 {"allowed_addresses":["203.0.113.7","2001:db8::1"]}`,
		`PATCH /api/keys/7 {"allowed_addresses":[]}`,
		`PATCH /api/keys/settings {"expiry_days":0}`,
		`POST /api/keys {"name":"ci","unattended":true}`,
		`PATCH /api/keys/7 {"unattended":true}`,
		`PATCH /api/keys/7 {"unattended":false}`,
	}
	if !slices.Equal(sent, want) {
		t.Errorf("sent:\n%q\nwant:\n%q", sent, want)
	}
}

func TestAssignKey(t *testing.T) {
	setHome(t.TempDir(), t.Setenv)
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			w.Write([]byte(`[{"id": 7, "name": "ci"}, {"id": 8, "name": "laptop", "owner": "sam"}]`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		sent = append(sent, r.Method+" "+r.URL.Path+" "+string(body))
		w.Write([]byte(`{"id": 7, "name": "ci", "owner": "alex"}`))
	}))
	defer srv.Close()
	t.Setenv("DOCKTRINE_API_URL", srv.URL)
	t.Setenv("DOCKTRINE_API_KEY", "k")

	mustRun(t, "", "keys", "assign", "ci", "alex", "--yes")
	if _, err := run(t, "", "keys", "assign", "laptop", "alex", "--yes"); err == nil {
		t.Error("assigned a key that has an owner")
	}
	if want := []string{`PATCH /api/keys/7 {"owner":"alex"}`}; !slices.Equal(sent, want) {
		t.Errorf("sent %q, want %q", sent, want)
	}
}
