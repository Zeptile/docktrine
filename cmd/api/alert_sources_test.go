package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/handlers"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/alerts"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/lb/gateway"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/secrets"
	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/Zeptile/docktrine/internal/wgnet/hub"
)

// startSampling readies the sampler, without the "local" node: that's this
// machine's own Docker.
func (s *server) startSampling() *handlers.Handler {
	s.t.Helper()
	if _, err := s.db.Exec(`DELETE FROM servers WHERE name = ?`, database.LocalServerName); err != nil {
		s.t.Fatal(err)
	}
	s.handler.InitSampler()
	return s.handler
}

// received is what channels' listeners got: "change kind subject", by the
// path posted to.
type received struct {
	mu   sync.Mutex
	got  map[string][]string
	text map[string]string
}

// Every source, set off for real, arrives once at a local listener, however
// often it's looked at again.
func TestEverySourceArrivesOnce(t *testing.T) {
	s := newServer(t)
	r := &received{got: map[string][]string{}, text: map[string]string{}}
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var m struct{ Changes []database.AlertChange }
		if err := json.NewDecoder(req.Body).Decode(&m); err != nil {
			t.Error(err)
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, c := range m.Changes {
			line := c.Change + " " + c.Kind + " " + c.Subject
			r.got[req.URL.Path] = append(r.got[req.URL.Path], line)
			r.text[line] = c.Severity + ": " + c.Message
		}
	}))
	defer hook.Close()
	for name, filter := range map[string]string{
		"all": ``, "keys": `, "kinds": ["new-key"]`, "critical": `, "min_severity": "critical"`,
		"both": `, "kinds": ["new-key", "new-grant"], "min_severity": "warning"`,
	} {
		if code, text := s.do("admin", "POST", "/api/alerts/channels",
			`{"name": "`+name+`", "type": "webhook", "secrets": {"url": "`+hook.URL+`/`+name+`"}`+filter+`}`); code != 201 {
			t.Fatalf("%d %s", code, text)
		}
	}
	box, err := secrets.LoadBox(database.DataPath())
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		alerts.New(s.db, box.Decrypt, alerts.Senders(""), alerts.Options{Interval: 10 * time.Millisecond, Window: time.Millisecond}).Run(ctx)
	}()
	defer func() { stop(); <-done }()

	h := s.startSampling()
	look := func() {
		t.Helper()
		for range 3 {
			h.Sample(ctx)
			if err := h.Watch(time.Now()); err != nil {
				t.Fatal(err)
			}
			if err := h.WatchAudit(); err != nil {
				t.Fatal(err)
			}
		}
	}
	// arrives waits for exactly these at /all since the last call, in any
	// order, and that nothing follows them
	seen := 0
	arrives := func(want ...string) {
		t.Helper()
		look()
		slices.Sort(want)
		var got []string
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			r.mu.Lock()
			got = slices.Clone(r.got["/all"][seen:])
			r.mu.Unlock()
			if len(got) >= len(want) {
				break
			}
		}
		look()
		time.Sleep(150 * time.Millisecond)
		r.mu.Lock()
		got = slices.Clone(r.got["/all"][seen:])
		seen = len(r.got["/all"])
		r.mu.Unlock()
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("arrived:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
		}
	}
	says := func(line string, parts ...string) {
		t.Helper()
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, p := range parts {
			if !strings.Contains(r.text[line], p) {
				t.Errorf("%s says %q, without %q", line, r.text[line], p)
			}
		}
	}
	do := func(who, method, path, body string, want int) {
		t.Helper()
		if code, text := s.do(who, method, path, body); code != want {
			t.Fatalf("%s %s: %d %s", method, path, code, text)
		}
	}
	id := func(name string) int64 {
		u, err := s.db.GetUserByUsername(name)
		if err != nil || u == nil {
			t.Fatal(name, err)
		}
		return u.ID
	}

	// The fake eu-1 doesn't know /info, so it can't be reached
	// The first key, from before there were users, has no owner
	arrives("opened node-unreachable eu-1", "opened key-no-owner Default API key")
	says("opened key-no-owner Default API key", "warning: ", "docktrine keys assign")
	says("opened node-unreachable eu-1", "critical: ")

	// Grants: to a user, to a team, by joining one, and through a role
	do("admin", "POST", fmt.Sprintf("/api/users/%d/grants", id("viewer")), `{"role": "deployer", "scope": "app:shop"}`, 201)
	arrives("event new-grant viewer")
	says("event new-grant viewer", "info: ", "deployer on app:shop", "by admin")
	do("admin", "POST", "/api/users", `{"username": "dana", "grants": [{"role": "viewer", "scope": "*"}, {"role": "deployer", "scope": "app:blog"}]}`, 201)
	arrives("event new-grant dana")
	says("event new-grant dana", "viewer everywhere", "deployer on app:blog")
	do("admin", "POST", "/api/teams", `{"name": "ops"}`, 201)
	arrives()
	do("admin", "POST", "/api/teams/1/members", fmt.Sprintf(`{"user_id": %d}`, id("dana")), 200)
	arrives()
	do("admin", "POST", "/api/teams/1/grants", `{"role": "routes", "scope": "*"}`, 201)
	arrives("event new-grant team ops")
	do("admin", "POST", "/api/teams/1/members", fmt.Sprintf(`{"user_id": %d}`, id("looker")), 200)
	do("admin", "POST", "/api/teams/1/members", fmt.Sprintf(`{"user_id": %d}`, id("looker")), 200)
	arrives("event new-grant looker")
	says("event new-grant looker", "joined team ops", "routes everywhere")
	roles, err := s.db.ListRoles()
	if err != nil {
		t.Fatal(err)
	}
	routes := roles[slices.IndexFunc(roles, func(r database.Role) bool { return r.Name == "routes" })]
	do("admin", "PUT", fmt.Sprintf("/api/roles/%d", routes.ID), `{"name": "routes", "permissions": ["routes.manage", "secrets.write"]}`, 200)
	arrives("event new-grant role routes")
	says("event new-grant role routes", "secrets.write")
	do("admin", "PUT", fmt.Sprintf("/api/roles/%d", routes.ID), `{"name": "routes", "permissions": ["routes.manage"]}`, 200)
	arrives()

	// Admins: directly, and everyone with a role that's changed
	do("admin", "POST", fmt.Sprintf("/api/users/%d/grants", id("deployer")), `{"role": "admin", "scope": "*"}`, 201)
	arrives("event new-admin deployer")
	says("event new-admin deployer", "warning: ", "is an admin now", "by admin")
	do("admin", "PUT", fmt.Sprintf("/api/roles/%d", routes.ID), `{"name": "routes", "permissions": ["users.manage"]}`, 200)
	arrives("event new-admin dana", "event new-admin looker", "event new-admin routes", "event new-grant role routes")
	says("event new-admin dana", "manage everyone's access")

	// Keys: someone's own, and an admin's. A refused one says nothing
	do("viewer", "POST", "/api/keys", `{"name": "ci"}`, 201)
	arrives("event new-key ci")
	says("event new-key ci", "info: ", "viewer made")
	do("viewer", "POST", "/api/keys", `{"name": "ci"}`, 409)
	do("admin", "POST", "/api/keys", `{"name": "ci-admin"}`, 201)
	arrives("event new-key ci-admin")
	says("event new-key ci-admin", "warning: ", "an admin")

	// Renewing or opening one up is news too; limiting it isn't
	key := func(name string) int64 {
		t.Helper()
		keys, err := s.db.ListAPIKeys(nil)
		if err != nil {
			t.Fatal(err)
		}
		return keys[slices.IndexFunc(keys, func(k database.APIKey) bool { return k.Name == name })].ID
	}
	ci := fmt.Sprintf("/api/keys/%d", key("ci"))
	do("viewer", "PATCH", ci, `{"expires_in_days": 30, "allowed_addresses": ["203.0.113.0/24"]}`, 200)
	arrives()
	do("viewer", "PATCH", ci, `{"expires_in_days": 60, "allowed_addresses": ["203.0.113.7", "198.51.100.1"]}`, 200)
	arrives("event new-key ci")
	says("event new-key ci", "info: ", "viewer's API key was renewed until", "now works from 203.0.113.7, 198.51.100.1", "by viewer")
	do("viewer", "PATCH", ci, `{"allowed_addresses": ["203.0.113.7"]}`, 200)
	arrives()

	// Keys about to expire: once, also when the day comes, until renewed
	ends := func(in time.Duration) {
		t.Helper()
		if _, err := s.db.Exec(`UPDATE api_keys SET created_at = ?, expires_at = ? WHERE name = 'ci'`,
			time.Now().UTC().Add(-80*24*time.Hour), time.Now().UTC().Add(in)); err != nil {
			t.Fatal(err)
		}
	}
	ends(8 * 24 * time.Hour)
	arrives()
	ends(6*24*time.Hour + time.Hour)
	arrives("opened key-expiry ci")
	says("opened key-expiry ci", "warning: ", "viewer's API key ci expires in 6 days")
	for who, want := range map[string]bool{"viewer": true, "admin": true, "env": false} {
		if _, text := s.do(who, "GET", "/api/alerts", ""); strings.Contains(text, "key-expiry") != want {
			t.Errorf("%s: %s, want the alert: %v", who, text, want)
		}
	}
	ends(-time.Hour)
	arrives()
	do("viewer", "PATCH", ci, `{"expires_in_days": 90}`, 200)
	arrives("event new-key ci", "resolved key-expiry ci")
	// Made for a few days: it's meant to end
	do("viewer", "POST", "/api/keys", `{"name": "brief", "expires_in_days": 3}`, 201)
	arrives("event new-key brief")

	// Sign-ins: 4 are nothing, 5 are. What nobody is called isn't repeated:
	// it may be a password
	signIn := func(ip, name string, times int) {
		t.Helper()
		for range times {
			if err := s.db.RecordAudit(&database.AuditEvent{Actor: name, Via: "anonymous", IP: ip,
				Action: "auth.login_failed", Outcome: database.AuditDenied, Status: 401}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for range 5 {
		do("", "POST", "/api/auth/login", `{"username": "hunter2-typed-here", "password": "x"}`, 401)
	}
	signIn("203.0.113.5", "admin", 4)
	arrives("opened sign-in-failures 0.0.0.0")
	says("opened sign-in-failures 0.0.0.0", "warning: ", "5 failed sign-ins", "nobody has")
	r.mu.Lock()
	for line, text := range r.text {
		if strings.Contains(text, "hunter2") {
			t.Errorf("%s repeats a mistyped username: %s", line, text)
		}
	}
	r.mu.Unlock()
	// One user from many addresses, each below the limit
	for i := range 5 {
		signIn(fmt.Sprintf("198.51.100.%d", i), "admin", 4)
	}
	arrives("opened sign-in-failures user admin")
	// And many addresses: 20 alerts, and one for the rest
	want := []string{"opened sign-in-failures other addresses"}
	for i := range 23 {
		ip := fmt.Sprintf("192.0.2.%d", 100+i)
		signIn(ip, "nobody", 30-i)
		if i < 20 {
			want = append(want, "opened sign-in-failures "+ip)
		}
	}
	arrives(want...)

	// Backups: a failure, another of the same, and a good one
	backup := func(status, message string) {
		t.Helper()
		b, err := s.db.CreateBackup(&database.Backup{App: "shop", Environment: "production", Server: "eu-1", Path: "/b", Reason: "test"})
		if err != nil {
			t.Fatal(err)
		}
		if err := h.Watch(time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := s.db.FinishBackup(b.ID, status, message, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	backup(database.BackupFailed, "no space left on device")
	arrives("opened backup-failed shop/production")
	says("opened backup-failed shop/production", "warning: ", "no space left", "no good one")
	backup(database.BackupFailed, "no space left on device")
	arrives()
	backup(database.BackupSucceeded, "")
	arrives("resolved backup-failed shop/production")

	// The kinds that were there before
	existing := []string{gateway.AlertWAFBlocks, deploy.AlertImageCVE, gateway.AlertCertExpiry, hub.AlertMember}
	want = nil
	for _, kind := range existing {
		for range 2 {
			if err := s.db.OpenAlert(kind, "shop/production", database.AlertWarning, "test"); err != nil {
				t.Fatal(err)
			}
		}
		want = append(want, "opened "+kind+" shop/production")
	}
	arrives(want...)

	// Who sees them on their own dashboard
	for who, want := range map[string]string{"admin": "key-expiry key-no-owner node-unreachable sign-in-failures", "viewer": "key-expiry node-unreachable", "env": ""} {
		_, text := s.do(who, "GET", "/api/alerts?resolved=true", "")
		var list []database.Alert
		if err := json.Unmarshal([]byte(text), &list); err != nil {
			t.Fatal(err)
		}
		kinds := []string{}
		for _, a := range list {
			if slices.Contains(database.SourceAlertKinds, a.Kind) && !a.Event && a.Kind != database.AlertBackupFailed && !slices.Contains(kinds, a.Kind) {
				kinds = append(kinds, a.Kind)
			}
			if a.Event && who != "admin" {
				t.Errorf("%s sees %s", who, a.Kind)
			}
		}
		slices.Sort(kinds)
		if got := strings.Join(kinds, " "); got != want {
			t.Errorf("%s sees %q, want %q", who, got, want)
		}
	}

	// Last: the log stays broken
	if _, err := s.db.Exec(`UPDATE audit_events SET actor = 'someone else' WHERE id = 3`); err != nil {
		t.Fatal(err)
	}
	arrives("opened audit-chain audit log")
	says("opened audit-chain audit log", "critical: ", "#3", "edited")

	r.mu.Lock()
	defer r.mu.Unlock()
	for path, want := range map[string][]string{
		"/keys":     {"event new-key brief", "event new-key ci", "event new-key ci", "event new-key ci", "event new-key ci-admin"},
		"/critical": {"opened audit-chain audit log", "opened node-unreachable eu-1"},
		"/both":     {"event new-key ci-admin"},
	} {
		got := slices.Clone(r.got[path])
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s got %q, want %q", path, got, want)
		}
	}
}

// A node has to fail twice in a row; one that sleeps may; and a restart
// neither resolves nor repeats an open alert.
func TestNodeUnreachable(t *testing.T) {
	s := newServer(t)
	var up atomic.Bool
	up.Store(true)
	docker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up.Load() {
			panic(http.ErrAbortHandler)
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/info") {
			w.Write([]byte(`{}`))
			return
		}
		// Reachable, but can't be measured
		w.WriteHeader(500)
	}))
	defer docker.Close()
	for _, name := range []string{"n1", "laptop"} {
		if err := s.db.CreateServer(&database.Server{Name: name, Host: "tcp://" + strings.TrimPrefix(docker.URL, "http://")}); err != nil {
			t.Fatal(err)
		}
	}
	laptop, err := s.db.ResolveServer("laptop")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO network_members (kind, server_id, address, public_key, intermittent, status, created_at, updated_at)
		VALUES (?, ?, '10.88.0.30', 'k', 1, ?, ?, ?)`, wgnet.KindNode, laptop.ID, wgnet.StatusAsleep, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	h := s.startSampling()
	check := func(when string, sample, open bool) {
		t.Helper()
		if sample {
			h.Sample(context.Background())
		}
		list, err := s.db.ListAlerts(false, 0)
		if err != nil {
			t.Fatal(err)
		}
		got := false
		for _, a := range list {
			if a.Kind == database.AlertNodeUnreachable && a.Subject == "laptop" {
				t.Errorf("%s: an alert for a node that sleeps", when)
			}
			got = got || a.Kind == database.AlertNodeUnreachable && a.Subject == "n1"
		}
		if got != open {
			t.Errorf("%s: open is %v, want %v", when, got, open)
		}
	}
	check("can't be measured", true, false)
	check("can't be measured twice", true, false)
	up.Store(false)
	check("one failure", true, false)
	up.Store(true)
	check("back", true, false)
	up.Store(false)
	check("one failure again", true, false)
	check("two", true, true)
	h.InitSampler()
	check("one failure after a restart", true, true)
	check("two after a restart", true, true)
	up.Store(true)
	check("back at last", true, false)
}

// The default key is no news on a new install, but it is when Docktrine
// makes it again because every key was revoked.
func TestDefaultKeyIsAnnouncedOnlyLater(t *testing.T) {
	t.Setenv("CONFIG_PATH", t.TempDir())
	logger.Init()
	for _, want := range []int{0, 1} {
		db, err := database.NewDatabaseConnection()
		if err != nil {
			t.Fatal(err)
		}
		list, err := db.ListAlerts(true, 10)
		if err != nil || len(list) != want {
			t.Errorf("%+v %v, want %d", list, err, want)
		}
		if err := db.RecordAudit(&database.AuditEvent{Action: "key.revoke", Outcome: database.AuditOK}); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`DELETE FROM api_keys`); err != nil {
			t.Fatal(err)
		}
		db.Close()
	}
}

// An admin who gets more, an admin of one app and a refused grant make no
// new admin.
func TestNoNewAdminWithoutOne(t *testing.T) {
	s := newServer(t)
	count := func() (n int) {
		list, err := s.db.ListAlerts(true, 1000)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range list {
			if a.Kind == database.AlertNewAdmin {
				n++
			}
		}
		return n
	}
	before := count()
	admin, _ := s.db.GetUserByUsername("admin")
	// Already one
	if _, err := s.db.AddGrant(&admin.ID, nil, database.NewGrant{Role: access.RoleDeployer, Scope: "*"}, "test"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.db.CreateUser("other", "", []database.NewGrant{{Role: access.RoleAdmin, Scope: "app:shop"}}, nil, "test"); err != nil {
		t.Fatal(err)
	}
	if got := count(); got != before {
		t.Errorf("%d new admins", got-before)
	}
	// A grant that's refused leaves no event
	if _, err := s.db.AddGrant(&admin.ID, nil, database.NewGrant{Role: "typo", Scope: "*"}, "test"); err == nil {
		t.Error("an unknown role was granted")
	}
	list, _ := s.db.ListAlerts(true, 1000)
	for _, a := range list {
		if strings.Contains(a.Message, "typo") {
			t.Errorf("%+v", a)
		}
	}
}
