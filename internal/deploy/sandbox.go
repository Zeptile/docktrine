package deploy

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/limits"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/system"
	"github.com/docker/docker/api/types/versions"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
)

// Containers in gVisor (security.sandbox). gVisor has a network stack of
// its own, which takes over the container's interfaces as it starts. Two
// things follow:
//
//   - Docker's DNS, on 127.0.0.11 in the container's namespace, isn't
//     reached. A container of the agent's image on the environment's network
//     (`docktrine-wg names`) passes names on instead, at a fixed address
//     that the sandboxed containers' resolv.conf has.
//   - A network joined later isn't seen until the container restarts.
//
// Design: docs/containers.md, "gVisor".

const (
	// SandboxRuntime is gVisor's name among a node's runtimes, which
	// install-node.sh --with-gvisor gives it, and the only `runtime:` a
	// compose file may name without host access
	SandboxRuntime = "runsc"

	// RoleResolver labels an environment's resolver (LabelRole)
	RoleResolver = "resolver"
	// One file per address, <address>.conf: each container sees only its own
	resolverVolume = "docktrine-resolver"
	resolvConf     = "/etc/resolv.conf"

	// Docker 26, the first that mounts one file of a volume
	sandboxAPIVersion = "1.45"

	// How long what a node said about its runtimes holds
	sandboxKnown = time.Minute
)

// How long a new resolver has to answer
var resolverWait = 20 * time.Second

// sandboxMissing says why a node can't run containers in gVisor, or "".
func sandboxMissing(info system.Info, apiVersion string) string {
	if _, ok := info.Runtimes[SandboxRuntime]; !ok {
		if strings.HasPrefix(info.OperatingSystem, "NixOS") {
			return "gVisor isn't on there (services.docktrine.node.gvisor.enable = true; in its NixOS configuration does that)"
		}
		return "gVisor isn't installed there (install-node.sh --with-gvisor does that)"
	}
	if versions.LessThan(apiVersion, sandboxAPIVersion) {
		return "its Docker is older than 26, which containers in gVisor need for their DNS"
	}
	return ""
}

// checkSandboxNode refuses a node without gVisor.
func checkSandboxNode(ctx context.Context, cli *client.Client, server *database.Server) error {
	info, err := cli.Info(ctx)
	if err != nil {
		return err
	}
	if why := sandboxMissing(info, cli.ClientVersion()); why != "" {
		return fmt.Errorf("%s can't run it in gVisor, as sandbox: gvisor asks: %s", server.Name, why)
	}
	return nil
}

// sandboxAnswer is what a node said about its runtimes.
type sandboxAnswer struct {
	why string
	at  time.Time
}

// noSandbox is sandboxMissing for the scheduler, which asks about every node
// and, for the keeper, often: an answer holds for a minute.
func (d *Deployer) noSandbox(s *database.Server) string {
	if a, ok := d.sandboxNodes.Load(s.Name); ok && time.Since(a.(sandboxAnswer).at) < sandboxKnown {
		return a.(sandboxAnswer).why
	}
	why := askSandbox(s)
	d.sandboxNodes.Store(s.Name, sandboxAnswer{why, time.Now()})
	return why
}

// Replaced in tests
var askSandbox = func(s *database.Server) string {
	const unknown = "whether it has gVisor isn't known: it can't be reached"
	cli, err := connect(s)
	if err != nil {
		return unknown
	}
	defer cli.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	info, err := cli.Info(ctx)
	if err != nil {
		return unknown
	}
	return sandboxMissing(info, cli.ClientVersion())
}

// wantsSandbox says whether something of spec runs in gVisor, as far as the
// spec says so itself: a stack from Git may name it in its compose file.
func wantsSandbox(spec *manifest.Spec) bool {
	if spec.Security != nil && spec.Security.AnySandboxed() {
		return true
	}
	if spec.Compose == "" {
		return false
	}
	services, err := composeServices(spec.Compose)
	return err == nil && namesSandbox(services)
}

