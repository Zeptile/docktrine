package deploy

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/netip"
	"strings"

	"github.com/Zeptile/docktrine/internal/limits"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
)

// Each environment has a network of its own on its nodes, beside the
// shared one: docktrine-<app>-<env>. Its containers leave by it (a higher
// gateway priority), so the agent's rules can tell apps apart by bridge,
// and the node's ingress joins it to route their hostnames. Subnets come
// from a pool of /26, since Docker's own runs out at about 30 networks.

const (
	// RoleEnvNetwork labels an environment's network (LabelRole)
	RoleEnvNetwork = "env-network"
	envNetworkBits = 26
)

// EnvNetworkPool is where environments' subnets come from.
var EnvNetworkPool = netip.MustParsePrefix("10.89.0.0/16")

// EnvNetworkName is the name of an environment's network on its nodes.
func EnvNetworkName(app, env string) string {
	return Network + "-" + app + "-" + env
}

// network is the environment's own network, whatever its project.
func (w workload) network() string {
	return EnvNetworkName(w.app, w.env)
}

// ensureEnvNetwork makes the environment's network on the node, if it
// isn't there yet, and joins the node's ingress to it. It returns the
// network's name and its bridge on the node.
func ensureEnvNetwork(ctx context.Context, cli *client.Client, w workload) (string, string, error) {
	name := w.network()
	n, err := cli.NetworkInspect(ctx, name, network.InspectOptions{})
	switch {
	case err == nil:
		if n.Labels[LabelApp] != w.app || n.Labels[LabelEnv] != w.env {
			return "", "", fmt.Errorf("the node already has a network %s that isn't this environment's", name)
		}
	case !errdefs.IsNotFound(err):
		return "", "", err
	default:
		if err := createEnvNetwork(ctx, cli, w); err != nil {
			return "", "", err
		}
		if n, err = cli.NetworkInspect(ctx, name, network.InspectOptions{}); err != nil {
			return "", "", err
		}
	}
	if err := joinIngress(ctx, cli, name); err != nil {
		return "", "", fmt.Errorf("joining the ingress to %s: %w", name, err)
	}
	return name, BridgeName(n), nil
}

// BridgeName is a bridge network's interface on its node: Docker's
// br-<id>, unless it was given one.
func BridgeName(n network.Inspect) string {
	if b := n.Options["com.docker.network.bridge.name"]; b != "" {
		return b
	}
	return "br-" + n.ID[:min(12, len(n.ID))]
}

func createEnvNetwork(ctx context.Context, cli *client.Client, w workload) error {
	return CreatePoolNetwork(ctx, cli, w.network(),
		map[string]string{LabelRole: RoleEnvNetwork, LabelApp: w.app, LabelEnv: w.env})
}

// CreatePoolNetwork makes a bridge network with a subnet of its own from
// EnvNetworkPool. One that has the name already is left as it is.
func CreatePoolNetwork(ctx context.Context, cli *client.Client, name string, labels map[string]string) error {
	taken, err := takenSubnets(ctx, cli)
	if err != nil {
		return err
	}
	// Another deploy on the node may take the same subnet meanwhile, which
	// Docker refuses: the next one is tried, and as many deploys may be at it
	var last error
	for try := 0; try < 5 || try < 50 && strings.Contains(last.Error(), "overlap"); try++ {
		subnet, ok := freeSubnet(EnvNetworkPool, envNetworkBits, taken)
		if !ok {
			return fmt.Errorf("no subnet of %s is free on the node for %s", EnvNetworkPool, name)
		}
		_, last = cli.NetworkCreate(ctx, name, network.CreateOptions{
			Driver: "bridge",
			IPAM:   &network.IPAM{Config: []network.IPAMConfig{{Subnet: subnet.String()}}},
			Labels: labels,
		})
		if last == nil {
			return nil
		}
		if errdefs.IsConflict(last) {
			// Made meanwhile, by another deploy of the environment say
			if _, err := cli.NetworkInspect(ctx, name, network.InspectOptions{}); err == nil {
				return nil
			}
		}
		taken = append(taken, subnet)
	}
	return fmt.Errorf("creating the network %s: %w", name, last)
}

// takenSubnets are the node's networks' subnets and its routes: Docker
// refuses a subnet that overlaps one of its networks, but not one of the
// host's routes, such as the WireGuard network's.
func takenSubnets(ctx context.Context, cli *client.Client) ([]netip.Prefix, error) {
	networks, err := cli.NetworkList(ctx, network.ListOptions{})
	if err != nil {
		return nil, err
	}
	var taken []netip.Prefix
	for _, n := range networks {
		for _, c := range n.IPAM.Config {
			if p, err := netip.ParsePrefix(c.Subnet); err == nil {
				taken = append(taken, p.Masked())
			}
		}
	}
	out, err := runHostHelper(ctx, cli, "cat", "/proc/net/route")
	if err != nil {
		return nil, fmt.Errorf("reading the node's routes: %w", err)
	}
	return append(taken, parseRoutes(out)...), nil
}

