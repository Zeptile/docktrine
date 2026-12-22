// Package wgnet is Docktrine's private WireGuard network: the network and
// its members, how addresses are given out, a member's status from its
// handshakes, and the config each member's agent applies. Everything here
// is pure; storing it is internal/database's job, and pushing configs is
// the reconcile loop's.
//
// Design: docs/roadmap/load-balancer.md#wireguard-network-phase-2.
package wgnet

import (
	"fmt"
	"net"
	"strings"
	"time"
)

// Defaults for a new network.
const (
	DefaultCIDR       = "10.88.0.0/16"
	DefaultListenPort = 51820
	// WireGuard's default for a 1500-byte link
	DefaultMTU       = 1420
	DefaultKeepalive = 25
)

// Kinds of member.
const (
	KindGateway   = "gateway"
	KindDocktrine = "docktrine"
	KindNode      = "node"
	// A user's own machine, with the standard WireGuard apps
	KindDevice = "device"
)

// Member statuses.
const (
	// Added, with no handshake yet
	StatusJoining = "joining"
	StatusUp      = "up"
	StatusStale   = "stale"
	StatusDown    = "down"
	// An intermittent member that's away: not an alert
	StatusAsleep = "asleep"
	// Being removed; its peer is already gone from the gateway
	StatusLeaving = "leaving"
	// A device past its expiry; its peer is gone from the gateway until
	// it's renewed
	StatusExpired = "expired"
)

// DefaultDeviceExpiryDays is how long a device's key lasts, by default.
const DefaultDeviceExpiryDays = 90

// Network is the one row of the network table. No row: the network is off.
type Network struct {
	CIDR       string `json:"cidr"`
	ListenPort int    `json:"listen_port"`
	// The gateway's public name (an IP is accepted, with a warning)
	Endpoint  string `json:"endpoint"`
	MTU       int    `json:"mtu"`
	Keepalive int    `json:"keepalive"`
	// How long a device's key lasts from when it's added or renewed; 0:
	// it doesn't expire. Not part of Validate: set apart from the rest
	DeviceExpiryDays int       `json:"device_expiry_days"`
	Enabled          bool      `json:"enabled"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// Member is a row of network_members.
type Member struct {
	ID   int64  `json:"id"`
	Kind string `json:"kind"`
	// Nodes only
	ServerID  *int64 `json:"server_id,omitempty"`
	Address   string `json:"address"`
	PublicKey string `json:"public_key"`
	// A key rotation: RotationStartedAt alone while it waits for the member
	// to be up (asked for), and PendingPublicKey too once it's switching
	// (RotationStartedAt is then when the switch began). See Rotation.
	PendingPublicKey  string     `json:"pending_public_key,omitempty"`
	RotationStartedAt *time.Time `json:"rotation_started_at,omitempty"`
	// Why the last rotation failed; cleared by the next one
	RotationError string `json:"rotation_error,omitempty"`
	// 0: the network's
	MTU             int        `json:"mtu,omitempty"`
	Intermittent    bool       `json:"intermittent"`
	Status          string     `json:"status"`
	LastHandshakeAt *time.Time `json:"last_handshake_at,omitempty"`
	// ip:port the gateway last saw
	Endpoint string `json:"endpoint,omitempty"`
	RxBytes  int64  `json:"rx_bytes"`
	TxBytes  int64  `json:"tx_bytes"`
	// Of the config last applied to this member
	ConfigHash string `json:"config_hash,omitempty"`
	// JSON: the server's host, ingress_host and ingress_port before it
	// moved over; empty for nodes that joined over the network
	MovedFrom string    `json:"moved_from,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Key rotation states (Member.Rotation).
const (
	// Asked for, waiting for the member to be up
	RotationPending = "pending"
	// The gateway has the new key; waiting for a handshake with it
	RotationSwitching = "switching"
)

// Rotation is the member's key rotation: "", RotationPending or
// RotationSwitching.
func (m Member) Rotation() string {
	switch {
	case m.PendingPublicKey != "":
		return RotationSwitching
	case m.RotationStartedAt != nil:
		return RotationPending
	}
	return ""
}

// GatewayKey is the key the gateway knows the member by: the new one while
// a rotation is switching.
func (m Member) GatewayKey() string {
	if m.PendingPublicKey != "" {
		return m.PendingPublicKey
	}
	return m.PublicKey
}

// Validate checks a network's settings and fills in defaults for zero
// values. warnings are fine to save but worth telling the user.
func (n *Network) Validate() (warnings []string, err error) {
	if n.CIDR == "" {
		n.CIDR = DefaultCIDR
	}
	if n.ListenPort == 0 {
		n.ListenPort = DefaultListenPort
	}
	if n.MTU == 0 {
		n.MTU = DefaultMTU
	}
	if n.Keepalive == 0 {
		n.Keepalive = DefaultKeepalive
	}

	if _, err := ParseCIDR(n.CIDR); err != nil {
		return nil, err
	}
	if n.ListenPort < 1 || n.ListenPort > 65535 {
		return nil, fmt.Errorf("listen port %d: must be 1 to 65535", n.ListenPort)
	}
	if err := checkMTU(n.MTU); err != nil {
		return nil, err
	}
	if n.Keepalive < 1 || n.Keepalive > 3600 {
		return nil, fmt.Errorf("keepalive %d: must be 1 to 3600 seconds", n.Keepalive)
	}

	n.Endpoint = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(n.Endpoint)), ".")
	if n.Endpoint == "" {
		return nil, fmt.Errorf("the gateway's endpoint is required: a public DNS name for it, e.g. wg.example.com")
	}
	if strings.Contains(n.Endpoint, ":") && net.ParseIP(n.Endpoint) == nil {
		return nil, fmt.Errorf("endpoint %q: give the name only; the port is the listen port", n.Endpoint)
	}
	if ip := net.ParseIP(n.Endpoint); ip != nil {
		warnings = append(warnings, fmt.Sprintf(
			"endpoint %s is an IP address: members can't follow the gateway if it changes; a DNS name can", n.Endpoint))
	} else if !validHostname(n.Endpoint) {
		return nil, fmt.Errorf("endpoint %q isn't a valid DNS name", n.Endpoint)
	}
	return warnings, nil
}

func checkMTU(mtu int) error {
	if mtu < 1280 || mtu > 9000 {
		return fmt.Errorf("MTU %d: must be 1280 to 9000", mtu)
	}
	return nil
}

// CheckMemberMTU checks a member's own MTU; 0 means the network's.
func CheckMemberMTU(mtu int) error {
	if mtu == 0 {
		return nil
	}
	return checkMTU(mtu)
}

func validHostname(h string) bool {
	if len(h) > 253 || !strings.Contains(h, ".") {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}
