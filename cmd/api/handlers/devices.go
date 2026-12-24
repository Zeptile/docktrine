package handlers

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/gofiber/fiber/v2"
)

// Devices: people's own machines on the WireGuard network (design:
// docs/roadmap/private-network.md#devices). Everyone manages their own;
// network.manage sees and removes everyone's.

// NetworkDevice is a device as the API shows it: no key.
type NetworkDevice struct {
	ID              int64      `json:"id"`
	Name            string     `json:"name"`
	Owner           string     `json:"owner"`
	Address         string     `json:"address"`
	Status          string     `json:"status"`
	LastHandshakeAt *time.Time `json:"last_handshake_at,omitempty"`
	Endpoint        string     `json:"endpoint,omitempty"`
	RxBytes         int64      `json:"rx_bytes"`
	TxBytes         int64      `json:"tx_bytes"`
	// nil: it doesn't expire
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// Expires within 7 days, or has: time to renew it
	ExpiresSoon bool      `json:"expires_soon"`
	Temporary   bool      `json:"temporary"`
	CreatedAt   time.Time `json:"created_at"`
}

func deviceView(d database.NetworkDevice, now time.Time) NetworkDevice {
	return NetworkDevice{ID: d.ID, Name: d.Name, Owner: d.Owner, Address: d.Address, Status: d.Status,
		LastHandshakeAt: d.LastHandshakeAt, Endpoint: d.Endpoint, RxBytes: d.RxBytes, TxBytes: d.TxBytes,
		ExpiresAt: d.ExpiresAt, ExpiresSoon: d.ExpiresAt != nil && d.ExpiresAt.Sub(now) <= database.DeviceWarnBefore,
		Temporary: d.Temporary, CreatedAt: d.CreatedAt}
}

// ListNetworkDevices godoc
// @Summary Your devices on the WireGuard network
// @Description all=true lists everyone's, with network.manage.
// @Tags network
// @Produce json
// @Param all query bool false "Everyone's devices (network.manage)"
// @Success 200 {array} NetworkDevice
// @Failure 403 {object} interface{}
// @Router /network/devices [get]
func (h *Handler) ListNetworkDevices(c *fiber.Ctx) error {
	p := middleware.GetPrincipal(c)
	var owner *int64
	if c.QueryBool("all") {
		if !p.CanGlobally(access.NetworkManage) {
			return deniedDevices(c)
		}
	} else if owner = p.UserID(); owner == nil {
		return c.JSON([]NetworkDevice{})
	}
	devices, err := h.db.ListNetworkDevices(owner)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	now := time.Now()
	out := make([]NetworkDevice, 0, len(devices))
	for _, d := range devices {
		out = append(out, deviceView(d, now))
	}
	return c.JSON(out)
}

func deniedDevices(c *fiber.Ctx) error {
	middleware.AuditDetail(c, "missing_permission", string(access.NetworkManage))
	return c.Status(403).JSON(fiber.Map{"error": "only network.manage sees or changes other people's devices"})
}

type addDeviceRequest struct {
	// Lowercase letters, digits and dashes, up to 15: wg-quick names the
	// interface after the config file
	Name string `json:"name"`
	// The device's WireGuard public key; its private key never leaves it
	PublicKey string `json:"public_key"`
	// A temporary device (docktrine connect): it lasts 2 minutes unless
	// renewed, and is removed, not kept expired, when it isn't
	Temporary bool `json:"temporary"`
}

// AddedDevice is a new device and its config, without the private key.
type AddedDevice struct {
	Device NetworkDevice      `json:"device"`
	Config wgnet.DeviceConfig `json:"config"`
}

