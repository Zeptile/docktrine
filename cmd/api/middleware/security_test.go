package middleware

import (
	"bytes"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
)

// app.Test's peer is 0.0.0.0, which counts as a proxy of ours
func TestClientIP(t *testing.T) {
	app := fiber.New()
	app.Get("/", func(c *fiber.Ctx) error { return c.SendString(ClientIP(c)) })
	cases := []struct{ forwarded, real, want string }{
		{"", "", "0.0.0.0"},
		{"203.0.113.7", "", "203.0.113.7"},
		// Whatever the client claimed comes before what the proxy saw
		{"1.2.3.4, 203.0.113.7", "", "203.0.113.7"},
		{"1.2.3.4, 203.0.113.7, 10.0.0.5", "", "203.0.113.7"},
		{"203.0.113.7", "1.2.3.4", "203.0.113.7"},
		{"garbage, 203.0.113.7", "", "203.0.113.7"},
		{"192.168.1.20", "", "192.168.1.20"},
		{"", "203.0.113.7", "203.0.113.7"},
		{"", "<script>", "0.0.0.0"},
	}
	for _, c := range cases {
		req := httptest.NewRequest("GET", "/", nil)
		if c.forwarded != "" {
			req.Header.Set("X-Forwarded-For", c.forwarded)
		}
		if c.real != "" {
			req.Header.Set("X-Real-IP", c.real)
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := io.ReadAll(resp.Body); string(got) != c.want {
			t.Errorf("X-Forwarded-For %q, X-Real-IP %q: %s, want %s", c.forwarded, c.real, got, c.want)
		}
	}
}

// Anyone can post to the registry's token endpoint, so its body is limited
// like the rest of the API's, whatever the path's spelling.
func TestTokenBodyIsLimited(t *testing.T) {
	app := fiber.New(fiber.Config{StreamRequestBody: true, BodyLimit: BodyLimit})
	app.Use(LimitBody(BodyLimit))
	app.Post("/v2/token", func(c *fiber.Ctx) error { return c.SendStatus(200) })
	for _, path := range []string{"/v2/token", "/v2/token/", "/v2/TOKEN"} {
		resp, err := app.Test(httptest.NewRequest("POST", path, bytes.NewReader(make([]byte, 16<<20))), -1)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != 413 {
			t.Errorf("%s: status %d, want 413", path, resp.StatusCode)
		}
	}
}

func TestLoggedPathHidesTokens(t *testing.T) {
	for path, want := range map[string]string{
		"/join/dkj_secret":                 "/join/dkj_…",
		"/api/join/dkj_secret/done":        "/api/join/dkj_…",
		"/api/auth/invite/secret":          "/api/auth/invite/…",
		"/API/auth/Invite/secret/accept":   "/API/auth/Invite/…",
		"/api/apps/shop/production/deploy": "/api/apps/shop/production/deploy",
	} {
		if got := loggedPath(path); got != want {
			t.Errorf("%s logged as %s, want %s", path, got, want)
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	app := fiber.New()
	app.Use(SecurityHeaders([]byte(`<script>a()</script><script type="module" src="/x.js"></script>`)))
	app.Get("/*", func(c *fiber.Ctx) error { return c.SendString("ok") })
	resp, err := app.Test(httptest.NewRequest("GET", "/", nil))
	if err != nil {
		t.Fatal(err)
	}
	csp := resp.Header.Get("Content-Security-Policy")
	if resp.Header.Get("X-Frame-Options") != "DENY" || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("the UI can be framed: %v", resp.Header)
	}
	// sha256 of a()
	if !strings.Contains(csp, "script-src 'self' 'sha256-") || strings.Count(csp, "sha256-") != 1 {
		t.Errorf("policy %s", csp)
	}
}

// A check takes more than the rest of the API, and not without bound.
func TestCheckBodyIsLimited(t *testing.T) {
	app := fiber.New(fiber.Config{StreamRequestBody: true, BodyLimit: BodyLimit})
	app.Use(LimitBody(BodyLimit))
	app.Post("/*", func(c *fiber.Ctx) error { return c.SendStatus(200) })
	for _, c := range []struct {
		path string
		size int
		want int
	}{{checkPath, checkBodyLimit, 200}, {checkPath, checkBodyLimit + 1, 413}, {"/api/firewall/bans", BodyLimit + 1, 413}} {
		resp, err := app.Test(httptest.NewRequest("POST", c.path, bytes.NewReader(make([]byte, c.size))), -1)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != c.want {
			t.Errorf("%s with %d bytes: status %d, want %d", c.path, c.size, resp.StatusCode, c.want)
		}
	}
}
