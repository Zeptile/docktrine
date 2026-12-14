package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"time"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// When the agent looks the gateway's name up again: WireGuard resolves an
// endpoint only when it's set, so a gateway that moved is found by
// resolving once the handshake is older than wgnet.StaleAfter, then every
// resolveEvery until it's fresh. Docktrine's own stack does the same.
const (
	resolveEvery   = 5 * time.Minute
	resolveTimeout = 5 * time.Second
)

func (a *Agent) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *Agent) resolve(host string) (netip.Addr, error) {
	ctx, cancel := context.WithTimeout(context.Background(), resolveTimeout)
	defer cancel()
	lookup := a.Resolve
	if lookup == nil {
		lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
		}
	}
	addrs, err := lookup(ctx, host)
	if err != nil {
		return netip.Addr{}, err
	}
	if len(addrs) == 0 {
		return netip.Addr{}, fmt.Errorf("no IPv4 address")
	}
	return addrs[0].Unmap(), nil
}

// endpoints turns each peer's endpoint name into the ip:port WireGuard
// gets. A peer that already has an endpoint on the right port keeps it
// while its handshake is fresh, so the 30-second re-apply doesn't look the
// name up each time, and a lookup that fails keeps the old one (with a
// warning). With no endpoint yet, a failed lookup is an error.
func (a *Agent) endpoints(c *wgnet.Config) (map[string]string, []string, error) {
	out := map[string]string{}
	var current map[string]PeerStatus
	var warnings []string
	for _, p := range c.Peers {
		if p.Endpoint == "" {
			continue
		}
		host, portStr, err := net.SplitHostPort(p.Endpoint)
		if err != nil {
			return nil, warnings, fmt.Errorf("peer endpoint %q: %w", p.Endpoint, err)
		}
		if _, err := netip.ParseAddr(host); err == nil {
			out[p.PublicKey] = p.Endpoint
			continue
		}
		port, _ := strconv.Atoi(portStr)
		if current == nil {
			current = map[string]PeerStatus{}
			if dump, err := a.Run.Run(nil, "wg", "show", c.Interface.Name, "dump"); err == nil {
				if _, peers, err := ParseDump(dump); err == nil {
					for _, ps := range peers {
						current[ps.PublicKey] = ps
					}
				}
			}
		}
		now := a.now()
		var have netip.AddrPort
		if ps, ok := current[p.PublicKey]; ok && ps.Endpoint != "" {
			if ap, err := netip.ParseAddrPort(ps.Endpoint); err == nil && int(ap.Port()) == port {
				have = ap
			}
		}
		if have.IsValid() {
			fresh := current[p.PublicKey].LatestHandshake > 0 &&
				now.Sub(time.Unix(current[p.PublicKey].LatestHandshake, 0)) < wgnet.StaleAfter
			last, tried := a.resolvedAt[p.PublicKey]
			if fresh || (tried && now.Sub(last) < resolveEvery) {
				out[p.PublicKey] = have.String()
				continue
			}
		}
		if a.resolvedAt == nil {
			a.resolvedAt = map[string]time.Time{}
		}
		a.resolvedAt[p.PublicKey] = now
		addr, err := a.resolve(host)
		if err != nil {
			if have.IsValid() {
				warnings = append(warnings, fmt.Sprintf("resolving %s: %v; keeping %s", host, err, have))
				out[p.PublicKey] = have.String()
				continue
			}
			return nil, warnings, fmt.Errorf("resolving the gateway's endpoint %s: %w", host, err)
		}
		ep := netip.AddrPortFrom(addr, uint16(port)).String()
		if have.IsValid() && have.String() != ep {
			a.logf("%s moved from %s to %s", host, have.Addr(), addr)
		}
		out[p.PublicKey] = ep
	}
	return out, warnings, nil
}