// AddNetworkDevice godoc
// @Summary Add one of your devices to the WireGuard network
// @Description The device makes its key pair; Docktrine gets the public key
// @Description only, and answers with the rest of its config (address,
// @Description gateway, the network's range). It expires after the network's
// @Description device_expiry_days. It opens the private services of the
// @Description environments its owner has apps.connect on. A temporary one
// @Description (docktrine connect) lasts 2 minutes from each renewal and is
// @Description removed once that's up.
// @Tags network
// @Accept json
// @Produce json
// @Param body body addDeviceRequest true "Name and public key"
// @Success 201 {object} AddedDevice
// @Failure 400 {object} interface{}
// @Failure 409 {object} interface{}
// @Router /network/devices [post]
func (h *Handler) AddNetworkDevice(c *fiber.Ctx) error {
	p := middleware.GetPrincipal(c)
	owner := p.UserID()
	if owner == nil {
		return c.Status(400).JSON(fiber.Map{"error": "a device belongs to a user: use a user's API key or sign in"})
	}
	var req addDeviceRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid device: " + err.Error()})
	}
	middleware.AuditTarget(c, "device:"+p.User.Username+"/"+req.Name)
	if err := wgnet.CheckDeviceName(req.Name); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	if err := wgnet.CheckKey(req.PublicKey); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "public_key: " + err.Error()})
	}
	n, err := h.db.GetNetwork()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if n == nil || !n.Enabled {
		return c.Status(409).JSON(fiber.Map{"error": "the private network is off: an admin turns it on with docktrine network enable"})
	}
	gatewayKey, err := h.gatewayKey()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if gatewayKey == "" {
		return c.Status(409).JSON(fiber.Map{"error": "the gateway hasn't joined the network yet: try again in a minute"})
	}
	d, err := h.db.AddNetworkDevice(*owner, req.Name, req.PublicKey, req.Temporary, time.Now())
	switch {
	case errors.Is(err, database.ErrDeviceExists):
		return c.Status(409).JSON(fiber.Map{"error": err.Error() + ": remove it first, or pick another name"})
	case errors.Is(err, wgnet.ErrNoAddress):
		return c.Status(409).JSON(fiber.Map{"error": err.Error()})
	case err != nil:
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditDetail(c, "address", d.Address)
	if d.Temporary {
		middleware.AuditDetail(c, "temporary", "true")
	}
	h.pushNetworkNow()
	return c.Status(201).JSON(AddedDevice{Device: deviceView(*d, time.Now()), Config: wgnet.NewDeviceConfig(*n, d.Address, gatewayKey)})
}

// gatewayKey is the gateway's public key, "" before it joined.
func (h *Handler) gatewayKey() (string, error) {
	members, err := h.db.ListNetworkMembers()
	if err != nil {
		return "", err
	}
	for _, m := range members {
		if m.Kind == wgnet.KindGateway {
			return m.PublicKey, nil
		}
	}
	return "", nil
}

// AccessChanged is called after a change of users, teams, roles or grants:
// devices have their owners' access, so the gateway renders its rules again.
func (h *Handler) AccessChanged() { h.pushNetwork() }

// pushNetworkNow applies the gateway's config before answering, so a
// device that connects at once has its peer there: otherwise its first
// handshake goes unanswered and wireguard-go tries again only after 5 s,
// and its first lookup finds no DNS. Failing that, the loop does it.
func (h *Handler) pushNetworkNow() {
	if h.network == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.network.Reconcile(ctx); err != nil {
		h.network.Push()
		return
	}
	// And its DNS answers the device's first lookup
	ctx, cancel = context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	h.network.DNSReady(ctx)
}

func (h *Handler) pushNetwork() {
	if h.network != nil {
		h.network.Push()
	}
}

