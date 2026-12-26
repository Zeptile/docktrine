package wgnet

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sort"
	"strconv"
)

// Interface is the name of the WireGuard interface on every member.
const Interface = "wg0"

// The agent's own iptables chains, in the filter table (private services'
// are in services.go). It flushes and
// refills them on every apply, and removes them when the member leaves.
const (
	// Gateway: forwards wg0 to wg0 only from Docktrine
	ChainForward = "DOCKTRINE-WG-FORWARD"
	// What reaches the host from wg0
	ChainInput = "DOCKTRINE-WG-INPUT"
	// What reaches published ports from wg0 (they skip INPUT), and on the
	// gateway anything else it would forward for a node
	ChainDocker = "DOCKTRINE-WG-DOCKER"
	// Gateway: the load balancer's tcp and udp route ports, jumped to
	// first from INPUT, in iptables and ip6tables
	ChainLBInput = "DOCKTRINE-LB-INPUT"
	// On a node with isolation on: its containers may not open apps' old
	// private routes on the gateway (FORWARD, through DOCKER-USER)
	ChainIsolate = "DOCKTRINE-WG-ISOLATE"
	// Gateway, raw table: what devices may send through the tunnel, before
	// any other chain can accept it (the load balancer's ports, Docker's).
	// Only with devices
	ChainDevices = "DOCKTRINE-WG-DEVICES"
)

// Config is what a member's agent applies (`docktrine-wg apply`, as JSON
// on stdin). It never holds a private key: each member keeps its own, and
// Docktrine adds its own in memory. The same database state always renders
// the same Config, byte for byte.
type Config struct {
	// No Name: no interface (the gateway with the network off, running the
	// agent only for Ports)
	Interface InterfaceConfig `json:"interface"`
	Peers     []Peer          `json:"peers"`
	// Chains the agent owns; empty for Docktrine, which has no interface
	Firewall []Chain `json:"firewall"`
	// Kernel settings the member needs, by sysctl name
	Sysctls map[string]string `json:"sysctls,omitempty"`
	// The gateway only: ports its load balancer listens on for tcp and udp
	// routes, opened in the host's firewall (ChainLBInput, or firewalld's
	// runtime config)
	Ports []Port `json:"ports,omitempty"`
	// A node only: services with a replica on it, which the agent sends
	// its consumers there to straight (LocalNAT)
	Local []LocalService `json:"local,omitempty"`
	// The gateway only, with devices: the network's DNS (ServeDNS)
	DNS *DNS `json:"dns,omitempty"`
	// Closes the machine's own ports to its containers (nodeports.go)
	NodePorts *NodePorts `json:"node_ports,omitempty"`
}

// HasInterface reports whether the config makes a WireGuard interface.
func (c *Config) HasInterface() bool { return c.Interface.Name != "" }

type InterfaceConfig struct {
	Name string `json:"name"`
	// The member's address with the network's prefix, e.g. 10.88.0.16/16
	Address string `json:"address"`
	// The gateway only; other members dial out from any port
	ListenPort int `json:"listen_port,omitempty"`
	MTU        int `json:"mtu"`
}

type Peer struct {
	PublicKey  string   `json:"public_key"`
	AllowedIPs []string `json:"allowed_ips"`
	// host:port to dial; only members dial the gateway, which learns their
	// endpoints from their packets. A name is resolved by the agent, and
	// again when the handshake goes stale.
	Endpoint            string `json:"endpoint,omitempty"`
	PersistentKeepalive int    `json:"persistent_keepalive,omitempty"`
}

// Chain is one of the agent's chains: the agent makes Name in Table, puts a
// jump to it first in From (matched by Jump, e.g. ["-i", "wg0"]), and fills
// it with Rules, each the arguments of one `iptables -A <Name>`.
type Chain struct {
	Name string `json:"name"`
	// "": the filter table
	Table string `json:"table,omitempty"`
	From  string `json:"from"`
	// Jumped to from here while From doesn't exist: DOCKER-USER, before
	// Docker starts or with its nftables backend
	OrFrom string `json:"or_from,omitempty"`
	// In ip6tables instead; skipped on a host without IPv6
	IPv6  bool       `json:"ipv6,omitempty"`
	Jump  []string   `json:"jump"`
	Rules [][]string `json:"rules"`
}

// gatewayPorts are the load balancer's http ports: HTTP, HTTPS and HTTP/3.
var gatewayPorts = []Port{{Protocol: "tcp", Port: 80}, {Protocol: "tcp", Port: 443}, {Protocol: "udp", Port: 443}}

// GatewayPorts are the load balancer's http ports.
func GatewayPorts() []Port { return slices.Clone(gatewayPorts) }

