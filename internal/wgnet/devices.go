package wgnet

import (
	"fmt"
	"net"
	"net/netip"
	"slices"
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
	// The network's DNS, the gateway's address; empty for a config made
	// without it (--no-dns)
	DNS []string `json:"dns,omitempty"`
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
		DNS:        dnsServers(n),
	}
}

// dnsServers is the network's DNS server: the gateway's address.
func dnsServers(n Network) []string {
	p, err := ParseCIDR(n.CIDR)
	if err != nil {
		return nil
	}
	gw, err := ReservedAddress(p, KindGateway)
	if err != nil {
		return nil
	}
	return []string{gw.String()}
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
	if len(d.DNS) > 0 {
		b.WriteString("DNS = " + strings.Join(d.DNS, ", ") + "\n")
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

// letDevicesIn puts, above each device's DROP in ChainDevices, the ports of
// the services it may open: each service's Members that are devices. The
// raw table sees every packet, not only a connection's first, so a port
// that goes cuts the device's open connections to it at once.
func (c *Config) letDevicesIn(services []GatewayService) {
	at := slices.IndexFunc(c.Firewall, func(ch Chain) bool { return ch.Name == ChainDevices })
	if at < 0 {
		return
	}
	devices := map[string]bool{}
	for _, r := range c.Firewall[at].Rules {
		if len(r) == 4 && r[0] == "-s" && r[3] == "DROP" {
			devices[r[1]] = true
		}
	}
	allowed := [][]string{}
	for _, s := range services {
		for _, m := range s.Members {
			if devices[m+"/32"] {
				allowed = append(allowed, []string{"-s", m + "/32", "-d", s.Address + "/32", "-p", s.Protocol,
					"--dport", strconv.Itoa(s.Port), "-j", "RETURN"})
			}
		}
	}
	if len(allowed) == 0 {
		return
	}
	slices.SortFunc(allowed, slices.Compare[[]string])
	allowed = slices.CompactFunc(allowed, slices.Equal[[]string])
	c.Firewall[at].Rules = append(allowed, c.Firewall[at].Rules...)
}

// ServeHostnames lets devices (their addresses) reach the load balancer's
// web ports on the gateway's own address, for private hostnames: a RETURN
// above each one's DROP in the raw table. The filter table already lets
// the tunnel in to those ports (ServeToNodes), and the load balancer's
// matcher decides which hostnames each device gets. Devices not among the
// config's peers are skipped; none, and the config renders as before.
func (c *Config) ServeHostnames(devices []string) error {
	at := slices.IndexFunc(c.Firewall, func(ch Chain) bool { return ch.Name == ChainDevices })
	if at < 0 || len(devices) == 0 {
		return nil
	}
	p, err := netip.ParsePrefix(c.Interface.Address)
	if err != nil {
		return err
	}
	gateway := p.Addr().String() + "/32"
	peers := map[string]bool{}
	for _, r := range c.Firewall[at].Rules {
		if len(r) == 4 && r[0] == "-s" && r[3] == "DROP" {
			peers[r[1]] = true
		}
	}
	allowed := [][]string{}
	for _, d := range devices {
		if !peers[d+"/32"] {
			continue
		}
		for _, port := range gatewayPorts {
			allowed = append(allowed, []string{"-s", d + "/32", "-d", gateway, "-p", port.Protocol,
				"--dport", strconv.Itoa(port.Port), "-j", "RETURN"})
		}
	}
	if len(allowed) == 0 {
		return nil
	}
	slices.SortFunc(allowed, slices.Compare[[]string])
	allowed = slices.CompactFunc(allowed, slices.Equal[[]string])
	c.Firewall[at].Rules = append(allowed, c.Firewall[at].Rules...)
	return nil
}
