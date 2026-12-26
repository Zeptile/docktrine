package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
)

// administrator is a person who may do everything.
func (s *server) administrator(name string) person {
	s.t.Helper()
	p := s.person(name)
	if _, err := s.db.AddGrant(&p.id, nil, database.NewGrant{Role: "admin", Scope: "*"}, "test"); err != nil {
		s.t.Fatal(err)
	}
	return p
}

const asks = `"confirm":true`

func TestSensitiveActionsAsk(t *testing.T) {
	s := newServer(t).administrator("jo")
	other := s.server.person("kai")
	b := s.browser("203.0.113.101")
	b.login(200)
	// Signing in is proof enough for a while
	team := b.want(201, `"id":`, "POST", "/api/teams/", `{"name":"crew"}`)
	b.want(201, "", "POST", "/api/teams/1/grants", `{"role":"viewer","scope":"*"}`)
	key := b.want(201, `"key":`, "POST", "/api/keys/", `{"name":"first"}`)
	var id int64
	if err := s.db.QueryRow(`SELECT id FROM api_keys WHERE name = 'first'`).Scan(&id); err != nil {
		t.Fatal(team, key, err)
	}
	role, err := s.db.CreateRole("helper", "", []access.Permission{access.AppsView})
	if err != nil {
		t.Fatal(err)
	}
	channel := s.server.alerting()
	s.server.quarantined("blog")
	user, keyPath := fmt.Sprintf("/api/users/%d", other.id), fmt.Sprintf("/api/keys/%d", id)

	sensitive := []struct{ method, path, body string }{
		{"POST", "/api/users/", `{"username":"new","grants":[{"role":"admin","scope":"*"}]}`},
		{"PATCH", "/api/users/settings", `{"second_factor_required":true}`},
		{"POST", user + "/reset", ""},
		{"POST", user + "/reinstate", ""},
		{"POST", user + "/grants", `{"role":"admin","scope":"*"}`},
		{"POST", "/api/teams/1/members", fmt.Sprintf(`{"user_id":%d}`, other.id)},
		{"POST", "/api/teams/1/grants", `{"role":"admin","scope":"*"}`},
		{"PUT", fmt.Sprintf("/api/roles/%d", role.ID), `{"name":"helper","permissions":["users.manage"]}`},
		{"POST", "/api/keys/", `{"name":"second"}`},
		{"PATCH", keyPath, `{"expires_in_days":0}`},
		{"PATCH", keyPath, `{"allowed_addresses":[]}`},
		{"GET", "/api/containers/shop-web/shell?server=eu-1", ""},
		{"POST", "/api/containers/create?server=eu-1", `{"image":"nginx","volumes":["/:/host"]}`},
		{"POST", "/api/import/portainer/apply", `{"plan_id":"x","items":[{"key":"a","mode":"redeploy"}]}`},
		{"PATCH", channel, `{"enabled":false}`},
		{"PATCH", channel, `{"min_severity":"critical"}`},
		{"DELETE", channel, ""},
		{"PUT", "/api/alerts/heartbeat", `{"every_minutes":60}`},
		{"DELETE", "/api/alerts/heartbeat", ""},
		{"POST", "/api/apps/blog/production/quarantine/lift", `{"how":"deploy"}`},
		{"POST", "/api/apps/blog/production/quarantine/lift", `{"how":"resume"}`},
		{"POST", "/api/me/totp", ""},
		{"POST", "/api/me/totp/off", ""},
		{"POST", "/api/me/recovery-codes", ""},
		{"POST", "/api/me/passkeys", ""},
		{"POST", "/api/me/passkeys/1/remove", ""},
	}
	state := func() (n string) {
		s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM users) || ' ' || (SELECT COUNT(*) FROM grants) || ' ' || (SELECT COUNT(*) FROM api_keys)
			|| ' ' || (SELECT COUNT(*) FROM team_members) || ' ' || (SELECT COUNT(*) FROM role_permissions) || ' ' || (SELECT COUNT(*) FROM totp)
			|| ' ' || (SELECT group_concat(enabled || min_severity) FROM alert_channels) || ' ' || (SELECT every_minutes FROM heartbeat)
			|| ' ' || (SELECT group_concat(state) FROM quarantines)
			|| ' ' || (SELECT expires_at FROM api_keys WHERE name = 'first')`).Scan(&n)
		return
	}
	b.wait()
	before := state()
	if before == "" {
		t.Fatal("no state")
	}
	for _, r := range sensitive {
		b.want(403, asks, r.method, r.path, r.body)
	}
	if after := state(); after != before {
		t.Errorf("refused, yet something changed: %s, was %s", after, before)
	}
	// Whoever may not do it hears that, and isn't asked for a password
	k := other.browser("203.0.113.102")
	k.login(200)
	k.wait()
	if _, text := k.do("POST", user+"/grants", `{"role":"admin","scope":"*"}`); !strings.Contains(text, "users.manage") || strings.Contains(text, asks) {
		t.Error(text)
	}
	if _, text := k.do("GET", "/api/containers/shop-web/shell?server=eu-1", ""); !strings.Contains(text, "containers.shell") || strings.Contains(text, asks) {
		t.Error(text)
	}
	// Everything else goes on, taking access away included
	b.want(200, "", "GET", "/api/users/", "")
	b.want(200, "", "PATCH", keyPath, `{"name":"renamed"}`)
	b.want(200, "", "POST", user+"/suspend", `{"reason":"test"}`)
	b.want(200, "", "DELETE", keyPath, "")

	// Wrong passwords don't count, a right one does, for this session only
	second := s.browser("203.0.113.103")
	second.login(200)
	second.wait()
	b.want(400, "Wrong password", "POST", "/api/me/confirm", body("password", "nope"))
	b.want(400, "Wrong password", "POST", "/api/me/confirm", "{}")
	b.want(403, asks, "POST", "/api/keys/", `{"name":"second"}`)
	b.want(200, "confirmed_until", "POST", "/api/me/confirm", body("password", password))
	b.want(201, "", "POST", "/api/keys/", `{"name":"second"}`)
	b.want(200, "", "POST", user+"/reinstate", "")
	// 426: past the check, and not a WebSocket
	b.want(426, "", "GET", "/api/containers/shop-web/shell?server=eu-1", "")
	second.want(403, asks, "POST", "/api/keys/", `{"name":"third"}`)

	// It lapses
	b.wait()
	b.want(403, asks, "POST", "/api/keys/", `{"name":"third"}`)

	// Unattended keys aren't asked, and can't confirm for a session
	if code, text := s.do("admin", "POST", "/api/keys/", `{"name":"by-key"}`); code != 201 {
		t.Errorf("%d %s", code, text)
	}
	if code, _ := s.do("admin", "POST", "/api/me/confirm", body("password", password)); code != 400 {
		t.Errorf("a key confirmed: %d", code)
	}

	events, err := s.db.ListAudit(database.AuditFilter{Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range events {
		seen[fmt.Sprint(e.Action, " ", e.Outcome, " ", e.Detail["for"])] = true
	}
	for _, want := range []string{"auth.confirm_asked ok grant.add", "auth.confirm_asked ok key.create", "auth.confirm_asked ok shell.container_open", "auth.confirm ok <nil>", "auth.confirm_failed failed <nil>"} {
		if !seen[want] {
			t.Errorf("no %q in the audit log: %v", want, seen)
		}
	}
	failed, err := s.db.FailedSignIns(time.Now().Add(-time.Hour))
	if err != nil || len(failed) != 1 || failed[0].Count != 2 || failed[0].Username != "jo" {
		t.Errorf("for the alert about guessing: %+v %v", failed, err)
	}
}

func TestConfirmLimits(t *testing.T) {
	s := newServer(t).person("lee")
	b := s.browser("203.0.113.111")
	b.login(200)
	for range 10 {
		b.want(400, "Wrong password", "POST", "/api/me/confirm", body("password", "nope"))
	}
	b.want(429, "Too many", "POST", "/api/me/confirm", body("password", password))

	// With a second factor the password alone doesn't confirm
	m := s.server.person("max")
	b = m.browser("203.0.113.112")
	b.login(200)
	p, codes := b.enrol("")
	b.wait()
	b.want(400, "Wrong code", "POST", "/api/me/confirm", body("password", password))
	b.want(400, "Wrong code", "POST", "/api/me/confirm", body("password", password, "code", p.wrong()))
	b.want(403, asks, "POST", "/api/keys/", `{"name":"max"}`)
	code := p.code()
	b.want(200, "", "POST", "/api/me/confirm", body("password", password, "code", code))
	b.want(400, "already used", "POST", "/api/me/confirm", body("password", password, "code", code))
	b.wait()
	b.want(200, "", "POST", "/api/me/confirm", body("password", password, "code", codes[0]))
	b.want(201, "", "POST", "/api/keys/", `{"name":"max"}`)
}

// A session from before the upgrade goes on, and confirms first.
func TestSessionsFromBeforeConfirm(t *testing.T) {
	s := newServer(t).person("nia")
	b := s.browser("203.0.113.121")
	b.login(200)
	if _, err := s.db.Exec(`ALTER TABLE sessions DROP COLUMN confirmed_at`); err != nil {
		t.Fatal(err)
	}
	// Opening it again upgrades it
	again, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
	if !b.signedIn() {
		t.Fatal("the upgrade ended a session")
	}
	b.want(403, asks, "POST", "/api/keys/", `{"name":"nia"}`)
	b.want(200, "", "POST", "/api/me/confirm", body("password", password))
	b.want(201, "", "POST", "/api/keys/", `{"name":"nia"}`)
}

func TestDeploysWithHostAccessAsk(t *testing.T) {
	s := newServer(t).administrator("oli")
	// The fixture's deployments never ran; they would count as in progress
	finish := func() { s.db.Exec(`UPDATE deployments SET status = ?`, database.DeploymentSucceeded) }
	finish()
	b := s.browser("203.0.113.131")
	b.login(200)
	b.wait()
	spec := func(app, rest string) string {
		return `{"app":"` + app + `","environment":"production","node":"eu-1",` + rest + `}`
	}
	socket := `"compose":"services: {web: {image: nginx, volumes: ['/var/run/docker.sock:/s']}}"`
	for name, c := range map[string]struct{ rest, why string }{
		"a host path":     {`"image":"nginx","port":80,"volumes":["/etc:/x"]`, "mounts the node's /etc"},
		"a setup command": {`"source":{"repo":"https://example.com/x.git"},"setup":{"command":"true"}`, "setup command"},
		"a compose file":  {socket, "docker.sock"},
		"through a value": {`"compose":"services: {web: {image: nginx, privileged: '${P}'}}","env":{"P":"true"}`, "privileged"},
		"can't be told":   {`"compose":"services: {web: {image: nginx, env_file: [missing.env]}}"`, "couldn't be told"},
	} {
		code, text := b.do("POST", "/api/deployments", spec("risky", c.rest))
		if code != 403 || !strings.Contains(text, asks) || !strings.Contains(text, c.why) {
			t.Errorf("%s: %d %s", name, code, text)
		}
	}
	if env, err := s.db.GetEnvironment("risky", "production"); env != nil || err != nil {
		t.Errorf("a refused deploy left %v %v", env, err)
	}
	// What stays in its own containers isn't asked about
	b.want(202, "", "POST", "/api/deployments", spec("plain", `"image":"nginx","port":80,"volumes":["data:/data"]`))
	b.want(202, "", "POST", "/api/deployments", spec("stack", `"compose":"services: {web: {image: nginx, volumes: ['d:/d']}}\nvolumes: {d: {}}"`))

	// The deploy itself found it: the next try asks
	env, err := s.db.GetEnvironment("shop", "production")
	if err != nil {
		t.Fatal(err)
	}
	s.db.Exec(`UPDATE deployments SET status = ?, message = 'confirm that it''s you first: …' WHERE environment_id = ?`, database.DeploymentFailed, env.ID)
	b.want(403, "the last deploy turned out to", "POST", "/api/deployments", spec("shop", `"image":"nginx","port":80`))

	// Someone who may not isn't asked, but told
	d := s.server.person("pia")
	if _, err := s.db.AddGrant(&d.id, nil, database.NewGrant{Role: "deployer", Scope: "*"}, "test"); err != nil {
		t.Fatal(err)
	}
	pia := d.browser("203.0.113.132")
	pia.login(200)
	pia.wait()
	if code, text := pia.do("POST", "/api/deployments", spec("other", `"image":"nginx","port":80,"volumes":["/etc:/x"]`)); code != 403 || !strings.Contains(text, "apps.deploy_host") || strings.Contains(text, asks) {
		t.Errorf("%d %s", code, text)
	}

	b.want(200, "", "POST", "/api/me/confirm", body("password", password))
	b.want(202, "", "POST", "/api/deployments", spec("risky", socket))
	// So does an unattended key, as before
	if code, text := s.do("admin", "POST", "/api/deployments", spec("keyed", socket)); code != 202 {
		t.Errorf("%d %s", code, text)
	}
}
