package handlers

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/alerts"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/gofiber/fiber/v2"
)

// SetHeartbeatPinger gives the handlers what pings the heartbeat's URL.
func (h *Handler) SetHeartbeatPinger(b *alerts.Heartbeat) { h.heartbeat = b }

// HeartbeatView is the heartbeat without its URL.
type HeartbeatView struct {
	On bool `json:"on"`
	// Left out when it's off
	*database.Heartbeat
	// Pings don't get through: three or more in a row
	Failing  bool       `json:"failing"`
	NextPing *time.Time `json:"next_ping,omitempty"`
}

// HeartbeatBody is what to change: fields left out stay as they are.
type HeartbeatBody struct {
	// What to GET. Never returned
	URL string `json:"url,omitempty"`
	// 1 to 1440; 5 at first
	EveryMinutes *int `json:"every_minutes,omitempty"`
}

func heartbeatView(b *database.Heartbeat) HeartbeatView {
	if b == nil {
		return HeartbeatView{}
	}
	v := HeartbeatView{On: true, Heartbeat: b, Failing: alerts.HeartbeatFailing(b)}
	if b.LastAttempt != nil {
		next := alerts.NextPing(b)
		v.NextPing = &next
	}
	return v
}

// GetHeartbeat godoc
// @Summary The heartbeat
// @Description A URL Docktrine pings on a schedule, so that a monitor outside notices when this server is gone. Shows its server (the rest of the url is secret), the schedule and how the last pings went. Needs alerts.manage.
// @Tags alerts
// @Produce json
// @Success 200 {object} HeartbeatView
// @Router /alerts/heartbeat [get]
func (h *Handler) GetHeartbeat(c *fiber.Ctx) error {
	b, err := h.db.GetHeartbeat()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(heartbeatView(b))
}

// SetHeartbeat godoc
// @Summary Turn the heartbeat on, or change it
// @Description Saves the url to GET and every_minutes, and pings it at once: last_error in the answer is empty when that got through. It's saved either way, and tried again every minute. Changing it is a sensitive action. Needs alerts.manage.
// @Tags alerts
// @Accept json
// @Produce json
// @Param body body HeartbeatBody true "What to change"
// @Success 200 {object} HeartbeatView
// @Router /alerts/heartbeat [put]
func (h *Handler) SetHeartbeat(c *fiber.Ctx) error {
	var b HeartbeatBody
	dec := json.NewDecoder(strings.NewReader(string(c.Body())))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid body: " + err.Error()})
	}
	// Setting the first one takes nothing away
	if middleware.GetPrincipal(c).Unconfirmed {
		old, err := h.db.GetHeartbeat()
		if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		if old != nil {
			return middleware.AskConfirm(c, "")
		}
	}
	every := 0
	if b.EveryMinutes != nil {
		if every = *b.EveryMinutes; every == 0 {
			every = -1
		}
	}
	if err := h.heartbeat.Save(b.URL, every); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	if b.URL != "" {
		middleware.AuditDetail(c, "secrets_changed", []string{"url"})
	}
	return h.pingHeartbeat(c)
}

// PingHeartbeat godoc
// @Summary Ping the heartbeat's url now
// @Description Waits for the answer (15 seconds at most). last_error is empty when it got through. Needs alerts.manage.
// @Tags alerts
// @Produce json
// @Success 200 {object} HeartbeatView
// @Router /alerts/heartbeat/ping [post]
func (h *Handler) PingHeartbeat(c *fiber.Ctx) error { return h.pingHeartbeat(c) }

func (h *Handler) pingHeartbeat(c *fiber.Ctx) error {
	b, err := h.heartbeat.Ping(c.UserContext())
	if errors.Is(err, alerts.ErrNoHeartbeat) {
		return c.Status(404).JSON(fiber.Map{"error": err.Error()})
	}
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditDetail(c, "host", b.Host)
	middleware.AuditDetail(c, "every_minutes", b.EveryMinutes)
	return c.JSON(heartbeatView(b))
}

// RemoveHeartbeat godoc
// @Summary Turn the heartbeat off
// @Description Forgets the url. The monitor will report this server as down unless it's paused there. A sensitive action. Needs alerts.manage.
// @Tags alerts
// @Success 204
// @Router /alerts/heartbeat [delete]
func (h *Handler) RemoveHeartbeat(c *fiber.Ctx) error {
	if err := h.heartbeat.Off(); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.SendStatus(204)
}
