package deploy

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
)

// The ingress learns about containers through a filter in front of Docker's
// socket: `docktrine-wg socket` (wg/socket.go), in a container of its own
// that shares one volume with the ingress. Design:
// docs/plans/container-security.md, "The ingress and Docker".

const (
	// SocketContainer runs the filter
	SocketContainer = "docktrine-socket"
	socketVolume    = "docktrine-socket"
	// Where the volume is in both containers, and the agent's default. The
	// directory is mounted, not the socket: that's a new file each time the
	// filter starts
	socketDir  = "/run/docktrine-socket"
	socketPath = socketDir + "/docker.sock"

	dockerSocketPath = "/var/run/docker.sock"
)

// How long a new filter has to answer
var socketWait = 20 * time.Second

// How a node's ingress reaches Docker (IngressState.Socket)
const (
	// Through the filter, which is running
	SocketFiltered = "filtered"
	// Docker's own socket: from before the filter, until it's installed again
	SocketDirect = "direct"
	// Through the filter, which isn't running: known routes keep working,
	// new containers get none
	SocketStopped = "stopped"
	SocketUnknown = "unknown"
)

// IngressState is a node's ingress as it is now.
type IngressState struct {
	// The container's state, "not installed" or "unknown"
	Status string
	// How it reaches Docker; "" when it isn't installed
	Socket string
	// How it's published, to install it again the same way
	Binding IngressBinding
}

// InspectIngress reads the state of the node's ingress and of its filter.
func InspectIngress(ctx context.Context, cli *client.Client) IngressState {
	c, err := cli.ContainerInspect(ctx, IngressContainer)
	if errdefs.IsNotFound(err) {
		return IngressState{Status: "not installed"}
	}
	if err != nil || c.ContainerJSONBase == nil || c.State == nil {
		return IngressState{Status: "unknown", Socket: SocketUnknown}
	}
	s := IngressState{Status: c.State.Status, Binding: ingressBinding(c), Socket: ingressSocket(c)}
	if s.Socket == SocketFiltered {
		f, err := cli.ContainerInspect(ctx, SocketContainer)
		switch {
		case errdefs.IsNotFound(err):
			s.Socket = SocketStopped
		case err != nil:
			s.Socket = SocketUnknown
		case f.State == nil || !f.State.Running || f.State.Restarting:
			s.Socket = SocketStopped
		}
	}
	return s
}

// ingressSocket tells from the ingress's mounts how it reaches Docker.
func ingressSocket(c types.ContainerJSON) string {
	how := SocketUnknown
	for _, m := range c.Mounts {
		if path.Base(m.Source) == "docker.sock" || path.Base(m.Destination) == "docker.sock" {
			return SocketDirect
		}
		if m.Type == mount.TypeVolume && m.Name == socketVolume {
			how = SocketFiltered
		}
	}
	return how
}

// ensureAgentImage gets the agent's image onto the node, when it isn't
// there already.
func ensureAgentImage(ctx context.Context, cli *client.Client, image string) error {
	if image == "" {
		return errors.New("no image is set for the ingress's Docker socket filter")
	}
	if _, _, err := cli.ImageInspectWithRaw(ctx, image); err == nil {
		return nil
	}
	if err := pullImage(ctx, cli, image, ""); err != nil {
		return fmt.Errorf("pulling %s: %w", image, err)
	}
	return nil
}

// replaceSocketFilter starts a new filter in place of the node's, if it has
// one, and waits until it answers. If it doesn't, the old one is put back.
// Meanwhile a running ingress keeps the routes it has.
func replaceSocketFilter(ctx context.Context, cli *client.Client, image string) error {
	if err := ensureAgentImage(ctx, cli, image); err != nil {
		return err
	}
	if _, err := cli.VolumeCreate(ctx, volume.CreateOptions{
		Name: socketVolume, Labels: map[string]string{LabelRole: "socket"},
	}); err != nil {
		return err
	}

	const old = SocketContainer + "-old"
	if _, err := cli.ContainerInspect(ctx, SocketContainer); err == nil {
		// What an interrupted replacement may have left
		if err := removeIfThere(ctx, cli, old); err != nil {
			return err
		}
		if err := cli.ContainerRename(ctx, SocketContainer, old); err != nil {
			return fmt.Errorf("setting the old %s aside: %w", SocketContainer, err)
		}
	} else if !errdefs.IsNotFound(err) {
		return err
	}
	err := cli.ContainerStop(ctx, old, container.StopOptions{})
	hadOld := !errdefs.IsNotFound(err)
	if err == nil || !hadOld {
		err = startSocketFilter(ctx, cli, image)
	}
	if err == nil {
		return removeIfThere(ctx, cli, old)
	}

	// Also when ctx ran out
	undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	err = fmt.Errorf("%s: %w", SocketContainer, err)
	if e := removeIfThere(undo, cli, SocketContainer); e != nil {
		return errors.Join(err, e)
	}
	if hadOld {
		if e := cli.ContainerRename(undo, old, SocketContainer); e != nil {
			return errors.Join(err, fmt.Errorf("putting the old one back: %w", e))
		}
		if e := cli.ContainerStart(undo, SocketContainer, container.StartOptions{}); e != nil {
			return errors.Join(err, fmt.Errorf("starting the old one again: %w", e))
		}
	}
	return err
}

func startSocketFilter(ctx context.Context, cli *client.Client, image string) error {
	pids := int64(100)
	created, err := cli.ContainerCreate(ctx, &container.Config{
		Image:  image,
		Cmd:    []string{"socket"},
		Labels: map[string]string{LabelRole: "socket"},
	}, &container.HostConfig{
		NetworkMode:    "none",
		CapDrop:        []string{"ALL"},
		SecurityOpt:    []string{"no-new-privileges"},
		ReadonlyRootfs: true,
		Resources:      container.Resources{PidsLimit: &pids},
		RestartPolicy:  container.RestartPolicy{Name: container.RestartPolicyUnlessStopped},
		Binds: []string{
			dockerSocketPath + ":" + dockerSocketPath + ":ro",
			socketVolume + ":" + socketDir,
		},
		// The image declares a volume for WireGuard's state, which this mode
		// has none of: without this, Docker makes an anonymous one each time
		Tmpfs:     map[string]string{"/var/lib/docktrine-wg": "ro,size=4k"},
		LogConfig: container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "10m", "max-file": "3"}},
	}, nil, nil, SocketContainer)
	if err != nil {
		return err
	}
	if err := cli.ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
		return err
	}

	deadline := time.Now().Add(socketWait)
	for {
		_, errOut, code, err := execOutput(ctx, cli, created.ID, "docktrine-wg", "socket", "check")
		if err == nil && code == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			if err == nil {
				err = errors.New(strings.TrimSpace(errOut))
			}
			return fmt.Errorf("%s doesn't answer as a socket filter (is it the same version as Docktrine?): %w", image, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// removeIfThere removes a container, if it's there.
func removeIfThere(ctx context.Context, cli *client.Client, name string) error {
	err := cli.ContainerRemove(ctx, name, container.RemoveOptions{Force: true})
	if errdefs.IsNotFound(err) {
		return nil
	}
	return err
}
