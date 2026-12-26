package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/limits"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/client"
	"github.com/gofiber/fiber/v2"
)

type DockerClient struct {
	db *database.DB
}

func NewDockerClient(db *database.DB) *DockerClient {
	return &DockerClient{
		db: db,
	}
}

func (d *DockerClient) newClient(serverName string) (*client.Client, error) {
	server, err := d.db.ResolveServer(serverName)
	if err != nil {
		return nil, err
	}
	return Connect(server, client.WithTimeout(15*time.Second))
}

// CheckHost refuses a Docker host that new nodes shouldn't use. Docktrine
// speaks plain HTTP over tcp://, so a Docker that answers it takes orders
// from anyone who reaches the port, and whoever does is root on the node.
// That leaves addresses that don't cross a network: this machine, and
// another container's name (a socket proxy next to Docktrine).
func CheckHost(host string) error {
	u, err := url.Parse(host)
	if err != nil {
		return fmt.Errorf("invalid host %q", host)
	}
	switch u.Scheme {
	case "unix", "ssh":
		return nil
	case "tcp":
		name := u.Hostname()
		ip := net.ParseIP(name)
		if name == "host.docker.internal" || (ip != nil && ip.IsLoopback()) || (ip == nil && name != "" && !strings.Contains(name, ".")) {
			return nil
		}
		return fmt.Errorf("Docker over tcp:// has no password: anyone who reaches %s is root there. Use ssh://user@%s, and close that port", u.Host, name)
	}
	return fmt.Errorf("a node's host starts with ssh:// or unix://")
}

// Connect opens a Docker API client for a server. Hosts may be unix://,
// tcp:// or ssh://user@host[:port] (which needs docker on the remote side).
func Connect(server *database.Server, opts ...client.Opt) (*client.Client, error) {
	base := []client.Opt{client.WithAPIVersionNegotiation()}

	if strings.HasPrefix(server.Host, "ssh://") {
		dialer, err := sshDialer(server.Host)
		if err != nil {
			return nil, err
		}
		base = append(base,
			client.WithHost("http://docker.ssh"),
			client.WithDialContext(dialer))
	} else {
		base = append(base, client.WithHost(server.Host))
	}

	return client.NewClientWithOpts(append(base, opts...)...)
}

func (d *DockerClient) ListContainers(serverName string) ([]fiber.Map, error) {
	cli, err := d.newClient(serverName)
	if err != nil {
		return nil, err
	}
	defer cli.Close()

	containers, err := cli.ContainerList(context.Background(), container.ListOptions{
		All: true,
	})
	if err != nil {
		return nil, err
	}

	var containerDetails []fiber.Map
	for _, c := range containers {
		inspect, err := cli.ContainerInspect(context.Background(), c.ID)
		if err != nil {
			continue
		}

		// image is the reference it was started from, e.g. postgres:16;
		// inspect only has the digest
		containerDetails = append(containerDetails, fiber.Map{
			"id":      inspect.ID,
			"name":    inspect.Name,
			"image":   c.Image,
			"state":   inspect.State,
			"created": inspect.Created,
			"status":  inspect.State.Status,
			"ports":   c.Ports,
			"labels":  inspect.Config.Labels,
			// A climbing count is a crash loop
			"restarts": inspect.RestartCount,
		})
	}

	return containerDetails, nil
}

func (d *DockerClient) RestartContainer(containerID string, serverName string, pullLatest bool) error {
	cli, err := d.newClient(serverName)
	if err != nil {
		return err
	}
	defer cli.Close()

	if pullLatest {
		inspect, err := cli.ContainerInspect(context.Background(), containerID)
		if err != nil {
			return err
		}

		if err := cli.ContainerStop(context.Background(), containerID, container.StopOptions{}); err != nil {
			return err
		}

		if err := cli.ContainerRemove(context.Background(), containerID, container.RemoveOptions{
			RemoveVolumes: false,
			Force:         true,
		}); err != nil {
			return err
		}

		imageName := inspect.Config.Image
		if len(imageName) > 0 && !containsImageTag(imageName) {
			imageName = imageName + ":latest"
		}

		reader, err := cli.ImagePull(context.Background(), imageName, image.PullOptions{
			All:          false,
			RegistryAuth: "",
		})
		if err != nil {
			return err
		}

		inspect.Config.Image = normalizeImageName(imageName)

		defer reader.Close()
		io.Copy(io.Discard, reader)

		createResp, err := cli.ContainerCreate(context.Background(),
			inspect.Config,
			limits.Elsewhere(inspect.HostConfig, "it's the same container again, with the limits it had"),
			nil,
			nil,
			inspect.Name,
		)
		if err != nil {
			return err
		}

		return cli.ContainerStart(context.Background(), createResp.ID, container.StartOptions{})
	}

	return cli.ContainerRestart(context.Background(), containerID, container.StopOptions{})
}

