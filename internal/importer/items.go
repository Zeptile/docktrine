package importer

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/portainer"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/go-connections/nat"
)

// buildStack maps a compose stack to a compose environment that keeps its
// project name, volumes and directories.
func buildStack(src *itemSource, item *Item, opts Options, refuse func(string, ...any)) {
	st := src.stack.Stack
	switch st.Type {
	case portainer.StackSwarm:
		refuse("It is a Swarm stack. Docktrine runs compose stacks on single nodes, not Swarm services.")
		return
	case portainer.StackKubernetes:
		refuse("It is a Kubernetes stack. Docktrine runs Docker only.")
		return
	}
	if src.stack.FileError != "" {
		refuse("Portainer didn't give its compose file: %s", src.stack.FileError)
		return
	}
	if len(st.AdditionalFiles) > 0 {
		refuse("It is made of several compose files (%s), which Docktrine can't combine yet.", strings.Join(st.AdditionalFiles, ", "))
		return
	}
	if len(src.containers) == 0 {
		refuse("Nothing of it runs (it is stopped in Portainer), so there is nothing to see where its data is. Start it in Portainer first, then analyze again.")
		return
	}
	if st.GitConfig != nil && st.GitConfig.URL != "" {
		item.Warnings = append(item.Warnings, fmt.Sprintf("Portainer deploys it from Git (%s). Docktrine takes over the compose file as it runs now; to follow the repository again, change it to Compose from Git under Configure.", st.GitConfig.URL))
	}
	mounts(src, item)

	// Hostnames by service, from what the containers carry
	byService := map[string][]foundHost{}
	for _, c := range src.containers {
		service := c.Config.Labels["com.docker.compose.service"]
		if hosts := containerHostnames(c); len(hosts) > 0 && len(byService[service]) == 0 {
			byService[service] = hosts
		}
	}
	refs, service, port, hosts := pickHostnames(byService, opts.Hostnames)
	item.Hostnames = refs

	volumes := map[string]bool{}
	for _, v := range src.ep.Volumes {
		if v != nil {
			volumes[v.Name] = true
		}
	}
	rw := composeRewrite{project: st.Name, volumes: volumes, containers: src.containers, stripTraefik: map[string]bool{}}
	if len(hosts) > 0 {
		rw.stripTraefik[service] = true
	}
	res := rw.rewrite(src.stack.File)
	for _, reason := range res.refusals {
		refuse("%s", reason)
	}
	item.Changes = append(item.Changes, res.changes...)
	item.Warnings = append(item.Warnings, res.warnings...)

	// Every named volume a container mounts must be one pinned in the file,
	// or one compose names after the project; anything else would be a
	// volume the file doesn't declare as it is
	for _, v := range item.Volumes {
		if v.Anonymous {
			item.Warnings = append(item.Warnings, fmt.Sprintf("%s keeps data at %s in an anonymous volume. Compose keeps it when it recreates the container, but backups can't hold it and destroying the environment leaves it behind. Give it a named volume when you can.",
				strings.Join(v.Containers, ", "), strings.Join(v.Targets, ", ")))
			continue
		}
		if !contains(res.pinned, v.Name) && !strings.HasPrefix(v.Name, st.Name+"_") {
			item.Warnings = append(item.Warnings, fmt.Sprintf("The volume %s is mounted, but the compose file doesn't declare it by that name; it is used the way the file says, as before.", v.Name))
		}
	}

	vars := map[string]string{}
	for _, e := range st.Env {
		vars[e.Name] = e.Value
	}
	plain, secretKeys := splitEnv(item, vars, opts.SecretKeys)
	spec := &manifest.Spec{
		App:         item.App,
		Environment: item.Environment,
		Node:        item.Server,
		Compose:     res.content,
		Env:         plain,
		Secrets:     secretKeys,
		Hostnames:   hosts,
		Origin:      manifest.OriginUI,
	}
	if len(hosts) > 0 {
		spec.Expose = &manifest.Expose{Service: service, Port: port}
		spec.Port = port
		if len(vars) > 0 {
			item.Changes = append(item.Changes, fmt.Sprintf("Docktrine also sets the stack's variables on %s, the service its hostnames route to.", service))
		}
	}
	item.Spec = spec
}

