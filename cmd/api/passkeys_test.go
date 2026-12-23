package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
)

// device is a phone or security key that holds one passkey. What it gets
// wrong is set by the tests: a browser wouldn't let it.
type device struct {
	t       *testing.T
	key     *ecdsa.PrivateKey
	id      []byte
	handle  []byte
	rpID    string
	origin  string
	counter uint32
	// Didn't check a fingerprint or PIN
	unverified bool
}

var b64 = base64.RawURLEncoding

func newDevice(t *testing.T, origin string) *device {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	rand.Read(id)
	return &device{t: t, key: key, id: id, origin: origin}
}

type options struct {
	PublicKey struct {
		Challenge string
		RpID      string
		RP        struct{ ID string }
		User      struct{ ID string }
		AuthenticatorSelection,
		AllowCredentials,
		ExcludeCredentials json.RawMessage
		UserVerification string
	}
}

func (d *device) options(text string) (o options) {
	d.t.Helper()
	if err := json.Unmarshal([]byte(text), &o); err != nil || o.PublicKey.Challenge == "" {
		d.t.Fatalf("options: %s %v", text, err)
	}
	return o
}

func (d *device) clientData(kind, challenge string) []byte {
	out, _ := json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": d.origin, "crossOrigin": false})
	return out
}

func (d *device) authData(attested []byte) []byte {
	flags := byte(1)
	if !d.unverified {
		flags |= 4
	}
	if attested != nil {
		flags |= 64
	}
	sum := sha256.Sum256([]byte(d.rpID))
	out := append(sum[:], flags)
	out = binary.BigEndian.AppendUint32(out, d.counter)
	return append(out, attested...)
}

// create answers navigator.credentials.create.
func (d *device) create(text string) string {
	d.t.Helper()
	o := d.options(text)
	d.rpID = o.PublicKey.RP.ID
	d.handle, _ = b64.DecodeString(o.PublicKey.User.ID)
	public, err := webauthncbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1,
		-2: d.key.X.FillBytes(make([]byte, 32)), -3: d.key.Y.FillBytes(make([]byte, 32))})
	if err != nil {
		d.t.Fatal(err)
	}
	attested := make([]byte, 16)
	attested = binary.BigEndian.AppendUint16(attested, uint16(len(d.id)))
	attested = append(append(attested, d.id...), public...)
	object, err := webauthncbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": d.authData(attested)})
	if err != nil {
		d.t.Fatal(err)
	}
	return d.credential(map[string]any{
		"clientDataJSON":    b64.EncodeToString(d.clientData("webauthn.create", o.PublicKey.Challenge)),
		"attestationObject": b64.EncodeToString(object),
	})
}

// get answers navigator.credentials.get.
func (d *device) get(text string) string {
	d.t.Helper()
	o := d.options(text)
	if o.PublicKey.UserVerification != "required" {
		d.t.Errorf("user verification %q", o.PublicKey.UserVerification)
	}
	client := d.clientData("webauthn.get", o.PublicKey.Challenge)
	data := d.authData(nil)
	clientSum := sha256.Sum256(client)
	sum := sha256.Sum256(append(append([]byte{}, data...), clientSum[:]...))
	signature, err := ecdsa.SignASN1(rand.Reader, d.key, sum[:])
	if err != nil {
		d.t.Fatal(err)
	}
	return d.credential(map[string]any{
		"clientDataJSON":    b64.EncodeToString(client),
		"authenticatorData": b64.EncodeToString(data),
		"signature":         b64.EncodeToString(signature),
		"userHandle":        b64.EncodeToString(d.handle),
	})
}

func (d *device) credential(response map[string]any) string {
	id := b64.EncodeToString(d.id)
	// credProps is what password managers add unasked
	out, _ := json.Marshal(map[string]any{"id": id, "rawId": id, "type": "public-key", "response": response,
		"clientExtensionResults": map[string]any{"credProps": map[string]any{"rk": true}}})
	return string(out)
}

func with(credential string, kv ...string) string {
	return strings.TrimSuffix(body(kv...), "}") + map[bool]string{true: ",", false: ""}[len(kv) > 0] + `"credential":` + credential + "}"
}

