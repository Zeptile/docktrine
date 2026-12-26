package imagescan

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/Zeptile/docktrine/internal/limits"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
	"github.com/docker/docker/pkg/stdcopy"
)

// Runner runs one Trivy command and returns files it left behind.
type Runner interface {
	// Run puts what input writes under /scan in a fresh container, runs
	// Trivy with args, and returns the files at outputs (absolute paths,
	// under /scan or the cache). A non-zero exit is an error with Trivy's last
	// words.
	Run(ctx context.Context, args []string, input func(tw *tar.Writer) error, outputs []string) (map[string][]byte, error)
}

// containerName is the one Trivy container: scans run one at a time.
const containerName = "docktrine-trivy"

// dockerRunner runs Trivy as a container on the gateway's Docker, with
// its database in a volume. The image goes in by copy, as an OCI layout,
// so the container needs no registry or credentials. Trivy's databases come
// from mirror.gcr.io: the update's, and the one of Java's packages while it
// lists what's in an image. Looking those up in the database has no network.
type dockerRunner struct {
	opts Options
	cli  *client.Client
}

func (r *dockerRunner) client() (*client.Client, error) {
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

func (r *dockerRunner) Run(ctx context.Context, args []string, input func(tw *tar.Writer) error, outputs []string) (map[string][]byte, error) {
	cli, err := r.client()
	if err != nil {
		return nil, err
	}
	if err := r.pull(ctx, cli); err != nil {
		return nil, err
	}
	// Left over from a scan cut short (a restart)
	if err := cli.ContainerRemove(ctx, containerName, container.RemoveOptions{Force: true, RemoveVolumes: true}); err != nil && !errdefs.IsNotFound(err) {
		return nil, fmt.Errorf("removing the old %s: %w", containerName, err)
	}
	config := &container.Config{
		Image:  r.opts.Image,
		Cmd:    args,
		Labels: map[string]string{"docktrine.role": "trivy"},
	}
	host := &container.HostConfig{
		Mounts: []mount.Mount{
			{Type: mount.TypeVolume, Source: r.opts.CacheVolume, Target: CacheDir},
			// Without a name, so gone with the container: the image, and the
			// layers Trivy unpacks, too large for memory
			{Type: mount.TypeVolume, Target: scanDir},
			{Type: mount.TypeVolume, Target: "/tmp"},
		},
		Resources: container.Resources{
			// The gateway serves traffic first
			NanoCPUs:  int64(r.opts.CPUs * 1e9),
			CPUShares: 256,
		},
		LogConfig: container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "1m", "max-file": "1"}},
	}
	if slices.Contains(args, "--offline-scan") {
		host.NetworkMode = "none"
	}
	created, err := cli.ContainerCreate(ctx, config, limits.Helper(host), nil, nil, containerName)
	if err != nil {
		return nil, fmt.Errorf("creating %s: %w", containerName, err)
	}
	defer func() {
		// Its own context: the scan's may be done
		cli.ContainerRemove(context.Background(), created.ID, container.RemoveOptions{Force: true, RemoveVolumes: true})
	}()

	if input != nil {
		pr, pw := io.Pipe()
		go func() {
			tw := tar.NewWriter(pw)
			err := input(tw)
			if err == nil {
				err = tw.Close()
			}
			pw.CloseWithError(err)
		}()
		err := cli.CopyToContainer(ctx, created.ID, scanDir, pr, container.CopyToContainerOptions{})
		pr.CloseWithError(err)
		if err != nil {
			return nil, fmt.Errorf("copying the image to %s: %w", containerName, err)
		}
	}

	wait, waitErr := cli.ContainerWait(ctx, created.ID, container.WaitConditionNextExit)
	if err := cli.ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
		return nil, fmt.Errorf("starting %s: %w", containerName, err)
	}
	var code int64
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case err := <-waitErr:
		return nil, fmt.Errorf("waiting for %s: %w", containerName, err)
	case res := <-wait:
		code = res.StatusCode
	}
	if code != 0 {
		return nil, fmt.Errorf("trivy %s: exit %d: %s", args[0], code, r.lastWords(ctx, cli, created.ID))
	}

	files := map[string][]byte{}
	for _, path := range outputs {
		data, err := copyFile(ctx, cli, created.ID, path)
		if err != nil {
			return nil, fmt.Errorf("reading %s from %s: %w", path, containerName, err)
		}
		files[path] = data
	}
	return files, nil
}

// lastWords is the end of what Trivy wrote to stderr: why it failed.
func (r *dockerRunner) lastWords(ctx context.Context, cli *client.Client, id string) string {
	logs, err := cli.ContainerLogs(ctx, id, container.LogsOptions{ShowStderr: true, ShowStdout: true, Tail: "5"})
	if err != nil {
		return "no logs"
	}
	defer logs.Close()
	var out bytes.Buffer
	stdcopy.StdCopy(&out, &out, io.LimitReader(logs, 64<<10))
	return strings.TrimSpace(out.String())
}

// copyFile reads one file out of a container, stopped or not.
func copyFile(ctx context.Context, cli *client.Client, id, path string) ([]byte, error) {
	rc, _, err := cli.CopyFromContainer(ctx, id, path)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	tr := tar.NewReader(rc)
	for {
		h, err := tr.Next()
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeReg {
			return io.ReadAll(io.LimitReader(tr, maxOutput))
		}
	}
}

// pull fetches Trivy's image unless it's already there.
func (r *dockerRunner) pull(ctx context.Context, cli *client.Client) error {
	if _, err := cli.ImageInspect(ctx, r.opts.Image); err == nil {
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
