package wgnet

import (
	"cmp"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// The chains of private services (design:
// docs/roadmap/private-network.md#how-rules-are-enforced). None of their
// rules accepts a connection for being established, so taking a consumer
// out of them cuts the ones it has open.
const (
	// Gateway, nat table: a service's address and port to the load
	// balancer's port for it
	ChainServiceNAT = "DOCKTRINE-WG-SVC-NAT"
	// Gateway: who may reach those ports. By protocol, so only packets to
	// the services' port range go through them; in ip6tables too, where
	// nobody may
	ChainServiceTCP = "DOCKTRINE-WG-SVC-TCP"
	ChainServiceUDP = "DOCKTRINE-WG-SVC-UDP"
	// Gateway: keeps its own containers off the replicas' node ports. They
	// leave with the gateway's address, and would pass for the load balancer
	ChainServiceBack = "DOCKTRINE-WG-SVC-BACK"
	// Gateway: node ports that nobody may be led to any more, not even over
	// a connection the load balancer has open: an old primary's
	ChainServiceFence = "DOCKTRINE-WG-SVC-FENCE"
	// Node: what its containers may open on the network
	ChainServiceForward = "DOCKTRINE-WG-SVC-FWD"
	// Node: what the node itself may, which is no service: the gateway
	// can't tell it from its containers
	ChainServiceHost = "DOCKTRINE-WG-SVC-HOST"
	// Node: its replicas' published ports are the gateway's alone, both
	// forwarded to the container and answered by docker-proxy
	ChainServicePublished = "DOCKTRINE-WG-SVC-PUB"
	ChainServiceProxy     = "DOCKTRINE-WG-SVC-PROXY"
	// Node: services with a replica on the node itself. In the nat table,
	// their address to the container, for the consumers there (made by the
	// agent, which finds the container: LocalNAT); in the filter table,
	// who may go on once sent there
	ChainServiceLocal = "DOCKTRINE-WG-SVC-LOCAL"
)

// GatewayService is one port of a private service, as the gateway serves
// it. With neither Members nor Bridges nobody may open it.
type GatewayService struct {
	// The service's address on the network, and its port there
	Address  string
	Protocol string
	Port     int
	// The load balancer's port for it, FirstServicePort to LastServicePort
	GatewayPort int
	// Addresses of the members that may open it: nodes that run a consumer,
	// and devices
	Members []string
	// Bridges of consumers on the gateway's own machine
	Bridges []string
	// Where its replicas are published, on nodes
	Backends []NodePort
}

// NodePort is a port published on a node's address.
type NodePort struct {
	Address string
	Port    int
}

// NodeServices is a node's side of private services. An empty one still
// closes the network to the node's containers, but for the gateway's own
// address: a service made later is closed before the node hears of it.
type NodeServices struct {
	// What its consumers may open
	Links []ServiceLink
	// Ports its replicas of private services are published on, at the
	// node's address; let in from the gateway, as NodeAccess.Routes are
	Published []Port
	// Services with a replica on the node, which its consumers there reach
	// straight, not through the gateway
	Local []LocalService
}

// LocalService is a port of a service with a replica on the node itself,
// and the bridges of the consumers there that may open it. The agent finds
// the replica's container by its node port in Docker's own rules, at every
// apply, so the address follows restarts; without one, the consumers go
// through the gateway as from any other node.
type LocalService struct {
	Address  string `json:"address"`
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
	// The replicas' ports on the node's address; the first one found is
	// used
	NodePorts []int    `json:"node_ports"`
	Bridges   []string `json:"bridges"`
}

// ServiceLink lets the containers on a bridge open a port of a service.
type ServiceLink struct {
	Bridge   string
	Address  string
	Protocol string
	Port     int
}

// serveServices adds the gateway's rules for services. It returns the
// matches of what they redirect, that ChainInput has to let through.
func (c *Config) serveServices(prefix netip.Prefix, services []GatewayService) ([][]string, error) {
	if len(services) == 0 {
		return nil, nil
	}
	services = slices.Clone(services)
	slices.SortFunc(services, func(a, b GatewayService) int { return a.GatewayPort - b.GatewayPort })

	nat, back, passed := [][]string{}, [][]string{}, [][]string{}
	in := map[string][][]string{}
	in6 := map[string][][]string{}
	for i, s := range services {
		if err := checkServicePort(prefix, s.Address, s.Protocol, s.Port); err != nil {
			return nil, err
		}
		if s.GatewayPort < FirstServicePort || s.GatewayPort > LastServicePort {
			return nil, fmt.Errorf("service %s: gateway port %d: must be %d to %d", s.Address, s.GatewayPort, FirstServicePort, LastServicePort)
		}
		if i > 0 && services[i-1].GatewayPort == s.GatewayPort {
			return nil, fmt.Errorf("service %s: gateway port %d is another service's", s.Address, s.GatewayPort)
		}
		port := []string{"-p", s.Protocol, "--dport", strconv.Itoa(s.GatewayPort)}
		// REDIRECT, not DNAT to the gateway's address: udp from its own
		// containers would get its replies from another address
		nat = append(nat, []string{"-d", s.Address + "/32", "-p", s.Protocol, "--dport", strconv.Itoa(s.Port),
			"-j", "REDIRECT", "--to-ports", strconv.Itoa(s.GatewayPort)})
		// Only as redirected from this address: the port itself is closed
		redirected := concat(port, "-m", "conntrack", "--ctstate", "DNAT", "--ctorigdst", s.Address)
		passed = append(passed, redirected)
		for _, m := range sortedUnique(s.Members) {
			if err := checkInNetwork(prefix, m); err != nil {
				return nil, fmt.Errorf("service %s: member: %w", s.Address, err)
			}
			in[s.Protocol] = append(in[s.Protocol], concat([]string{"-i", Interface, "-s", m + "/32"}, concat(redirected, "-j", "ACCEPT")...))
		}
		for _, b := range sortedUnique(s.Bridges) {
			if err := checkBridge(b); err != nil {
				return nil, fmt.Errorf("service %s: %w", s.Address, err)
			}
			in[s.Protocol] = append(in[s.Protocol], concat([]string{"-i", b}, concat(redirected, "-j", "ACCEPT")...))
		}
		// By port, not the range: a public route or the host itself may
		// use others in it
		in[s.Protocol] = append(in[s.Protocol], concat(port, "-j", "DROP"))
		in6[s.Protocol] = append(in6[s.Protocol], concat(port, "-j", "DROP"))
		for _, b := range s.Backends {
			if err := checkServicePort(prefix, b.Address, s.Protocol, b.Port); err != nil {
				return nil, fmt.Errorf("service %s: replica: %w", s.Address, err)
			}
			back = append(back, []string{"-d", b.Address + "/32", "-p", s.Protocol, "--dport", strconv.Itoa(b.Port), "-j", "DROP"})
		}
	}

	ports := strconv.Itoa(FirstServicePort) + ":" + strconv.Itoa(LastServicePort)
	for _, p := range []struct{ proto, chain string }{{"tcp", ChainServiceTCP}, {"udp", ChainServiceUDP}} {
		if len(in[p.proto]) == 0 {
			continue
		}
		jump := []string{"-p", p.proto, "--dport", ports}
		c.Firewall = append(c.Firewall,
			Chain{Name: p.chain, From: "INPUT", Jump: jump, Rules: in[p.proto]},
			Chain{Name: p.chain, From: "INPUT", Jump: jump, Rules: in6[p.proto], IPv6: true})
	}
	if len(back) > 0 {
		slices.SortFunc(back, slices.Compare[[]string])
		back = slices.CompactFunc(back, slices.Equal[[]string])
		c.Firewall = append(c.Firewall, Chain{Name: ChainServiceBack, From: "DOCKER-USER", OrFrom: "FORWARD",
			Jump: []string{"!", "-i", Interface, "-d", prefix.String()}, Rules: back})
	}
	// Last: nothing is redirected before the rules above are there
	c.Firewall = append(c.Firewall, Chain{Name: ChainServiceNAT, Table: "nat", From: "PREROUTING",
		Jump: []string{"-d", prefix.String()}, Rules: nat})
	return passed, nil
}

// useServices adds a node's rules for services.
func (c *Config) useServices(prefix netip.Prefix, self netip.Addr, s NodeServices) error {
	gateway := At(prefix, GatewayOffset).String() + "/32"
	forward := [][]string{}
	for _, l := range s.Links {
		if err := checkServicePort(prefix, l.Address, l.Protocol, l.Port); err != nil {
			return err
		}
		if err := checkBridge(l.Bridge); err != nil {
			return fmt.Errorf("service %s: %w", l.Address, err)
		}
		forward = append(forward, []string{"-i", l.Bridge, "-d", l.Address + "/32", "-p", l.Protocol,
			"--dport", strconv.Itoa(l.Port), "-j", "RETURN"})
	}
	slices.SortFunc(forward, slices.Compare[[]string])
	forward = slices.CompactFunc(forward, slices.Equal[[]string])
	// The gateway's own address stays open, for private routes
	rest := [][]string{{"-d", gateway, "-j", "RETURN"}, {"-j", "DROP"}}
	local, err := c.serveLocal(prefix, self, s.Local)
	if err != nil {
		return err
	}
	c.Firewall = append(c.Firewall,
		Chain{Name: ChainServiceForward, From: "DOCKER-USER", OrFrom: "FORWARD",
			Jump: []string{"!", "-i", Interface, "-d", prefix.String()}, Rules: append(forward, rest...)},
		// What the node answers (SSH from Docktrine) isn't its to open
		Chain{Name: ChainServiceHost, From: "OUTPUT",
			Jump: []string{"-o", Interface, "-d", prefix.String(), "-m", "conntrack", "--ctdir", "ORIGINAL"}, Rules: rest},
		local)

	if len(s.Published) == 0 {
		return nil
	}
	published := [][]string{}
	for _, p := range SortPorts(s.Published) {
		// The port that was dialed: Docker's DNAT has changed it by now
		match := []string{"-p", p.Protocol, "-m", "conntrack", "--ctorigdstport", strconv.Itoa(p.Port)}
		published = append(published,
			concat([]string{"-i", Interface, "-s", gateway}, concat(match, "-j", "RETURN")...),
			concat(match, "-j", "DROP"))
	}
	jump := []string{"-m", "conntrack", "--ctdir", "ORIGINAL", "--ctorigdst", self.String()}
	c.Firewall = append(c.Firewall,
		Chain{Name: ChainServicePublished, From: "DOCKER-USER", OrFrom: "FORWARD", Jump: jump, Rules: published},
		Chain{Name: ChainServiceProxy, From: "INPUT", Jump: jump, Rules: published})
	return nil
}

// CutOff closes ports on nodes to the gateway, whatever is connected. The load
// balancer keeps open connections when a route's backend changes: with a node
// that was only cut off they would go on once it's back.
func (c *Config) CutOff(ports []NodePort) error {
	p, err := netip.ParsePrefix(c.Interface.Address)
	if err != nil {
		return err
	}
	rules := [][]string{}
	for _, port := range ports {
		if a, err := netip.ParseAddr(port.Address); err == nil && a.IsLoopback() {
			continue // On the gateway's own machine, which isn't cut off
		}
		if err := checkServicePort(p.Masked(), port.Address, "tcp", port.Port); err != nil {
			return err
		}
		rules = append(rules, []string{"-d", port.Address + "/32", "-p", "tcp", "--dport", strconv.Itoa(port.Port),
			"-j", "REJECT", "--reject-with", "tcp-reset"})
	}
	if len(rules) == 0 {
		return nil
	}
	slices.SortFunc(rules, slices.Compare[[]string])
	c.Firewall = append(c.Firewall, Chain{Name: ChainServiceFence, From: "OUTPUT", Jump: []string{"-o", Interface}, Rules: rules})
	return nil
}

// serveLocal checks and sorts the node's local services into c.Local, and
// returns the filter chain for what LocalNAT sends to their containers:
// only the bridges of allowed consumers go on. It's there with no local
// service as well, as a link that is no longer allowed has its open
// connections cut by its last DROP, not let through by Docker for being
// established.
func (c *Config) serveLocal(prefix netip.Prefix, self netip.Addr, local []LocalService) (Chain, error) {
	c.Local = nil
	rules := [][]string{
		// Docker's own DNAT, of the ports published on the node's address,
		// is the other chains' to judge
		{"-m", "conntrack", "--ctorigdst", self.String(), "-j", "RETURN"},
	}
	for _, l := range local {
		if err := checkServicePort(prefix, l.Address, l.Protocol, l.Port); err != nil {
			return Chain{}, err
		}
		l.Bridges, l.NodePorts = sortedUnique(l.Bridges), slices.Compact(slices.Sorted(slices.Values(l.NodePorts)))
		if len(l.Bridges) == 0 || len(l.NodePorts) == 0 {
			continue
		}
		if err := CheckPorts([]Port{{Protocol: l.Protocol, Port: l.NodePorts[0]}, {Protocol: l.Protocol, Port: l.NodePorts[len(l.NodePorts)-1]}}); err != nil {
			return Chain{}, fmt.Errorf("service %s: node port: %w", l.Address, err)
		}
		for _, b := range l.Bridges {
			if err := checkBridge(b); err != nil {
				return Chain{}, fmt.Errorf("service %s: %w", l.Address, err)
			}
			// RETURN, as Docker lets in the ports it publishes
			rules = append(rules, []string{"-i", b, "-p", l.Protocol, "-m", "conntrack", "--ctorigdst", l.Address,
				"--ctorigdstport", strconv.Itoa(l.Port), "-j", "RETURN"})
		}
		c.Local = append(c.Local, l)
	}
	slices.SortFunc(c.Local, func(a, b LocalService) int {
		return cmp.Or(strings.Compare(a.Address, b.Address), strings.Compare(a.Protocol, b.Protocol), a.Port-b.Port)
	})
	for i := 1; i < len(c.Local); i++ {
		if a, b := c.Local[i-1], c.Local[i]; a.Address == b.Address && a.Protocol == b.Protocol && a.Port == b.Port {
			return Chain{}, fmt.Errorf("service %s: %d/%s is listed twice", a.Address, a.Port, a.Protocol)
		}
	}
	head, body := rules[:1], rules[1:]
	slices.SortFunc(body, slices.Compare[[]string])
	body = slices.CompactFunc(body, slices.Equal[[]string])
	return Chain{Name: ChainServiceLocal, From: "DOCKER-USER", OrFrom: "FORWARD",
		Jump:  []string{"!", "-i", Interface, "-m", "conntrack", "--ctdir", "ORIGINAL", "--ctstate", "DNAT", "--ctorigdst", prefix.String()},
		Rules: append(append(head, body...), []string{"-j", "DROP"})}, nil
}

// LocalNAT is the nat chain that sends the consumers on a node straight to
// the container of each of c.Local, which target finds by its node port
// (an address and port, or false when there is none). nil when no
// container is found: its consumers go through the gateway.
func LocalNAT(c *Config, target func(protocol string, nodePort int) (netip.AddrPort, bool)) (*Chain, error) {
	if len(c.Local) == 0 {
		return nil, nil
	}
	prefix, err := netip.ParsePrefix(c.Interface.Address)
	if err != nil {
		return nil, err
	}
	prefix = prefix.Masked()
	var rules [][]string
	for _, l := range c.Local {
		if err := checkServicePort(prefix, l.Address, l.Protocol, l.Port); err != nil {
			return nil, err
		}
		for _, p := range l.NodePorts {
			to, ok := target(l.Protocol, p)
			if !ok {
				continue
			}
			for _, b := range l.Bridges {
				if err := checkBridge(b); err != nil {
					return nil, fmt.Errorf("service %s: %w", l.Address, err)
				}
				rules = append(rules, []string{"-i", b, "-d", l.Address + "/32", "-p", l.Protocol, "--dport", strconv.Itoa(l.Port),
					"-j", "DNAT", "--to-destination", to.String()})
			}
			break
		}
	}
	if len(rules) == 0 {
		return nil, nil
	}
	return &Chain{Name: ChainServiceLocal, Table: "nat", From: "PREROUTING", Jump: []string{"-d", prefix.String()}, Rules: rules}, nil
}

func checkServicePort(prefix netip.Prefix, address, protocol string, port int) error {
	if err := checkInNetwork(prefix, address); err != nil {
		return err
	}
	return CheckPorts([]Port{{Protocol: protocol, Port: port}})
}

func checkInNetwork(prefix netip.Prefix, address string) error {
	if a, err := netip.ParseAddr(address); err != nil || !prefix.Contains(a) {
		return fmt.Errorf("address %q isn't in %s", address, prefix)
	}
	return nil
}

// checkBridge refuses what iptables would read as something else: a name
// ending in + matches every interface that starts with it.
func checkBridge(name string) error {
	ok := name != "" && len(name) <= 15 && name[0] != '-' && name != Interface
	for _, r := range name {
		ok = ok && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_.", r))
	}
	if !ok {
		return fmt.Errorf("bridge %q isn't an interface name", name)
	}
	return nil
}

func sortedUnique(s []string) []string {
	s = slices.Clone(s)
	slices.Sort(s)
	return slices.Compact(s)
}

// concat is append that never shares a's memory.
func concat(a []string, b ...string) []string { return append(slices.Clone(a), b...) }
