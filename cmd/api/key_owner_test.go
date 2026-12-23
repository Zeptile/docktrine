package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
)

func TestKeysGetOwners(t *testing.T) {
	s := newServer(t)
	add := func(name string) string {
		t.Helper()
		k, err := s.db.CreateAPIKey(name, nil)
		if err != nil {
			t.Fatal(err)
		}
		s.keys[name] = k.Key
		return fmt.Sprintf("/api/keys/%d", k.ID)
	}
	call := func(who, method, path, body string, want int) string {
		t.Helper()
		code, text := s.do(who, method, path, body)
		if code != want {
			t.Fatalf("%s %s %s %s: %d %s, want %d", who, method, path, body, code, text, want)
		}
		return text
	}
	warned := func(who string) []string {
		t.Helper()
		if err := s.handler.Watch(time.Now()); err != nil {
			t.Fatal(err)
		}
		var list []database.Alert
		if err := json.Unmarshal([]byte(call(who, "GET", "/api/alerts", "", 200)), &list); err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, a := range list {
			if a.Kind == database.AlertKeyNoOwner {
				out = append(out, a.Subject)
			}
		}
		return out
	}

	ci, root := add("ci"), add("root")
	var first string
	if err := s.db.QueryRow(`SELECT '/api/keys/' || id FROM api_keys WHERE name = 'Default API key'`).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if got := warned("admin"); len(got) != 3 {
		t.Errorf("warned about %q", got)
	}
	if got := warned("deployer"); len(got) != 0 {
		t.Errorf("the deployer is told of %q", got)
	}
	// It works as before, without an owner
	call("ci", "GET", "/api/users", "", 200)

	// Only whoever manages keys, only to someone, and only once
	call("viewer", "PATCH", ci, `{"owner": "viewer"}`, 404)
	call("admin", "PATCH", ci, `{"owner": "nobody"}`, 400)
	call("admin", "PATCH", ci, `{"owner": ""}`, 400)
	if _, err := s.db.CreateRole("keeper", "", []access.Permission{access.KeysManage}); err != nil {
		t.Fatal(err)
	}
	keeper, _, err := s.db.CreateUser("keeper", "", []database.NewGrant{{Role: "keeper", Scope: "*"}}, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	unattended := true
	k, err := s.db.CreateLimitedAPIKey("keeper", &keeper.ID, database.KeyLimits{Unattended: &unattended})
	if err != nil {
		t.Fatal(err)
	}
	s.keys["keeper"] = k.Key
	// Or managing keys would be a way to become an admin
	call("keeper", "PATCH", fmt.Sprintf("/api/keys/%d", k.ID), `{"owner": "admin"}`, 409)
	call("keeper", "GET", "/api/users", "", 403)

	call("keeper", "PATCH", ci, `{"owner": "viewer"}`, 200)
	call("admin", "PATCH", ci, `{"owner": "deployer"}`, 409)
	// The same key, with its owner's access
	call("ci", "GET", "/api/apps", "", 200)
	call("ci", "GET", "/api/users", "", 403)
	if me := call("ci", "GET", "/api/me", "", 200); !strings.Contains(me, `"username":"viewer"`) {
		t.Error(me)
	}
	if got := fmt.Sprint(warned("keeper")); got != "[Default API key root]" && got != "[root Default API key]" {
		t.Errorf("warned about %s", got)
	}

	// The key in use only goes to an admin
	call("root", "PATCH", root, `{"owner": "deployer"}`, 409)
	call("root", "GET", "/api/users", "", 200)
	call("root", "PATCH", root, `{"owner": "admin"}`, 200)
	call("root", "GET", "/api/users", "", 200)
	call("admin", "DELETE", first, "", 200)
	if got := warned("admin"); len(got) != 0 {
		t.Errorf("still warned about %q", got)
	}

	var events int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE action = 'key.update' AND outcome = 'ok' AND detail LIKE '%none → viewer%'`).Scan(&events); err != nil || events != 1 {
		t.Errorf("%d audit events, %v", events, err)
	}
	// Assigning isn't a new key
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM alerts WHERE kind = 'new-key' AND message LIKE '%renewed%'`).Scan(&events); err != nil || events != 0 {
		t.Errorf("%d new-key events, %v", events, err)
	}
}

func TestCreateKeyOnServer(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	run := func(want int, args ...string) (string, string) {
		t.Helper()
		var out, errOut bytes.Buffer
		if code := createKey(db, args, &out, &errOut); code != want {
			t.Errorf("create-key %q: exit %d, want %d: %s", args, code, want, errOut.String())
		}
		return out.String(), errOut.String()
	}
	if out, _ := run(0, "early"); !strings.HasPrefix(out, "dkt_") {
		t.Errorf("printed %q", out)
	}
	if _, _, err := db.CreateUser("alex", "", []database.NewGrant{{Role: access.RoleAdmin, Scope: "*"}}, nil, "test"); err != nil {
		t.Fatal(err)
	}
	if out, text := run(2, "late"); out != "" || !strings.Contains(text, "--owner") || !strings.Contains(text, "Users: alex") {
		t.Errorf("printed %q, %q", out, text)
	}
	run(2)
	run(2, "a", "b")
	run(2, "late", "--owner")
	run(1, "late", "--owner", "nobody")
	run(0, "late", "--owner", "alex")
	run(0, "--owner=alex", "later")
	keys, err := db.ListAPIKeys(nil)
	if err != nil || len(keys) != 4 || keys[2].Owner != "alex" || keys[3].Owner != "alex" {
		t.Errorf("%+v %v", keys, err)
	}
	var message string
	if err := db.QueryRow(`SELECT message FROM alerts WHERE kind = 'new-key' AND subject = 'late'`).Scan(&message); err != nil ||
		message != "alex, an admin, was given an API key, made on the server's command line, which can do everything" {
		t.Errorf("%q %v", message, err)
	}
}
