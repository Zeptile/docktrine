package commands

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
)

func TestParsePlaces(t *testing.T) {
	got, err := parsePlaces([]string{"own-node", "offsite=10,30d", "attic=7d", "b=3"})
	want := []database.BackupPlace{{Destination: "own-node"}, {Destination: "offsite", Keep: 10, KeepDays: 30}, {Destination: "attic", KeepDays: 7}, {Destination: "b", Keep: 3}}
	if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%v %v", got, err)
	}
	if text := sendFlags(got); text != " --to own-node --to offsite=10,30d --to attic=7d --to b=3" {
		t.Error(text)
	}
	for _, bad := range []string{"", "=3", "a=", "a=x", "a=0", "a=-1d", "a=3w"} {
		if _, err := parsePlaces([]string{bad}); err == nil {
			t.Errorf("%q is taken", bad)
		}
	}
}

func TestPrintBackups(t *testing.T) {
	now := time.Now()
	old, recent := now.Add(-72*time.Hour), now.Add(-2*time.Hour)
	s := deploy.BackupState{App: "shop", Environment: "prod", Node: "n1", State: deploy.BackupsFailed,
		Warnings: []string{"The newest backup isn't in offsite: no route."},
		Places: []deploy.BackupPlaceState{{Place: "own-node", Node: "n1", Wanted: true, Newest: &recent},
			{Place: "offsite", OffNode: true, Wanted: true, Keep: 10, Newest: &old}},
		Newest: &deploy.BackupMoment{ID: 2, At: recent}, NewestOffNode: &deploy.BackupMoment{ID: 1, At: old}}
	has := func(out string, want ...string) {
		t.Helper()
		out = strings.Join(strings.Fields(out), " ")
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("no %q in %s", w, out)
			}
		}
	}
	var out strings.Builder
	if err := printBackupStates(&out, &backupStates{Apps: []deploy.BackupState{s}, Places: []database.BackupPlace{{Destination: "own-node"}}}); err != nil {
		t.Fatal(err)
	}
	has(out.String(), "shop/prod n1 failed 2h ago 3d ago n1, offsite", "isn't in offsite: no route.", "New backups go to each app's own node, unless")
	out.Reset()
	list := &backupList{State: &s, Backups: []database.Backup{
		{ID: 2, Server: "n1", Status: database.BackupSucceeded, Reason: "it was asked for", CreatedAt: recent, Size: 2048, Copies: []database.BackupCopy{{Destination: "offsite", Status: "failed"}}},
		{ID: 1, Server: "n1", Status: database.BackupElsewhere, CreatedAt: old, Copies: []database.BackupCopy{{Destination: "offsite", Status: "succeeded"}}},
	}}
	if err := printBackups(&out, list, now); err != nil {
		t.Fatal(err)
	}
	has(out.String(), "New backups go to n1, offsite (the last 10)", "Newest that can be restored: 2h ago. Newest off n1: 3d ago", "WARNING: The newest backup",
		"#2 2h ago it was asked for n1, offsite (failed) 2.0 KiB", "#1 3d ago offsite 0 B")
}
