package main

import (
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
)

// A node's minimum: who may set it, that going below it is host access, and
// that raising it lists what runs below.
func TestNodeMinimum(t *testing.T) {
	s := newServer(t)
	const path = "/api/nodes/eu-1/minimum"
	s.wantDo(200, `"minimum":"default"`, "admin", "GET", path, "")
	s.wantDo(200, `"minimum_profile":"default"`, "deployer", "GET", "/api/nodes/eu-1", "")
	s.wantDo(403, "servers.manage", "deployer", "GET", path, "")
	s.wantDo(403, "servers.manage", "deployer", "PUT", path, `{"minimum":"docker"}`)
	s.wantDo(404, "", "admin", "PUT", "/api/nodes/nope/minimum", `{"minimum":"strict"}`)
	for _, bad := range []string{`{}`, `{"minimum":"none"}`, `nope`} {
		s.wantDo(400, "minimum", "admin", "PUT", path, bad)
	}
	s.wantDo(400, "profile", "admin", "GET", path+"?profile=x", "")

	spec := func(security string) string {
		return `{"app":"shop","environment":"production","node":"eu-1","image":"nginx","port":80,"security":` + security + `}`
	}
	s.wantDo(403, "below eu-1's minimum", "deployer", "POST", "/api/deployments/", spec(`"docker"`))
	s.wantDo(403, "with NET_RAW", "deployer", "POST", "/api/deployments/", spec(`{"cap_add":["NET_RAW"]}`))
	s.wantDo(200, `"status":"failed","title":"Below eu-1's security minimum"`, "deployer", "POST", "/api/launch/preflight",
		`{"node":"eu-1","app":"shop","environment":"production","security":"docker"}`)

	env, err := s.db.GetEnvironment("shop", "production")
	if err != nil {
		t.Fatal(err)
	}
	dep, err := s.db.CreateDeployment(env, &manifest.Spec{App: "shop", Environment: "production", Node: "eu-1", Image: "nginx",
		Security: &manifest.Security{Profile: "default"}}, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.SetCurrentDeployment(env.ID, dep.ID); err != nil {
		t.Fatal(err)
	}
	s.wantDo(200, `"below":[]`, "admin", "GET", path, "")
	s.wantDo(200, `"app":"shop"`, "admin", "GET", path+"?profile=strict", "")
	s.wantDo(200, `"runs with the default profile"`, "admin", "PUT", path, `{"minimum":"strict"}`)
	s.wantDo(200, `"minimum":"strict","below":["runs with the default profile"]`, "viewer", "GET", "/api/apps/shop/production/security", "")
	s.wantDo(403, "below eu-1's minimum", "deployer", "POST", "/api/deployments/", spec(`"default"`))
	s.wantDo(403, "apps.deploy_host", "deployer", "POST", "/api/containers/create?server=eu-1", `{"image":"nginx"}`)

	events, err := s.db.ListAudit(database.AuditFilter{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range events {
		found = found || e.Action == "server.minimum" && e.Detail["before"] == "default" && e.Detail["after"] == "strict" && e.Outcome == database.AuditOK
	}
	if !found {
		t.Error("raising it isn't in the audit log")
	}
}

// Lowering it, and going below it, ask to confirm; raising it doesn't.
func TestMinimumAsksToConfirm(t *testing.T) {
	s := newServer(t).administrator("ora")
	b := s.browser("203.0.113.150")
	b.login(200)
	b.wait()
	const path = "/api/nodes/eu-1/minimum"
	b.want(200, `"minimum":"strict"`, "PUT", path, `{"minimum":"strict"}`)
	b.want(403, `"confirm":true`, "PUT", path, `{"minimum":"docker"}`)
	b.want(403, `"confirm":true`, "POST", "/api/deployments/", `{"app":"shop","environment":"production","node":"eu-1","image":"nginx","port":80,"security":"default"}`)
	b.want(403, `"confirm":true`, "POST", "/api/containers/create?server=eu-1", `{"image":"nginx"}`)
	if n, err := s.db.GetServerByName("eu-1"); err != nil || n.MinimumProfile != "strict" {
		t.Errorf("%+v %v", n, err)
	}
}

func TestTrySecurityRefuses(t *testing.T) {
	s := newServer(t)
	const path = "/api/apps/shop/production/security/try"
	s.wantDo(403, "apps.deploy", "viewer", "POST", path, `{"security":"strict"}`)
	s.wantDo(400, "no successful deployment", "scoped", "POST", path, `{"security":"strict"}`)
	for _, bad := range []string{`{}`, `nope`, `{"security":{"user":"1"}}`} {
		s.wantDo(400, "", "scoped", "POST", path, bad)
	}
	for _, q := range []string{`UPDATE deployments SET status = '` + database.DeploymentSucceeded + `', spec = json_set(spec, '$.security', json('{"profile":"default"}'))`,
		`UPDATE environments SET current_deployment_id = (SELECT id FROM deployments WHERE environment_id = environments.id)`} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s.wantDo(400, "runs with that already", "scoped", "POST", path, `{"security":"default"}`)
	s.wantDo(400, "a looser one is a deploy", "scoped", "POST", path, `{"security":"docker"}`)
	s.wantDo(400, "must be docker, default or strict", "scoped", "POST", path, `{"security":"tight"}`)
	s.wantDo(400, "minutes", "scoped", "POST", path, `{"security":"strict","minutes":100}`)
	s.quarantined("shop")
	if text := s.wantDo(409, "quarantine", "scoped", "POST", path, `{"security":"strict"}`); strings.Contains(text, "trial") {
		t.Error(text)
	}
}
