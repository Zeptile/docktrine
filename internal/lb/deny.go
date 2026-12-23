package lb

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
)

// DenyList is the backends no route may use, whoever asks (see "Who can
// route where" in the design): the load balancer's admin socket and Docker
// sockets (any socket: backends are host:port), Docker's TCP ports,
// Docktrine's own port except for system routes, link-local and cloud
// metadata addresses, and the gateway's SSH port; with the WireGuard
// network on, Docktrine's address there and each node's SSH port at its
// address too (the gateway's address there is one of the gateway's).
type DenyList struct {
	// The gateway's own addresses and names, besides loopback, unspecified
	// and "localhost", which are always included
	GatewayHosts []string
	// Docktrine's port on the gateway; 0 skips the check
	DocktrinePort int
	// The gateway's SSH port; 0 means 22
	SSHPort int
	// Looks names up, so a name pointing at a refused address is refused
	// too. Nil checks names as written. A name can change what it points
	// at after it's saved, so this is a guard against mistakes, not a
	// boundary.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)

	// The WireGuard network, when it's on (zero: off). The gateway's
	// address there goes in GatewayHosts.
	Network netip.Prefix
	// Docktrine's address on it: refused, any port
	NetworkDocktrine netip.Addr
	// Each node's address on it and its SSH port there: refused
	NetworkSSH map[netip.Addr]int
}

// Ports Docker's API listens on over TCP.
var dockerPorts = []int{2375, 2376}

// Link-local and cloud metadata addresses.
var metadataPrefixes = []netip.Prefix{
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("fd00:ec2::254/128"),
}

// IsMetadata reports whether a is link-local or a cloud's metadata address,
// also through NAT64 (64:ff9b::/96).
func IsMetadata(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	if b := a.As16(); netip.MustParsePrefix("64:ff9b::/96").Contains(a) {
		a = netip.AddrFrom4([4]byte(b[12:]))
	}
	for _, p := range metadataPrefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// Check returns an error when a route from source may not send traffic to
// address.
func (d DenyList) Check(ctx context.Context, address, source string) error {
	host, port, err := splitBackend(address)
	if err != nil {
		return err
	}
	refuse := func(why string) error {
		return fmt.Errorf("backend %s is refused: %s", address, why)
	}
	if slices.Contains(dockerPorts, port) {
		return refuse("it's Docker's API port")
	}

	addrs := []netip.Addr{}
	if a, err := netip.ParseAddr(host); err == nil {
		addrs = append(addrs, a.Unmap())
	} else if d.Resolve != nil && !d.isGatewayName(host) {
		found, err := d.Resolve(ctx, host)
		if err != nil {
			return fmt.Errorf("backend %s: looking up %s: %v", address, host, err)
		}
		for _, a := range found {
			addrs = append(addrs, a.Unmap())
		}
	}

	onGateway := d.isGatewayName(host)
	for _, a := range addrs {
		if IsMetadata(a) {
			return refuse("link-local and metadata addresses can't be routed to")
		}
		if d.NetworkDocktrine.IsValid() && a == d.NetworkDocktrine {
			return refuse("it's Docktrine's own address on the WireGuard network")
		}
		if ssh, ok := d.NetworkSSH[a]; ok && port == ssh {
			return refuse("it's a node's SSH port on the WireGuard network")
		}
		if a.IsLoopback() || a.IsUnspecified() || d.isGatewayAddr(a) {
			onGateway = true
		}
	}
	if !onGateway {
		return nil
	}
	sshPort := d.SSHPort
	if sshPort == 0 {
		sshPort = 22
	}
	if port == sshPort {
		return refuse("it's the gateway's SSH port")
	}
	if d.DocktrinePort != 0 && port == d.DocktrinePort && source != SourceSystem {
		return refuse("it's Docktrine's own port, which only its system route uses")
	}
	return nil
}

func (d DenyList) isGatewayName(host string) bool {
	return host == "localhost" || slices.Contains(d.GatewayHosts, host)
}

func (d DenyList) isGatewayAddr(a netip.Addr) bool {
	for _, h := range d.GatewayHosts {
		if g, err := netip.ParseAddr(h); err == nil && g.Unmap() == a {
			return true
		}
	}
	return false
}

// OnNetwork returns the first of the route's backends on the WireGuard
// network ("" for none, or with the network off), names looked up as Check
// does. One that doesn't resolve hides none of the others: its error only
// comes back when no other backend is on the network.
func (d DenyList) OnNetwork(ctx context.Context, r Route) (string, error) {
	if !d.Network.IsValid() {
		return "", nil
	}
	var failed error
	for _, b := range r.Backends {
		host, _, err := splitBackend(b.Address)
		if err != nil {
			failed = err
			continue
		}
		var addrs []netip.Addr
		if a, err := netip.ParseAddr(host); err == nil {
			addrs = append(addrs, a.Unmap())
		} else if d.Resolve != nil {
			found, err := d.Resolve(ctx, host)
			if err != nil {
				failed = fmt.Errorf("backend %s: looking up %s: %v", b.Address, host, err)
				continue
			}
			for _, a := range found {
				addrs = append(addrs, a.Unmap())
			}
		}
		for _, a := range addrs {
			if d.Network.Contains(a) {
				return b.Address, nil
			}
		}
	}
	return "", failed
}

// SystemResolver looks names up with the system resolver, for DenyList.
func SystemResolver(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// CheckBackends runs the deny list over every backend of a route.
func (d DenyList) CheckBackends(ctx context.Context, r Route) error {
	for _, b := range r.Backends {
		if err := d.Check(ctx, b.Address, r.Source); err != nil {
			return err
		}
	}
	return nil
}
