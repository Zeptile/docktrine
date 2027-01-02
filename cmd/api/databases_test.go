package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/handlers"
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

// What the UI's list shows, with the phases of what is being done.
func TestDatabaseDetailsInTheList(t *testing.T) {
	s := newServer(t)
	var list []struct {
		Name       string
		Status     []struct{ Number int }
		Links      []struct{ App string }
		Operations []struct {
			Kind   string
			Phases []string
		}
	}
	code, text := s.do("database", "GET", "/api/databases?details=true", "")
	if err := json.Unmarshal([]byte(text), &list); err != nil || code != 200 || len(list) != 1 {
		t.Fatalf("%d %s", code, text)
	}
	d := list[0]
	if d.Name != "shop-db" || len(d.Status) != 1 || d.Links == nil || len(d.Operations) != 1 {
		t.Errorf("%s", text)
	} else if op := d.Operations[0]; op.Kind != "create" || len(op.Phases) == 0 || op.Phases[0] != "image" {
		t.Errorf("its create: %+v", op)
	}
	if code, text := s.do("otherdb", "GET", "/api/databases?details=true", ""); code != 200 || text != "[]" {
		t.Errorf("as someone who can't see it: %d %s", code, text)
	}
}

// Linking also takes the app's permissions, unless the app asked.
func TestLinkDatabaseTakesBothSides(t *testing.T) {
	s := newServer(t)
	d, err := s.db.GetManagedDatabase("shop-db")
	if err != nil {
		t.Fatal(err)
	}
	const links = "/api/databases/shop-db/links"
	body := `{"app": "shop", "environment": "production"}`
	for who, wants := range map[string]string{"database": "apps.deploy", "env": "databases.manage", "viewer": "databases.manage"} {
		if code, text := s.do(who, "POST", links, body); code != 403 || !strings.Contains(text, wants) {
			t.Errorf("linking as %s: %d %s", who, code, text)
		}
	}
	if code, text := s.do("database", "POST", links+"/shop/production/rotate", ""); code != 403 || !strings.Contains(text, "apps.deploy") {
		t.Errorf("rotating: %d %s", code, text)
	}
	if code, text := s.do("admin", "DELETE", links+"/shop/production", ""); code != 404 {
		t.Errorf("unlinking what isn't: %d %s", code, text)
	}
	for body, says := range map[string]string{
		`{"app": "shop", "environment": "production", "dbname": "pg_x"}`: "taken by PostgreSQL",
		`{"app": "shop", "environment": "production", "secret": "A-B"}`:  "name of a secret",
		`{"app": "shop"}`: "app/environment",
	} {
		if code, text := s.do("admin", "POST", links, body); code != 400 || !strings.Contains(text, says) {
			t.Errorf("%s: %d %s", body, code, text)
		}
	}

	// A deploy asked: whoever manages the database decides, to refuse too
	if _, err := s.db.RequestManagedLink(&database.ManagedLink{DatabaseID: d.ID, App: "shop", Environment: "production", SecretKey: "DATABASE_URL", By: "dev"}); err != nil {
		t.Fatal(err)
	}
	if code, text := s.do("viewer", "GET", links, ""); code != 200 || !strings.Contains(text, `"pending"`) {
		t.Errorf("the list: %d %s", code, text)
	}
	// Among all links too, for whoever sees the database
	for who, want := range map[string]map[string]int{"viewer": {"": 1, "?app=shop": 1, "?app=other": 0}, "database": {"": 1}, "env": {"": 0}} {
		for q, n := range want {
			var view handlers.LinksView
			code, text := s.do(who, "GET", "/api/links"+q, "")
			if code != 200 || json.Unmarshal([]byte(text), &view) != nil || view.Databases == nil || len(view.Databases) != n {
				t.Errorf("links%s as %s: %d %s, want %d of databases", q, who, code, text, n)
			}
		}
	}
	// Past the permissions: linking isn't set up in this test
	if code, text := s.do("database", "POST", links, body); code != 500 || !strings.Contains(text, "can't be linked here") {
		t.Errorf("approving: %d %s", code, text)
	}
	if code, text := s.do("database", "DELETE", links+"/shop/production", ""); code != 202 {
		t.Errorf("refusing: %d %s", code, text)
	}
	if l, err := s.db.GetManagedLink(d.ID, "shop", "production"); err != nil || !l.Revoked || l.State != database.LinkUnlinked {
		t.Errorf("refused: %+v, %v", l, err)
	}
	events, err := s.db.ListAudit(database.AuditFilter{Limit: 1})
	if err != nil || events[0].Action != "database.unlink" || events[0].Detail["app"] != "shop/production" {
		t.Errorf("audit: %+v, %v", events, err)
	}
}

