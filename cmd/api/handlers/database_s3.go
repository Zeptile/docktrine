package handlers

import (
	"errors"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/gofiber/fiber/v2"
)

// DatabaseS3 is a database's snapshots after S3 was set up or changed.
type DatabaseS3 struct {
	*DatabaseSnapshots
	// Only for a new one: its encryption key, which no other answer has
	NewKey *managed.NewS3Key `json:"new_key,omitempty"`
}

// S3Confirmation shows that the encryption key was saved.
type S3Confirmation struct {
	Key string `json:"key"`
}

// SetDatabaseS3 godoc
// @Summary Send a managed database's snapshots to S3 too
// @Description Sets up S3-compatible storage as a second place for snapshots and the log, encrypted before they leave the node, or changes it. What is left out stays as it is. First it's tested from the database's node: a small file is written, read and deleted, which can take a minute. The access and secret key are stored encrypted and never returned. A new one gets an encryption key, in new_key of this answer only: save it, and send it to /snapshots/s3/confirm, before which nothing is sent to S3. With key, the encryption key of snapshots that are there already, it's used at once.
// @Tags databases
// @Accept json
// @Produce json
// @Param name path string true "Database name"
// @Param request body managed.S3Request true "endpoint like https://s3.example.com, bucket, access_key, secret_key; region is us-east-1, path the database's name and keep_days 30 by default; ca_cert is a private certificate authority as PEM, or none"
// @Success 200 {object} DatabaseS3
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/snapshots/s3 [put]
func (h *Handler) SetDatabaseS3(c *fiber.Ctx) error {
	var req managed.S3Request
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	// Where to, and that keys were changed, never the keys
	for key, value := range map[string]string{"endpoint": req.Endpoint, "region": req.Region, "bucket": req.Bucket, "path": req.Path, "daily_at": req.DailyAt} {
		if value != "" {
			middleware.AuditDetail(c, key, value)
		}
	}
	if req.KeepDays != 0 {
		middleware.AuditDetail(c, "keep_days", req.KeepDays)
	}
	if req.AccessKey != "" || req.SecretKey != "" {
		middleware.AuditDetail(c, "keys", "changed")
	}
	d := pathDatabase(c)
	made, err := h.databases.SetS3(c.Context(), d, req)
	if err != nil {
		return snapshotError(c, err)
	}
	all, err := h.databaseSnapshots(d)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(&DatabaseS3{all, made})
}

// ConfirmDatabaseS3 godoc
// @Summary Confirm that the encryption key of S3 is saved
// @Description Takes the key that setting S3 up answered with. From then on the log and snapshots go there, the first snapshot at once. Without that key and without Docktrine nobody can read them.
// @Tags databases
// @Accept json
// @Produce json
// @Param name path string true "Database name"
// @Param request body S3Confirmation true "The encryption key"
// @Success 200 {object} DatabaseSnapshots
// @Failure 400 {object} interface{}
// @Failure 404 {object} interface{}
// @Router /databases/{name}/snapshots/s3/confirm [post]
func (h *Handler) ConfirmDatabaseS3(c *fiber.Ctx) error {
	var req S3Confirmation
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	if err := h.databases.ConfirmS3(pathDatabase(c), req.Key); err != nil {
		return snapshotError(c, err)
	}
	return h.ListDatabaseSnapshots(c)
}

// TestDatabaseS3 godoc
// @Summary Test a managed database's S3
// @Description From its node, as it is set up: a small file is written, read and deleted. When it answers again after a pause, sending goes on.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Success 200 {object} DatabaseSnapshots
// @Failure 400 {object} interface{}
// @Failure 404 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /databases/{name}/snapshots/s3/test [post]
func (h *Handler) TestDatabaseS3(c *fiber.Ctx) error {
	if err := h.databases.TestS3(c.Context(), pathDatabase(c)); err != nil {
		return snapshotError(c, err)
	}
	return h.ListDatabaseSnapshots(c)
}

// RemoveDatabaseS3 godoc
// @Summary Stop sending a managed database's snapshots to S3
// @Description Forgets the bucket and its keys. What is in the bucket stays there: to use it again, set S3 up with its encryption key.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Success 200 {object} DatabaseSnapshots
// @Failure 404 {object} interface{}
// @Router /databases/{name}/snapshots/s3 [delete]
func (h *Handler) RemoveDatabaseS3(c *fiber.Ctx) error {
	if err := h.databases.RemoveS3(pathDatabase(c)); err != nil {
		return snapshotError(c, err)
	}
	return h.ListDatabaseSnapshots(c)
}

// isS3Error: the storage or the key is wrong, not Docktrine.
func isS3Error(err error) bool {
	var failed *managed.S3Error
	return errors.As(err, &failed) || errors.Is(err, managed.ErrWrongKey)
}
