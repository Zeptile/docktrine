// Package nodeports builds the report on who connects to a node's own ports:
// which app opened which port, and the docktrine.yaml lines that would
// declare it before the ports are closed to containers. Design:
// docs/plans/container-security.md, "Reaching the node itself".
package nodeports

import (
	"cmp"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// Container is any running container on the node, an app's or not.
type Container struct {
	Name string
	// The app's environment; nil for a container that isn't an app's
	Environment *links.Ref
	// Docktrine's own: the ingress, a database, Docktrine itself
	Own bool
	// On the host's network: closing the ports doesn't cover it
	HostNetwork bool
	Networks    []string
	Addresses   []string
	// The node's ports it publishes
	Published []wgnet.Port
}

// Connection is a port of the node's that an app, or another container,
// opened.
type Connection struct {
	// Nil for a container that isn't an app's
	Environment *links.Ref `json:"environment,omitempty"`
	// The containers that did, by name. Empty when none has the address,
	// as when it was gone by the end
	Containers []string `json:"containers"`
	// Docktrine's own container
	Own      bool   `json:"own"`
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
	// The node's addresses they dialed
	Addresses []string `json:"addresses"`
	// The container that publishes the port, on a network the client is on
	// too: Docker passes that through the node, and by the container's name
	// it doesn't need to
	PublishedBy string `json:"published_by,omitempty"`
	// The client's address, when it's no container's
	Client string `json:"client,omitempty"`
	// Dropped, not answered: by the closed ports, or by the node's own
	// firewall when it stays open
	Refused bool `json:"refused"`
	// Why it stays open with the ports closed: Declared, Resolver,
	// LoadBalancer or OwnNetwork. Empty: it's cut off
	Open string `json:"open,omitempty"`
	// It's to a cloud's metadata address, which closing the ports cuts off
	// too, and which can't be declared
	Metadata bool `json:"metadata,omitempty"`
}

// Why a connection stays open.
const (
	Declared     = "declared"
	Resolver     = "resolver"
	LoadBalancer = "load_balancer"
	OwnNetwork   = "own_network"
)

// Lines are the docktrine.yaml lines one environment needs.
type Lines struct {
	Environment links.Ref `json:"environment"`
	YAML        string    `json:"yaml"`
}

// Report is who connects to a node's own ports.
type Report struct {
	Node string `json:"node"`
	// Whether the node's ports are closed, but for what stays open; then the
	// connections have the refused ones too
	Closed bool `json:"closed"`
	// Docktrine's own networks on the node, which closing leaves out
	LeftOut []LeftOut `json:"left_out"`
	// How long connections were sampled; 0 when they couldn't be
	Seconds     int          `json:"seconds"`
	Connections []Connection `json:"connections"`
	// What each environment's docktrine.yaml would need: host_ports:
	Manifest []Lines `json:"manifest"`
	// Containers on the host's network, Docktrine's own left out: they
	// reach every port, whatever is closed
	HostNetwork []string `json:"host_network"`
	Warnings    []string `json:"warnings"`
}

// LeftOut is a network that closing the ports leaves out, as Docktrine is on
// it, with the other containers there.
type LeftOut struct {
	Network    string   `json:"network"`
	Containers []string `json:"containers"`
}

// Input is what a report is made of.
type Input struct {
	Node    string
	Seconds int
	Flows   []wgnet.NodeFlow
	// The containers before the sample and after it: one that was replaced
	// meanwhile is in one of them only
	Before, After []Container
	// The WireGuard network, and the addresses on it that are a machine's.
	// The others are private services', which stay open
	Network  netip.Prefix
	Machines []string

	Closed bool
	// Dropped connections, for when the ports are closed
	Refused []wgnet.NodeFlow
	// Every connection the bridges saw, for those to a cloud's metadata
	Bridged []wgnet.Flow
	// What stays open: each environment's host_ports, the node's addresses
	// that are its resolver, the load balancer's ports, Docktrine's networks
	Declared  map[links.Ref][]wgnet.Port
	Resolvers []string
	Public    []wgnet.Port
	LeftOut   []LeftOut
}

// Build makes the report.
func Build(in Input) *Report {
	r := &Report{Node: in.Node, Seconds: in.Seconds,
		Closed: in.Closed, LeftOut: in.LeftOut,
		Connections: []Connection{}, Manifest: []Lines{}, HostNetwork: []string{}, Warnings: []string{}}
	if r.LeftOut == nil {
		r.LeftOut = []LeftOut{}
	}

	byAddr := map[string]*Container{}
	reused := map[string]bool{}
	all := []*Container{}
	for _, list := range [][]Container{in.Before, in.After} {
		for i := range list {
			c := &list[i]
			all = append(all, c)
			if c.HostNetwork && !c.Own && !slices.Contains(r.HostNetwork, c.Name) {
				r.HostNetwork = append(r.HostNetwork, c.Name)
			}
			for _, a := range c.Addresses {
				if was := byAddr[a]; was != nil && !sameOwner(was, c) {
					reused[a] = true
				}
				byAddr[a] = c
			}
		}
	}
	slices.Sort(r.HostNetwork)

	found := map[string]*Connection{}
	connect := func(f wgnet.NodeFlow, refused, metadata bool) {
		if private(in, f.Address) {
			return
		}
		c := Connection{Refused: refused, Metadata: metadata, Containers: []string{}, Protocol: f.Protocol, Port: f.Port, Addresses: []string{}}
		client := byAddr[f.Client]
		if reused[f.Client] {
			client = nil
		}
		who := ""
		switch {
		case client == nil:
			c.Client, who = f.Client, "?"+f.Client
		case client.Environment != nil:
			c.Environment, who = client.Environment, "/"+client.Environment.String()
		default:
			c.Own, who = client.Own, client.Name
		}
		if client != nil && !metadata {
			c.PublishedBy = publisher(all, client, f)
		}
		if !metadata {
			c.Open = open(in, client, f)
		}
		key := strings.Join([]string{who, f.Protocol, strconv.Itoa(f.Port), c.PublishedBy, c.Open, fmt.Sprint(refused, metadata)}, " ")
		if found[key] == nil {
			found[key] = &c
		}
		if client != nil {
			add(&found[key].Containers, client.Name)
		}
		add(&found[key].Addresses, f.Address)
	}
	for _, f := range in.Flows {
		connect(f, false, false)
	}
	if in.Closed {
		for _, f := range in.Refused {
			connect(f, true, false)
		}
	}
	for _, f := range in.Bridged {
		if wgnet.IsMetadata(f.Server, f.Port) {
			connect(wgnet.NodeFlow{Protocol: f.Protocol, Client: f.Client, Address: f.Server, Port: f.Port}, false, true)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(found)) {
		r.Connections = append(r.Connections, *found[key])
	}
	slices.SortStableFunc(r.Connections, compare)
	r.Manifest = manifest(r.Connections, in.Declared)
	return r
}

func add(list *[]string, s string) {
	if !slices.Contains(*list, s) {
		*list = append(*list, s)
		slices.Sort(*list)
	}
}

func sameOwner(a, b *Container) bool {
	if a.Environment != nil && b.Environment != nil {
		return *a.Environment == *b.Environment
	}
	return a.Environment == nil && b.Environment == nil && a.Name == b.Name
}

// private is a private service's address: it isn't the node's own, so what
// INPUT saw was redirected there by the agent's rules, which stay.
func private(in Input, address string) bool {
	a, err := netip.ParseAddr(address)
	return err == nil && in.Network.IsValid() && in.Network.Contains(a) && !slices.Contains(in.Machines, address)
}

// open is why a connection stays open with the ports closed; "" when it's
// cut off.
func open(in Input, client *Container, f wgnet.NodeFlow) string {
	has := func(ports []wgnet.Port) bool {
		return slices.Contains(ports, wgnet.Port{Protocol: f.Protocol, Port: f.Port})
	}
	switch {
	case client != nil && slices.ContainsFunc(in.LeftOut, func(l LeftOut) bool { return slices.Contains(client.Networks, l.Network) }):
		return OwnNetwork
	case has(in.Public):
		return LoadBalancer
	case f.Port == 53 && slices.Contains(in.Resolvers, f.Address):
		return Resolver
	case client != nil && client.Environment != nil && has(in.Declared[*client.Environment]):
		return Declared
	}
	return ""
}

func publisher(all []*Container, client *Container, f wgnet.NodeFlow) string {
	for _, c := range all {
		if !slices.ContainsFunc(c.Networks, func(n string) bool { return slices.Contains(client.Networks, n) }) {
			continue
		}
		if slices.ContainsFunc(c.Published, func(p wgnet.Port) bool { return p.Protocol == f.Protocol && p.Port == f.Port }) {
			return c.Name
		}
	}
	return ""
}

// compare puts apps first, then other containers, then Docktrine's own.
func compare(a, b Connection) int {
	rank := func(c Connection) int {
		switch {
		case c.Environment != nil:
			return 0
		case c.Own:
			return 2
		}
		return 1
	}
	name := func(c Connection) string {
		if c.Environment != nil {
			return c.Environment.String()
		}
		return strings.Join(c.Containers, ",") + c.Client
	}
	return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(name(a), name(b)),
		cmp.Compare(a.Port, b.Port), cmp.Compare(a.Protocol, b.Protocol))
}

// manifest suggests host_ports: for each app's environment that needs more
// than it declares: the whole line, with what it has.
func manifest(conns []Connection, declared map[links.Ref][]wgnet.Port) []Lines {
	ports := map[links.Ref][]string{}
	order := []links.Ref{}
	for _, c := range conns {
		if c.Environment == nil || c.Open != "" || c.Metadata {
			continue
		}
		ref := *c.Environment
		if ports[ref] == nil {
			order = append(order, ref)
			for _, p := range declared[ref] {
				ports[ref] = append(ports[ref], fmt.Sprintf("%d/%s", p.Port, p.Protocol))
			}
		}
		if p := fmt.Sprintf("%d/%s", c.Port, c.Protocol); !slices.Contains(ports[ref], p) {
			ports[ref] = append(ports[ref], p)
		}
	}
	out := []Lines{}
	for _, ref := range order {
		out = append(out, Lines{Environment: ref, YAML: "host_ports: [" + strings.Join(ports[ref], ", ") + "]\n"})
	}
	return out
}
