package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/limits"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
	"github.com/docker/docker/pkg/stdcopy"
)

// dockerRuntime runs the agent as a container on the gateway's Docker,
// like the load balancer: created, upgraded by swapping the container, its
// key and config kept in a volume.
type dockerRuntime struct {
	opts Options
	cli  *client.Client
	// On a node, not the gateway
	node bool
	// Mount the host's system D-Bus socket (firewalld)
	dbus bool
}

// dbusSocket is where the system bus listens, on the host and in the
// agent's container.
const dbusSocket = "/run/dbus/system_bus_socket"

func (r *dockerRuntime) SetDBus(on bool) { r.dbus = on }

func (r *dockerRuntime) client() (*client.Client, error) {
	if r.cli != nil {
		return r.cli, nil
	}
	cli, err := client.NewClientWithOpts(client.WithHost(r.opts.DockerHost), client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, fmt.Errorf("the gateway's Docker at %s: %w", r.opts.DockerHost, err)
	}
	r.cli = cli
	return cli, nil
}

func (r *dockerRuntime) Inspect(ctx context.Context) (string, string, error) {
	cli, err := r.client()
	if err != nil {
		return "", "", err
	}
	c, err := cli.ContainerInspect(ctx, r.opts.Container)
	if errdefs.IsNotFound(err) {
		return "", "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("the gateway's Docker at %s: %w", r.opts.DockerHost, err)
	}
	return c.Config.Image, c.State.Status, nil
}

func (r *dockerRuntime) Ensure(ctx context.Context) (bool, error) {
	cli, err := r.client()
	if err != nil {
		return false, err
	}
	img, state := "", ""
	c, err := cli.ContainerInspect(ctx, r.opts.Container)
	switch {
	case errdefs.IsNotFound(err):
	case err != nil:
		return false, fmt.Errorf("the gateway's Docker at %s: %w", r.opts.DockerHost, err)
	default:
		img, state = c.Config.Image, c.State.Status
		for _, mnt := range c.Mounts {
			if mnt.Destination == dbusSocket {
				// Once it has the socket, it keeps it
				r.dbus = true
			}
		}
		if r.dbus && !slices.ContainsFunc(c.Mounts, func(m types.MountPoint) bool { return m.Destination == dbusSocket }) {
			// Recreated below, with the socket
			img = "(no D-Bus socket)"
		}
	}
	switch {
	case img == r.opts.Image && state == "running":
		return false, nil
	case img == r.opts.Image:
		if err := cli.ContainerStart(ctx, r.opts.Container, container.StartOptions{}); err != nil {
			return false, fmt.Errorf("starting %s: %w", r.opts.Container, err)
		}
		return true, nil
	}

	// Missing, or another version. Swapping the container leaves the
	// tunnel up: the interface is the host's
	if err := r.pull(ctx, cli); err != nil {
		return false, err
	}
	if img != "" {
		if err := cli.ContainerRemove(ctx, r.opts.Container, container.RemoveOptions{Force: true}); err != nil && !errdefs.IsNotFound(err) {
			return false, fmt.Errorf("removing the old %s: %w", r.opts.Container, err)
		}
	}
	// /dev/net/tun is only for wireguard-go, when the kernel has no
	// WireGuard; a host without it still runs the kernel's
	if err := r.create(ctx, cli, true); err != nil {
		if !strings.Contains(err.Error(), "/dev/net/tun") {
			return false, err
		}
		cli.ContainerRemove(ctx, r.opts.Container, container.RemoveOptions{Force: true})
		if err := r.create(ctx, cli, false); err != nil {
			return false, err
		}
	}
	return true, nil
}

// runTmpfs is the agent's /run: iptables-legacy keeps its lock there, and
// wireguard-go its control socket.
const runTmpfs = "mode=755,size=1m"

// agentCapabilities are for the interface, its peers and nftables, and
// NET_RAW for iptables-legacy, which can't even list a host's rules without.
// scripts/install-node.sh and wg/smoke-test.sh have the same.
var agentCapabilities = []string{"NET_ADMIN", "NET_RAW"}

// capabilities are the agent's here: the gateway's is also the network's
// DNS, on port 53.
func (r *dockerRuntime) capabilities() []string {
	if r.node {
		return agentCapabilities
	}
	return append(slices.Clone(agentCapabilities), "NET_BIND_SERVICE")
}

func (r *dockerRuntime) create(ctx context.Context, cli *client.Client, tun bool) error {
	config := &container.Config{
		Image:  r.opts.Image,
		Labels: map[string]string{"docktrine.role": "wg"},
	}
	host := &container.HostConfig{
		// The host's network: wg0 is made in it, and outlives the container
		NetworkMode:   container.NetworkMode(r.opts.Network),
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped},
		Mounts: []mount.Mount{
			{Type: mount.TypeVolume, Source: r.opts.DataVolume, Target: "/var/lib/docktrine-wg"},
		},
		Tmpfs:     map[string]string{"/run": runTmpfs},
		LogConfig: container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "10m", "max-file": "3"}},
	}
	if r.dbus {
		// firewalld's ports are opened over it
		host.Mounts = append(host.Mounts, mount.Mount{Type: mount.TypeBind, Source: dbusSocket, Target: dbusSocket})
	}
	if tun {
		host.Devices = []container.DeviceMapping{{PathOnHost: "/dev/net/tun", PathInContainer: "/dev/net/tun", CgroupPermissions: "rwm"}}
	}
	created, err := cli.ContainerCreate(ctx, config, limits.Least(host, r.capabilities()...), nil, nil, r.opts.Container)
	if err != nil {
		return fmt.Errorf("creating %s: %w", r.opts.Container, err)
	}
	if err := cli.ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
		return fmt.Errorf("starting %s: %w", r.opts.Container, err)
	}
	return nil
}

