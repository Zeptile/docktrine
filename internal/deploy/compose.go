package deploy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
	"gopkg.in/yaml.v3"
)

// deployCompose runs `docker compose up` against the node with an override
// file that adds Docktrine labels, ingress routing and env/secrets.
//
// Env and secrets are written to .env, so the compose file can reference
// them as ${VAR}, and are also injected into the exposed service.
func (d *Deployer) deployCompose(ctx context.Context, t target, log *deployLog) error {
	// root is the project directory: the checkout of a stack from Git, or a
	// directory holding just the compose file sent by the CLI
	work, root, err := newWorkDir("docktrine-compose-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	composePath, commit, err := stackFiles(ctx, t.spec, root, log)
	if err != nil {
		return err
	}
	// Redeploying or rolling back to this deployment runs this commit
	if src := t.spec.Source; src != nil && src.Commit != commit {
		src.Commit = commit
		if err := d.db.UpdateDeploymentSpec(t.deploymentID, src.Label(), t.spec); err != nil {
			return err
		}
	}
	data, err := os.ReadFile(composePath)
	if err != nil {
		return err
	}
	compose := string(data)
	projectDir := filepath.Dir(composePath)

	services, err := composeServices(compose)
	if err != nil {
		return err
	}
	// A stack from Git is only known now; the others were checked before
	if n := t.spec.ReplicaKeys().Wanted(); t.spec.ReplicaKeys().Replicated() {
		if err := manifest.ReplicatedCompose(compose); err != nil {
			return fmt.Errorf("replicas: %d: %w", n, err)
		}
	}
	exposed := ""
	if t.spec.Expose != nil {
		exposed = t.spec.Expose.Service
		if _, ok := services[exposed]; !ok && (len(t.spec.Hostnames) > 0 || len(t.spec.Publish) > 0) {
			return fmt.Errorf("expose.service %q is not a service in the compose file", exposed)
		}
	}

	for _, p := range t.appPorts {
		if _, ok := services[p.Service]; !ok {
			field := "routes"
			if p.Private {
				field = "private"
			}
			return fmt.Errorf("%s: service %q is not a service in the compose file", field, p.Service)
		}
	}

	if t.hosts, err = d.usesHosts(t.spec); err != nil {
		return err
	}
	override, err := t.composeOverride(services, exposed)
	if err != nil {
		return err
	}

	env, err := stackEnv(t, root, composePath)
	if err != nil {
		return err
	}

	logins, err := d.dockerConfigJSON(t.pull)
	if err != nil {
		return err
	}
	for path, data := range map[string][]byte{
		filepath.Join(projectDir, ".env"):             env,
		filepath.Join(work, "docktrine.override.yml"): override,
	} {
		if err := writeShared(path, data); err != nil {
			return err
		}
	}
	// The registries' logins are for pulling, not for reading the stack
	if err := os.Mkdir(filepath.Join(work, "config"), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(work, "config", "config.json"), logins, 0600); err != nil {
		return err
	}

	own, environ := t.composeCommand(work, composePath)
	base := append(append([]string{}, own...), "-f", filepath.Join(work, "docktrine.override.yml"))

	cli, err := connect(t.server)
	if err != nil {
		return err
	}
	defer cli.Close()

	// Before anything on the node changes
	doc, err := composeConfig(ctx, environ, own)
	if err != nil {
		return err
	}
	if err := checkBuilds(doc, root); err != nil {
		return err
	}
	if err := d.CheckPull(t.pull, composeRefs(doc)...); err != nil {
		return err
	}
	if !t.hostAccess {
		stackRoot := ""
		if t.spec.Source != nil {
			stackRoot = root
		}
		reasons := composeHostAccessOf(ctx, cli, t, doc, stackRoot)
		if reasons = append(specHostAccess(t.spec), reasons...); len(reasons) > 0 {
			return t.hostAccessError(reasons)
		}
	}

	if err := d.checkMinimum(t, doc, log); err != nil {
		return err
	}
	var inGVisor []string
	if t.spec.Security != nil {
		if inGVisor, err = checkSandboxStack(doc, *t.spec.Security); err != nil {
			return err
		}
	}
	if len(inGVisor) > 0 {
		if err := checkSandboxNode(ctx, cli, t.server); err != nil {
			return err
		}
	}

	if err := checkNodeCPUs(ctx, cli, t.server.Name, stackResources(t.spec.Resources, doc), log); err != nil {
		return err
	}

	bridge, err := ensureNetworkOn(ctx, t)
	if err != nil {
		return err
	}
	if err := d.recordBridge(t, bridge); err != nil {
		return err
	}

	if len(inGVisor) > 0 {
		if t.resolver, err = ensureResolver(ctx, cli, d.cfg.AgentImage, t.workload()); err != nil {
			return err
		}
	}

	// A backup, when this deploy calls for one, comes before anything on
	// the node changes, the stack's files included
	running, err := d.runningDeployment(t.spec.App, t.spec.Environment)
	if err != nil {
		return err
	}
	var runningSpec *manifest.Spec
	if running != nil {
		runningSpec = running.Spec
	}
	backedUp := false
	backup := func(reason string) error {
		if reason == "" || backedUp {
			return nil
		}
		backedUp = true
		return d.backupBeforeDeploy(ctx, cli, t, reason, log)
	}

	// From here on compose has the node's Docker and the registries' logins,
	// so it gets the stack as resolved, not the files as they were written
	nodeDir := root
	if t.spec.Source != nil {
		nodeDir = StacksDir() + "/" + t.project()
	}
	resolved, err := resolveStack(ctx, environ, base, root, nodeDir, func(doc map[string]any) error {
		if err := t.secureStack(doc, services, log); err != nil {
			return err
		}
		if err := t.limitStack(doc, services, log); err != nil {
			return err
		}
		return d.recordGives(t, doc)
	})
	if err != nil {
		return err
	}
	resolvedPath := filepath.Join(work, "resolved.json")
	if err := writeShared(resolvedPath, resolved); err != nil {
		return err
	}
	base = []string{"compose",
		"--project-name", t.project(),
		"--project-directory", projectDir,
		"-f", resolvedPath,
	}

	waitTimeout := "120"
	if t.spec.Source != nil {
		setupWhy := ""
		if t.spec.Setup != nil {
			if setupWhy, err = d.setupReason(t.spec, t.deploymentID); err != nil {
				return err
			}
		}
		if err := backup(backupReason(t.backupPolicy(), setupWhy, versionChange(runningSpec, t.spec))); err != nil {
			return err
		}

		log.Printf("Copying the stack's files to %s on %s", nodeDir, t.server.Name)
		// The .env goes too: setup commands read it, and so does running
		// `docker compose` by hand on the node. It is only readable by root,
		// and holds nothing the containers' own environment doesn't.
		if err := syncStack(ctx, cli, root, nodeDir); err != nil {
			return err
		}
		if !t.hostAccess {
			if err := checkNodeLinks(ctx, cli, t, nodeDir, resolved); err != nil {
				return err
			}
		}

		if t.spec.Setup != nil {
			if reason := setupWhy; reason == "" {
				log.Printf("Skipping the setup command: it already ran for %s", short(t.spec.Source.Commit))
			} else {
				// The command runs where the compose file is, on the node
				dir := nodeDir
				if rel := filepath.ToSlash(mustRel(root, projectDir)); rel != "." {
					dir += "/" + rel
				}
				log.Printf("Running the setup command, since %s: %s", reason, t.spec.Setup.Command)
				if err := runSetup(ctx, cli, t, dir, log); err != nil {
					return err
				}
				log.Printf("Setup finished")
				if t.spec.Setup.Force {
					// Redeploying this deployment later shouldn't force it again
					t.spec.Setup.Force = false
					if err := d.db.UpdateDeploymentSpec(t.deploymentID, t.spec.Source.Label(), t.spec); err != nil {
						return err
					}
				}
			}
		}

		// Stacks that aren't ours tend to be bigger and slower to start
		waitTimeout = "300"
		if t.spec.Setup != nil {
			waitTimeout = "600"
		}
	} else if err := backup(backupReason(t.backupPolicy(), "", versionChange(runningSpec, t.spec))); err != nil {
		return err
	}

	pull := []string{"pull", "--ignore-buildable"}
	if t.keepImages {
		pull = append(pull, "--policy", "missing")
	} else {
		log.Printf("Pulling images")
	}
	if err := runLogged(ctx, log, environ, append(base, pull...)...); err != nil {
		return fmt.Errorf("docker compose pull: %w", err)
	}
	if t.holdEnv != 0 {
		refs, err := composeImages(ctx, environ, base)
		if err != nil {
			return err
		}
		if err := d.checkHold(ctx, cli, t, refs, log); err != nil {
			return err
		}
	}
	final, err := composeConfig(ctx, environ, base)
	if err != nil {
		return err
	}
	images := composeServiceImages(final, t.project())
	if err := d.checkComposeImages(ctx, cli, t, environ, base, images, log); err != nil {
		return err
	}
	if err := t.checkStackUsers(ctx, cli, final); err != nil {
		return err
	}
	// A tag such as latest may have moved on, which only pulling tells
	if t.backupPolicy() == manifest.BackupBeforeUpgrade && !backedUp {
		containers, err := environmentContainers(ctx, cli, t.workload())
		if err != nil {
			return err
		}
		if newer := newerImages(ctx, cli, containers); len(newer) > 0 {
			if err := backup(describeNewer(newer)); err != nil {
				return err
			}
		}
	}

	if err := d.dropQuarantined(ctx, cli, t, log); err != nil {
		return err
	}

	if err := dropHalfReplaced(ctx, cli, t, log); err != nil {
		return err
	}

	log.Printf("Starting services")
	started := time.Now()
	up := append(base, "up", "--detach", "--remove-orphans", "--wait", "--wait-timeout", waitTimeout)
	if t.keepImages {
		up = append(up, "--pull", "missing")
	}
	upErr := runLogged(ctx, log, environ, up...)
	if err := checkStarted(ctx, cli, t, images); err != nil {
		return err
	}
	if upErr != nil {
		upErr = fmt.Errorf("docker compose up: %w", upErr)
	} else {
		upErr = waitComposeStable(ctx, t, started, log)
	}
	if upErr != nil {
		if len(inGVisor) > 0 && ctx.Err() == nil {
			return sandboxFailed(upErr, inGVisor...)
		}
		return upErr
	}
	if len(inGVisor) == 0 {
		dropResolver(ctx, cli, t.workload(), log)
	}

	if exposed == "" || len(t.spec.Hostnames) == 0 {
		return nil
	}
	return waitComposeRouted(ctx, t, exposed, log)
}

// halfReplacedName is what compose calls a container until the one it replaces
// is gone: that one's short ID, then the name both should have.
var halfReplacedName = regexp.MustCompile(`^([0-9a-f]{12})_`)

// halfReplaced are the containers a `compose up` that was cut off had made,
// but not started, next to the ones they were to replace. Once the old one is
// gone, only the new one knows its anonymous volumes, so it isn't among them.
func halfReplaced(containers []container.Summary) []container.Summary {
	var left []container.Summary
	for _, c := range containers {
		m := halfReplacedName.FindStringSubmatch(strings.TrimPrefix(firstName(c.Names), "/"))
		if c.State != "created" || m == nil {
			continue
		}
		for _, old := range containers {
			if old.ID != c.ID && strings.HasPrefix(old.ID, m[1]) {
				left = append(left, c)
				break
			}
		}
	}
	return left
}

// dropHalfReplaced removes them. `compose up` would remove the old containers,
// keep these and wait for them without starting them.
func dropHalfReplaced(ctx context.Context, cli *client.Client, t target, log *deployLog) error {
	list, err := cli.ContainerList(ctx, container.ListOptions{
		All:     true,
		Filters: filters.NewArgs(filters.Arg("label", "com.docker.compose.project="+t.project())),
	})
	if err != nil {
		return err
	}
	for _, c := range halfReplaced(list) {
		log.Printf("Removing %s, left by a deploy that was cut off", strings.TrimPrefix(firstName(c.Names), "/"))
		if err := cli.ContainerRemove(ctx, c.ID, container.RemoveOptions{}); err != nil && !errdefs.IsNotFound(err) {
			return fmt.Errorf("removing what a deploy that was cut off left: %w", err)
		}
	}
	return nil
}

func refSuffix(src *manifest.GitSource) string {
	switch {
	case src.Commit != "":
		return " at " + src.Commit[:min(12, len(src.Commit))]
	case src.Ref != "":
		return " (" + src.Ref + ")"
	}
	return ""
}

func mustRel(base, target string) string {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return target
	}
	return rel
}

