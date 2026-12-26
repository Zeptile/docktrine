package main

import (
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
)

// as sends the browser's request while viewing as someone.
func (b *browser) as(who, method, path, body string, headers ...string) (int, string) {
	b.s.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Docktrine-Client", "web")
	req.Header.Set("X-Forwarded-For", b.address)
	req.Header.Set("X-Docktrine-View-As", who)
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	for _, c := range b.cookies {
		req.AddCookie(c)
	}
	res, err := b.s.app.Test(req, -1)
	if err != nil {
		b.s.t.Fatal(err)
	}
	defer res.Body.Close()
	text, err := io.ReadAll(res.Body)
	if err != nil {
		b.s.t.Fatal(err)
	}
	return res.StatusCode, string(text)
}

// wantSocket opens a shell as the web UI does, which has to be refused.
func (b *browser) wantSocket(who string) {
	b.s.t.Helper()
	code, text := b.as("", "GET", "/api/containers/shop-web/shell?server=eu-1", "", "Upgrade", "websocket", "Connection", "Upgrade",
		"Sec-WebSocket-Protocol", "docktrine, docktrine-view-as."+strings.Replace(who, ":", ".", 1))
	if code != 403 || !strings.Contains(text, "read-only") {
		b.s.t.Errorf("a shell as %s: %d %s", who, code, text)
	}
}

