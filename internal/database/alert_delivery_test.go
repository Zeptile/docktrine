package database

import (
	"database/sql"
	"slices"
	"testing"
	"time"
)

func addChannel(t *testing.T, db *DB, c AlertChannel) AlertChannel {
	t.Helper()
	c.Type, c.Enabled = "fake", true
	if err := db.CreateAlertChannel(&c); err != nil {
		t.Fatal(err)
	}
	return c
}

// queued is what the queue holds for a channel, as "change subject severity".
func queued(t *testing.T, db *DB, c AlertChannel) []string {
	t.Helper()
	rows, err := db.Query(`SELECT change || ' ' || subject || ' ' || severity FROM alert_queue WHERE channel_id = ? ORDER BY id`, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestAlertChangesAreQueued(t *testing.T) {
	db, _ := openTestDB(t)
	all := addChannel(t, db, AlertChannel{Name: "all"})
	critical := addChannel(t, db, AlertChannel{Name: "critical", MinSeverity: AlertCritical})
	other := addChannel(t, db, AlertChannel{Name: "other", Kinds: []string{"replica-down"}})
	off := addChannel(t, db, AlertChannel{Name: "off"})
	off.Enabled = false
	must(t, db.UpdateAlertChannel(&off))

	must(t, db.OpenAlert("cert-expiry", "a", AlertWarning, "soon"))
	must(t, db.OpenAlert("cert-expiry", "a", AlertWarning, "sooner"))
	must(t, db.OpenAlert("cert-expiry", "a", AlertCritical, "tomorrow"))
	must(t, db.OpenAlert("cert-expiry", "a", AlertCritical, "tonight"))
	// Less severe is an update; the critical channel still hears the end
	must(t, db.OpenAlert("cert-expiry", "a", AlertWarning, "better"))
	must(t, db.OpenAlert("cert-expiry", "b", AlertWarning, "soon"))
	must(t, db.ResolveAlerts("cert-expiry", nil))
	must(t, db.ResolveAlerts("cert-expiry", nil))
	must(t, db.RecordEvent("new-admin", "kim", AlertInfo, "kim is an admin"))

	for _, tt := range []struct {
		c    AlertChannel
		want []string
	}{
		{all, []string{"opened a warning", "worsened a critical", "opened b warning", "resolved a warning", "resolved b warning", "event kim info"}},
		{critical, []string{"worsened a critical", "resolved a warning"}},
		{other, []string{}},
		{off, []string{}},
	} {
		if got := queued(t, db, tt.c); !slices.Equal(got, tt.want) {
			t.Errorf("%s: queued %q, want %q", tt.c.Name, got, tt.want)
		}
	}

	open, err := db.ListAlerts(false, 0)
	must(t, err)
	if len(open) != 0 {
		t.Errorf("an event is open: %+v", open)
	}
	listed, err := db.ListAlerts(true, 10)
	must(t, err)
	if i := slices.IndexFunc(listed, func(a Alert) bool { return a.Kind == "new-admin" }); i < 0 || !listed[i].Event || listed[i].ResolvedAt == nil {
		t.Errorf("the event isn't listed: %+v", listed)
	}
}

// The alert and its queue rows are one transaction: neither without the other.
func TestAlertAndQueueAreAtomic(t *testing.T) {
	db, _ := openTestDB(t)
	addChannel(t, db, AlertChannel{Name: "all"})
	must(t, db.OpenAlert("k", "old", AlertWarning, "x"))
	if _, err := db.Exec(`CREATE TRIGGER broken BEFORE INSERT ON alert_queue BEGIN SELECT RAISE(ABORT, 'broken'); END`); err != nil {
		t.Fatal(err)
	}
	for what, err := range map[string]error{
		"open":    db.OpenAlert("k", "new", AlertWarning, "x"),
		"worsen":  db.OpenAlert("k", "old", AlertCritical, "x"),
		"resolve": db.ResolveAlerts("k", nil),
		"event":   db.RecordEvent("k", "once", AlertInfo, "x"),
	} {
		if err == nil {
			t.Errorf("%s succeeded without its queue row", what)
		}
	}
	list, err := db.ListAlerts(true, 10)
	must(t, err)
	if len(list) != 1 || list[0].Subject != "old" || list[0].Severity != AlertWarning || list[0].ResolvedAt != nil {
		t.Errorf("alerts changed without their messages: %+v", list)
	}
}

func TestChannelFailureIsNotSentToItself(t *testing.T) {
	db, _ := openTestDB(t)
	a, b := addChannel(t, db, AlertChannel{Name: "a"}), addChannel(t, db, AlertChannel{Name: "b"})
	must(t, db.OpenAlert(AlertChannelFailing, "a", AlertCritical, "x"))
	must(t, db.ResolveAlerts(AlertChannelFailing, nil))
	if got := queued(t, db, a); len(got) != 0 {
		t.Errorf("a was told about itself: %q", got)
	}
	if got := queued(t, db, b); len(got) != 2 {
		t.Errorf("b heard %q", got)
	}
}

func TestTurningAChannelOffDropsItsQueue(t *testing.T) {
	db, _ := openTestDB(t)
	c := addChannel(t, db, AlertChannel{Name: "a", Secrets: []byte("sealed"), Settings: map[string]string{"x": "y"}})
	now := time.Now()
	must(t, db.OpenAlert("k", "1", AlertWarning, "x"))
	must(t, db.GroupAlerts(c.ID, now, time.Minute))
	must(t, db.OpenAlert("k", "2", AlertWarning, "x"))
	c.Enabled, c.Secrets = false, nil
	must(t, db.UpdateAlertChannel(&c))
	list, err := db.ListAlertDeliveries(c.ID, 10)
	must(t, err)
	if len(list) != 1 || list[0].Status != DeliveryCancelled || len(queued(t, db, c)) != 1 {
		t.Errorf("deliveries %+v, queue %q", list, queued(t, db, c))
	}
	channels, err := db.ListAlertChannels()
	must(t, err)
	if string(channels[0].Secrets) != "sealed" || channels[0].Settings["x"] != "y" {
		t.Errorf("the update lost settings: %+v", channels[0])
	}
	must(t, db.DeleteAlertChannel(c.ID))
	if len(queued(t, db, c)) != 0 {
		t.Error("a deleted channel still has a queue")
	}
	if err := db.UpdateAlertChannel(&c); err != sql.ErrNoRows {
		t.Errorf("updating a deleted channel: %v", err)
	}
	if err := db.CreateAlertChannel(&AlertChannel{Name: "z", Type: "fake", MinSeverity: "loud"}); err == nil {
		t.Error("an unknown severity was saved")
	}
}

func TestPruneKeepsWhatIsNeeded(t *testing.T) {
	db, _ := openTestDB(t)
	c := addChannel(t, db, AlertChannel{Name: "a"})
	now := time.Now()
	finish := func(kind, reason string, at time.Time) {
		t.Helper()
		must(t, db.GroupAlerts(c.ID, at, 0))
		due, err := db.DueAlertDeliveries(c.ID, at)
		must(t, err)
		if len(due) != 1 || due[0].Kind != kind {
			t.Fatalf("due %+v, want one of %s", due, kind)
		}
		must(t, db.FinishAlertAttempt(due[0].ID, reason, true, at))
	}
	must(t, db.OpenAlert("open", "x", AlertWarning, "x"))
	finish("open", "", now.Add(-4*time.Hour))
	must(t, db.RecordEvent("old", "x", AlertInfo, "x"))
	finish("old", "", now.Add(-3*time.Hour))
	must(t, db.RecordEvent("last", "x", AlertInfo, "x"))
	finish("last", "refused", now.Add(-2*time.Hour))

	must(t, db.PruneAlertDeliveries(now.Add(-time.Hour)))
	list, err := db.ListAlertDeliveries(c.ID, 10)
	must(t, err)
	if len(list) != 2 || list[0].Kind != "last" || list[1].Kind != "open" {
		t.Fatalf("kept %+v", list)
	}
	if bad, err := db.FailingAlertChannels(3); err != nil || bad[c.ID].LastError != "refused" {
		t.Errorf("failing: %+v %v", bad, err)
	}
	// The channel that heard of the alert still hears its end
	must(t, db.ResolveAlerts("open", nil))
	if got := queued(t, db, c); got[len(got)-1] != "resolved x warning" {
		t.Errorf("queued %q", got)
	}
}

// A database from before events: the column is added, the alerts stay.
func TestAlertsUpgrade(t *testing.T) {
	db, _ := openTestDB(t)
	must(t, db.OpenAlert("k", "x", AlertWarning, "old"))
	for _, q := range []string{`DROP TABLE alert_queue`, `DROP TABLE alert_deliveries`, `DROP TABLE alert_channels`, `ALTER TABLE alerts DROP COLUMN event`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	db, err := NewDatabaseConnection()
	must(t, err)
	defer db.Close()
	open, err := db.ListAlerts(false, 0)
	must(t, err)
	if len(open) != 1 || open[0].Message != "old" || open[0].Event {
		t.Errorf("after the upgrade: %+v", open)
	}
}

// The end of an update comes minutes after its start, and doesn't wait for
// a summary as other kinds do.
func TestUpdateNewsIsNotHeldBack(t *testing.T) {
	db, _ := openTestDB(t)
	c := addChannel(t, db, AlertChannel{Name: "all"})
	now := time.Now().UTC()
	for i, want := range []int{2, 1} {
		must(t, db.RecordEvent(AlertDocktrineUpdate, "Docktrine", AlertInfo, "x"))
		must(t, db.RecordEvent(AlertNewAdmin, "kim", AlertInfo, "x"))
		at := now.Add(time.Duration(i) * 2 * time.Minute)
		must(t, db.GroupAlerts(c.ID, at, 5*time.Minute))
		due, err := db.DueAlertDeliveries(c.ID, at)
		must(t, err)
		if len(due) != want {
			t.Errorf("round %d: %d deliveries, want %d: %+v", i, len(due), want, due)
		}
		for _, d := range due {
			must(t, db.FinishAlertAttempt(d.ID, "", false, at))
		}
	}
}
