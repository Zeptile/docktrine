package portainer

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/system"
	"github.com/docker/docker/api/types/volume"
)

// Inventory is everything an import reads from a Portainer instance.
type Inventory struct {
	URL        string
	Version    string
	InstanceID string
	Endpoints  []*EndpointInventory
	Registries []Registry
	// How many users and teams Portainer has; -1 when unknown
	Users, Teams int
}

// EndpointInventory is what runs on one of Portainer's environments.
type EndpointInventory struct {
	Endpoint Endpoint
	// Docker's own description of the engine; nil when it couldn't be read
	Info *system.Info
	// Why the engine couldn't be read
	Error      string
	Stacks     []StackInventory
	Containers []types.ContainerJSON
	Volumes    []*volume.Volume
	// Images of the containers that aren't in a stack, by ID
	Images map[string]types.ImageInspect
}

type StackInventory struct {
	Stack Stack
	// The compose file, or why it couldn't be read
	File      string
	FileError string
}

// Read reads the whole inventory. An endpoint that can't be read is kept,
// with its error, rather than failing the whole read.
func Read(ctx context.Context, c *Client) (*Inventory, error) {
	status, err := c.Status(ctx)
	if err != nil {
		return nil, err
	}
	inv := &Inventory{URL: c.URL(), Version: status.Version, InstanceID: status.InstanceID, Users: -1, Teams: -1}

	endpoints, err := c.Endpoints(ctx)
	if err != nil {
		return nil, err
	}
	stacks, err := c.Stacks(ctx)
	if err != nil {
		return nil, err
	}
	sort.Slice(endpoints, func(i, j int) bool { return endpoints[i].ID < endpoints[j].ID })
	sort.Slice(stacks, func(i, j int) bool { return stacks[i].ID < stacks[j].ID })

	// Endpoints are read side by side: one Edge agent that doesn't answer
	// shouldn't hold up the others for its whole timeout
	inv.Endpoints = make([]*EndpointInventory, len(endpoints))
	var wg sync.WaitGroup
	for i, e := range endpoints {
		ei := &EndpointInventory{Endpoint: e, Images: map[string]types.ImageInspect{}}
		inv.Endpoints[i] = ei
		for _, s := range stacks {
			if s.EndpointID == e.ID {
				ei.Stacks = append(ei.Stacks, StackInventory{Stack: s})
			}
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			readEndpoint(ctx, c, ei)
		}()
	}
	wg.Wait()

	// The rest is only reported, so it may fail
	if regs, err := c.Registries(ctx); err == nil {
		inv.Registries = regs
	}
	if n, err := c.Count(ctx, "/api/users"); err == nil {
		inv.Users = n
	}
	if n, err := c.Count(ctx, "/api/teams"); err == nil {
		inv.Teams = n
	}
	return inv, nil
}

func readEndpoint(ctx context.Context, c *Client, ei *EndpointInventory) {
	for i := range ei.Stacks {
		s := &ei.Stacks[i]
		if s.Stack.Type != StackCompose {
			continue
		}
		file, err := c.StackFile(ctx, s.Stack.ID)
		if err != nil {
			s.FileError = err.Error()
		} else {
			s.File = file
		}
	}
	if !ei.Endpoint.IsDocker() {
		return
	}

	id := ei.Endpoint.ID
	var info system.Info
	if err := c.Docker(ctx, id, "/info", nil, &info); err != nil {
		ei.Error = fmt.Sprintf("Portainer couldn't reach its Docker engine: %v", err)
		return
	}
	ei.Info = &info

	var list []types.Container
	if err := c.Docker(ctx, id, "/containers/json", url.Values{"all": {"1"}}, &list); err != nil {
		ei.Error = fmt.Sprintf("listing containers: %v", err)
		return
	}
	for _, item := range list {
		var inspect types.ContainerJSON
		if err := c.Docker(ctx, id, "/containers/"+item.ID+"/json", nil, &inspect); err != nil {
			ei.Error = fmt.Sprintf("reading container %s: %v", strings.TrimPrefix(firstName(item.Names), "/"), err)
			return
		}
		ei.Containers = append(ei.Containers, inspect)
	}
	sort.Slice(ei.Containers, func(i, j int) bool { return ei.Containers[i].Name < ei.Containers[j].Name })

	var volumes volume.ListResponse
	if err := c.Docker(ctx, id, "/volumes", nil, &volumes); err != nil {
		ei.Error = fmt.Sprintf("listing volumes: %v", err)
		return
	}
	ei.Volumes = volumes.Volumes

	// Images tell a container's own settings from its image's defaults
	for _, ct := range ei.Containers {
		if ct.Config == nil || ct.Config.Labels["com.docker.compose.project"] != "" || ct.Image == "" {
			continue
		}
		if _, ok := ei.Images[ct.Image]; ok {
			continue
		}
		var img types.ImageInspect
		if err := c.Docker(ctx, id, "/images/"+url.PathEscape(ct.Image)+"/json", nil, &img); err == nil {
			ei.Images[ct.Image] = img
		}
	}
}

func firstName(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return names[0]
}