// waitComposeStable catches services that crash right after starting.
// Without a health check, `up --wait` counts a container as ready the moment
// it runs, even if it exits a second later and restarts in a loop.
func waitComposeStable(ctx context.Context, t target, since time.Time, log *deployLog) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(stableWindow):
	}

	cli, err := connect(t.server)
	if err != nil {
		return err
	}
	defer cli.Close()

	containers, err := cli.ContainerList(ctx, container.ListOptions{
		All:     true,
		Filters: filters.NewArgs(filters.Arg("label", "com.docker.compose.project="+t.project())),
	})
	if err != nil {
		return err
	}
	failing := []string{}
	for _, c := range containers {
		inspect, err := cli.ContainerInspect(ctx, c.ID)
		if err != nil {
			continue
		}
		state := inspect.State
		// Restarts from before this deploy, of a service it left alone,
		// aren't its doing
		restartedNow := inspect.RestartCount > 0 && startedAfter(state.StartedAt, since)
		crashed := state.Status == "exited" && state.ExitCode != 0 && startedAfter(state.StartedAt, since)
		if !state.Restarting && !restartedNow && !crashed {
			continue
		}
		name := c.Labels["com.docker.compose.service"]
		if name == "" {
			name = strings.TrimPrefix(firstName(c.Names), "/")
		}
		failing = append(failing, name)
		log.Printf("Last log lines from %s:", name)
		for _, line := range tailLogs(cli, c.ID, 20) {
			log.Printf("  | %s", line)
		}
	}
	if len(failing) > 0 {
		sort.Strings(failing)
		return fmt.Errorf("%s %s crashing after starting; see the log lines above",
			strings.Join(failing, ", "), map[bool]string{true: "is", false: "are"}[len(failing) == 1])
	}
	return nil
}

