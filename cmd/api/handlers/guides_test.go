package handlers

import (
	"regexp"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestGetGuide(t *testing.T) {
	app := fiber.New()
	app.Get("/api/docs/*", GetGuide)

	code, body, h := cliGet(t, app, "/api/docs/docs/cli.md")
	if code != 200 || !strings.HasPrefix(body, "#") || !strings.HasPrefix(h["Content-Type"][0], "text/markdown") {
		t.Fatalf("cli.md: %d %q %v", code, body[:min(len(body), 40)], h["Content-Type"])
	}
	if code, _, h := cliGet(t, app, "/api/docs/docs/assets/roadmap.svg"); code != 200 || h["Content-Type"][0] != "image/svg+xml" {
		t.Fatalf("roadmap.svg: %d %v", code, h["Content-Type"])
	}
	if code, _, _ := cliGet(t, app, "/api/docs/deploy/README.md"); code != 200 {
		t.Fatalf("deploy/README.md: %d", code)
	}
	// Every picture of a guide is built in with it
	_, design, _ := cliGet(t, app, "/api/docs/docs/roadmap/managed-databases.md")
	pictures := regexp.MustCompile(`\]\(\.\./(assets/[^)]+)\)`).FindAllStringSubmatch(design, -1)
	if len(pictures) == 0 {
		t.Error("managed-databases.md has no pictures")
	}
	for _, m := range pictures {
		if code, _, h := cliGet(t, app, "/api/docs/docs/"+m[1]); code != 200 || h["Content-Type"][0] != "image/webp" {
			t.Errorf("%s: %d %v", m[1], code, h["Content-Type"])
		}
	}
	// Contributor guides and anything else in the repository stay out
	for _, p := range []string{"docs/development.md", "docs/releasing.md", "go.mod", "../go.mod", "docs/docs.go"} {
		if code, _, _ := cliGet(t, app, "/api/docs/"+p); code != 404 {
			t.Errorf("%s: %d, want 404", p, code)
		}
	}
}
