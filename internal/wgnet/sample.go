package wgnet

import (
	"cmp"
	"slices"
)

// Packet is a packet the agent's sample saw entering one of the node's
// bridges (docktrine-wg sample), either way of a connection.
type Packet struct {
	Protocol string
	Src, Dst string
	SrcPort  int
	DstPort  int
}

// Flow is a connection a sample saw: Client opened Server's Port. Isolation's
// report (docs/roadmap/private-network.md, "Turning isolation on") reads the
// containers and routes behind the addresses.
type Flow struct {
	Protocol string `json:"protocol"`
	Client   string `json:"client"`
	Server   string `json:"server"`
	Port     int    `json:"port"`
}

// ephemeral is where Linux picks a client's port by default
// (net.ipv4.ip_local_port_range).
const ephemeral = 32768

// Flows folds both directions of each connection into one flow. A sample
// may start mid-connection, past its SYN, so the server is the side whose
// port isn't a client's: below 32768 when the other is above, else the
// lower of the two. A tcp connection counts only if both ways were seen
// (the sample leaves resets out, so a refused one is one way); udp may be
// one way only.
func Flows(packets []Packet) []Flow {
	type conn struct {
		flow       Flow
		clientPort int
	}
	ways := map[conn]int{}
	order := []conn{}
	for _, p := range packets {
		f := Flow{Protocol: p.Protocol, Client: p.Src, Server: p.Dst, Port: p.DstPort}
		clientPort, way := p.SrcPort, 1
		srcServer := p.SrcPort < p.DstPort
		if (p.SrcPort < ephemeral) != (p.DstPort < ephemeral) {
			srcServer = p.SrcPort < ephemeral
		}
		if srcServer {
			f = Flow{Protocol: p.Protocol, Client: p.Dst, Server: p.Src, Port: p.SrcPort}
			clientPort, way = p.DstPort, 2
		}
		if f.Port == 0 || f.Client == f.Server {
			continue
		}
		c := conn{f, clientPort}
		if ways[c] == 0 {
			order = append(order, c)
		}
		ways[c] |= way
	}
	seen := map[Flow]bool{}
	out := []Flow{}
	for _, c := range order {
		if (c.flow.Protocol == "tcp" && ways[c] != 3) || seen[c.flow] {
			continue
		}
		seen[c.flow] = true
		out = append(out, c.flow)
	}
	slices.SortFunc(out, func(a, b Flow) int {
		return cmp.Or(cmp.Compare(a.Client, b.Client), cmp.Compare(a.Server, b.Server),
			cmp.Compare(a.Port, b.Port), cmp.Compare(a.Protocol, b.Protocol))
	})
	return out
}
