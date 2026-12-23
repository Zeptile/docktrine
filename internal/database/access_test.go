package database

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/access"
)

func TestTeamsGiveTheirMembersAccess(t *testing.T) {
	db, _ := openTestDB(t)
	db.CreateUser("root", "", as(access.RoleAdmin), nil, "test")

	team, err := db.CreateTeam("Shop-Devs", "The shop team")
	if err != nil || team.Name != "shop-devs" {
		t.Fatalf("team: %+v %v", team, err)
	}
	if _, err := db.CreateTeam("shop-devs", ""); !errors.Is(err, ErrTeamNameTaken) {
		t.Errorf("duplicate team: %v", err)
	}
	if _, err := db.AddGrant(nil, &team.ID, NewGrant{Role: "deployer", Scope: "app:shop"}, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AddGrant(nil, &team.ID, NewGrant{Role: "deployer", Scope: "app:shop"}, "test"); !errors.Is(err, ErrGrantExists) {
		t.Errorf("duplicate grant: %v", err)
	}

	u, _, err := db.CreateUser("ana", "", as(access.RoleViewer), []int64{team.ID}, "test")
	if err != nil {
		t.Fatal(err)
	}
	set, _ := db.UserAccess(u.ID)
	shop := access.Resource{App: "shop", Env: "production", Server: "local"}
	if !set.Can(access.AppsDeploy, shop) || set.Can(access.AppsDeploy, access.Resource{App: "blog", Env: "production"}) {
		t.Errorf("team grant not applied as expected: %+v", set)
	}
	if set.Grants[len(set.Grants)-1].Team != "shop-devs" && set.Grants[0].Team != "shop-devs" {
		t.Error("team grant not attributed to the team")
	}

	if _, err := db.RemoveTeamMember(team.ID, u.ID); err != nil {
		t.Fatal(err)
	}
	if set, _ := db.UserAccess(u.ID); set.Can(access.AppsDeploy, shop) {
		t.Error("left the team but kept its access")
	}
}

func TestCustomRoles(t *testing.T) {
	db, _ := openTestDB(t)

	if _, err := db.CreateRole("x", "", []access.Permission{"apps.fly"}); !errors.Is(err, ErrUnknownPerm) {
		t.Errorf("unknown permission: %v", err)
	}
	if _, err := db.CreateRole("x", "", nil); !errors.Is(err, ErrNoPermissions) {
		t.Errorf("empty role: %v", err)
	}
	r, err := db.CreateRole("Secret-Keeper", "Rotates secrets", []access.Permission{access.AppsView, access.SecretsWrite})
	if err != nil || r.Name != "secret-keeper" || len(r.Permissions) != 2 {
		t.Fatalf("role: %+v %v", r, err)
	}
	u, _, _ := db.CreateUser("sec", "", []NewGrant{{Role: "secret-keeper", Scope: "env:shop/production"}}, nil, "test")
	prod := access.Resource{App: "shop", Env: "production"}
	if set, _ := db.UserAccess(u.ID); !set.Can(access.SecretsWrite, prod) || set.Can(access.AppsDeploy, prod) {
		t.Error("custom role permissions wrong")
	}

	// Changing the role changes everyone who holds it
	if _, err := db.UpdateRole(r.ID, "secret-keeper", "", []access.Permission{access.AppsView}, "test"); err != nil {
		t.Fatal(err)
	}
	if set, _ := db.UserAccess(u.ID); set.Can(access.SecretsWrite, prod) {
		t.Error("removed permission still held")
	}
	if err := db.DeleteRole(r.ID); !errors.Is(err, ErrRoleInUse) {
		t.Errorf("deleting a granted role: %v", err)
	}

	roles, _ := db.ListRoles()
	if roles[0].Name != "viewer" || roles[2].Name != "admin" || !roles[2].Builtin {
		t.Errorf("built-ins first, in rank order: %+v", roles[:3])
	}
	if _, err := db.UpdateRole(roles[0].ID, "viewer", "", []access.Permission{access.UsersManage}, "test"); !errors.Is(err, ErrBuiltinRole) {
		t.Errorf("editing a built-in: %v", err)
	}
}

func TestOldRolesBecomeGrants(t *testing.T) {
	db, dir := openTestDB(t)
	// A database from before grants: users with a role, no grants yet
	db.Exec(`INSERT INTO users (username, role, password_hash) VALUES ('old-admin', 'admin', 'x'), ('old-dev', 'deployer', 'x')`)
	db.Exec(`DELETE FROM schema_flags`)
	db.Close()

	t.Setenv("CONFIG_PATH", dir)
	db, err := NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	admin, _ := db.GetUserByUsername("old-admin")
	dev, _ := db.GetUserByUsername("old-dev")
	if set, _ := db.UserAccess(admin.ID); !set.CanGlobally(access.UsersManage) {
		t.Error("old admin lost admin")
	}
	if set, _ := db.UserAccess(dev.ID); set.Summary() != access.RoleDeployer {
		t.Errorf("old deployer became %s", set.Summary())
	}
	// Runs once: removing a grant later doesn't bring it back
	grants, _ := db.ListGrants()
	db.Close()
	db2, _ := NewDatabaseConnection()
	defer db2.Close()
	again, _ := db2.ListGrants()
	if len(again) != len(grants) {
		t.Error("migration ran twice")
	}
}

func TestSuspendedUsersAreLockedOut(t *testing.T) {
	db, _ := openTestDB(t)
	db.CreateUser("root", "", as(access.RoleAdmin), nil, "test")
	u, token, _ := db.CreateUser("eve", "", as(access.RoleDeployer), nil, "test")
	db.AcceptInvite(token, "a long password")
	session, _ := db.CreateSession(u.ID, "laptop")

	if ok, err := db.SuspendUser(u.ID, "root", "left the company"); !ok || err != nil {
		t.Fatalf("suspend: %v %v", ok, err)
	}
	if s, _, _ := db.AuthenticateSession(session); s != nil {
		t.Error("a suspended user's session still works")
	}
	got, _ := db.GetUser(u.ID)
	if got.SuspendedAt == nil || got.SuspendReason != "left the company" || got.SuspendedBy != "root" {
		t.Errorf("suspension not recorded: %+v", got)
	}
	if set, _ := db.UserAccess(u.ID); set.Summary() != access.RoleDeployer {
		t.Error("suspension should keep grants")
	}
	db.ReinstateUser(u.ID)
	if got, _ := db.GetUser(u.ID); got.SuspendedAt != nil {
		t.Error("still suspended")
	}
}

func TestAuditChain(t *testing.T) {
	db, _ := openTestDB(t)
	id := int64(7)
	for i, action := range []string{"auth.login", "user.invite", "env.deploy"} {
		e := &AuditEvent{ActorID: &id, Actor: "ana", Via: "session", IP: "10.0.0.1", Action: action,
			Target: "env:shop/prod", Outcome: AuditOK, Status: 200, Detail: map[string]any{"n": i, "keys": []string{"A", "B"}}}
		if err := db.RecordAudit(e); err != nil {
			t.Fatal(err)
		}
	}
	if v, _ := db.VerifyAudit(); !v.OK || v.Checked != 3 {
		t.Fatalf("fresh chain: %+v", v)
	}

	events, _ := db.ListAudit(AuditFilter{Action: "user."})
	if len(events) != 1 || events[0].Action != "user.invite" {
		t.Errorf("category filter: %+v", events)
	}
	if events, _ := db.ListAudit(AuditFilter{Query: "SHOP"}); len(events) != 3 {
		t.Errorf("free text: %d", len(events))
	}

	db.Exec(`UPDATE audit_events SET actor = 'mallory' WHERE action = 'user.invite'`)
	if v, _ := db.VerifyAudit(); v.OK || v.BrokenAt == nil {
		t.Error("an edited event wasn't caught")
	}
	db.Exec(`UPDATE audit_events SET actor = 'ana' WHERE action = 'user.invite'`)
	db.Exec(`DELETE FROM audit_events WHERE action = 'user.invite'`)
	if v, _ := db.VerifyAudit(); v.OK {
		t.Error("a deleted event wasn't caught")
	}

	// Retention prunes from the start; the rest still verifies
	db2, _ := openTestDB(t)
	old := &AuditEvent{At: time.Now().AddDate(-2, 0, 0), Action: "auth.login", Outcome: AuditOK}
	db2.RecordAudit(old)
	db2.RecordAudit(&AuditEvent{Action: "auth.login", Outcome: AuditOK})
	db2.RecordAudit(&AuditEvent{Action: "auth.logout", Outcome: AuditOK})
	if n, _ := db2.PruneAudit(time.Now().AddDate(-1, 0, 0)); n != 1 {
		t.Errorf("pruned %d", n)
	}
	if v, _ := db2.VerifyAudit(); !v.OK || v.Checked != 2 {
		t.Errorf("after pruning: %+v", v)
	}
}

// Custom roles don't get permissions added later: the role says which ones,
// until it's saved again.
func TestNewPermissionsSinceARoleWasSaved(t *testing.T) {
	db, _ := openTestDB(t)
	role := func(name string, perms ...access.Permission) *Role {
		t.Helper()
		r, err := db.CreateRole(name, "", perms)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.NewPermissions) > 0 {
			t.Errorf("%s: new right after being made: %v", name, r.NewPermissions)
		}
		return r
	}
	now := func(id int64) []access.Permission {
		t.Helper()
		r, err := db.GetRole(id)
		if err != nil || r == nil {
			t.Fatal(r, err)
		}
		return r.NewPermissions
	}

	// A permission that didn't exist on the last save
	r := role("releases", access.AppsView)
	db.Exec(`UPDATE roles SET known_permissions = ? WHERE id = ?`, knownPermissions(access.NetworkRoute), r.ID)
	if got := now(r.ID); !slices.Equal(got, []access.Permission{access.NetworkRoute}) {
		t.Errorf("new: %v", got)
	}
	if u, _, err := db.CreateUser("rel", "", as("releases"), nil, "test"); err != nil {
		t.Fatal(err)
	} else if set, _ := db.UserAccess(u.ID); set.CanAnywhere(access.NetworkRoute) {
		t.Error("a new permission was granted")
	}
	if _, err := db.UpdateRole(r.ID, "releases", "", r.Permissions, "test"); err != nil {
		t.Fatal(err)
	}
	if got := now(r.ID); len(got) > 0 {
		t.Errorf("still new after saving without it: %v", got)
	}

	// Roles an older release saved: by when that was
	old := role("old", access.AppsView)
	edited := role("edited", access.AppsView)
	router := role("router", access.RoutesManage)
	db.Exec(`UPDATE roles SET known_permissions = '', created_at = '2026-12-10 12:00:00' WHERE id IN (?, ?, ?)`, old.ID, edited.ID, router.ID)
	if err := db.RecordAudit(&AuditEvent{At: time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC), Action: "role.update", Target: "role:edited", Outcome: AuditOK}); err != nil {
		t.Fatal(err)
	}
	if err := db.setupAccess(); err != nil {
		t.Fatal(err)
	}
	want := []access.Permission{access.AppsDeployHost, access.RoutesView, access.RoutesManage, access.NetworkRoute, access.NetworkView, access.NetworkManage, access.DocktrineUpdate}
	if got := now(old.ID); !slices.Equal(got, want) {
		t.Errorf("old: %v\nwant %v", got, want)
	}
	if got := now(edited.ID); !slices.Equal(got, []access.Permission{access.RoutesView}) {
		t.Errorf("changed after v0.3.0: %v", got)
	}
	// It comes with routes.manage, so it isn't missing
	if got := now(router.ID); slices.Contains(got, access.RoutesView) {
		t.Errorf("routes.view is new to a role that has it: %v", got)
	}
}