// ServeToNodes gives the gateway's config its firewall towards the nodes:
// what they can open on the gateway over the tunnel is the load balancer's
// ports, its tcp and udp routes' (extra) and Docktrine's, plus ping and the
// replies to what the gateway itself opened. Docktrine's member isn't
// limited. Allowed packets RETURN, so the host's own firewall still
// decides: nothing opens that was closed. services are the private
// services, open to the members and bridges they name.
func (c *Config) ServeToNodes(extra []Port, services []GatewayService) error {
	p, err := netip.ParsePrefix(c.Interface.Address)
	if err != nil {
		return err
	}
	gateway := p.Addr().String()
	docktrine := At(p.Masked(), DocktrineOffset).String() + "/32"
	input := [][]string{
		{"-s", docktrine, "-j", "RETURN"},
		{"-m", "conntrack", "--ctstate", "ESTABLISHED,RELATED", "-j", "RETURN"},
		{"-p", "icmp", "-m", "icmp", "--icmp-type", "8", "-j", "RETURN"},
	}
	docker := [][]string{
		{"-s", docktrine, "-j", "RETURN"},
		{"-m", "conntrack", "--ctstate", "ESTABLISHED,RELATED", "-j", "RETURN"},
	}
	for _, port := range SortPorts(append(slices.Clone(gatewayPorts), extra...)) {
		n := strconv.Itoa(port.Port)
		input = append(input, []string{"-p", port.Protocol, "-m", port.Protocol, "--dport", n, "-j", "RETURN"})
		// Published ports are DNATed before the filter sees them: match
		// the address and port the node dialed
		docker = append(docker, []string{"-p", port.Protocol, "-m", "conntrack",
			"--ctorigdst", gateway, "--ctorigdstport", n, "-j", "RETURN"})
	}
	at := len(c.Firewall)
	redirected, err := c.serveServices(p.Masked(), services)
	if err != nil {
		return err
	}
	c.letDevicesIn(services)
	for _, match := range redirected {
		// Who may is the services' chains', whichever comes first
		input = append(input, concat(match, "-j", "RETURN"))
	}
	input = append(input, []string{"-j", "DROP"})
	docker = append(docker, []string{"-j", "DROP"})
	c.Firewall = slices.Insert(c.Firewall, at,
		Chain{Name: ChainInput, From: "INPUT", Jump: []string{"-i", Interface}, Rules: input},
		// wg0 to wg0 is ChainForward's
		Chain{Name: ChainDocker, From: "DOCKER-USER", Jump: []string{"-i", Interface, "!", "-o", Interface}, Rules: docker})
	return nil
}

// NodeAccess is what a node's firewall lets in over the tunnel: SSH (and
// Docker through it) from Docktrine, and the ingress from the gateway.
type NodeAccess struct {
	// 0: 22
	SSHPort int
	// The port the node's ingress listens on; 0: none, nothing is let in
	IngressPort int
	// Ports published on the node's address for the load balancer's tcp
	// and udp routes, let in from the gateway
	Routes []Port
	// Private services; nil: none, and no rules for them
	Services *NodeServices
	// With isolation on, apps' old private routes (options: { private:
	// true }), which the node's containers may no longer open; custom
	// routes stay open
	Closed []Port
}

