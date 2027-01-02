package deploy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/docker"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
)

// Host access is what lets a deploy reach past its own containers and
// volumes: to the node itself (privileged containers, host namespaces,
// host paths, the Docker socket) or to other apps (their volumes, their
// routes). Any of it is as good as a root shell on the node, so it needs
// the apps.deploy_host permission on top of apps.deploy. Admins have it;
// deployers don't.

// ErrHostAccess marks a deploy refused for needing host access.
var ErrHostAccess = errors.New("needs host access")

func hostAccessError(reasons []string) error {
	return fmt.Errorf("%w (the apps.deploy_host permission), since it %s. Ask an admin to deploy it, or to grant you \"Deploy with host access\"",
		ErrHostAccess, strings.Join(reasons, "; "))
}

// ErrUnconfirmed marks a deploy with host access by someone who may, but
// has to confirm that it's them first.
var ErrUnconfirmed = errors.New("confirm that it's you first")

func unconfirmedError(reason string) error {
	return fmt.Errorf("%w: this deploy reaches past its own containers, since it %s", ErrUnconfirmed, reason)
}

// hostAccessError refuses host access, saying what would allow it.
func (t target) hostAccessError(reasons []string) error {
	if t.unconfirmed {
		return unconfirmedError(strings.Join(reasons, "; "))
	}
	return hostAccessError(reasons)
}

// checkConfirmed asks whoever has to confirm that it's them before a deploy
// with host access starts, rather than let it fail later. It resolves a
// stack as the deploy will. That isn't the last word: the deploy itself runs
// without host access until they confirm, whatever changed in between.
func (d *Deployer) checkConfirmed(spec *manifest.Spec, by Access) error {
	if !by.Unconfirmed {
		return nil
	}
	server, err := d.db.ResolveServer(spec.Node)
	if err != nil {
		// start says so
		return nil
	}
	// It wouldn't help them
	if by.Host != nil && !by.Host(server.Name) {
		return nil
	}
	if spec, err = d.withSecurity(spec); err != nil {
		return err
	}
	reasons, err := d.allReasons(spec, []string{server.Name})
	if err != nil {
		return err
	}
	if len(reasons) > 0 {
		return unconfirmedError(strings.Join(reasons, "; "))
	}
	env, err := d.db.GetEnvironment(spec.App, spec.Environment)
	if err != nil {
		return err
	}
	t := target{server: server, spec: spec}
	if env != nil {
		t.adoption = env.Adoption
		// Only the deploy finds some of it, on the node. When that's how the
		// last one failed, don't let this one fail the same way
		last, err := d.db.ListDeployments(env.ID, 1)
		if err != nil {
			return err
		}
		if len(last) > 0 && last[0].Status == database.DeploymentFailed && strings.Contains(last[0].Message, ErrUnconfirmed.Error()) {
			return fmt.Errorf("%w: the last deploy turned out to reach past its own containers", ErrUnconfirmed)
		}
	}
	if spec.Compose == "" && spec.Source == nil {
		return nil
	}
	reasons, err = d.stackHostAccess(t)
	if err != nil {
		// The deploy will say what's wrong with it
		logger.Warn(fmt.Sprintf("Couldn't tell whether %s/%s needs host access: %v", spec.App, spec.Environment, err))
		return fmt.Errorf("%w: it couldn't be told whether this deploy reaches the node", ErrUnconfirmed)
	}
	if len(reasons) > 0 {
		return unconfirmedError(strings.Join(reasons, "; "))
	}
	return nil
}

// stackHostAccess resolves a stack, and returns what it asks of the node.
func (d *Deployer) stackHostAccess(t target) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	work, root, err := newWorkDir("docktrine-check-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	if t.env, err = d.environmentVariables(d.beforeLinks(t.spec)); err != nil {
		return nil, err
	}
	doc, err := t.readStack(ctx, work, root)
	if err != nil {
		return nil, err
	}
	cli, err := connect(t.server)
	if err != nil {
		return nil, err
	}
	defer cli.Close()
	stackRoot := ""
	if t.spec.Source != nil {
		stackRoot = root
	}
	reasons := composeHostAccessOf(ctx, cli, t, doc, stackRoot)
	below, err := beyondStack(doc, *t.spec.Security.Resolved(), minimumOf(t.server))
	return append(reasons, belowMinimum(below, t.server)...), err
}

