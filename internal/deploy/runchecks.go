package deploy

import (
	"context"
	"fmt"
	"os"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/runchecks"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
)

// The checks of what runs on a node: its containers against what Docktrine
// deployed, and the others that reach the node. Judged from Docker's own
// word on each container. An image's deployment says all it gives; a
// stack's is recorded once compose has resolved it.

// specGives is what an image's deployment gives its container.
func specGives(spec *manifest.Spec, w workload) runchecks.Gives {
	s := manifest.Security{Profile: manifest.ProfileDocker}
	if spec.Security != nil {
		s = *spec.Security.Resolved()
	}
	config, host := &container.Config{}, &container.HostConfig{}
	applySecurity(s, config, host)
	g := runchecks.Of(config, host, nil, nil)
	g.Sandbox = s.Sandboxed()
	if s.Profile == manifest.ProfileStrict && config.User == "" {
		// The deploy refuses an image that would (checkImageUser)
		g.Root = false
	}
	for _, v := range spec.Volumes {
		source, rest, _ := strings.Cut(v, ":")
		_, options, _ := strings.Cut(rest, ":")
		m := runchecks.Mount{Write: !slices.Contains(strings.Split(options, ","), "ro")}
		switch {
		case strings.HasPrefix(source, "/"):
			m.Path = path.Clean(source)
		case w.adoptedVolume(source):
			m.Volume = source
		default:
			// As ensureVolumes names it
			m.Volume = w.project + "-" + source
		}
		g.Mounts = append(g.Mounts, m)
	}
	return g
}

// recordGives writes down what a stack gives each service, its profile
// applied, before anything of it runs.
func (d *Deployer) recordGives(t target, doc map[string]any) error {
	gives := stackGives(doc, t.spec.Security)
	before, err := d.db.GetDeploymentGives(t.deploymentID)
	if err != nil {
		return err
	}
	// A replica that's made later is of the same deployment
	for name, b := range before {
		if g, ok := gives[name]; ok {
			b = runchecks.Merge(b, g)
		}
		gives[name] = b
	}
	return d.db.SetDeploymentGives(t.deploymentID, gives)
}

// stackGives is what a resolved stack gives each of its services.
func stackGives(doc map[string]any, s *manifest.Security) map[string]runchecks.Gives {
	out := map[string]runchecks.Gives{}
	services, _ := doc["services"].(map[string]any)
	for name, v := range services {
		if svc, _ := v.(map[string]any); svc != nil {
			g := serviceGives(doc, svc)
			// The deploy refuses a strict service that would (checkStackUsers)
			if user, _ := svc["user"].(string); user == "" && s != nil && s.ForService(name).Profile == manifest.ProfileStrict {
				g.Root = false
			}
			out[name] = g
		}
	}
	return out
}

