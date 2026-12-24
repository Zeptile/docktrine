package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
)

// Who reaches a managed database: by its name, or by the node it's on.
func TestDatabaseScopes(t *testing.T) {
	s := newServer(t)
	s.stubChecked()
	for who, want := range map[string]int{"database": 204, "node": 204, "otherdb": 403, "env": 403, "scoped": 403, "routes": 403} {
		for _, call := range []string{"GET /api/databases/shop-db", "POST /api/databases/shop-db/stop", "DELETE /api/databases/shop-db"} {
			method, path, _ := strings.Cut(call, " ")
			if code, text := s.do(who, method, path, ""); code != want {
				t.Errorf("%s as %s: %d %s, want %d", call, who, code, text, want)
			}
		}
		code, text := s.do(who, "GET", "/api/databases", "")
		if sees := strings.Contains(text, `"shop-db"`); code != 200 || sees != (want == 204) {
			t.Errorf("list as %s: %d %s", who, code, text)
		}
	}
	// Not the containers on its node
	if code, _ := s.do("database", "GET", "/api/containers/docktrine-db.shop-db.1", ""); code != 403 {
		t.Errorf("its container with only db:shop-db: %d, want 403", code)
	}
}

func TestCreateDatabaseChecks(t *testing.T) {
	s := newServer(t)
	for _, c := range []struct {
		who, path, body string
		code            int
		says            string
	}{
		// The permission counts on the name and node asked for
		{"database", "", `{"name": "new-db", "node": "eu-1"}`, 403, "databases.manage"},
		{"otherdb", "/preflight", `{"name": "shop-db"}`, 403, "database shop-db on node eu-1"},
		{"node", "", `{"name": "new-db", "node": "eu-2"}`, 403, "databases.manage"},
		{"admin", "", `{"name": "new-db", "node": "eu-2"}`, 404, "not found"},
		{"admin", "", `{"name": "New DB"}`, 400, "lowercase"},
		{"admin", "", `{"name": "new-ro"}`, 400, "-ro"},
		{"admin", "", `{"name": "new-db", "memory_mb": 100}`, 400, "512"},
		{"admin", "", `{"name": "new-db", "cpus": -1}`, 400, "CPUs"},
		{"admin", "", `{"name": "new-db", "version": "9"}`, 409, "PostgreSQL 9 isn't offered"},
		{"admin", "", `{"name": "shop-db"}`, 409, "already"},
		{"admin", "/preflight", `{"name": "shop-db"}`, 200, `"failed"`},
	} {
		if code, text := s.do(c.who, "POST", "/api/databases"+c.path, c.body); code != c.code || !strings.Contains(text, c.says) {
			t.Errorf("%s as %s: %d %s, want %d with %q", c.body, c.who, code, text, c.code, c.says)
		}
	}
	list, err := s.db.ListManagedDatabases()
	if err != nil || len(list) != 1 {
		t.Errorf("databases: %+v, %v", list, err)
	}
	events, err := s.db.ListAudit(database.AuditFilter{Limit: 2})
	if err != nil || events[1].Action != "database.create" || events[1].Target != "database:shop-db" || events[1].Outcome != database.AuditFailed {
		t.Errorf("audit: %+v, %v", events, err)
	}
}

