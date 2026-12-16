package middleware

import (
	"io"
	"strings"

	"github.com/gofiber/fiber/v2"
)

// BodyLimit is the largest request body outside the registry.
const BodyLimit = 4 << 20

// LimitBody reads request bodies of up to limit bytes, refusing larger
// ones. The server streams bodies so registry uploads (/v2) of any size
// can be written to disk as they arrive; everything else gets its body
// whole, as before.
func LimitBody(limit int) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if IsRegistryPath(c.Path()) || !c.Request().IsBodyStream() {
			return c.Next()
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

// IsRegistryPath reports whether path belongs to the registry's API (/v2),
// whose bodies are image layers that must stream to disk, never into memory.
func IsRegistryPath(path string) bool {
	return path == "/v2" || strings.HasPrefix(path, "/v2/")
}