func serviceGives(doc, svc map[string]any) runchecks.Gives {
	user, _ := svc["user"].(string)
	g := runchecks.Gives{Privileged: isTrue(svc["privileged"]), Sandbox: svc["runtime"] == SandboxRuntime, NewPrivileges: true, Writable: !isTrue(svc["read_only"]),
		Root: manifest.IsRootUser(user), Capabilities: runchecks.Capabilities(capabilityNames(svc["cap_add"]), capabilityNames(svc["cap_drop"]))}
	if pids, _ := stackPids(svc); pids > 0 {
		g.Pids = pids
	}
	for _, o := range list(svc["security_opt"]) {
		opt := fmt.Sprint(o)
		if on, ok := noNewPrivileges(opt); ok {
			g.NewPrivileges = !on
			continue
		}
		g.SecurityOption(opt)
	}
	for key, kind := range map[string]string{"network_mode": "network", "pid": "pid", "ipc": "ipc", "uts": "uts", "userns_mode": "user"} {
		value, _ := svc[key].(string)
		g.Namespace(kind, value)
	}
	for _, d := range list(svc["devices"]) {
		if device, _ := d.(map[string]any); device != nil {
			g.Device(fmt.Sprint(device["source"]))
		} else {
			source, _, _ := strings.Cut(fmt.Sprint(d), ":")
			g.Device(source)
		}
	}
	for _, r := range list(svc["device_cgroup_rules"]) {
		g.DeviceRule(fmt.Sprint(r))
	}
	if sysctls, _ := svc["sysctls"].(map[string]any); sysctls != nil {
		for name := range sysctls {
			g.Sysctl(name)
		}
	} else {
		for _, s := range list(svc["sysctls"]) {
			name, _, _ := strings.Cut(fmt.Sprint(s), "=")
			g.Sysctl(name)
		}
	}
	if present(svc["volumes_from"]) {
		g.OtherVolumes()
	}

	volumes, _ := doc["volumes"].(map[string]any)
	for _, v := range list(svc["volumes"]) {
		vol, _ := v.(map[string]any)
		source, _ := vol["source"].(string)
		m := runchecks.Mount{Write: !isTrue(vol["read_only"])}
		switch vol["type"] {
		case "bind":
			m.Path = path.Clean(source)
		case "volume":
			m.Volume = source
			if top, _ := volumes[source].(map[string]any); top != nil {
				if name, _ := top["name"].(string); name != "" {
					m.Volume = name
				}
			}
		default:
			continue
		}
		g.Mounts = append(g.Mounts, m)
	}
	if isTrue(svc["use_api_socket"]) {
		g.Mounts = append(g.Mounts, runchecks.Mount{Path: "/var/run/docker.sock", Write: true})
	}
	// Those from a file are mounted from the node, read-only
	for _, section := range []string{"configs", "secrets"} {
		defined, _ := doc[section].(map[string]any)
		for _, v := range list(svc[section]) {
			use, _ := v.(map[string]any)
			source, _ := use["source"].(string)
			entry, _ := defined[source].(map[string]any)
			if file, _ := entry["file"].(string); file != "" {
				g.Mounts = append(g.Mounts, runchecks.Mount{Path: path.Clean(file)})
			}
		}
	}
	return g
}

// ownRole is how a container of Docktrine's own may reach the node: what's
// said of it (runchecks.Gives.Reaches) begins with one of these.
type ownRole struct {
	reaches []string
	// It does one thing and goes
	short bool
	// The only name it has, for one with more than a label can be
	// trusted with
	name string
}

const (
	helperAge = 24 * time.Hour

	reachesNetwork = "is on the node's own network"
	reachesSocket  = "has the node's Docker socket"
	reachesAdmin   = "has the capability NET_ADMIN"
	reachesPaths   = "mounts the node's "
	reachesLabels  = "isn't held by SELinux"
)

var ownRoles = map[string]ownRole{
	"helper":          {short: true, reaches: []string{reachesPaths, reachesNetwork, reachesLabels}},
	"setup":           {short: true, reaches: []string{reachesPaths, reachesSocket}},
	RoleResolver:      {},
	"trivy":           {short: true},
	"wg-down":         {short: true, reaches: []string{reachesNetwork, reachesAdmin}},
	"wg-hostkeys":     {short: true, reaches: []string{reachesPaths + "/etc/ssh"}},
	"database-helper": {short: true, reaches: []string{reachesPaths + DatabasesDir() + "/"}},
	"database":        {reaches: []string{reachesPaths + DatabasesDir() + "/"}},
	"lb":              {reaches: []string{reachesNetwork}},
	"wg":              {reaches: []string{reachesNetwork, reachesAdmin, "has the node's device /dev/net/tun", reachesPaths + "/run/dbus/", reachesPaths + "/var/run/dbus/"}},
	// The ingress had Docker's own socket before the filter
	"ingress": {name: IngressContainer, reaches: []string{reachesSocket}},
	"socket":  {name: SocketContainer, reaches: []string{reachesSocket}},
}

// DatabasesDir is where nodes keep managed databases' snapshots, one
// directory per database, which its container mounts.
func DatabasesDir() string {
	if dir := os.Getenv("DOCKTRINE_DATABASES_DIR"); dir != "" {
		return strings.TrimRight(dir, "/")
	}
	return "/var/lib/docktrine/databases"
}

