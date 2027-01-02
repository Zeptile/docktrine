package deploy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/docker"
	"github.com/Zeptile/docktrine/internal/limits"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
)

const (
	healthTimeout   = 2 * time.Minute
	stableWindow    = 10 * time.Second
	stopGracePeriod = 10
	// drainPeriod covers the ingress noticing container changes; Traefik
	// batches Docker events for ~2s before applying them.
	drainPeriod = 5 * time.Second
)

// deployImage starts the new container next to the old one, waits for it to
// be healthy, then removes the previous containers. If the new container
// never becomes healthy it is removed and the old one keeps serving.
func (d *Deployer) deployImage(ctx context.Context, t target, log *deployLog) error {
	cli, err := docker.Connect(t.server)
	if err != nil {
		return err
	}
	defer cli.Close()

	if err := d.checkMinimum(t, nil, log); err != nil {
		return err
	}
	inGVisor := t.spec.Security != nil && t.spec.Security.Sandboxed()
	if inGVisor {
		if err := checkSandboxNode(ctx, cli, t.server); err != nil {
			return err
		}
	}
	if err := checkNodeCPUs(ctx, cli, t.server.Name, t.spec.Resources, log); err != nil {
		return err
	}
	if !t.keepImages || !hasImage(ctx, cli, t.spec.Image) {
		log.Printf("Pulling %s", t.spec.Image)
		if err := pullImage(ctx, cli, t.spec.Image, d.registryAuth(t.spec.Image)); err != nil {
			return fmt.Errorf("pulling %s: %w", t.spec.Image, err)
		}
	}
	if err := d.checkHold(ctx, cli, t, []heldImage{{ref: t.spec.Image}}, log); err != nil {
		return err
	}

	if err := checkImageUser(ctx, cli, t.spec.Image, t.spec.Security); err != nil {
		return err
	}

	if err := d.backupBeforeImage(ctx, cli, t, log); err != nil {
		return err
	}
	if err := d.dropQuarantined(ctx, cli, t, log); err != nil {
		return err
	}

	if err := ensureNetwork(ctx, cli); err != nil {
		return err
	}
	ownNetwork, bridge, err := ensureEnvNetwork(ctx, cli, t.workload())
	if err != nil {
		return err
	}
	if err := d.recordBridge(t, bridge); err != nil {
		return err
	}
	// The names of what it uses
	hosts, err := d.usesHosts(t.spec)
	if err != nil {
		return err
	}

	binds, err := ensureVolumes(ctx, cli, t)
	if err != nil {
		return err
	}

	labels := t.labels()
	for k, v := range t.routingLabels() {
		labels[k] = v
	}
	labels[LabelShared] = "true"

	config := &container.Config{
		Image:  t.spec.Image,
		Env:    envList(t.env),
		Labels: labels,
	}
	if err := checkImageLabels(ctx, cli, t.spec.Image, t.spec.Image, labels); err != nil {
		return err
	}
	exposedPorts, bindings, mappings, err := portBindings(t.publish(""))
	if err != nil {
		return err
	}
	config.ExposedPorts = exposedPorts
	if len(t.spec.Command) > 0 {
		config.Cmd = t.spec.Command
	}
	if t.spec.Healthcheck != "" {
		url := fmt.Sprintf("http://127.0.0.1:%d%s", t.spec.Port, t.spec.Healthcheck)
		config.Healthcheck = &container.HealthConfig{
			Test: []string{"CMD-SHELL", fmt.Sprintf(
				"wget -q -O /dev/null %[1]s || curl -fsS -o /dev/null %[1]s", url)},
			Interval:    5 * time.Second,
			Timeout:     3 * time.Second,
			StartPeriod: 10 * time.Second,
			Retries:     3,
		}
	}

	// With isolation on, only its own network
	firstNetwork := Network
	if t.isolated() {
		firstNetwork = ownNetwork
	}
	hostConfig := &container.HostConfig{
		Binds:         binds,
		NetworkMode:   container.NetworkMode(firstNetwork),
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped},
		PortBindings:  bindings,
		ExtraHosts:    hosts,
	}
	if t.spec.Security != nil {
		log.Printf("Security profile: %s", t.spec.Security.Describe())
		applySecurity(*t.spec.Security, config, hostConfig)
	}
	if t.spec.Resources != nil {
		log.Printf("Limits: %s", t.spec.Resources.Describe())
		applyResources(*t.spec.Resources, hostConfig)
	}
	if inGVisor {
		resolver, err := ensureResolver(ctx, cli, d.cfg.AgentImage, t.workload())
		if err != nil {
			return err
		}
		sandboxContainer(hostConfig, resolver)
	}
	// Its failures say that it was in gVisor
	explain := func(err error) error {
		if inGVisor && ctx.Err() == nil {
			return sandboxFailed(err)
		}
		return err
	}

	// Only one container can hold a port of the node, so an older one that
	// has it stops before the new one starts, and comes back if that fails
	stopped, err := stopPortHolders(ctx, cli, t, mappings, log)
	if err == nil {
		// Likewise a container adopted as it ran, which uses the same volumes
		var adopted []string
		adopted, err = stopAdopted(ctx, cli, t, stopped, log)
		stopped = append(stopped, adopted...)
	}
	succeeded := false
	defer func() {
		if !succeeded {
			restartContainers(cli, stopped, log)
		}
	}()
	if err != nil {
		return err
	}

	name := fmt.Sprintf("%s-%d", t.project(), t.deploymentID)
	log.Printf("Creating container %s", name)
	created, err := cli.ContainerCreate(ctx, config, limits.Elsewhere(hostConfig, "its security profile, applied above"), &network.NetworkingConfig{}, nil, name)
	if err != nil {
		return fmt.Errorf("creating container: %w", err)
	}
	// The tag may have moved on the node since the check
	if err := checkCreated(ctx, cli, created.ID, t.spec.Image, labels); err != nil {
		removeContainer(cli, created.ID)
		return err
	}
	// It leaves by its own network, where the agent's rules know it
	if firstNetwork != ownNetwork {
		if err := cli.NetworkConnect(ctx, ownNetwork, created.ID, &network.EndpointSettings{GwPriority: 1}); err != nil {
			removeContainer(cli, created.ID)
			return fmt.Errorf("joining %s: %w", ownNetwork, err)
		}
	}

	if err := cli.ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
		removeContainer(cli, created.ID)
		return explain(fmt.Errorf("starting container: %w", err))
	}

	if err := waitHealthy(ctx, cli, created.ID, t.spec.Healthcheck != "", log); err != nil {
		log.Printf("Last log lines from %s:", name)
		for _, line := range tailLogs(cli, created.ID, 30) {
			log.Printf("  | %s", line)
		}
		removeContainer(cli, created.ID)
		return explain(err)
	}

	// Only stop the old containers once the new one gets traffic; if it
	// never does, the old ones keep serving.
	routed := true
	if err := waitRouted(ctx, cli, t, []string{created.ID}, log); errors.Is(err, errNoIngressAPI) {
		routed = false
	} else if err != nil {
		removeContainer(cli, created.ID)
		return err
	}

	succeeded = true
	if err := removePrevious(ctx, cli, t, log, routed); err != nil {
		return err
	}
	if !inGVisor {
		dropResolver(ctx, cli, t.workload(), log)
	}
	return nil
}

