package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/nodechecks"
)

// The checks of nodes and the gateway: who may ask, and which alerts they
// open, keep and resolve. Reading a machine for real:
// scripts/test-node-checks.sh.
func TestNodeChecks(t *testing.T) {
	s := newServer(t)
	h := s.startSampling()
	facts := map[string]nodechecks.Facts{}
	set := func(node string, change func(*nodechecks.Facts)) {
		f := nodechecks.Facts{Docker: "99.0.0", DockerOwn: true, Runc: "99.0.0", Options: []string{"name=seccomp,profile=builtin"}, Seccomp: "2"}
		change(&f)
		facts[node] = f
	}
	h.SetCheckReaders(
		func(_ context.Context, n *database.Server) nodechecks.Facts { return facts[n.Name] },
		func(context.Context, *database.Server, string) *nodechecks.Gateway {
			return &nodechecks.Gateway{Container: true, Published: []string{"0.0.0.0"}}
		})
	fine := func(*nodechecks.Facts) {}
	noSeccomp := func(f *nodechecks.Facts) { f.Seccomp = "0" }
	open := func(want ...string) {
		t.Helper()
		list, err := s.db.ListAlerts(false, 0)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, a := range list {
			if a.Kind == database.AlertNodeSecurity {
				got[a.Subject] = a.Severity
			}
		}
		for _, w := range want {
			subject, severity, _ := strings.Cut(w, ": ")
			if got[subject] != severity {
				t.Errorf("%q is %q, want %q", subject, got[subject], severity)
			}
			delete(got, subject)
		}
		if len(got) > 0 {
			t.Errorf("open too: %v", got)
		}
	}
	check := func() {
		t.Helper()
		if err := h.CheckNodes(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	set("eu-1", noSeccomp)
	set("", fine)
	check()
	// The gateway isn't a node here
	open("eu-1 seccomp: warning", "the gateway docktrine-port: warning")

	const path = "/api/nodes/eu-1/checks"
	s.wantDo(403, "servers.manage", "deployer", "GET", path, "")
	s.wantDo(403, "servers.manage", "node", "GET", "/api/gateway/checks", "")
	s.wantDo(404, "", "admin", "GET", "/api/nodes/nope/checks", "")
	s.wantDo(200, `"id":"seccomp","status":"failed"`, "admin", "GET", path, "")
	s.wantDo(200, `"node":"","gateway":true`, "admin", "GET", "/api/gateway/checks", "")
	s.wantDo(200, "node-security", "admin", "GET", "/api/alerts", "")
	if _, text := s.do("viewer", "GET", "/api/alerts", ""); strings.Contains(text, "node-security") {
		t.Errorf("a viewer sees %s", text)
	}

	// Not known any more isn't over
	set("eu-1", func(f *nodechecks.Facts) { f.Err = errors.New("away") })
	check()
	s.wantDo(200, `"error":"away"`, "admin", "GET", path, "")
	open("eu-1 seccomp: warning", "the gateway docktrine-port: warning")

	// Asking by hand updates that node's only
	set("eu-1", func(f *nodechecks.Facts) {
		f.Warnings = []string{"API is accessible on http://0.0.0.0:2375 without encryption."}
	})
	s.wantDo(200, `"id":"docker-api","status":"failed"`, "admin", "GET", path, "")
	open("eu-1 docker-api: critical", "the gateway docktrine-port: warning")

	// A node that's gone has none
	set("eu-1", noSeccomp)
	if _, err := s.db.Exec(`DELETE FROM servers`); err != nil {
		t.Fatal(err)
	}
	check()
	open("the gateway docktrine-port: warning")
}