// buildContainer maps a standalone container to an image environment,
// refusing settings Docktrine's image apps can't carry over: a deploy
// would start the container without them.
func buildContainer(src *itemSource, item *Item, opts Options, refuse func(string, ...any)) {
	c := src.container
	cfg, host := c.Config, c.HostConfig
	img, haveImage := src.ep.Images[c.Image]
	var imgCfg = img.Config
	if !haveImage || imgCfg == nil {
		item.Warnings = append(item.Warnings, "Its image couldn't be read, so its settings can't be told apart from the image's defaults; all of them are kept.")
	}

	if strings.HasPrefix(cfg.Image, "sha256:") || cfg.Image == "" {
		refuse("It runs an image by ID (%s), with no name to pull it by.", short(strings.TrimPrefix(cfg.Image, "sha256:")))
	}
	if haveImage && len(img.RepoDigests) == 0 {
		item.Warnings = append(item.Warnings, fmt.Sprintf("%s was built on the node rather than pulled, and Docktrine pulls images when it deploys: push it to a registry before deploying.", cfg.Image))
	}
	if c.State != nil && !c.State.Running {
		item.Warnings = append(item.Warnings, fmt.Sprintf("It isn't running (%s).", c.State.Status))
	}

	unsupported := []string{}
	if imgCfg != nil && !equalStrings(cfg.Entrypoint, imgCfg.Entrypoint) {
		unsupported = append(unsupported, "its own entrypoint")
	}
	if imgCfg != nil && cfg.User != imgCfg.User {
		unsupported = append(unsupported, "user "+cfg.User)
	}
	if imgCfg != nil && cfg.WorkingDir != imgCfg.WorkingDir {
		unsupported = append(unsupported, "working directory "+cfg.WorkingDir)
	}
	if host != nil {
		if host.Privileged {
			unsupported = append(unsupported, "privileged mode")
		}
		if len(host.CapAdd) > 0 {
			unsupported = append(unsupported, "added capabilities ("+strings.Join(host.CapAdd, ", ")+")")
		}
		if len(host.CapDrop) > 0 {
			unsupported = append(unsupported, "dropped capabilities")
		}
		if len(host.Devices) > 0 {
			unsupported = append(unsupported, "devices")
		}
		if nm := string(host.NetworkMode); nm != "" && nm != "default" && nm != "bridge" {
			unsupported = append(unsupported, "network mode "+nm)
		}
		if host.PidMode != "" {
			unsupported = append(unsupported, "PID mode "+string(host.PidMode))
		}
		if im := string(host.IpcMode); im != "" && im != "private" && im != "shareable" {
			unsupported = append(unsupported, "IPC mode "+im)
		}
		if len(host.SecurityOpt) > 0 {
			unsupported = append(unsupported, "security options")
		}
		if len(host.Sysctls) > 0 {
			unsupported = append(unsupported, "sysctls")
		}
		if len(host.Tmpfs) > 0 {
			unsupported = append(unsupported, "tmpfs mounts")
		}
		if len(host.VolumesFrom) > 0 {
			unsupported = append(unsupported, "volumes from other containers")
		}
		if len(host.Links) > 0 {
			unsupported = append(unsupported, "links")
		}
		if host.Runtime != "" && host.Runtime != "runc" && host.Runtime != "io.containerd.runc.v2" {
			unsupported = append(unsupported, "runtime "+host.Runtime)
		}
		if len(host.Resources.DeviceRequests) > 0 {
			unsupported = append(unsupported, "GPUs")
		}
	}
	if c.NetworkSettings != nil {
		for name := range c.NetworkSettings.Networks {
			if name != "bridge" && (host == nil || string(host.NetworkMode) != name) {
				unsupported = append(unsupported, "the network "+name)
			}
		}
	}
	for _, m := range c.Mounts {
		if m.Type == "tmpfs" {
			unsupported = append(unsupported, "a tmpfs at "+m.Destination)
		}
	}
	if len(unsupported) > 0 {
		sort.Strings(unsupported)
		refuse("It uses %s, which Docktrine's image apps can't set, so a deploy would start it without. Leave it in Portainer, or write it as a compose stack and launch that.", strings.Join(dedupe(unsupported), ", "))
	}

	// What a deploy drops but the app likely survives
	dropped := []string{}
	if host != nil {
		if host.CPUShares > 0 || host.CpusetCpus != "" {
			dropped = append(dropped, "its CPU shares or pinning")
		}
		if ownSwap(host) {
			dropped = append(dropped, "its own swap limit")
		}
		if len(host.ExtraHosts) > 0 {
			dropped = append(dropped, "extra hosts")
		}
		if len(host.DNS) > 0 {
			dropped = append(dropped, "DNS servers")
		}
		if host.LogConfig.Type != "" && host.LogConfig.Type != "json-file" {
			dropped = append(dropped, "the "+host.LogConfig.Type+" log driver")
		}
		if host.Init != nil && *host.Init {
			dropped = append(dropped, "init")
		}
		if host.ShmSize > 0 && host.ShmSize != 64<<20 {
			dropped = append(dropped, "its shared memory size")
		}
		if len(host.Ulimits) > 0 {
			dropped = append(dropped, "ulimits")
		}
		if host.PublishAllPorts {
			dropped = append(dropped, "publishing every port on a random one")
		}
		if rp := host.RestartPolicy.Name; rp != "" && rp != "unless-stopped" {
			item.Warnings = append(item.Warnings, fmt.Sprintf("Its restart policy is %q; Docktrine's deploys use unless-stopped.", rp))
		}
	}
	if imgCfg != nil && cfg.Healthcheck != nil && imgCfg.Healthcheck == nil {
		dropped = append(dropped, "its health check")
	}
	custom := []string{}
	for k := range cfg.Labels {
		if imgCfg != nil && imgCfg.Labels[k] == cfg.Labels[k] {
			continue
		}
		if !strings.HasPrefix(k, "traefik.") {
			custom = append(custom, k)
		}
	}
	if len(custom) > 0 {
		sort.Strings(custom)
		dropped = append(dropped, "its labels ("+strings.Join(custom, ", ")+")")
	}
	if len(dropped) > 0 {
		item.Warnings = append(item.Warnings, "The first Docktrine deploy starts it without "+strings.Join(dropped, ", ")+".")
	}

	mounts(src, item)
	volumes := []string{}
	adopted := []string{}
	for _, m := range c.Mounts {
		ro := ""
		if !m.RW {
			ro = ":ro"
		}
		switch m.Type {
		case "volume":
			if anonymousName.MatchString(m.Name) {
				refuse("It keeps data at %s in an anonymous volume. A Docktrine deploy starts a new container, which would get a new, empty one. Copy the data into a named volume first (or mount one there), then analyze again.", m.Destination)
				continue
			}
			volumes = append(volumes, m.Name+":"+m.Destination+ro)
			adopted = append(adopted, m.Name)
		case "bind":
			volumes = append(volumes, m.Source+":"+m.Destination+ro)
		}
	}

	publish := []string{}
	if host != nil {
		for _, port := range sortedPorts(host.PortBindings) {
			for _, b := range host.PortBindings[port] {
				if b.HostPort == "" || b.HostPort == "0" {
					item.Warnings = append(item.Warnings, fmt.Sprintf("Its port %s is published on a random port of the node, which Docktrine can't do; the deploy doesn't publish it.", port))
					continue
				}
				entry := b.HostPort + ":" + port.Port()
				if b.HostIP != "" && b.HostIP != "0.0.0.0" && b.HostIP != "::" {
					entry = b.HostIP + ":" + entry
				}
				if port.Proto() == "udp" {
					entry += "/udp"
				}
				if !contains(publish, entry) {
					publish = append(publish, entry)
				}
			}
		}
	}

	// Its own variables, without the image's
	vars := envMap(cfg.Env)
	if imgCfg != nil {
		for k, v := range envMap(imgCfg.Env) {
			if vars[k] == v {
				delete(vars, k)
			}
		}
	}
	plain, secretKeys := splitEnv(item, vars, opts.SecretKeys)

	var command []string
	if imgCfg == nil || !equalStrings(cfg.Cmd, imgCfg.Cmd) {
		command = cfg.Cmd
	}

	refs, _, port, hosts := pickHostnames(map[string][]foundHost{"": containerHostnames(*c)}, opts.Hostnames)
	item.Hostnames = refs

	item.Spec = &manifest.Spec{
		App:         item.App,
		Environment: item.Environment,
		Node:        item.Server,
		Image:       cfg.Image,
		Env:         plain,
		Secrets:     secretKeys,
		Volumes:     volumes,
		Publish:     publish,
		Command:     command,
		Hostnames:   hosts,
		Port:        port,
		Resources:   limitsOf(host),
		Origin:      manifest.OriginUI,
	}
	if len(hosts) == 0 {
		item.Spec.Port = 0
	}
	if len(adopted) > 0 {
		item.Changes = append(item.Changes, fmt.Sprintf("Its %s %s %s used by %s name, never created or renamed.",
			plural(len(adopted), "volume", "volumes"), strings.Join(adopted, ", "), plural(len(adopted), "is", "are"), plural(len(adopted), "its", "their")))
	}
	item.Changes = append(item.Changes, "The first deploy stops it, starts Docktrine's container on the same volumes and ports, and removes it once the new one is up. Its volumes stay.")
}