// backupBeforeImage backs up an image's volumes before a deploy that
// changes the version, when the environment asks for it. Images have no
// setup command, so the default never backs up here.
func (d *Deployer) backupBeforeImage(ctx context.Context, cli *client.Client, t target, log *deployLog) error {
	if t.backupPolicy() != manifest.BackupBeforeUpgrade {
		return nil
	}
	running, err := d.runningDeployment(t.spec.App, t.spec.Environment)
	if err != nil || running == nil {
		return err
	}
	reason := versionChange(running.Spec, t.spec)
	if reason == "" {
		containers, err := listWorkload(ctx, cli, t.workload())
		if err != nil {
			return err
		}
		if newer := newerImages(ctx, cli, containers); len(newer) > 0 {
			reason = describeNewer(newer)
		}
	}
	if reason == "" {
		return nil
	}
	return d.backupBeforeDeploy(ctx, cli, t, reason, log)
}

func hasImage(ctx context.Context, cli *client.Client, ref string) bool {
	_, err := cli.ImageInspect(ctx, ref)
	return err == nil
}

func pullImage(ctx context.Context, cli *client.Client, ref, auth string) error {
	reader, err := cli.ImagePull(ctx, ref, image.PullOptions{RegistryAuth: auth})
	if err != nil {
		return err
	}
	defer reader.Close()

	// The pull only completes once the progress stream is drained; errors
	// (e.g. auth or manifest not found) arrive inside the stream.
	decoder := json.NewDecoder(reader)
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
			return fmt.Errorf("%s", msg.Error)
		}
	}
}

func ensureNetwork(ctx context.Context, cli *client.Client) error {
	_, err := cli.NetworkInspect(ctx, Network, network.InspectOptions{})
	if err == nil {
		return nil
	}
	if !errdefs.IsNotFound(err) {
		return err
	}
	_, err = cli.NetworkCreate(ctx, Network, network.CreateOptions{
		Driver: "bridge",
		Labels: map[string]string{LabelRole: "network"},
	})
	if errdefs.IsConflict(err) {
		return nil
	}
	return err
}

