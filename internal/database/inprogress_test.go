package database

import (
	"testing"

	"github.com/Zeptile/docktrine/internal/manifest"
)

func TestInProgress(t *testing.T) {
	db, _ := openTestDB(t)
	spec := &manifest.Spec{App: "shop", Environment: "prod", Node: "local", Image: "nginx"}
	env, err := db.UpsertEnvironment(spec)
	if err != nil {
		t.Fatal(err)
	}
	if busy, err := db.InProgress(); err != nil || len(busy) != 0 {
		t.Fatalf("idle: %v %v", busy, err)
	}
	dep, err := db.CreateDeployment(env, spec, "ana")
	if err != nil {
		t.Fatal(err)
	}
	busy, err := db.InProgress()
	if err != nil || len(busy) != 1 || busy[0] != "shop/prod deploy #1" {
		t.Fatalf("deploying: %v %v", busy, err)
	}
	// Long cut short, by a crash say
	if _, err := db.Exec(`UPDATE deployments SET created_at = datetime('now', '-5 hours') WHERE id = ?`, dep.ID); err != nil {
		t.Fatal(err)
	}
	if busy, err := db.InProgress(); err != nil || len(busy) != 0 {
		t.Fatalf("stale deployment: %v %v", busy, err)
	}
	if _, err := db.CreateBackup(&Backup{App: "shop", Environment: "prod", Server: "local", Status: BackupRunning, Path: "x"}); err != nil {
		t.Fatal(err)
	}
	if busy, err := db.InProgress(); err != nil || len(busy) != 1 || busy[0] != "shop/prod backup #1" {
		t.Fatalf("backing up: %v %v", busy, err)
	}
}
