package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
)

// key makes an API key that waits for p's approval, for s.do.
func (p person) key(name string) int64 {
	p.t.Helper()
	k, err := p.db.CreateAPIKey(name, &p.id)
	if err != nil {
		p.t.Fatal(err)
	}
	if k.Unattended {
		p.t.Fatal("a new key is unattended")
	}
	p.keys[name] = k.Key
	return k.ID
}

// asks sends a request that has to wait, and returns the approval's ID.
func (s *server) asks(who, method, path, body string) string {
	s.t.Helper()
	code, text := s.do(who, method, path, body)
	var out struct {
		Confirm  bool
		Approval struct{ ID, URL string }
	}
	if json.Unmarshal([]byte(text), &out); code != 403 || out.Approval.ID == "" || out.Confirm ||
		out.Approval.URL != "http://example.com/#/approve/"+out.Approval.ID {
		s.t.Fatalf("%s %s: %d %s", method, path, code, text)
	}
	return out.Approval.ID
}

func (s *server) wantDo(want int, has, who, method, path, body string) string {
	s.t.Helper()
	code, text := s.do(who, method, path, body)
	if code != want || !strings.Contains(text, has) {
		s.t.Fatalf("%s %s as %s: %d %s, want %d with %q", method, path, who, code, text, want, has)
	}
	return text
}