func TestDestroyDatabaseAsks(t *testing.T) {
	s := newServer(t)
	u, _, err := s.db.CreateUser("careful", "", []database.NewGrant{{Role: access.RoleAdmin, Scope: "*"}}, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	attended := false
	k, err := s.db.CreateLimitedAPIKey("careful", &u.ID, database.KeyLimits{Unattended: &attended})
	if err != nil {
		t.Fatal(err)
	}
	s.keys["careful"] = k.Key
	code, text := s.do("careful", "DELETE", "/api/databases/shop-db?delete_data=true", "")
	if code != 403 || !strings.Contains(text, `"approval"`) || !strings.Contains(text, "all its data, for good") {
		t.Errorf("without approval: %d %s", code, text)
	}
	// What it would do, first
	var plan struct{ Removes, Keeps []string }
	for query, want := range map[string][2]int{"": {2, 3}, "&delete_data=true": {5, 0}} {
		code, text = s.do("careful", "DELETE", "/api/databases/shop-db?dry_run=true"+query, "")
		if err := json.Unmarshal([]byte(text), &plan); err != nil || code != 200 || len(plan.Removes) != want[0] || len(plan.Keeps) != want[1] {
			t.Errorf("dry run %s: %d %s", query, code, text)
		}
	}
	if d, err := s.db.GetManagedDatabase("shop-db"); err != nil || d.State != database.ManagedCreating {
		t.Errorf("%+v, %v", d, err)
	}
	// Its create isn't finished
	if code, text = s.do("admin", "DELETE", "/api/databases/shop-db", ""); code != 409 {
		t.Errorf("while it's created: %d %s", code, text)
	}
}

func TestDatabaseContainersAreLeftToIt(t *testing.T) {
	s := newServer(t)
	for _, action := range []string{"start", "stop", "restart"} {
		code, text := s.do("admin", "POST", "/api/containers/"+action+"/docktrine-db.shop-db.1?pull_latest=true", "")
		if code != 409 || !strings.Contains(text, "managed database shop-db") {
			t.Errorf("%s: %d %s", action, code, text)
		}
	}
}

func TestDatabaseConsoleAsks(t *testing.T) {
	s := newServer(t)
	// 426: past every check, and not a WebSocket
	if code, text := s.do("database", "GET", "/api/databases/shop-db/console", ""); code != 426 {
		t.Errorf("unattended: %d %s", code, text)
	}
	u, _, err := s.db.CreateUser("careful", "", []database.NewGrant{{Role: access.RoleDeployer, Scope: "db:shop-db"}}, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	attended := false
	k, err := s.db.CreateLimitedAPIKey("careful", &u.ID, database.KeyLimits{Unattended: &attended})
	if err != nil {
		t.Fatal(err)
	}
	s.keys["careful"] = k.Key
	code, text := s.do("careful", "GET", "/api/databases/shop-db/console", "")
	if code != 403 || !strings.Contains(text, `"approval"`) || !strings.Contains(text, "every app's data") {
		t.Errorf("without approval: %d %s", code, text)
	}
	// The CLI's WebSocket client reads no more than this of a refusal
	if len(text) > 1024 {
		t.Errorf("the refusal has %d bytes: %s", len(text), text)
	}
	events, err := s.db.ListAudit(database.AuditFilter{Limit: 1})
	if err != nil || events[0].Action != "auth.approval_asked" || events[0].Detail["for"] != "database.console_open" {
		t.Errorf("audit: %+v, %v", events, err)
	}
}

func TestDatabaseLogsRefuse(t *testing.T) {
	s := newServer(t)
	if code, text := s.do("viewer", "GET", "/api/databases/shop-db/logs?since=yesterday", ""); code != 400 || !strings.Contains(text, "since") {
		t.Errorf("a wrong time: %d %s", code, text)
	}
	if code, text := s.do("viewer", "GET", "/api/databases/nope/logs", ""); code != 404 {
		t.Errorf("a missing database: %d %s", code, text)
	}
}

// Destroying takes the name again, a dry run doesn't.
func TestDestroyDatabaseTool(t *testing.T) {
	s := newServer(t)
	if text, failed := s.tool("admin", "destroy_database", `{"name": "shop-db", "delete_data": true, "confirm": "shop"}`); !failed || !strings.Contains(text, "confirm must be") {
		t.Errorf("a wrong confirm: %s", text)
	}
	if text, failed := s.tool("admin", "destroy_database", `{"name": "shop-db", "delete_data": true, "dry_run": true}`); failed || !strings.Contains(text, "volume docktrine-db.shop-db.1") {
		t.Errorf("a dry run: %s", text)
	}
}