func sortedPorts[V any](m map[portKey]V) []portKey {
	keys := make([]portKey, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, _ := strconv.Atoi(keys[i].Port())
		b, _ := strconv.Atoi(keys[j].Port())
		return a < b || (a == b && keys[i].Proto() < keys[j].Proto())
	})
	return keys
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func dedupe(list []string) []string {
	out := []string{}
	for _, s := range list {
		if !contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

var _ = types.ContainerJSON{}

type portKey = nat.Port

// ownSwap says whether a container with a memory limit may swap more or less
// than Docker lets it by itself, as much again as the memory: all a deploy
// gives it. MemorySwap is both together, -1 for no limit on swap.
func ownSwap(host *container.HostConfig) bool {
	return host.Memory > 0 && host.MemorySwap != 0 && host.MemorySwap != 2*host.Memory
}

// limitsOf are a container's own memory and CPU limits, for its deploys to
// keep; nil without any.
func limitsOf(host *container.HostConfig) *manifest.Resources {
	if host == nil {
		return nil
	}
	r := manifest.Resources{CPUs: float64(host.NanoCPUs) / 1e9}
	if host.NanoCPUs == 0 && host.CPUQuota > 0 {
		period := host.CPUPeriod
		if period == 0 {
			period = 100000
		}
		r.CPUs = float64(host.CPUQuota) / float64(period)
	}
	if host.Memory > 0 {
		r.Memory = manifest.FormatSize(host.Memory)
	}
	if r.Memory == "" && r.CPUs == 0 {
		return nil
	}
	return &r
}
