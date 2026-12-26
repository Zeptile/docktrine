package deploy

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"sort"
	"strings"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/nodeports"
	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/docker/docker/api/types/container"
)

// RunningContainers lists every running container on a node, an app's or
// not, for the report on who connects to the node's own ports.
func RunningContainers(ctx context.Context, server *database.Server) ([]nodeports.Container, error) {
	cli, err := connect(server)
	if err != nil {
		return nil, err
	}
	defer cli.Close()
	list, err := cli.ContainerList(ctx, container.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := []nodeports.Container{}
	for _, c := range list {
		out = append(out, portsContainer(c))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func portsContainer(c container.Summary) nodeports.Container {
	name, role := strings.TrimPrefix(firstName(c.Names), "/"), c.Labels[LabelRole]
	out := nodeports.Container{
		Name: name,
		// A setup command is the app's, not Docktrine's. The agent and
		// Docktrine itself have no role
		Own:         (role != "" && role != "setup") || (c.Labels[LabelApp] == "" && slices.Contains(ownContainers, name)),
		HostNetwork: c.HostConfig.NetworkMode == "host",
	}
	if app, env := c.Labels[LabelApp], c.Labels[LabelEnv]; app != "" && env != "" && role == "" {
		out.Environment = &links.Ref{App: app, Environment: env}
	}
	for _, p := range c.Ports {
		if p.PublicPort != 0 {
			out.Published = append(out.Published, wgnet.Port{Protocol: p.Type, Port: int(p.PublicPort)})
		}
	}
	if c.NetworkSettings == nil {
		return out
	}
	for network, ep := range c.NetworkSettings.Networks {
		out.Networks = append(out.Networks, network)
		if ep == nil {
			continue
		}
		for _, a := range []string{ep.IPAddress, ep.GlobalIPv6Address, linkLocal(ep.MacAddress)} {
			if a != "" {
				out.Addresses = append(out.Addresses, a)
			}
		}
	}
	sort.Strings(out.Networks)
	sort.Strings(out.Addresses)
	return out
}

// Docktrine's containers that have no role label.
var ownContainers = []string{"docktrine", "docktrine-lb", "docktrine-wg"}

// linkLocal is the IPv6 link-local address the kernel gives an interface
// with this MAC address (EUI-64). Docker doesn't list it.
func linkLocal(mac string) string {
	m, err := net.ParseMAC(mac)
	if err != nil || len(m) != 6 {
		return ""
	}
	return netip.AddrFrom16([16]byte{0xfe, 0x80, 8: m[0] ^ 2, m[1], m[2], 0xff, 0xfe, m[3], m[4], m[5]}).String()
}
