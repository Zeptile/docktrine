package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/cmd/api/handlers"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/isolation"
)

// The switch and the report, against a node whose Docker answers with no
// containers.
func TestIsolationSwitch(t *testing.T) {
	s := newServer(t)
	isolated := func() bool {
		t.Helper()
		n, err := s.db.GetServerByName("eu-1")
		if err != nil {
			t.Fatal(err)
		}
		return n.Isolated
	}
	// New nodes start with it on
	if !isolated() {
		t.Fatal("eu-1 isn't isolated")
	}
	if code, _ := s.do("deployer", "PUT", "/api/nodes/eu-1/isolation", `{"on": false}`); code != 403 {
		t.Fatalf("a deployer turned it off: %d", code)
	}
	for _, bad := range []string{`{}`, `{"on": "yes"}`, `nope`} {
		if code, text := s.do("admin", "PUT", "/api/nodes/eu-1/isolation", bad); code != 400 {
			t.Errorf("%s: %d %s", bad, code, text)
		}
	}
	if code, _ := s.do("admin", "PUT", "/api/nodes/nope/isolation", `{"on": false}`); code != 404 {
		t.Errorf("unknown node: %d", code)
	}

	code, text := s.do("admin", "PUT", "/api/nodes/eu-1/isolation", `{"on": false}`)
	var res handlers.IsolationResult
	if code != 200 || json.Unmarshal([]byte(text), &res) != nil || res.Isolated || res.Node != "eu-1" || res.Moved == nil {
		t.Fatalf("off: %d %s", code, text)
	}
	if isolated() {
		t.Fatal("still isolated")
	}
	events, err := s.db.ListAudit(database.AuditFilter{Limit: 1})
	if err != nil || len(events) == 0 {
		t.Fatal(events, err)
	}
	if e := events[0]; e.Action != "server.isolation" || e.Detail["before"] != "on" || e.Detail["after"] != "off" || e.Outcome != database.AuditOK {
		t.Errorf("audit: %+v", e)
	}

	if code, _ := s.do("viewer", "GET", "/api/nodes/eu-1/isolation", ""); code != 403 {
		t.Errorf("a viewer read the report: %d", code)
	}
	if code, _ := s.do("admin", "GET", "/api/nodes/eu-1/isolation?seconds=99", ""); code != 400 {
		t.Errorf("99 seconds: %d", code)
	}
	code, text = s.do("admin", "GET", "/api/nodes/eu-1/isolation?seconds=1", "")
	var report isolation.Report
	if code != 200 || json.Unmarshal([]byte(text), &report) != nil || report.Isolated || report.Talks == nil || report.Redeploy == nil {
		t.Fatalf("report: %d %s", code, text)
	}
	// The test node's agent can't be reached: it says so
	if report.Seconds != 0 || len(report.Warnings) == 0 || !strings.Contains(strings.Join(report.Warnings, " "), "sampl") {
		t.Errorf("report: %s", text)
	}
}
