package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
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

// The switch: who may use it, what it refuses, and that a node off the
// network isn't recorded as closed.
func TestNodePortsSwitch(t *testing.T) {
	s := newServer(t)
	const path = "/api/nodes/eu-1/host-ports"
	if code, _ := s.do("deployer", "PUT", path, `{"closed": true}`); code != 403 {
		t.Errorf("a deployer closed them: %d", code)
	}
	for _, bad := range []string{`{}`, `{"closed": "yes"}`, `nope`} {
		if code, text := s.do("admin", "PUT", path, bad); code != 400 {
			t.Errorf("%s: %d %s", bad, code, text)
		}
	}
	if code, _ := s.do("admin", "PUT", "/api/nodes/nope/host-ports", `{"closed": true}`); code != 404 {
		t.Errorf("unknown node: %d", code)
	}
	if code, text := s.do("admin", "PUT", path, `{"closed": true}`); code != 409 || !strings.Contains(text, "network") {
		t.Errorf("off the network: %d %s", code, text)
	}
	n, err := s.db.GetServerByName("eu-1")
	if err != nil || n.PortsClosed {
		t.Errorf("recorded as closed: %+v, %v", n, err)
	}
	events, err := s.db.ListAudit(database.AuditFilter{Limit: 1})
	if err != nil || len(events) == 0 {
		t.Fatal(events, err)
	}
	if e := events[0]; e.Action != "server.host_ports" || e.Detail["before"] != "open" || e.Detail["after"] != "closed" || e.Outcome != database.AuditFailed {
		t.Errorf("audit: %+v", e)
	}
	// Declaring a port is host access
	spec := `{"app": "shop", "environment": "prod", "node": "eu-1", "image": "nginx", "host_ports": ["9100/tcp"]}`
	if code, text := s.do("deployer", "POST", "/api/deployments", spec); code != 403 || !strings.Contains(text, "9100/tcp") {
		t.Errorf("a deployer declared a port: %d %s", code, text)
	}
}
