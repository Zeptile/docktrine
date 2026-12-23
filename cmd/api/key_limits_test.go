package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/distribution"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/registry"
)

const (
	office    = "203.0.113.9"
	elsewhere = "198.51.100.4"
)

// from sends a request through a proxy that saw it come from an address.
func (s *server) from(address, method, path, body string, headers ...string) (int, string) {
	s.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", address)
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := s.app.Test(req, -1)
	if err != nil {
		s.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(data)
}

func (s *server) mountRegistry() {
	s.t.Helper()
	signer, err := registry.LoadSigner(database.DataPath())
	if err != nil {
		s.t.Fatal(err)
	}
	store, err := registry.Open(s.db, filepath.Join(s.t.TempDir(), "registry"), signer)
	if err != nil {
		s.t.Fatal(err)
	}
	distribution.New(s.db, store, "https://docktrine.example.com").Mount(s.app)
}

// The ways a key gets in: every one must refuse it alike.
func (s *server) doors(key, token string) map[string]func(address string) (int, string) {
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte("someone:"+key))
	return map[string]func(string) (int, string){
		"API": func(a string) (int, string) { return s.from(a, "GET", "/api/me", "", "X-API-Key", key) },
		"WebSocket": func(a string) (int, string) {
			return s.from(a, "GET", "/api/me", "", "Sec-WebSocket-Protocol", "docktrine, docktrine-key."+key)
		},
		"MCP": func(a string) (int, string) {
			return s.from(a, "POST", "/mcp", `{"jsonrpc": "2.0", "id": 1, "method": "ping"}`, "Authorization", "Bearer "+key)
		},
		"registry login": func(a string) (int, string) { return s.from(a, "GET", "/v2/token", "", "Authorization", basic) },
		"registry basic": func(a string) (int, string) { return s.from(a, "GET", "/v2/", "", "Authorization", basic) },
		// Issued to the key before
		"registry token": func(a string) (int, string) { return s.from(a, "GET", "/v2/", "", "Authorization", "Bearer "+token) },
	}
}

func TestKeyLimitsHoldEverywhere(t *testing.T) {
	s := newServer(t)
	s.mountRegistry()
	made := func(body string) (key string, id int64) {
		t.Helper()
		code, text := s.do("viewer", "POST", "/api/keys", body)
		var k struct {
			Key string
			ID  int64
		}
		if err := json.Unmarshal([]byte(text), &k); err != nil || code != 201 {
			t.Fatalf("%d %s", code, text)
		}
		return k.Key, k.ID
	}
	key, id := made(`{"name": "ci", "allowed_addresses": ["203.0.113.0/24", "2001:db8::/32"]}`)
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte("someone:"+key))
	_, text := s.from(office, "GET", "/v2/token", "", "Authorization", basic)
	var issued struct{ Token string }
	if err := json.Unmarshal([]byte(text), &issued); err != nil || issued.Token == "" {
		t.Fatalf("no token: %s", text)
	}
	doors := s.doors(key, issued.Token)
	check := func(when, address string, want int, says string) {
		t.Helper()
		for name, open := range doors {
			// Docker is asked to log in again, and that says why
			says := says
			if name == "registry basic" || name == "registry token" {
				says = ""
			}
			if code, text := open(address); code != want || !strings.Contains(text, says) {
				t.Errorf("%s, %s from %s: %d %s, want %d with %q", when, name, address, code, text, want, says)
			}
		}
	}
	audited := func(action string) {
		t.Helper()
		var n, vias int
		if err := s.db.QueryRow(`SELECT COUNT(*), COUNT(DISTINCT via) FROM audit_events
			WHERE action = ? AND actor = 'viewer' AND key_name = 'ci' AND outcome = 'denied'`, action).Scan(&n, &vias); err != nil {
			t.Fatal(err)
		}
		if n != len(doors) || vias != 3 {
			t.Errorf("%s: %d audit events by %d ways in, want %d by 3", action, n, vias, len(doors))
		}
	}

	check("allowed", office, 200, "")
	check("allowed", "2001:db8::5", 200, "")
	check("elsewhere", elsewhere, 401, "can't be used from "+elsewhere)
	audited("auth.key_address")
	// A tool call checks the key twice, from the same address both times
	if code, text := s.from(office, "POST", "/mcp", `{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "whoami", "arguments": {}}}`,
		"X-API-Key", key); code != 200 || !strings.Contains(text, "viewer") || strings.Contains(text, `"isError":true`) {
		t.Errorf("whoami from the office: %d %s", code, text)
	}

	if _, err := s.db.Exec(`UPDATE api_keys SET expires_at = ? WHERE id = ?`, time.Now().UTC().Add(-time.Second), id); err != nil {
		t.Fatal(err)
	}
	check("expired", office, 401, "expired on")
	audited("auth.key_expired")
	// The owner renews it with another key
	if code, text := s.do("viewer", "PATCH", fmt.Sprintf("/api/keys/%d", id), `{"expires_in_days": 1}`); code != 200 || !strings.Contains(text, `"expired":false`) {
		t.Fatalf("%d %s", code, text)
	}
	check("renewed", office, 200, "")
	if code, text := s.do("viewer", "DELETE", fmt.Sprintf("/api/keys/%d", id), ""); code != 200 {
		t.Fatalf("%d %s", code, text)
	}
	check("revoked", office, 401, "")
}

