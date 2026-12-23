package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/totp"
)

const password = "correct horse battery"

// browser keeps cookies by path, as a real one does.
type browser struct {
	s       person
	address string
	// example.com when empty
	host    string
	cookies map[string]*http.Cookie
}

func (s person) browser(address string) *browser {
	return &browser{s: s, address: address, cookies: map[string]*http.Cookie{}}
}

func (b *browser) do(method, path, body string) (int, string) {
	b.s.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Docktrine-Client", "web")
	req.Header.Set("X-Forwarded-For", b.address)
	if b.host != "" {
		req.Host = b.host
	}
	for _, c := range b.cookies {
		if strings.HasPrefix(path, c.Path) {
			req.AddCookie(c)
		}
	}
	res, err := b.s.app.Test(req, -1)
	if err != nil {
		b.s.t.Fatal(err)
	}
	defer res.Body.Close()
	for _, c := range res.Cookies() {
		if c.Value == "" || !c.Expires.IsZero() && c.Expires.Before(time.Now()) {
			delete(b.cookies, c.Name)
			continue
		}
		if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
			b.s.t.Errorf("cookie %s: %+v", c.Name, c)
		}
		b.cookies[c.Name] = c
	}
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(data)
}

func (b *browser) want(code int, has, method, path, body string) string {
	b.s.t.Helper()
	got, text := b.do(method, path, body)
	if got != code || !strings.Contains(text, has) {
		b.s.t.Fatalf("%s %s: %d %s, want %d with %q", method, path, got, text, code, has)
	}
	return text
}

func (b *browser) signedIn() bool {
	code, _ := b.do("GET", "/api/me", "")
	return code == 200
}

func (b *browser) login(want int) {
	b.s.t.Helper()
	b.want(want, "", "POST", "/api/auth/login", body("username", b.s.name, "password", password))
}

// person signs in with a password. Each test has its own: the limiter
// remembers their tries.
type person struct {
	*server
	name string
	id   int64
}

func (s *server) person(name string) person {
	s.t.Helper()
	u, token, err := s.db.CreateUser(name, "", nil, nil, "test")
	if err != nil {
		s.t.Fatal(err)
	}
	if _, err := s.db.AcceptInvite(token, password); err != nil {
		s.t.Fatal(err)
	}
	return person{s, name, u.ID}
}

// phone is an authenticator app. Each code it gives is a new one: the test
// doesn't wait for the clock, it forgets that earlier ones were used.
type phone struct {
	s      *server
	secret string
}

func (p phone) code() string {
	p.s.t.Helper()
	if _, err := p.s.db.Exec(`UPDATE totp SET last_step = 0`); err != nil {
		p.s.t.Fatal(err)
	}
	return p.same()
}

func (p phone) same() string {
	p.s.t.Helper()
	code, err := totp.Code(p.secret, totp.Step(time.Now()))
	if err != nil {
		p.s.t.Fatal(err)
	}
	return code
}

func (p phone) wrong() string {
	if p.same()[0] == '9' {
		return "0" + p.same()[1:]
	}
	return "9" + p.same()[1:]
}

