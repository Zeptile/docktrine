package main

import (
	"testing"

	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
)

// Restoring on another node is for who may do it there, and moving the app is
// a deploy on both.
func TestRestoreOnAnotherNodeNeedsAccessThere(t *testing.T) {
	s := newServer(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Nothing answers there, so what is allowed ends in a 409
	must(s.db.CreateServer(&database.Server{Name: "eu-2", Host: "tcp://127.0.0.1:1"}))
	if _, err := s.db.Exec(`UPDATE deployments SET status = '` + database.DeploymentSucceeded + `'`); err != nil {
		t.Fatal(err)
	}
	env, err := s.db.GetEnvironment("shop", "production")
	must(err)
	deps, err := s.db.ListDeployments(env.ID, 1)
	must(err)
	b, err := s.db.CreateBackup(&database.Backup{App: "shop", Environment: "production", Server: "eu-1",
		Path: "/var/lib/docktrine/backups/shop-production/20260101-000000", DeploymentID: &deps[0].ID, Spec: deps[0].Spec})
	must(err)
	must(s.db.FinishBackup(b.ID, database.BackupSucceeded, "", []database.BackupItem{}, nil))
	_, err = s.db.CreateRole("keeper", "", []access.Permission{access.BackupsManage})
	must(err)
	u, _, err := s.db.CreateUser("keeper", "", []database.NewGrant{{Role: "keeper", Scope: "*"}}, nil, "test")
	must(err)
	unattended := true
	k, err := s.db.CreateLimitedAPIKey("keeper", &u.ID, database.KeyLimits{Unattended: &unattended})
	must(err)
	s.keys["keeper"] = k.Key

	const path = "/api/apps/shop/production/backups/1/restore"
	s.wantDo(403, "backups.manage", "node", "POST", path, `{"node":"eu-2"}`)
	s.wantDo(403, "backups.manage", "node", "POST", path, `{"node":"eu-2","redeploy":true}`)
	// What that node asks of its apps holds here too
	s.wantDo(403, "below eu-2's minimum", "scoped", "POST", path, `{"node":"eu-2","redeploy":true}`)
	s.wantDo(409, "eu-2 can't be reached", "admin", "POST", path, `{"node":"eu-2","redeploy":true}`)
	s.wantDo(403, "apps.deploy", "keeper", "POST", path, `{"node":"eu-2","redeploy":true}`)
	s.wantDo(409, "eu-2 can't be reached", "keeper", "POST", path, `{"node":"eu-2"}`)
	s.wantDo(409, "eu-3", "admin", "POST", path, `{"node":"eu-3"}`)

	// It lives on the other node now: without a name that is where it goes
	if _, err := s.db.Exec(`UPDATE environments SET server = 'eu-2' WHERE id = ?`, env.ID); err != nil {
		t.Fatal(err)
	}
	s.wantDo(403, "", "node", "POST", path, `{}`)
	s.wantDo(409, "eu-2 can't be reached", "scoped", "POST", path, `{}`)
	s.wantDo(403, "apps.deploy", "keeper", "POST", path, `{"node":"eu-1","redeploy":true}`)
}