// addPasskey adds one to the signed-in person's account.
func (b *browser) addPasskey(name string, confirm string) (*device, []string) {
	b.s.t.Helper()
	d := newDevice(b.s.t, "https://example.com")
	text := b.want(200, `"userVerification":"required"`, "POST", "/api/me/passkeys", confirm)
	return d, recovery(b.s.t, b.want(200, "recovery_codes", "POST", "/api/me/passkeys/confirm", with(d.create(text), "name", name)))
}

func recovery(t *testing.T, text string) []string {
	t.Helper()
	var codes struct {
		RecoveryCodes []string `json:"recovery_codes"`
	}
	if err := json.Unmarshal([]byte(text), &codes); err != nil {
		t.Fatal(err)
	}
	return codes.RecoveryCodes
}

func (b *browser) ask() string {
	b.s.t.Helper()
	return b.want(200, "challenge", "POST", "/api/auth/passkey/options", "")
}

func (b *browser) passkey(want int, has string, d *device) {
	b.s.t.Helper()
	b.want(want, has, "POST", "/api/auth/passkey", with(d.get(b.ask())))
}

func (b *browser) confirmWith(d *device) string {
	b.s.t.Helper()
	return `{"passkey":` + d.get(b.want(200, "challenge", "POST", "/api/me/passkeys/options", "")) + "}"
}

