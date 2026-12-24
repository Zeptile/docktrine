package commands

import (
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/managed"
)

func TestPrintMonitoring(t *testing.T) {
	now := time.Now()
	full, grows, disk := now.Add(200*time.Hour), int64(5<<20), int64(2<<30)
	points := func(v ...float64) (out []database.Point) {
		for _, x := range v {
			out = append(out, database.Point{At: now, Value: x})
		}
		return out
	}
	r := &managed.Monitoring{
		MonitorSummary: &managed.MonitorSummary{Alerts: database.DefaultAlertLimits, MeasuredAt: &now, DiskFree: 20 << 30, DiskTotal: 100 << 30, DiskGrows: &disk, Grows: &grows, DiskFullAt: &full},
		Size:           points(1<<30, 3<<30), Connections: points(4, 40, 12),
		Lag:     []managed.ReplicaLag{{Number: 2, Node: "n2", Points: points(90, 0.25)}},
		Queries: []managed.SlowQuery{{QueryTime: database.QueryTime{Database: "shop", Text: "SELECT " + strings.Repeat("é", 200), Calls: 4, MS: 50}, Share: 41.4}},
	}
	var b strings.Builder
	if err := printMonitoring(&b, "shop-db", 7, r); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"3.0 GiB, grows 5.0 MiB a day", "20.0 GiB free of 100.0 GiB, full in about 9 days", "12, at most 40 in the last 7 days",
		"on n2: 300ms behind, at most 1m30s", "41%", "12.5 ms", "é…"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("lacks %q:\n%s", want, b.String())
		}
	}
	b.Reset()
	printMonitoring(&b, "shop-db", 1, &managed.Monitoring{MonitorSummary: &managed.MonitorSummary{}})
	if !strings.Contains(b.String(), "Nothing of shop-db was measured yet") {
		t.Error(b.String())
	}
}