// Every action that asks a person asks for a key's approval too.
func TestKeysWaitForApproval(t *testing.T) {
	s := newServer(t).administrator("ora")
	other := s.server.person("pim")
	keyID := s.key("ora-laptop")
	team, err := s.db.CreateTeam("crew", "")
	if err != nil {
		t.Fatal(err)
	}
	role, err := s.db.CreateRole("helper", "", []access.Permission{access.AppsView})
	if err != nil {
		t.Fatal(err)
	}
	s.db.Exec(`UPDATE deployments SET status = ?`, database.DeploymentSucceeded)
	b := s.browser("203.0.113.141")
	b.login(200)
	user := fmt.Sprintf("/api/users/%d", other.id)
	channel := s.alerting()
	s.quarantined("blog")
	for _, r := range []struct{ method, path, body, title string }{
		{"POST", "/api/users/", `{"username":"new","grants":[{"role":"admin","scope":"*"}]}`, "Invite new as admin everywhere"},
		{"POST", user + "/reset", "", "Reset the password of pim"},
		{"POST", user + "/reinstate", "", "Reinstate pim"},
		{"POST", user + "/grants", `{"role":"admin","scope":"app:shop"}`, "Give pim the role admin on app:shop"},
		{"POST", fmt.Sprintf("/api/teams/%d/members", team.ID), fmt.Sprintf(`{"user_id":%d}`, other.id), "Add pim to the team crew"},
		{"POST", fmt.Sprintf("/api/teams/%d/grants", team.ID), `{"role":"admin","scope":"*"}`, "Give the team crew the role admin everywhere"},
		{"PUT", fmt.Sprintf("/api/roles/%d", role.ID), `{"name":"helper","permissions":["users.manage"]}`, "Change the role helper to also allow users.manage"},
		{"POST", "/api/keys/", `{"name":"second","unattended":true}`, "Make an API key second that never asks for approval"},
		{"PATCH", fmt.Sprintf("/api/keys/%d", keyID), `{"unattended":true}`, "Change the API key ora-laptop: it never asks for approval"},
		{"PATCH", fmt.Sprintf("/api/keys/%d", keyID), `{"expires_in_days":0,"allowed_addresses":[]}`, "Change the API key ora-laptop: it never expires, it works from any"},
		{"GET", "/api/containers/shop-web/shell?server=eu-1", "", "Open a shell in the container shop-web on eu-1"},
		{"POST", "/api/containers/create?server=eu-1", `{"image":"nginx","volumes":["/:/host"]}`, "Create a container from nginx on eu-1"},
		{"POST", "/api/import/portainer/apply", `{"plan_id":"x","items":[{"key":"a","mode":"redeploy"}]}`, "Import 1 from Portainer, and deploy 1 of them again"},
		{"PATCH", channel, `{"enabled":false}`, "Turn off the alert channel ops"},
		{"PATCH", channel, `{"kinds":["new-key"]}`, "Change the alert channel ops"},
		{"DELETE", channel, "", "Remove the alert channel ops"},
		{"PUT", "/api/alerts/heartbeat", `{"every_minutes":60}`, "Change the heartbeat"},
		{"DELETE", "/api/alerts/heartbeat", "", "Turn the heartbeat off"},
		{"POST", "/api/deployments", `{"app":"risky","environment":"production","node":"eu-1","image":"nginx","port":80,"volumes":["/etc:/x"]}`, "Deploy risky/production on eu-1"},
		{"POST", "/api/apps/blog/production/quarantine/lift", `{"how":"deploy"}`, "Lift the quarantine of blog/production and deploy it again"},
		{"POST", "/api/apps/blog/production/quarantine/lift", `{"how":"resume"}`, "Lift the quarantine of blog/production and let the same containers go on"},
	} {
		id := s.asks("ora-laptop", r.method, r.path, r.body)
		// Asking again while it waits is the same request
		if again := s.asks("ora-laptop", r.method, r.path, r.body); again != id {
			t.Errorf("%s %s asked twice", r.method, r.path)
		}
		text := b.want(200, `"title":"`+r.title+`"`, "GET", "/api/approvals/"+id, "")
		if r.body != "" && !strings.Contains(text, `"body":`+r.body) || !strings.Contains(text, `"key":"ora-laptop"`) {
			t.Errorf("the page can't show the request: %s", text)
		}
		// Make room: a key has 10 at a time
		s.db.Exec(`DELETE FROM approvals`)
	}
	var n int
	if s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM users WHERE username = 'new') + (SELECT COUNT(*) FROM api_keys WHERE name = 'second' OR name = 'ora-laptop' AND unattended)
		+ (SELECT COUNT(*) FROM team_members)`).Scan(&n); n != 0 {
		t.Error("something was done without approval")
	}

	// How the owner signs in is for their browser alone, and no approval
	// changes that
	for _, path := range []string{"/api/me/totp", "/api/me/totp/off", "/api/me/recovery-codes", "/api/me/passkeys", "/api/me/passkeys/1/remove", "/api/me/confirm"} {
		if text := s.wantDo(400, "an API key can't", "ora-laptop", "POST", path, ""); strings.Contains(text, "approval") {
			t.Error(text)
		}
	}
	s.wantDo(400, "an API key can't", "ora-laptop", "PATCH", "/api/users/settings", `{"second_factor_required":true}`)
	// Whoever may not do it hears that, and has nothing to approve
	other.key("pim-laptop")
	if text := s.wantDo(403, "users.manage", "pim-laptop", "POST", user+"/grants", `{"role":"admin","scope":"*"}`); strings.Contains(text, "approval") {
		t.Error(text)
	}
	// The rest goes on
	s.wantDo(200, "", "ora-laptop", "GET", "/api/users/", "")
	s.wantDo(200, `"unattended":false`, "ora-laptop", "GET", "/api/me", "")
	s.wantDo(200, "", "ora-laptop", "PATCH", fmt.Sprintf("/api/keys/%d", keyID), `{"unattended":false}`)
}

func TestApprovalIsForOneRequest(t *testing.T) {
	s := newServer(t).administrator("quin")
	s.key("quin-laptop")
	s.key("quin-other")
	rival := s.server.administrator("rae")
	b, r := s.browser("203.0.113.151"), rival.browser("203.0.113.152")
	b.login(200)
	r.login(200)
	const path, first = "/api/keys/", `{"name":"made"}`

	id := s.asks("quin-laptop", "POST", path, first)
	approve := "/api/approvals/" + id + "/approve"
	// Nobody else gives it: another admin, the key itself, or nobody at all
	r.want(404, "No such request", "GET", "/api/approvals/"+id, "")
	r.want(404, "No such request", "POST", approve, "")
	r.want(404, "No such request", "POST", "/api/approvals/"+id+"/deny", "")
	s.wantDo(400, "an API key can't", "quin-laptop", "POST", approve, "")
	s.wantDo(400, "an API key can't", "quin-other", "POST", approve, "")
	s.wantDo(401, "", "", "POST", approve, "")
	// The key learns its state only, another one not even that
	if text := s.wantDo(200, `"status":"waiting"`, "quin-laptop", "GET", "/api/approvals/"+id, ""); strings.Contains(text, "made") {
		t.Error(text)
	}
	s.wantDo(404, "", "quin-other", "GET", "/api/approvals/"+id, "")
	// Its owner confirms that it's them
	b.wait()
	b.want(403, asks, "POST", approve, "")
	s.asks("quin-laptop", "POST", path, first)
	b.want(200, "", "POST", "/api/me/confirm", body("password", password))
	b.want(200, `"status":"approved"`, "POST", approve, "")
	b.want(409, "", "POST", approve, "")
	b.want(409, "", "POST", "/api/approvals/"+id+"/deny", "")

	// Not for anything else
	for name, c := range map[string]struct{ key, method, path, body string }{
		"another name":     {"quin-laptop", "POST", path, `{"name":"other"}`},
		"one more field":   {"quin-laptop", "POST", path, `{"name":"made","unattended":true}`},
		"a space":          {"quin-laptop", "POST", path, `{"name": "made"}`},
		"a query":          {"quin-laptop", "POST", path + "?x=1", first},
		"another path":     {"quin-laptop", "POST", fmt.Sprintf("/api/users/%d/reset", rival.id), first},
		"another key":      {"quin-other", "POST", path, first},
		"a longer address": {"quin-laptop", "POST", "/api/keys", first},
	} {
		if again := s.asks(c.key, c.method, c.path, c.body); again == id {
			t.Errorf("%s passed for the approved request", name)
		}
	}
	// Another content type can make the handler read the body another way
	req := httptest.NewRequest("POST", path, strings.NewReader(first))
	req.Header.Set("X-API-Key", s.keys["quin-laptop"])
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := s.app.Test(req, -1)
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := io.ReadAll(res.Body); res.StatusCode != 400 || !strings.Contains(string(text), "application/json") {
		t.Errorf("%d %s", res.StatusCode, text)
	}

	// Once, however many try at the same time
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, _ := s.do("quin-laptop", "POST", path, first)
			mu.Lock()
			codes[code]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	if codes[201] != 1 || codes[403] != 4 {
		t.Errorf("answers: %v", codes)
	}
	b.want(200, `"status":"used"`, "GET", "/api/approvals/"+id, "")
	if s.asks("quin-laptop", "POST", path, first) == id {
		t.Error("used twice")
	}

	seen := map[string]bool{}
	events, err := s.db.ListAudit(database.AuditFilter{Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		seen[fmt.Sprint(e.Action, " ", e.Outcome, " ", e.Actor, " ", e.Detail["for"], " ", e.Detail["approved_by"])] = true
	}
	for _, want := range []string{"auth.approval_asked ok quin key.create <nil>", "approval.approve ok quin key.create <nil>", "key.create ok quin <nil> quin"} {
		if !seen[want] {
			t.Errorf("no %q in the audit log: %v", want, seen)
		}
	}
}

func TestApprovalsLapse(t *testing.T) {
	s := newServer(t).administrator("sol")
	keyID := s.key("sol-laptop")
	b := s.browser("203.0.113.161")
	b.login(200)
	lapse := func(id string) {
		if _, err := s.db.Exec(`UPDATE approvals SET expires_at = ? WHERE id = ?`, time.Now().UTC().Add(-time.Second), id); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(name string) (string, string) {
		return s.asks("sol-laptop", "POST", "/api/keys/", body("name", name)), body("name", name)
	}

	id, _ := ask("a")
	lapse(id)
	b.want(200, `"status":"expired"`, "GET", "/api/approvals/"+id, "")
	b.want(409, "", "POST", "/api/approvals/"+id+"/approve", "")
	// Approved in time, sent too late
	id, req := ask("a")
	b.want(200, "", "POST", "/api/approvals/"+id+"/approve", "")
	lapse(id)
	if s.asks("sol-laptop", "POST", "/api/keys/", req) == id {
		t.Error("used after it lapsed")
	}

	id, req = ask("b")
	b.want(200, `"status":"denied"`, "POST", "/api/approvals/"+id+"/deny", "")
	b.want(409, "", "POST", "/api/approvals/"+id+"/approve", "")
	s.wantDo(403, "sol denied this request", "sol-laptop", "POST", "/api/keys/", req)
	s.wantDo(200, `"status":"denied"`, "sol-laptop", "GET", "/api/approvals/"+id, "")

	// A body that reads two ways, and too many at once
	s.wantDo(400, `\"name\" twice`, "sol-laptop", "POST", "/api/keys/", `{"name":"harmless","name":"other"}`)
	for i := 0; ; i++ {
		code, text := s.do("sol-laptop", "POST", "/api/keys/", body("name", fmt.Sprint("n", i)))
		if code == 429 {
			break
		}
		if code != 403 || i > 10 {
			t.Fatalf("%d waiting: %d %s", i, code, text)
		}
	}

	// Made unattended, it doesn't wait; the owner is told
	b.want(200, `"unattended":true`, "PATCH", fmt.Sprintf("/api/keys/%d", keyID), `{"unattended":true}`)
	s.wantDo(201, "", "sol-laptop", "POST", "/api/keys/", `{"name":"by-ci"}`)
	var told int
	if s.db.QueryRow(`SELECT COUNT(*) FROM alerts WHERE kind = 'new-key' AND message LIKE '%no longer waits for approval%'`).Scan(&told); told != 1 {
		t.Errorf("%d alerts", told)
	}
	// That's sensitive itself
	b.wait()
	b.want(200, "", "PATCH", fmt.Sprintf("/api/keys/%d", keyID), `{"unattended":false}`)
	b.want(403, asks, "PATCH", fmt.Sprintf("/api/keys/%d", keyID), `{"unattended":true}`)

	// A key without an owner has nobody to ask
	loose, err := s.db.CreateAPIKey("loose", nil)
	if err != nil || !loose.Unattended {
		t.Fatal(loose, err)
	}
	b.want(400, "no owner", "PATCH", fmt.Sprintf("/api/keys/%d", loose.ID), `{"unattended":false}`)
}