func body(kv ...string) string {
	m := map[string]string{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	out, _ := json.Marshal(m)
	return string(out)
}

// wait lets this session's last confirmation lapse.
func (b *browser) wait() {
	b.s.t.Helper()
	session, _, err := b.s.db.AuthenticateSession(b.cookies["docktrine_session"].Value)
	if err != nil || session == nil {
		b.s.t.Fatal(session, err)
	}
	if _, err := b.s.db.Exec(`UPDATE sessions SET confirmed_at = ? WHERE id = ?`,
		time.Now().UTC().Add(-database.ConfirmationLifetime), session.ID); err != nil {
		b.s.t.Fatal(err)
	}
}

// confirming posts to a path that asks to confirm first, confirms with who,
// and posts again. want and has are about the last answer: the confirmation
// when that's refused.
func (b *browser) confirming(want int, has, path, who string) string {
	b.s.t.Helper()
	b.wait()
	b.want(403, `"confirm":true`, "POST", path, "")
	code, text := b.do("POST", "/api/me/confirm", who)
	if code == 200 {
		code, text = b.do("POST", path, "")
	}
	if code != want || !strings.Contains(text, has) {
		b.s.t.Fatalf("%s after confirming: %d %s, want %d with %q", path, code, text, want, has)
	}
	return text
}

// enrol turns on authenticator codes for the browser's user.
func (b *browser) enrol(code string) (phone, []string) {
	b.s.t.Helper()
	var setup struct{ Secret, URI string }
	json.Unmarshal([]byte(b.confirming(200, "otpauth://totp/", "/api/me/totp", body("password", password, "code", code))), &setup)
	if !strings.Contains(setup.URI, "secret="+setup.Secret) {
		b.s.t.Fatalf("%+v", setup)
	}
	p := phone{b.s.server, setup.Secret}
	b.want(400, "Wrong code", "POST", "/api/me/totp/confirm", body("code", p.wrong()))
	var codes struct {
		RecoveryCodes []string `json:"recovery_codes"`
	}
	json.Unmarshal([]byte(b.want(200, "recovery_codes", "POST", "/api/me/totp/confirm", body("code", p.same()))), &codes)
	if len(codes.RecoveryCodes) != database.RecoveryCodes {
		b.s.t.Fatalf("%d recovery codes", len(codes.RecoveryCodes))
	}
	return p, codes.RecoveryCodes
}

func TestPasswordAloneGetsNoSession(t *testing.T) {
	s := newServer(t).person("ana")
	id := s.id
	owner, other := s.browser("203.0.113.1"), s.browser("203.0.113.2")
	// As before without a second factor
	owner.login(200)
	other.login(200)
	owner.confirming(400, "Wrong password", "/api/me/totp", body("password", "not the password"))
	p, _ := owner.enrol("")
	owner.want(200, `"second_factor":{"enabled":true`, "GET", "/api/me", "")
	if !owner.signedIn() || other.signedIn() {
		t.Error("turning it on should end the other sessions, and only those")
	}
	// The secret isn't in the database as it is
	var stored []byte
	if err := s.db.QueryRow(`SELECT secret FROM totp WHERE user_id = ?`, id).Scan(&stored); err != nil || strings.Contains(string(stored), p.secret) {
		t.Errorf("stored as %q %v", stored, err)
	}

	thief := s.browser("198.51.100.1")
	thief.login(202)
	pending := thief.cookies["docktrine_signin"]
	if pending == nil || thief.cookies["docktrine_session"] != nil || thief.signedIn() {
		t.Fatalf("the password alone: %v", thief.cookies)
	}
	// Nor is what they got a session under another name
	req := httptest.NewRequest("GET", "/api/me", nil)
	req.AddCookie(&http.Cookie{Name: "docktrine_session", Value: pending.Value})
	if res, _ := s.app.Test(req, -1); res.StatusCode != 401 {
		t.Errorf("a pending sign-in as a session: %d", res.StatusCode)
	}
	thief.want(401, "Wrong code", "POST", "/api/auth/code", body("code", p.wrong()))
	thief.want(401, "Wrong code", "POST", "/api/auth/code", body("code", ""))
	if thief.signedIn() {
		t.Error("a wrong code signed in")
	}
	// Setting up, and guessing at it, isn't open to them either
	thief.want(401, "", "POST", "/api/me/totp", body("password", password))

	// The owner, on another device
	device := s.browser("203.0.113.3")
	device.login(202)
	code := p.code()
	device.want(200, `"username":"ana"`, "POST", "/api/auth/code", body("code", code[:3]+" "+code[3:]))
	if !device.signedIn() || device.cookies["docktrine_signin"] != nil {
		t.Error("the code should have signed in")
	}
	// The same code, seen over their shoulder
	thief.want(401, "already used", "POST", "/api/auth/code", body("code", code))
	// And the one before it
	before, _ := totp.Code(p.secret, totp.Step(time.Now())-1)
	thief.want(401, "", "POST", "/api/auth/code", body("code", before))
	if thief.signedIn() {
		t.Error("a used code signed in")
	}

	// A pending sign-in works once, and not after it's cancelled, expired
	// or the password changed
	device.cookies["docktrine_signin"] = pending
	device.want(204, "", "DELETE", "/api/auth/code", "")
	thief.want(410, "password again", "POST", "/api/auth/code", body("code", p.code()))
	thief.login(202)
	s.db.Exec(`UPDATE pending_sign_ins SET expires_at = ?`, time.Now().UTC().Add(-time.Second))
	thief.want(410, "", "POST", "/api/auth/code", body("code", p.code()))
	thief.login(202)
	owner.want(204, "", "PUT", "/api/me/password", body("current", password, "new", password))
	thief.want(410, "", "POST", "/api/auth/code", body("code", p.code()))
	thief.login(202)
	if _, err := s.db.SuspendUser(id, "test", ""); err != nil {
		t.Fatal(err)
	}
	thief.want(410, "", "POST", "/api/auth/code", body("code", p.code()))
	if _, err := s.db.ReinstateUser(id); err != nil {
		t.Fatal(err)
	}

	// An invite chooses a password: it doesn't skip the code
	token, err := s.db.ResetUserPassword(id)
	if err != nil {
		t.Fatal(err)
	}
	thief.want(202, `"second_factor":true`, "POST", "/api/auth/invite/"+token, body("password", password))
	if thief.signedIn() {
		t.Error("an invite skipped the code")
	}
	thief.want(200, "", "POST", "/api/auth/code", body("code", p.code()))

	// What the log says
	events, err := s.db.ListAudit(database.AuditFilter{Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range events {
		seen[e.Action+" "+e.Outcome] = true
		for _, v := range e.Detail {
			if s, ok := v.(string); ok && (strings.Contains(s, p.secret) || s == code) {
				t.Errorf("%s has a secret: %v", e.Action, e.Detail)
			}
		}
	}
	for _, want := range []string{"auth.code_asked ok", "auth.login ok", "auth.login_failed denied", "account.totp_start ok", "account.totp_on ok"} {
		if !seen[want] {
			t.Errorf("no %q in the audit log: %v", want, seen)
		}
	}
}

func TestRecoveryCodes(t *testing.T) {
	s := newServer(t).person("ben")
	owner := s.browser("203.0.113.11")
	owner.login(200)
	owner.confirming(400, "Set up a second factor first", "/api/me/recovery-codes", body("password", password))
	p, codes := owner.enrol("")

	lost := s.browser("203.0.113.12")
	lost.login(202)
	lost.want(200, "", "POST", "/api/auth/code", body("code", " "+strings.ToUpper(codes[0])))
	lost.want(200, `"recovery_codes_left":9`, "GET", "/api/me", "")
	lost.login(202)
	lost.want(401, "already used", "POST", "/api/auth/code", body("code", codes[0]))
	lost.want(401, "", "POST", "/api/auth/code", body("code", "aaaa-aaaa-aaaa-aaaa"))

	// New ones, and moving to another app, need the password and a code
	owner.confirming(400, "", "/api/me/recovery-codes", body("password", password))
	owner.confirming(400, "Wrong password", "/api/me/recovery-codes", body("password", "x", "code", p.code()))
	var fresh struct {
		RecoveryCodes []string `json:"recovery_codes"`
	}
	json.Unmarshal([]byte(owner.confirming(200, "", "/api/me/recovery-codes", body("password", password, "code", p.code()))), &fresh)
	if len(fresh.RecoveryCodes) != 10 || slices.Contains(fresh.RecoveryCodes, codes[1]) {
		t.Fatalf("%v", fresh)
	}
	lost.login(202)
	lost.want(401, "", "POST", "/api/auth/code", body("code", codes[1]))

	owner.confirming(400, "", "/api/me/totp", body("password", password))
	// Until the new app is confirmed, the old one keeps working
	owner.confirming(200, "", "/api/me/totp", body("password", password, "code", p.code()))
	lost.want(200, "", "POST", "/api/auth/code", body("code", p.code()))
	moved, _ := owner.enrol(fresh.RecoveryCodes[1])
	if lost.signedIn() || !owner.signedIn() {
		t.Error("moving to another app should end the other sessions")
	}
	lost.login(202)
	lost.want(401, "", "POST", "/api/auth/code", body("code", p.code()))
	lost.want(401, "", "POST", "/api/auth/code", body("code", fresh.RecoveryCodes[2]))
	lost.want(200, "", "POST", "/api/auth/code", body("code", moved.code()))

	owner.confirming(400, "", "/api/me/totp/off", body("password", password))
	owner.confirming(204, "", "/api/me/totp/off", body("password", password, "code", moved.code()))
	if lost.signedIn() || !owner.signedIn() {
		t.Error("turning it off should end the other sessions")
	}
	lost.login(200)
	if n := s.events(database.AlertFactorRemoved); n != 1 {
		t.Errorf("%d alerts about turning it off", n)
	}
}

func (s *server) events(kind string) (n int) {
	s.t.Helper()
	list, err := s.db.ListAlerts(true, 1000)
	if err != nil {
		s.t.Fatal(err)
	}
	for _, a := range list {
		if a.Kind == kind {
			n++
		}
	}
	return n
}

func TestSignInLimiterCoversCodes(t *testing.T) {
	s := newServer(t).person("cleo")
	owner := s.browser("203.0.113.21")
	owner.login(200)
	p, codes := owner.enrol("")

	// Each from an address of its own, as someone with many would. The
	// wrong code during enrolment counts too
	blocked := 0
	for i := range 12 {
		b := s.browser(fmt.Sprintf("192.0.2.%d", i))
		b.login(202)
		if code, _ := b.do("POST", "/api/auth/code", body("code", p.wrong())); code == 429 {
			blocked++
		} else if code != 401 {
			t.Fatal(code)
		}
	}
	if blocked != 3 {
		t.Errorf("%d of 12 tries blocked, want 3", blocked)
	}
	// Then not even the right one works, but a recovery code does: whoever
	// has the password can't lock its owner out
	device := s.browser("203.0.113.22")
	device.login(202)
	device.want(429, "Too many", "POST", "/api/auth/code", body("code", p.code()))
	device.want(200, "", "POST", "/api/auth/code", body("code", codes[0]))

	// One address runs out over every account, passwords and codes alike,
	// and right passwords in between don't help
	one := s.browser("203.0.113.23")
	for range 10 {
		one.login(202)
		one.want(401, "", "POST", "/api/auth/code", body("code", "aaaa-aaaa-aaaa-aaaa"))
	}
	one.want(429, "", "POST", "/api/auth/code", body("code", codes[1]))
	one.login(429)

	failed, err := s.db.FailedSignIns(time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range failed {
		n += f.Count
	}
	// 12 above, 1 and 10 and 2 here
	if n != 25 {
		t.Errorf("%d failed sign-ins counted for the alert, want 25: %+v", n, failed)
	}
}

func TestResetSecondFactor(t *testing.T) {
	s := newServer(t).person("dora")
	id := s.id
	owner := s.browser("203.0.113.31")
	owner.login(200)
	if err := resetSecondFactor(s.db, "dora"); err == nil || !strings.Contains(err.Error(), "nothing changed") || !owner.signedIn() {
		t.Errorf("nothing to reset: %v", err)
	}
	owner.enrol("")
	waiting := s.browser("203.0.113.32")
	waiting.login(202)
	if err := resetSecondFactor(s.db, "nobody"); err == nil {
		t.Error("reset nobody")
	}
	if err := resetSecondFactor(s.db, "dora"); err != nil {
		t.Fatal(err)
	}
	if owner.signedIn() {
		t.Error("the reset left a session")
	}
	waiting.want(410, "", "POST", "/api/auth/code", body("code", "123456"))
	owner.login(200)
	if n := s.events(database.AlertFactorRemoved); n != 1 {
		t.Errorf("%d alerts", n)
	}
	events, err := s.db.ListAudit(database.AuditFilter{Action: "user.reset_factors", Limit: 10})
	if err != nil || len(events) != 1 || events[0].Target != "user:dora" || events[0].Actor != "command line" {
		t.Errorf("%+v %v", events, err)
	}
	// Nothing is left behind, also by someone who's removed
	owner.enrol("")
	waiting.login(202)
	if _, err := s.db.DeleteUser(id); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM totp) + (SELECT COUNT(*) FROM recovery_codes) + (SELECT COUNT(*) FROM pending_sign_ins)`).Scan(&rows); err != nil || rows != 0 {
		t.Errorf("%d rows left, %v", rows, err)
	}
}

// A key that leaked can't change how its owner signs in.
func TestKeysCannotChangeSecondFactor(t *testing.T) {
	s := newServer(t)
	for _, path := range []string{"confirm", "totp", "totp/confirm", "totp/off", "recovery-codes"} {
		if code, text := s.do("viewer", "POST", "/api/me/"+path, body("password", password)); code != 400 || !strings.Contains(text, "an API key can't") {
			t.Errorf("%s: %d %s", path, code, text)
		}
	}
	if code, text := s.do("viewer", "GET", "/api/me", ""); code != 200 || !strings.Contains(text, `"second_factor":{"enabled":false`) {
		t.Errorf("%d %s", code, text)
	}
}