func TestViewAs(t *testing.T) {
	admin := newServer(t).administrator("ada")
	s := admin.server
	kai := s.person("kai")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := s.db.AddGrant(&kai.id, nil, database.NewGrant{Role: "deployer", Scope: "app:shop"}, "test")
	must(err)
	kaiKey := kai.key("kai-laptop")
	team, err := s.db.CreateTeam("crew", "")
	must(err)
	_, err = s.db.AddGrant(nil, &team.ID, database.NewGrant{Role: "viewer", Scope: "app:blog"}, "test")
	must(err)
	roles, err := s.db.ListRoles()
	must(err)
	role := map[string]int64{}
	for _, r := range roles {
		role[r.Name] = r.ID
	}
	ownerless, err := s.db.CreateAPIKey("ci", nil)
	must(err)

	b := admin.browser("203.0.113.140")
	b.login(200)
	k := kai.browser("203.0.113.141")
	k.login(200)
	user := fmt.Sprintf("user:%d", kai.id)
	views := map[string]string{
		"user": user, "key": fmt.Sprintf("key:%d", kaiKey), "team": fmt.Sprintf("team:%d", team.ID),
		"viewer": fmt.Sprintf("role:%d", role["viewer"]), "admin": fmt.Sprintf("role:%d", role["admin"]), "ci": fmt.Sprintf("key:%d", ownerless.ID),
	}

	// Exactly what they get themselves
	for _, path := range []string{"/api/apps/", "/api/routes/", "/api/containers/", "/api/nodes/", "/api/users/", "/api/audit/stats", "/api/dashboard", "/api/links", "/api/keys/", "/api/apps/blog/production"} {
		code, text := k.do("GET", path, "")
		if got, shown := b.as(user, "GET", path, ""); got != code || shown != text {
			t.Errorf("%s as kai: %d %s, but kai gets %d %s", path, got, shown, code, text)
		}
	}
	for name, want := range map[string][2]string{
		"user": {`"app":"shop"`, `"app":"blog"`}, "key": {`"app":"shop"`, `"app":"blog"`}, "team": {`"app":"blog"`, `"app":"shop"`},
	} {
		if code, text := b.as(views[name], "GET", "/api/apps/", ""); code != 200 || !strings.Contains(text, want[0]) || strings.Contains(text, want[1]) {
			t.Errorf("apps as %s: %d %s", name, code, text)
		}
	}
	for name, has := range map[string]string{
		"user": `"viewing_as":{"kind":"user"`, "key": `"key_name":"kai-laptop"`, "team": `"name":"crew","by":"ada"`, "viewer": `"role":"viewer"`, "ci": `"all":true`, "admin": `"viewing_as"`,
	} {
		if code, text := b.as(views[name], "GET", "/api/me", ""); code != 200 || !strings.Contains(text, has) || strings.Contains(text, "can_view_as") {
			t.Errorf("me as %s: %d %s, want %s", name, code, text, has)
		}
	}
	if text := b.want(200, `"can_view_as":true`, "GET", "/api/me", ""); strings.Contains(text, "viewing_as") {
		t.Error("still viewing without the header: " + text)
	}

	// A role and a team are nobody in particular, with nothing of their own
	for _, name := range []string{"viewer", "team"} {
		if code, text := b.as(views[name], "GET", "/api/keys/", ""); code != 200 || text != "[]" {
			t.Errorf("keys as %s: %d %s", name, code, text)
		}
	}

	// Nothing changes, whoever it is, and no page breaks
	writes := 0
	for _, e := range endpoints {
		method, path, _ := strings.Cut(e.route, " ")
		if !strings.HasPrefix(path, "/api/") || e.where == public {
			continue
		}
		path = strings.NewReplacer(":app", "shop", ":env", "production", ":name", "eu-1", ":node", "eu-1", ":id", "1", ":user", "1", ":key", "A", ":vuln", "CVE-1", ":cve", "CVE-1", ":token", "x", "*", "").Replace(path)
		for name, who := range views {
			if method != "GET" {
				writes++
				if code, text := b.as(who, method, path, "{}"); code != 403 || !strings.Contains(text, "read-only") {
					t.Errorf("%s %s as %s: %d %s", method, path, name, code, text)
				}
			}
		}
	}
	if writes < 100 {
		t.Errorf("only %d writes tried", writes)
	}
	for _, path := range []string{"/api/me", "/api/keys/", "/api/keys/settings", "/api/audit/", "/api/network/devices", "/api/network/services", "/api/alerts", "/api/apps/", "/api/routes/", "/api/links", "/api/firewall/events", "/api/config", "/api/registry/repos", "/api/deployments/"} {
		for name, who := range views {
			if code, text := b.as(who, "GET", path, ""); code >= 500 {
				t.Errorf("%s as %s: %d %s", path, name, code, text)
			}
		}
	}
	// Shells are GETs
	shell := "/api/containers/shop-web/shell?server=eu-1"
	for _, path := range []string{shell, strings.Replace(shell, "shell?", "shell/?", 1)} {
		if code, text := b.as(views["admin"], "GET", path, ""); code != 403 || !strings.Contains(text, "read-only") {
			t.Errorf("%s: %d %s", path, code, text)
		}
	}
	// So is a database's console, which as a key would ask its owner to approve
	console := "/api/databases/shop-db/console"
	adas := fmt.Sprintf("key:%d", admin.key("ada-laptop"))
	for _, path := range []string{console, console + "/"} {
		if code, text := b.as(adas, "GET", path, ""); code != 403 || !strings.Contains(text, "read-only") {
			t.Errorf("%s: %d %s", path, code, text)
		}
	}
	if code, text := b.as(views["admin"], "GET", "/api/databases/console", ""); code != 404 {
		t.Errorf("a database called console: %d %s", code, text)
	}
	if code, _ := b.as(user, "GET", "/api/me", "", "Upgrade", "websocket"); code != 403 {
		t.Errorf("a WebSocket: %d", code)
	}

	// A browser can't set headers on one: it offers a subprotocol
	b.wantSocket(user)

	// Only a full admin, and only from the browser
	lead := s.person("lea")
	custom, err := s.db.CreateRole("people", "", []access.Permission{access.UsersManage})
	must(err)
	_, err = s.db.AddGrant(&lead.id, nil, database.NewGrant{Role: custom.Name, Scope: "*"}, "test")
	must(err)
	l := lead.browser("203.0.113.142")
	l.login(200)
	for name, other := range map[string]*browser{"kai": k, "who only manages access": l} {
		if code, text := other.as(fmt.Sprintf("user:%d", admin.id), "GET", "/api/apps/", ""); code != 403 || !strings.Contains(text, "Only an admin") {
			t.Errorf("%s viewed as an admin: %d %s", name, code, text)
		}
	}
	if code, text := s.from("203.0.113.143", "GET", "/api/apps/", "", "X-API-Key", s.keys["admin"], "X-Docktrine-View-As", user); code != 403 {
		t.Errorf("an API key viewed as kai: %d %s", code, text)
	}

	// Refused, never answered as the admin
	for who, want := range map[string]int{"user:9999": 404, "team:9999": 404, "role:9999": 404, "key:9999": 404, "kai": 400, "user:": 400, "node:1": 400} {
		if code, text := b.as(who, "GET", "/api/apps/", ""); code != want {
			t.Errorf("as %q: %d %s, want %d", who, code, text, want)
		}
	}
	b.want(200, "", "POST", fmt.Sprintf("/api/users/%d/suspend", kai.id), `{"reason":"test"}`)
	for _, who := range []string{user, views["key"]} {
		if code, text := b.as(who, "GET", "/api/apps/", ""); code != 409 {
			t.Errorf("as suspended %s: %d %s", who, code, text)
		}
	}

	// In the log under the admin's name, once for each, and what was
	// refused says who they were looking as
	events, err := s.db.ListAudit(database.AuditFilter{Limit: 1000, Actor: "ada", Outcome: database.AuditOK, Action: "auth.view_as"})
	must(err)
	denied, err := s.db.ListAudit(database.AuditFilter{Limit: 1000, Actor: "ada", Outcome: database.AuditDenied})
	must(err)
	events = append(events, denied...)
	started, refused := map[string]int{}, 0
	for _, e := range events {
		if e.Action == "auth.view_as" && e.Outcome == database.AuditOK {
			started[e.Target]++
		} else if e.Detail["viewing_as"] == "user:kai" && e.Outcome == database.AuditDenied {
			refused++
		}
	}
	for _, target := range []string{"user:kai", "key:kai-laptop", "team:crew", "role:viewer", "role:admin", "key:ci"} {
		if started[target] != 1 {
			t.Errorf("%d entries for viewing as %s, want 1", started[target], target)
		}
	}
	if refused == 0 {
		t.Error("the refused changes aren't in the log")
	}
}

// What a key asked for can hold secret values: only its owner sees it.
func TestViewAsHidesApprovals(t *testing.T) {
	admin := newServer(t).administrator("ada")
	s := admin.server
	owner := s.administrator("kai")
	owner.key("laptop")
	id := s.asks("laptop", "POST", "/api/keys/", `{"name":"another"}`)
	k := owner.browser("203.0.113.144")
	k.login(200)
	k.want(200, `"another"`, "GET", "/api/approvals/"+id, "")
	b := admin.browser("203.0.113.145")
	b.login(200)
	if code, text := b.as(fmt.Sprintf("user:%d", owner.id), "GET", "/api/approvals/"+id, ""); code != 404 {
		t.Errorf("%d %s", code, text)
	}
}
