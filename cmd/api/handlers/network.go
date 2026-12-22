package handlers

import (
	"errors"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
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
	// A key rotation: pending (waiting for the node to be up) or switching
	Rotation          string     `json:"rotation,omitempty"`
	RotationStartedAt *time.Time `json:"rotation_started_at,omitempty"`
	// Why the last rotation failed
	RotationError string    `json:"rotation_error,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

func memberView(m wgnet.Member, server string) NetworkMember {
	return NetworkMember{ID: m.ID, Kind: m.Kind, Server: server, Address: m.Address, Status: m.Status, Intermittent: m.Intermittent,
		MTU: m.MTU, LastHandshakeAt: m.LastHandshakeAt, Endpoint: m.Endpoint, RxBytes: m.RxBytes, TxBytes: m.TxBytes,
		Rotation: m.Rotation(), RotationStartedAt: m.RotationStartedAt, RotationError: m.RotationError, CreatedAt: m.CreatedAt}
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
		if m.Kind == wgnet.KindDevice {
			// People's own: GET /network/devices
			continue
		}
		name := ""
		if m.ServerID != nil {
			name = names[*m.ServerID]
		}
		v.Members = append(v.Members, memberView(m, name))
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

type moveNodeRequest struct {
	Server string `json:"server"`
}

// networkNodeError maps the hub's node errors to statuses.
func networkNodeError(c *fiber.Ctx, err error) error {
	status := 500
	switch {
	case errors.Is(err, database.ErrNoNetwork):
		return c.Status(409).JSON(fiber.Map{"error": "the network is off: turn it on with docktrine network enable"})
	case errors.Is(err, hub.ErrNotMoved):
		return c.Status(409).JSON(fiber.Map{"error": "this node joined over the network, so it has no address to go back to: remove it from Docktrine instead (docktrine nodes remove)"})
	case errors.Is(err, hub.ErrMember), errors.Is(err, hub.ErrNotMember), errors.Is(err, hub.ErrHubDown),
		errors.Is(err, hub.ErrOverlap), errors.Is(err, hub.ErrUnsupported), errors.Is(err, hub.ErrGatewayNode),
		errors.Is(err, hub.ErrOtherNetwork):
		status = 409
	}
	return c.Status(status).JSON(fiber.Map{"error": err.Error()})
}

// MoveNodeToNetwork godoc
// @Summary Move a node onto the WireGuard network
// @Description Starts docktrine-wg on the node over its current SSH
// @Description connection, gives it an address, checks SSH and Docker over
// @Description the tunnel, then points the node's host at its private
// @Description address. Any failure undoes what was done. Takes up to a
// @Description minute or two.
// @Tags network
// @Accept json
// @Produce json
// @Param body body moveNodeRequest true "The node"
// @Success 200 {object} database.Server
// @Failure 404 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /network/members [post]
func (h *Handler) MoveNodeToNetwork(c *fiber.Ctx) error {
	var req moveNodeRequest
	if err := c.BodyParser(&req); err != nil || req.Server == "" {
		return c.Status(400).JSON(fiber.Map{"error": "give the node to move: {\"server\": \"<name>\"}"})
	}
	server, err := h.db.GetServerByName(req.Server)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if server == nil {
		return c.Status(404).JSON(fiber.Map{"error": "node not found"})
	}
	middleware.AuditTarget(c, "server:"+server.Name)
	moved, err := h.network.MoveNode(c.UserContext(), server, nil)
	if err != nil {
		return networkNodeError(c, err)
	}
	if m, _ := h.db.GetNetworkMemberByServer(server.ID); m != nil {
		middleware.AuditDetail(c, "address", m.Address)
	}
	return c.JSON(moved)
}

// RemoveNodeFromNetwork godoc
// @Summary Move a node back off the WireGuard network
// @Description For a node that moved over: checks SSH at its old address,
// @Description switches back to it, then removes its peer from the gateway
// @Description and docktrine-wg from the node. A node that joined over the
// @Description network can't leave it (409): remove it from Docktrine.
// @Tags network
// @Produce json
// @Param node path string true "Node name"
// @Success 200 {object} database.Server
// @Failure 404 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /network/members/{node} [delete]
func (h *Handler) RemoveNodeFromNetwork(c *fiber.Ctx) error {
	server, err := h.db.GetServerByName(c.Params("node"))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if server == nil {
		return c.Status(404).JSON(fiber.Map{"error": "node not found"})
	}
	if confirm := c.Query("confirm"); confirm != "" && confirm != server.Name {
		return c.Status(400).JSON(fiber.Map{"error": "confirm must be the node's name"})
	}
	middleware.AuditTarget(c, "server:"+server.Name)
	back, err := h.network.LeaveNode(c.UserContext(), server, nil)
	if errors.Is(err, hub.ErrNotMember) {
		return c.Status(404).JSON(fiber.Map{"error": err.Error()})
	}
	if err != nil {
		return networkNodeError(c, err)
	}
	return c.JSON(back)
}

type setMemberRequest struct {
	// A machine that sleeps or shuts down: asleep instead of stale or
	// down while it's away, and no alerts
	Intermittent *bool `json:"intermittent"`
}

// SetNetworkMember godoc
// @Summary Change a node's settings on the WireGuard network
// @Description intermittent marks a node that sleeps or shuts down (a
// @Description laptop, a desktop at home): while it's away its status is
// @Description asleep instead of stale or down, and it raises no alerts.
// @Description Nothing on the network changes.
// @Tags network
// @Accept json
// @Produce json
// @Param node path string true "Node name"
// @Param body body setMemberRequest true "What to change"
// @Success 200 {object} NetworkMember
// @Failure 400 {object} interface{}
// @Failure 404 {object} interface{}
// @Router /network/members/{node} [patch]
func (h *Handler) SetNetworkMember(c *fiber.Ctx) error {
	var req setMemberRequest
	if err := c.BodyParser(&req); err != nil || req.Intermittent == nil {
		return c.Status(400).JSON(fiber.Map{"error": "give what to change: {\"intermittent\": true|false}"})
	}
	server, err := h.db.GetServerByName(c.Params("node"))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if server == nil {
		return c.Status(404).JSON(fiber.Map{"error": "node not found"})
	}
	middleware.AuditTarget(c, "server:"+server.Name)
	m, err := h.db.GetNetworkMemberByServer(server.ID)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if m == nil {
		return c.Status(404).JSON(fiber.Map{"error": server.Name + " isn't on the network"})
	}
	if m, err = h.db.SetNetworkMemberIntermittent(m.ID, *req.Intermittent, time.Now()); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if m == nil {
		return c.Status(404).JSON(fiber.Map{"error": server.Name + " isn't on the network"})
	}
	middleware.AuditDetail(c, "intermittent", m.Intermittent)
	return c.JSON(memberView(*m, server.Name))
}

// RotateNetworkKey godoc
// @Summary Rotate a node's WireGuard key
// @Description The node makes a new key and switches to it, and the gateway
// @Description swaps its peer to it (same address, same routes). With no
// @Description handshake on the new key within two minutes both go back to
// @Description the old one, and rotation_error says why (502). A node that
// @Description isn't up (asleep, stale or down) can't be reached: the
// @Description rotation waits as pending and runs after its next handshake
// @Description (202). Only nodes' keys rotate. To shut out a key that may be
// @Description stolen at once, remove the node instead.
// @Tags network
// @Produce json
// @Param node path string true "Node name"
// @Param confirm query string false "The node's name, when given"
// @Success 200 {object} NetworkMember
// @Success 202 {object} NetworkMember
// @Failure 404 {object} interface{}
// @Failure 409 {object} interface{}
// @Failure 502 {object} NetworkMember
// @Router /network/members/{node}/rotate [post]
func (h *Handler) RotateNetworkKey(c *fiber.Ctx) error {
	server, err := h.db.GetServerByName(c.Params("node"))
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if server == nil {
		return c.Status(404).JSON(fiber.Map{"error": "node not found"})
	}
	if confirm := c.Query("confirm"); confirm != "" && confirm != server.Name {
		return c.Status(400).JSON(fiber.Map{"error": "confirm must be the node's name"})
	}
	middleware.AuditTarget(c, "server:"+server.Name)
	m, err := h.network.RotateNode(c.UserContext(), server)
	switch {
	case errors.Is(err, hub.ErrNotMember):
		return c.Status(404).JSON(fiber.Map{"error": server.Name + " isn't on the network"})
	case errors.Is(err, hub.ErrRotating):
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	case err != nil && m == nil:
		return c.Status(502).JSON(fiber.Map{"error": err.Error()})
	case err != nil:
		middleware.AuditDetail(c, "result", "failed")
		v := memberView(*m, server.Name)
		return c.Status(502).JSON(fiber.Map{"error": err.Error(), "member": v})
	}
	v := memberView(*m, server.Name)
	if v.Rotation == wgnet.RotationPending {
		middleware.AuditDetail(c, "result", "pending")
		return c.Status(202).JSON(v)
	}
	middleware.AuditDetail(c, "result", "rotated")
	return c.JSON(v)
}
