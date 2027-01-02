package deploy

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/events"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/client"
)

// What docktrine.yaml's resources: does on deploy, and how much of it the
// containers use. Design: docs/manifest.md, "Memory and CPU".

// applyResources limits a container's memory and CPU. Swap is left to
// Docker, which allows as much again as the memory where the node has any.
func applyResources(r manifest.Resources, host *container.HostConfig) {
	host.Memory, host.NanoCPUs = r.MemoryBytes(), r.NanoCPUs()
}

// limitStack puts the limits of a stack's services into it as compose
// resolved it, in place of the file's own. Services that aren't named keep
// what the file says.
func (t target) limitStack(doc, written map[string]any, log printer) error {
	if t.spec.Resources == nil {
		return nil
	}
	services, _ := doc["services"].(map[string]any)
	for _, name := range t.spec.Resources.ServiceNames() {
		if services[name] == nil && written[name] == nil {
			return fmt.Errorf("resources.services: %q is not a service in the compose file", name)
		}
		svc, _ := services[name].(map[string]any)
		if svc == nil {
			// One of compose's own profiles: that's off
			continue
		}
		if err := limitService(svc, t.spec.Resources.Services[name]); err != nil {
			return fmt.Errorf("resources.services.%s: %w", name, err)
		}
	}
	log.Printf("Limits: %s", t.spec.Resources.Describe())
	return nil
}

// limitService sets a limit in both places compose takes it, where the file
// has both: it refuses two that differ.
func limitService(svc map[string]any, r manifest.Resources) error {
	limits := stackLimits(svc)
	if r.Memory != "" {
		memory := r.MemoryBytes()
		// Docker refuses these only when the old container is gone already
		for _, v := range []any{svc["mem_reservation"], stackReservations(svc)["memory"]} {
			if n, ok := parseBytes(v); ok && n > memory {
				return fmt.Errorf("the compose file reserves %s of memory for it, more than the limit of %s", manifest.FormatSize(n), r.Memory)
			}
		}
		svc["mem_limit"] = fmt.Sprint(memory)
		if limits != nil {
			limits["memory"] = fmt.Sprint(memory)
		}
		// Memory and swap together, which was for the file's own limit; -1
		// is no limit on swap
		if n, ok := parseBytes(svc["memswap_limit"]); ok && n >= 0 && n < memory {
			delete(svc, "memswap_limit")
		}
	}
	if r.CPUs != 0 {
		if n, ok := parseNumber(stackReservations(svc)["cpus"]); ok && n > r.CPUs {
			return fmt.Errorf("the compose file reserves %s CPUs for it, more than the limit of %s", trimFloat(n), trimFloat(r.CPUs))
		}
		svc["cpus"] = r.CPUs
		if limits != nil {
			limits["cpus"] = trimFloat(r.CPUs)
		}
		// The same limit in other words, which Docker refuses beside it
		delete(svc, "cpu_quota")
		delete(svc, "cpu_period")
	}
	return nil
}

func stackReservations(svc map[string]any) map[string]any {
	deploy, _ := svc["deploy"].(map[string]any)
	resources, _ := deploy["resources"].(map[string]any)
	reservations, _ := resources["reservations"].(map[string]any)
	return reservations
}

// fileLimits are the limits a compose file gives a service, 0 where it has
// none or they're variables.
func fileLimits(svc map[string]any) (memory int64, cpus float64) {
	limits := stackLimits(svc)
	for _, v := range []any{svc["mem_limit"], limits["memory"]} {
		if n, ok := parseBytes(v); ok && n > 0 {
			memory = n
		}
	}
	for _, v := range []any{svc["cpus"], limits["cpus"]} {
		if n, ok := parseNumber(v); ok && n > 0 {
			cpus = n
		}
	}
	// The same in other words
	if quota, ok := parseNumber(svc["cpu_quota"]); cpus == 0 && ok && quota > 0 {
		period, _ := parseNumber(svc["cpu_period"])
		cpus = quotaCPUs(int64(quota), int64(period))
	}
	return memory, cpus
}

func quotaCPUs(quota, period int64) float64 {
	if period <= 0 {
		// The kernel's own
		period = 100000
	}
	return float64(quota) / float64(period)
}

// namedLimits are the limits of resources: with what each is for, "" for an
// app of one container.
func namedLimits(r *manifest.Resources, each func(service string, r manifest.Resources)) {
	if r == nil {
		return
	}
	if len(r.Services) == 0 {
		each("", *r)
		return
	}
	for _, name := range r.ServiceNames() {
		each(name, r.Services[name])
	}
}

