package middleware

import (
	"crypto/sha256"
	"encoding/base64"
	"regexp"
	"strings"

	"github.com/gofiber/fiber/v2"
)

var inlineScript = regexp.MustCompile(`(?s)<script>(.*?)</script>`)

// SecurityHeaders keeps other sites from framing the UI, and the UI from
// running scripts that didn't ship with it. index is the UI's page, whose
// own inline scripts are allowed by their hash.
func SecurityHeaders(index []byte) fiber.Handler {
	scripts := "'self'"
	for _, m := range inlineScript.FindAllSubmatch(index, -1) {
		sum := sha256.Sum256(m[1])
		scripts += " 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}
	policy := strings.Join([]string{
		"default-src 'self'",
		"script-src " + scripts,
		// Svelte and the terminal set style attributes
		"style-src 'self' 'unsafe-inline'",
		"img-src 'self' data: https:",
		"font-src 'self' data:",
		// Older Safari doesn't count WebSockets as 'self'
		"connect-src 'self' ws: wss:",
		"object-src 'none'",
		"base-uri 'self'",
		"form-action 'self'",
		"frame-ancestors 'none'",
	}, "; ")
	return func(c *fiber.Ctx) error {
		c.Set(fiber.HeaderXFrameOptions, "DENY")
		c.Set(fiber.HeaderXContentTypeOptions, "nosniff")
		c.Set(fiber.HeaderReferrerPolicy, "same-origin")
		if strings.HasPrefix(strings.ToLower(c.Path()), "/api/swagger") {
			// Swagger's page has inline scripts of its own
			c.Set(fiber.HeaderContentSecurityPolicy, "frame-ancestors 'none'")
		} else {
			c.Set(fiber.HeaderContentSecurityPolicy, policy)
		}
		return c.Next()
	}
}