// Who changes what is inside a managed database and its settings, what is
// refused before its node is asked, and what the audit log keeps of it.
func TestDatabaseContentsRules(t *testing.T) {
	s := newServer(t)
	const db = "/api/databases/shop-db"
	// Everything that changes it takes databases.manage on it; dropping its
	// data takes databases.destroy
	for _, call := range []string{"POST /restart", "PATCH /settings", "POST /settings/preflight", "POST /databases", "PATCH /databases/shop",
		"DELETE /databases/shop", "POST /users", "POST /users/maria/password", "PATCH /users/maria", "DELETE /users/maria"} {
		method, path, _ := strings.Cut(call, " ")
		want := "databases.manage"
		if call == "DELETE /databases/shop" {
			want = "databases.destroy"
		}
		for _, who := range []string{"viewer", "otherdb", "env"} {
			if code, text := s.do(who, method, db+path, "{}"); code != 403 || !strings.Contains(text, want) {
				t.Errorf("%s as %s: %d %s, want 403 for %s", call, who, code, text, want)
			}
		}
	}
	for _, c := range []struct {
		method, path, body string
		code               int
		says               string
	}{
		{"POST", "/databases", `{"name": "pg_x"}`, 400, "taken by PostgreSQL"},
		{"POST", "/databases", `{"name": "shop\"; DROP"}`, 400, "lowercase"},
		{"PATCH", "/databases/shop", `{"add": ["plpython3u"]}`, 400, "isn't one that can be turned on"},
		{"PATCH", "/databases/shop", `{"add": ["postgis"]}`, 400, "isn't in PostgreSQL's image"},
		{"PATCH", "/databases/shop", `{"add": ["hstore"], "remove": ["hstore"]}`, 400, "on and off at once"},
		{"POST", "/users", `{"name": "Maria", "database": "shop"}`, 400, "user name"},
		{"POST", "/users", `{"name": "shop_a", "database": "shop"}`, 400, "can't end in"},
		{"POST", "/users", `{"name": "maria", "database": "shop", "rights": "own"}`, 400, "read or write"},
		{"PATCH", "/users/maria", `{}`, 400, "limit"},
		{"PATCH", "/settings", `{"memory_mb": 100}`, 400, "512"},
		{"PATCH", "/settings", `{"cpus": -1}`, 400, "CPUs"},
		{"PATCH", "/settings", `{"settings": {"work_mem": 5}}`, 400, "invalid request body"},
		// Its create isn't finished
		{"POST", "/databases", `{"name": "wiki"}`, 409, "creating"},
		{"POST", "/users", `{"name": "maria", "database": "shop"}`, 409, "creating"},
		{"POST", "/users/maria/password", ``, 409, "creating"},
		{"GET", "/contents", ``, 409, "creating"},
		{"PATCH", "/settings", `{"settings": {"work_mem": "8MB"}}`, 409, "creating"},
		{"POST", "/restart", ``, 409, "something else is being done"},
	} {
		if code, text := s.do("admin", c.method, db+c.path, c.body); code != c.code || !strings.Contains(text, c.says) {
			t.Errorf("%s %s %s: %d %s, want %d with %q", c.method, c.path, c.body, code, text, c.code, c.says)
		}
	}
	// Nothing changed is an answer without its node
	if code, text := s.do("admin", "POST", db+"/settings/preflight", `{"settings": {"work_mem": null}}`); code != 200 || !strings.Contains(text, "Nothing changed") {
		t.Errorf("no change: %d %s", code, text)
	}
	events, err := s.db.ListAudit(database.AuditFilter{Limit: 50, Action: "database.user_add"})
	if err != nil || len(events) == 0 {
		t.Fatalf("audit: %+v, %v", events, err)
	}
	if e := events[0]; e.Target != "database:shop-db" || e.Detail["user"] != "maria" || e.Detail["in_it"] != "shop" || e.Outcome != database.AuditFailed {
		t.Errorf("audit: %+v", e)
	}
}

// Dropping one of its databases asks first, a dry run doesn't. An assistant
// gets no password, and has to say the name.
func TestDropInnerDatabaseAsks(t *testing.T) {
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
	if code, text := s.do("careful", "DELETE", "/api/databases/shop-db/databases/shop", ""); code != 403 || !strings.Contains(text, `"approval"`) || !strings.Contains(text, "deletes shop in the database shop-db") {
		t.Errorf("without approval: %d %s", code, text)
	}
	if code, text := s.do("careful", "DELETE", "/api/databases/shop-db/databases/shop?dry_run=true", ""); code != 409 || !strings.Contains(text, "creating") {
		t.Errorf("a dry run: %d %s", code, text)
	}
	if text, failed := s.tool("admin", "drop_inner_database", `{"name": "shop-db", "inner": "shop", "confirm": "shop-db"}`); !failed || !strings.Contains(text, "confirm must be") {
		t.Errorf("a wrong confirm: %s", text)
	}
}

