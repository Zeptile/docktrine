package handlers

import (
	"errors"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/gofiber/fiber/v2"
)

// DatabaseSnapshots are a database's snapshots and what they can restore.
type DatabaseSnapshots struct {
	*managed.SnapshotSummary
	// Newest first, with those that failed
	Snapshots []database.ManagedSnapshot `json:"snapshots"`
}

// SnapshotRequest is what is asked of a snapshot.
type SnapshotRequest struct {
	// Why it is taken, for the list
	Note string `json:"note"`
}

func (h *Handler) databaseSnapshots(d *database.ManagedDatabase) (*DatabaseSnapshots, error) {
	summary, list, err := h.databases.Snapshots(d, time.Now())
	if err != nil {
		return nil, err
	}
	return &DatabaseSnapshots{summary, list}, nil
}

// ListDatabaseSnapshots godoc
// @Summary A managed database's snapshots
// @Description Where they are kept, which moments can be restored from there, and each snapshot, newest first, with those that failed. Any moment between a target's from and to can be restored but for its gaps, whose log is missing. A target's state is setup, ok, failing (it couldn't be set up), behind (the log waits over 15 minutes), filling (and would fill the disk within a day) or paused (the disk is nearly full, or S3 holds up the rest). The target s3 is there once it is set up; while it is unconfirmed nothing is sent there.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Success 200 {object} DatabaseSnapshots
// @Router /databases/{name}/snapshots [get]
func (h *Handler) ListDatabaseSnapshots(c *fiber.Ctx) error {
	s, err := h.databaseSnapshots(pathDatabase(c))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(s)
}

// TakeDatabaseSnapshot godoc
// @Summary Take a snapshot of a managed database
// @Description In the background, while it runs and is written to. It's a full one when the last full one is a week old, and else has only what changed. With S3 set up, one is taken there right after, with a row of its own. Poll the snapshots until its status is ok, or failed with a message.
// @Tags databases
// @Accept json
// @Produce json
// @Param name path string true "Database name"
// @Param request body SnapshotRequest false "A note for the list"
// @Success 202 {object} database.ManagedSnapshot
// @Failure 409 {object} interface{}
// @Router /databases/{name}/snapshots [post]
func (h *Handler) TakeDatabaseSnapshot(c *fiber.Ctx) error {
	var req SnapshotRequest
	if len(c.Body()) > 0 {
		if err := c.BodyParser(&req); err != nil {
			return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
		}
	}
	s, err := h.databases.Snapshot(pathDatabase(c), req.Note, createdBy(c))
	if err != nil {
		return snapshotError(c, err)
	}
	return c.Status(202).JSON(s)
}

// SetDatabaseSnapshots godoc
// @Summary Change when snapshots are taken, and how long they're kept
// @Description For the target node, or s3. What is left out stays as it is. Keeping them for fewer days deletes the older ones after the next snapshot; a full one stays until a newer full one is old enough, so that the whole time can be restored.
// @Tags databases
// @Accept json
// @Produce json
// @Param name path string true "Database name"
// @Param request body managed.SnapshotSchedule true "target node (the default) or s3, keep_days from 1 to 365, daily_at as HH:MM in UTC"
// @Success 200 {object} DatabaseSnapshots
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/snapshots [put]
func (h *Handler) SetDatabaseSnapshots(c *fiber.Ctx) error {
	var req managed.SnapshotSchedule
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	if req.Target != "" {
		middleware.AuditDetail(c, "target", req.Target)
	}
	if req.KeepDays != 0 {
		middleware.AuditDetail(c, "keep_days", req.KeepDays)
	}
	if req.DailyAt != "" {
		middleware.AuditDetail(c, "daily_at", req.DailyAt)
	}
	if err := h.databases.SetSnapshots(pathDatabase(c), req); err != nil {
		return snapshotError(c, err)
	}
	return h.ListDatabaseSnapshots(c)
}

func snapshotError(c *fiber.Ctx, err error) error {
	var invalid *managed.InvalidError
	switch {
	case errors.As(err, &invalid), isS3Error(err):
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	case errors.Is(err, managed.ErrNoS3):
		return c.Status(404).JSON(fiber.Map{"error": err.Error()})
	case errors.Is(err, database.ErrSnapshotRunning), errors.Is(err, database.ErrDatabaseState), errors.Is(err, database.ErrDatabaseBusy):
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	}
	return c.Status(500).JSON(fiber.Map{"error": err.Error()})
}
