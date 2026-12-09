package middleware

import (
	"net/http/httptest"
	"testing"

	"github.com/Zeptile/docktrine/internal/version"
	"github.com/gofiber/fiber/v2"
)

func TestVersionHeader(t *testing.T) {
	version.Version = "v0.4.0"
	t.Cleanup(func() { version.Version = "dev" })

	app := fiber.New()
	app.Use(Version())
	app.Get("/healthz", func(c *fiber.Ctx) error { return c.SendString("ok") })
	app.Get("/api/fail", func(c *fiber.Ctx) error { return c.Status(401).JSON(fiber.Map{"error": "no"}) })

	// Errors and unknown routes carry it too
	for _, path := range []string{"/healthz", "/api/fail", "/nowhere"} {
		resp, err := app.Test(httptest.NewRequest("GET", path, nil))
		if err != nil {
			t.Fatal(err)
		}
		if got := resp.Header.Get(version.Header); got != "v0.4.0" {
			t.Errorf("%s: %s = %q", path, version.Header, got)
		}
	}
}
