package wgnet

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// The network's DNS (design: docs/roadmap/private-network.md, "Names on
// devices"): the gateway's agent answers devices, on the gateway's address,
// for the names of what they may reach, and passes other lookups on to the
// gateway's own resolver. Nodes and the internet get nothing.

// DNSPort is where the gateway's agent answers, over udp and tcp.
const DNSPort = 53

// InternalSuffix ends the names of private services:
// <environment>.<app>.internal. The agent never passes a lookup under it on.
const InternalSuffix = ".internal"

// DNS is what the gateway's agent answers. Only with devices.
type DNS struct {
	// The gateway's address on the network, which the agent listens on
	Address string `json:"address"`
	// The devices that may ask
	Clients []string `json:"clients"`
	// Sorted by name
	Names []DNSName `json:"names"`
}

// DNSName is a name the agent answers with an address, to some devices.
type DNSName struct {
	// Lowercase, without the final dot
	Name    string `json:"name"`
	Address string `json:"address"`
	// The devices that may see it; to the others it doesn't exist
	Devices []string `json:"devices"`
}

// ServiceName is the name of an environment's private service.
func ServiceName(app, environment string) string {
	return environment + "." + app + InternalSuffix
}

// ServeDNS gives the gateway's config its DNS, for the devices among its
// peers: each may ask the gateway's address on DNSPort, above its DROP in
// the raw table and first in ChainInput. That's an ACCEPT, not a RETURN:
// the server is the agent's own, so the host's firewall has nothing to
// decide (ufw would drop it). Of names, each device sees those that list
// it. Call it after ServeToNodes; without devices it does nothing, so
// configs render as before.
func (c *Config) ServeDNS(names []DNSName) error {
	raw := slices.IndexFunc(c.Firewall, func(ch Chain) bool { return ch.Name == ChainDevices })
	input := slices.IndexFunc(c.Firewall, func(ch Chain) bool { return ch.Name == ChainInput })
	if raw < 0 {
		return nil
	}
	if input < 0 {
		return fmt.Errorf("the gateway's %s isn't there yet", ChainInput)
	}
	p, err := netip.ParsePrefix(c.Interface.Address)
	if err != nil {
		return err
	}
	gateway := p.Addr().String()
	clients := []string{}
	for _, r := range c.Firewall[raw].Rules {
		if len(r) == 4 && r[0] == "-s" && r[3] == "DROP" {
			clients = append(clients, strings.TrimSuffix(r[1], "/32"))
		}
	}
	slices.SortFunc(clients, func(a, b string) int {
		return netip.MustParseAddr(a).Compare(netip.MustParseAddr(b))
	})
	dns := &DNS{Address: gateway, Clients: clients, Names: []DNSName{}}
	for _, n := range names {
		if _, err := netip.ParseAddr(n.Address); err != nil {
			return fmt.Errorf("DNS name %s: address %q", n.Name, n.Address)
		}
		devices := []string{}
		for _, d := range n.Devices {
			if slices.Contains(clients, d) && !slices.Contains(devices, d) {
				devices = append(devices, d)
			}
		}
		if len(devices) == 0 {
			continue
		}
		slices.SortFunc(devices, func(a, b string) int {
			return netip.MustParseAddr(a).Compare(netip.MustParseAddr(b))
		})
		dns.Names = append(dns.Names, DNSName{Name: strings.ToLower(n.Name), Address: n.Address, Devices: devices})
	}
	slices.SortFunc(dns.Names, func(a, b DNSName) int { return strings.Compare(a.Name, b.Name) })

	let := [][]string{}
	accept := [][]string{}
	for _, d := range clients {
		for _, proto := range []string{"tcp", "udp"} {
			match := []string{"-s", d + "/32", "-d", gateway + "/32", "-p", proto, "--dport", fmt.Sprint(DNSPort)}
			let = append(let, concat(match, "-j", "RETURN"))
			accept = append(accept, concat(match, "-j", "ACCEPT"))
		}
	}
	c.Firewall[raw].Rules = append(let, c.Firewall[raw].Rules...)
	c.Firewall[input].Rules = append(accept, c.Firewall[input].Rules...)
	c.DNS = dns
	return nil
}

// CheckDNS checks a DNS config as the agent receives it.
func CheckDNS(d *DNS) error {
	if d == nil {
		return nil
	}
	if _, err := netip.ParseAddr(d.Address); err != nil {
		return fmt.Errorf("dns: address %q", d.Address)
	}
	for _, a := range d.Clients {
		if _, err := netip.ParseAddr(a); err != nil {
			return fmt.Errorf("dns: client %q", a)
		}
	}
	for _, n := range d.Names {
		if n.Name == "" || n.Name != strings.ToLower(n.Name) || strings.HasSuffix(n.Name, ".") || len(n.Name) > 253 {
			return fmt.Errorf("dns: name %q", n.Name)
		}
		if _, err := netip.ParseAddr(n.Address); err != nil {
			return fmt.Errorf("dns: %s: address %q", n.Name, n.Address)
		}
		for _, a := range n.Devices {
			if _, err := netip.ParseAddr(a); err != nil {
				return fmt.Errorf("dns: %s: device %q", n.Name, a)
			}
		}
	}
	return nil
}

// DNSStatus is the DNS part of the agent's status.
type DNSStatus struct {
	// The address it answers on; "" while it can't
	Listening string `json:"listening"`
	// Why it can't (port 53 taken, say); ""
	Error string `json:"error,omitempty"`
}