func startedAfter(startedAt string, since time.Time) bool {
	at, err := time.Parse(time.RFC3339Nano, startedAt)
	return err == nil && !at.Before(since.Add(-time.Second))
}

// waitComposeRouted waits until the ingress routes to the exposed service's
// containers, so a successful deploy means its hostnames answer.
func waitComposeRouted(ctx context.Context, t target, service string, log *deployLog) error {
	cli, err := connect(t.server)
	if err != nil {
		return err
	}
	defer cli.Close()

	containers, err := cli.ContainerList(ctx, container.ListOptions{
		Filters: filters.NewArgs(
			filters.Arg("label", "com.docker.compose.project="+t.project()),
			filters.Arg("label", "com.docker.compose.service="+service),
		),
	})
	if err != nil {
		return err
	}
	ids := []string{}
	for _, c := range containers {
		ids = append(ids, c.ID)
	}

	err = waitRouted(ctx, cli, t, ids, log)
	if errors.Is(err, errNoIngressAPI) {
		return nil
	}
	if err != nil {
		// Compose has already replaced the containers; there is nothing
		// older to fall back to
		return fmt.Errorf("%w; the new containers are running but not reachable through the hostnames", err)
	}
	return nil
}

func composeServices(compose string) (map[string]any, error) {
	var parsed struct {
		Services map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(compose), &parsed); err != nil {
		return nil, fmt.Errorf("invalid compose file: %w", err)
	}
	if len(parsed.Services) == 0 {
		return nil, fmt.Errorf("compose file has no services")
	}
	return parsed.Services, nil
}