// namesSandbox says whether a compose file runs a service in gVisor itself.
func namesSandbox(services map[string]any) bool {
	for _, s := range services {
		if svc, _ := s.(map[string]any); svc["runtime"] == SandboxRuntime {
			return true
		}
	}
	return false
}

// sandboxed says whether a service runs in gVisor: security or the compose
// file asks for it.
func sandboxed(svc map[string]any, s manifest.Security) bool {
	return s.Sandboxed() || svc["runtime"] == SandboxRuntime
}

// checkSandboxStack returns the services of a stack that run in gVisor, and
// refuses what a sandbox can't have, or would be no sandbox with.
func checkSandboxStack(doc map[string]any, s manifest.Security) ([]string, error) {
	services, _ := doc["services"].(map[string]any)
	names := []string{}
	for name, v := range services {
		if svc, _ := v.(map[string]any); svc != nil && sandboxed(svc, s.ForService(name)) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		svc := services[name].(map[string]any)
		if r, _ := svc["runtime"].(string); r != "" && r != SandboxRuntime {
			return nil, fmt.Errorf("%s has runtime: %s in the compose file, so it can't run in gVisor: leave one of them out", name, r)
		}
		clash := ""
		if isTrue(svc["privileged"]) {
			clash = "privileged"
		}
		if present(svc["devices"]) {
			clash = "devices"
		}
		for _, key := range hostNamespaces {
			v, _ := svc[key].(string)
			// Another container's namespaces are the node's kernel's, too
			if v == "host" || strings.HasPrefix(v, "container:") || strings.HasPrefix(v, "service:") {
				clash = key + ": " + v
			}
		}
		if clash != "" {
			return nil, fmt.Errorf("%s can't run in gVisor with %s, which goes around the sandbox: take that out, or set sandbox: none for it under security.services", name, clash)
		}
	}
	for name, v := range services {
		svc, _ := v.(map[string]any)
		mode, _ := svc["network_mode"].(string)
		if of, ok := strings.CutPrefix(mode, "service:"); ok && slices.Contains(names, of) {
			return nil, fmt.Errorf("%s uses the network of %s, which runs in gVisor and shares it with nobody: set sandbox: none for %s, or give %s its own network", name, of, of, name)
		}
	}
	return names, nil
}

// sandboxService puts one service of a resolved stack in gVisor. own is the
// environment's network, where the resolver is.
func sandboxService(doc, svc map[string]any, own, resolver string) {
	svc["runtime"] = SandboxRuntime
	// With a mode of its own (none, or Docker's own bridge) it has no names
	// of other containers, and Docker gives it a resolv.conf that works
	if m, _ := svc["network_mode"].(string); m != "" || resolver == "" || mountsAt(svc, resolvConf) {
		return
	}
	// A service that comes from include: isn't on it yet
	networks, _ := svc["networks"].(map[string]any)
	if networks == nil {
		networks = map[string]any{"default": nil}
		svc["networks"] = networks
	}
	if _, ok := networks[own]; !ok {
		networks[own] = map[string]any{"gw_priority": 1}
	}
	m := resolverMount(resolver)
	svc["volumes"] = append(slices.Clone(list(svc["volumes"])), map[string]any{
		"type": "volume", "source": m.Source, "target": m.Target, "read_only": true,
		"volume": map[string]any{"nocopy": true, "subpath": m.VolumeOptions.Subpath},
	})
	volumes, _ := doc["volumes"].(map[string]any)
	if volumes == nil {
		volumes = map[string]any{}
		doc["volumes"] = volumes
	}
	volumes[resolverVolume] = map[string]any{"name": resolverVolume, "external": true}
}

// sandboxFailed adds to why something in gVisor didn't start that gVisor
// may be the reason: programs seldom say so.
func sandboxFailed(err error, names ...string) error {
	who := "It runs"
	if len(names) > 0 {
		who = strings.Join(names, ", ") + map[bool]string{true: " runs", false: " run"}[len(names) == 1]
	}
	return fmt.Errorf("%w. %s in gVisor, which doesn't have everything Linux has: if it starts without sandbox: gvisor, that's why", err, who)
}