// ensureVolumes turns spec volumes into bind strings. Named volumes are
// scoped to the environment ("data" becomes "<app>-<env>-data") and labelled
// so destroy --purge can find them; absolute paths are bind mounts. A
// volume the environment adopted keeps its name, and must still exist: an
// empty one in its place would look like lost data.
func ensureVolumes(ctx context.Context, cli *client.Client, t target) ([]string, error) {
	binds := []string{}
	w := t.workload()
	for _, spec := range t.spec.Volumes {
		source, rest, ok := strings.Cut(spec, ":")
		if !ok || source == "" || rest == "" {
			return nil, fmt.Errorf("invalid volume %q, expected name:/path", spec)
		}
		if w.adoptedVolume(source) {
			if _, err := cli.VolumeInspect(ctx, source); err != nil {
				return nil, fmt.Errorf("volume %s, which this environment took over, isn't on %s: %w", source, t.server.Name, err)
			}
		} else if !strings.HasPrefix(source, "/") {
			source = t.project() + "-" + source
			// Creating returns a volume that already has the name, whoever's
			// it is: "shop" / "prod-db" and "shop-prod" / "db" name theirs
			// alike
			if v, err := cli.VolumeInspect(ctx, source); err == nil &&
				(v.Labels[LabelApp] != t.spec.App || v.Labels[LabelEnv] != t.spec.Environment) && !t.hostAccess {
				return nil, t.hostAccessError([]string{fmt.Sprintf("uses the volume %s, which isn't this environment's", source)})
			}
			_, err := cli.VolumeCreate(ctx, volume.CreateOptions{
				Name: source,
				Labels: map[string]string{
					LabelApp: t.spec.App,
					LabelEnv: t.spec.Environment,
				},
			})
			if err != nil {
				return nil, fmt.Errorf("creating volume %s: %w", source, err)
			}
		}
		binds = append(binds, source+":"+rest)
	}
	return binds, nil
}

func envList(values map[string]string) []string {
	list := make([]string, 0, len(values))
	for k, v := range values {
		list = append(list, k+"="+v)
	}
	sort.Strings(list)
	return list
}

// waitHealthy waits for the Docker health check to pass, or, without one,
// for the container to stay up without restarting for a short window.
func waitHealthy(ctx context.Context, cli *client.Client, id string, hasHealthcheck bool, log *deployLog) error {
	if hasHealthcheck {
		log.Printf("Waiting for health check to pass")
	} else {
		log.Printf("Waiting %s for the container to stay up (no healthcheck configured)", stableWindow)
	}

	deadline := time.Now().Add(healthTimeout)
	startedAt := time.Now()
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}

		inspect, err := cli.ContainerInspect(ctx, id)
		if err != nil {
			return err
		}
		state := inspect.State
		crashing := state.Restarting || inspect.RestartCount > 0
		if (crashing || !state.Running) && (state.OOMKilled || hadOOM(ctx, cli, inspect)) {
			return outOfMemory(inspect.HostConfig)
		}
		if crashing {
			return fmt.Errorf("container keeps crashing (restarted %d times)", inspect.RestartCount)
		}
		if !state.Running && state.Status == "exited" {
			return fmt.Errorf("container exited with code %d", state.ExitCode)
		}

		if hasHealthcheck {
			if state.Health != nil {
				switch state.Health.Status {
				case "healthy":
					log.Printf("Container is healthy")
					return nil
				case "unhealthy":
					return fmt.Errorf("container is unhealthy")
				}
			}
		} else if state.Running && time.Since(startedAt) >= stableWindow {
			log.Printf("Container is running")
			return nil
		}
	}
	return fmt.Errorf("container did not become healthy within %s", healthTimeout)
}

func tailLogs(cli *client.Client, id string, lines int) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	reader, err := cli.ContainerLogs(ctx, id, container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Tail:       strconv.Itoa(lines),
	})
	if err != nil {
		return nil
	}
	defer reader.Close()

	pr, pw := io.Pipe()
	go func() {
		pw.CloseWithError(demux(pw, reader))
	}()

	out := []string{}
	scanner := bufio.NewScanner(pr)
	for scanner.Scan() {
		out = append(out, scanner.Text())
	}
	return out
}

func removeContainer(cli *client.Client, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cli.ContainerRemove(ctx, id, container.RemoveOptions{Force: true})
}

