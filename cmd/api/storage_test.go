package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/storage/storagetest"
)

// Destinations and where backups go, as someone would set them up.
func TestStorage(t *testing.T) {
	s := newServer(t)
	s3 := storagetest.NewSecureS3(t)
	at := s3.Place("mine")
	body := func(more map[string]any) string {
		b := map[string]any{"name": "offsite", "address": at.Endpoint, "bucket": at.Bucket, "folder": at.Prefix, "ca_cert": at.CACert, "region": at.Region,
			"access_key": s3.Keys.AccessKey, "secret_key": s3.Keys.SecretKey}
		for k, v := range more {
			b[k] = v
		}
		text, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	const dest, everyone, shop = "/api/storage/destinations", "/api/storage/backups/places", "/api/apps/shop/production/backups"
	s.wantDo(400, "a name has lowercase letters", "admin", "POST", dest, body(map[string]any{"name": "Off Site"}))
	s.wantDo(400, "stands for each app's own node", "admin", "POST", dest, body(map[string]any{"name": "own-node"}))
	s.wantDo(400, "HTTPS", "admin", "POST", dest, body(map[string]any{"address": "http://192.0.2.1"}))
	s.wantDo(409, "", "admin", "POST", dest, body(map[string]any{"secret_key": "wrong"}))
	s.wantDo(201, `"state":"ok"`, "admin", "POST", dest, body(nil))
	s.wantDo(409, "already", "admin", "POST", dest, body(nil))
	// Nobody gets to see the keys, not even in the audit log
	for _, path := range []string{dest, "/api/audit"} {
		if _, text := s.do("admin", "GET", path, ""); strings.Contains(text, s3.Keys.SecretKey) || !strings.Contains(text, "offsite") {
			t.Errorf("%s: %s", path, text)
		}
	}

	// A node's disk takes that node too
	u, _, err := s.db.CreateUser("storer", "", []database.NewGrant{{Role: "storer", Scope: "*"}}, nil, "test")
	if err == nil {
		t.Fatal(u, "without its role")
	}
	if _, err := s.db.CreateRole("storer", "", []access.Permission{access.StorageManage}); err != nil {
		t.Fatal(err)
	}
	if u, _, err = s.db.CreateUser("storer", "", []database.NewGrant{{Role: "storer", Scope: "*"}}, nil, "test"); err != nil {
		t.Fatal(err)
	}
	unattended := true
	k, err := s.db.CreateLimitedAPIKey("storer", &u.ID, database.KeyLimits{Unattended: &unattended})
	if err != nil {
		t.Fatal(err)
	}
	s.keys["storer"] = k.Key
	s.wantDo(200, "offsite", "storer", "GET", dest, "")
	s.wantDo(403, "servers.manage", "storer", "POST", dest, `{"name": "disk", "kind": "node", "node": "eu-1"}`)
	s.wantDo(400, "on which node", "storer", "POST", dest, `{"name": "disk", "kind": "node"}`)
	s.wantDo(400, "kind is s3 or node", "storer", "POST", dest, `{"name": "disk", "kind": "tape"}`)

	s.wantDo(200, `"state":"ok"`, "storer", "POST", dest+"/offsite/check", "")
	s.wantDo(404, "no such destination", "storer", "POST", dest+"/nowhere/check", "")
	s.wantDo(400, "needs its access key", "storer", "PATCH", dest+"/offsite", `{"address": "https://192.0.2.1"}`)
	s.wantDo(400, "can't be changed", "storer", "PATCH", dest+"/offsite", `{"name": "other"}`)

	// Where everyone's go
	s.wantDo(400, "have to go somewhere", "storer", "PUT", everyone, `{"places": []}`)
	s.wantDo(400, "nowhere: there is no such destination", "storer", "PUT", everyone, `{"places": [{"destination": "nowhere"}]}`)
	s.wantDo(400, "say where", "storer", "PUT", everyone, `{"places": [{}]}`)
	s.wantDo(400, "same place twice", "storer", "PUT", everyone, `{"places": [{"destination": "offsite"}, {"destination": "offsite"}]}`)
	s.wantDo(200, `{"places":[{"destination":"own-node"},{"destination":"offsite","keep":10}]}`, "storer", "PUT", everyone,
		`{"places": [{"destination": "own-node"}, {"destination": "offsite", "keep": 10}]}`)
	s.wantDo(409, "new backups go to offsite", "storer", "DELETE", dest+"/offsite", "")

	// One app's
	s.wantDo(400, "isn't a time of day", "scoped", "PUT", shop+"/places", `{"daily_at": "3 am"}`)
	s.wantDo(400, "give places", "scoped", "PUT", shop+"/places", `{}`)
	s.wantDo(200, `"own_places":true`, "scoped", "PUT", shop+"/places", `{"places": [{"destination": "own-node"}], "daily_at": "03:00"}`)
	s.wantDo(200, `"destinations":["offsite"]`, "scoped", "GET", shop, "")
	s.wantDo(403, "", "scoped", "PUT", "/api/apps/blog/production/backups/places", `{"places": []}`)
	// Only the apps one can see
	states := func(who string) map[string]deploy.BackupState {
		t.Helper()
		_, text := s.do(who, "GET", "/api/storage/backups", "")
		var all struct{ Apps []deploy.BackupState }
		if err := json.Unmarshal([]byte(text), &all); err != nil {
			t.Fatal(text)
		}
		by := map[string]deploy.BackupState{}
		for _, a := range all.Apps {
			by[a.App+"/"+a.Environment] = a
		}
		return by
	}
	if _, err := s.db.CreateBackup(&database.Backup{App: "blog", Environment: "production", Server: "eu-1", Path: "/x"}); err != nil {
		t.Fatal(err)
	}
	if got := states("scoped"); len(got) != 1 || got["shop/production"].State != deploy.BackupsNone || got["shop/production"].DailyAt != "03:00" {
		t.Errorf("scoped sees %+v", got)
	}
	if got := states("viewer"); len(got) != 2 {
		t.Errorf("the viewer sees %+v", got)
	}
	s.wantDo(200, `"own_places":false`, "scoped", "PUT", shop+"/places", `{"places": []}`)
}

// A backup that isn't everywhere, and a daily one that wasn't taken, are told
// of once, and it's over when the next one is there.
func TestBackupAlerts(t *testing.T) {
	s := newServer(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	env, err := s.db.GetEnvironment("shop", "production")
	must(err)
	offsite := &database.StorageDestination{UID: database.NewUID(), Name: "offsite", Kind: database.DestinationS3, State: database.DestinationOK,
		Settings: json.RawMessage(`{}`), Provides: json.RawMessage(`{}`)}
	must(s.db.AddStorageDestination(offsite))
	must(s.db.SetDefaultBackupPlaces([]database.BackupPlace{{}, {Destination: offsite.UID}}))
	daily := "03:00"
	must(s.db.ChangeBackupPlan(env.ID, database.BackupPlanChange{DailyAt: &daily}))
	if _, err := s.db.Exec(`UPDATE environments SET backup_daily_since = ?, current_deployment_id = (SELECT MAX(id) FROM deployments WHERE environment_id = environments.id)`,
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	// After the daily one was due by more than two hours
	late := time.Date(now.Year(), now.Month(), now.Day(), 6, 0, 0, 0, time.UTC)
	open := func(when time.Time, want ...string) {
		t.Helper()
		must(s.handler.Watch(when))
		_, text := s.do("viewer", "GET", "/api/alerts", "")
		var all []database.Alert
		must(json.Unmarshal([]byte(text), &all))
		got := []string{}
		for _, a := range all {
			if a.Kind == database.AlertBackupFailed || a.Kind == database.AlertBackupLate {
				got = append(got, a.Kind+" "+a.Message)
			}
		}
		if len(got) != len(want) {
			t.Fatalf("open: %q, want %q", got, want)
		}
		for i := range want {
			if !strings.Contains(got[i], want[i]) {
				t.Errorf("%q doesn't say %q", got[i], want[i])
			}
		}
	}
	open(late, "backup-late shop/production is to be backed up every day at 03:00 UTC, and wasn't. It has none that can be restored")
	backup := func(end string) {
		t.Helper()
		b, err := s.db.CreateBackup(&database.Backup{App: "shop", Environment: "production", Server: "eu-1", Path: "/x"})
		must(err)
		if _, err := s.db.Exec(`UPDATE backups SET created_at = ? WHERE id = ?`, late.Add(-time.Hour), b.ID); err != nil {
			t.Fatal(err)
		}
		c := &database.BackupCopy{UID: database.NewUID(), BackupID: b.ID, DestinationID: offsite.ID}
		must(s.db.AddBackupCopy(c))
		must(s.db.FinishBackup(b.ID, database.BackupSucceeded, "", nil, nil))
		if end == database.CopyFailed {
			must(s.db.SetCopyFailed(c.UID, "no route", false))
		} else if end != "" {
			must(s.db.SetCopySucceeded(c.UID, nil))
		}
	}
	backup(database.CopyFailed)
	open(late, "backup-failed Backup #1 of shop/production isn't in offsite: no route. The newest that can be restored is from "+now.Format("2006-01-02")+" 05:00 UTC")
	// Not over while the next is on its way
	backup("")
	open(late, "backup-failed Backup #1")
	backup(database.CopySucceeded)
	open(late)
	open(late.AddDate(0, 0, 1), "backup-late")
	// Nobody waits for one that is off
	off := ""
	must(s.db.ChangeBackupPlan(env.ID, database.BackupPlanChange{DailyAt: &off}))
	open(late.AddDate(0, 0, 1))
}