func resolverName(w workload) string { return w.network() + "-resolver" }

func resolverFile(address string) string { return address + ".conf" }

// resolverMount is the resolv.conf of a container in gVisor.
func resolverMount(address string) mount.Mount {
	return mount.Mount{Type: mount.TypeVolume, Source: resolverVolume, Target: resolvConf, ReadOnly: true,
		VolumeOptions: &mount.VolumeOptions{NoCopy: true, Subpath: resolverFile(address)}}
}

// sandboxContainer puts an app's container in gVisor.
func sandboxContainer(host *container.HostConfig, resolver string) {
	host.Runtime = SandboxRuntime
	host.Mounts = append(host.Mounts, resolverMount(resolver))
}

// ensureResolver starts the environment's resolver on its network, unless
// it's there, and returns its address. That stays the same, as containers
// that run have it in their resolv.conf.
func ensureResolver(ctx context.Context, cli *client.Client, image string, w workload) (string, error) {
	name := resolverName(w)
	n, err := cli.NetworkInspect(ctx, w.network(), network.InspectOptions{})
	if err != nil {
		return "", err
	}
	if err := ensureAgentImage(ctx, cli, image); err != nil {
		return "", err
	}
	addresses, err := resolverAddresses(n)
	if err != nil {
		return "", err
	}
	in, err := cli.ContainerInspect(ctx, name)
	if err != nil && !errdefs.IsNotFound(err) {
		return "", err
	}
	if err == nil {
		if in.Config.Labels[LabelRole] != RoleResolver {
			return "", fmt.Errorf("the node already has a container %s that isn't Docktrine's", name)
		}
		if a := resolverAddress(in, w.network()); a != "" {
			if in.State.Running && in.Config.Image == image && in.NetworkSettings.Networks[w.network()].NetworkID == n.ID {
				if err := checkResolver(ctx, cli, name); err == nil {
					return a, writeResolvConf(ctx, cli, a)
				}
			}
			addresses = append([]string{a}, slices.DeleteFunc(addresses, func(x string) bool { return x == a })...)
		}
		if err := removeIfThere(ctx, cli, name); err != nil {
			return "", err
		}
	}

	for _, a := range addresses {
		if err = startResolver(ctx, cli, image, w, a); err == nil {
			err = checkResolver(ctx, cli, name)
			if err == nil {
				err = writeResolvConf(ctx, cli, a)
			}
			if err != nil {
				removeContainer(cli, name)
				return "", fmt.Errorf("%s: %w", name, err)
			}
			return a, nil
		}
		removeContainer(cli, name)
		if !strings.Contains(strings.ToLower(err.Error()), "address already in use") {
			break
		}
	}
	return "", fmt.Errorf("starting %s, which gives containers in gVisor their DNS: %w", name, err)
}

// resolverAddresses are the addresses a resolver may take, the network's
// last ones: Docker hands them out from the first.
func resolverAddresses(n network.Inspect) ([]string, error) {
	for _, c := range n.IPAM.Config {
		p, err := netip.ParsePrefix(c.Subnet)
		if err != nil || !p.Addr().Is4() || p.Bits() > 29 {
			continue
		}
		b := p.Masked().Addr().As4()
		last := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
		last |= uint32(1)<<(32-p.Bits()) - 1
		out := []string{}
		for i := uint32(1); i <= 4; i++ {
			a := last - i
			out = append(out, netip.AddrFrom4([4]byte{byte(a >> 24), byte(a >> 16), byte(a >> 8), byte(a)}).String())
		}
		return out, nil
	}
	return nil, fmt.Errorf("the network %s has no IPv4 subnet for containers in gVisor to have their DNS on", n.Name)
}

