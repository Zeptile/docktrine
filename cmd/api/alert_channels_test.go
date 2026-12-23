package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/cmd/api/handlers"
	"github.com/Zeptile/docktrine/internal/alerts"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/lb/gateway"
	"github.com/Zeptile/docktrine/internal/wgnet/hub"
)

func TestAlertChannels(t *testing.T) {
	s := newServer(t)
	var key string
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("Docktrine-Signature") != alerts.Sign(key, r.Header.Get("Docktrine-Timestamp"), body) {
			w.WriteHeader(401)
		}
	}))
	defer hook.Close()
	// Every answer and audit entry is searched for the secrets
	call := func(method, path, body string, want int, out any) string {
		t.Helper()
		code, text := s.do("admin", method, "/api/alerts/channels"+path, body)
		if code != want {
			t.Fatalf("%s %s: %d %s, want %d", method, path, code, text, want)
		}
		if strings.Contains(text, "hidden-path") {
			t.Errorf("%s %s shows the url: %s", method, path, text)
		}
		if out != nil {
			if err := json.Unmarshal([]byte(text), out); err != nil {
				t.Fatal(err)
			}
		}
		return text
	}

	var added handlers.AlertChannelSaved
	call("POST", "", `{"name": "ops", "type": "webhook", "secrets": {"url": "`+hook.URL+`/hidden-path"}, "kinds": ["replica-down"], "min_severity": "warning"}`, 201, &added)
	key = added.NewSecrets["signing_key"]
	if len(key) != 64 || !added.Enabled || added.Settings["format"] != "json" || added.Settings["host"] != hook.URL || strings.Join(added.SecretsSet, " ") != "signing_key url" {
		t.Fatalf("added %+v", added)
	}
	for body, want := range map[string]string{
		`{"name": "ops", "type": "webhook", "secrets": {"url": "https://a.example.com"}}`:                     "already a channel",
		`{"name": "", "type": "webhook", "secrets": {"url": "https://a.example.com"}}`:                        "name:",
		`{"name": "x", "secrets": {"url": "https://a.example.com"}}`:                                          "type is required",
		`{"name": "x", "type": "webhook", "secrets": {"url": "https://a.example.com"}, "kinds": ["typo"]}`:    "unknown kind",
		`{"name": "x", "type": "webhook", "secrets": {"url": "https://a.example.com"}, "min_severity": "no"}`: "min_severity",
		`{"name": "x", "type": "webhook", "url": "https://a.example.com"}`:                                    "unknown field",
	} {
		if code, text := s.do("admin", "POST", "/api/alerts/channels", body); code != 400 && code != 409 || !strings.Contains(text, want) {
			t.Errorf("%s: %d %s", body, code, text)
		}
	}

	var d handlers.AlertDeliveryView
	call("POST", "/1/test", "", 200, &d)
	if d.Status != database.DeliverySent || d.Title != "Test message" {
		t.Errorf("test %+v", d)
	}
	// The filter only
	var saved handlers.AlertChannelSaved
	call("PATCH", "/1", `{"kinds": []}`, 200, &saved)
	if len(saved.Kinds) != 0 || saved.MinSeverity != "warning" || saved.NewSecrets != nil {
		t.Errorf("after a change %+v", saved)
	}
	call("PATCH", "/1", `{"settings": {"format": "slack"}}`, 400, nil)
	// A new key, which the listener doesn't have yet
	call("PATCH", "/1", `{"secrets": {"signing_key": ""}}`, 200, &saved)
	if saved.NewSecrets["signing_key"] == key || len(saved.NewSecrets["signing_key"]) != 64 {
		t.Errorf("new key %v", saved.NewSecrets)
	}
	call("POST", "/1/test", "", 200, &d)
	if d.Status != database.DeliveryFailed || !strings.Contains(d.LastError, "401") {
		t.Errorf("with a key the listener doesn't know: %+v", d)
	}
	var list handlers.AlertChannelList
	text := call("GET", "", "", 200, &list)
	if len(list.Channels) != 1 || list.Channels[0].LastDelivery.Status != "failed" || list.Channels[0].Failing || strings.Contains(text, saved.NewSecrets["signing_key"]) {
		t.Errorf("list %s", text)
	}
	var deliveries []handlers.AlertDeliveryView
	if call("GET", "/1/deliveries", "", 200, &deliveries); len(deliveries) != 2 {
		t.Errorf("deliveries %+v", deliveries)
	}

	events, err := s.db.ListAudit(database.AuditFilter{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	log, _ := json.Marshal(events)
	for _, secret := range []string{"hidden-path", key, saved.NewSecrets["signing_key"]} {
		if strings.Contains(string(log), secret) {
			t.Errorf("the audit log has %q", secret)
		}
	}
	for _, action := range []string{"alert.channel_add", "alert.channel_update", "alert.channel_test"} {
		if !strings.Contains(string(log), `"`+action+`"`) || !strings.Contains(string(log), `"channel:ops"`) {
			t.Errorf("the audit log lacks %s of channel:ops", action)
		}
	}
	call("DELETE", "/1", "", 204, nil)
	call("GET", "/1/deliveries", "", 404, nil)
	call("POST", "/1/test", "", 404, nil)
}

func TestEveryAlertKindCanBeChosen(t *testing.T) {
	s := newServer(t)
	var list handlers.AlertChannelList
	_, text := s.do("admin", "GET", "/api/alerts/channels", "")
	if err := json.Unmarshal([]byte(text), &list); err != nil {
		t.Fatal(err)
	}
	has := map[string]bool{}
	for _, k := range list.Kinds {
		if has[k.Kind] || k.Description == "" {
			t.Errorf("%+v", k)
		}
		has[k.Kind] = true
	}
	kinds := append([]string{deploy.AlertImageCVE, hub.AlertDevice, database.AlertHeartbeat, database.AlertChannelFailing}, deploy.AlertKinds...)
	kinds = append(append(append(kinds, gateway.AlertKinds...), hub.AlertKinds...), database.SourceAlertKinds...)
	for _, k := range kinds {
		if !has[k] {
			t.Errorf("a channel can't choose %s", k)
		}
	}
	if len(has) != len(kinds) {
		t.Errorf("%d kinds listed, %d exist", len(has), len(kinds))
	}
}

func TestEmailChannel(t *testing.T) {
	s := newServer(t)
	call := func(method, path, body string, want int, has string) string {
		t.Helper()
		code, text := s.do("admin", method, "/api/alerts/channels"+path, body)
		if code != want || !strings.Contains(text, has) || strings.Contains(text, "hidden-password") {
			t.Fatalf("%s %s: %d %s, want %d with %q", method, path, code, text, want, has)
		}
		return text
	}
	call("POST", "", `{"name": "team", "type": "email", "settings": {"host": "127.0.0.1", "port": "1", "from": "d@example.com", "to": "a@example.com", "username": "d"}, "secrets": {"password": "hidden-password"}}`, 201, `"security":"starttls"`)
	// One setting, the rest staying
	call("PATCH", "/1", `{"settings": {"to": "b@example.com"}}`, 200, `"username":"d"`)
	call("PATCH", "/1", `{"settings": {"host": "evil.example.com"}}`, 400, "password again")
	call("GET", "", "", 200, `"host":"127.0.0.1"`)
	call("POST", "/1/test", "", 200, "refused the connection")
	if text := call("PATCH", "/1", `{"settings": {"username": ""}}`, 200, `"secrets_set":[]`); strings.Contains(text, "username") {
		t.Errorf("after removing the username: %s", text)
	}
}

func TestHeartbeat(t *testing.T) {
	s := newServer(t)
	status := 200
	monitor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
	defer monitor.Close()
	call := func(method, path, body string, want int, has string) {
		t.Helper()
		code, text := s.do("admin", method, "/api/alerts/heartbeat"+path, body)
		if code != want || !strings.Contains(text, has) || strings.Contains(text, "hidden-path") {
			t.Errorf("%s %s: %d %s, want %d with %q", method, path, code, text, want, has)
		}
	}
	call("GET", "", "", 200, `{"on":false,"failing":false}`)
	call("POST", "/ping", "", 404, "is off")
	call("PUT", "", `{"every_minutes": 5}`, 400, "is off")
	call("PUT", "", `{"url": "`+monitor.URL+`/hidden-path", "every_minutes": 0}`, 400, "every_minutes")
	call("PUT", "", `{"url": "`+monitor.URL+`/hidden-path"}`, 200, `"every_minutes":5,`)
	call("GET", "", "", 200, `"last_success"`)
	status = 500
	call("PUT", "", `{"every_minutes": 10}`, 200, "answered 500")
	call("DELETE", "", "", 204, "")
	call("GET", "", "", 200, `"on":false`)

	events, err := s.db.ListAudit(database.AuditFilter{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	log, _ := json.Marshal(events)
	if strings.Contains(string(log), "hidden-path") || !strings.Contains(string(log), `"alert.heartbeat_set"`) || !strings.Contains(string(log), `"alert.heartbeat_off"`) {
		t.Errorf("audit %s", log)
	}
}