// Render renders the config of member self. members is every member of the
// network (self included); access is for a node only.
func Render(n Network, members []Member, self Member, access NodeAccess) (*Config, error) {
	prefix, err := ParseCIDR(n.CIDR)
	if err != nil {
		return nil, err
	}
	addr, err := memberAddress(prefix, self)
	if err != nil {
		return nil, err
	}
	mtu := n.MTU
	if self.MTU != 0 {
		mtu = self.MTU
	}
	c := &Config{
		Interface: InterfaceConfig{
			Name:    Interface,
			Address: netip.PrefixFrom(addr, prefix.Bits()).String(),
			MTU:     mtu,
		},
		Peers:    []Peer{},
		Firewall: []Chain{},
	}
	docktrine := At(prefix, DocktrineOffset).String() + "/32"
	gateway := At(prefix, GatewayOffset).String() + "/32"

	switch self.Kind {
	case KindGateway:
		c.Interface.ListenPort = n.ListenPort
		peers := []Member{}
		for _, m := range members {
			if m.Kind == KindGateway || m.Status == StatusLeaving || m.Status == StatusExpired {
				continue
			}
			if _, err := memberAddress(prefix, m); err != nil {
				return nil, err
			}
			peers = append(peers, m)
		}
		sort.Slice(peers, func(i, j int) bool {
			return netip.MustParseAddr(peers[i].Address).Less(netip.MustParseAddr(peers[j].Address))
		})
		for _, m := range peers {
			if err := CheckKey(m.GatewayKey()); err != nil {
				return nil, fmt.Errorf("member %s: %w", m.Address, err)
			}
			c.Peers = append(c.Peers, Peer{PublicKey: m.GatewayKey(), AllowedIPs: []string{m.Address + "/32"}})
		}
		c.Firewall = append(c.Firewall, Chain{
			Name: ChainForward, From: "FORWARD", Jump: []string{"-i", Interface, "-o", Interface},
			Rules: [][]string{
				{"-s", docktrine, "-j", "ACCEPT"},
				{"-m", "conntrack", "--ctstate", "ESTABLISHED,RELATED", "-j", "ACCEPT"},
				{"-j", "DROP"},
			},
		})
		c.Sysctls = map[string]string{"net.ipv4.ip_forward": "1"}
		// Devices reach nothing yet: not the gateway, nodes, Docktrine or
		// each other. WireGuard ties each source address to its key
		devices := [][]string{}
		for _, m := range peers {
			if m.Kind == KindDevice {
				devices = append(devices, []string{"-s", m.Address + "/32", "-j", "DROP"})
			}
		}
		if len(devices) > 0 {
			c.Firewall = append(c.Firewall, Chain{Name: ChainDevices, Table: "raw", From: "PREROUTING",
				Jump: []string{"-i", Interface}, Rules: devices})
		}

	case KindNode, KindDocktrine:
		var hub *Member
		for i := range members {
			if members[i].Kind == KindGateway {
				hub = &members[i]
			}
		}
		if hub == nil {
			return nil, fmt.Errorf("the gateway hasn't joined the network yet")
		}
		if err := CheckKey(hub.PublicKey); err != nil {
			return nil, fmt.Errorf("gateway: %w", err)
		}
		c.Peers = append(c.Peers, Peer{
			PublicKey:           hub.PublicKey,
			AllowedIPs:          []string{prefix.String()},
			Endpoint:            net.JoinHostPort(n.Endpoint, strconv.Itoa(n.ListenPort)),
			PersistentKeepalive: n.Keepalive,
		})
		if self.Kind == KindNode {
			ssh := access.SSHPort
			if ssh == 0 {
				ssh = 22
			}
			input := [][]string{
				{"-s", docktrine, "-p", "tcp", "--dport", strconv.Itoa(ssh), "-j", "ACCEPT"},
			}
			docker := [][]string{
				{"-m", "conntrack", "--ctstate", "ESTABLISHED,RELATED", "-j", "RETURN"},
			}
			if access.IngressPort != 0 {
				port := strconv.Itoa(access.IngressPort)
				input = append(input, []string{"-s", gateway, "-p", "tcp", "--dport", port, "-j", "ACCEPT"})
				// Published ports are DNATed before the filter sees them, so
				// match the port the gateway dialed
				docker = append(docker, []string{"-s", gateway, "-p", "tcp", "-m", "conntrack",
					"--ctorigdstport", port, "-j", "RETURN"})
			}
			routes := access.Routes
			if access.Services != nil {
				routes = append(slices.Clone(routes), access.Services.Published...)
			}
			for _, p := range SortPorts(routes) {
				port := strconv.Itoa(p.Port)
				input = append(input, []string{"-s", gateway, "-p", p.Protocol, "--dport", port, "-j", "ACCEPT"})
				docker = append(docker, []string{"-s", gateway, "-p", p.Protocol, "-m", "conntrack",
					"--ctorigdstport", port, "-j", "RETURN"})
			}
			input = append(input,
				[]string{"-m", "conntrack", "--ctstate", "ESTABLISHED,RELATED", "-j", "ACCEPT"},
				[]string{"-j", "DROP"})
			docker = append(docker, []string{"-j", "DROP"})
			c.Firewall = append(c.Firewall,
				Chain{Name: ChainInput, From: "INPUT", Jump: []string{"-i", Interface}, Rules: input},
				Chain{Name: ChainDocker, From: "DOCKER-USER", Jump: []string{"-i", Interface}, Rules: docker})
			if access.Services != nil {
				if err := c.useServices(prefix, addr, *access.Services); err != nil {
					return nil, err
				}
			}
			if len(access.Closed) > 0 {
				closed := [][]string{}
				for _, p := range SortPorts(access.Closed) {
					closed = append(closed, []string{"-d", gateway, "-p", p.Protocol, "--dport", strconv.Itoa(p.Port), "-j", "DROP"})
				}
				c.Firewall = append(c.Firewall, Chain{Name: ChainIsolate, From: "DOCKER-USER", Jump: []string{"-o", Interface}, Rules: closed})
			}
		}

	default:
		return nil, fmt.Errorf("unknown member kind %q", self.Kind)
	}
	return c, nil
}

// memberAddress checks that m's address is where its kind belongs: the
// gateway and Docktrine on theirs, nodes and devices in the rest.
func memberAddress(p netip.Prefix, m Member) (netip.Addr, error) {
	a, err := netip.ParseAddr(m.Address)
	if err != nil || !p.Contains(a) {
		return netip.Addr{}, fmt.Errorf("%s member: address %q isn't in %s", m.Kind, m.Address, p)
	}
	switch m.Kind {
	case KindGateway, KindDocktrine:
		want, _ := ReservedAddress(p, m.Kind)
		if a != want {
			return netip.Addr{}, fmt.Errorf("%s member: address %s, want %s", m.Kind, a, want)
		}
	case KindNode, KindDevice:
		if a.Less(At(p, FirstNodeOffset)) || a == At(p, size(p)-1) {
			return netip.Addr{}, fmt.Errorf("%s member: address %s is reserved", m.Kind, a)
		}
	default:
		return netip.Addr{}, fmt.Errorf("unknown member kind %q", m.Kind)
	}
	return a, nil
}

// JSON is the config as the agent reads it.
func (c *Config) JSON() ([]byte, error) {
	return json.MarshalIndent(c, "", "  ")
}

// Hash identifies a config by its content; it goes in the member's
// config_hash once applied.
func (c *Config) Hash() (string, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
