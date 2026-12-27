package middleware

import (
	"io"
	"strings"

	"github.com/gofiber/fiber/v2"
)

// BodyLimit is the largest request body outside the registry.
const BodyLimit = 4 << 20

// checkPath takes a recording of requests, as large as the gateway does.
const (
	checkPath      = "/api/firewall/check"
	checkBodyLimit = 8 << 20
)

// LimitBody reads request bodies of up to limit bytes, refusing larger
// ones. The server streams bodies so registry uploads (/v2) of any size
// can be written to disk as they arrive; everything else gets its body
// whole, as before.
func LimitBody(limit int) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if streams(c.Path()) || !c.Request().IsBodyStream() {
			return c.Next()
		}
		limit := limit
		if c.Path() == checkPath {
			limit = max(limit, checkBodyLimit)
		}
		data, err := io.ReadAll(io.LimitReader(c.Context().RequestBodyStream(), int64(limit)+1))
		if err != nil {
			c.Context().SetConnectionClose()
			return c.Status(400).JSON(fiber.Map{"error": "Couldn't read the request body"})
		}
		if len(data) > limit {
			c.Context().SetConnectionClose()
			return c.Status(413).JSON(fiber.Map{"error": "Request body too large"})
		}
		c.Request().SetBody(data)
		return c.Next()
	}
}

// streams reports whether a path's bodies may be of any size. The
// registry's token endpoint is under /v2 too, but takes a form, from anyone.
func streams(path string) bool {
	return IsRegistryPath(path) && !strings.EqualFold(strings.TrimRight(path, "/"), "/v2/token")
}

// IsRegistryPath reports whether path belongs to the registry's API (/v2),
// whose bodies are image layers that must stream to disk, never into memory.
func IsRegistryPath(path string) bool {
	return path == "/v2" || strings.HasPrefix(path, "/v2/")
}
