// Package isolation builds a node's isolation report: who talks to whom
// outside declared links, the docktrine.yaml lines that would declare it,
// and the environments to redeploy before isolation goes on. Design:
// docs/roadmap/private-network.md, "Turning isolation on".
package isolation

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// Container is an app's container on the node, with its addresses on any
// network.
type Container struct {
	Name string
	links.Ref
	// The compose service it runs; empty for an image app
	Service   string
	Addresses []string
	// On the environment's own network: it can be isolated. Without it,
	// the environment was deployed before networks per environment
	OwnNetwork bool
	// Shares another container's namespace or the host's: never isolated
	// on its own
	SharedNamespace bool
	// On the shared network now
	Shared bool
}

// Route is an app's old private route on the gateway: options: { private:
// true }, which isolation closes to the node's containers.
type Route struct {
	Name     string
	Protocol string
	Port     int
	// The environment it routes to
	links.Ref
}

// Talk is one app talking to another outside a declared link.
type Talk struct {
	Consumer links.Ref `json:"consumer"`
	Provider links.Ref `json:"provider"`
	// The provider's compose service, for a stack
	Service  string `json:"service,omitempty"`
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
	// network: straight over the node's shared network; route: through an
	// old private route, named in Route
	Via   string `json:"via"`
	Route string `json:"route,omitempty"`
	// The link between them, if consumer uses provider already: allowed,
	// pending or revoked. Allowed still means the consumer must connect by
	// the service's name for it to keep working.
	Link string `json:"link,omitempty"`
}

// Lines are the docktrine.yaml lines one environment needs.
type Lines struct {
	Environment links.Ref `json:"environment"`
	YAML        string    `json:"yaml"`
}

// Report is a node's isolation report.
type Report struct {
	Node     string `json:"node"`
	Isolated bool   `json:"isolated"`
	// How long connections were sampled; 0 when they couldn't be
	Seconds int    `json:"seconds"`
	Talks   []Talk `json:"talks"`
	// What each environment's docktrine.yaml would need, providers'
	// private: and consumers' uses:
	Manifest []Lines `json:"manifest"`
	// Environments with no network of their own: deploy them again before
	// turning isolation on, or they stay on the shared network
	Redeploy []links.Ref `json:"redeploy"`
	// Containers still on the shared network although isolation is on
	// (an environment deployed before networks per environment)
	Shared   []string `json:"shared"`
	Warnings []string `json:"warnings"`
}

// Input is what a report is made of.
type Input struct {
	Node       string
	Isolated   bool
	Seconds    int
	Flows      []wgnet.Flow
	Containers []Container
	// The gateway's address on the network, where old private routes are
	Gateway string
	Routes  []Route
	// Every link, to tell which talks are declared already
	Links []links.Link
}

