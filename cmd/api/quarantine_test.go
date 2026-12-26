package main

import (
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
)

// quarantined records an app's production environment as in quarantine,
// without a node having done anything.
func (s *server) quarantined(app string) {
	s.t.Helper()
	env, err := s.db.GetEnvironment(app, "production")
	if err != nil {
		s.t.Fatal(err)
	}
	if err := s.db.PutInQuarantine(env.ID, "odd traffic", "test", time.Now()); err != nil {
		s.t.Fatal(err)
	}
}

func TestQuarantineRefusesTheRest(t *testing.T) {
	s := newServer(t)
	for _, q := range []string{`UPDATE deployments SET status = '` + database.DeploymentSucceeded + `'`,
		`UPDATE environments SET current_deployment_id = (SELECT id FROM deployments WHERE environment_id = environments.id)`} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	const shop, blog = "/api/apps/shop/production", "/api/apps/blog/production"
	s.wantDo(409, "isn't in quarantine", "scoped", "POST", shop+"/quarantine/lift", `{"how":"resume"}`)
	s.wantDo(200, `"quarantined":false`, "viewer", "GET", shop+"/quarantine", "")
	s.quarantined("shop")

	s.wantDo(200, `"reason":"odd traffic"`, "viewer", "GET", shop+"/quarantine", "")
	s.wantDo(200, `"quarantine":"on"`, "viewer", "GET", shop, "")
	for _, r := range []struct{ method, path, body string }{
		{"POST", "/api/containers/start/shop-web?server=eu-1", ""},
		{"POST", "/api/containers/stop/shop-web?server=eu-1", ""},
		{"POST", "/api/containers/restart/shop-web?server=eu-1", ""},
		{"GET", "/api/containers/shop-web/shell?server=eu-1", ""},
		{"POST", "/api/deployments/", `{"app":"shop","environment":"production","node":"eu-1","image":"nginx","port":80}`},
		{"POST", shop + "/scale", `{"replicas":1}`},
		{"POST", shop + "/backups", ""},
		{"DELETE", shop, ""},
	} {
		s.wantDo(409, "quarantine", "admin", r.method, r.path, r.body)
	}
	if env, err := s.db.GetEnvironment("shop", "production"); err != nil || env == nil {
		t.Fatalf("destroyed all the same: %v", err)
	}

	// Lifting it says how, and is for who may stop the app
	s.wantDo(400, "resume", "scoped", "POST", shop+"/quarantine/lift", "{}")
	s.wantDo(403, "containers.control", "viewer", "POST", shop+"/quarantine/lift", `{"how":"resume"}`)
	s.wantDo(403, "containers.control", "viewer", "POST", shop+"/quarantine", "")
	s.wantDo(400, "too long", "scoped", "POST", shop+"/quarantine", `{"reason":"`+strings.Repeat("a", 2000)+`"}`)

	// Another app's is its own
	s.quarantined("blog")
	s.wantDo(403, "", "scoped", "POST", blog+"/quarantine/lift", `{"how":"resume"}`)
}
