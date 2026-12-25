package deploy

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/docker"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
	"github.com/docker/go-connections/nat"
)

const (
	IngressContainer = "docktrine-ingress"
	// v3.6 or later: older Traefik asks Docker for API 1.24, which
	// Docker 29 and later refuse, so it never sees any containers
	IngressImage = "traefik:v3.6"
)

func connect(server *database.Server) (*client.Client, error) {
	return docker.Connect(server)
}

// syncProxyHosts makes NPM forward each hostname of the environment to the
// node's ingress, and removes hosts the environment no longer declares.
func (d *Deployer) syncProxyHosts(env *database.Environment, spec *manifest.Spec, server *database.Server, log *deployLog) error {
	existing, err := d.db.ListProxyHosts(env.ID)
	if err != nil {
		return err
	}
	if len(spec.Hostnames) == 0 && len(existing) == 0 {
		return nil
	}
	if d.cfg.NPM == nil {
		return fmt.Errorf("Nginx Proxy Manager is not configured (DOCKTRINE_NPM_URL)")
	}
	if server.IngressHost == "" || server.IngressPort == 0 {
		return fmt.Errorf("node %s has no ingress_host/ingress_port for the gateway to forward to", server.Name)
	}

	wanted := map[string]bool{}
	for _, host := range spec.Hostnames {
		wanted[strings.ToLower(host)] = true
	}
	known := map[string]int64{}
	for _, h := range existing {
		known[h.Domain] = h.NpmID
	}

	for domain := range wanted {
		if id, ok := known[domain]; ok {
			if err := d.cfg.NPM.UpdateForward(id, server.IngressHost, server.IngressPort); err == nil {
				continue
			} else if !strings.Contains(err.Error(), "404") {
				return fmt.Errorf("updating %s: %w", domain, err)
			}
			// Deleted in NPM by hand; fall through and recreate it.
		}

		current, err := d.cfg.NPM.FindProxyHost(domain)
		if err != nil {
			return err
		}
		var id int64
		if current != nil {
			log.Printf("Adopting existing proxy host for %s", domain)
			id = current.ID
			if err := d.cfg.NPM.UpdateForward(id, server.IngressHost, server.IngressPort); err != nil {
				return fmt.Errorf("updating %s: %w", domain, err)
			}
		} else {
			log.Printf("Creating proxy host for %s", domain)
			id, err = d.cfg.NPM.CreateProxyHost(domain, server.IngressHost, server.IngressPort)
			if err != nil {
				return fmt.Errorf("creating %s: %w", domain, err)
			}
		}
		if err := d.db.SaveProxyHost(env.ID, domain, id); err != nil {
			return err
		}
	}

	for _, h := range existing {
		if wanted[h.Domain] {
			continue
		}
		log.Printf("Removing proxy host for %s", h.Domain)
		if err := d.cfg.NPM.DeleteProxyHost(h.NpmID); err != nil {
			return fmt.Errorf("removing %s: %w", h.Domain, err)
		}
		if err := d.db.DeleteProxyHost(h.Domain); err != nil {
			return err
		}
	}
	return nil
}

func (d *Deployer) removeProxyHosts(env *database.Environment) error {
	hosts, err := d.db.ListProxyHosts(env.ID)
	if err != nil || len(hosts) == 0 {
		return err
	}
	// Once the migration is over NPM serves nothing, and is stopped or gone:
	// only Docktrine's record of its proxy hosts is left to remove
	s, err := d.db.GetLBSettings()
	if err != nil {
		return err
	}
	retired := s.Router == lb.RouterLB && !s.SideBySide()
	if d.cfg.NPM == nil && !retired {
		return fmt.Errorf("cannot remove proxy hosts: Nginx Proxy Manager is not configured")
	}
	for _, h := range hosts {
		if !retired {
			if err := d.cfg.NPM.DeleteProxyHost(h.NpmID); err != nil {
				return fmt.Errorf("removing %s: %w", h.Domain, err)
			}
		}
		if err := d.db.DeleteProxyHost(h.Domain); err != nil {
			return err
		}
	}
	return nil
}

// privateRanges are trusted when the gateway's addresses aren't set: the
// gateway reaches joined nodes at their LAN or Tailscale address, from its
// own, which Docktrine doesn't know.
var privateRanges = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "fc00::/7"}

// ingressTrustedIPs are the addresses the ingress takes X-Forwarded-*
// headers from, so visitors on the internet can't fake theirs: loopback;
// the docktrine network's gateway on the node, where connections through
// the node's own loopback come from (an SSH tunnel's, or a gateway on the
// same machine); DOCKTRINE_PUBLIC_IP; and the gateway's addresses as nodes
// see them, DOCKTRINE_GATEWAY_IPS (addresses or CIDRs), else every private
// range.
func ingressTrustedIPs(ctx context.Context, cli *client.Client, extra ...string) ([]string, error) {
	trusted := []string{"127.0.0.1/32", "::1/128"}
	add := func(ip string) {
		ip = strings.TrimSpace(ip)
		if ip != "" && !slices.Contains(trusted, ip) {
			trusted = append(trusted, ip)
		}
	}
	n, err := cli.NetworkInspect(ctx, Network, network.InspectOptions{})
	if err != nil {
		return nil, err
	}
	for _, c := range n.IPAM.Config {
		add(c.Gateway)
	}
	add(os.Getenv("DOCKTRINE_PUBLIC_IP"))
	gateway := strings.TrimSpace(os.Getenv("DOCKTRINE_GATEWAY_IPS"))
	if gateway == "" {
		for _, r := range privateRanges {
			add(r)
		}
	}
	for _, ip := range strings.Split(gateway, ",") {
		add(ip)
	}
	for _, ip := range extra {
		add(ip)
	}
	return trusted, nil
}