// Build makes the report.
func Build(in Input) *Report {
	r := &Report{Node: in.Node, Isolated: in.Isolated, Seconds: in.Seconds,
		Talks: []Talk{}, Manifest: []Lines{}, Redeploy: []links.Ref{}, Shared: []string{}, Warnings: []string{}}

	byAddr := map[string]*Container{}
	redeploy := map[links.Ref]bool{}
	for i := range in.Containers {
		c := &in.Containers[i]
		for _, a := range c.Addresses {
			byAddr[a] = c
		}
		if c.SharedNamespace {
			continue
		}
		if !c.OwnNetwork {
			redeploy[c.Ref] = true
		}
		if in.Isolated && c.Shared {
			r.Shared = append(r.Shared, c.Name)
		}
	}
	for ref := range redeploy {
		r.Redeploy = append(r.Redeploy, ref)
	}
	slices.SortFunc(r.Redeploy, compareRef)
	slices.Sort(r.Shared)

	routes := map[string]Route{}
	for _, rt := range in.Routes {
		routes[fmt.Sprintf("%s/%d", rt.Protocol, rt.Port)] = rt
	}
	state := map[[2]links.Ref]string{}
	for _, l := range in.Links {
		state[[2]links.Ref{l.Consumer, l.Provider}] = l.State
	}

	seen := map[Talk]bool{}
	for _, f := range in.Flows {
		client := byAddr[f.Client]
		if client == nil {
			continue
		}
		t := Talk{Consumer: client.Ref, Protocol: f.Protocol, Port: f.Port}
		if server := byAddr[f.Server]; server != nil {
			t.Provider, t.Service, t.Via = server.Ref, server.Service, "network"
		} else if rt, ok := routes[fmt.Sprintf("%s/%d", f.Protocol, f.Port)]; ok && f.Server == in.Gateway {
			t.Provider, t.Via, t.Route = rt.Ref, "route", rt.Name
		} else {
			continue
		}
		if t.Provider == t.Consumer {
			continue
		}
		t.Link = state[[2]links.Ref{t.Consumer, t.Provider}]
		if !seen[t] {
			seen[t] = true
			r.Talks = append(r.Talks, t)
		}
	}
	slices.SortFunc(r.Talks, func(a, b Talk) int {
		return cmp.Or(compareRef(a.Consumer, b.Consumer), compareRef(a.Provider, b.Provider),
			cmp.Compare(a.Port, b.Port), cmp.Compare(a.Protocol, b.Protocol), cmp.Compare(a.Via, b.Via))
	})
	r.Manifest = manifest(r.Talks)
	if in.Seconds == 0 {
		r.Warnings = append(r.Warnings, "connections weren't sampled: the node's agent isn't reachable (is the node on the WireGuard network?)")
	}
	return r
}

// manifest suggests the lines: private: on each provider, allowing its
// consumers, and uses: on each consumer.
func manifest(talks []Talk) []Lines {
	type port struct {
		service, protocol string
		port              int
	}
	allow := map[links.Ref]map[port][]string{}
	uses := map[links.Ref][]string{}
	for _, t := range talks {
		if allow[t.Provider] == nil {
			allow[t.Provider] = map[port][]string{}
		}
		p := port{t.Service, t.Protocol, t.Port}
		if c := t.Consumer.String(); !slices.Contains(allow[t.Provider][p], c) {
			allow[t.Provider][p] = append(allow[t.Provider][p], c)
		}
		if p := t.Provider.String(); !slices.Contains(uses[t.Consumer], p) {
			uses[t.Consumer] = append(uses[t.Consumer], p)
		}
	}
	refs := []links.Ref{}
	for ref := range allow {
		refs = append(refs, ref)
	}
	for ref := range uses {
		if allow[ref] == nil {
			refs = append(refs, ref)
		}
	}
	slices.SortFunc(refs, compareRef)

	out := []Lines{}
	for _, ref := range refs {
		var b strings.Builder
		if ports := allow[ref]; len(ports) > 0 {
			keys := make([]port, 0, len(ports))
			for p := range ports {
				keys = append(keys, p)
			}
			slices.SortFunc(keys, func(a, b port) int {
				return cmp.Or(cmp.Compare(a.port, b.port), cmp.Compare(a.protocol, b.protocol), cmp.Compare(a.service, b.service))
			})
			b.WriteString("private:\n")
			for _, p := range keys {
				fmt.Fprintf(&b, "  - port: %d\n", p.port)
				if p.service != "" {
					fmt.Fprintf(&b, "    service: %s\n", p.service)
				}
				if p.protocol != "tcp" {
					fmt.Fprintf(&b, "    protocol: %s\n", p.protocol)
				}
				consumers := slices.Sorted(slices.Values(ports[p]))
				fmt.Fprintf(&b, "    allow: [%s]\n", strings.Join(consumers, ", "))
			}
		}
		if u := uses[ref]; len(u) > 0 {
			slices.Sort(u)
			fmt.Fprintf(&b, "uses: [%s]\n", strings.Join(u, ", "))
		}
		out = append(out, Lines{Environment: ref, YAML: b.String()})
	}
	return out
}

func compareRef(a, b links.Ref) int {
	return cmp.Or(cmp.Compare(a.App, b.App), cmp.Compare(a.Environment, b.Environment))
}
