package managed

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
)

// measuredDB is a database that runs as far as the tables say.
func measuredDB(t *testing.T) (*Manager, *database.ManagedDatabase) {
	t.Helper()
	db := openDB(t)
	if err := db.CreateServer(&database.Server{Name: "n1", Host: "tcp://127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	op, err := db.CreateManagedDatabase(&database.ManagedDatabase{Name: "shop-db", Engine: PostgreSQL, Version: "18",
		Image: "x", MemoryMB: 512, Stanza: "s1"}, "n1", "docktrine-db.shop-db.1", database.OperationParams{}, "test")
	if err != nil {
		t.Fatal(err)
	}
	setState(t, db, op.DatabaseID, database.ManagedRunning)
	if _, err := db.Exec(`UPDATE managed_database_operations SET status = 'succeeded', finished_at = CURRENT_TIMESTAMP`); err != nil {
		t.Fatal(err)
	}
	d, err := db.GetManagedDatabase("shop-db")
	if err != nil {
		t.Fatal(err)
	}
	return New(db, awayDriver{}), d
}

// awayDriver is of databases that don't answer.
type awayDriver struct{ Driver }

func (awayDriver) Measure(context.Context, Node, Spec, Instance) (*Measured, error) {
	return nil, errors.New("connection refused")
}

func setState(t *testing.T, db *database.DB, id int64, state string) {
	t.Helper()
	if _, err := db.Exec(`UPDATE managed_databases SET state = ? WHERE id = ?`, state, id); err != nil {
		t.Fatal(err)
	}
}

