package database

import (
	"testing"

	"github.com/Zeptile/docktrine/internal/manifest"
)

func profileOf(t *testing.T, db *DB, name string) string {
	t.Helper()
	e, err := db.GetEnvironment("shop", name)
	if err != nil || e == nil {
		t.Fatalf("%v %v", e, err)
	}
	return e.Security.Describe()
}

// An upgrade gives what's there Docker's settings, deployments and backups
// included.
func TestSecurityUpgrade(t *testing.T) {
	db, _ := openTestDB(t)
	spec := &manifest.Spec{App: "shop", Environment: "prod", Node: LocalServerName, Image: "nginx"}
	env, err := db.UpsertEnvironment(spec)
	if err != nil {
		t.Fatal(err)
	}
	dep, err := db.CreateDeployment(env, spec, "x")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ALTER TABLE environments DROP COLUMN security`); err != nil {
		t.Fatal(err)
	}
	if err := db.migrate(); err != nil {
		t.Fatal(err)
	}
	if got := profileOf(t, db, "prod"); got != "docker" {
		t.Errorf("environment: %s", got)
	}
	if dep.Spec.Security == nil || dep.Spec.Security.Profile != "docker" {
		t.Errorf("deployment: %+v", dep.Spec.Security)
	}
}

// The environment's profile is what docktrine.yaml last deployed with;
// deploys that failed, rollbacks and restores don't change it.
func TestEnvironmentSecurity(t *testing.T) {
	db, _ := openTestDB(t)
	deploy := func(s manifest.Security) (*Environment, *Deployment) {
		t.Helper()
		spec := &manifest.Spec{App: "shop", Environment: "prod", Node: LocalServerName, Image: "nginx", Security: &s}
		env, err := db.UpsertEnvironment(spec)
		if err != nil {
			t.Fatal(err)
		}
		dep, err := db.CreateDeployment(env, spec, "x")
		if err != nil {
			t.Fatal(err)
		}
		return env, dep
	}
	env, first := deploy(manifest.Security{Profile: "default"})
	if got := profileOf(t, db, "prod"); got != "default" {
		t.Fatalf("new: %s", got)
	}
	_, strict := deploy(manifest.Security{Profile: "strict", User: "101"})
	if got := profileOf(t, db, "prod"); got != "default" {
		t.Errorf("before it succeeded: %s", got)
	}
	if err := db.SetDeployedFile(env.ID, strict.ID); err != nil {
		t.Fatal(err)
	}
	if got := profileOf(t, db, "prod"); got != "strict, as user 101" {
		t.Errorf("deployed: %s", got)
	}
	if err := db.SetCurrentDeployment(env.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	if got := profileOf(t, db, "prod"); got != "strict, as user 101" {
		t.Errorf("rolled back: %s", got)
	}
}