func (t target) composeOverride(services map[string]any, exposed string) ([]byte, error) {
	own := t.workload().network()
	out := map[string]any{}
	for name, raw := range services {
		labels := t.labels()
		// A label that changes every deployment would make compose recreate
		// every service, even unchanged ones; compose stops before it starts,
		// so that is downtime. The deployment is tracked in the database.
		delete(labels, LabelDeployment)
		service := map[string]any{}
		def, _ := raw.(map[string]any)
		// Every service leaves by the environment's own network, where the
		// agent's rules know it; not those on another's namespace
		if _, shared := def["network_mode"]; !shared {
			networks := map[string]any{own: map[string]any{"gw_priority": 1}}
			// Naming networks drops the implicit default, which the
			// service's siblings reach it on
			if _, listed := def["networks"]; !listed || name == exposed {
				networks["default"] = map[string]any{}
			}
			if name == exposed && !t.isolated() {
				networks[Network] = map[string]any{}
			}
			service["networks"] = networks
			// The names of what it uses. Not with network_mode, which
			// Docker refuses them with: those have their namespace's
			if len(t.hosts) > 0 {
				service["extra_hosts"] = t.hosts
			}
		}
		if name == exposed {
			for k, v := range t.routingLabels() {
				labels[k] = v
			}
			if _, shared := def["network_mode"]; !shared {
				labels[LabelShared] = "true"
			}

			if len(t.env) > 0 {
				// Compose interpolates the override too; $$ keeps a $ in a
				// value literal
				env := map[string]string{}
				for k, v := range t.env {
					env[k] = strings.ReplaceAll(v, "$", "$$")
				}
				service["environment"] = env
			}
		}
		// Compose adds these to the ports the file already publishes
		publish := t.appPortMappings(name)
		if name == exposed {
			publish = t.publish(name)
		}
		if len(publish) > 0 {
			service["ports"] = publish
		}
		service["labels"] = labels
		out[name] = service
	}

	networks := map[string]any{own: map[string]any{"external": true}}
	if exposed != "" && !t.isolated() {
		networks[Network] = map[string]any{"external": true}
	}
	return yaml.Marshal(map[string]any{"services": out, "networks": networks})
}