func alertsOf(t *testing.T, m *Manager, now time.Time) string {
	t.Helper()
	all, err := m.db.ListManagedDatabases()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.monitorAlerts(all, now); err != nil {
		t.Fatal(err)
	}
	list, err := m.db.ListAlerts(false, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, a := range list {
		out = append(out, a.Kind+" "+a.Severity+" "+a.Message)
	}
	return strings.Join(out, "\n")
}

func TestDownAlert(t *testing.T) {
	m, d := measuredDB(t)
	now := time.Now()
	look := func(at time.Duration, want string) {
		t.Helper()
		if err := m.measure(t.Context(), d, now.Add(at)); err != nil {
			t.Fatal(err)
		}
		if got := alertsOf(t, m, now.Add(at)); !strings.Contains(got, want) || want == "" && got != "" {
			t.Fatalf("after %s: %q, want %q", at, got, want)
		}
	}
	look(0, "")
	look(2*time.Minute, "")
	look(3*time.Minute, "database-down critical The database shop-db on n1 doesn't answer: ")
	// A restart of Docktrine neither resolves nor repeats it
	m.monitor = newMonitorWatch()
	look(4*time.Minute, "database-down")
	if list, _ := m.db.ListAlerts(true, 10); len(list) != 1 {
		t.Errorf("%d alerts, want the same one", len(list))
	}
	// Nor does someone who works on it
	if _, err := m.db.BeginManagedOperation(d.ID, database.OperationRestart, database.ManagedRunning, []string{database.ManagedRunning}, database.OperationParams{}, "test"); err != nil {
		t.Fatal(err)
	}
	look(5*time.Minute, "database-down")
	if _, err := m.db.Exec(`UPDATE managed_database_operations SET status = 'failed', finished_at = CURRENT_TIMESTAMP`); err != nil {
		t.Fatal(err)
	}
	look(6*time.Minute, "database-down")
	setState(t, m.db, d.ID, database.ManagedStopped)
	d.State = database.ManagedStopped
	look(7*time.Minute, "")
}

func TestMeasuredAlerts(t *testing.T) {
	m, d := measuredDB(t)
	now := time.Now()
	const gb = int64(1) << 30
	s := m.monitor.of(d.ID)
	grows := 2 * gb
	s.last, s.diskGrows = &Measured{Connections: 80, MaxConnections: 100, Disk: Disk{Free: 30 * gb, Total: 100 * gb}}, &grows
	check := func(what, disk, connections string) {
		t.Helper()
		got := alertsOf(t, m, now)
		for kind, want := range map[string]string{"database-disk ": disk, "database-connections ": connections} {
			if has := strings.Contains(got, kind); has != (want != "") || !strings.Contains(got, want) {
				t.Errorf("%s: want %q in:\n%s", what, want, got)
			}
		}
		sum, err := m.MonitorSummary(d)
		if err != nil || sum.DiskSoon != (disk != "") && s.last != nil || sum.ConnectionsHigh != (connections != "") && s.last != nil {
			t.Errorf("%s: %+v, %v", what, sum, err)
		}
	}
	check("15 days, first look", "", "")
	check("second look", "", "warning 80 of the 100 connections")
	s.last.Connections = 73
	check("a few fewer", "", "73 of the 100")
	s.last.Connections = 71
	check("enough fewer", "", "")

	s.last.Disk.Free = 27*gb + 1
	check("14 days", "warning The disk of n1, which the database shop-db is on, is full in about 14 days: 27.0 GB are free, and 2.0 GB more", "")
	s.last.Disk.Free = 32 * gb
	check("16 days again", "in about 16 days", "")
	s.last.Disk.Free = 40 * gb
	check("20 days", "", "")
	s.last.Disk.Free = 5 * gb
	check("3 days", "critical The disk", "")
	s.last.Disk.Free = gb
	check("hours", "within a day", "")
	// It doesn't answer: nothing newer is known
	s.away = now
	check("away", "within a day", "")
	s.away = time.Time{}
	shrinks := -gb
	s.diskGrows = &shrinks
	check("shrinks", "", "")

	if err := m.SetAlertLimits(d, AlertLimitsRequest{DiskDays: 30, ConnectionsPercent: 50}); err != nil {
		t.Fatal(err)
	}
	s.last.Disk.Free, s.diskGrows, s.over = 50*gb, &grows, 1
	check("other limits", "in about 25 days", "71 of the 100")
	if l, _ := m.db.ManagedAlertLimits(d.ID); l != (database.AlertLimits{DiskDays: 30, LagMinutes: 5, ConnectionsPercent: 50}) {
		t.Errorf("limits: %+v", l)
	}
	for _, req := range []AlertLimitsRequest{{DiskDays: 91}, {LagMinutes: -1}, {ConnectionsPercent: 5}} {
		if err := m.SetAlertLimits(d, req); err == nil {
			t.Errorf("%+v is allowed", req)
		}
	}
}

func TestReplicaLagLimit(t *testing.T) {
	m, d := measuredDB(t)
	now := time.Now()
	r := &database.ManagedInstance{Number: 2, Server: "n2", ReplicaStatus: database.ReplicaStatus{State: database.ManagedReplicaStreaming, LagSeconds: 400}}
	for minutes, want := range map[int]bool{5: true, 6: true, 7: false} {
		if _, message := m.replicaAlert(d, r, database.AlertLimits{LagMinutes: minutes}, now); (message != "") != want {
			t.Errorf("400 s with a limit of %d minutes: %q", minutes, message)
		}
	}
}

// fullDriver is of a database whose disk has little room.
type fullDriver struct{ awayDriver }

func (fullDriver) Measure(context.Context, Node, Spec, Instance) (*Measured, error) {
	return &Measured{MaxConnections: 100, Disk: Disk{Free: 1 << 30, Total: 100 << 30}}, nil
}

func (fullDriver) QueryCounts(context.Context, Node, Instance) (*QueryCounts, error) {
	return nil, errors.New("not here")
}

// The disk of the new primary doesn't fill up as fast as the old one's.
func TestMeasuredAfterPromotion(t *testing.T) {
	m, d := measuredDB(t)
	m.driver = fullDriver{}
	if err := m.db.CreateServer(&database.Server{Name: "n2", Host: "tcp://127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	samples := []database.Sample{}
	for hour := range 48 {
		samples = append(samples, database.Sample{At: now.Add(-time.Duration(hour+1) * time.Hour), Subject: database.ManagedSubject(d.ID),
			Metric: database.MetricManagedDisk("n1"), Value: float64((99*24 - hour) << 30 / 24)})
	}
	if err := m.db.RecordSamples(samples); err != nil {
		t.Fatal(err)
	}
	for i, on := range []string{"n1", "n2"} {
		d.Primary().Server = on
		if err := m.measure(t.Context(), d, now.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if got := alertsOf(t, m, now); strings.Contains(got, "database-disk") != (on == "n1") {
			t.Errorf("the primary is on %s: %q", on, got)
		}
	}
}

func TestRanSince(t *testing.T) {
	before := &QueryCounts{All: 1000, Queries: []QueryCount{{"1", "shop", 10, 500}, {"2", "shop", 5, 400}, {"3", "shop", 9, 900}}}
	all, list := ranSince(before, &QueryCounts{All: 1700, Queries: []QueryCount{{"1", "shop", 12, 600}, {"2", "shop", 5, 400}, {"3", "shop", 2, 150}, {"1", "other", 1, 300}}})
	if want := []QueryCount{{"1", "other", 1, 300}, {"3", "shop", 2, 150}, {"1", "shop", 2, 100}}; all != 700 || fmt.Sprint(list) != fmt.Sprint(want) {
		t.Errorf("%v of %v, want %v of 700", list, all, want)
	}
	// It began again
	if all, list = ranSince(before, &QueryCounts{All: 200, Queries: []QueryCount{{"1", "shop", 1, 150}}}); all != 200 || len(list) != 1 || list[0].MS != 150 {
		t.Errorf("after a reset: %v of %v", list, all)
	}
}

func TestMonitoring(t *testing.T) {
	m, d := measuredDB(t)
	now := time.Now()
	const gb = float64(1 << 30)
	disk := database.MetricManagedDisk("n1")
	samples := []database.Sample{}
	for at := 8 * 24 * time.Hour; at >= 5*time.Minute; at -= 5 * time.Minute {
		days := at.Hours() / 24
		add := func(metric string, v float64) {
			samples = append(samples, database.Sample{At: now.Add(-at), Subject: database.ManagedSubject(d.ID), Metric: metric, Value: v})
		}
		add(database.MetricManagedSize, 20*gb-days*gb)
		add(disk, 60*gb-days*2*gb)
		add(database.MetricManagedConnections, float64(int(at.Minutes())%60))
	}
	if err := m.db.RecordSamples(samples); err != nil {
		t.Fatal(err)
	}
	s := m.monitor.of(d.ID)
	s.last, s.at, s.connections = &Measured{SizeBytes: 20 << 30, MaxConnections: 100, Disk: Disk{Free: 40 << 30, Total: 100 << 30}}, now, 3
	if err := m.keep(d, s, now); err != nil {
		t.Fatal(err)
	}
	for hour, ms := range map[int]float64{0: 100, 30: 1000} {
		if err := m.db.AddManagedQueries(d.ID, now.Add(-time.Duration(hour)*time.Hour), ms*2, []database.QueryTime{{Query: "1", Database: "shop", Text: "SELECT 1", Calls: 2, MS: ms}}); err != nil {
			t.Fatal(err)
		}
	}
	for days, want := range map[int]struct {
		ms     float64
		points int
	}{1: {100, 97}, 7: {1100, 97}, 30: {1100, 27}} {
		r, err := m.Monitoring(d, days, now)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Queries) != 1 || r.Queries[0].MS != want.ms || r.Queries[0].Share != 50 {
			t.Errorf("%d days: queries %+v", days, r.Queries)
		}
		if n := len(r.Size); n < want.points-1 || n > want.points+1 || r.Size[n-1].Value != 20*gb {
			t.Errorf("%d days: %d points, the last %v", days, n, r.Size[n-1])
		}
		if days == 30 && r.Connections[3].Value != 55 {
			t.Errorf("the most isn't kept: %v", r.Connections[3])
		}
		if r.Grows == nil || float64(*r.Grows) < gb*0.99 || float64(*r.Grows) > gb*1.01 || r.DiskFullAt == nil {
			t.Fatalf("%d days: %+v", days, r.MonitorSummary)
		}
		if left := r.DiskFullAt.Sub(now).Hours() / 24; left < 19.8 || left > 20.2 {
			t.Errorf("full in %.1f days, want 20", left)
		}
	}
	if _, err := m.Monitoring(d, 3, now); err == nil {
		t.Error("3 days are allowed")
	}
	if err := m.db.PruneManagedQueries(now.Add(-24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if list, all, _ := m.db.SlowManagedQueries(d.ID, now.Add(-monitorKeep), 5); len(list) != 1 || list[0].MS != 100 || all != 200 {
		t.Errorf("after pruning: %+v of %v", list, all)
	}
}
