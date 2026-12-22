package wgnet

import (
	"errors"
	"fmt"
	"net/netip"
	"time"
)

// Offsets from the network's base address.
const (
	GatewayOffset   = 1
	DocktrineOffset = 2
	// .3 to .15 are kept for more gateways and load balancer instances
	FirstNodeOffset = 16
)

// MaxPrefixLen is the smallest network allowed: a /27 has nodes .16 to .30.
const MaxPrefixLen = 27

// ErrNoAddress means every address is held, by members or services.
var ErrNoAddress = errors.New("no free address left in the network")

// ParseCIDR parses a network's CIDR: IPv4, private (RFC 1918 or the shared
// 100.64.0.0/10 range), written as its base address, /8 to /27.
func ParseCIDR(s string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("CIDR %q: %w", s, err)
	}
	if !p.Addr().Is4() {
		return netip.Prefix{}, fmt.Errorf("CIDR %s: must be IPv4", s)
	}
	if p.Masked() != p {
		return netip.Prefix{}, fmt.Errorf("CIDR %s: write it as its base address, %s", s, p.Masked())
	}
	if p.Bits() < 8 || p.Bits() > MaxPrefixLen {
		return netip.Prefix{}, fmt.Errorf("CIDR %s: must be /8 to /%d", s, MaxPrefixLen)
	}
	private := false
	for _, r := range privateRanges {
		if r.Bits() <= p.Bits() && r.Contains(p.Addr()) {
			private = true
		}
	}
	if !private {
		return netip.Prefix{}, fmt.Errorf("CIDR %s: must be inside 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16 or 100.64.0.0/10", s)
	}
	return p, nil
}

var privateRanges = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"),
}

// At returns the address at offset from the network's base.
func At(p netip.Prefix, offset uint32) netip.Addr {
	b := p.Addr().As4()
	v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	v += offset
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}

// size is how many addresses the network has, broadcast included.
func size(p netip.Prefix) uint32 {
	return 1 << (32 - p.Bits())
}

// ReservedAddress returns the fixed address of the gateway or Docktrine.
func ReservedAddress(p netip.Prefix, kind string) (netip.Addr, error) {
	switch kind {
	case KindGateway:
		return At(p, GatewayOffset), nil
	case KindDocktrine:
		return At(p, DocktrineOffset), nil
	}
	return netip.Addr{}, fmt.Errorf("a %s has no fixed address", kind)
}

// NodeAddress picks a node's address, from the bottom of the range. given
// holds every address ever given out with when it was last used (given
// out, or released); held the ones in use now, by members or services. It
// takes the lowest node address never given out, then the one released the
// longest ago, so a removed node's address isn't the next one handed out.
func NodeAddress(p netip.Prefix, given map[netip.Addr]time.Time, held map[netip.Addr]bool) (netip.Addr, error) {
	return pickAddress(p, given, held, false)
}

// TopAddress picks an address like NodeAddress, from the top of the range
// down: what private services (and later devices) take. Both ends share
// the range, so they only meet once it's nearly full.
func TopAddress(p netip.Prefix, given map[netip.Addr]time.Time, held map[netip.Addr]bool) (netip.Addr, error) {
	return pickAddress(p, given, held, true)
}

func pickAddress(p netip.Prefix, given map[netip.Addr]time.Time, held map[netip.Addr]bool, down bool) (netip.Addr, error) {
	var oldest netip.Addr
	var oldestAt time.Time
	// The last address is the broadcast address
	last := size(p) - 2
	for i := uint32(FirstNodeOffset); i <= last; i++ {
		off := i
		if down {
			off = last - (i - FirstNodeOffset)
		}
		a := At(p, off)
		if held[a] {
			continue
		}
		at, ok := given[a]
		if !ok {
			return a, nil
		}
		if !oldest.IsValid() || at.Before(oldestAt) {
			oldest, oldestAt = a, at
		}
	}
	if !oldest.IsValid() {
		return netip.Addr{}, ErrNoAddress
	}
	return oldest, nil
}

// The gateway's ports for private services: a service's address is
// redirected to one, where the load balancer listens.
const (
	FirstServicePort = 20000
	LastServicePort  = 24999
)

// ErrNoServicePort means every one of them is taken.
var ErrNoServicePort = fmt.Errorf("no free port left on the gateway for private services (%d-%d)", FirstServicePort, LastServicePort)

// ServicePort is the lowest gateway port that isn't taken.
func ServicePort(taken map[int]bool) (int, error) {
	for p := FirstServicePort; p <= LastServicePort; p++ {
		if !taken[p] {
			return p, nil
		}
	}
	return 0, ErrNoServicePort
}
