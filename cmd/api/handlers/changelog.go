package handlers

import (
	"context"
	"time"

	docktrine "github.com/Zeptile/docktrine"
	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/changelog"
	"github.com/Zeptile/docktrine/internal/version"
	"github.com/gofiber/fiber/v2"
)

// Changelog is the release notes the web UI shows.
type Changelog struct {
	Current string `json:"current"`
	// Releases an update would install, newest first; only for those who
	// may update Docktrine
	Newer []changelog.Release `json:"newer"`
	// Why Newer is missing, when it is
	NewerErr string `json:"newer_error,omitempty"`
	// The running release and those before it, newest first
	Releases []changelog.Release `json:"releases"`
}

// GetChangelog godoc
// @Summary Change log
// @Description What changed in the running release and those before it, from the notes built into the server. With docktrine.update, also in the releases an update would install, read from GitHub. An item's text can have **bold**, `code` and [links](url).
// @Tags system
// @Produce json
// @Success 200 {object} handlers.Changelog
// @Router /changelog [get]
func (h *Handler) GetChangelog(c *fiber.Ctx) error {
	releases, err := changelog.Parse(docktrine.Changelog)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	out := Changelog{Current: version.Version, Newer: []changelog.Release{}, Releases: releases}
	if h.selfUpdate != nil && middleware.GetPrincipal(c).CanGlobally(access.DocktrineUpdate) {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		news, err := h.selfUpdate.News(ctx)
		if err != nil {
			out.NewerErr = err.Error()
		}
		out.Newer = append(out.Newer, news...)
	}
	return c.JSON(out)
}
