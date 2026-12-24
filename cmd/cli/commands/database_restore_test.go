package commands

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/managed"
)

func TestParseMoment(t *testing.T) {
	want := time.Date(2026, 12, 24, 9, 29, 0, 0, time.Local)
	for _, s := range []string{"2026-12-24 09:29", " 2026-12-24 09:29:00", "2026-12-24T09:29", want.UTC().Format(time.RFC3339)} {
		if got, err := parseMoment(s); err != nil || !got.Equal(want) {
			t.Errorf("%q: %s, %v", s, got, err)
		}
	}
	for _, s := range []string{"", "yesterday", "09:29", "2026-12-24", "2026-13-24 09:29"} {
		if _, err := parseMoment(s); err == nil {
			t.Errorf("%q is taken", s)
		}
	}
}

func TestPrintRestorePlan(t *testing.T) {
	at := time.Date(2026, 12, 24, 9, 29, 0, 0, time.Local)
	plan := &managed.RestorePlan{Moment: at, Node: "eu-1", Apps: []string{"shop/prod"},
		Checks: []deploy.Check{{ID: "disk", Status: deploy.CheckFailed, Title: "Not enough room on eu-1", Detail: "It takes 4 GB"}}}
	for _, c := range []struct {
		req  managed.RestoreRequest
		want []string
	}{
		{managed.RestoreRequest{Name: "copy"}, []string{"as it was at 2026-12-24 09:29:00", "into the new database copy on eu-1", "failed   Not enough room"}},
		{managed.RestoreRequest{InPlace: true}, []string{"in place on eu-1", "after that is gone", "a few seconds: shop/prod", "It takes 4 GB"}},
	} {
		var out bytes.Buffer
		if !printRestorePlan(&out, "shop-db", &c.req, plan) {
			t.Error("a failed check passes")
		}
		for _, w := range c.want {
			if !strings.Contains(out.String(), w) {
				t.Errorf("lacks %q:\n%s", w, out.String())
			}
		}
	}
}

func TestPrintDatabaseWithARestore(t *testing.T) {
	at := time.Date(2026, 12, 24, 9, 29, 0, 0, time.Local)
	before := database.ManagedInstance{Number: 1, Role: database.RoleRetired, Server: "eu-1"}
	restored := database.ManagedInstance{Number: 2, Role: database.RolePrimary, Server: "eu-1", RestoredTo: &at}
	print := func(instances ...database.ManagedInstance) string {
		var out bytes.Buffer
		if err := printDatabase(&out, &databaseDetails{ManagedDatabase: database.ManagedDatabase{Name: "shop-db", State: database.ManagedRunning, Instances: instances}}); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := print(restored, before); !strings.Contains(got, "Restored to 2026-12-24 09:29:00") || !strings.Contains(got, "the data from before the restore") || !strings.Contains(got, "db restore shop-db --undo") {
		t.Errorf("restored:\n%s", got)
	}
	// Gone back, with the restored data still there
	before.Role, restored.Role = database.RolePrimary, database.RoleRetired
	if got := print(before, restored); strings.Contains(got, "Restored to") || !strings.Contains(got, "the data that was restored") {
		t.Errorf("gone back:\n%s", got)
	}
	if got := print(before); strings.Contains(got, "--keep") {
		t.Errorf("without one:\n%s", got)
	}
}