// runHostHelper runs a helper container in the node's network namespace.
func runHostHelper(ctx context.Context, cli *client.Client, cmd ...string) (string, error) {
	if err := ensureImage(ctx, cli, helperImage); err != nil {
		return "", err
	}
	created, err := cli.ContainerCreate(ctx,
		&container.Config{Image: helperImage, Cmd: cmd, Labels: map[string]string{LabelRole: "helper"}},
		limits.Helper(&container.HostConfig{NetworkMode: "host"}), nil, nil, "")
	if err != nil {
		return "", fmt.Errorf("creating the helper container: %w", err)
	}
	defer removeContainer(cli, created.ID)
	wait, errs := cli.ContainerWait(ctx, created.ID, container.WaitConditionNextExit)
	if err := cli.ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
		return "", fmt.Errorf("starting the helper container: %w", err)
	}
	select {
	case res := <-wait:
		if res.StatusCode != 0 {
			return "", fmt.Errorf("the helper container exited with %d", res.StatusCode)
		}
	case err := <-errs:
		return "", err
	case <-ctx.Done():
		return "", ctx.Err()
	}
	logs, err := cli.ContainerLogs(ctx, created.ID, container.LogsOptions{ShowStdout: true})
	if err != nil {
		return "", err
	}
	defer logs.Close()
	var out strings.Builder
	if err := demux(&out, logs); err != nil {
		return "", err
	}
	return out.String(), nil
}

// parseRoutes reads /proc/net/route, leaving out default routes.
func parseRoutes(table string) []netip.Prefix {
	var routes []netip.Prefix
	scanner := bufio.NewScanner(strings.NewReader(table))
	for scanner.Scan() {
		f := strings.Fields(scanner.Text())
		if len(f) < 8 || f[0] == "Iface" {
			continue
		}
		dest, err1 := hex.DecodeString(f[1])
		mask, err2 := hex.DecodeString(f[7])
		if err1 != nil || err2 != nil || len(dest) != 4 || len(mask) != 4 {
			continue
		}
		// In the host's byte order, little-endian on amd64 and arm64
		bits := 0
		for m := binary.LittleEndian.Uint32(mask); m != 0; m >>= 1 {
			bits += int(m & 1)
		}
		if bits == 0 {
			continue
		}
		addr := netip.AddrFrom4([4]byte{dest[3], dest[2], dest[1], dest[0]})
		routes = append(routes, netip.PrefixFrom(addr, bits).Masked())
	}
	return routes
}

// freeSubnet is the first subnet of the pool, of the given size, that
// overlaps none of taken.
func freeSubnet(pool netip.Prefix, bits int, taken []netip.Prefix) (netip.Prefix, bool) {
	if bits < pool.Bits() || bits > 32 || !pool.Addr().Is4() {
		return netip.Prefix{}, false
	}
	step := uint32(1) << (32 - bits)
	start := pool.Masked().Addr().As4()
	base := binary.BigEndian.Uint32(start[:])
	for i := uint32(0); i < uint32(1)<<(bits-pool.Bits()); i++ {
		var a [4]byte
		binary.BigEndian.PutUint32(a[:], base+i*step)
		p := netip.PrefixFrom(netip.AddrFrom4(a), bits)
		free := true
		for _, t := range taken {
			if t.Overlaps(p) {
				free = false
				break
			}
		}
		if free {
			return p, true
		}
	}
	return netip.Prefix{}, false
}

// joinIngress connects the node's ingress to a network, if there is one
// and it isn't on it yet. It keeps leaving by the shared network.
func joinIngress(ctx context.Context, cli *client.Client, name string) error {
	ingress, err := cli.ContainerInspect(ctx, IngressContainer)
	if errdefs.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if ingress.NetworkSettings != nil {
		if _, ok := ingress.NetworkSettings.Networks[name]; ok {
			return nil
		}
	}
	err = cli.NetworkConnect(ctx, name, ingress.ID, &network.EndpointSettings{GwPriority: -1})
	if err != nil && strings.Contains(err.Error(), "already exists") {
		return nil
	}
	return err
}

// envNetworks lists the environments' networks on a node.
func envNetworks(ctx context.Context, cli *client.Client) ([]string, error) {
	list, err := cli.NetworkList(ctx, network.ListOptions{
		Filters: filters.NewArgs(filters.Arg("label", LabelRole+"="+RoleEnvNetwork)),
	})
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(list))
	for _, n := range list {
		names = append(names, n.Name)
	}
	return names, nil
}

// removeEnvNetwork removes the environment's network from a node, once its
// containers are gone: the ingress leaves it first.
func removeEnvNetwork(ctx context.Context, cli *client.Client, w workload) error {
	name := w.network()
	n, err := cli.NetworkInspect(ctx, name, network.InspectOptions{})
	if errdefs.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if n.Labels[LabelApp] != w.app || n.Labels[LabelEnv] != w.env {
		return nil
	}
	if _, ok := n.Containers[containerIDOf(ctx, cli, IngressContainer)]; ok {
		if err := cli.NetworkDisconnect(ctx, n.ID, IngressContainer, true); err != nil && !errdefs.IsNotFound(err) {
			return fmt.Errorf("taking the ingress off %s: %w", name, err)
		}
	}
	if err := removeIfThere(ctx, cli, resolverName(w)); err != nil {
		return fmt.Errorf("removing %s: %w", resolverName(w), err)
	}
	if err := cli.NetworkRemove(ctx, n.ID); err != nil && !errdefs.IsNotFound(err) {
		return fmt.Errorf("removing the network %s: %w", name, err)
	}
	return nil
}

func containerIDOf(ctx context.Context, cli *client.Client, name string) string {
	c, err := cli.ContainerInspect(ctx, name)
	if err != nil {
		return ""
	}
	return c.ID
}

// routedNetwork is the network the ingress reaches a container on: the one
// its labels name, the shared one for containers from before environments
// had their own.
func routedNetwork(labels map[string]string) string {
	if n := labels["traefik.docker.network"]; n != "" {
		return n
	}
	return Network
}
