package manifest

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// host_ports: the node's own ports an environment's containers connect to,
// open to them where the others are closed. Design:
// docs/plans/container-security.md, "Reaching the node itself".

// HostPort is an entry of host_ports.
type HostPort struct {
	Port     int
	Protocol string
}

func (p HostPort) String() string { return strconv.Itoa(p.Port) + "/" + p.Protocol }

// ParseHostPort reads 9100/tcp, 53/udp, or 9100 for tcp.
func ParseHostPort(s string) (HostPort, error) {
	num, proto, ok := strings.Cut(s, "/")
	if !ok {
		proto = "tcp"
	}
	n, err := strconv.Atoi(num)
	if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != num || (proto != "tcp" && proto != "udp") {
		return HostPort{}, fmt.Errorf("%q must be a port of the node's and its protocol, such as 9100/tcp", s)
	}
	return HostPort{Port: n, Protocol: proto}, nil
}

func validateHostPorts(ports []string) error {
	seen := []HostPort{}
	for _, s := range ports {
		p, err := ParseHostPort(s)
		if err != nil {
			return fmt.Errorf("host_ports: %w", err)
		}
		if slices.Contains(seen, p) {
			return fmt.Errorf("host_ports: %s is there twice", p)
		}
		seen = append(seen, p)
	}
	return nil
}