// removePrevious stops and removes containers of this environment that
// belong to older deployments. routed says the ingress is confirmed to send
// traffic to the new container; otherwise it waits for that to happen.
func removePrevious(ctx context.Context, cli *client.Client, t target, log *deployLog, routed bool) error {
	containers, err := listWorkload(ctx, cli, t.workload())
	if err != nil {
		return err
	}

	current := strconv.FormatInt(t.deploymentID, 10)
	previous := []types.Container{}
	for _, c := range containers {
		if c.Labels[LabelDeployment] != current {
			previous = append(previous, c)
		}
	}
	if len(previous) == 0 {
		return nil
	}

	// Requests still sent to a stopping container are retried on the new one
	// by the router's retry middleware. Without confirmation from the
	// ingress, give it time to start routing to the new container first.
	if len(t.spec.Hostnames) > 0 && !routed {
		time.Sleep(drainPeriod)
	}

	timeout := stopGracePeriod
	for _, c := range previous {
		log.Printf("Removing previous container %s", strings.TrimPrefix(firstName(c.Names), "/"))
		// Stopping one that's paused (quarantine.go) would let it run first
		if c.State != container.StatePaused {
			cli.ContainerStop(ctx, c.ID, container.StopOptions{Timeout: &timeout})
		}
		if err := cli.ContainerRemove(ctx, c.ID, container.RemoveOptions{Force: true}); err != nil {
			return fmt.Errorf("removing previous container: %w", err)
		}
	}
	return nil
}

func firstName(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

// Purged is what purging an environment did to its volumes.
type Purged struct {
	Removed []string `json:"removed_volumes"`
	// Volumes left in place because the environment adopted them, or they
	// existed when it did: only a person removes those, by hand
	Kept []string `json:"kept_volumes"`
}

// removeWorkload deletes all containers of an environment, plus its own
// and compose networks and, with purge, its volumes, except those it
// adopted.
func (d *Deployer) removeWorkload(ctx context.Context, server *database.Server, w workload, purge, stackFiles bool) (*Purged, error) {
	cli, err := docker.Connect(server)
	if err != nil {
		return nil, err
	}
	defer cli.Close()

	containers, err := listWorkload(ctx, cli, w)
	if err != nil {
		return nil, err
	}
	timeout := stopGracePeriod
	anonymous := map[string]bool{}
	for _, c := range containers {
		for _, m := range c.Mounts {
			if m.Type == mount.TypeVolume && anonymousVolume.MatchString(m.Name) {
				anonymous[m.Name] = true
			}
		}
		// Stopping one that's paused (quarantine.go) would let it run first
		if c.State != container.StatePaused {
			cli.ContainerStop(ctx, c.ID, container.StopOptions{Timeout: &timeout})
		}
		// Purging also takes the anonymous volumes of images that declare
		// VOLUME, which have no labels to find them by later. An adopted
		// environment's go one by one below, so the adopted ones stay.
		removeVolumes := purge && w.adoption == nil
		if err := cli.ContainerRemove(ctx, c.ID, container.RemoveOptions{Force: true, RemoveVolumes: removeVolumes}); err != nil && !errdefs.IsNotFound(err) {
			return nil, err
		}
	}

	project := w.project
	networks, err := cli.NetworkList(ctx, network.ListOptions{
		Filters: filters.NewArgs(filters.Arg("label", "com.docker.compose.project="+project)),
	})
	if err == nil {
		for _, n := range networks {
			cli.NetworkRemove(ctx, n.ID)
		}
	}
	if err := removeEnvNetwork(ctx, cli, w); err != nil {
		return nil, err
	}

	purged := &Purged{Removed: []string{}, Kept: []string{}}
	if !purge {
		return purged, nil
	}
	// Purging is asked for by name, after a confirmation: the environment's
	// volumes go, but never ones it adopted
	volumes, err := cli.VolumeList(ctx, volume.ListOptions{})
	if err != nil {
		return nil, err
	}
	candidates := w.volumesOf(volumes.Volumes)
	if w.adoption != nil {
		// Its containers were removed without their anonymous volumes
		seen := map[string]bool{}
		for _, v := range candidates {
			seen[v.Name] = true
		}
		for _, v := range volumes.Volumes {
			if v != nil && anonymous[v.Name] && !seen[v.Name] {
				candidates = append(candidates, v)
			}
		}
	}
	for _, v := range candidates {
		if w.keepsVolume(v) {
			purged.Kept = append(purged.Kept, v.Name)
			continue
		}
		if err := cli.VolumeRemove(ctx, v.Name, true); err != nil && !errdefs.IsNotFound(err) {
			return purged, fmt.Errorf("removing volume %s: %w", v.Name, err)
		}
		purged.Removed = append(purged.Removed, v.Name)
	}
	sort.Strings(purged.Kept)
	sort.Strings(purged.Removed)
	if stackFiles {
		if err := removeStackFiles(ctx, cli, project); err != nil {
			return purged, fmt.Errorf("removing the stack's files: %w", err)
		}
	}
	return purged, nil
}
