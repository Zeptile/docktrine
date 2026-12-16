package deploy

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
	"github.com/docker/go-connections/nat"
)

// publish is what the container (a compose service: service) publishes:
// publish: (the exposed service's), then the routes' ports.
func (t target) publish(service string) []string {
	return append(slices.Clone(t.spec.Publish), t.appPortMappings(service)...)
}

// appPortMappings are the routes' ports a container (a compose service:
// service) publishes on the node.
func (t target) appPortMappings(service string) []string {
	out := []string{}
	for _, p := range t.appPorts {
		if p.Service == service {
			out = append(out, p.Mapping())
		}
	}
	return out
}

// portBindings turns the spec's published ports into what a container needs.
func portBindings(publish []string) (nat.PortSet, nat.PortMap, []manifest.PortMapping, error) {
	mappings, err := manifest.ParsePublish(publish)
	if err != nil {
		return nil, nil, nil, err
	}
	exposed, bindings := nat.PortSet{}, nat.PortMap{}
	for _, m := range mappings {
		port := nat.Port(fmt.Sprintf("%d/%s", m.Container, m.Protocol))
		exposed[port] = struct{}{}
		bindings[port] = append(bindings[port], nat.PortBinding{HostIP: m.Address, HostPort: strconv.Itoa(m.Host)})
	}
	return exposed, bindings, mappings, nil
}

// holdsAny says whether a container with these bindings needs any of the
// wanted ports of the node.
func holdsAny(bindings nat.PortMap, wanted []manifest.PortMapping) bool {
	for port, hosts := range bindings {
		for _, b := range hosts {
			n, err := strconv.Atoi(b.HostPort)
			if err != nil {
				continue
			}
			held := manifest.PortMapping{Address: b.HostIP, Host: n, Protocol: port.Proto()}
			for _, w := range wanted {
				if w.Overlaps(held) {
					return true
				}
			}
		}
	}
	return false
}

// stopPortHolders stops the environment's older containers that hold ports
// the new one publishes. It returns those it stopped, even on an error.
func stopPortHolders(ctx context.Context, cli *client.Client, t target, wanted []manifest.PortMapping, log *deployLog) ([]string, error) {
	stopped := []string{}
	if len(wanted) == 0 {
		return stopped, nil
	}
	containers, err := listWorkload(ctx, cli, t.workload())
	if err != nil {
		return stopped, err
	}
	for _, c := range containers {
		inspect, err := cli.ContainerInspect(ctx, c.ID)
		if err != nil {
			return stopped, err
		}
		if inspect.State == nil || !(inspect.State.Running || inspect.State.Restarting) ||
			inspect.HostConfig == nil || !holdsAny(inspect.HostConfig.PortBindings, wanted) {
			continue
		}
		log.Printf("Stopping %s first, since it holds a port the new container publishes; it is down until the new one is up",
			strings.TrimPrefix(inspect.Name, "/"))
		timeout := stopGracePeriod
		// Listed before stopping: a stop that errors may still have happened
		stopped = append(stopped, c.ID)
		if err := cli.ContainerStop(ctx, c.ID, container.StopOptions{Timeout: &timeout}); err != nil {
			return stopped, fmt.Errorf("stopping the previous container: %w", err)
		}
	}
	return stopped, nil
}

// stopAdopted stops the containers an image environment took over as they
// ran, before a deploy starts the container that replaces them: both would
// use the same volumes, and two databases on one data directory corrupt it.
// It returns those it stopped, even on an error; skip lists ones already
// stopped. They are removed, volumes kept, once the new one is up.
func stopAdopted(ctx context.Context, cli *client.Client, t target, skip []string, log *deployLog) ([]string, error) {
	stopped := []string{}
	if t.adoption == nil || t.adoption.Kind != "image" {
		return stopped, nil
	}
	for _, id := range t.adoption.Containers {
		if contains(skip, id) {
			continue
		}
		inspect, err := cli.ContainerInspect(ctx, id)
		if errdefs.IsNotFound(err) {
			continue
		}
		if err != nil {
			return stopped, err
		}
		if inspect.State == nil || !(inspect.State.Running || inspect.State.Restarting) {
			continue
		}
		log.Printf("Stopping %s first, the container this environment took over, since the new one uses the same volumes; it is down until the new one is up",
			strings.TrimPrefix(inspect.Name, "/"))
		timeout := stopGracePeriod
		stopped = append(stopped, inspect.ID)
		if err := cli.ContainerStop(ctx, inspect.ID, container.StopOptions{Timeout: &timeout}); err != nil {
			return stopped, fmt.Errorf("stopping %s: %w", strings.TrimPrefix(inspect.Name, "/"), err)
		}
	}
	return stopped, nil
}

// restartContainers brings back containers stopped for a deploy that failed.
func restartContainers(cli *client.Client, ids []string, log *deployLog) {
	// The deploy's own context may be what ran out
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, id := range ids {
		if err := cli.ContainerStart(ctx, id, container.StartOptions{}); err != nil {
			log.Printf("WARNING: couldn't restart the previous container: %v", err)
		} else {
			log.Printf("Restarted the previous container")
		}
	}
}
