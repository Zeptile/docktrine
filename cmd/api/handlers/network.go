package handlers

import (
	"errors"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/Zeptile/docktrine/internal/wgnet/hub"
	"github.com/gofiber/fiber/v2"
)

// SetNetwork gives the handlers the WireGuard network's hub.
func (h *Handler) SetNetwork(m *hub.Manager) { h.network = m }

// NetworkMember is a member as the API shows it: no keys and no config
// hash, which stay out of the API, the CLI and MCP.
type NetworkMember struct {
	ID   int64  `json:"id"`
	Kind string `json:"kind"`
	// The node's name; "" for the gateway and Docktrine
	Server          string     `json:"server,omitempty"`
	Address         string     `json:"address"`
	Status          string     `json:"status"`
	Intermittent    bool       `json:"intermittent"`
	MTU             int        `json:"mtu,omitempty"`
	LastHandshakeAt *time.Time `json:"last_handshake_at,omitempty"`
	Endpoint        string     `json:"endpoint,omitempty"`
	RxBytes         int64      `json:"rx_bytes"`
	TxBytes         int64      `json:"tx_bytes"`
	CreatedAt       time.Time  `json:"created_at"`
}

// NetworkView is the network as GET /api/network shows it.
type NetworkView struct {
	Enabled bool            `json:"enabled"`
	Network *wgnet.Network  `json:"network"`
	Members []NetworkMember `json:"members"`
	Hub     *hub.Hub        `json:"hub"`
	// What opens the gateway's UDP port, for ufw and firewalld
	Firewall []string `json:"firewall"`
}

// GetNetwork godoc
// @Summary The WireGuard network, its members and the gateway's agent
// @Description enabled is false and the rest empty while the network is off.
// @Tags network
// @Produce json
// @Success 200 {object} NetworkView
// @Router /network [get]
func (h *Handler) GetNetwork(c *fiber.Ctx) error {
	st, err := h.network.Status(c.UserContext())
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	names := map[int64]string{}
	if servers, err := h.db.GetServers(); err == nil {
		for _, s := range servers {
			names[s.ID] = s.Name
		}
	}
	v := NetworkView{Enabled: st.Enabled, Network: st.Network, Hub: st.Hub, Firewall: st.Firewall, Members: []NetworkMember{}}
	for _, m := range st.Members {
		nm := NetworkMember{ID: m.ID, Kind: m.Kind, Address: m.Address, Status: m.Status, Intermittent: m.Intermittent,
			MTU: m.MTU, LastHandshakeAt: m.LastHandshakeAt, Endpoint: m.Endpoint, RxBytes: m.RxBytes, TxBytes: m.TxBytes,
			CreatedAt: m.CreatedAt}
		if m.ServerID != nil {
			nm.Server = names[*m.ServerID]
		}
		v.Members = append(v.Members, nm)
	}
	return c.JSON(v)
}

// EnableNetwork godoc
// @Summary Turn the WireGuard network on
// @Description Starts docktrine-wg on the gateway, checks the CIDR against
// @Description the networks the gateway reaches, and makes the gateway the
// @Description network's hub. The gateway's UDP port must then be opened
// @Description (firewall lists the commands). Only endpoint is required.
// @Tags network
// @Accept json
// @Produce json
// @Success 201 {object} hub.EnableResult
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /network [post]
func (h *Handler) EnableNetwork(c *fiber.Ctx) error {
	var n wgnet.Network
	if err := c.BodyParser(&n); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid network: " + err.Error()})
	}
	check := n
	if _, err := check.Validate(); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	res, err := h.network.Enable(c.UserContext(), n)
	switch {
	case errors.Is(err, database.ErrNetworkExists):
		return c.Status(409).JSON(fiber.Map{"error": "the network is already on"})
	case errors.Is(err, hub.ErrOverlap):
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	case err != nil:
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.Status(201).JSON(res)
}

// DisableNetwork godoc
// @Summary Turn the WireGuard network off
// @Description Only with no nodes on it: removes the gateway's interface,
// @Description firewall chains and docktrine-wg container.
// @Tags network
// @Produce json
// @Success 200 {object} interface{}
// @Failure 404 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /network [delete]
func (h *Handler) DisableNetwork(c *fiber.Ctx) error {
	err := h.network.Disable(c.UserContext())
	switch {
	case errors.Is(err, database.ErrNoNetwork):
		return c.Status(404).JSON(fiber.Map{"error": "the network is off"})
	case errors.Is(err, hub.ErrMembers):
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	case err != nil:
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(fiber.Map{"enabled": false})
}