// Older ones have no role label.
var ownNames = map[string]string{"docktrine-lb": "lb", "docktrine-wg": "wg"}

// runs is what a node's containers are judged with.
type runs struct {
	d *Deployer
	// The container Docktrine itself runs in, on its own machine
	self        string
	envs        []database.Environment
	deployments map[int64]*database.Deployment
	accepted    map[string]*runchecks.Acceptance
	now         time.Time
}

// CheckContainers compares what runs on a node with what was deployed there.
// gateway says that it's the machine Docktrine runs on.
func (d *Deployer) CheckContainers(ctx context.Context, server *database.Server, gateway bool) *runchecks.Report {
	r := &runchecks.Report{Node: server.Name, At: time.Now().UTC(), Containers: []runchecks.Container{}}
	if err := d.checkContainers(ctx, server, gateway, r); err != nil {
		r.Error, r.Running, r.Containers = err.Error(), 0, []runchecks.Container{}
	}
	return r
}

func (d *Deployer) checkContainers(ctx context.Context, server *database.Server, gateway bool, r *runchecks.Report) error {
	cli, err := connect(server)
	if err != nil {
		return err
	}
	defer cli.Close()
	// The environments before the containers, whose deployment may end in
	// between: newer ones are looked up as well (deployedAs)
	j := &runs{d: d, deployments: map[int64]*database.Deployment{}, now: r.At}
	if j.envs, err = d.db.ListEnvironments(); err != nil {
		return err
	}
	running, volumes, err := inspectRunning(ctx, cli)
	if err != nil {
		return err
	}
	if j.accepted, err = d.db.AcceptedContainers(server); err != nil {
		return err
	}
	if gateway {
		if self, err := ownContainer(ctx, cli); err == nil {
			j.self = self.ID
		}
	}
	r.Running = len(running)
	for i := range running {
		c, err := j.judge(&running[i], volumes)
		if err != nil {
			return err
		}
		if c != nil {
			r.Containers = append(r.Containers, *c)
		}
	}
	order := []string{runchecks.Looser, runchecks.Foreign, runchecks.Unknown}
	sort.Slice(r.Containers, func(a, b int) bool {
		x, y := &r.Containers[a], &r.Containers[b]
		if x.Status != y.Status {
			return slices.Index(order, x.Status) < slices.Index(order, y.Status)
		}
		if (x.Accepted == nil) != (y.Accepted == nil) {
			return x.Accepted == nil
		}
		return x.Name < y.Name
	})
	return nil
}

// inspectRunning reads every container that runs, paused ones too, and the
// volumes that are a path or a device of the node's.
func inspectRunning(ctx context.Context, cli *client.Client) ([]types.ContainerJSON, map[string]string, error) {
	summaries, err := cli.ContainerList(ctx, container.ListOptions{})
	if err != nil {
		return nil, nil, err
	}
	found, errs := make([]types.ContainerJSON, len(summaries)), make([]error, len(summaries))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for i, s := range summaries {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			found[i], errs[i] = cli.ContainerInspect(ctx, s.ID)
		})
	}
	wg.Wait()
	out := []types.ContainerJSON{}
	for i, err := range errs {
		if errdefs.IsNotFound(err) {
			// Gone since
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if c := found[i]; c.ContainerJSONBase != nil && c.HostConfig != nil && c.Config != nil {
			out = append(out, c)
		} else {
			return nil, nil, fmt.Errorf("Docker didn't say how %s runs", firstName(summaries[i].Names))
		}
	}
	volumes, err := cli.VolumeList(ctx, volume.ListOptions{})
	if err != nil {
		return nil, nil, err
	}
	paths := map[string]string{}
	for _, v := range volumes.Volumes {
		if v != nil && v.Driver == "local" && strings.HasPrefix(v.Options["device"], "/") {
			paths[v.Name] = v.Options["device"]
		}
	}
	return out, paths, nil
}