func TestKeyLimits(t *testing.T) {
	s := newServer(t)
	type key struct {
		ID               int64
		Name             string
		ExpiresAt        *time.Time `json:"expires_at"`
		AllowedAddresses []string   `json:"allowed_addresses"`
	}
	call := func(who, method, path, body string, want int) key {
		t.Helper()
		code, text := s.do(who, method, "/api/keys"+path, body)
		var k key
		if code != want || json.Unmarshal([]byte(text), &k) != nil {
			t.Fatalf("%s %s %s %s: %d %s, want %d", who, method, path, body, code, text, want)
		}
		return k
	}
	lasts := func(k key, days int) {
		t.Helper()
		if days == 0 {
			if k.ExpiresAt != nil {
				t.Errorf("%s expires at %s", k.Name, k.ExpiresAt)
			}
			return
		}
		if k.ExpiresAt == nil || time.Until(*k.ExpiresAt).Round(time.Hour) != time.Duration(days)*24*time.Hour {
			t.Errorf("%s expires at %v, want in %d days", k.Name, k.ExpiresAt, days)
		}
	}

	a := call("viewer", "POST", "", `{"name": "a"}`, 201)
	lasts(a, 90)
	lasts(call("viewer", "POST", "", `{"name": "b", "expires_in_days": 0}`, 201), 0)
	lasts(call("viewer", "POST", "", `{"name": "c", "expires_in_days": 7}`, 201), 7)
	for _, body := range []string{
		`{"name": "x", "expires_in_days": -1}`, `{"name": "x", "expires_in_days": 4000}`,
		`{"name": "x", "allowed_addresses": ["office"]}`, `{"name": "x", "allowed_addresses": ["203.0.113.0/33"]}`,
	} {
		call("viewer", "POST", "", body, 400)
	}

	// The default is for whoever manages keys, and only for new ones
	call("viewer", "PATCH", "/settings", `{"expiry_days": 0}`, 403)
	call("admin", "PATCH", "/settings", `{"expiry_days": -5}`, 400)
	call("admin", "PATCH", "/settings", `{}`, 400)
	call("admin", "PATCH", "/settings", `{"expiry_days": 0}`, 200)
	lasts(call("viewer", "POST", "", `{"name": "d"}`, 201), 0)
	call("admin", "PATCH", "/settings", `{"expiry_days": 30}`, 200)
	if _, text := s.do("viewer", "GET", "/api/keys/settings", ""); text != `{"expiry_days":30}` {
		t.Error(text)
	}
	lasts(call("viewer", "POST", "", `{"name": "e"}`, 201), 30)

	// Each change leaves the rest alone
	path := fmt.Sprintf("/%d", a.ID)
	k := call("viewer", "PATCH", path, `{"allowed_addresses": [" 203.0.113.9/24", "::ffff:192.0.2.1", "192.0.2.1"]}`, 200)
	lasts(k, 90)
	if fmt.Sprint(k.AllowedAddresses) != "[203.0.113.0/24 192.0.2.1]" {
		t.Error(k.AllowedAddresses)
	}
	k = call("viewer", "PATCH", path, `{"name": "a2"}`, 200)
	lasts(k, 90)
	if k.Name != "a2" || len(k.AllowedAddresses) != 2 {
		t.Errorf("%+v", k)
	}
	lasts(call("viewer", "PATCH", path, `{"expires_in_days": 0}`, 200), 0)
	call("viewer", "PATCH", path, `{}`, 400)
	call("deployer", "PATCH", path, `{"expires_in_days": 5}`, 404)
	call("admin", "PATCH", path, `{"expires_in_days": 5}`, 200)

	// The key in use can't shut itself out
	keys, err := s.db.ListAPIKeys(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if k.Name == "viewer" {
			path = fmt.Sprintf("/%d", k.ID)
		}
	}
	call("viewer", "PATCH", path, `{"allowed_addresses": ["203.0.113.0/24"]}`, 409)
	call("viewer", "PATCH", path, `{"allowed_addresses": ["0.0.0.0/32"]}`, 200)

	// An assistant sees them, and can't change them
	if text, failed := s.tool("viewer", "list_keys", `{}`); failed || !strings.Contains(text, `"expires_at"`) || strings.Contains(text, "admin") {
		t.Errorf("list_keys: %s", text)
	}
	var events int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action = 'key.update' AND detail LIKE '%any → 203.0.113.0/24, 192.0.2.1%'`).Scan(&events); err != nil || events != 1 {
		t.Errorf("%d audit events of the change, %v", events, err)
	}
}
