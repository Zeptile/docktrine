package wgnet

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Port is a port the gateway's firewall lets in for the load balancer.
type Port struct {
	// tcp or udp
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
	// Only on the WireGuard network: let in from wg0 and dropped from
	// everywhere else, so it never opens to the internet (private routes)
	Private bool `json:"private,omitempty"`
}

func (p Port) String() string { return p.Protocol + "/" + strconv.Itoa(p.Port) }

// ParsePort reads "tcp/5432".
func ParsePort(s string) (Port, error) {
	proto, num, ok := strings.Cut(s, "/")
	n, err := strconv.Atoi(num)
	if !ok || err != nil || (proto != "tcp" && proto != "udp") || n < 1 || n > 65535 {
		return Port{}, fmt.Errorf("port %q: want tcp/N or udp/N", s)
	}
	return Port{Protocol: proto, Port: n}, nil
}

// CheckPorts checks ports from a config.
func CheckPorts(ports []Port) error {
	for _, p := range ports {
		if (p.Protocol != "tcp" && p.Protocol != "udp") || p.Port < 1 || p.Port > 65535 {
			return fmt.Errorf("port %s: want tcp or udp, 1 to 65535", p)
		}
	}
	return nil
}

// SortPorts sorts ports by protocol and number and drops duplicates, so the
// same set always renders the same config.
func SortPorts(ports []Port) []Port {
	out := slices.Clone(ports)
	slices.SortFunc(out, func(a, b Port) int {
		if c := strings.Compare(a.Protocol, b.Protocol); c != 0 {
			return c
		}
		if a.Port != b.Port {
			return a.Port - b.Port
		}
		// Public first, so it's the one kept below
		return boolOrder(a.Private) - boolOrder(b.Private)
	})
	// A port both public and private (a route changing, while the old
	// config and the new one are both open) is public until it settles
	return slices.CompactFunc(out, func(a, b Port) bool { return a.Protocol == b.Protocol && a.Port == b.Port })
}

func boolOrder(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Firewall managers the agent reports on the gateway.
const (
	// ufw, or no manager: the agent's own iptables chain
	FirewallIPTables = "iptables"
	// firewalld's runtime ports, over D-Bus
	FirewallD = "firewalld"
	// An nftables ruleset of the user's own that drops input: not managed
	FirewallUnknown = "unknown"
)

// Listener is a socket bound on the host, from /proc/net.
type Listener struct {
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
	Address  string `json:"address"`
}

// PortsReport is what `docktrine-wg ports` prints.
type PortsReport struct {
	// FirewallIPTables, FirewallD or FirewallUnknown
	Firewall string `json:"firewall"`
	// firewalld only: whether the agent reaches it over the system D-Bus
	// (its container has the socket mounted)
	DBus bool `json:"dbus"`
	// The config's ports and whether each is open now (the agent's rule
	// is there, or firewalld has it)
	Ports []PortState `json:"ports"`
	// What the daemon's last apply said about the ports, "" when it went
	// well
	Error string `json:"error,omitempty"`
	// Sockets bound on the host: TCP listening, UDP bound
	Listening []Listener `json:"listening"`
}

// PortState is a port of the config as the firewall has it.
type PortState struct {
	Port
	Open bool `json:"open"`
	// firewalld already had it open before the agent: the user's, never
	// removed
	User bool `json:"user,omitempty"`
}
