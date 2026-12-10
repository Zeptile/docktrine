package database

import (
	"testing"
	"time"
)

func TestSamples(t *testing.T) {
	db, _ := openTestDB(t)
	if err := db.CreateServer(&Server{Name: "prod-2", Host: "tcp://10.0.0.2:2375"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if err := db.RecordSamples([]Sample{
		{At: now.Add(-40 * 24 * time.Hour), Subject: "prod-2", Metric: MetricDisk, Value: 50},
		{At: now.Add(-time.Hour), Subject: "prod-2", Metric: MetricDisk, Value: 90},
		{At: now, Subject: "prod-2", Metric: MetricDisk, Value: 91},
		{At: now, Subject: "prod-2", Metric: MetricCPU, Value: 22},
		{At: now, Subject: SubjectDocktrine, Metric: MetricRegistry, Value: 1 << 30},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.PruneSamples(now.Add(-30 * 24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	s, err := db.Series("prod-2", now.Add(-50*24*time.Hour), MetricDisk, MetricMemory)
	if err != nil {
		t.Fatal(err)
	}
	if len(s[MetricDisk]) != 2 || s[MetricDisk][1].Value != 91 || !s[MetricDisk][1].At.Equal(now) || s[MetricMemory] == nil || len(s[MetricMemory]) != 0 {
		t.Errorf("%+v", s)
	}

	// Removing the server forgets its history, not Docktrine's
	if err := db.DeleteServer("prod-2"); err != nil {
		t.Fatal(err)
	}
	s, _ = db.Series("prod-2", time.Time{}, MetricDisk)
	reg, _ := db.Series(SubjectDocktrine, time.Time{}, MetricRegistry)
	if len(s[MetricDisk]) != 0 || len(reg[MetricRegistry]) != 1 {
		t.Errorf("after removal: %+v %+v", s, reg)
	}
}
