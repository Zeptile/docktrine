package deploy

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/docker/go-connections/nat"
)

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
	containers, err := listWorkload(ctx, cli, t.spec.App, t.spec.Environment)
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
