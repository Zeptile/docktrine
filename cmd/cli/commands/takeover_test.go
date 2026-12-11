package commands

import (
	"os"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/manifest"
)

const importedStack = `services:
  backend:
    image: 127.0.0.1:5000/shop-backend:latest
    container_name: shop-backend
    ports:
      - "8956:3000"
    environment:
      - DATABASE_URL=file:/app/data/dev.db
      - JWT_SECRET=abc$$def
      - STRIPE_PRICE_MONTHLY=price_1
    volumes:
      - shop-db:/app/data
  frontend:
    image: 127.0.0.1:5000/shop-frontend:latest
    environment:
      API_TOKEN: tok
  db:
    image: postgres:17
volumes:
  shop-db:
    name: shop-db
    external: true
`

func chdir(t *testing.T, dir string) {
	t.Helper()
	old, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(old) })
}

func TestPlanTakeover(t *testing.T) {
	chdir(t, t.TempDir())
	for _, d := range []string{"backend", "frontend", "db"} {
		os.MkdirAll(d, 0755)
		os.WriteFile(d+"/Dockerfile", []byte("FROM scratch\n"), 0644)
	}

	tk, err := planTakeover([]byte(importedStack), repoBuilds(false))
	if err != nil {
		t.Fatal(err)
	}
	if tk.Built["backend"] != "./backend/Dockerfile" || tk.Built["frontend"] != "./frontend/Dockerfile" {
		t.Errorf("built = %v", tk.Built)
	}
	if _, ok := tk.Built["db"]; ok {
		t.Error("an official image was replaced by a build")
	}
	if tk.Secrets["JWT_SECRET"] != "abc$def" || tk.Secrets["API_TOKEN"] != "tok" || len(tk.Secrets) != 2 {
		t.Errorf("secrets = %v", tk.Secrets)
	}

	if got := strings.Join(tk.Inline["backend"], ","); got != "DATABASE_URL,STRIPE_PRICE_MONTHLY" {
		t.Errorf("inline = %v", tk.Inline)
	}

	out := string(tk.Compose)
	for _, want := range []string{"build: ./backend", "JWT_SECRET=${JWT_SECRET}", "API_TOKEN: ${API_TOKEN}",
		"DATABASE_URL=file:/app/data/dev.db", "image: postgres:17", "external: true", "container_name: shop-backend"} {
		if !strings.Contains(out, want) {
			t.Errorf("compose lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "127.0.0.1:5000") {
		t.Errorf("compose still pulls from the old registry:\n%s", out)
	}
	services, err := manifest.ParseCompose(tk.Compose, ".")
	if err != nil || len(services) != 3 || services[0].Build == nil {
		t.Errorf("rewritten compose doesn't parse as expected: %v %+v", err, services)
	}
}

func TestPlanTakeoverKeepsUnbuildable(t *testing.T) {
	chdir(t, t.TempDir())
	tk, err := planTakeover([]byte(importedStack), repoBuilds(false))
	if err != nil {
		t.Fatal(err)
	}
	if len(tk.Built) != 0 || len(tk.Kept) != 3 || !strings.Contains(tk.Kept[0], "registry on the node itself") {
		t.Errorf("built %v, kept %v", tk.Built, tk.Kept)
	}
}

func TestTakeoverManifestLoads(t *testing.T) {
	chdir(t, t.TempDir())
	manifestFile = "docktrine.yaml"
	a := &adoptedEnv{App: "shop", Env: "prod", Node: "node1", Source: "stack shop",
		Spec: &manifest.Spec{Compose: importedStack, Secrets: []string{"OLD"}, Env: map[string]string{"MODE": "a: b"}}}
	os.WriteFile(takeoverCompose, []byte(importedStack), 0644)
	os.WriteFile(manifestFile, []byte(takeoverManifest(a, []string{"JWT_SECRET"})), 0644)
	m, err := manifest.Load(manifestFile)
	if err != nil {
		t.Fatal(err)
	}
	if m.App != "shop" || m.Environments["prod"].Node != "node1" || len(m.Environments["prod"].Secrets) != 2 ||
		m.Environments["prod"].Env["MODE"] != "a: b" || m.Environments["prod"].Backup.Before != manifest.BackupBeforeUpgrade {
		t.Errorf("manifest = %+v", m)
	}
}
