package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/lb/patches"
)

// fixture is a patches directory with VP-0005, VP-0006 withdrawn, and a
// list with LP-0003: VP-0001's rules, renumbered, as an install has it.
func fixture(t *testing.T) (dir string, p promotion, lp localRecord) {
	t.Helper()
	dir = t.TempDir()
	src, err := patches.ReadFile("../../lb/patches/VP-0005")
	if err != nil {
		t.Fatal(err)
	}
	if err := write(filepath.Join(dir, "VP-0005"), src); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, patches.WithdrawnFile), []byte(`{"withdrawn": [{"id": "VP-0006", "cves": ["CVE-2024-0001"], "date": "2026-12-01", "reason": "caught ordinary uploads"}]}`), 0o644)

	f, err := patches.ReadFile("../../lb/patches/VP-0001")
	if err != nil {
		t.Fatal(err)
	}
	f.ID = "LP-0003"
	if f.Rules, err = renumber(f.Rules, "VP-0001", "LP-0003"); err != nil {
		t.Fatal(err)
	}
	if err := f.Check(); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	lp = localRecord{ID: "LP-0003", File: *f, Enabled: true, AddedAt: now.Add(-10 * 24 * time.Hour),
		DetectUntil: now.Add(4 * 24 * time.Hour), Test: json.RawMessage(`{"passed": true}`)}
	p = promotion{dir: dir, id: "", minDetect: MinDetect, now: now,
		record: []byte(`{"install": "a homelab: Next.js shop, Gitea, Nextcloud", "requests": 1200000, "matches": 4,
			"false_positives": [{"event": 812, "note": "a health check sent the header; fixed the patch, tested again", "cleared": true}]}`)}
	return dir, p, lp
}

func list(t *testing.T, lp ...localRecord) []byte {
	b, err := json.Marshal(map[string]any{"patches": lp, "next_id": "LP-0004"})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPromote(t *testing.T) {
	dir, p, lp := fixture(t)
	p.list = list(t, lp)
	f, err := p.run()
	if err != nil {
		t.Fatal(err)
	}
	// After VP-0005 and the withdrawn VP-0006
	if f.ID != "VP-0007" || !strings.Contains(f.Rules, "id:3000700") || strings.Contains(f.Rules, "id:4000") {
		t.Fatalf("%s:\n%s", f.ID, f.Rules)
	}
	got, err := patches.ReadFile(filepath.Join(dir, "VP-0007"))
	if err != nil {
		t.Fatal(err)
	}
	if err := got.Check(); err != nil {
		t.Fatal(err)
	}
	e := got.Evidence
	if e == nil || e.From != "LP-0003" || e.DetectDays != 10 || e.Requests != 1200000 || e.Matches != 4 ||
		len(e.FalsePositives) != 1 || e.PromotedAt != "2026-12-19" {
		t.Fatalf("evidence %+v", e)
	}
	// The set builds, without the evidence
	s, err := patches.Build(os.DirFS(dir), "2026-12-19")
	if err != nil || len(s.Patches) != 2 || s.Patches[1].ID != "VP-0007" {
		t.Fatalf("%+v %v", s, err)
	}
	b, _ := s.Marshal()
	if strings.Contains(string(b), "evidence") {
		t.Error("the evidence went into the set")
	}
	var sb strings.Builder
	summary(&sb, f)
	for _, want := range []string{"## VP-0007", "| In detect | 10.0 days", "Event 812", "request-template"} {
		if !strings.Contains(sb.String(), want) {
			t.Errorf("summary lacks %q:\n%s", want, sb.String())
		}
	}
	// Promoted once: there again, it's VP-0008, never over VP-0007
	if f, err := p.run(); err != nil || f.ID != "VP-0008" {
		t.Fatalf("again: %v %v", f, err)
	}
}

func TestPromoteRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		change func(p *promotion, lp *localRecord)
		want   string
	}{
		"short detect": {func(p *promotion, lp *localRecord) { lp.AddedAt = p.now.Add(-6 * 24 * time.Hour) }, "only logged for 6.0 days"},
		"promoted early": {func(p *promotion, lp *localRecord) {
			t := lp.AddedAt.Add(3 * 24 * time.Hour)
			lp.PromotedAt = &t
		}, "only logged for 3.0 days"},
		"open false positive": {func(p *promotion, lp *localRecord) {
			p.record = []byte(`{"install": "x", "requests": 10, "matches": 2, "false_positives": [{"event": 5, "note": "a search", "cleared": false}, {"event": 6, "note": "ok", "cleared": true}]}`)
		}, "still open (events 5)"},
		"off":         {func(p *promotion, lp *localRecord) { lp.Enabled = false }, "switched off"},
		"no test":     {func(p *promotion, lp *localRecord) { lp.Test = nil }, "no passed test"},
		"no requests": {func(p *promotion, lp *localRecord) { p.record = []byte(`{"install": "x", "matches": 0}`) }, "requests is required"},
		"unknown":     {func(p *promotion, lp *localRecord) { p.record = []byte(`{"install": "x", "requests": 1, "fps": []}`) }, "unknown field"},
		"more fps": {func(p *promotion, lp *localRecord) {
			p.record = []byte(`{"install": "x", "requests": 1, "matches": 0, "false_positives": [{"event": 5, "note": "n", "cleared": true}]}`)
		}, "1 false positives, but 0 matches"},
		"not in list":  {func(p *promotion, lp *localRecord) { p.id = "LP-0009" }, "isn't in the list"},
		"official one": {func(p *promotion, lp *localRecord) { lp.ID, lp.File.ID = "VP-0001", "VP-0001" }, "isn't a local patch"},
	} {
		dir, p, lp := fixture(t)
		c.change(&p, &lp)
		p.list = list(t, lp)
		_, err := p.run()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "VP-0007")); err == nil {
			t.Errorf("%s: written", name)
		}
	}
}

func TestWithdrawnChecks(t *testing.T) {
	dir, _, _ := fixture(t)
	if _, err := patches.Build(os.DirFS(dir), "2026-12-19"); err != nil {
		t.Fatal(err)
	}
	for name, w := range map[string]string{
		"its directory is still there": `{"withdrawn": [{"id": "VP-0005", "cves": [], "date": "2026-12-01", "reason": "r"}]}`,
		"needs a date":                 `{"withdrawn": [{"id": "VP-0006", "cves": [], "date": "", "reason": "r"}]}`,
		"twice":                        `{"withdrawn": [{"id": "VP-0006", "date": "2026-12-01", "reason": "r"}, {"id": "VP-0006", "date": "2026-12-01", "reason": "r"}]}`,
		"isn't VP-":                    `{"withdrawn": [{"id": "LP-0006", "date": "2026-12-01", "reason": "r"}]}`,
	} {
		os.WriteFile(filepath.Join(dir, patches.WithdrawnFile), []byte(w), 0o644)
		if _, err := patches.Build(os.DirFS(dir), "2026-12-19"); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