// ownDevice loads the device of :id for its owner or network.manage; nil
// when it has answered.
func (h *Handler) ownDevice(c *fiber.Ctx) (*database.NetworkDevice, error) {
	id, err := strconv.ParseInt(c.Params("id"), 10, 64)
	if err != nil {
		return nil, c.Status(400).JSON(fiber.Map{"error": "invalid device id"})
	}
	d, err := h.db.GetNetworkDevice(id)
	if err != nil {
		return nil, c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	p := middleware.GetPrincipal(c)
	mine := d != nil && p.UserID() != nil && *p.UserID() == d.OwnerID
	if d == nil || !mine && !p.CanGlobally(access.NetworkManage) {
		// Someone else's is as good as missing, unless one may see them
		if d != nil && p.CanGlobally(access.NetworkView) {
			middleware.AuditTarget(c, "device:"+d.Owner+"/"+d.Name)
			return nil, deniedDevices(c)
		}
		return nil, c.Status(404).JSON(fiber.Map{"error": "device not found"})
	}
	middleware.AuditTarget(c, "device:"+d.Owner+"/"+d.Name)
	return d, nil
}

// RenewNetworkDevice godoc
// @Summary Renew a device's key
// @Description It lasts the network's device_expiry_days again from now (a
// @Description temporary device: 2 minutes). An expired device comes back as
// @Description it was: its config works again.
// @Tags network
// @Produce json
// @Param id path int true "Device id"
// @Success 200 {object} NetworkDevice
// @Failure 403 {object} interface{}
// @Failure 404 {object} interface{}
// @Router /network/devices/{id}/renew [post]
func (h *Handler) RenewNetworkDevice(c *fiber.Ctx) error {
	d, err := h.ownDevice(c)
	if d == nil {
		return err
	}
	before := "never"
	if d.ExpiresAt != nil {
		before = d.ExpiresAt.UTC().Format(time.RFC3339)
	}
	renewed, err := h.db.RenewNetworkDevice(d.ID, time.Now())
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if renewed == nil {
		return c.Status(404).JSON(fiber.Map{"error": "device not found"})
	}
	after := "never"
	if renewed.ExpiresAt != nil {
		after = renewed.ExpiresAt.UTC().Format(time.RFC3339)
	}
	if renewed.Temporary {
		// docktrine connect renews every 30 s: its add and remove are in
		// the log, its lease isn't, and the gateway's config is unchanged
		middleware.AuditSkip(c)
		return c.JSON(deviceView(*renewed, time.Now()))
	}
	middleware.AuditDetail(c, "before", before)
	middleware.AuditDetail(c, "after", after)
	h.pushNetworkNow()
	return c.JSON(deviceView(*renewed, time.Now()))
}

// RemoveNetworkDevice godoc
// @Summary Remove a device from the WireGuard network
// @Description The gateway drops its peer within seconds; its config stops
// @Description working for good.
// @Tags network
// @Param id path int true "Device id"
// @Success 204
// @Failure 403 {object} interface{}
// @Failure 404 {object} interface{}
// @Router /network/devices/{id} [delete]
func (h *Handler) RemoveNetworkDevice(c *fiber.Ctx) error {
	d, err := h.ownDevice(c)
	if d == nil {
		return err
	}
	middleware.AuditDetail(c, "address", d.Address)
	if _, err := h.db.RemoveNetworkMember(d.ID); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	h.pushNetwork()
	return c.SendStatus(204)
}

type networkSettingsRequest struct {
	// How long a device's key lasts, in days; 0: it doesn't expire
	DeviceExpiryDays *int `json:"device_expiry_days"`
}

// UpdateNetworkSettings godoc
// @Summary Change the WireGuard network's settings
// @Description device_expiry_days: how long a device's key lasts from when
// @Description it's added or renewed (90 by default); 0 turns expiry off,
// @Description also for the devices that haven't expired yet.
// @Tags network
// @Accept json
// @Produce json
// @Param body body networkSettingsRequest true "What to change"
// @Success 200 {object} wgnet.Network
// @Failure 400 {object} interface{}
// @Failure 404 {object} interface{}
// @Router /network [patch]
func (h *Handler) UpdateNetworkSettings(c *fiber.Ctx) error {
	var req networkSettingsRequest
	if err := c.BodyParser(&req); err != nil || req.DeviceExpiryDays == nil {
		return c.Status(400).JSON(fiber.Map{"error": "give what to change: {\"device_expiry_days\": 90}"})
	}
	n, err := h.db.GetNetwork()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if n == nil {
		return c.Status(404).JSON(fiber.Map{"error": "the network is off"})
	}
	if err := h.db.SetDeviceExpiry(*req.DeviceExpiryDays); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditDetail(c, "device_expiry_days", fmt.Sprintf("%d → %d", n.DeviceExpiryDays, *req.DeviceExpiryDays))
	if n, err = h.db.GetNetwork(); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	h.pushNetwork()
	return c.JSON(n)
}

// ConnectService is a private service the caller may open from a device:
// what docktrine connect lists and forwards.
type ConnectService struct {
	// <environment>.<app>.internal, or <database>.internal
	Name string `json:"name"`
	// A managed database; it has no app or environment
	Database    string               `json:"database,omitempty"`
	App         string               `json:"app"`
	Environment string               `json:"environment"`
	Server      string               `json:"server"`
	Address     string               `json:"address"`
	Ports       []ConnectServicePort `json:"ports"`
}

// ConnectServicePort is a port of a ConnectService.
type ConnectServicePort struct {
	Port int `json:"port"`
	// tcp or udp
	Protocol string `json:"protocol"`
}

// ListConnectServices godoc
// @Summary Private services you may open from a device
// @Description The private services of the environments the caller has
// @Description apps.connect on, and the managed databases they have
// @Description databases.connect on: what their devices reach, by name,
// @Description address and port. docktrine connect lists them to pick from.
// @Tags network
// @Produce json
// @Success 200 {array} ConnectService
// @Router /network/services [get]
func (h *Handler) ListConnectServices(c *fiber.Ctx) error {
	p := middleware.GetPrincipal(c)
	out := []ConnectService{}
	services, err := h.db.ListPrivateServices()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	envs, err := h.db.ListEnvironments()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	byID := map[int64]*database.Environment{}
	for i := range envs {
		byID[envs[i].ID] = &envs[i]
	}
	for _, s := range services {
		e := byID[s.EnvironmentID]
		if e == nil || len(s.Ports) == 0 || !p.Can(access.AppsConnect, envResource(e)) {
			continue
		}
		cs := ConnectService{Name: wgnet.ServiceName(s.App, s.Environment), App: s.App, Environment: s.Environment,
			Server: e.Server, Address: s.Address, Ports: []ConnectServicePort{}}
		for _, port := range s.Ports {
			cs.Ports = append(cs.Ports, ConnectServicePort{Port: port.Port, Protocol: port.Protocol})
		}
		out = append(out, cs)
	}
	databases, err := h.connectDatabases(p)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(append(out, databases...))
}
