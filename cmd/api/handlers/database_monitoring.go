package handlers

import (
	"errors"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/gofiber/fiber/v2"
)

// GetDatabaseMonitoring godoc
// @Summary How a managed database was over some days
// @Description Its size, the most connections and how far each replica was behind, measured every minute and kept every 5 for 30 days, and the queries that took the most time together, without the values in them. Also the room on its disk, how fast that goes and when it's full at that rate, once there is a day to go by, and when it alerts. Connections and queries are the primary's.
// @Tags databases
// @Produce json
// @Param name path string true "Database name"
// @Param days query int false "1, 7 (the default) or 30"
// @Success 200 {object} managed.Monitoring
// @Failure 400 {object} interface{}
// @Router /databases/{name}/monitoring [get]
func (h *Handler) GetDatabaseMonitoring(c *fiber.Ctx) error {
	r, err := h.databases.Monitoring(pathDatabase(c), c.QueryInt("days", 7), time.Now())
	if err != nil {
		return monitoringError(c, err)
	}
	return c.JSON(r)
}

// SetDatabaseAlerts godoc
// @Summary Change when a managed database alerts
// @Description When its disk is full within so many days (14), a replica is so many minutes behind (5), or so much of its connections is taken (80%). What is left out stays. It goes by them within a minute. That it doesn't answer, or a snapshot failed, always alerts.
// @Tags databases
// @Accept json
// @Produce json
// @Param name path string true "Database name"
// @Param request body managed.AlertLimitsRequest true "disk_days from 1 to 90, lag_minutes from 1 to 1440, connections_percent from 10 to 100"
// @Success 200 {object} managed.MonitorSummary
// @Failure 400 {object} interface{}
// @Router /databases/{name}/alerts [patch]
func (h *Handler) SetDatabaseAlerts(c *fiber.Ctx) error {
	var req managed.AlertLimitsRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid request body"})
	}
	for name, v := range map[string]int{"disk_days": req.DiskDays, "lag_minutes": req.LagMinutes, "connections_percent": req.ConnectionsPercent} {
		if v != 0 {
			middleware.AuditDetail(c, name, v)
		}
	}
	d := pathDatabase(c)
	if err := h.databases.SetAlertLimits(d, req); err != nil {
		return monitoringError(c, err)
	}
	sum, err := h.databases.MonitorSummary(d)
	if err != nil {
		return monitoringError(c, err)
	}
	return c.JSON(sum)
}

func monitoringError(c *fiber.Ctx, err error) error {
	if invalid := (*managed.InvalidError)(nil); errors.As(err, &invalid) {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	return c.Status(500).JSON(fiber.Map{"error": err.Error()})
}
