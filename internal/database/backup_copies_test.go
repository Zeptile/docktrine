package database

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/manifest"
)

func TestBackupPlaces(t *testing.T) {
	db, _ := openTestDB(t)
	env, err := db.UpsertEnvironment(&manifest.Spec{App: "shop", Environment: "prod", Node: "local", Image: "x"})
	if err != nil {
		t.Fatal(err)
	}
	dest := &StorageDestination{UID: NewUID(), Name: "offsite", Kind: DestinationS3, State: DestinationOK, Settings: json.RawMessage("{}"), Provides: json.RawMessage("{}")}
	leaving := &StorageDestination{UID: NewUID(), Name: "leaving", Kind: DestinationS3, State: DestinationRemoving, Settings: json.RawMessage("{}"), Provides: json.RawMessage("{}")}
	for _, d := range []*StorageDestination{dest, leaving} {
		if err := db.AddStorageDestination(d); err != nil {
			t.Fatal(err)
		}
	}
	want := func(places ...BackupPlace) {
		t.Helper()
		got, err := db.BackupPlaces("shop", "prod")
		if err != nil || !reflect.DeepEqual(got, places) {
			t.Errorf("they go to %+v (%v), want %+v", got, err, places)
		}
	}
	// As before there were destinations
	want(BackupPlace{})
	everyone := []BackupPlace{{}, {Destination: dest.UID, Keep: 3, KeepDays: 30}}
	if err := db.SetDefaultBackupPlaces(everyone); err != nil {
		t.Fatal(err)
	}
	want(everyone...)
	own := BackupPlace{Destination: dest.UID}
	if err := db.SetBackupPlaces(env.ID, []BackupPlace{own}); err != nil {
		t.Fatal(err)
	}
	want(own)
	// A deploy leaves it alone
	if _, err := db.UpsertEnvironment(&manifest.Spec{App: "shop", Environment: "prod", Node: "local", Image: "y"}); err != nil {
		t.Fatal(err)
	}
	want(own)
	for what, bad := range map[string][]BackupPlace{
		"twice":       {own, own},
		"unknown":     {{Destination: NewUID()}},
		"leaving":     {{Destination: leaving.UID}},
		"less than 0": {{Keep: -1}},
	} {
		if db.SetDefaultBackupPlaces(bad) == nil || db.SetBackupPlaces(env.ID, bad) == nil {
			t.Errorf("%s was accepted", what)
		}
	}
	want(own)
	if err := db.SetBackupPlaces(env.ID, nil); err != nil {
		t.Fatal(err)
	}
	want(everyone...)
}

func TestInterruptedCopies(t *testing.T) {
	db, _ := openTestDB(t)
	dest := &StorageDestination{UID: NewUID(), Name: "offsite", Kind: DestinationS3, State: DestinationOK, Settings: json.RawMessage("{}"), Provides: json.RawMessage("{}")}
	if err := db.AddStorageDestination(dest); err != nil {
		t.Fatal(err)
	}
	b, err := db.CreateBackup(&Backup{App: "shop", Environment: "prod", Server: "local", Path: "/b/shop-prod/20270102-000000", Reason: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.FinishBackup(b.ID, BackupSucceeded, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	early, late := &BackupCopy{UID: NewUID(), BackupID: b.ID, DestinationID: dest.ID}, &BackupCopy{UID: NewUID(), BackupID: b.ID, DestinationID: dest.ID}
	for _, c := range []*BackupCopy{early, late} {
		if err := db.AddBackupCopy(c); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SetCopyObjects(late.UID, []string{"something"}, 7); err != nil {
		t.Fatal(err)
	}
	busy, err := db.InProgress()
	if err != nil || strings.Join(busy, "") != "shop/prod backup #1" {
		t.Errorf("in progress: %v %v", busy, err)
	}
	if err := db.FailStaleBackups(); err != nil {
		t.Fatal(err)
	}
	copies, err := db.CopiesOf("shop", "prod")
	if err != nil || len(copies) != 2 {
		t.Fatal(copies, err)
	}
	for _, c := range copies {
		// Only the destination knows about the second
		if want := map[string]string{early.UID: CopyFailed, late.UID: CopyRunning}[c.UID]; c.Status != want || c.Leftovers != (want == CopyFailed) {
			t.Errorf("after a restart: %+v, want %s", c, want)
		}
	}
	// What was given up, and may be deleted by now, can't become good. What is
	// good is never cleaned up
	if db.SetCopySucceeded(early.UID, nil) == nil {
		t.Error("a failed copy became good")
	}
	if err := db.SetCopySucceeded(late.UID, nil); err != nil {
		t.Fatal(err)
	}
	if db.SetCopyFailed(late.UID, "x", true) == nil {
		t.Error("a good copy failed")
	}
	if left, err := db.UnsettledCopies(); err != nil || len(left) != 1 || left[0].UID != early.UID {
		t.Errorf("left to do: %+v %v", left, err)
	}
	// The one on the node is as good as it was
	if b, _ = db.GetBackup(b.ID); b.Status != BackupSucceeded {
		t.Errorf("the backup is %s", b.Status)
	}
	// An older release deletes backups and knows nothing of copies
	if err := db.DeleteBackup(b.ID); err != nil {
		t.Fatal(err)
	}
	if left, err := db.UnsettledCopies(); err != nil || len(left) != 2 {
		t.Errorf("forgotten: %v %v", left, err)
	}
	if err := db.SetCopySucceeded(NewUID(), nil); err == nil {
		t.Error("a copy that isn't there succeeded")
	}
}

func TestInstallUID(t *testing.T) {
	db, _ := openTestDB(t)
	first, err := db.InstallUID()
	again, err2 := db.InstallUID()
	if err != nil || err2 != nil || first != again || len(first) != 32 {
		t.Errorf("%q and then %q: %v %v", first, again, err, err2)
	}
}
