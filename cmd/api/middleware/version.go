package middleware

import (
	"github.com/Zeptile/docktrine/internal/version"
	"github.com/gofiber/fiber/v2"
)

// Version stamps every response with the server's version, so the CLI can
// tell when it's out of step without asking.
func Version() fiber.Handler {
	return func(c *fiber.Ctx) error {
		c.Set(version.Header, version.Version)
		return c.Next()
	}
}
