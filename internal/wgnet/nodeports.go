package wgnet

import (
	"fmt"
	"net/netip"
	"slices"
	"strconv"
)

// The chains that close a machine's own ports to its containers (design:
// docs/plans/container-security.md, "Reaching the node itself"), in iptables
// and ip6tables. The agent renders them (NodePortChains), as they follow
// Docker's networks on the machine.
const (
	// From INPUT and from DOCKER-USER: sends on what comes from Docker's
	// bridges, one rule per bridge
	ChainNodeInput    = "DOCKTRINE-WG-NODE"
	ChainNodeMetadata = "DOCKTRINE-WG-META"
	// What happens to it there
	ChainNodeInputRules    = "DOCKTRINE-WG-NODE-IN"
	ChainNodeMetadataRules = "DOCKTRINE-WG-META-OUT"
)

// NodePorts closes the machine's own ports, and the cloud's metadata
// addresses, to its containers. Nil: they're open.
type NodePorts struct {
	// Seconds after which the agent opens them again by itself, unless it
	// gets a config without this first: Docktrine checks meanwhile that
	// everything still answers. 0: they're closed for good
	Trial int `json:"trial,omitempty"`
	// What apps declare (host_ports:), by their network's bridge
	Declared []BridgePort `json:"declared"`
	// Ports open to every container: the gateway's load balancer's
	Public []Port `json:"public,omitempty"`
	// Bridges left out: Docktrine's own, on its machine
	Except []string `json:"except,omitempty"`
}

// BridgePort is a port of the machine's that containers on a bridge may open.
type BridgePort struct {
	Bridge string `json:"bridge"`
	Port
}

// MaxTrial is the longest a trial may take, in seconds.
const MaxTrial = 600

// Check refuses what the rules can't be made of.
func (n *NodePorts) Check() error {
	if n == nil {
		return nil
	}
	if n.Trial < 0 || n.Trial > MaxTrial {
		return fmt.Errorf("node ports: a trial of %d s", n.Trial)
	}
	for _, d := range n.Declared {
		if err := checkBridge(d.Bridge); err != nil {
			return fmt.Errorf("node ports: %w", err)
		}
		if err := CheckPorts([]Port{d.Port}); err != nil {
			return fmt.Errorf("node ports: %w", err)
		}
	}
	for _, b := range n.Except {
		if err := checkBridge(b); err != nil {
			return fmt.Errorf("node ports: %w", err)
		}
	}
	if err := CheckPorts(n.Public); err != nil {
		return fmt.Errorf("node ports: %w", err)
	}
	return nil
}

// Sort puts n in the order that makes the same config of the same ports.
func (n *NodePorts) Sort() {
	slices.SortFunc(n.Declared, func(a, b BridgePort) int {
		return slices.Compare([]string{a.Bridge, a.Protocol, fmt.Sprintf("%05d", a.Port.Port)}, []string{b.Bridge, b.Protocol, fmt.Sprintf("%05d", b.Port.Port)})
	})
	n.Declared = slices.Compact(n.Declared)
	n.Public = SortPorts(n.Public)
	n.Except = sortedUnique(n.Except)
}

// Bridges are the machine's bridges as the agent finds them.
type Bridges struct {
	// Docker's that ChainNodeInput's wildcard misses, as they were given a
	// name
	Named []string
	// The user's own that it would take for Docker's, such as br-lan
	Foreign []string
	// The machine's own addresses that its resolv.conf names: Docker gives
	// them to containers as their resolver
	Resolvers []netip.Addr
}

// metadataAddresses are where clouds serve a machine's metadata, which can
// have its credentials: most of them, AWS's for containers, Scaleway,
// Alibaba, Azure's agent, then AWS, Google and Scaleway over IPv6.
var metadataAddresses = []netip.Addr{
	netip.MustParseAddr("169.254.169.254"), netip.MustParseAddr("169.254.170.2"),
	netip.MustParseAddr("169.254.42.42"), netip.MustParseAddr("100.100.100.200"),
	netip.MustParseAddr("168.63.129.16"),
	netip.MustParseAddr("fd00:ec2::254"), netip.MustParseAddr("fd20:ce::254"), netip.MustParseAddr("fd00:42::42"),
}

