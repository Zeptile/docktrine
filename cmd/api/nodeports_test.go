package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/nodeports"
)

// The report on a node that can't be sampled: it says so, rather than that
// nobody connects.
func TestNodePortsReport(t *testing.T) {
	s := newServer(t)
	const path = "/api/nodes/eu-1/host-ports"
	if code, _ := s.do("deployer", "GET", path, ""); code != 403 {
		t.Errorf("a deployer read the report: %d", code)
	}
	if code, _ := s.do("admin", "GET", "/api/nodes/nope/host-ports", ""); code != 404 {
		t.Errorf("unknown node: %d", code)
	}
	for _, bad := range []string{"0", "61", "x"} {
		if code, _ := s.do("admin", "GET", path+"?seconds="+bad, ""); code != 400 {
			t.Errorf("%s seconds: %d", bad, code)
		}
	}
	code, text := s.do("admin", "GET", path+"?seconds=1", "")
	var r nodeports.Report
	if code != 200 || json.Unmarshal([]byte(text), &r) != nil {
		t.Fatalf("report: %d %s", code, text)
	}
	if r.Seconds != 0 || r.Connections == nil || r.Manifest == nil || r.HostNetwork == nil ||
		!strings.Contains(strings.Join(r.Warnings, " "), "weren't sampled") {
		t.Errorf("report: %s", text)
	}
}
