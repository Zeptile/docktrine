package commands

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/managed"
)

func TestUTCTimeOfDay(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.FixedZone("there", -5*3600))
	if got, err := utcTimeOfDay("22:30", now); err != nil || got != "03:30" {
		t.Errorf("%s %v", got, err)
	}
	for _, bad := range []string{"3 am", "24:00", "03:60"} {
		if _, err := utcTimeOfDay(bad, now); err == nil {
			t.Errorf("%s is taken", bad)
		}
	}
}

func TestPrintDatabaseSnapshots(t *testing.T) {
	from := time.Date(2026, 12, 1, 3, 0, 0, 0, time.Local)
	to, gap := from.AddDate(0, 0, 9), from.AddDate(0, 0, 2)
	all := &databaseSnapshots{Snapshots: []database.ManagedSnapshot{
		{StartedAt: to, Reason: database.SnapshotManual, Note: "before the migration", Status: database.SnapshotFailed, Message: "no room"},
		{StartedAt: from, Reason: database.SnapshotScheduled, Type: "full", Status: database.SnapshotOK, SizeBytes: 5 << 20},
	}}
	place := managed.TargetStatus{ManagedTarget: database.ManagedTarget{Kind: "node", KeepDays: 7, State: database.TargetPaused, Message: "the disk is full"},
		NextAt: to, From: &from, To: &to, Gaps: []database.ManagedGap{{From: gap}}}
	s3 := managed.TargetStatus{ManagedTarget: database.ManagedTarget{Kind: "s3", KeepDays: 30, State: database.TargetFailing,
		S3: &database.S3Settings{Endpoint: "https://s3.example.com", Bucket: "backups", Path: "shop-db"}}, NextAt: to}
	all.Targets = []managed.TargetStatus{place, s3}
	var out bytes.Buffer
	if err := printDatabaseSnapshots(&out, "shop-db", all); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"On the node: can be restored to any moment from 2026-12-01 03:00 to 2026-12-10 03:00", "except from 2026-12-03 03:00 to now", "for 7 days", "In S3 (https://s3.example.com/backups/shop-db): nothing to restore yet, the first is taken once it answers",
		"WARNING: paused: the disk is full", "before the migration", "no room", "daily"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	place.From, place.To, place.Gaps = nil, nil, nil
	if err := printDatabaseSnapshots(&out, "shop-db", &databaseSnapshots{SnapshotSummary: managed.SnapshotSummary{Targets: []managed.TargetStatus{place}}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "nothing to restore yet") || strings.Contains(out.String(), "TAKEN") {
		t.Errorf("with none:\n%s", out.String())
	}
}