func (d *DockerClient) StartContainer(containerID string, serverName string) error {
	cli, err := d.newClient(serverName)
	if err != nil {
		return err
	}
	defer cli.Close()

	return cli.ContainerStart(context.Background(), containerID, container.StartOptions{})
}

func (d *DockerClient) StopContainer(containerID string, serverName string) error {
	cli, err := d.newClient(serverName)
	if err != nil {
		return err
	}
	defer cli.Close()

	return cli.ContainerStop(context.Background(), containerID, container.StopOptions{})
}

func (d *DockerClient) GetContainer(containerID string, serverName string) (fiber.Map, error) {
	cli, err := d.newClient(serverName)
	if err != nil {
		return nil, err
	}
	defer cli.Close()

	inspect, err := cli.ContainerInspect(context.Background(), containerID)
	if err != nil {
		return nil, err
	}

	return fiber.Map{
		"id":      inspect.ID,
		"name":    inspect.Name,
		"image":   inspect.Image,
		"state":   inspect.State,
		"created": inspect.Created,
		"status":  inspect.State.Status,
	}, nil
}

// ContainerLabels returns a container's full ID and its labels; the ID or
// name given may be short.
func (d *DockerClient) ContainerLabels(containerID string, serverName string) (string, map[string]string, error) {
	cli, err := d.newClient(serverName)
	if err != nil {
		return "", nil, err
	}
	defer cli.Close()

	inspect, err := cli.ContainerInspect(context.Background(), containerID)
	if err != nil {
		return "", nil, err
	}
	if inspect.Config == nil {
		return inspect.ID, map[string]string{}, nil
	}
	return inspect.ID, inspect.Config.Labels, nil
}

func (d *DockerClient) CreateContainer(serverName string, config *container.Config, hostConfig *container.HostConfig, name string) error {
	ctx := context.Background()
	cli, err := d.newClient(serverName)
	if err != nil {
		return err
	}
	defer cli.Close()

	reader, err := cli.ImagePull(ctx, config.Image, image.PullOptions{})
	if err != nil {
		return err
	}
	// The pull is done once its progress is read, which is also where it
	// says that it failed
	err = readPull(reader)
	reader.Close()
	if err != nil {
		return fmt.Errorf("pulling %s: %w", config.Image, err)
	}

	resp, err := cli.ContainerCreate(
		ctx,
		config,
		limits.Elsewhere(hostConfig, "the caller, with deploy.ApplyDefaultSecurity"),
		nil,
		nil,
		name,
	)
	if err != nil {
		return err
	}

	// Its image's labels are the container's too: they mustn't route another
	// app's hostname here, or make it pass for one of its containers
	created, err := cli.ContainerInspect(ctx, resp.ID)
	if err == nil && created.Config != nil {
		if bad := ReservedLabels(created.Config.Labels, nil); len(bad) > 0 {
			err = fmt.Errorf("the image %s sets the labels %s, which only Docktrine may", config.Image, strings.Join(bad, ", "))
		}
	}
	if err != nil {
		cli.ContainerRemove(ctx, resp.ID, container.RemoveOptions{Force: true})
		return err
	}

	return cli.ContainerStart(ctx, resp.ID, container.StartOptions{})
}

// readPull reads a pull's progress to its end, and returns the error in it.
func readPull(r io.Reader) error {
	decoder := json.NewDecoder(r)
	for {
		var msg struct {
			Error string `json:"error"`
		}
		if err := decoder.Decode(&msg); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if msg.Error != "" {
			return errors.New(msg.Error)
		}
	}
}

func normalizeImageName(imageName string) string {
	if imageName == "" || !strings.Contains(imageName, ":") {
		return imageName
	}

	lastIndex := strings.LastIndex(imageName, ":")
	portionBeforeColon := imageName[:lastIndex]
	if !strings.Contains(portionBeforeColon, "/") {
		return portionBeforeColon
	}

	parts := strings.Split(imageName, "/")
	lastPart := parts[len(parts)-1]
	if strings.Contains(lastPart, ":") {
		parts[len(parts)-1] = strings.Split(lastPart, ":")[0]
		return strings.Join(parts, "/")
	}

	return imageName
}

func containsImageTag(imageName string) bool {
	for i := len(imageName) - 1; i >= 0; i-- {
		if imageName[i] == ':' {
			return true
		}
		if imageName[i] == '/' {
			return false
		}
	}
	return false
}
