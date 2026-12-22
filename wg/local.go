package main

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// Same-node services (design: docs/roadmap/private-network.md, "On the same
// node"): a consumer on the node of one of the service's replicas is sent
// straight to its container. The agent has no Docker socket: it finds the
// container in Docker's own DNAT rule for the port the replica publishes on
// the node's address, which Docker rewrites when the container restarts or
// is replaced. With none (the container is down, or Docker's nftables
// backend), the consumers go through the gateway.

// localNAT is the nat chain for c.Local, as Docker's rules stand now; nil
// when it needs none.
func (a *Agent) localNAT(c *wgnet.Config) (*wgnet.Chain, error) {
	if len(c.Local) == 0 {
		return nil, nil
	}
	self, err := netip.ParsePrefix(c.Interface.Address)
	if err != nil {
		return nil, err
	}
	// No DOCKER chain: nothing published, or not by iptables
	out, _ := a.iptIn(a.IPTables, "nat", "-S", "DOCKER")
	published := dockerPublished(out, self.Addr())
	return wgnet.LocalNAT(c, func(protocol string, port int) (netip.AddrPort, bool) {
		to, ok := published[wgnet.Port{Protocol: protocol, Port: port}]
		return to, ok
	})
}

// dockerPublished reads Docker's DNAT rules (`iptables -t nat -S DOCKER`)
// for ports published on address: where each one goes.
//
//	-A DOCKER -d 10.88.0.17/32 ! -i br-1 -p tcp -m tcp --dport 15432 -j DNAT --to-destination 10.89.0.2:5432
func dockerPublished(rules string, address netip.Addr) map[wgnet.Port]netip.AddrPort {
	out := map[wgnet.Port]netip.AddrPort{}
	for _, line := range strings.Split(rules, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "-A" || f[1] != "DOCKER" {
			continue
		}
		arg := func(name string) string {
			i := slices.Index(f, name)
			if i < 0 || i+1 >= len(f) || (i > 0 && f[i-1] == "!") {
				return ""
			}
			return f[i+1]
		}
		d, err := netip.ParsePrefix(arg("-d"))
		if err != nil || d.Bits() != 32 || d.Addr() != address || arg("-j") != "DNAT" {
			continue
		}
		port, err := strconv.Atoi(arg("--dport"))
		to, err2 := netip.ParseAddrPort(arg("--to-destination"))
		proto := arg("-p")
		if err != nil || err2 != nil || (proto != "tcp" && proto != "udp") {
			continue
		}
		key := wgnet.Port{Protocol: proto, Port: port}
		if _, ok := out[key]; !ok {
			out[key] = to
		}
	}
	return out
}

// refreshLocal makes the nat chain for the saved config's local services
// follow Docker's rules, between applies: a replaced or restarted container
// is reached again within seconds, and one that stopped is left for the
// gateway. It only touches iptables when the chain changes.
func (a *Agent) refreshLocal() ([]string, error) {
	c, err := a.Saved()
	if err != nil || c == nil || !c.HasInterface() {
		return nil, err
	}
	ch, err := a.localNAT(c)
	if err != nil {
		return nil, err
	}
	if a.localKnown && sameRules(a.local, ch) {
		return nil, nil
	}
	return a.syncLocal(ch)
}

func sameRules(a, b *wgnet.Chain) bool {
	if a == nil || b == nil {
		return a == b
	}
	return slices.EqualFunc(a.Rules, b.Rules, func(x, y []string) bool { return slices.Equal(x, y) })
}

// syncLocal puts the local nat chain in place, or removes it when nil.
func (a *Agent) syncLocal(ch *wgnet.Chain) ([]string, error) {
	var changed []string
	var err error
	if ch == nil {
		changed, err = a.removeChainsWith(a.IPTables, "nat", func(name string) bool { return name == wgnet.ChainServiceLocal })
	} else {
		changed, err = a.syncChain(a.IPTables, *ch)
	}
	if err == nil {
		a.local, a.localKnown = ch, true
	}
	return changed, err
}