// judge is what's to say about a container, nil for nothing.
func (j *runs) judge(in *types.ContainerJSON, volumes map[string]string) (*runchecks.Container, error) {
	if in.ID == j.self {
		return nil, nil
	}
	labels := in.Config.Labels
	running := runchecks.Of(in.Config, in.HostConfig, in.Mounts, volumes)
	c := &runchecks.Container{Name: strings.TrimPrefix(in.Name, "/"), ID: in.ID, Image: in.Config.Image,
		More: []string{}, Reaches: running.Reaches()}

	role := labels[LabelRole]
	if role == "" && labels[LabelApp] == "" {
		role = ownNames[c.Name]
	}
	if role != "" {
		return j.judgeOwn(c, role, in.State)
	}
	c.App, c.Env, c.Service = labels[LabelApp], labels[LabelEnv], labels["com.docker.compose.service"]
	var given []deployed
	var err error
	if c.App != "" {
		given, err = j.deployedAs(c, labels[LabelDeployment])
	} else if e := j.ofProject(labels["com.docker.compose.project"]); e != nil {
		// A service from the file's `include:` has only compose's labels
		c.App, c.Env = e.App, e.Name
		if given, err = j.deployedAs(c, ""); len(given) == 0 {
			c.App, c.Env = "", ""
		}
	}
	if err != nil {
		return nil, err
	}
	if len(given) == 0 {
		if c.App != "" {
			c.Note = fmt.Sprintf("its labels say that it's %s/%s's, but no deployment of that made it", c.App, c.Env)
		}
		for i := range j.envs {
			e := &j.envs[i]
			if labels[LabelApp] == "" && workloadOf(e).adoptedContainer(types.Container{ID: in.ID, Labels: labels}) {
				c.App, c.Env, c.Note = e.App, e.Name, "Docktrine took it over as it ran. The app's next deploy replaces it"
			}
		}
		return j.foreign(c), nil
	}

	unknown := int64(0)
	for _, g := range given {
		if g.gives == nil {
			unknown = g.id
			continue
		}
		more := runchecks.More(running, *g.gives)
		if len(more) == 0 {
			return nil, nil
		}
		// Said against the first, the environment's current one
		if len(c.More) == 0 {
			c.More, c.Deployment = more, g.id
		}
	}
	if unknown != 0 {
		c.Status, c.Deployment, c.More = runchecks.Unknown, unknown, []string{}
		c.Note, c.Fix = "what it was given isn't recorded", "The app's next deploy records it."
		return c, nil
	}
	c.Status = runchecks.Looser
	c.Fix = fmt.Sprintf("If someone changed it by hand, deploy %s/%s again. If nobody did, whoever did had the node's Docker: consider quarantine, and look into it before you deploy.", c.App, c.Env)
	return c, nil
}

// ofProject is the environment a compose project is of.
func (j *runs) ofProject(project string) *database.Environment {
	for i := range j.envs {
		if project != "" && strings.EqualFold(workloadOf(&j.envs[i]).project, project) {
			return &j.envs[i]
		}
	}
	return nil
}

// deployed is what a deployment gave a container; gives is nil when that
// wasn't recorded.
type deployed struct {
	id    int64
	gives *runchecks.Gives
}