// readStack is the stack as compose resolves it with t.env, without the
// services of profiles that are off. Its files go in root.
func (t target) readStack(ctx context.Context, work, root string) (map[string]any, error) {
	composePath, _, err := stackFiles(ctx, t.spec, root, quiet{})
	if err != nil {
		return nil, err
	}
	env, err := stackEnv(t, root, composePath)
	if err != nil {
		return nil, err
	}
	if err := writeShared(filepath.Join(filepath.Dir(composePath), ".env"), env); err != nil {
		return nil, err
	}
	own, environ := t.composeCommand(work, composePath)
	return composeConfig(ctx, environ, own)
}

type quiet struct{}

func (quiet) Printf(string, ...any) {}

// specHostAccess is what the spec itself asks for, before any compose file
// is read: setup commands, which run with the node's Docker socket, volumes
// that are host paths, and ports of the node itself.
func specHostAccess(spec *manifest.Spec) []string {
	reasons := []string{}
	if spec.Setup != nil {
		reasons = append(reasons, "runs a setup command, which gets the node's Docker socket")
	}
	for _, v := range spec.Volumes {
		if source, _, _ := strings.Cut(v, ":"); strings.HasPrefix(source, "/") {
			reasons = append(reasons, fmt.Sprintf("mounts the node's %s", source))
		}
	}
	if len(spec.HostPorts) > 0 {
		reasons = append(reasons, "connects to the node's own ports "+strings.Join(spec.HostPorts, ", "))
	}
	return reasons
}

// hostNamespaces are the service options that share something of the
// node's, or of another container's, when set to host or container:<x>.
var hostNamespaces = []string{"network_mode", "pid", "ipc", "uts", "userns_mode", "cgroup"}

// riskyLists are service options that grant the container powers over the
// node when set at all.
var riskyLists = map[string]string{
	"cap_add":             "adds kernel capabilities",
	"devices":             "mounts the node's devices",
	"device_cgroup_rules": "allows device access",
	"security_opt":        "changes security options",
	"volumes_from":        "mounts another container's volumes",
	"sysctls":             "changes kernel settings",
}

// plainKeys are the service options that only concern the service itself.
// Anything else needs host access, so an option compose gains later is
// refused until someone has looked at what it gives away.
var plainKeys = keySet(`attach blkio_config build cap_drop command configs
	container_name cpu_count cpu_percent cpu_period cpu_quota cpu_rt_period
	cpu_rt_runtime cpu_shares cpus cpuset depends_on deploy develop dns dns_opt
	dns_search domainname entrypoint env_file environment expose extra_hosts
	gpus group_add healthcheck hostname image init labels label_file links
	logging mac_address mem_limit mem_reservation mem_swappiness memswap_limit
	networks oom_kill_disable oom_score_adj pids_limit platform ports post_start
	pre_stop profiles pull_policy pull_refresh_after read_only restart scale
	secrets shm_size stdin_open stop_grace_period stop_signal storage_opt tmpfs
	tty ulimits user volumes working_dir`)

// checkedKeys are the ones composeHostAccess looks into.
var checkedKeys = keySet(`privileged cgroup_parent cap_add devices
	device_cgroup_rules security_opt volumes_from sysctls
	network_mode pid ipc uts userns_mode cgroup runtime`)

// plainBuildKeys are the build options that keep to the build. Paths are
// checkBuilds' business.
var plainBuildKeys = keySet(`additional_contexts args cache_from cache_to context
	dockerfile dockerfile_inline labels no_cache platforms provenance pull sbom
	secrets shm_size ssh tags target ulimits`)

func keySet(names string) map[string]bool {
	set := map[string]bool{}
	for _, n := range strings.Fields(names) {
		set[n] = true
	}
	return set
}

// owned says which of the node's named things are the environment's.
type owned struct {
	volume  func(name string) bool
	network func(name string) bool
}

