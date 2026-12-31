package handlers

import (
	"context"
	"errors"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/selfupdate"
	"github.com/gofiber/fiber/v2"
)

func (h *Handler) SetSelfUpdate(s *selfupdate.Service) { h.selfUpdate = s }

// StartUpdateNews records an event, for the alert channels, when an update
// is about to stop Docktrine and when one ended.
func (h *Handler) StartUpdateNews(ctx context.Context) {
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		last := ""
		for {
			err := h.selfUpdate.Announce(time.Now(), func(failed bool, message string) error {
				severity := database.AlertInfo
				if failed {
					severity = database.AlertWarning
				}
				return h.db.RecordEvent(database.AlertDocktrineUpdate, "Docktrine", severity, message)
			})
			// Once, not every 2 seconds
			if err != nil && err.Error() != last {
				logger.Warn("Announcing Docktrine's update: " + err.Error())
			}
			last = ""
			if err != nil {
				last = err.Error()
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

// GetSystemNotice godoc
// @Summary Whether Docktrine is about to be updated
// @Description For everyone signed in: whether an update is about to stop Docktrine for a few minutes, and when.
// @Tags system
// @Produce json
// @Success 200 {object} selfupdate.Notice
// @Router /system/notice [get]
func (h *Handler) GetSystemNotice(c *fiber.Ctx) error {
	return c.JSON(h.selfUpdate.Notice(time.Now()))
}

// GetSelfUpdate godoc
// @Summary Docktrine updates
// @Description The running release, the patch or minor release an update would install, a newer major release if any, whether nightly updates are on, and what the updater last did. Needs docktrine.update.
// @Tags system
// @Produce json
// @Success 200 {object} selfupdate.Overview
// @Router /system/update [get]
func (h *Handler) GetSelfUpdate(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	return c.JSON(h.selfUpdate.Overview(ctx))
}

// CheckSelfUpdate godoc
// @Summary Check for Docktrine updates now
// @Description Like GET /system/update, but looks at the releases on GitHub now instead of reusing the last look, which is otherwise kept for 6 hours. Needs docktrine.update.
// @Tags system
// @Produce json
// @Success 200 {object} selfupdate.Overview
// @Router /system/update/check [post]
func (h *Handler) CheckSelfUpdate(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	return c.JSON(h.selfUpdate.Check(ctx))
}

// RequestSelfUpdate godoc
// @Summary Update Docktrine now
// @Description Asks the installer's updater on the host to install the newest patch or minor release now. It waits for running deploys and backups, backs up data/ and rolls back if the new release fails; GET /system/update shows how it went. Needs docktrine.update.
// @Tags system
// @Produce json
// @Success 202 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /system/update [post]
func (h *Handler) RequestSelfUpdate(c *fiber.Ctx) error {
	err := h.selfUpdate.Request(middleware.GetPrincipal(c).Name())
	if errors.Is(err, selfupdate.ErrNoUpdater) {
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	}
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.Status(202).JSON(fiber.Map{"message": "Docktrine will update in a moment; it restarts for a few seconds."})
}