// deployedAs are the deployments that may have made a container of c's
// environment and service; none when no deployment did. An image's container
// says which it's of. A stack's don't, as a label that changes would make
// compose replace them all: those are of the current one, or of a newer one
// that runs or failed, which leaves what it had started.
func (j *runs) deployedAs(c *runchecks.Container, label string) ([]deployed, error) {
	if label != "" {
		id, _ := strconv.ParseInt(label, 10, 64)
		dep, err := j.deployment(id)
		if err != nil || dep == nil || dep.App != c.App || dep.Environment != c.Env {
			return nil, err
		}
		return j.gave(nil, dep, c.Service, true)
	}
	var env *database.Environment
	for i := range j.envs {
		if e := &j.envs[i]; e.App == c.App && e.Name == c.Env {
			env = e
		}
	}
	if env == nil {
		return nil, nil
	}
	out, current := []deployed{}, int64(0)
	if env.CurrentDeploymentID != nil {
		current = *env.CurrentDeploymentID
		dep, err := j.deployment(current)
		if err != nil {
			return nil, err
		}
		if dep != nil && isStack(dep) {
			if out, err = j.gave(out, dep, c.Service, true); err != nil {
				return nil, err
			}
		}
	}
	newer, err := j.d.db.ListDeployments(env.ID, 20)
	if err != nil {
		return nil, err
	}
	for i := range newer {
		if dep := &newer[i]; dep.ID > current && isStack(dep) {
			// One that didn't get as far as recording it started nothing
			if out, err = j.gave(out, dep, c.Service, false); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func isStack(dep *database.Deployment) bool {
	return dep.Spec == nil || dep.Spec.Compose != "" || dep.Spec.Source != nil
}

// gave adds what dep gave the service, if it has that; and, with unrecorded,
// that it isn't known.
func (j *runs) gave(out []deployed, dep *database.Deployment, service string, unrecorded bool) ([]deployed, error) {
	g, known, err := j.gives(dep, service)
	if err != nil {
		return nil, err
	}
	if g != nil || !known && unrecorded {
		out = append(out, deployed{dep.ID, g})
	}
	return out, nil
}

func (j *runs) deployment(id int64) (*database.Deployment, error) {
	if id <= 0 {
		return nil, nil
	}
	if dep, ok := j.deployments[id]; ok {
		return dep, nil
	}
	dep, err := j.d.db.GetDeployment(id)
	if err == nil {
		j.deployments[id] = dep
	}
	return dep, err
}

// gives is what a deployment gave a container; nil when it has no such
// service. known is false when that wasn't recorded.
func (j *runs) gives(dep *database.Deployment, service string) (g *runchecks.Gives, known bool, err error) {
	if dep.Spec == nil {
		return nil, false, nil
	}
	if dep.Spec.Compose == "" && dep.Spec.Source == nil {
		w := newWorkload(dep.App, dep.Environment, nil)
		for i := range j.envs {
			if e := &j.envs[i]; e.App == dep.App && e.Name == dep.Environment {
				w = workloadOf(e)
			}
		}
		given := specGives(dep.Spec, w)
		return &given, true, nil
	}
	all, err := j.d.db.GetDeploymentGives(dep.ID)
	if err != nil || all == nil {
		return nil, false, err
	}
	if given, ok := all[service]; ok {
		return &given, true, nil
	}
	return nil, true, nil
}

// foreign lists a container Docktrine didn't start, if it reaches the node.
func (j *runs) foreign(c *runchecks.Container) *runchecks.Container {
	if len(c.Reaches) == 0 {
		return nil
	}
	c.Status = runchecks.Foreign
	c.Fix = "Whoever controls it can reach the node, and every app there. If it's yours and needs that, accept it with the reason; if not, find out who started it, and remove it."
	if a := j.accepted[c.Name]; a.Covers(c) {
		c.Accepted = a
	} else if a != nil {
		c.Note = strings.TrimPrefix(c.Note+"; it was accepted before, but not with this image and these ways to the node", "; ")
	}
	return c
}

// judgeOwn lists a container that's labelled as Docktrine's own only when
// that can't explain how it reaches the node.
func (j *runs) judgeOwn(c *runchecks.Container, role string, state *container.State) (*runchecks.Container, error) {
	own, ok := ownRoles[role]
	unexplained := !ok || own.name != "" && c.Name != own.name && c.Name != own.name+"-old" ||
		slices.ContainsFunc(c.Reaches, func(r string) bool {
			return !slices.ContainsFunc(own.reaches, func(prefix string) bool { return strings.HasPrefix(r, prefix) })
		})
	if unexplained {
		c.Note = fmt.Sprintf("it's labelled as Docktrine's own (%s), but Docktrine's doesn't run like this", role)
		return j.foreign(c), nil
	}
	if own.short && state != nil {
		if at, err := time.Parse(time.RFC3339Nano, state.StartedAt); err == nil && j.now.Sub(at) > helperAge {
			c.Note = fmt.Sprintf("it's labelled as a short-lived container of Docktrine's (%s), but has run for over a day", role)
			return j.foreign(c), nil
		}
	}
	return nil, nil
}