type IngressOptions struct {
	// Port the ingress listens on, on the node. The gateway (or its SSH
	// tunnel) must reach this port.
	Port int `json:"port"`
	// Bind restricts the published port to these addresses (comma
	// separated), e.g. 127.0.0.1 when the node is only reached through an
	// SSH tunnel. Defaults to all, or for a node whose ingress is on the
	// WireGuard network, its private address there.
	Bind string `json:"bind"`
}

// InstallIngress (re)creates the Traefik container that routes requests
// arriving from the gateway to app containers by Host header, and the
// filter it reaches Docker through.
func (d *Deployer) InstallIngress(server *database.Server, opts IngressOptions) error {
	if opts.Port <= 0 || opts.Port > 65535 {
		return fmt.Errorf("a valid port is required")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	cli, err := connect(server)
	if err != nil {
		return err
	}
	defer cli.Close()

	if err := pullImage(ctx, cli, IngressImage, ""); err != nil {
		return fmt.Errorf("pulling %s: %w", IngressImage, err)
	}
	if err := ensureNetwork(ctx, cli); err != nil {
		return err
	}
	// On the WireGuard network the gateway's load balancer comes from the
	// gateway's address there
	var extra []string
	binds := splitBinds(opts.Bind)
	if onNet, err := d.ingressOnNetwork(server); err != nil {
		return err
	} else if onNet != nil {
		extra = append(extra, onNet.gateway+"/32")
		if len(binds) == 0 && onNet.onIt {
			binds = []string{onNet.address}
		}
	}
	trusted, err := ingressTrustedIPs(ctx, cli, extra...)
	if err != nil {
		return err
	}
	if len(binds) == 0 {
		binds = []string{""}
	}
	var bindings []nat.PortBinding
	for _, b := range binds {
		bindings = append(bindings, nat.PortBinding{HostIP: b, HostPort: fmt.Sprint(opts.Port)})
	}

	// First, and answering: an ingress that starts without the filter has no
	// routes. If it doesn't come up, the ingress stays as it was
	if err := replaceSocketFilter(ctx, cli, d.cfg.AgentImage); err != nil {
		return fmt.Errorf("the ingress wasn't changed: %w", err)
	}

	if err := cli.ContainerRemove(ctx, IngressContainer, container.RemoveOptions{Force: true}); err != nil && !errdefs.IsNotFound(err) {
		return err
	}

	config := &container.Config{
		Image: IngressImage,
		Cmd: []string{
			"--providers.docker=true",
			"--providers.docker.endpoint=unix://" + socketPath,
			"--providers.docker.exposedbydefault=false",
			"--providers.docker.network=" + Network,
			"--entrypoints.web.address=:80",
			// TLS ends at the gateway; trust its X-Forwarded-* headers, and
			// no one else's, so visitors' addresses can't be faked.
			"--entrypoints.web.forwardedheaders.trustedips=" + strings.Join(trusted, ","),
			"--ping=true",
			// A container that just stopped leaves an unreachable IP behind
			// until Traefik drops it; fail fast so the retry middleware moves
			// the request to a live container instead of hanging.
			"--serverstransport.forwardingtimeouts.dialtimeout=1s",
			// Read-only API on the container's loopback, out of reach of app
			// containers; deploys query it to confirm a new container is
			// routed before reporting success or stopping the old one.
			"--api=true",
			"--api.insecure=true",
			"--api.dashboard=false",
			"--entrypoints.traefik.address=" + ingressAPIAddress,
		},
		Labels:       map[string]string{LabelRole: "ingress"},
		ExposedPorts: nat.PortSet{"80/tcp": struct{}{}},
	}
	hostConfig := &container.HostConfig{
		NetworkMode:   container.NetworkMode(Network),
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped},
		// The filter's socket, never Docker's own
		Binds: []string{socketVolume + ":" + socketDir + ":ro"},
		// Port 80 needs no capability in a container's own network
		CapDrop:        []string{"ALL"},
		SecurityOpt:    []string{"no-new-privileges"},
		ReadonlyRootfs: true,
		PortBindings: nat.PortMap{
			"80/tcp": bindings,
		},
	}

	// It leaves by the shared network, and joins every environment's
	// before it starts, which routes them all sooner than one by one
	created, err := cli.ContainerCreate(ctx, config, hostConfig, &network.NetworkingConfig{
		EndpointsConfig: map[string]*network.EndpointSettings{Network: {GwPriority: 1}},
	}, nil, IngressContainer)
	if err != nil {
		return err
	}
	envs, err := envNetworks(ctx, cli)
	if err != nil {
		return err
	}
	for _, n := range envs {
		if err := cli.NetworkConnect(ctx, n, created.ID, &network.EndpointSettings{GwPriority: -1}); err != nil {
			return fmt.Errorf("joining the ingress to %s: %w", n, err)
		}
	}
	return cli.ContainerStart(ctx, created.ID, container.StartOptions{})
}
