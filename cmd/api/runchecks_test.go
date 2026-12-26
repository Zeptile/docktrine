package main

import (
	"context"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/runchecks"
)

// The checks of what runs: the alerts they open, keep and resolve, who sees
// them, and accepting a container. Reading and judging real containers:
// scripts/test-container-checks.sh.
func TestContainerChecks(t *testing.T) {
	s := newServer(t)
	h := s.startSampling()
	reports := map[string]*runchecks.Report{}
	set := func(errText string, list ...runchecks.Container) {
		reports["eu-1"] = &runchecks.Report{Node: "eu-1", Error: errText, Containers: list}
	}
	h.SetContainerCheck(func(_ context.Context, n *database.Server) *runchecks.Report {
		if r := reports[n.Name]; r != nil {
			return r
		}
		return &runchecks.Report{Node: n.Name}
	})
	check := func(want string) {
		t.Helper()
		if err := h.CheckContainers(context.Background()); err != nil {
			t.Fatal(err)
		}
		list, err := s.db.ListAlerts(false, 0)
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, a := range list {
			if a.Kind == database.AlertContainerLooser {
				got = append(got, a.Severity+" "+a.Subject)
			}
		}
		if strings.Join(got, ", ") != want {
			t.Errorf("open: %q, want %q", got, want)
		}
	}
	loose := runchecks.Container{Status: runchecks.Looser, Name: "shop-web", App: "shop", Env: "production", More: []string{"has no limit on processes"}}
	agent := runchecks.Container{Status: runchecks.Foreign, Name: "agent", Image: "agent:1", Reaches: []string{"is privileged"}}

	set("", loose, agent)
	check("warning eu-1 shop/production")
	loose.More, loose.Reaches = []string{"is privileged"}, []string{"is privileged"}
	set("", loose, agent)
	check("critical eu-1 shop/production")
	set("away")
	check("critical eu-1 shop/production")
	set("", runchecks.Container{Status: runchecks.Unknown, App: "shop", Env: "production"})
	check("critical eu-1 shop/production")

	for user, sees := range map[string]bool{"admin": true, "viewer": true, "blog": false} {
		if _, ok := s.keys[user]; !ok {
			continue
		}
		if _, text := s.do(user, "GET", "/api/alerts", ""); strings.Contains(text, "container-looser") != sees {
			t.Errorf("%s sees %s", user, text)
		}
	}
	set("", agent)
	check("")

	const path = "/api/nodes/eu-1/container-checks"
	s.wantDo(200, `"status":"foreign"`, "admin", "GET", path, "")
	s.wantDo(403, "servers.manage", "deployer", "GET", path, "")
	s.wantDo(403, "servers.manage", "deployer", "POST", path+"/accept", `{"container":"agent","reason":"ours"}`)
	s.wantDo(400, "reason", "admin", "POST", path+"/accept", `{"container":"agent","reason":" "}`)
	s.wantDo(404, "nothing to accept", "admin", "POST", path+"/accept", `{"container":"nope","reason":"ours"}`)
	s.wantDo(201, `"reason":"ours"`, "admin", "POST", path+"/accept", `{"container":"agent","reason":"ours"}`)
	server, _ := s.db.GetServerByName("eu-1")
	accepted, err := s.db.AcceptedContainers(server)
	if err != nil || !accepted["agent"].Covers(&agent) {
		t.Errorf("accepted: %+v, %v", accepted, err)
	}
	set("", loose)
	s.wantDo(409, "deploy that again", "admin", "POST", path+"/accept", `{"container":"shop-web","reason":"ours"}`)
	// Asking by hand opens it too
	s.wantDo(200, "container-looser", "admin", "GET", "/api/alerts", "")
	set("away")
	s.wantDo(502, "away", "admin", "POST", path+"/accept", `{"container":"agent","reason":"ours"}`)
	s.wantDo(204, "", "admin", "DELETE", path+"/accept/agent", "")
	s.wantDo(404, "isn't accepted", "admin", "DELETE", path+"/accept/agent", "")

	// A node that's gone has none, and takes what was accepted there along
	set("", loose)
	if err := s.db.AcceptContainer(server, &runchecks.Acceptance{Container: "agent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DELETE FROM servers`); err != nil {
		t.Fatal(err)
	}
	check("")
	if accepted, err := s.db.AcceptedContainers(server); err != nil || len(accepted) > 0 {
		t.Errorf("left: %v, %v", accepted, err)
	}
}