// composeHostAccess reads a stack resolved by `docker compose config
// --format json`, before Docktrine's override. root is the stack's own
// directory when it comes from Git: bind mounts inside it are its files.
func composeHostAccess(doc map[string]any, root string, owned owned) []string {
	reasons := []string{}
	add := func(format string, a ...any) { reasons = append(reasons, fmt.Sprintf(format, a...)) }

	services, _ := doc["services"].(map[string]any)
	for name, s := range services {
		svc, _ := s.(map[string]any)
		if svc == nil {
			continue
		}
		for key, v := range svc {
			if !plainKeys[key] && !checkedKeys[key] && !strings.HasPrefix(key, "x-") && present(v) {
				add("sets %s on %s", key, name)
			}
		}
		// Only an image that's already on the node, which something else put
		// there
		if v, _ := svc["pull_policy"].(string); v == "never" && svc["build"] == nil {
			add("sets pull_policy: never on %s, to run an image that's already on the node", name)
		}
		if isTrue(svc["privileged"]) {
			add("runs %s privileged", name)
		}
		for _, key := range hostNamespaces {
			v, _ := svc[key].(string)
			if v == "host" || strings.HasPrefix(v, "container:") {
				add("sets %s: %s on %s", key, v, name)
			} else if key == "network_mode" && !slices.Contains([]string{"", "none", "bridge", "default"}, v) && !strings.HasPrefix(v, "service:") {
				// Any other mode is the name of a network
				add("joins the network %s (network_mode on %s)", v, name)
			}
		}
		// gVisor is stricter than the node's own; what others do isn't known
		if v := svc["runtime"]; present(v) && v != SandboxRuntime {
			add("sets runtime: %v on %s", v, name)
		}
		if v, _ := svc["cgroup_parent"].(string); v != "" {
			add("sets cgroup_parent on %s", name)
		}
		for key, what := range riskyLists {
			if present(svc[key]) && !harmless(key, svc[key]) {
				add("%s (%s on %s)", what, key, name)
			}
		}
		for _, key := range []string{"post_start", "pre_stop"} {
			for _, h := range list(svc[key]) {
				if hook, _ := h.(map[string]any); isTrue(hook["privileged"]) {
					add("runs a privileged %s command in %s", key, name)
				}
			}
		}
		if labels, _ := svc["labels"].(map[string]any); labels != nil {
			for k := range labels {
				if docker.IsReservedLabel(k) {
					add("sets its own %s labels on %s, which could take another app's routes", strings.SplitN(k, ".", 2)[0], name)
					break
				}
			}
		}
		if build, _ := svc["build"].(map[string]any); build != nil {
			for key, v := range build {
				if !plainBuildKeys[key] && !strings.HasPrefix(key, "x-") && present(v) {
					add("sets build.%s on %s", key, name)
				}
			}
		}
		for _, v := range list(svc["volumes"]) {
			vol, _ := v.(map[string]any)
			source, _ := vol["source"].(string)
			switch vol["type"] {
			case "bind":
				if !within(root, source) {
					add("mounts the node's %s into %s", source, name)
				}
			case "volume", "tmpfs", "image":
			default:
				add("mounts %s into %s", source, name)
			}
		}
	}

	// Named volumes: compose prefixes its own with the project; any other
	// name, external or not, is a volume something else may own
	volumes, _ := doc["volumes"].(map[string]any)
	for key, v := range volumes {
		vol, _ := v.(map[string]any)
		name, _ := vol["name"].(string)
		if name == "" {
			name = key
		}
		if !owned.volume(name) {
			add("uses the volume %s, which isn't this environment's", name)
		}
		// The local driver mounts whatever its options say, the node's /
		// included; other drivers are programs on the node
		if driver, _ := vol["driver"].(string); driver != "" && driver != "local" {
			add("uses the volume driver %s (volume %s)", driver, key)
		}
		opts, _ := vol["driver_opts"].(map[string]any)
		if kind, _ := opts["type"].(string); present(vol["driver_opts"]) && kind != "tmpfs" {
			add("mounts a filesystem of the node's choosing as the volume %s (driver_opts)", key)
		}
	}
	// Networks, the same: another app's network reaches its containers
	networks, _ := doc["networks"].(map[string]any)
	for key, v := range networks {
		n, _ := v.(map[string]any)
		name, _ := n["name"].(string)
		if name == "" {
			name = key
		}
		if !owned.network(name) {
			add("joins the network %s, which isn't this environment's", name)
		}
		if driver, _ := n["driver"].(string); driver != "" && driver != "bridge" {
			add("uses the network driver %s (network %s)", driver, key)
		}
		opts, _ := n["driver_opts"].(map[string]any)
		for opt := range opts {
			if opt != "com.docker.network.driver.mtu" && opt != "com.docker.network.bridge.enable_icc" {
				add("sets %s on the network %s", opt, key)
			}
		}
	}
	for _, section := range []string{"configs", "secrets"} {
		entries, _ := doc[section].(map[string]any)
		for key, e := range entries {
			entry, _ := e.(map[string]any)
			if file, ok := entry["file"].(string); ok && !within(root, file) {
				add("reads the node's %s (%s %s)", file, strings.TrimSuffix(section, "s"), key)
			}
		}
	}
	sort.Strings(reasons)
	return reasons
}

