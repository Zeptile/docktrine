package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
)

// dockerRuntime runs the instance as a container on the gateway's Docker,
// like the ingress on a node: Docktrine creates it, upgrades it by
// swapping the container, and Caddy resumes from its data volume.
type dockerRuntime struct {
	opts Options
	cli  *client.Client
}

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
	img, state, err := r.Inspect(ctx)
	if err != nil {
		return false, err
	}
	cli, _ := r.client()
	switch {
	case img == r.opts.Image && state == "running":
		return false, nil
	case img == r.opts.Image:
		// Stopped, or restarting: start it, as it was
		if err := cli.ContainerStart(ctx, r.opts.Container, container.StartOptions{}); err != nil {
			return false, fmt.Errorf("starting %s: %w", r.opts.Container, err)
		}
		return true, nil
	}

	// Missing, or another version: pull before removing the old one, so a
	// failed pull leaves it serving
	if err := r.pull(ctx, cli); err != nil {
		return false, err
	}
	if img != "" {
		if err := cli.ContainerRemove(ctx, r.opts.Container, container.RemoveOptions{Force: true}); err != nil && !errdefs.IsNotFound(err) {
			return false, fmt.Errorf("removing the old %s: %w", r.opts.Container, err)
		}
	}
	config := &container.Config{
		Image:  r.opts.Image,
		Labels: map[string]string{"docktrine.role": "lb"},
	}
	host := &container.HostConfig{
		// Host networking on the gateway: 80 and 443, real client
		// addresses, no NAT hop
		NetworkMode:   container.NetworkMode(r.opts.Network),
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped},
		Mounts: []mount.Mount{
			{Type: mount.TypeVolume, Source: r.opts.DataVolume, Target: "/data"},
			{Type: mount.TypeVolume, Source: r.opts.AdminVolume, Target: "/run/docktrine-lb"},
		},
		LogConfig: container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "10m", "max-file": "3"}},
	}
	created, err := cli.ContainerCreate(ctx, config, host, nil, nil, r.opts.Container)
	if err != nil {
		return false, fmt.Errorf("creating %s: %w", r.opts.Container, err)
	}
	if err := cli.ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
		return false, fmt.Errorf("starting %s: %w", r.opts.Container, err)
	}
	return true, nil
}

func (r *dockerRuntime) Stop(ctx context.Context) (bool, error) {
	_, state, err := r.Inspect(ctx)
	if err != nil || state == "" || state == "exited" || state == "created" || state == "dead" {
		return false, err
	}
	cli, _ := r.client()
	// Stopped, not removed: the volumes and the container stay for the
	// next time it's turned on, and unless-stopped keeps it down after a
	// reboot
	if err := cli.ContainerStop(ctx, r.opts.Container, container.StopOptions{}); err != nil {
		return false, fmt.Errorf("stopping %s: %w", r.opts.Container, err)
	}
	return true, nil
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
	// Errors arrive in the progress stream, which must be drained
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
