package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/cmd/api/handlers"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/manifest"
)

// Live grants: shop/production provides a service nobody is allowed to in
// its file, blog/production uses it. scoped may deploy shop only.
func TestLiveGrants(t *testing.T) {
	s := newServer(t)
	current := func(spec manifest.Spec) {
		spec.Node, spec.Image = "eu-1", "nginx"
		env, err := s.db.UpsertEnvironment(&spec)
		if err != nil {
			t.Fatal(err)
		}
		dep, err := s.db.CreateDeployment(env, &spec, "test")
		if err == nil {
			err = s.db.SetCurrentDeployment(env.ID, dep.ID)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	current(manifest.Spec{App: "shop", Environment: "production", Private: []manifest.PrivateService{{Port: 5432}}})
	current(manifest.Spec{App: "blog", Environment: "production", Uses: []string{"shop/production"}})

	change := func(who, method, path, body string, wantCode int) handlers.LinkChange {
		t.Helper()
		code, text := s.do(who, method, path, body)
		var out handlers.LinkChange
		if code != wantCode {
			t.Fatalf("%s %s as %s: %d %s, want %d", method, path, who, code, text, wantCode)
		}
		if code == 200 {
			if err := json.Unmarshal([]byte(text), &out); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}
	state := func(c handlers.LinkChange) string {
		t.Helper()
		if len(c.Links) != 1 {
			t.Fatalf("links: %+v", c.Links)
		}
		return c.Links[0].State
	}
	lastAudit := func(action, consumer, before, after string) {
		t.Helper()
		events, err := s.db.ListAudit(database.AuditFilter{Limit: 1})
		if err != nil || len(events) == 0 {
			t.Fatal(events, err)
		}
		e := events[0]
		if e.Action != action || e.Target != "env:shop/production" || e.Actor != "scoped" || e.Outcome != database.AuditOK ||
			e.Detail["consumer"] != consumer || e.Detail["before"] != before || e.Detail["after"] != after {
			t.Errorf("audit: %s %s %s %s %v, want %s of %s: %s → %s", e.Actor, e.Action, e.Target, e.Outcome, e.Detail, action, consumer, before, after)
		}
	}
	approve, revoke := "/api/apps/shop/production/links/approve", "/api/apps/shop/production/links/revoke"
	lift := "/api/apps/shop/production/links?consumer="

	// Only the provider's deployers
	change("viewer", "POST", approve, `{"consumer": "blog/production"}`, 403)
	change("scoped", "POST", "/api/apps/blog/production/links/approve", `{"consumer": "shop/production"}`, 403)
	for _, bad := range []string{`{}`, `{"consumer": "blog"}`, `{"consumer": "Blog/x"}`, `{"consumer": "shop/production"}`} {
		change("scoped", "POST", approve, bad, 400)
	}
	change("scoped", "POST", "/api/apps/shop/nope/links/approve", `{"consumer": "blog/production"}`, 404)

	c := change("scoped", "POST", approve, `{"consumer": "blog/production"}`, 200)
	if state(c) != links.StateAllowed || c.Decision == nil || c.Decision.Revoked || !strings.HasPrefix(c.Decision.By, "scoped") || len(c.Warnings) != 0 {
		t.Errorf("approved: %+v", c)
	}
	lastAudit("link.approve", "blog/production", "none", "granted")

	// A broader revocation wins over the grant, until it's lifted
	c = change("scoped", "POST", revoke, `{"consumer": "blog/*"}`, 200)
	if state(c) != links.StateRevoked || c.Links[0].Decision.Consumer.Environment != "*" {
		t.Errorf("revoked: %+v", c)
	}
	lastAudit("link.revoke", "blog/*", "none", "revoked")
	c = change("scoped", "POST", approve, `{"consumer": "blog/production"}`, 200)
	if state(c) != links.StateRevoked || len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], "blog/* is revoked") {
		t.Errorf("approved under a revocation: %+v", c)
	}
	if c = change("scoped", "DELETE", lift+"blog/*", "", 200); state(c) != links.StateAllowed || c.Decision != nil {
		t.Errorf("lifted: %+v", c)
	}
	lastAudit("link.lift", "blog/*", "revoked", "none")
	change("scoped", "DELETE", lift+"blog/*", "", 404)

	// Taking back the grant leaves it to the files: pending
	if c = change("scoped", "DELETE", lift+"blog/production", "", 200); state(c) != links.StatePending || c.Links[0].Reason != links.ReasonNotAllowed {
		t.Errorf("grant taken back: %+v", c)
	}
	lastAudit("link.lift", "blog/production", "granted", "none")

	// A grant ahead of any use says so
	if c = change("scoped", "POST", approve, `{"consumer": "news/preview"}`, 200); len(c.Links) != 0 || len(c.Warnings) != 1 {
		t.Errorf("grant ahead of use: %+v", c)
	}

	// Listing: the link, as both sides' viewers see it, and the grant
	for _, q := range []string{"", "?app=shop", "?app=blog&env=production"} {
		code, text := s.do("viewer", "GET", "/api/links"+q, "")
		var view handlers.LinksView
		if code != 200 || json.Unmarshal([]byte(text), &view) != nil || len(view.Links) != 1 || view.Links[0].Consumer.App != "blog" {
			t.Errorf("links%s: %d %s", q, code, text)
		}
		if wantGrant := q != "?app=blog&env=production"; (len(view.Decisions) == 1) != wantGrant {
			t.Errorf("links%s: decisions %+v", q, view.Decisions)
		}
	}
	if _, text := s.do("viewer", "GET", "/api/links?app=other", ""); !strings.Contains(text, `"links":[]`) {
		t.Errorf("another app's links: %s", text)
	}
}
