package wgnet

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// MaxDeviceName is the longest device name: wg-quick names the interface
// after the config file, and an interface name has at most 15 characters.
const MaxDeviceName = 15

// CheckDeviceName checks a device's name: lowercase letters, digits and
// dashes, starting with a letter, at most MaxDeviceName long.
func CheckDeviceName(name string) error {
	if name == "" || len(name) > MaxDeviceName {
		return fmt.Errorf("device name %q: 1 to %d characters (wg-quick names the interface after it)", name, MaxDeviceName)
	}
	for i, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' && i > 0 || c == '-' && i > 0) {
			return fmt.Errorf("device name %q: lowercase letters, digits and dashes, starting with a letter", name)
		}
	}
	return nil
}

// DeviceConfig is everything of a device's WireGuard config but its private
// key, which Docktrine never sees: the CLI or the browser adds it (File).
type DeviceConfig struct {
	// The device's address, e.g. 10.88.255.253/32
	Address    string `json:"address"`
	MTU        int    `json:"mtu"`
	GatewayKey string `json:"gateway_public_key"`
	// host:port of the gateway
	Endpoint string `json:"endpoint"`
	// The network's range alone: a split tunnel
	AllowedIPs []string `json:"allowed_ips"`
	Keepalive  int      `json:"persistent_keepalive"`
}

// NewDeviceConfig is the config of a device at address on network n, whose
// gateway has the key gatewayKey.
func NewDeviceConfig(n Network, address, gatewayKey string) DeviceConfig {
	return DeviceConfig{
		Address:    address + "/32",
		MTU:        n.MTU,
		GatewayKey: gatewayKey,
		Endpoint:   net.JoinHostPort(n.Endpoint, strconv.Itoa(n.ListenPort)),
		AllowedIPs: []string{n.CIDR},
		Keepalive:  n.Keepalive,
	}
}

// File is the config as the WireGuard apps and wg-quick read it, with the
// device's private key.
func (d DeviceConfig) File(privateKey string) string {
	var b strings.Builder
	b.WriteString("[Interface]\n")
	b.WriteString("PrivateKey = " + privateKey + "\n")
	b.WriteString("Address = " + d.Address + "\n")
	if d.MTU != 0 {
		b.WriteString("MTU = " + strconv.Itoa(d.MTU) + "\n")
	}
	b.WriteString("\n[Peer]\n")
	b.WriteString("PublicKey = " + d.GatewayKey + "\n")
	b.WriteString("Endpoint = " + d.Endpoint + "\n")
	b.WriteString("AllowedIPs = " + strings.Join(d.AllowedIPs, ", ") + "\n")
	if d.Keepalive != 0 {
		b.WriteString("PersistentKeepalive = " + strconv.Itoa(d.Keepalive) + "\n")
	}
	return b.String()
}