func dotenv(values map[string]string) []byte {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	for _, k := range keys {
		// Single quotes keep compose from interpolating the value itself.
		fmt.Fprintf(&b, "%s='%s'\n", k, strings.ReplaceAll(values[k], "'", `'\''`))
	}
	return []byte(b.String())
}

// ensureNetworkOn makes the shared network and the environment's own on
// its node, and returns the latter's bridge.
func ensureNetworkOn(ctx context.Context, t target) (string, error) {
	cli, err := connect(t.server)
	if err != nil {
		return "", err
	}
	defer cli.Close()
	if err := ensureNetwork(ctx, cli); err != nil {
		return "", err
	}
	_, bridge, err := ensureEnvNetwork(ctx, cli, t.workload())
	return bridge, err
}

// pullProgress matches the per-layer progress compose prints while pulling,
// hundreds of lines per image; the "Pull complete" and "Pulled" lines stay.
var pullProgress = regexp.MustCompile(`^[0-9a-f]{12} (Downloading|Extracting|Waiting|Verifying Checksum|Download complete|Pulling fs layer|Already exists)\b`)

// runLogged runs the docker CLI and copies its output into the deployment log.
func runLogged(ctx context.Context, log *deployLog, environ []string, args ...string) error {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = environ

	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		scanner := bufio.NewScanner(pr)
		for scanner.Scan() {
			if line := strings.TrimSpace(scanner.Text()); line != "" && !pullProgress.MatchString(line) {
				log.Printf("  | %s", line)
			}
		}
	}()

	err := cmd.Run()
	pw.Close()
	wg.Wait()
	if err != nil && strings.Contains(err.Error(), "executable file not found") {
		return fmt.Errorf("the docker CLI (with the compose plugin) must be installed on the Docktrine server")
	}
	return err
}