func TestPasskeySignsIn(t *testing.T) {
	s := newServer(t).person("eve")
	owner, other := s.browser("203.0.113.41"), s.browser("203.0.113.42")
	owner.login(200)
	other.login(200)
	owner.want(400, "Wrong password", "POST", "/api/me/passkeys", body("password", "nope"))
	laptop, codes := owner.addPasskey(" Laptop ", body("password", password))
	if len(codes) != database.RecoveryCodes || other.signedIn() || !owner.signedIn() {
		t.Errorf("%d recovery codes; other sessions should end, and only those", len(codes))
	}
	// A second one takes a passkey or a code, and brings no new codes
	owner.want(400, "use a passkey", "POST", "/api/me/passkeys", body("password", password, "code", "123456"))
	phone, more := owner.addPasskey("Phone", owner.confirmWith(laptop))
	if len(more) != 0 {
		t.Errorf("new recovery codes for the second: %v", more)
	}
	owner.want(200, `"name":"Laptop","hostname":"example.com"`, "GET", "/api/me", "")

	for _, d := range []*device{laptop, phone} {
		b := s.browser("203.0.113.43")
		b.passkey(200, `"username":"eve"`, d)
		if !b.signedIn() || b.cookies["docktrine_passkey"] != nil {
			t.Error("the passkey should have signed in")
		}
	}

	// The password alone isn't enough now, and a passkey or recovery code
	// is the second step
	b := s.browser("203.0.113.44")
	b.want(202, `"second_factor":true,"codes":false,"passkeys":true`, "POST", "/api/auth/login", body("username", "eve", "password", password))
	if b.signedIn() {
		t.Fatal("the password alone signed in")
	}
	b.want(409, "", "POST", "/api/auth/enrol/totp", "")
	b.want(409, "", "POST", "/api/auth/enrol/passkey", "")
	text := b.want(200, `"allowCredentials":[{`, "POST", "/api/auth/passkey/options", `{"pending":true}`)
	b.want(200, "", "POST", "/api/auth/passkey", with(laptop.get(text)))
	if !b.signedIn() || b.cookies["docktrine_signin"] != nil {
		t.Error("the second step should have signed in")
	}
	b.login(202)
	b.want(200, "", "POST", "/api/auth/code", body("code", codes[0]))

	// Not at another hostname, where browsers don't offer them
	moved := s.browser("203.0.113.45")
	moved.host = "new.example.org:8443"
	moved.want(202, `"passkeys":false,"passkey_hosts":["example.com"]`, "POST", "/api/auth/login", body("username", "eve", "password", password))
	moved.want(400, "no passkey for new.example.org", "POST", "/api/auth/passkey/options", `{"pending":true}`)
	moved.host = "192.0.2.1:3000"
	moved.want(400, "hostname", "POST", "/api/auth/passkey/options", "")
	moved.host = "[2001:db8::1]:3000"
	moved.want(400, "hostname", "POST", "/api/auth/passkey/options", "")

	// Removing: the last one makes the password enough again
	var me struct {
		SecondFactor database.SecondFactorState `json:"second_factor"`
	}
	json.Unmarshal([]byte(owner.want(200, "", "GET", "/api/me", "")), &me)
	remove := func(i int) string {
		return fmt.Sprintf("/api/me/passkeys/%d/remove", me.SecondFactor.Passkeys[i].ID)
	}
	owner.want(400, "", "POST", remove(0), body("password", password))
	owner.want(404, "", "POST", "/api/me/passkeys/999/remove", owner.confirmWith(laptop))
	owner.want(204, "", "POST", remove(0), owner.confirmWith(laptop))
	if b.signedIn() || !owner.signedIn() {
		t.Error("removing one should end the other sessions")
	}
	b.passkey(401, "isn't known", laptop)
	b.login(202)
	owner.want(204, "", "POST", remove(1), body("password", password, "code", codes[1]))
	b.login(200)
	if n := s.events(database.AlertFactorRemoved); n != 2 {
		t.Errorf("%d alerts about removing them, want 2", n)
	}
	var left int
	s.db.QueryRow(`SELECT COUNT(*) FROM recovery_codes`).Scan(&left)
	if left != 0 {
		t.Errorf("%d recovery codes left", left)
	}

	events, err := s.db.ListAudit(database.AuditFilter{Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range events {
		seen[fmt.Sprint(e.Action, " ", e.Actor, " ", e.Outcome, " ", e.Detail["passkey"])] = true
	}
	for _, want := range []string{"auth.login eve ok Laptop", "account.passkey_add eve ok Phone", "account.passkey_remove eve ok Laptop"} {
		if !seen[want] {
			t.Errorf("no %q in the audit log: %v", want, seen)
		}
	}
}

// What a browser or the network would have to be made to do.
func TestPasskeyRefusals(t *testing.T) {
	s := newServer(t).person("finn")
	owner := s.browser("203.0.113.51")
	owner.login(200)
	d, _ := owner.addPasskey("Key", body("password", password))
	other := s.server.person("gus")
	gus := other.browser("203.0.113.52")
	gus.login(200)
	theirs, _ := gus.addPasskey("Key", body("password", password))

	n := 60
	try := func(name string, want int, change func(d *device) (undo func())) {
		t.Helper()
		n++
		b := s.browser(fmt.Sprintf("203.0.113.%d", n))
		undo := change(d)
		b.passkey(want, "", d)
		undo()
		if b.signedIn() != (want == 200) {
			t.Errorf("%s: signed in: %v", name, b.signedIn())
		}
	}
	origin := func(o string) func(*device) func() {
		return func(d *device) func() { d.origin = o; return func() { d.origin = "https://example.com" } }
	}
	try("as it should be", 200, func(*device) func() { return func() {} })
	try("another port, which proxies may hide", 200, origin("https://example.com:8443"))
	try("a phishing site", 401, origin("https://example.net"))
	try("an app on a subdomain", 401, origin("https://app.example.com"))
	try("no HTTPS", 401, origin("http://example.com"))
	try("no fingerprint or PIN", 401, func(d *device) func() { d.unverified = true; return func() { d.unverified = false } })
	try("made for another site", 401, func(d *device) func() { d.rpID = "example.net"; return func() { d.rpID = "example.com" } })
	try("another key", 401, func(d *device) func() { k := d.key; d.key = theirs.key; return func() { d.key = k } })
	try("another person's handle", 401, func(d *device) func() { h := d.handle; d.handle = theirs.handle; return func() { d.handle = h } })
	try("a counter", 200, func(d *device) func() { d.counter = 5; return func() {} })
	try("a copy that's behind", 401, func(d *device) func() { d.counter = 4; return func() { d.counter = 0 } })
	d.counter = 6

	// An answer works once, only in the browser that asked, and in time
	b := s.browser("203.0.113.81")
	answer := with(d.get(b.ask()))
	cookie := b.cookies["docktrine_passkey"]
	s.browser("203.0.113.82").want(401, "too long", "POST", "/api/auth/passkey", answer)
	b.want(200, "", "POST", "/api/auth/passkey", answer)
	again := s.browser("203.0.113.83")
	again.cookies["docktrine_passkey"] = cookie
	again.want(401, "", "POST", "/api/auth/passkey", answer)
	// Without a counter only the challenge shows it's an old one
	answer = with(theirs.get(b.ask()))
	cookie = b.cookies["docktrine_passkey"]
	b.want(200, "gus", "POST", "/api/auth/passkey", answer)
	again.cookies["docktrine_passkey"] = cookie
	again.want(401, "already used", "POST", "/api/auth/passkey", answer)
	if again.signedIn() {
		t.Error("an answer worked twice")
	}

	// An answer to a sign-in doesn't confirm a change, nor someone else's
	d.counter++
	owner.want(400, "too long", "POST", "/api/me/recovery-codes", `{"passkey":`+d.get(owner.ask())+"}")
	owner.want(400, "wasn't accepted", "POST", "/api/me/recovery-codes", owner.confirmWith(theirs))
	d.counter++
	owner.want(200, "", "POST", "/api/me/recovery-codes", owner.confirmWith(d))
	// The second step after finn's password isn't gus's passkey
	step := s.browser("203.0.113.84")
	step.login(202)
	step.want(401, "", "POST", "/api/auth/passkey", with(theirs.get(step.want(200, "", "POST", "/api/auth/passkey/options", `{"pending":true}`))))

	// Adding: the same checks, and one passkey belongs to one person
	add := func(want int, has string, d *device) {
		t.Helper()
		text := gus.want(200, "excludeCredentials", "POST", "/api/me/passkeys", gus.confirmWith(theirs))
		gus.want(want, has, "POST", "/api/me/passkeys/confirm", with(d.create(text), "name", "New"))
	}
	add(400, "", newDevice(t, "https://app.example.com"))
	unverified := newDevice(t, "https://example.com")
	unverified.unverified = true
	add(400, "", unverified)
	stolen := newDevice(t, "https://example.com")
	stolen.id = d.id
	add(409, "already added", stolen)
	text := gus.want(200, "", "POST", "/api/me/passkeys", gus.confirmWith(theirs))
	gus.want(400, "name", "POST", "/api/me/passkeys/confirm", with(newDevice(t, "https://example.com").create(text), "name", " "))

	// Suspended, or with a password an admin reset
	if _, err := s.db.SuspendUser(s.id, "test", ""); err != nil {
		t.Fatal(err)
	}
	b = s.browser("203.0.113.85")
	d.counter++
	b.passkey(403, "suspended", d)
	s.db.ReinstateUser(s.id)
	token, err := s.db.ResetUserPassword(s.id)
	if err != nil {
		t.Fatal(err)
	}
	d.counter++
	b.passkey(403, "was reset", d)
	if b.signedIn() {
		t.Error("signed in without a password")
	}
	b.want(202, `"passkeys":true`, "POST", "/api/auth/invite/"+token, body("password", password))

	// reset-2fa removes passkeys too
	if err := resetSecondFactor(s.db, "finn"); err != nil {
		t.Fatal(err)
	}
	d.counter++
	b.passkey(401, "isn't known", d)
	b.login(200)

	// Wrong answers run out for the address, not for the person
	lost := s.browser("203.0.113.86")
	for range 10 {
		lost.passkey(401, "", d)
	}
	lost.passkey(429, "", theirs)
	s.browser("203.0.113.87").passkey(200, "gus", theirs)
}

func TestRequiredSecondFactor(t *testing.T) {
	s := newServer(t).person("hana")
	admin := s.browser("203.0.113.91")
	admin.login(200)
	admin.want(403, "", "PATCH", "/api/users/settings", `{"second_factor_required":true}`)
	if _, err := s.db.AddGrant(&s.id, nil, database.NewGrant{Role: "admin", Scope: "*"}, "test"); err != nil {
		t.Fatal(err)
	}
	// Not with a key, admin or not
	if code, text := s.do("admin", "PATCH", "/api/users/settings", `{"second_factor_required":true}`); code != 400 || !strings.Contains(text, "an API key can't") {
		t.Errorf("%d %s", code, text)
	}
	admin.want(200, "false", "GET", "/api/users/settings", "")
	admin.want(400, "", "PATCH", "/api/users/settings", `{}`)
	admin.want(200, "true", "PATCH", "/api/users/settings", `{"second_factor_required":true}`)
	if !admin.signedIn() {
		t.Error("sessions should go on")
	}

	// With codes
	b := s.browser("203.0.113.92")
	b.want(410, "", "POST", "/api/auth/enrol/totp", "")
	b.want(202, `"second_factor":false`, "POST", "/api/auth/login", body("username", "hana", "password", password))
	thief := s.browser("198.51.100.91")
	thief.login(202)
	if b.signedIn() {
		t.Fatal("signed in without a second factor")
	}
	b.want(401, "", "POST", "/api/auth/code", body("code", "123456"))
	b.want(400, "expired", "POST", "/api/auth/enrol/totp/confirm", body("code", "123456"))
	var setup struct{ Secret string }
	json.Unmarshal([]byte(b.want(200, "otpauth", "POST", "/api/auth/enrol/totp", "")), &setup)
	app := phone{s.server, setup.Secret}
	b.want(400, "Wrong code", "POST", "/api/auth/enrol/totp/confirm", body("code", app.wrong()))
	if b.signedIn() {
		t.Fatal("a wrong code signed in")
	}
	codes := recovery(t, b.want(200, "", "POST", "/api/auth/enrol/totp/confirm", body("code", app.same())))
	if !b.signedIn() || len(codes) != database.RecoveryCodes || admin.signedIn() {
		t.Error("should be signed in with recovery codes, and nowhere else")
	}
	// Someone else who had only the password is out
	thief.want(410, "", "POST", "/api/auth/enrol/passkey", "")
	b.want(409, "needs a second factor here", "POST", "/api/me/totp/off", body("password", password, "code", app.code()))
	b.want(200, `"enabled":true`, "GET", "/api/me", "")

	// With a passkey, from an invite
	_, token, err := s.db.CreateUser("ivo", "", nil, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	ivo := s.browser("203.0.113.93")
	ivo.want(202, `"second_factor":false`, "POST", "/api/auth/invite/"+token, body("password", password))
	d := newDevice(t, "https://example.com")
	text := ivo.want(200, "", "POST", "/api/auth/enrol/passkey", "")
	if got := recovery(t, ivo.want(200, "", "POST", "/api/auth/enrol/passkey/confirm", with(d.create(text), "name", "Phone"))); len(got) != database.RecoveryCodes || !ivo.signedIn() {
		t.Errorf("%v", got)
	}
	s.browser("203.0.113.94").passkey(200, "ivo", d)
	var id int64
	s.db.QueryRow(`SELECT id FROM passkeys`).Scan(&id)
	ivo.want(409, "", "POST", fmt.Sprintf("/api/me/passkeys/%d/remove", id), ivo.confirmWith(d))

	// The reset still works, and the next sign-in sets up a new one
	if err := resetSecondFactor(s.db, "ivo"); err != nil {
		t.Fatal(err)
	}
	ivo.want(202, `"second_factor":false`, "POST", "/api/auth/login", body("username", "ivo", "password", password))
	s.db.Exec(`UPDATE pending_sign_ins SET expires_at = ?`, time.Now().UTC().Add(-time.Second))
	ivo.want(410, "", "POST", "/api/auth/enrol/totp", "")

	before := s.events(database.AlertFactorRemoved)
	b.want(200, "false", "PATCH", "/api/users/settings", `{"second_factor_required":false}`)
	b.want(200, "false", "PATCH", "/api/users/settings", `{"second_factor_required":false}`)
	if n := s.events(database.AlertFactorRemoved) - before; n != 1 {
		t.Errorf("%d alerts about not requiring it any more", n)
	}
	ivo.want(200, "", "POST", "/api/auth/login", body("username", "ivo", "password", password))
}