// overNode says which limits are more than a node has. Docker refuses too
// many CPUs, but takes any amount of memory.
func overNode(r *manifest.Resources, cpus int, memory int64) (refused, pointless []string) {
	namedLimits(r, func(service string, r manifest.Resources) {
		if service != "" {
			service = " for " + service
		}
		if r.CPUs > float64(cpus) {
			refused = append(refused, trimFloat(r.CPUs)+" CPUs"+service)
		}
		if r.MemoryBytes() > memory {
			pointless = append(pointless, r.Memory+service)
		}
	})
	return refused, pointless
}

// onlyServices leaves out the limits of a stack's services that don't run.
func onlyServices(r *manifest.Resources, runs func(name string) bool) *manifest.Resources {
	if r == nil || len(r.Services) == 0 {
		return r
	}
	out := manifest.Resources{Services: map[string]manifest.Resources{}}
	for name, own := range r.Services {
		if runs(name) {
			out.Services[name] = own
		}
	}
	if len(out.Services) == 0 {
		return nil
	}
	return &out
}

// stackResources are the limits of the services in a stack as compose
// resolved it, which has none of the profiles that are off.
func stackResources(r *manifest.Resources, doc map[string]any) *manifest.Resources {
	services, _ := doc["services"].(map[string]any)
	return onlyServices(r, func(name string) bool { return services[name] != nil })
}

// profileOn says whether compose starts a service with these profiles, by
// the stack's COMPOSE_PROFILES.
func profileOn(profiles []string, chosen string) bool {
	if len(profiles) == 0 {
		return true
	}
	for _, c := range strings.Split(chosen, ",") {
		if c = strings.TrimSpace(c); c == "*" || slices.Contains(profiles, c) {
			return true
		}
	}
	return false
}

// checkNodeCPUs refuses limits the node's Docker would, before anything
// that runs is stopped.
func checkNodeCPUs(ctx context.Context, cli *client.Client, node string, r *manifest.Resources, log printer) error {
	if r == nil {
		return nil
	}
	info, err := cli.Info(ctx)
	if err != nil {
		return err
	}
	refused, pointless := overNode(r, info.NCPU, info.MemTotal)
	if len(refused) > 0 {
		return fmt.Errorf("resources: %s is more than %s has: %d %s", strings.Join(refused, ", "), node, info.NCPU, plural(info.NCPU, "CPU", "CPUs"))
	}
	if len(pointless) > 0 {
		log.Printf("Note: a memory limit of %s is more than %s has, so it limits nothing there", strings.Join(pointless, ", "), node)
	}
	return nil
}

func checkServerCPUs(ctx context.Context, server *database.Server, r *manifest.Resources) error {
	cli, err := connect(server)
	if err != nil {
		return err
	}
	defer cli.Close()
	// Notes come with each replica
	return checkNodeCPUs(ctx, cli, server.Name, r, quiet{})
}

// limitsCheck is the preflight's look at resources:, nil without any.
func limitsCheck(req PreflightRequest, node string, cpus, memMB int) *Check {
	resources := onlyServices(req.Resources, func(name string) bool {
		return profileOn(req.Profiles[name], req.Variables["COMPOSE_PROFILES"])
	})
	if resources == nil {
		return nil
	}
	refused, pointless := overNode(resources, cpus, int64(memMB+1)<<20)
	switch {
	case len(refused) > 0:
		return &Check{ID: "limits", Status: CheckFailed, Title: "A CPU limit is more than the node has",
			Detail: fmt.Sprintf("%s, and %s has %d. Docker refuses that.", strings.Join(refused, ", "), node, cpus)}
	case len(pointless) > 0:
		return &Check{ID: "limits", Status: CheckWarning, Title: "A memory limit is more than the node has",
			Detail: fmt.Sprintf("%s, and %s has %s, so it limits nothing.", strings.Join(pointless, ", "), node, formatMemory(memMB))}
	}
	if req.Requirements != nil && len(resources.Services) == 0 {
		need, limit := req.Requirements.Applicable(req.Variables).MemoryMB, resources.MemoryBytes()
		if limit > 0 && limit < int64(need)<<20 {
			return &Check{ID: "limits", Status: CheckWarning, Title: "The memory limit is less than it needs",
				Detail: fmt.Sprintf("It needs %s and may use %s. Out of memory, it's killed and starts again.", formatMemory(need), resources.Memory)}
		}
	}
	return &Check{ID: "limits", Status: CheckOK, Title: "The limits fit the node", Detail: "At most " + resources.Describe() + "."}
}

