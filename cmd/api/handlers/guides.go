package handlers

import (
	"io/fs"
	"path"
	"strings"

	docktrine "github.com/Zeptile/docktrine"
	"github.com/gofiber/fiber/v2"
)

// GetGuide serves a guide or one of its pictures from the ones built into
// the server, by its path in the repository: /api/docs/docs/cli.md. They're
// the same as on GitHub, so they need no API key.
func GetGuide(c *fiber.Ctx) error {
	name := path.Clean(strings.TrimPrefix(c.Params("*"), "/"))
	if !fs.ValidPath(name) {
		return fiber.ErrNotFound
	}
	b, err := fs.ReadFile(docktrine.Guides, name)
	if err != nil {
		return fiber.ErrNotFound
	}
	switch path.Ext(name) {
	case ".md":
		c.Set(fiber.HeaderContentType, "text/markdown; charset=utf-8")
	case ".svg":
		c.Set(fiber.HeaderContentType, "image/svg+xml")
	case ".png":
		c.Set(fiber.HeaderContentType, "image/png")
	case ".webp":
		c.Set(fiber.HeaderContentType, "image/webp")
	}
	// They only change with the server, which reloads the UI anyway
	c.Set(fiber.HeaderCacheControl, "public, max-age=300")
	return c.Send(b)
}