// harmless says whether a value of one of riskyLists gives nothing away:
// capabilities Docker gives anyway, and refusing new privileges.
func harmless(key string, v any) bool {
	var ok func(string) bool
	switch key {
	case "cap_add":
		ok = manifest.IsDockerCapability
	case "security_opt":
		ok = func(o string) bool { on, known := noNewPrivileges(o); return known && on }
	default:
		return false
	}
	for _, x := range list(v) {
		if s, isText := x.(string); !isText || !ok(s) {
			return false
		}
	}
	return true
}

func isTrue(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x == "true"
	}
	return false
}

func present(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	case string:
		return x != ""
	case bool:
		return x
	}
	return true
}

// composeHostAccessOf reads what a stack, resolved without Docktrine's
// override, asks of the node.
func composeHostAccessOf(ctx context.Context, cli *client.Client, t target, doc map[string]any, root string) []string {
	project := strings.ToLower(t.project())
	w := t.workload()
	// Something of that name that exists must be this project's: another
	// project's name can share the prefix
	ours := func(labels map[string]string, err error) bool {
		if err != nil {
			return errdefs.IsNotFound(err)
		}
		return labels["com.docker.compose.project"] == project
	}
	return composeHostAccess(doc, root, owned{
		volume: func(name string) bool {
			if w.adoptedVolume(name) {
				return true
			}
			if !strings.HasPrefix(name, project+"_") {
				return false
			}
			v, err := cli.VolumeInspect(ctx, name)
			return ours(v.Labels, err)
		},
		network: func(name string) bool {
			if name == Network {
				return true
			}
			if !strings.HasPrefix(name, project+"_") {
				return false
			}
			n, err := cli.NetworkInspect(ctx, name, network.InspectOptions{})
			return ours(n.Labels, err)
		},
	})
}

// ContainerHostAccess is what a container reaches beyond itself: the node,
// or everything on it through Docker's socket. A shell in one is a shell on
// the node.
func ContainerHostAccess(c types.ContainerJSON) []string {
	reasons := []string{}
	add := func(format string, a ...any) { reasons = append(reasons, fmt.Sprintf(format, a...)) }
	if c.ContainerJSONBase == nil || c.HostConfig == nil {
		return []string{"its settings couldn't be read"}
	}
	h := c.HostConfig
	if h.Privileged {
		add("it's privileged")
	}
	// Not the cgroup one: sharing it is the default on cgroup v1
	for _, ns := range []struct{ name, mode string }{
		{"network", string(h.NetworkMode)}, {"PID", string(h.PidMode)}, {"IPC", string(h.IpcMode)},
		{"UTS", string(h.UTSMode)}, {"user", string(h.UsernsMode)},
	} {
		if ns.mode == "host" {
			add("it shares the node's %s namespace", ns.name)
		}
	}
	// Not the ones Docker gives anyway, which a profile may give back
	if slices.ContainsFunc(h.CapAdd, func(c string) bool { return !manifest.IsDockerCapability(c) }) {
		add("it has added capabilities")
	}
	if len(h.Devices) > 0 || len(h.DeviceCgroupRules) > 0 {
		add("it has the node's devices")
	}
	if len(h.SecurityOpt) > 0 && !slices.Equal(h.SecurityOpt, []string{"no-new-privileges"}) && !slices.Equal(h.SecurityOpt, []string{"no-new-privileges:true"}) {
		add("it has security options of its own")
	}
	// Docktrine's own containers hold its keys or everyone's traffic
	if c.Config != nil && c.Config.Labels[LabelRole] != "" {
		add("it's part of Docktrine")
	}
	for _, m := range c.Mounts {
		// A Git stack's own files, as composeHostAccess allows
		if m.Type != mount.TypeBind || within(StacksDir(), m.Source) && c.Config != nil && strings.HasPrefix(m.Source+"/", StacksDir()+"/"+c.Config.Labels["com.docker.compose.project"]+"/") {
			continue
		}
		add("it mounts the node's %s", m.Source)
	}
	return reasons
}
