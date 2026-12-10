package importer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/portainer"
	"gopkg.in/yaml.v3"
)

// The fixtures are a live Portainer's answers, recorded with every path the
// importer reads: a stack with postgres, nginx and redis (named volumes, an
// anonymous one, a published port, variables, Traefik labels and
// VIRTUAL_HOST), a stack with a bind mount, a standalone nginx with a named
// volume, a redis keeping data in an anonymous volume, and two containers
// sharing one volume.
const engineID = "18927ef8-4d2e-4bab-b25b-9873a25c202b"

// fakePortainer serves recorded answers, and fails the test on anything
// but a GET: reading Portainer must never change it.
func fakePortainer(t *testing.T, fixture string) *httptest.Server {
	t.Helper()
	data, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	answers := map[string]json.RawMessage{}
	if err := json.Unmarshal(data, &answers); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("the importer sent %s %s to Portainer; it may only read", r.Method, r.URL.Path)
			http.Error(w, "no", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("X-API-Key") != "ptr_test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		answer, ok := answers[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(answer)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func readFixture(t *testing.T, fixture string) *portainer.Inventory {
	t.Helper()
	srv := fakePortainer(t, fixture)
	c, err := portainer.New(srv.URL, "ptr_test", false)
	if err != nil {
		t.Fatal(err)
	}
	inv, err := portainer.Read(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	return inv
}

func itemNamed(t *testing.T, p *Plan, name string) *Item {
	t.Helper()
	for _, it := range p.Items {
		if it.Name == name {
			return it
		}
	}
	t.Fatalf("no item %s in the plan", name)
	return nil
}

func servers() []ServerInfo {
	return []ServerInfo{{Name: "local", EngineID: engineID, Hostname: "node1"}, {Name: "other", EngineID: "something-else"}}
}

func TestPlanFromPortainer(t *testing.T) {
	inv := readFixture(t, "testdata/portainer-2.45.json")
	if inv.Version != "2.45.5" || len(inv.Endpoints) != 1 {
		t.Fatalf("read %s with %d endpoints", inv.Version, len(inv.Endpoints))
	}
	p := Build(inv, servers(), Existing{})
	if m := p.Endpoints[0]; m.Server != "local" || m.MatchedBy != "Docker engine ID" {
		t.Fatalf("endpoint matched %+v", m)
	}

	t.Run("compose stack", func(t *testing.T) {
		it := itemNamed(t, p, "pimport-app")
		if it.Status != StatusReady {
			t.Fatalf("status %s: %v", it.Status, it.Reasons)
		}
		if it.App != "pimport-app" || it.Environment != "prod" || it.Project != "pimport-app" || it.Server != "local" {
			t.Errorf("maps to %s/%s, project %s on %s", it.App, it.Environment, it.Project, it.Server)
		}
		if len(it.Containers) != 3 {
			t.Errorf("containers %+v", it.Containers)
		}
		// The password is a secret, kept out of the plan; the mode isn't
		if strings.Join(it.SecretKeys, ",") != "DB_PASSWORD" || it.Secrets()["DB_PASSWORD"] != "s3cret-pg-pass" {
			t.Errorf("secrets %v", it.SecretKeys)
		}
		if it.Spec.Env["APP_MODE"] != "production" || it.Spec.Env["DB_PASSWORD"] != "" {
			t.Errorf("env %v", it.Spec.Env)
		}
		plan, _ := json.Marshal(p)
		if strings.Contains(string(plan), "s3cret-pg-pass") {
			t.Error("the plan's JSON holds a secret value")
		}
		// Hostnames from VIRTUAL_HOST and Traefik route to web on 80
		if strings.Join(it.Spec.Hostnames, ",") != "shop.pimport.test,www.shop.pimport.test" ||
			it.Spec.Expose == nil || it.Spec.Expose.Service != "web" || it.Spec.Expose.Port != 80 {
			t.Errorf("hostnames %v, expose %+v", it.Spec.Hostnames, it.Spec.Expose)
		}

		var compose struct {
			Services map[string]struct {
				Labels map[string]string `yaml:"labels"`
			} `yaml:"services"`
			Volumes map[string]struct {
				Name     string `yaml:"name"`
				External bool   `yaml:"external"`
			} `yaml:"volumes"`
		}
		if err := yaml.Unmarshal([]byte(it.Spec.Compose), &compose); err != nil {
			t.Fatal(err)
		}
		for key, name := range map[string]string{"dbdata": "pimport-app_dbdata", "content": "pimport-app_content"} {
			if v := compose.Volumes[key]; v.Name != name || !v.External {
				t.Errorf("volume %s is %+v, want pinned to %s", key, v, name)
			}
		}
		if len(compose.Services["web"].Labels) != 0 {
			t.Errorf("web keeps Traefik labels %v", compose.Services["web"].Labels)
		}
		// The anonymous redis volume is a warning, not a refusal: compose
		// keeps it when it recreates the container
		anon := false
		for _, v := range it.Volumes {
			anon = anon || v.Anonymous
		}
		if !anon || !strings.Contains(strings.Join(it.Warnings, " "), "anonymous volume") {
			t.Errorf("anonymous volume not reported: %v", it.Warnings)
		}
	})

	t.Run("stack with a bind mount", func(t *testing.T) {
		it := itemNamed(t, p, "pimport-binds")
		if it.Status != StatusReady {
			t.Fatalf("status %s: %v", it.Status, it.Reasons)
		}
		if len(it.Binds) != 1 || it.Binds[0].Source != "/srv/pimport/bind-data" || !it.Binds[0].ReadOnly {
			t.Errorf("binds %+v", it.Binds)
		}
		if !strings.Contains(it.Spec.Compose, "/srv/pimport/bind-data:/usr/share/nginx/html:ro") {
			t.Errorf("the bind's host path changed:\n%s", it.Spec.Compose)
		}
	})

	t.Run("standalone container", func(t *testing.T) {
		it := itemNamed(t, p, "pimport-solo")
		if it.Status != StatusReady {
			t.Fatalf("status %s: %v", it.Status, it.Reasons)
		}
		s := it.Spec
		if s.Image != "nginx:1.27-alpine" || strings.Join(s.Volumes, ",") != "pimport-solo-data:/usr/share/nginx/html" ||
			strings.Join(s.Publish, ",") != "127.0.0.1:18082:80" || len(s.Command) != 0 {
			t.Errorf("spec %+v", s)
		}
		// The image's own variables stay with the image
		if s.Env["SITE_NAME"] != "solo" || s.Env["PATH"] != "" || s.Env["NGINX_VERSION"] != "" {
			t.Errorf("env %v", s.Env)
		}
		if strings.Join(it.SecretKeys, ",") != "API_TOKEN" {
			t.Errorf("secrets %v", it.SecretKeys)
		}
	})

	t.Run("refused", func(t *testing.T) {
		for name, why := range map[string]string{
			"pimport-anon":    "anonymous volume",
			"pimport-share-a": "also used by pimport-share-b",
			"pimport-share-b": "also used by pimport-share-a",
		} {
			it := itemNamed(t, p, name)
			if it.Status != StatusRefused || !strings.Contains(strings.Join(it.Reasons, " "), why) || it.Spec != nil {
				t.Errorf("%s: %s %v, want refused for %q", name, it.Status, it.Reasons, why)
			}
		}
	})

	t.Run("Portainer itself is left out", func(t *testing.T) {
		for _, it := range p.Items {
			if strings.Contains(it.Name, "portainer") {
				t.Errorf("Portainer's own container is an item: %s", it.Name)
			}
		}
	})
}

func TestUnregisteredServerIsRefused(t *testing.T) {
	p := Build(readFixture(t, "testdata/portainer-2.45.json"), []ServerInfo{{Name: "other", EngineID: "x"}}, Existing{})
	if p.Endpoints[0].Server != "" || !strings.Contains(p.Endpoints[0].Problem, "Add the machine") {
		t.Fatalf("endpoint %+v", p.Endpoints[0])
	}
	for _, it := range p.Items {
		if it.Status == StatusReady {
			t.Errorf("%s is ready without a server", it.Name)
		}
	}
}

func TestImportIsIdempotent(t *testing.T) {
	inv := readFixture(t, "testdata/portainer-2.45.json")
	first := Build(inv, servers(), Existing{})
	app := itemNamed(t, first, "pimport-app")

	existing := Existing{Environments: []database.Environment{{
		App: "shop", Name: "prod", Server: "local",
		Adoption: &database.Adoption{From: From, Key: app.Key, Project: "pimport-app", Kind: "compose"},
	}}}
	again := Build(inv, servers(), existing)
	it := itemNamed(t, again, "pimport-app")
	if it.Status != StatusImported || it.ImportedAs != "shop/prod" {
		t.Fatalf("second analysis: %s %q", it.Status, it.ImportedAs)
	}
	// Another stack can't take a name that is taken
	taken := Existing{Environments: []database.Environment{{App: "pimport-binds", Name: "prod", Server: "local"}}}
	it = itemNamed(t, Build(inv, servers(), taken), "pimport-binds")
	if it.Status != StatusRefused || !strings.Contains(strings.Join(it.Reasons, " "), "already has an environment") {
		t.Fatalf("name clash: %s %v", it.Status, it.Reasons)
	}
}

func TestRebuildWithChanges(t *testing.T) {
	p := Build(readFixture(t, "testdata/portainer-2.45.json"), servers(), Existing{})
	key := itemNamed(t, p, "pimport-app").Key
	it, err := p.Rebuild(key, Existing{}, Options{App: "shop", Environment: "live", Hostnames: []string{}, SecretKeys: []string{"DB_PASSWORD", "APP_MODE"}})
	if err != nil {
		t.Fatal(err)
	}
	if it.Spec.App != "shop" || it.Spec.Environment != "live" || len(it.Spec.Hostnames) != 0 || it.Spec.Expose != nil {
		t.Errorf("spec %+v", it.Spec)
	}
	if it.Project != "pimport-app" {
		t.Errorf("renaming changed the project to %s", it.Project)
	}
	if strings.Join(it.SecretKeys, ",") != "APP_MODE,DB_PASSWORD" || len(it.Spec.Env) != 0 {
		t.Errorf("secrets %v env %v", it.SecretKeys, it.Spec.Env)
	}
	// Without hostnames taken over, the Traefik labels stay
	if !strings.Contains(it.Spec.Compose, "traefik.http.routers.shop.rule") {
		t.Error("Traefik labels dropped though Docktrine doesn't route the hostnames")
	}
}

func TestBadToken(t *testing.T) {
	srv := fakePortainer(t, "testdata/portainer-2.45.json")
	c, _ := portainer.New(srv.URL, "wrong", false)
	if _, err := portainer.Read(context.Background(), c); err == nil || !strings.Contains(err.Error(), "access token") {
		t.Fatalf("err = %v", err)
	}
}

// Portainer 2.39 (the LTS before 2.45) answers in the same shapes; there,
// the stacks 2.45 started are compose projects it didn't start.
func TestPlanFromPortainer239(t *testing.T) {
	inv := readFixture(t, "testdata/portainer-2.39.json")
	if inv.Version != "2.39.9" {
		t.Fatalf("version %s", inv.Version)
	}
	p := Build(inv, servers(), Existing{})
	it := itemNamed(t, p, "pimport-old")
	if it.Status != StatusReady {
		t.Fatalf("pimport-old: %s %v", it.Status, it.Reasons)
	}
	if strings.Join(it.SecretKeys, ",") != "NOTES_SECRET" || strings.Join(it.Spec.Hostnames, ",") != "notes.pimport.test" ||
		it.Spec.Expose == nil || it.Spec.Expose.Port != 80 || !strings.Contains(it.Spec.Compose, "name: pimport-old_notes") {
		t.Errorf("pimport-old: secrets %v, hostnames %v, expose %+v\n%s", it.SecretKeys, it.Spec.Hostnames, it.Spec.Expose, it.Spec.Compose)
	}
	// By the time this was recorded, 2.45's stacks had been imported and
	// redeployed: their containers carry Docktrine's labels
	for _, it := range p.Items {
		if strings.HasPrefix(it.Name, "pimport-app-") {
			t.Errorf("%s, deployed by Docktrine, is an item", it.Name)
		}
	}
	existing := Existing{Environments: []database.Environment{{
		App: "shop", Name: "prod", Server: "local",
		Adoption: &database.Adoption{From: From, Key: "elsewhere", Project: "pimport-app", Kind: "compose"},
	}}}
	web := itemNamed(t, Build(inv, servers(), existing), "pimport-app-web-1")
	if web.Status != StatusImported || web.ImportedAs != "shop/prod" {
		t.Errorf("a container of an imported stack: %s %q", web.Status, web.ImportedAs)
	}
}