// MCP returns the link, and the same call goes through once approved.
func TestApprovalOverMCP(t *testing.T) {
	s := newServer(t).administrator("tam")
	s.key("tam-agent")
	s.db.Exec(`UPDATE deployments SET status = ?`, database.DeploymentSucceeded)
	b := s.browser("203.0.113.171")
	b.login(200)
	deploy := func(path string) string {
		return `{"spec":{"app":"risky","environment":"production","node":"eu-1","image":"nginx","port":80,"volumes":["` + path + `:/x"],"env":{"B":"2","A":"1"}}}`
	}
	text, failed := s.tool("tam-agent", "deploy", deploy("/etc"))
	_, link, _ := strings.Cut(text, "http://example.com/#/approve/")
	id, _, _ := strings.Cut(link, "\n")
	if !failed || id == "" || !strings.Contains(text, "mounts the node's /etc") || !strings.Contains(text, "same arguments") {
		t.Fatal(text)
	}
	b.want(200, "", "POST", "/api/approvals/"+id+"/approve", "")
	if text, failed := s.tool("tam-agent", "deploy", deploy("/root")); !failed || !strings.Contains(text, "Nothing was done") {
		t.Error(text)
	}
	if text, failed := s.tool("tam-agent", "deploy", deploy("/etc")); failed {
		t.Error(text)
	}
	s.db.Exec(`UPDATE deployments SET status = ?`, database.DeploymentSucceeded)
	if text, failed := s.tool("tam-agent", "deploy", deploy("/etc")); !failed || !strings.Contains(text, "Nothing was done") {
		t.Error(text)
	}
}