// hadOOM says whether the kernel killed something in a container for its
// memory. State.OOMKilled only tells until it's started again, which Docker
// does at once.
func hadOOM(ctx context.Context, cli *client.Client, in container.InspectResponse) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// Until now, or it would go on listening. Now by the node's clock, as its
	// start is: Docker refuses an end before the start
	info, err := cli.Info(ctx)
	if err != nil {
		return false
	}
	now, err := time.Parse(time.RFC3339Nano, info.SystemTime)
	if err != nil {
		return false
	}
	messages, errs := cli.Events(ctx, events.ListOptions{Since: in.Created, Until: strconv.FormatInt(now.Unix()+1, 10),
		Filters: filters.NewArgs(filters.Arg("container", in.ID), filters.Arg("event", "oom"))})
	select {
	case <-messages:
		return true
	case <-errs:
		return false
	}
}

// outOfMemory is why a new container that was killed for its memory failed.
func outOfMemory(host *container.HostConfig) error {
	if host == nil || host.Memory == 0 {
		return fmt.Errorf("container was killed: the node ran out of memory")
	}
	return fmt.Errorf("container was killed: it used more than its memory limit of %s (resources.memory)", manifest.FormatSize(host.Memory))
}

// ContainerUse is how much memory and CPU a container may use, and uses.
type ContainerUse struct {
	ID      string `json:"id"`
	Service string `json:"service,omitempty"`
	// 0 for no limit
	MemoryLimit int64   `json:"memory_limit_bytes"`
	CPULimit    float64 `json:"cpu_limit"`
	// Left out when it isn't running, or couldn't be measured
	Memory *int64 `json:"memory_bytes,omitempty"`
	// CPUs' worth of time over the last second: 0.5 is half of one
	CPUs *float64 `json:"cpus,omitempty"`
}

// Use measures what Containers lists. It takes a second or two: CPU use is
// the difference between two readings.
func (d *Deployer) Use(ctx context.Context, env *database.Environment) ([]ContainerUse, error) {
	server, err := d.db.ResolveServer(env.Server)
	if err != nil {
		return nil, err
	}
	cli, err := connect(server)
	if err != nil {
		return nil, err
	}
	defer cli.Close()
	containers, err := listWorkload(ctx, cli, workloadOf(env))
	if err != nil {
		return nil, err
	}

	found := make([]*ContainerUse, len(containers))
	slots := make(chan struct{}, 32)
	var wg sync.WaitGroup
	for i, c := range containers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			in, err := cli.ContainerInspect(ctx, c.ID)
			if err != nil || in.ContainerJSONBase == nil {
				// Gone since it was listed
				return
			}
			u := &ContainerUse{ID: c.ID[:12], Service: c.Labels["com.docker.compose.service"]}
			if in.HostConfig != nil {
				u.MemoryLimit, u.CPULimit = in.HostConfig.Memory, cpuLimit(in.HostConfig)
			}
			if c.State == "running" {
				measure(ctx, cli, c.ID, u)
			}
			found[i] = u
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("measuring %s/%s: %w", env.App, env.Name, err)
	}
	out := []ContainerUse{}
	for _, u := range found {
		if u != nil {
			out = append(out, *u)
		}
	}
	return out, nil
}

func cpuLimit(host *container.HostConfig) float64 {
	if host.NanoCPUs > 0 {
		return float64(host.NanoCPUs) / 1e9
	}
	if host.CPUQuota > 0 {
		return quotaCPUs(host.CPUQuota, host.CPUPeriod)
	}
	return 0
}

func measure(ctx context.Context, cli *client.Client, id string, u *ContainerUse) {
	res, err := cli.ContainerStats(ctx, id, false)
	if err != nil {
		return
	}
	defer res.Body.Close()
	var s container.StatsResponse
	if json.NewDecoder(res.Body).Decode(&s) != nil {
		return
	}
	readStats(s, u)
}

// readStats takes what docker stats shows from s.
func readStats(s container.StatsResponse, u *ContainerUse) {
	// A container that just stopped has empty ones
	if s.MemoryStats.Usage > 0 {
		used := s.MemoryStats.Usage
		// Files the kernel keeps in memory until something needs the room;
		// the second name is cgroup v1's
		for _, name := range []string{"inactive_file", "total_inactive_file"} {
			if cache, ok := s.MemoryStats.Stats[name]; ok && cache < used {
				used -= cache
				break
			}
		}
		n := int64(used)
		u.Memory = &n
	}
	now, before := s.CPUStats, s.PreCPUStats
	online := float64(now.OnlineCPUs)
	if online == 0 {
		online = float64(len(now.CPUUsage.PercpuUsage))
	}
	if before.SystemUsage > 0 && now.SystemUsage > before.SystemUsage && now.CPUUsage.TotalUsage >= before.CPUUsage.TotalUsage && online > 0 {
		cpus := float64(now.CPUUsage.TotalUsage-before.CPUUsage.TotalUsage) / float64(now.SystemUsage-before.SystemUsage) * online
		u.CPUs = &cpus
	}
}
