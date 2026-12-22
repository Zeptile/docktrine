package deploy

import (
	"slices"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/manifest"
)

// A deploy names every provider that has an address, and warns about the
// links that won't be open, judged with its own spec in place of the
// environment's current one.
func TestUsesHostsAndWarnings(t *testing.T) {
	d, db := schedulerFixture(t)
	deploy := func(spec manifest.Spec) {
		t.Helper()
		spec.Node, spec.Image = "n1", "nginx"
		env, err := db.UpsertEnvironment(&spec)
		if err != nil {
			t.Fatal(err)
		}
		dep, err := db.CreateDeployment(env, &spec, "test")
		if err != nil {
			t.Fatal(err)
		}
		if err := db.SetCurrentDeployment(env.ID, dep.ID); err != nil {
			t.Fatal(err)
		}
		if len(spec.Private) > 0 {
			if _, err := db.SetPrivateService(env.ID, spec.Private); err != nil {
				t.Fatal(err)
			}
		}
	}
	deploy(manifest.Spec{App: "db", Environment: "prod", Private: []manifest.PrivateService{
		{Port: 5432, Allow: []string{"shop/prod"}}, {Port: 6379}}})
	deploy(manifest.Spec{App: "cache", Environment: "prod"})
	// Deployed before without uses: what it says now counts
	deploy(manifest.Spec{App: "shop", Environment: "prod"})

	spec := &manifest.Spec{App: "shop", Environment: "prod", Uses: []string{"db/prod", "cache/prod", "gone/prod"}}
	hosts, err := d.usesHosts(spec)
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 1 || !strings.HasPrefix(hosts[0], "prod.db.internal:10.88.255.") {
		t.Errorf("hosts %v", hosts)
	}
	warnings, err := d.usesWarnings(spec)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"uses cache/prod: pending, it has no private: service; prod.cache.internal stays closed until it's allowed",
		"uses cache/prod: it has no address yet, so prod.cache.internal isn't a name in the containers: deploy again once it has private:",
		"uses db/prod: only allowed on some ports, not 6379/tcp",
		"uses gone/prod: pending, it isn't deployed; prod.gone.internal stays closed until it's allowed",
		"uses gone/prod: it has no address yet, so prod.gone.internal isn't a name in the containers: deploy again once it has private:",
	}
	if !slices.Equal(warnings, want) {
		t.Errorf("warnings:\n%s", strings.Join(warnings, "\n"))
	}

	// Another consumer isn't allowed; revoked, shop is closed whatever the file says
	other := &manifest.Spec{App: "other", Environment: "prod", Uses: []string{"db/prod"}}
	if w, _ := d.usesWarnings(other); len(w) != 1 || !strings.Contains(w[0], "pending, its allow: doesn't list other/prod") {
		t.Errorf("other: %v", w)
	}
	if err := db.SetLink(&links.Decision{Consumer: links.Ref{App: "shop", Environment: "prod"}, Provider: links.Ref{App: "db", Environment: "prod"}, Revoked: true, By: "ana"}); err != nil {
		t.Fatal(err)
	}
	if w, _ := d.usesWarnings(&manifest.Spec{App: "shop", Environment: "prod", Uses: []string{"db/prod"}}); len(w) != 1 || !strings.Contains(w[0], "revoked by ana") {
		t.Errorf("revoked: %v", w)
	}
}
