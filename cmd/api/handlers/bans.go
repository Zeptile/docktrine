package handlers

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/lb/gateway"
	"github.com/gofiber/fiber/v2"
)

// The gateway's temporary bans (gateway.Manager's bans.go). Their settings
// are the load balancer's (PATCH /lb/settings, bans).

// BansUnused is what turning bans on does while the gateway's image is too
// old for them.
const BansUnused = "the load balancer's image has no bans, so nobody is banned until it's updated to this version's"

// BanView is a ban that isn't over.
type BanView struct {
	// An IPv4 address, or an IPv6 /64
	Address string    `json:"address"`
	Since   time.Time `json:"since"`
	Until   time.Time `json:"until"`
	// How many it had in a row, this one included; 0 for a manual one
	Count  int    `json:"count"`
	Reason string `json:"reason"`
	// The route whose refusal made it, and its name when it still exists
	RouteID   *int64 `json:"route_id,omitempty"`
	RouteName string `json:"route_name,omitempty"`
	// What refused visitors are shown, and the ban's event has
	RequestID string `json:"request_id"`
	// Someone made it, and who
	Manual    bool   `json:"manual"`
	CreatedBy string `json:"created_by,omitempty"`
	// The gateway doesn't have it yet; it gets it once it answers
	Pending bool `json:"pending"`
}

// BanList is the bans that aren't over, the latest first.
type BanList struct {
	Settings lb.BanSettings `json:"settings"`
	// Why nobody is banned although bans are on
	Unused string    `json:"unused,omitempty"`
	Bans   []BanView `json:"bans"`
	// How many there are, more than limit's too
	Total int `json:"total"`
}

func (h *Handler) banViews(list []database.Ban) ([]BanView, error) {
	routes, err := h.db.ListLBRoutes()
	if err != nil {
		return nil, err
	}
	names := map[int64]string{}
	for _, r := range routes {
		names[r.ID] = r.Name
	}
	out := []BanView{}
	for _, b := range list {
		v := BanView{Address: b.Address, Since: b.Since, Until: b.Until, Count: b.Count, Reason: b.Reason,
			RequestID: b.RequestID, Manual: b.Manual, CreatedBy: b.CreatedBy, Pending: b.Pending}
		if id, err := strconv.ParseInt(b.Route, 10, 64); err == nil {
			v.RouteID, v.RouteName = &id, names[id]
		}
		out = append(out, v)
	}
	return out, nil
}

// ListBans godoc
// @Summary The visitors banned now
// @Description The latest first, with the settings that ban them (change them with PATCH /lb/settings, bans). While bans are off, those there are aren't enforced.
// @Tags firewall
// @Produce json
// @Param q query string false "Only this address, or the request ID a refused visitor was shown"
// @Param limit query int false "At most this many, 1 to 1000 (200)"
// @Success 200 {object} BanList
// @Router /firewall/bans [get]
func (h *Handler) ListBans(c *fiber.Ctx) error {
	if h.lb == nil {
		return c.Status(503).JSON(fiber.Map{"error": "no load balancer"})
	}
	limit := c.QueryInt("limit", 200)
	if limit < 1 || limit > 1000 {
		return c.Status(400).JSON(fiber.Map{"error": "limit must be 1 to 1000"})
	}
	q := strings.TrimSpace(c.Query("q"))
	if a, err := lb.ParseBanAddress(q); err == nil {
		q = a
	}
	s, err := h.db.GetLBSettings()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	list, total, err := h.lb.Bans(c.UserContext(), q, limit)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	out := BanList{Settings: s.Bans, Total: total}
	if s.Bans.Enabled && h.lb.NoBans(c.UserContext()) {
		out.Unused = BansUnused
	}
	if out.Bans, err = h.banViews(list); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(out)
}

// AddBan godoc
// @Summary Ban a visitor
// @Description Refuses an address on every HTTP route that bans apply to, for some time, in place of the ban it has. An IPv6 address stands for its /64. Bans have to be on. Private addresses, trusted proxies, the allowlist and the address this is called from can't be banned.
// @Tags firewall
// @Accept json
// @Produce json
// @Param body body object true "address, for (a duration: 1m to 8760h, 24h by default) and reason"
// @Success 200 {object} BanView
// @Router /firewall/bans [post]
func (h *Handler) AddBan(c *fiber.Ctx) error {
	if h.lb == nil {
		return c.Status(503).JSON(fiber.Map{"error": "no load balancer"})
	}
	body := struct {
		Address string      `json:"address"`
		For     lb.Duration `json:"for"`
		Reason  string      `json:"reason"`
	}{For: lb.Duration(24 * time.Hour)}
	if err := c.BodyParser(&body); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid ban: " + err.Error()})
	}
	address, err := lb.ParseBanAddress(body.Address)
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditTarget(c, address)
	length := time.Duration(body.For)
	if length < time.Minute || length > lb.MaxManualBan {
		return c.Status(400).JSON(fiber.Map{"error": fmt.Sprintf("for must be 1m to 8760h (a year), not %s", length)})
	}
	reason := strings.TrimSpace(body.Reason)
	if len(reason) > 200 {
		return c.Status(400).JSON(fiber.Map{"error": "reason must be 200 characters or fewer"})
	}
	middleware.AuditDetail(c, "for", length.String())
	middleware.AuditDetail(c, "reason", reason)
	if own, err := lb.ParseBanAddress(middleware.ClientIP(c)); err == nil && own == address {
		return c.Status(400).JSON(fiber.Map{"error": address + " is the address you're calling from"})
	}
	b, err := h.lb.AddBan(c.UserContext(), address, reason, middleware.GetPrincipal(c).Name(), length)
	var refused *gateway.BanRefused
	switch {
	case errors.As(err, &refused):
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	case errors.Is(err, gateway.ErrBansOff), errors.Is(err, gateway.ErrOff):
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	case err != nil:
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	views, err := h.banViews([]database.Ban{*b})
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(views[0])
}

// LiftBans godoc
// @Summary Lift a ban, or all of them
// @Description The address starts from nothing: its next ban is a first one. To keep it from being banned again, put it on the allowlist (bans.allow in PATCH /lb/settings).
// @Tags firewall
// @Produce json
// @Param address query string false "The banned address, or any in its /64"
// @Param all query bool false "Every ban, instead of an address"
// @Success 200 {object} gateway.Lifted
// @Router /firewall/bans [delete]
func (h *Handler) LiftBans(c *fiber.Ctx) error {
	if h.lb == nil {
		return c.Status(503).JSON(fiber.Map{"error": "no load balancer"})
	}
	address, all := c.Query("address"), c.QueryBool("all")
	if all == (address != "") {
		return c.Status(400).JSON(fiber.Map{"error": "give an address, or all=true"})
	}
	target := "every ban"
	if !all {
		var err error
		if address, err = lb.ParseBanAddress(address); err != nil {
			return c.Status(400).JSON(fiber.Map{"error": err.Error()})
		}
		target = address
	}
	middleware.AuditTarget(c, target)
	res, err := h.lb.LiftBans(c.UserContext(), address)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if res.Lifted == 0 && !all {
		return c.Status(404).JSON(fiber.Map{"error": address + " isn't banned"})
	}
	middleware.AuditDetail(c, "lifted", res.Lifted)
	return c.JSON(res)
}
