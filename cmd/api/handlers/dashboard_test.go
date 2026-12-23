package handlers

import (
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
)

const gib = 1 << 30

func TestProjectDisk(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	// 3 GiB a day for a week, ending at 182 of 200 GiB
	used := []database.Point{}
	for h := 7 * 24; h >= 0; h -= 6 {
		used = append(used, database.Point{At: now.Add(-time.Duration(h) * time.Hour), Value: float64(182*gib - int64(h)*gib/8)})
	}
	u := &deploy.Usage{DiskTotal: 200 * gib, DiskUsed: 182 * gib}
	perDay, fills := projectDisk(used, u, now)
	if perDay < 2.99*gib || perDay > 3.01*gib {
		t.Errorf("growth %v GiB a day", perDay/gib)
	}
	if fills == nil || fills.Sub(now).Hours()/24 < 5.9 || fills.Sub(now).Hours()/24 > 6.1 {
		t.Errorf("fills at %v", fills)
	}

	// Shrinking, or too little history, projects nothing
	flat := []database.Point{{At: now.Add(-48 * time.Hour), Value: 190 * gib}, {At: now, Value: 182 * gib}}
	if _, fills := projectDisk(flat, u, now); fills != nil {
		t.Errorf("shrinking disk fills at %v", fills)
	}
	if _, fills := projectDisk(used[len(used)-2:], u, now); fills != nil {
		t.Error("projected from six hours")
	}
}

func TestAverage(t *testing.T) {
	at := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	got := average([]database.Point{{At: at, Value: 10}, {At: at.Add(time.Hour), Value: 20}, {At: at.Add(7 * time.Hour), Value: 50}}, 6*time.Hour)
	if len(got) != 2 || got[0].Value != 15 || got[1].Value != 50 || !got[1].At.Equal(at.Add(6*time.Hour)) {
		t.Errorf("%+v", got)
	}
}

func TestAccessDayAndAttention(t *testing.T) {
	now := time.Date(2026, 12, 9, 14, 40, 0, 0, time.UTC)
	events := []database.AuditEvent{
		{At: now.Add(-time.Hour), Actor: "maya", Via: "session", Action: "env.deploy", Outcome: database.AuditOK},
		{At: now.Add(-2 * time.Hour), Actor: "jonas", Via: "session", Action: "env.destroy", Outcome: database.AuditDenied},
	}
	for i := 0; i < 7; i++ {
		events = append(events, database.AuditEvent{At: now.Add(-3 * time.Hour), Actor: "admin", Via: "anonymous", IP: "45.155.204.17", Action: "auth.login_failed", Outcome: database.AuditDenied})
	}
	events = append(events, database.AuditEvent{At: now, Actor: "maya", Via: "anonymous", Action: "auth.login", Outcome: database.AuditOK})
	a := accessDay(events, now)
	if a.Actions != 2 || a.Actors != 1 || a.Denied != 1 || a.BadSignIns != 7 || a.Hours[23].Actions != 1 || a.Hours[22].Actions != 1 || a.Hours[20].BadSignIns != 7 {
		t.Errorf("%+v", a)
	}

	good := now.Add(-time.Hour)
	stale := now.Add(-9 * 24 * time.Hour)
	fills := now.Add(6 * 24 * time.Hour)
	current := int64(412)
	d := &Dashboard{
		Servers: []DashboardServer{
			{Name: "prod-1", Usage: &deploy.Usage{DiskTotal: 200, DiskUsed: 100, MemTotal: 10, MemUsed: 5}},
			{Name: "prod-2", Usage: &deploy.Usage{DiskTotal: 200 * gib, DiskUsed: 182 * gib, MemTotal: 10, MemUsed: 5}, GrowthPerDay: 3 * gib, FillsAt: &fills},
			{Name: "edge-1", Error: "connection refused"},
		},
		Backups: []DashboardBackup{
			{App: "billing", Env: "prod", LastGood: &stale, LastError: "not enough space"},
			{App: "shop", Env: "prod", LastGood: &good},
		},
		Access: a,
	}
	envs := []database.Environment{{ID: 1, App: "shop", Name: "prod", CurrentDeploymentID: &current}}
	latest := map[int64]*database.Deployment{1: {ID: 418, Status: database.DeploymentFailed, Message: "web is unhealthy."}}
	got := attention(d, envs, latest, nil, now)
	var lines []string
	for _, it := range got {
		lines = append(lines, it.Severity+" "+it.Subject+" "+it.Title)
	}
	want := []string{
		"failed shop/prod deploy #418 failed",
		"failed prod-2 disk 91% full",
		"failed edge-1 can't be reached",
		"warning billing/prod no backup for 9 days",
		"warning 45.155.204.17 7 failed sign-ins",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s", strings.Join(lines, "\n"))
	}
	if !strings.Contains(got[0].Detail, "#412 is still serving") || !strings.Contains(got[1].Detail, "3.0 GiB a day") {
		t.Errorf("details %q, %q", got[0].Detail, got[1].Detail)
	}
}
