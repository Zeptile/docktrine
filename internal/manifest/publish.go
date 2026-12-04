package manifest

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// PortMapping is one port published on the node.
type PortMapping struct {
	// The node address it listens on; all of them when empty
	Address   string
	Host      int
	Container int
	// tcp or udp
	Protocol string
}

// Overlaps says whether two mappings need the same port on the node.
func (p PortMapping) Overlaps(o PortMapping) bool {
	everywhere := func(a string) bool { return a == "" || a == "0.0.0.0" }
	return p.Host == o.Host && p.Protocol == o.Protocol &&
		(p.Address == o.Address || everywhere(p.Address) || everywhere(o.Address))
}

// ParsePublish reads mappings written as [address:]hostPort:containerPort[/udp],
// e.g. "8080:80", "127.0.0.1:5432:5432" or "5353:53/udp".
func ParsePublish(values []string) ([]PortMapping, error) {
	mappings := make([]PortMapping, 0, len(values))
	for _, value := range values {
		invalid := fmt.Errorf("invalid port mapping %q, expected [address:]hostPort:containerPort[/udp]", value)

		rest, protocol, found := strings.Cut(value, "/")
		if !found {
			protocol = "tcp"
		}
		parts := strings.Split(rest, ":")
		if (protocol != "tcp" && protocol != "udp") || len(parts) < 2 || len(parts) > 3 {
			return nil, invalid
		}
		m := PortMapping{Protocol: protocol}
		if len(parts) == 3 {
			if ip := net.ParseIP(parts[0]); ip == nil || ip.To4() == nil {
				return nil, invalid
			}
			m.Address, parts = parts[0], parts[1:]
		}
		for i, port := range []*int{&m.Host, &m.Container} {
			n, err := strconv.Atoi(parts[i])
			if err != nil || n < 1 || n > 65535 {
				return nil, invalid
			}
			*port = n
		}
		for _, other := range mappings {
			if m.Overlaps(other) {
				return nil, fmt.Errorf("port %d is published twice", m.Host)
			}
		}
		mappings = append(mappings, m)
	}
	return mappings, nil
}