// composeImages lists the images a stack runs, with the services that run
// each, as `docker compose config` resolves them.
func composeImages(ctx context.Context, environ, base []string) ([]heldImage, error) {
	doc, err := composeConfig(ctx, environ, base)
	if err != nil {
		return nil, err
	}
	services, _ := doc["services"].(map[string]any)
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []heldImage
	byRef := map[string]int{}
	for _, name := range names {
		svc, _ := services[name].(map[string]any)
		ref, _ := svc["image"].(string)
		if ref == "" {
			continue
		}
		if i, ok := byRef[ref]; ok {
			out[i].services = append(out[i].services, name)
			continue
		}
		byRef[ref] = len(out)
		out = append(out, heldImage{ref: ref, services: []string{name}})
	}
	return out, nil
}

// stackFiles puts a stack's files in root: the checkout of one from Git, or
// just the compose file. It returns the path of the compose file, and the
// commit when there is one.
func stackFiles(ctx context.Context, spec *manifest.Spec, root string, log printer) (composePath, commit string, err error) {
	src := spec.Source
	if src == nil {
		composePath = filepath.Join(root, "docker-compose.yml")
		return composePath, "", writeShared(composePath, []byte(spec.Compose))
	}
	repo, _, err := splitLogin(src.Repo)
	if err != nil {
		return "", "", err
	}
	log.Printf("Fetching %s%s", repo, refSuffix(src))
	commit, dropped, err := fetchRepo(ctx, src, root)
	if err != nil {
		return "", "", err
	}
	if len(dropped) > 0 {
		log.Printf("Left out symlinks that lead out of the repository: %s", strings.Join(dropped, ", "))
	}
	file, err := findComposeFile(root, src.Path)
	if err != nil {
		return "", "", err
	}
	log.Printf("Using %s at %s", file, commit[:min(12, len(commit))])
	return filepath.Join(root, filepath.FromSlash(file)), commit, nil
}

// stackEnv is what a stack's .env holds. The repository's own stays as
// written, since its values may refer to each other; values set in Docktrine
// follow it, and the last assignment of a key wins.
func stackEnv(t target, root, composePath string) ([]byte, error) {
	env, err := os.ReadFile(filepath.Join(filepath.Dir(composePath), ".env"))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if len(env) > 0 {
		env = append(env, []byte("\n# Set in Docktrine\n")...)
	}
	if err := checkLocalFiles(root, composePath, t.env, string(env)); err != nil {
		return nil, err
	}
	return append(env, dotenv(t.env)...), nil
}

// composeCommand is how docker compose runs on the stack as it was written,
// without Docktrine's override, and the environment it runs in.
func (t target) composeCommand(work, composePath string) (own, environ []string) {
	projectDir := filepath.Dir(composePath)
	own = []string{"compose",
		"--project-name", t.project(),
		"--project-directory", projectDir,
		"-f", composePath,
	}
	return own, toolEnviron(
		"DOCKER_HOST="+t.server.Host,
		"DOCKER_CONFIG="+filepath.Join(work, "config"),
		// Not the stack's .env to choose: it could name any file here
		"COMPOSE_ENV_FILES="+filepath.Join(projectDir, ".env"),
		"COMPOSE_EXPERIMENTAL_GIT_REMOTE=false",
		"COMPOSE_EXPERIMENTAL_OCI_REMOTE=false",
	)
}
