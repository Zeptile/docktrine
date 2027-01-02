package deploy

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
)

func stateBed(t *testing.T) (*Deployer, *database.DB, func(string, *int64) *database.StorageDestination, map[string]int64) {
	t.Helper()
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	nodes := map[string]int64{}
	for _, name := range []string{"n1", "n2"} {
		if err := db.CreateServer(&database.Server{Name: name, Host: "tcp://127.0.0.1:1"}); err != nil {
			t.Fatal(err)
		}
		s, err := db.GetServerByName(name)
		if err != nil {
			t.Fatal(err)
		}
		nodes[name] = s.ID
	}
	return New(db, nil, Config{}), db, func(name string, node *int64) *database.StorageDestination {
		kind := database.DestinationS3
		if node != nil {
			kind = database.DestinationNode
		}
		d := &database.StorageDestination{UID: database.NewUID(), Name: name, Kind: kind, ServerID: node, State: database.DestinationOK,
			Settings: json.RawMessage(`{}`), Provides: json.RawMessage(`{}`)}
		if err := db.AddStorageDestination(d); err != nil {
			t.Fatal(err)
		}
		return d
	}, nodes
}

// What is said of an app's backups, one change after the other.
func TestBackupState(t *testing.T) {
	d, db, destination, nodes := stateBed(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	env, err := db.UpsertEnvironment(&manifest.Spec{App: "shop", Environment: "prod", Image: "x", Node: "n1", Volumes: []string{"data:/data"}})
	must(err)
	n2 := nodes["n2"]
	offsite, disk := destination("offsite", nil), destination("on-n2", &n2)
	backup := func(status, message string, copies ...*database.BackupCopy) int64 {
		t.Helper()
		b, err := db.CreateBackup(&database.Backup{App: "shop", Environment: "prod", Server: "n1", Path: "/x", Reason: "test"})
		must(err)
		for _, c := range copies {
			end, why := c.Status, c.Message
			c.UID, c.BackupID = database.NewUID(), b.ID
			must(db.AddBackupCopy(c))
			if end == database.CopySucceeded {
				must(db.SetCopySucceeded(c.UID, nil))
			} else if end == database.CopyFailed {
				must(db.SetCopyFailed(c.UID, why, false))
			}
		}
		if status != database.BackupRunning {
			must(db.FinishBackup(b.ID, status, message, nil, nil))
		}
		return b.ID
	}
	in := func(d *database.StorageDestination, status, message string) *database.BackupCopy {
		return &database.BackupCopy{DestinationID: d.ID, Status: status, Message: message}
	}
	id := func(m *BackupMoment) string {
		if m == nil {
			return "none"
		}
		return fmt.Sprintf("#%d from %s", m.ID, strings.Join(m.Places, "+"))
	}
	is := func(what, state, newest, off, missing string, warnings ...string) {
		t.Helper()
		s, err := d.BackupState("shop", "prod", time.Now())
		must(err)
		if s == nil {
			t.Fatalf("%s: none", what)
		}
		if s.State != state || id(s.Newest) != newest || id(s.NewestOffNode) != off || s.Missing() != missing {
			t.Errorf("%s: %s, newest %s, off %s, missing %q; want %s, %s, %s, %q", what, s.State, id(s.Newest), id(s.NewestOffNode), s.Missing(), state, newest, off, missing)
		}
		if len(s.Warnings) != len(warnings) {
			t.Fatalf("%s: warnings %q, want %q", what, s.Warnings, warnings)
		}
		for i, w := range warnings {
			if !strings.Contains(s.Warnings[i], w) {
				t.Errorf("%s: %q doesn't say %q", what, s.Warnings[i], w)
			}
		}
	}

	is("nothing", BackupsNone, "none", "none", "", "no backup of shop/prod", "No copy is off n1")
	backup(database.BackupSucceeded, "")
	is("on its node", BackupsOnNodeOnly, "#1 from own-node", "none", "", "No copy is off n1: if that node is lost, shop/prod is lost")
	must(db.SetDefaultBackupPlaces([]database.BackupPlace{{}, {Destination: offsite.UID}}))
	is("not there yet", BackupsOnNodeOnly, "#1 from own-node", "none", "", "The next backup goes elsewhere too")
	backup(database.BackupSucceeded, "", in(offsite, database.CopySucceeded, ""))
	is("in both", BackupsOK, "#2 from own-node+offsite", "#2 from offsite", "")
	backup(database.BackupSucceeded, "", in(offsite, database.CopyFailed, "no route."))
	gone := "Backup #3 of shop/prod isn't in offsite: no route"
	is("not elsewhere", BackupsFailed, "#3 from own-node", "#2 from offsite", gone, "The newest backup isn't in offsite: no route.")
	running := backup(database.BackupSucceeded, "", in(offsite, database.CopyRunning, ""))
	// The alert stays until the next one is there
	is("the next one", BackupsRunning, "#4 from own-node", "#2 from offsite", gone)
	copies, err := db.CopiesOfBackup(running)
	must(err)
	must(db.SetCopySucceeded(copies[0].UID, nil))
	is("there", BackupsOK, "#4 from own-node+offsite", "#4 from offsite", "")
	backup(database.BackupFailed, "no room")
	is("failed", BackupsFailed, "#4 from own-node+offsite", "#4 from offsite", "Backup #5 of shop/prod isn't in n1: no room", "Backup #5 failed: no room.")
	backup(database.BackupElsewhere, "It isn't on n1: no room", in(offsite, database.CopySucceeded, ""))
	is("only elsewhere", BackupsFailed, "#6 from offsite", "#6 from offsite", "Backup #6 of shop/prod isn't in n1: It isn't on n1: no room", "isn't in n1")

	// What doesn't answer isn't counted on
	offsite, err = db.GetStorageDestination("offsite")
	must(err)
	offsite.State, offsite.Message = database.DestinationFailing, "it's away"
	must(db.SetStorageDestinationCheck(offsite))
	backup(database.BackupSucceeded, "", in(offsite, database.CopySucceeded, ""))
	is("away", BackupsOnNodeOnly, "#7 from own-node", "none", "", "What is in offsite can't be restored now: it's away.", "No copy is off n1")
	offsite.State, offsite.Message = database.DestinationOK, ""
	must(db.SetStorageDestinationCheck(offsite))

	// Another node's disk, until the app is on that node
	places := []database.BackupPlace{{}, {Destination: disk.UID, Keep: 3}}
	must(db.SetBackupPlaces(env.ID, places))
	backup(database.BackupSucceeded, "", in(disk, database.CopySucceeded, ""))
	is("on the other node", BackupsOK, "#8 from own-node+on-n2", "#8 from on-n2", "")
	if _, err := db.Exec(`UPDATE environments SET server = 'n2'`); err != nil {
		t.Fatal(err)
	}
	is("moved there", BackupsOnNodeOnly, "#8 from own-node+on-n2", "#8 from own-node", "", "New backups stay on n2. The newest elsewhere is from "+time.Now().UTC().Format("2006"))

	must(db.OpenAlert(database.AlertNodeUnreachable, "n1", database.AlertCritical, "test"))
	is("its old node is away", BackupsOnNodeOnly, "#8 from on-n2", "#7 from offsite", "", "What is in n1 can't be restored now: n1 doesn't answer.", "New backups stay on n2")

	// Its old node is gone from Docktrine
	if _, err := db.Exec(`DELETE FROM servers WHERE name = 'n1'`); err != nil {
		t.Fatal(err)
	}
	is("its node is gone", BackupsOnNodeOnly, "#8 from on-n2", "#7 from offsite", "", "n1 isn't in Docktrine any more", "New backups stay on n2")

	if _, err := db.Exec(`DELETE FROM environments`); err != nil {
		t.Fatal(err)
	}
	// It was on n1 when that was taken
	is("destroyed", BackupsDestroyed, "#8 from on-n2", "#8 from on-n2", "")
}

func TestLateBackups(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse("2006-01-02 15:04", s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	plan := database.BackupPlan{DailyAt: "03:00", Since: at("2027-01-02 10:00")}
	for _, c := range []struct {
		name, now, last string
		due, late       bool
	}{
		{"asked for after its time today", "2027-01-02 11:00", "", false, false},
		{"before the first", "2027-01-03 02:59", "", false, false},
		{"the first is due", "2027-01-03 03:00", "", true, false},
		{"not late yet", "2027-01-03 04:59", "", true, false},
		{"late", "2027-01-03 05:00", "", true, true},
		{"taken", "2027-01-03 05:00", "2027-01-03 03:00", true, false},
		{"still late the next day", "2027-01-04 02:00", "2027-01-02 12:00", true, true},
		{"and while the next is due", "2027-01-04 03:10", "2027-01-02 12:00", true, true},
		{"yesterday's was taken", "2027-01-04 03:10", "2027-01-03 03:01", true, false},
	} {
		backups := []database.BackupBrief{}
		if c.last != "" {
			backups = append(backups, database.BackupBrief{CreatedAt: at(c.last)})
		}
		if _, due := dailyDue(plan, at(c.now)); due != c.due {
			t.Errorf("%s: due %v", c.name, due)
		}
		if late := isLate(plan, backups, at(c.now)); late != c.late {
			t.Errorf("%s: late %v", c.name, late)
		}
	}
	if _, due := dailyDue(database.BackupPlan{}, at("2027-01-03 03:00")); due {
		t.Error("without a time it's due")
	}
}

// The same time again doesn't start over, or a late one would never be late.
func TestBackupPlan(t *testing.T) {
	_, db, destination, _ := stateBed(t)
	env, err := db.UpsertEnvironment(&manifest.Spec{App: "shop", Environment: "prod", Image: "x", Node: "n1"})
	if err != nil {
		t.Fatal(err)
	}
	offsite := destination("offsite", nil)
	set := func(at string) database.BackupPlan {
		t.Helper()
		if err := db.ChangeBackupPlan(env.ID, database.BackupPlanChange{DailyAt: &at}); err != nil {
			t.Fatal(err)
		}
		plans, err := db.BackupPlans()
		if err != nil || len(plans) != 1 {
			t.Fatal(plans, err)
		}
		return plans[0]
	}
	first := set("03:00")
	if again := set("03:00"); first.Since.IsZero() || !again.Since.Equal(first.Since) {
		t.Errorf("since %v, then %v", first.Since, again.Since)
	}
	if other := set("04:00"); !other.Since.After(first.Since) {
		t.Errorf("another time is since %v", other.Since)
	}
	places := []database.BackupPlace{{Destination: offsite.UID}}
	if err := db.ChangeBackupPlan(env.ID, database.BackupPlanChange{Places: &places}); err != nil {
		t.Fatal(err)
	}
	if off := set(""); off.DailyAt != "" || !off.OwnPlaces {
		t.Errorf("%+v", off)
	}
	// All or nothing
	bad, none := "3 am", []database.BackupPlace{}
	if err := db.ChangeBackupPlan(env.ID, database.BackupPlanChange{Places: &none, DailyAt: &bad}); err == nil {
		t.Error("3 am is taken")
	}
	if got, err := db.BackupPlaces("shop", "prod"); err != nil || len(got) != 1 || got[0].Destination != offsite.UID {
		t.Errorf("a refused change left %v %v", got, err)
	}

	// What something goes to can't be removed, and what is only there goes
	// from the list with it
	refused := func(want string) {
		t.Helper()
		if err := db.RemoveStorageDestination(offsite); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("removing it: %v, want %q", err, want)
		}
		if d, err := db.GetStorageDestination("offsite"); err != nil || d.State != database.DestinationOK {
			t.Errorf("a refused removal left %v %v", d, err)
		}
	}
	refused("the backups of shop/prod go to offsite")
	if err := db.SetBackupPlaces(env.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.SetDefaultBackupPlaces(places); err != nil {
		t.Fatal(err)
	}
	refused("new backups go to offsite")
	if err := db.SetDefaultBackupPlaces(nil); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{database.BackupSucceeded, database.BackupElsewhere} {
		b, err := db.CreateBackup(&database.Backup{App: "shop", Environment: "prod", Server: "n1", Path: "/x"})
		if err != nil {
			t.Fatal(err)
		}
		c := &database.BackupCopy{UID: database.NewUID(), BackupID: b.ID, DestinationID: offsite.ID}
		if err := db.AddBackupCopy(c); err != nil {
			t.Fatal(err)
		}
		if err := db.FinishBackup(b.ID, status, "", nil, nil); err != nil {
			t.Fatal(err)
		}
		refused("being sent to offsite")
		if err := db.SetCopySucceeded(c.UID, nil); err != nil {
			t.Fatal(err)
		}
	}
	if use, err := db.DestinationUse(offsite); err != nil || use.Backups != 2 || use.OnlyHere != 1 || use.Default || len(use.Apps) != 0 {
		t.Errorf("use: %+v %v", use, err)
	}
	if err := db.RemoveStorageDestination(offsite); err != nil {
		t.Fatal(err)
	}
	if left, err := db.ListBackups("shop", "prod"); err != nil || len(left) != 1 || left[0].Status != database.BackupSucceeded {
		t.Errorf("left: %+v %v", left, err)
	}
	if err := db.RemoveStorageDestination(offsite); err != database.ErrNoDestination {
		t.Errorf("removing it again: %v", err)
	}
}