// resolverAddress is the fixed address an environment's resolver has.
func resolverAddress(in types.ContainerJSON, network string) string {
	if in.NetworkSettings == nil {
		return ""
	}
	ep := in.NetworkSettings.Networks[network]
	if ep == nil || ep.IPAMConfig == nil {
		return ""
	}
	return ep.IPAMConfig.IPv4Address
}

func startResolver(ctx context.Context, cli *client.Client, image string, w workload, address string) error {
	pids := int64(600)
	created, err := cli.ContainerCreate(ctx, &container.Config{
		Image: image,
		Cmd:   []string{"names"},
		// Not the app's and environment's labels: it isn't one of their
		// containers
		Labels: map[string]string{LabelRole: RoleResolver},
	}, limits.Least(&container.HostConfig{
		NetworkMode:   container.NetworkMode(w.network()),
		Resources:     container.Resources{PidsLimit: &pids, Memory: 64 << 20},
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped},
		// As in startSocketFilter
		Tmpfs:     map[string]string{"/var/lib/docktrine-wg": "ro,size=4k"},
		LogConfig: container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "1m", "max-file": "2"}},
	}), &network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{
		w.network(): {IPAMConfig: &network.EndpointIPAMConfig{IPv4Address: address}},
	}}, nil, resolverName(w))
	if err != nil {
		return err
	}
	return cli.ContainerStart(ctx, created.ID, container.StartOptions{})
}

func checkResolver(ctx context.Context, cli *client.Client, name string) error {
	deadline := time.Now().Add(resolverWait)
	for {
		_, errOut, code, err := execOutput(ctx, cli, name, "docktrine-wg", "names", "check")
		if err == nil && code == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			if err == nil {
				err = errors.New(strings.TrimSpace(errOut))
			}
			return fmt.Errorf("it doesn't answer (is the agent's image the same version as Docktrine?): %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// writeResolvConf writes the resolv.conf that names the resolver at address.
func writeResolvConf(ctx context.Context, cli *client.Client, address string) error {
	if _, err := cli.VolumeCreate(ctx, volume.CreateOptions{
		Name: resolverVolume, Labels: map[string]string{LabelRole: RoleResolver},
	}); err != nil {
		return err
	}
	// In place, for the containers that have it mounted
	_, err := runHelper(ctx, cli, nil, []string{resolverVolume + ":/v"}, "sh", "-c",
		`printf 'nameserver %s\noptions ndots:0\n' "$1" > "/v/$2" && chmod 644 "/v/$2"`, "sh", address, resolverFile(address))
	if err != nil {
		return fmt.Errorf("writing the resolv.conf of containers in gVisor: %w", err)
	}
	return nil
}

// dropResolver removes the environment's resolver once a deploy has left
// nothing in gVisor. What fails here is only untidy.
func dropResolver(ctx context.Context, cli *client.Client, w workload, log printer) {
	if err := removeIfThere(ctx, cli, resolverName(w)); err != nil {
		log.Printf("Note: couldn't remove %s, which nothing uses now: %v", resolverName(w), err)
	}
}

// inSandbox says whether a container runs in gVisor.
func inSandbox(in types.ContainerJSON) bool {
	return in.ContainerJSONBase != nil && in.HostConfig != nil && in.HostConfig.Runtime == SandboxRuntime
}

// wantsSandboxCheck says whether what a preflight is about runs in gVisor.
func (d *Deployer) wantsSandboxCheck(req PreflightRequest) (bool, error) {
	security, err := d.keptSecurity(&manifest.Spec{App: req.App, Environment: req.Environment, Security: req.Security})
	if err != nil {
		return false, err
	}
	return req.Sandbox || security.AnySandboxed(), nil
}

func sandboxCheck(node, missing string) Check {
	if missing != "" {
		return Check{ID: "sandbox", Status: CheckFailed, Title: node + " can't run it in gVisor", Detail: "The deploy will be refused: " + missing + "."}
	}
	return Check{ID: "sandbox", Status: CheckOK, Title: node + " has gVisor",
		Detail: "Some programs don't run in it, and most are slower with files and system calls."}
}