// IsMetadata says whether a connection to address and port is one to a
// cloud's metadata that closing the node's ports cuts off. DNS isn't: some
// clouds' resolver has the same address.
func IsMetadata(address string, port int) bool {
	a, err := netip.ParseAddr(address)
	return err == nil && port != 53 && slices.Contains(metadataAddresses, a)
}

// NodePortChains are the chains of c.NodePorts, for iptables or ip6tables.
// A chain with no From is only jumped to from the one after it.
func NodePortChains(c *Config, on Bridges, ipv6 bool) ([]Chain, error) {
	n := c.NodePorts
	if n == nil {
		return nil, nil
	}
	if err := n.Check(); err != nil {
		return nil, err
	}
	network, err := netip.ParsePrefix(c.Interface.Address)
	if err != nil {
		return nil, err
	}

	// By bridge: the wildcard has the networks Docker makes between two
	// looks at them
	from := func(chain string) [][]string {
		rules := [][]string{}
		for _, b := range sortedUnique(slices.Concat(n.Except, on.Foreign)) {
			rules = append(rules, []string{"-i", b, "-j", "RETURN"})
		}
		for _, b := range append([]string{"docker0", "br-+"}, sortedUnique(on.Named)...) {
			rules = append(rules, []string{"-i", b, "-j", chain})
		}
		return rules
	}
	port := func(p Port) []string {
		return []string{"-p", p.Protocol, "-m", p.Protocol, "--dport", strconv.Itoa(p.Port)}
	}
	icmp := "icmp"
	if ipv6 {
		// Neighbour discovery is needed for the rest
		icmp = "ipv6-icmp"
	}

	// RETURN, so the host's own firewall still decides. What a container
	// opened isn't let through for being established: closing cuts it
	in := [][]string{
		{"-m", "conntrack", "--ctdir", "REPLY", "-j", "RETURN"},
		{"-p", icmp, "-j", "RETURN"},
	}
	if !ipv6 {
		// Redirected from a private service's address, on the gateway: who
		// may is those chains' to say
		in = append(in, []string{"-m", "conntrack", "--ctstate", "DNAT", "--ctorigdst", network.Masked().String(), "-j", "RETURN"})
	}
	for _, r := range on.Resolvers {
		if r.Is6() != ipv6 {
			continue
		}
		for _, proto := range []string{"tcp", "udp"} {
			in = append(in, concat([]string{"-d", netip.PrefixFrom(r, r.BitLen()).String()}, concat(port(Port{Protocol: proto, Port: 53}), "-j", "RETURN")...))
		}
	}
	for _, p := range SortPorts(n.Public) {
		in = append(in, concat(port(p), "-j", "RETURN"))
	}
	for _, d := range n.Declared {
		in = append(in, concat([]string{"-i", d.Bridge}, concat(port(d.Port), "-j", "RETURN")...))
	}
	in = append(in, []string{"-j", "DROP"})

	meta := [][]string{}
	for _, proto := range []string{"tcp", "udp"} {
		meta = append(meta, concat(port(Port{Protocol: proto, Port: 53}), "-j", "RETURN"))
	}
	for _, a := range metadataAddresses {
		if a.Is6() == ipv6 {
			meta = append(meta, []string{"-d", netip.PrefixFrom(a, a.BitLen()).String(), "-j", "DROP"})
		}
	}
	return []Chain{
		{Name: ChainNodeInputRules, IPv6: ipv6, Rules: in},
		{Name: ChainNodeInput, From: "INPUT", IPv6: ipv6, Rules: from(ChainNodeInputRules)},
		{Name: ChainNodeMetadataRules, IPv6: ipv6, Rules: meta},
		{Name: ChainNodeMetadata, From: "DOCKER-USER", OrFrom: "FORWARD", IPv6: ipv6, Rules: from(ChainNodeMetadataRules)},
	}, nil
}
