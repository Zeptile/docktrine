package main

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// nodeSample records what containers open on the node itself, for the
// report on its ports (docs/containers.md, "The
// ports' chains"). It looks in INPUT, where the ports will be closed, so it sees
// just what that would cut: not the ports Docker forwards to a container,
// but those that go through docker-proxy. Conntrack knows who opened a
// connection, however long ago.
type nodeSample struct {
	run   Runner
	table string
}

// The sets have no bridge names: nft 1.1 crashes listing an ifname in a
// concatenation. The report finds the containers by their addresses.
//
// in and out come after the host's firewall, so they don't have what it
// drops; try comes before it. Broadcasts and multicasts aren't for the
// node's own addresses.
//
// Each rule says "bridge" itself: loopback and network cards have no kind, so
// nft breaks off a rule that compares it, and '!= "bridge" return' lets them
// through.
const nodeSampleRules = `table inet %[1]s {
	set in4 { type ipv4_addr . inet_proto . ipv4_addr . inet_service; size 65535; flags dynamic; }
	set out4 { type ipv4_addr . inet_proto . ipv4_addr . inet_service; size 65535; flags dynamic; }
	set in6 { type ipv6_addr . inet_proto . ipv6_addr . inet_service; size 65535; flags dynamic; }
	set out6 { type ipv6_addr . inet_proto . ipv6_addr . inet_service; size 65535; flags dynamic; }
	set try4 { type ipv4_addr . inet_proto . ipv4_addr . inet_service; size 65535; flags dynamic; }
	set try6 { type ipv6_addr . inet_proto . ipv6_addr . inet_service; size 65535; flags dynamic; }
	chain try {
		type filter hook input priority -10; policy accept;
		meta iifkind "bridge" meta pkttype host ct direction original meta nfproto ipv4 meta l4proto { tcp, udp } add @try4 { ct original ip saddr . meta l4proto . ct original ip daddr . th dport }
		meta iifkind "bridge" meta pkttype host ct direction original meta nfproto ipv6 meta l4proto { tcp, udp } add @try6 { ct original ip6 saddr . meta l4proto . ct original ip6 daddr . th dport }
	}
	chain in {
		type filter hook input priority 300; policy accept;
		meta iifkind "bridge" meta pkttype host ct direction original meta nfproto ipv4 meta l4proto { tcp, udp } add @in4 { ct original ip saddr . meta l4proto . ct original ip daddr . th dport }
		meta iifkind "bridge" meta pkttype host ct direction original meta nfproto ipv6 meta l4proto { tcp, udp } add @in6 { ct original ip6 saddr . meta l4proto . ct original ip6 daddr . th dport }
	}
	chain out {
		type filter hook output priority 300; policy accept;
		meta oifkind "bridge" ct direction reply tcp flags & rst == 0 meta nfproto ipv4 meta l4proto tcp add @out4 { ct original ip saddr . meta l4proto . ct original ip daddr . th sport }
		meta oifkind "bridge" ct direction reply tcp flags & rst == 0 meta nfproto ipv6 meta l4proto tcp add @out6 { ct original ip6 saddr . meta l4proto . ct original ip6 daddr . th sport }
	}
}
`

func startNodeSample(run Runner) (*nodeSample, error) {
	s := &nodeSample{run: run, table: fmt.Sprintf("docktrine_wg_node_%d", os.Getpid())}
	if out, err := run.Run(fmt.Appendf(nil, nodeSampleRules, s.table), "nft", "-f", "-"); err != nil {
		return nil, fmt.Errorf("nft: %s", strings.TrimSpace(out))
	}
	return s, nil
}

func (s *nodeSample) remove() { s.run.Run(nil, "nft", "delete", "table", "inet", s.table) }

// read returns the connections the node answered: tcp by anything but a
// reset, udp by having the port bound, as an answer isn't a given. And those
// refused: dropped by the firewall, on a port that is bound.
func (s *nodeSample) read(procNet string) (flows, refused []wgnet.NodeFlow, err error) {
	listening, err := Listening(procNet)
	if err != nil {
		return nil, nil, err
	}
	bound := map[wgnet.Port]bool{}
	for _, l := range listening {
		if !strings.HasPrefix(l.Address, "127.") && l.Address != "::1" {
			bound[wgnet.Port{Protocol: l.Protocol, Port: l.Port}] = true
		}
	}
	flows = []wgnet.NodeFlow{}
	for _, v := range []string{"4", "6"} {
		// Before in: what comes meanwhile would look refused
		tried, err := s.set("try" + v)
		if err != nil {
			return nil, nil, err
		}
		in, err := s.set("in" + v)
		if err != nil {
			return nil, nil, err
		}
		for _, f := range tried {
			if !slices.Contains(in, f) && bound[wgnet.Port{Protocol: f.Protocol, Port: f.Port}] {
				refused = append(refused, f)
			}
		}
		answered, err := s.set("out" + v)
		if err != nil {
			return nil, nil, err
		}
		for _, f := range in {
			if (f.Protocol == "tcp" && slices.Contains(answered, f)) || (f.Protocol == "udp" && bound[wgnet.Port{Protocol: "udp", Port: f.Port}]) {
				flows = append(flows, f)
			}
		}
	}
	order := func(a, b wgnet.NodeFlow) int {
		return cmp.Or(cmp.Compare(a.Client, b.Client), cmp.Compare(a.Port, b.Port),
			cmp.Compare(a.Protocol, b.Protocol), cmp.Compare(a.Address, b.Address))
	}
	slices.SortFunc(flows, order)
	slices.SortFunc(refused, order)
	return flows, refused, nil
}

func (s *nodeSample) set(name string) ([]wgnet.NodeFlow, error) {
	out, err := s.run.Run(nil, "nft", "-j", "list", "set", "inet", s.table, name)
	if err != nil {
		return nil, fmt.Errorf("nft: %s", strings.TrimSpace(out))
	}
	elems, err := parseSet(out)
	if err != nil {
		return nil, err
	}
	flows := []wgnet.NodeFlow{}
	for _, c := range elems {
		if len(c) != 4 {
			continue
		}
		client, _ := c[0].(string)
		address, _ := c[2].(string)
		port, _ := c[3].(float64)
		if f := (wgnet.NodeFlow{Protocol: setProtocol(c[1]), Client: client, Address: address, Port: int(port)}); client != "" && address != "" && f.Protocol != "" && port > 0 {
			flows = append(flows, f)
		}
	}
	return flows, nil
}
