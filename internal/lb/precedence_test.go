package lb

import (
	"errors"
	"testing"
)

func TestPrecedence(t *testing.T) {
	env := int64(4)
	system := httpRoute(1, "docktrine", "docktrine.example.com")
	system.Source = SourceSystem

	wild := httpRoute(2, "dev wildcard", "*.dev.example.com")
	exact := httpRoute(3, "notes", "notes.dev.example.com")
	exact.Source, exact.EnvironmentID = SourceGenerated, &env
	api := httpRoute(4, "notes api", "notes.dev.example.com")
	api.Match.PathPrefixes = []string{"/api"}
	apiV2 := httpRoute(5, "notes api v2", "notes.dev.example.com")
	apiV2.Match.PathPrefixes = []string{"/api/v2"}
	posts := httpRoute(6, "notes api writes", "notes.dev.example.com")
	posts.Match = Match{PathPrefixes: []string{"/api"}, Methods: []string{"POST"}}
	low := httpRoute(7, "tenant b", "app.example.com")
	low.Match.Headers = map[string][]string{"X-Tenant": {"b"}}
	high := httpRoute(8, "tenant b canary", "app.example.com")
	high.Match.Headers = map[string][]string{"X-Tenant": {"b"}}
	high.Priority = 10
	disabled := httpRoute(9, "off", "off.example.com")
	disabled.Enabled = false
	// Lists an exact hostname and a wildcard: each sorts on its own
	mixed := httpRoute(10, "mixed", "*.lab.example.com", "nas.lab.example.com")

	// Older routes first in the input, to show order comes from the rules
	routes := []Route{mixed, disabled, high, low, posts, apiV2, api, exact, wild, system}

	var got []string
	for _, r := range Rules(routes) {
		got = append(got, r.Route.Name+" "+r.Hostname+r.PathPrefix)
	}
	want := []string{
		"docktrine docktrine.example.com",
		"notes api v2 notes.dev.example.com/api/v2",
		"notes api writes notes.dev.example.com/api",
		"notes api notes.dev.example.com/api",
		"tenant b canary app.example.com",
		"tenant b app.example.com",
		"notes notes.dev.example.com",
		"mixed nas.lab.example.com",
		"dev wildcard *.dev.example.com",
		"mixed *.lab.example.com",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d rules:\n%v", len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("rule %d: got %q, want %q", i, got[i], want[i])
		}
	}

	for _, c := range []struct {
		host, method, path string
		headers            map[string][]string
		want               string
	}{
		{"notes.dev.example.com", "GET", "/", nil, "notes"},
		{"notes.dev.example.com", "GET", "/api", nil, "notes api"},
		{"notes.dev.example.com", "GET", "/apix", nil, "notes"},
		{"notes.dev.example.com", "POST", "/api/items", nil, "notes api writes"},
		{"notes.dev.example.com", "POST", "/api/v2/items", nil, "notes api v2"},
		{"Other.Dev.Example.com", "GET", "/", nil, "dev wildcard"},
		{"a.b.dev.example.com", "GET", "/", nil, ""},
		{"app.example.com", "GET", "/", map[string][]string{"x-tenant": {"b"}}, "tenant b canary"},
		{"app.example.com", "GET", "/", map[string][]string{"x-tenant": {"a"}}, ""},
		{"off.example.com", "GET", "/", nil, ""},
		{"nas.lab.example.com", "GET", "/", nil, "mixed"},
	} {
		got := ""
		if r := Find(routes, c.host, c.method, c.path, c.headers); r != nil {
			got = r.Route.Name
		}
		if got != c.want {
			t.Errorf("%s %s%s: got %q, want %q", c.method, c.host, c.path, got, c.want)
		}
	}
}

func TestConflicts(t *testing.T) {
	envA, envB := int64(1), int64(2)
	gen := func(id int64, env *int64, hosts ...string) Route {
		r := httpRoute(id, "gen", hosts...)
		r.Source, r.EnvironmentID = SourceGenerated, env
		return r
	}
	shop := gen(1, &envA, "shop.example.com")
	custom := httpRoute(2, "nas", "nas.example.com")
	custom.Match.PathPrefixes = []string{"/photos"}
	imported := httpRoute(3, "wiki", "wiki.example.com")
	imported.Source = SourceImported
	existing := []Route{shop, custom, imported}

	conflict := func(name string, r Route, wantConflict bool) {
		t.Helper()
		err := CheckConflicts(r, existing)
		var ce *ConflictError
		if wantConflict != errors.As(err, &ce) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	conflict("another env takes a hostname", gen(0, &envB, "shop.example.com"), true)
	conflict("same env redeploys", gen(1, &envA, "shop.example.com", "www.shop.example.com"), false)
	conflict("same env, new route row", gen(0, &envA, "shop.example.com"), true)
	conflict("custom takes a generated hostname", httpRoute(0, "x", "shop.example.com"), true)
	conflict("generated takes a custom hostname", gen(0, &envB, "nas.example.com"), true)
	conflict("custom and imported share an owner, same paths", httpRoute(0, "x", "wiki.example.com"), true)

	other := httpRoute(0, "nas music", "nas.example.com")
	other.Match.PathPrefixes = []string{"/music"}
	conflict("another path on a custom hostname", other, false)
	same := httpRoute(0, "nas photos 2", "nas.example.com")
	same.Match.PathPrefixes = []string{"/photos", "/videos"}
	conflict("a shared path", same, true)
	posts := httpRoute(0, "nas uploads", "nas.example.com")
	posts.Match = Match{PathPrefixes: []string{"/photos"}, Methods: []string{"POST"}}
	conflict("same path, more rules", posts, false)
	conflict("updating itself", custom, false)
	conflict("a wildcard over an exact hostname", httpRoute(0, "w", "*.example.com"), false)

	err := CheckConflicts(gen(0, &envB, "shop.example.com"), existing)
	if want := `shop.example.com: the hostname belongs to another route (route "gen", generated by environment 1)`; err == nil || err.Error() != want {
		t.Errorf("message: %v", err)
	}
}