// SwapUserspace replaces an agent running wireguard-go, whose wg0 goes
// with its container, when Docktrine reaches the node through that very
// tunnel: each step is one call the node's Docker finishes alone. The old
// container stops restarting and steps aside, the new one starts (and
// retries every 2 s while the old one holds wg0), then the old one is
// killed, taking the tunnel with it until the new one has brought wg0 back.
// The old one is left as <container>-old, for RemoveSwapped once the node
// answers again.
func (r *dockerRuntime) SwapUserspace(ctx context.Context) error {
	cli, err := r.client()
	if err != nil {
		return err
	}
	if err := r.pull(ctx, cli); err != nil {
		return err
	}
	name, old := r.opts.Container, r.opts.Container+"-old"
	c, err := cli.ContainerInspect(ctx, name)
	if err != nil {
		return err
	}
	for _, mnt := range c.Mounts {
		if mnt.Destination == dbusSocket {
			r.dbus = true
		}
	}
	// What an earlier swap may have left
	if err := cli.ContainerRemove(ctx, old, container.RemoveOptions{Force: true}); err != nil && !errdefs.IsNotFound(err) {
		return err
	}
	restart := c.HostConfig.RestartPolicy
	if _, err := cli.ContainerUpdate(ctx, name, container.UpdateConfig{RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled}}); err != nil {
		return fmt.Errorf("stopping %s's restarts: %w", name, err)
	}
	undo := func() {
		cli.ContainerRename(ctx, old, name)
		cli.ContainerUpdate(ctx, name, container.UpdateConfig{RestartPolicy: restart})
	}
	if err := cli.ContainerRename(ctx, name, old); err != nil {
		undo()
		return fmt.Errorf("renaming %s: %w", name, err)
	}
	if err := r.create(ctx, cli, true); err != nil {
		cli.ContainerRemove(ctx, name, container.RemoveOptions{Force: true})
		undo()
		return err
	}
	// The tunnel ends here; the kill's answer may not make it back
	kctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cli.ContainerKill(kctx, old, "SIGKILL")
	return nil
}

// RemoveSwapped removes what SwapUserspace left of the old agent.
func (r *dockerRuntime) RemoveSwapped(ctx context.Context) error {
	cli, err := r.client()
	if err != nil {
		return err
	}
	err = cli.ContainerRemove(ctx, r.opts.Container+"-old", container.RemoveOptions{Force: true})
	if errdefs.IsNotFound(err) {
		return nil
	}
	return err
}

func (r *dockerRuntime) Remove(ctx context.Context) error {
	cli, err := r.client()
	if err != nil {
		return err
	}
	// The volume stays: it holds the gateway's key
	if err := cli.ContainerRemove(ctx, r.opts.Container, container.RemoveOptions{Force: true}); err != nil && !errdefs.IsNotFound(err) {
		return fmt.Errorf("removing %s: %w", r.opts.Container, err)
	}
	return nil
}

// Exec runs the agent with args, stdin on its stdin, and returns its
// stdout; a non-zero exit is an error with what it printed on stderr.
func (r *dockerRuntime) Exec(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	cli, err := r.client()
	if err != nil {
		return nil, err
	}
	exec, err := cli.ContainerExecCreate(ctx, r.opts.Container, container.ExecOptions{
		Cmd:          append([]string{"docktrine-wg"}, args...),
		AttachStdin:  stdin != nil,
		AttachStdout: true,
		AttachStderr: true,
	})
	if err != nil {
		return nil, fmt.Errorf("docktrine-wg %s: %w", args[0], err)
	}
	resp, err := cli.ContainerExecAttach(ctx, exec.ID, container.ExecAttachOptions{})
	if err != nil {
		return nil, fmt.Errorf("docktrine-wg %s: %w", args[0], err)
	}
	defer resp.Close()
	// Reading the output ignores ctx: a connection that went quiet (a node
	// whose tunnel this exec just took down) would block forever
	stop := context.AfterFunc(ctx, resp.Close)
	defer stop()
	if stdin != nil {
		if _, err := resp.Conn.Write(stdin); err != nil {
			return nil, err
		}
		if err := resp.CloseWrite(); err != nil {
			return nil, err
		}
	}
	var stdout, stderr bytes.Buffer
	if _, err := stdcopy.StdCopy(&stdout, &stderr, resp.Reader); err != nil {
		return nil, err
	}
	inspect, err := cli.ContainerExecInspect(ctx, exec.ID)
	if err != nil {
		return nil, err
	}
	if inspect.ExitCode != 0 {
		msg := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(stderr.String()), "docktrine-wg: "))
		if msg == "" {
			msg = fmt.Sprintf("exit code %d", inspect.ExitCode)
		}
		return stdout.Bytes(), &AgentError{Command: args[0], Message: msg}
	}
	return stdout.Bytes(), nil
}

// pull fetches the image unless it's already there, so a locally built
// image works too.
func (r *dockerRuntime) pull(ctx context.Context, cli *client.Client) error {
	if _, _, err := cli.ImageInspectWithRaw(ctx, r.opts.Image); err == nil {
		return nil
	}
	reader, err := cli.ImagePull(ctx, r.opts.Image, image.PullOptions{})
	if err != nil {
		return fmt.Errorf("pulling %s: %w", r.opts.Image, err)
	}
	defer reader.Close()
	dec := json.NewDecoder(reader)
	for {
		var msg struct {
			Error string `json:"error"`
		}
		if err := dec.Decode(&msg); err == io.EOF {
			return nil
		} else if err != nil {
			return fmt.Errorf("pulling %s: %w", r.opts.Image, err)
		}
		if msg.Error != "" {
			return fmt.Errorf("pulling %s: %s", r.opts.Image, msg.Error)
		}
	}
}
