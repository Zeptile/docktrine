package deploy

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/isolation"
	"github.com/Zeptile/docktrine/internal/links"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/network"
)

// Isolation (docs/roadmap/private-network.md, "Turning isolation on"):
// with it on, a node's apps leave the shared network, with no restart,
// and reach each other only by declared links; off puts them back.

// IsolationChange is what turning a node's isolation on or off did.
type IsolationChange struct {
	// Containers that left the shared network, or joined it again
	Moved []string `json:"moved"`
	// Environments with no network of their own, which stay on the shared
	// network until deployed again
	Redeploy []links.Ref `json:"redeploy"`
	Warnings []string    `json:"warnings"`
}

const composeService = "com.docker.compose.service"

// NodeContainers lists the apps' containers on a node, stopped ones too,
// with their addresses and networks.
func NodeContainers(ctx context.Context, server *database.Server) ([]isolation.Container, error) {
	cli, err := connect(server)
	if err != nil {
		return nil, err
	}
	defer cli.Close()
	list, err := cli.ContainerList(ctx, container.ListOptions{All: true,
		Filters: filters.NewArgs(filters.Arg("label", LabelApp), filters.Arg("label", LabelEnv))})
	if err != nil {
		return nil, err
	}
	out := []isolation.Container{}
	for _, c := range list {
		// The ingress, backups and the like are Docktrine's own
		if c.Labels[LabelRole] != "" {
			continue
		}
		ic := isolation.Container{
			Name:    strings.TrimPrefix(firstName(c.Names), "/"),
			Ref:     links.Ref{App: c.Labels[LabelApp], Environment: c.Labels[LabelEnv]},
			Service: c.Labels[composeService],
		}
		mode := c.HostConfig.NetworkMode
		ic.SharedNamespace = mode == "host" || strings.HasPrefix(mode, "container:") || strings.HasPrefix(mode, "service:")
		own := EnvNetworkName(ic.App, ic.Environment)
		if c.NetworkSettings != nil {
			for name, ep := range c.NetworkSettings.Networks {
				if ep != nil && ep.IPAddress != "" {
					ic.Addresses = append(ic.Addresses, ep.IPAddress)
				}
				ic.OwnNetwork = ic.OwnNetwork || name == own
				ic.Shared = ic.Shared || name == Network
			}
		}
		sort.Strings(ic.Addresses)
		out = append(out, ic)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// SetIsolation moves a node's apps off the shared network (on) or back
// onto it (off), without restarting them. Only containers on their
// environment's own network move: the others would lose every route, so
// they stay and their environments are listed to redeploy. Off brings
// back those a deploy puts on the shared network (LabelShared). Deploys
// read the switch when they start, so one running meanwhile may need
// another turn of the switch, which is idempotent.
func SetIsolation(ctx context.Context, server *database.Server, on bool) (*IsolationChange, error) {
	cli, err := connect(server)
	if err != nil {
		return nil, err
	}
	defer cli.Close()
	out := &IsolationChange{Moved: []string{}, Redeploy: []links.Ref{}, Warnings: []string{}}
	list, err := cli.ContainerList(ctx, container.ListOptions{All: true,
		Filters: filters.NewArgs(filters.Arg("label", LabelApp), filters.Arg("label", LabelEnv))})
	if err != nil {
		return nil, err
	}
	redeploy := map[links.Ref]bool{}
	ensured := false
	for _, c := range list {
		mode := c.HostConfig.NetworkMode
		if c.Labels[LabelRole] != "" || mode == "host" || strings.HasPrefix(mode, "container:") {
			continue
		}
		name := strings.TrimPrefix(firstName(c.Names), "/")
		ref := links.Ref{App: c.Labels[LabelApp], Environment: c.Labels[LabelEnv]}
		var own, shared bool
		if c.NetworkSettings != nil {
			_, own = c.NetworkSettings.Networks[EnvNetworkName(ref.App, ref.Environment)]
			_, shared = c.NetworkSettings.Networks[Network]
		}
		if !own {
			if shared {
				redeploy[ref] = true
			}
			continue
		}
		switch {
		case on && shared:
			err = cli.NetworkDisconnect(ctx, Network, c.ID, false)
		case !on && !shared && c.Labels[LabelShared] == "true":
			// It keeps leaving by its own network, where the agent's rules
			// know it: one deployed while isolated has it at priority 0,
			// and Docker would pick docktrine, first by name
			ep := &network.EndpointSettings{GwPriority: -1}
			// A stack's service answers to its name there, as compose
			// connected it
			if s := c.Labels[composeService]; s != "" {
				ep.Aliases = []string{s}
			}
			// One in gVisor doesn't see a network it joins while it runs
			if in, err := cli.ContainerInspect(ctx, c.ID); err == nil && inSandbox(in) {
				redeploy[ref] = true
				continue
			}
			if !ensured {
				if err := ensureNetwork(ctx, cli); err != nil {
					return nil, err
				}
				ensured = true
			}
			err = cli.NetworkConnect(ctx, Network, c.ID, ep)
		default:
			continue
		}
		if err != nil {
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		out.Moved = append(out.Moved, name)
	}
	for ref := range redeploy {
		out.Redeploy = append(out.Redeploy, ref)
	}
	sort.Slice(out.Redeploy, func(i, j int) bool { return out.Redeploy[i].String() < out.Redeploy[j].String() })
	sort.Strings(out.Moved)
	return out, nil
}
