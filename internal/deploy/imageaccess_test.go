package deploy

import (
	"errors"
	"slices"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/registry"
)

func imageAccessDeployer(t *testing.T) *Deployer {
	t.Helper()
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(db, nil, Config{Builtin: registry.NewBuiltin(nil, registry.Hosts{Public: "docktrine.example.com", Port: "3000"})})
}

func onlyApp(app string) func(string) bool {
	return func(repo string) bool { return registry.AppOf(repo) == app }
}

func TestCheckPull(t *testing.T) {
	d := imageAccessDeployer(t)
	for ref, allowed := range map[string]bool{
		"docktrine.example.com/shop:1":      true,
		"docktrine.example.com/shop/worker": true,
		"docktrine.example.com/blog:1":      false,
		"DOCKTRINE.example.com/blog:1":      false,
		"localhost:3000/blog":               false,
		"127.0.0.1:3000/blog/web:2":         false,
		"docktrine.example.com/shopping:1":  false,
		" docktrine.example.com/blog:1 ":    false,
		"nginx":                             true,
		"ghcr.io/blog/blog:1":               true,
		"":                                  true,
		"docktrine.example.com/blog@sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855": false,
	} {
		err := d.CheckPull(onlyApp("shop"), ref)
		if (err == nil) != allowed || err != nil && !errors.Is(err, ErrImageAccess) {
			t.Errorf("%q: %v, want allowed %v", ref, err, allowed)
		}
		if err := d.CheckPull(nil, ref); err != nil {
			t.Errorf("%q refused to someone who may pull everything: %v", ref, err)
		}
	}
}

func TestPullGrants(t *testing.T) {
	d := imageAccessDeployer(t)
	for _, repo := range []string{"shop", "shop/worker", "blog", "tools/a", "tools/b"} {
		if err := d.db.PutRegistryManifest(&database.RegistryManifest{Repo: repo, Digest: "sha256:" + repo, MediaType: "m"}, nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	got, err := d.pullGrants(func(repo string) bool { return registry.AppOf(repo) == "shop" || repo == "tools/a" })
	if err != nil || !slices.Equal(got, []string{"shop/*", "tools/a"}) {
		t.Errorf("grants %v, %v", got, err)
	}
	if got, _ := d.pullGrants(nil); !slices.Equal(got, []string{"*"}) {
		t.Errorf("everything = %v", got)
	}
}

func TestComposeRefs(t *testing.T) {
	doc := map[string]any{"services": map[string]any{
		"web": map[string]any{"image": "a", "build": map[string]any{"additional_contexts": map[string]any{
			"base": "docker-image://b", "src": "/x"}}},
		"db": map[string]any{"image": "a", "volumes": []any{
			map[string]any{"type": "image", "source": "c"}, map[string]any{"type": "volume", "source": "d"}}},
	}}
	if got := composeRefs(doc); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Errorf("refs %v", got)
	}
	got := rawComposeImages("services:\n  a: {image: x:1}\n  b: {image: 'y:${TAG}'}\n  c: {build: .}\n")
	if !slices.Equal(got, []string{"x:1"}) {
		t.Errorf("raw images %v", got)
	}
}

func TestComposeServiceImages(t *testing.T) {
	got := composeServiceImages(map[string]any{"services": map[string]any{
		"web": map[string]any{"build": map[string]any{"context": "."}, "pull_policy": "build", "labels": map[string]any{"docktrine.app": "shop"}},
		"db":  map[string]any{"image": "postgres:16"},
	}}, "Shop-prod")
	if len(got) != 2 || got[0].ref != "postgres:16" || got[0].builds ||
		got[1].ref != "shop-prod-web" || !got[1].builds || !got[1].always || got[1].labels["docktrine.app"] != "shop" {
		t.Errorf("images %+v", got)
	}
}

func TestNamesByID(t *testing.T) {
	id := "sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	for ref, want := range map[string]bool{
		"e3b0c44298fc": true, id: true, "sha256:e3b0": true, "nginx": false, "e3b0:latest": false, "example.com/e3b0": false,
	} {
		if namesByID(ref, id) != want {
			t.Errorf("%q by ID = %v, want %v", ref, !want, want)
		}
	}
}

// A person who holds a node may redeploy what it runs, and that alone.
func TestRuns(t *testing.T) {
	d := imageAccessDeployer(t)
	spec := &manifest.Spec{App: "shop", Environment: "prod", Node: "local", Compose: "services:\n  web: {image: 'localhost:3000/shop/web:1'}\n"}
	env, err := d.db.UpsertEnvironment(spec)
	if err != nil {
		t.Fatal(err)
	}
	dep, err := d.db.CreateDeployment(env, spec, "test")
	if err != nil {
		t.Fatal(err)
	}
	// A deployment that never succeeded says nothing
	if d.Runs(env, "shop/web") {
		t.Error("a deployment that isn't current counts")
	}
	if err := d.db.SetCurrentDeployment(env.ID, dep.ID); err != nil {
		t.Fatal(err)
	}
	if env, err = d.db.GetEnvironment("shop", "prod"); err != nil {
		t.Fatal(err)
	}
	if !d.Runs(env, "shop/web") || d.Runs(env, "shop") || d.Runs(env, "blog") {
		t.Error("Runs should be true for shop/web only")
	}
}