func TestDatabaseSnapshots(t *testing.T) {
	s := newServer(t)
	const path = "/api/databases/shop-db/snapshots"
	d, err := s.db.GetManagedDatabase("shop-db")
	if err != nil {
		t.Fatal(err)
	}
	ops, err := s.db.UnfinishedManagedOperations()
	if err != nil {
		t.Fatal(err)
	}
	for i := range ops {
		if err := s.db.FinishManagedOperation(&ops[i], database.OperationSucceeded, "", database.ManagedRunning); err != nil {
			t.Fatal(err)
		}
	}
	place, err := s.db.EnsureManagedTarget(d.ID, database.TargetNode)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		method, body string
		code         int
		says         string
	}{
		{"GET", "", 200, `"keep_days":7,"daily_at":"03:00"`},
		{"PUT", `{"keep_days": 14}`, 200, `"keep_days":14,"daily_at":"03:00"`},
		{"PUT", `{"daily_at": "22:15"}`, 200, `"keep_days":14,"daily_at":"22:15"`},
		{"PUT", `{"keep_days": 366}`, 400, "between 1 and 365"},
		{"PUT", `{"keep_days": -1}`, 400, "between 1 and 365"},
		{"PUT", `{"daily_at": "3:00"}`, 400, "03:00"},
		{"PUT", `{"daily_at": "25:00"}`, 400, "03:00"},
		{"POST", `{"note": "two\nlines"}`, 400, "one line"},
	} {
		if code, text := s.do("admin", c.method, path, c.body); code != c.code || !strings.Contains(text, c.says) {
			t.Errorf("%s %s: %d %s, want %d with %q", c.method, c.body, code, text, c.code, c.says)
		}
	}
	events, err := s.db.ListAudit(database.AuditFilter{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range events {
		found = found || e.Action == "database.snapshot_settings" && e.Target == "database:shop-db" && e.Outcome == database.AuditOK && e.Detail["daily_at"] == "22:15"
	}
	if !found {
		t.Errorf("not in the audit log: %+v", events)
	}

	// Who sees the database sees its alerts, and nobody else
	if err := s.db.OpenAlert(database.AlertDatabaseArchive, "shop-db", database.AlertCritical, "paused"); err != nil {
		t.Fatal(err)
	}
	for who, sees := range map[string]bool{"admin": true, "database": true, "node": true, "otherdb": false, "env": false} {
		if _, text := s.do(who, "GET", "/api/alerts", ""); strings.Contains(text, database.AlertDatabaseArchive) != sees {
			t.Errorf("alerts as %s: %s", who, text)
		}
	}

	// Paused or stopped, none is taken
	if err := s.db.SetManagedTargetState(place.ID, database.TargetPaused, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if code, text := s.do("admin", "POST", path, ""); code != 409 || !strings.Contains(text, "paused") {
		t.Errorf("while paused: %d %s", code, text)
	}
}

// Restoring into a new one takes what creating it does. In place it takes
// databases.destroy, and asks, as do keeping it and going back.
func TestRestoreDatabase(t *testing.T) {
	s := newServer(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	d, err := s.db.GetManagedDatabase("shop-db")
	must(err)
	ops, err := s.db.UnfinishedManagedOperations()
	must(err)
	for i := range ops {
		must(s.db.FinishManagedOperation(&ops[i], database.OperationSucceeded, "", database.ManagedRunning))
	}
	target, err := s.db.EnsureManagedTarget(d.ID, database.TargetNode)
	must(err)
	ended := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	must(s.db.SyncManagedTarget(target, []database.ManagedSnapshot{{Label: "20261224-080000F", Type: "full", Status: database.SnapshotOK,
		StartedAt: ended.Add(-time.Minute), FinishedAt: &ended}}, nil, 1, ended.AddDate(0, 0, -7)))
	must(s.db.SetManagedArchivedTo(target.ID, time.Now().Add(-time.Minute)))
	_, err = s.db.CreateRole("keeper", "", []access.Permission{access.DatabasesView, access.DatabasesManage})
	must(err)
	attended := false
	for name, role := range map[string]string{"careful": access.RoleAdmin, "keeper": "keeper"} {
		u, _, err := s.db.CreateUser(name, "", []database.NewGrant{{Role: role, Scope: "*"}}, nil, "test")
		must(err)
		k, err := s.db.CreateLimitedAPIKey(name, &u.ID, database.KeyLimits{Unattended: &attended})
		must(err)
		s.keys[name] = k.Key
	}
	at := ended.Add(10 * time.Minute).Format(time.RFC3339)
	const path = "/api/databases/shop-db/restore"
	for _, c := range []struct {
		who, path, body string
		code            int
		says            string
	}{
		{"admin", "/preflight", `{"time": "yesterday", "name": "copy"}`, 400, "time is like"},
		{"admin", "/preflight", `{"name": "copy"}`, 400, "either a time or a snapshot"},
		{"admin", "/preflight", `{"time": "` + ended.Add(-time.Hour).Format(time.RFC3339) + `", "name": "copy"}`, 400, "too long ago"},
		{"admin", "/preflight", `{"time": "` + at + `", "name": "Not A Name"}`, 400, "name"},
		{"admin", "/preflight", `{"time": "` + at + `", "name": "copy"}`, 200, `"from":"node"`},
		{"admin", "/preflight", `{"time": "` + at + `", "name": "copy", "node": "mars"}`, 404, "mars"},
		{"admin", "/preflight", `{"time": "` + at + `", "in_place": true, "name": "copy"}`, 400, "keeps its name"},
		{"admin", "/preflight", `{"time": "` + at + `", "in_place": true}`, 200, `"id":"server","status":"failed"`},
		{"database", "", `{"time": "` + at + `", "name": "copy"}`, 403, "database copy on node eu-1"},
		{"keeper", "/preflight", `{"time": "` + at + `", "name": "copy"}`, 200, `"moment"`},
		{"keeper", "/preflight", `{"time": "` + at + `", "in_place": true}`, 403, "databases.destroy"},
		{"keeper", "", `{"time": "` + at + `", "in_place": true}`, 403, "databases.destroy"},
		{"careful", "", `{"time": "` + at + `", "in_place": true}`, 403, `"approval"`},
		// The test's nodes don't answer
		{"admin", "", `{"time": "` + at + `", "in_place": true}`, 409, `"checks"`},
		{"admin", "", `{"time": "` + at + `", "name": "copy"}`, 409, `"checks"`},
		{"careful", "/confirm", "", 409, "no restore"},
		{"careful", "/undo", "", 409, "no restore"},
	} {
		if code, text := s.do(c.who, "POST", path+c.path, c.body); code != c.code || !strings.Contains(text, c.says) {
			t.Errorf("%s %s %s: %d %s, want %d with %q", c.who, c.path, c.body, code, text, c.code, c.says)
		}
	}
	events, err := s.db.ListAudit(database.AuditFilter{Limit: 40})
	must(err)
	if !slices.ContainsFunc(events, func(e database.AuditEvent) bool {
		return e.Action == "database.restore" && e.Target == "database:shop-db" && e.Outcome == database.AuditFailed && e.Detail["time"] == at && e.Detail["into"] == "copy" && e.Detail["node"] == "eu-1"
	}) {
		t.Errorf("not in the audit log: %+v", events)
	}
	if text, failed := s.tool("admin", "restore_database", `{"name": "shop-db", "time": "`+at+`", "in_place": true}`); !failed || !strings.Contains(text, "confirm must be") {
		t.Errorf("in place without a confirm: %s", text)
	}
	if text, failed := s.tool("admin", "restore_database", `{"name": "shop-db", "time": "`+at+`", "into": "copy", "dry_run": true}`); failed || !strings.Contains(text, "No app is linked to it") {
		t.Errorf("a dry run: %s", text)
	}

	// With data from before a restore, keeping it and going back ask
	op, err := s.db.BeginManagedRestore(d, &database.RestorePoint{DatabaseID: d.ID, Moment: ended}, func(int) string { return "v2" }, "test")
	must(err)
	must(s.db.SwitchManagedPrimary(d.ID, op.Params.Instance, time.Now()))
	must(s.db.FinishManagedOperation(op, database.OperationSucceeded, "", database.ManagedRunning))
	for _, end := range []string{"/confirm", "/undo"} {
		if code, text := s.do("careful", "POST", path+end, ""); code != 403 || !strings.Contains(text, `"approval"`) {
			t.Errorf("%s without approval: %d %s", end, code, text)
		}
		if code, text := s.do("keeper", "POST", path+end, ""); code != 403 || strings.Contains(text, `"approval"`) {
			t.Errorf("%s without databases.destroy: %d %s", end, code, text)
		}
	}
	if code, text := s.do("admin", "POST", path, `{"time": "`+at+`", "in_place": true}`); code != 409 || !strings.Contains(text, "Confirm that restore") {
		t.Errorf("again before it's confirmed: %d %s", code, text)
	}
}

func TestDatabaseS3(t *testing.T) {
	s := newServer(t)
	const path = "/api/databases/shop-db/snapshots/s3"
	secret := strings.Repeat("5", 40)
	for _, c := range []struct {
		method, path, body string
		code               int
		says               string
	}{
		{"POST", path + "/test", "", 404, "has no S3"},
		{"POST", path + "/confirm", `{"key": "x"}`, 404, "has no S3"},
		{"DELETE", path, "", 404, "has no S3"},
		{"PUT", "/api/databases/shop-db/snapshots", `{"target": "s3", "keep_days": 14}`, 409, ""},
		{"PUT", path, `{"endpoint": "http://s3.example.com", "bucket": "backups", "access_key": "a", "secret_key": "` + secret + `"}`, 400, "has to be HTTPS"},
		{"PUT", path, `{"endpoint": "https://s3.example.com", "access_key": "a", "secret_key": "` + secret + `"}`, 400, "bucket"},
		// It's tested from the node before it's saved, and this one has none
		{"PUT", path, `{"endpoint": "https://s3.example.com", "bucket": "backups", "access_key": "a", "secret_key": "` + secret + `"}`, 409, ""},
	} {
		if code, text := s.do("admin", c.method, c.path, c.body); code != c.code || !strings.Contains(text, c.says) || strings.Contains(text, secret) {
			t.Errorf("%s %s %s: %d %s, want %d with %q", c.method, c.path, c.body, code, text, c.code, c.says)
		}
	}

	// Saved, its keys are in no answer
	d, err := s.db.GetManagedDatabase("shop-db")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.SaveManagedS3(&database.ManagedTarget{DatabaseID: d.ID, KeepDays: 30, DailyAt: "03:00", Unconfirmed: true,
		S3: &database.S3Settings{Endpoint: "https://s3.example.com", Bucket: "backups"}, Credentials: []byte(secret)}); err != nil {
		t.Fatal(err)
	}
	code, text := s.do("admin", "GET", "/api/databases/shop-db/snapshots", "")
	if code != 200 || !strings.Contains(text, `"unconfirmed":true`) || !strings.Contains(text, `"bucket":"backups"`) || strings.Contains(strings.ToLower(text), "credentials") {
		t.Errorf("%d %s", code, text)
	}
	events, err := s.db.ListAudit(database.AuditFilter{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range events {
		found = found || e.Action == "database.s3_set" && e.Target == "database:shop-db" && e.Detail["bucket"] == "backups"
		if strings.Contains(fmt.Sprint(e), secret) {
			t.Errorf("a key in the audit log: %+v", e)
		}
	}
	if !found {
		t.Errorf("not in the audit log: %+v", events)
	}
}

// A minor upgrade takes databases.manage. Another major version is refused
// with the reason, before the node is asked.
func TestUpgradeDatabase(t *testing.T) {
	s := newServer(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const path = "/api/databases/shop-db"
	ops, err := s.db.UnfinishedManagedOperations()
	must(err)
	set := func(image, state string) {
		t.Helper()
		_, err := s.db.Exec(`UPDATE managed_databases SET version = '18', image = ?, state = ?`, image, state)
		must(err)
	}
	set("postgres:18.6-trixie", database.ManagedCreating)
	if code, text := s.do("admin", "POST", path+"/upgrade", ""); code != 409 || !strings.Contains(text, "creating") {
		t.Errorf("while it's created: %d %s", code, text)
	}
	for i := range ops {
		must(s.db.FinishManagedOperation(&ops[i], database.OperationSucceeded, "", database.ManagedRunning))
	}
	for _, who := range []string{"viewer", "otherdb", "env"} {
		for _, call := range []string{"/upgrade", "/upgrade/preflight"} {
			if code, text := s.do(who, "POST", path+call, "{}"); code != 403 || !strings.Contains(text, "databases.manage") {
				t.Errorf("%s as %s: %d %s", call, who, code, text)
			}
		}
	}
	// Whoever sees it sees that one is out
	for _, get := range []string{path, "/api/databases", "/api/databases?details=true"} {
		if code, text := s.do("viewer", "GET", get, ""); code != 200 || !strings.Contains(text, `"upgrade":{"version":"18.`) {
			t.Errorf("%s: %d %s", get, code, text)
		}
	}
	for _, c := range []struct {
		state, path, body string
		code              int
		says              string
	}{
		{database.ManagedRunning, "/upgrade", `{"version": "19"}`, 400, "another major version than 18"},
		{database.ManagedRunning, "/upgrade/preflight", `{"version": "19.0"}`, 400, "Create a new database with 19"},
		{database.ManagedRunning, "/upgrade", `{"version": "18.5"}`, 400, "older than the 18.6"},
		{database.ManagedRunning, "/upgrade", `{"version": "18.99"}`, 400, "the newest of 18"},
		{database.ManagedRunning, "/upgrade", `{"version": 18.7}`, 400, "version is like"},
		{database.ManagedStopped, "/upgrade/preflight", ``, 200, `"id":"running","status":"failed"`},
		{database.ManagedStopped, "/upgrade", `{}`, 409, `"checks"`},
	} {
		set("postgres:18.6-trixie", c.state)
		if code, text := s.do("admin", "POST", path+c.path, c.body); code != c.code || !strings.Contains(text, c.says) {
			t.Errorf("%s %s: %d %s, want %d with %q", c.path, c.body, code, text, c.code, c.says)
		}
	}
	if text, failed := s.tool("admin", "upgrade_database", `{"name": "shop-db", "version": "19"}`); !failed || !strings.Contains(text, "another major version") {
		t.Errorf("the tool: %s", text)
	}
	events, err := s.db.ListAudit(database.AuditFilter{Limit: 40, Action: "database.upgrade"})
	must(err)
	if !slices.ContainsFunc(events, func(e database.AuditEvent) bool {
		return e.Target == "database:shop-db" && e.Outcome == database.AuditFailed && e.Detail["version"] == "19"
	}) {
		t.Errorf("not in the audit log: %+v", events)
	}
}

// Adding a replica takes databases.manage on its node as well as on the
// database, and what is refused says why.
func TestDatabaseReplicas(t *testing.T) {
	s := newServer(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const path = "/api/databases/shop-db/replicas"
	ops, err := s.db.UnfinishedManagedOperations()
	must(err)
	for i := range ops {
		must(s.db.FinishManagedOperation(&ops[i], database.OperationSucceeded, "", database.ManagedRunning))
	}
	d, err := s.db.GetManagedDatabase("shop-db")
	must(err)
	home := d.Primary().Server
	must(s.db.CreateServer(&database.Server{Name: "elsewhere", Host: "tcp://127.0.0.1:1"}))
	_, err = s.db.CreateRole("keeper", "", []access.Permission{access.DatabasesView, access.DatabasesManage})
	must(err)
	u, _, err := s.db.CreateUser("keeper", "", []database.NewGrant{{Role: "keeper", Scope: "server:" + home}}, nil, "test")
	must(err)
	k, err := s.db.CreateLimitedAPIKey("keeper", &u.ID, database.KeyLimits{})
	must(err)
	s.keys["keeper"] = k.Key

	op, err := s.db.BeginManagedReplica(d, "n9", func(int) string { return "v" }, "test")
	must(err)
	number := op.Params.Instance
	if code, text := s.do("admin", "POST", path, `{"node": "elsewhere"}`); code != 409 {
		t.Errorf("while it's busy: %d %s", code, text)
	}
	must(s.db.FinishManagedOperation(op, database.OperationSucceeded, "", database.ManagedRunning))
	d, err = s.db.GetManagedDatabase("shop-db")
	must(err)
	must(s.db.SetReplicaCopied(d.Instance(number).ID, database.ReplicaStatus{State: database.ManagedReplicaLost, Message: "too far behind"}))

	for _, c := range []struct {
		who, method, path, body string
		code                    int
		says                    string
	}{
		{"viewer", "POST", path, `{"node": "elsewhere"}`, 403, "databases.manage"},
		{"viewer", "DELETE", fmt.Sprintf("%s/%d", path, number), "", 403, "databases.manage"},
		// On the primary's node alone
		{"keeper", "POST", path, `{"node": "elsewhere"}`, 403, "databases.manage"},
		{"keeper", "POST", path + "/preflight", `{"node": "elsewhere"}`, 403, "databases.manage"},
		{"admin", "POST", path, `{}`, 400, "which node"},
		{"admin", "POST", path, `{"node": 3}`, 400, "invalid request"},
		{"admin", "POST", path, `{"node": "nowhere"}`, 400, "there is no node called nowhere"},
		{"admin", "POST", path, `{"node": "` + home + `"}`, 409, "The primary is on " + home},
		{"admin", "POST", path + "/preflight", `{"node": "` + home + `"}`, 200, `"status":"failed"`},
		{"admin", "POST", path, `{"node": "elsewhere"}`, 409, `"checks"`},
		{"admin", "DELETE", path + "/1", "", 404, "no such replica"},
		{"admin", "DELETE", path + "/77", "", 404, "no such replica"},
		{"admin", "POST", path + "/x/rebuild", "", 400, "number"},
		{"viewer", "GET", "/api/databases/shop-db", "", 200, `"state":"lost","message":"too far behind"`},
	} {
		if code, text := s.do(c.who, c.method, c.path, c.body); code != c.code || !strings.Contains(text, c.says) {
			t.Errorf("%s %s %s as %s: %d %s, want %d with %q", c.method, c.path, c.body, c.who, code, text, c.code, c.says)
		}
	}
	events, err := s.db.ListAudit(database.AuditFilter{Limit: 40, Action: "database.replica_add"})
	must(err)
	if !slices.ContainsFunc(events, func(e database.AuditEvent) bool {
		return e.Target == "database:shop-db" && e.Detail["node"] == "elsewhere" && e.Outcome == database.AuditDenied
	}) {
		t.Errorf("not in the audit log: %+v", events)
	}
}

// Promoting takes databases.manage on both nodes, and by force
// databases.destroy as well. What an old primary has left takes that too.
func TestDatabasePromotion(t *testing.T) {
	s := newServer(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ops, err := s.db.UnfinishedManagedOperations()
	must(err)
	for i := range ops {
		must(s.db.FinishManagedOperation(&ops[i], database.OperationSucceeded, "", database.ManagedRunning))
	}
	get := func() *database.ManagedDatabase {
		t.Helper()
		d, err := s.db.GetManagedDatabase("shop-db")
		must(err)
		return d
	}
	d := get()
	home, old := d.Primary().Server, d.Primary().Number
	must(s.db.CreateServer(&database.Server{Name: "elsewhere", Host: "tcp://127.0.0.1:1"}))
	perms := []access.Permission{access.DatabasesView, access.DatabasesManage}
	_, err = s.db.CreateRole("keeper", "", perms)
	must(err)
	for name, scopes := range map[string][]string{"keeper": {"server:" + home, "server:elsewhere"}, "here": {"server:" + home}} {
		grants := []database.NewGrant{}
		for _, scope := range scopes {
			grants = append(grants, database.NewGrant{Role: "keeper", Scope: scope})
		}
		u, _, err := s.db.CreateUser(name, "", grants, nil, "test")
		must(err)
		k, err := s.db.CreateLimitedAPIKey(name, &u.ID, database.KeyLimits{})
		must(err)
		s.keys[name] = k.Key
	}
	op, err := s.db.BeginManagedReplica(d, "elsewhere", func(int) string { return "v" }, "test")
	must(err)
	number := op.Params.Instance
	must(s.db.FinishManagedOperation(op, database.OperationSucceeded, "", database.ManagedRunning))
	must(s.db.SetReplicaCopied(get().Instance(number).ID, database.ReplicaStatus{State: database.ManagedReplicaStreaming}))
	path := fmt.Sprintf("/api/databases/shop-db/replicas/%d", number)

	type try struct {
		who, method, path, body string
		code                    int
		says                    string
	}
	check := func(tries ...try) {
		t.Helper()
		for _, c := range tries {
			if code, text := s.do(c.who, c.method, c.path, c.body); code != c.code || !strings.Contains(text, c.says) {
				t.Errorf("%s %s %s as %s: %d %s, want %d with %q", c.method, c.path, c.body, c.who, code, text, c.code, c.says)
			}
		}
	}
	check(
		try{"viewer", "POST", path + "/promote", "", 403, "databases.manage"},
		// On the primary's node alone
		try{"here", "POST", path + "/promote", "", 403, "databases.manage"},
		try{"here", "POST", path + "/promote/preflight", "", 403, "databases.manage"},
		try{"keeper", "POST", path + "/promote", `{"force": true}`, 403, "databases.destroy"},
		try{"keeper", "POST", path + "/promote", "", 409, `"checks"`}, // elsewhere doesn't answer
		try{"keeper", "POST", path + "/promote/preflight", "", 200, `"node":"elsewhere"`},
		try{"admin", "POST", path + "/promote", `{"force": 3}`, 400, "invalid request"},
		try{"admin", "POST", "/api/databases/shop-db/replicas/x/promote", "", 400, "number"},
		try{"admin", "POST", "/api/databases/shop-db/replicas/77/promote", "", 404, "no such replica"},
		try{"admin", "POST", fmt.Sprintf("/api/databases/shop-db/replicas/%d/promote", old), "", 404, "no such replica"},
	)
	if text, failed := s.tool("admin", "promote_database_replica", fmt.Sprintf(`{"name": "shop-db", "replica": %d, "force": true}`, number)); !failed || !strings.Contains(text, "confirm must be") {
		t.Errorf("the tool by force: %s", text)
	}
	events, err := s.db.ListAudit(database.AuditFilter{Limit: 40, Action: "database.promote"})
	must(err)
	if !slices.ContainsFunc(events, func(e database.AuditEvent) bool {
		return e.Target == "database:shop-db" && e.Detail["node"] == "elsewhere" && e.Detail["from"] == home && e.Detail["force"] == true && e.Outcome == database.AuditDenied
	}) {
		t.Errorf("not in the audit log: %+v", events)
	}

	// One that was promoted by force
	op, err = s.db.BeginManagedPromotion(get(), number, true, "test")
	must(err)
	must(s.db.PromoteManagedInstance(d.ID, number, 2, database.FencePending, time.Now()))
	must(s.db.FinishManagedOperation(op, database.OperationSucceeded, "", database.ManagedRunning))
	left := fmt.Sprintf("/api/databases/shop-db/replicas/%d", old)
	check(
		try{"viewer", "GET", "/api/databases/shop-db", "", 200, `"fence":"pending"`},
		try{"admin", "DELETE", left, "", 409, "hasn't been seen stopped"},
	)
	must(s.db.SetManagedFence(get().Instance(old).ID, database.FenceKept, ""))
	check(
		try{"keeper", "DELETE", left, "", 403, "databases.destroy"},
		try{"admin", "DELETE", left, "", 202, `"replica-remove"`},
	)
}

// Importing an app's own database reads all of it, as a shell in it does.
func TestImportDatabase(t *testing.T) {
	s := newServer(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ops, err := s.db.UnfinishedManagedOperations()
	must(err)
	for i := range ops {
		must(s.db.FinishManagedOperation(&ops[i], database.OperationSucceeded, "", database.ManagedRunning))
	}
	_, err = s.db.CreateRole("keeper", "", []access.Permission{access.DatabasesView, access.DatabasesManage})
	must(err)
	attended := false
	for name, role := range map[string]string{"careful": access.RoleAdmin, "keeper": "keeper"} {
		u, _, err := s.db.CreateUser(name, "", []database.NewGrant{{Role: role, Scope: "*"}}, nil, "test")
		must(err)
		k, err := s.db.CreateLimitedAPIKey(name, &u.ID, database.KeyLimits{Unattended: &attended})
		must(err)
		s.keys[name] = k.Key
	}
	const path, app = "/api/databases/shop-db/import", `{"app": "shop", "environment": "production"}`
	for _, c := range []struct {
		who, path, body string
		code            int
		says            string
	}{
		{"viewer", "", app, 403, "databases.manage"},
		{"keeper", "", app, 403, "containers.shell"},
		{"keeper", "/preflight", app, 403, "containers.shell"},
		{"careful", "", app, 403, `"approval"`},
		{"admin", "/preflight", `{}`, 400, "either an app"},
		{"admin", "/preflight", `{"app": "shop"}`, 400, "either an app"},
		{"admin", "/preflight", `{"app": "nope", "environment": "production"}`, 400, "there is no environment nope/production"},
		{"admin", "/preflight", `{"app": "shop", "environment": "production", "database": "pg_x"}`, 400, "taken by PostgreSQL"},
		{"admin", "/preflight", `{"url": "mysql://root:hunter2@db/x"}`, 400, "postgres://user:password@host"},
		{"admin", "/preflight", `{"url": "postgres://me:hun%ter2@db/x"}`, 400, "percent-encoded"},
		{"admin", "/preflight", `{"url": "postgres://me:a@b/hunter2@db/x"}`, 400, "percent-encoded"},
	} {
		code, text := s.do(c.who, "POST", path+c.path, c.body)
		if code != c.code || !strings.Contains(text, c.says) || strings.Contains(text, "hunter2") || strings.Contains(text, "hun%ter2") {
			t.Errorf("%s %s %s: %d %s, want %d with %q", c.who, c.path, c.body, code, text, c.code, c.says)
		}
	}
	s.do("admin", "POST", path, `{"url": "postgres://me:hunter2@db.example.com:5433/x?password=hunter2"}`)
	events, err := s.db.ListAudit(database.AuditFilter{Limit: 40})
	must(err)
	found := false
	for _, e := range events {
		found = found || e.Action == "database.import" && e.Detail["from"] == "db.example.com:5433/x"
		if strings.Contains(fmt.Sprint(e), "hunter2") {
			t.Errorf("a password in the audit log: %+v", e)
		}
	}
	if !found {
		t.Errorf("not in the audit log: %+v", events)
	}
}
