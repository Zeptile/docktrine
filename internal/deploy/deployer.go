// Package deploy turns a manifest.Spec into running containers on a node,
// routes its hostnames through Nginx Proxy Manager, and cleans up after it.
package deploy

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/dnscheck"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/npm"
	"github.com/Zeptile/docktrine/internal/registry"
	"github.com/Zeptile/docktrine/internal/secrets"
	"github.com/distribution/reference"
	dockerregistry "github.com/docker/docker/api/types/registry"
)

const (
	// Network is the Docker network shared by app containers and the node ingress.
	Network = "docktrine"

	LabelApp        = "docktrine.app"
	LabelEnv        = "docktrine.env"
	LabelDeployment = "docktrine.deployment"
	LabelRole       = "docktrine.role"
	// On a container that's on the shared network while its node's
	// isolation is off: an image app's, or a stack's exposed service
	LabelShared = "docktrine.shared-network"

	deployTimeout = 15 * time.Minute
)

type Config struct {
	// Registry is an external registry host (optionally with a namespace),
	// e.g. "registry.example.com" or "ghcr.io/example", that the CLI pushes
	// to instead of the built-in registry.
	Registry         string      `json:"registry"`
	RegistryUser     string      `json:"-"`
	RegistryPassword string      `json:"-"`
	NPM              *npm.Client `json:"-"`
	// Checks that hostnames resolve to the gateway; nil skips the check
	DNS *dnscheck.Checker `json:"-"`
	// The built-in registry; nil when it's turned off
	Builtin *registry.Builtin `json:"-"`
	// Images pushed to the built-in registry are scanned (internal/imagescan):
	// deploy holds wait for a pushed image's scan
	ImageScanning bool `json:"-"`
	// The agent's image (docktrine-wg), which nodes run in front of Docker's
	// socket for their ingress
	AgentImage string `json:"-"`
}

// ConfigFromEnv reads the deployer settings from DOCKTRINE_* variables.
func ConfigFromEnv() Config {
	cfg := Config{
		Registry:         strings.TrimRight(os.Getenv("DOCKTRINE_REGISTRY"), "/"),
		RegistryUser:     os.Getenv("DOCKTRINE_REGISTRY_USER"),
		RegistryPassword: os.Getenv("DOCKTRINE_REGISTRY_PASSWORD"),
		DNS:              dnscheck.FromEnv(),
	}

	if url := os.Getenv("DOCKTRINE_NPM_URL"); url != "" {
		cfg.NPM = npm.New(url, os.Getenv("DOCKTRINE_NPM_EMAIL"), os.Getenv("DOCKTRINE_NPM_PASSWORD"))
		cfg.NPM.LetsEncryptEmail = os.Getenv("DOCKTRINE_LETSENCRYPT_EMAIL")
		if id, err := strconv.ParseInt(os.Getenv("DOCKTRINE_NPM_CERTIFICATE_ID"), 10, 64); err == nil {
			cfg.NPM.CertificateID = id
		}
	}
	return cfg
}

type Deployer struct {
	db  *database.DB
	box *secrets.Box
	cfg Config
	mu  sync.Mutex
	// The gateway's load balancer; nil routes through NPM only
	lb LoadBalancer
	// Opens routes' node ports on nodes; nil without the WireGuard hub
	nodeFirewall NodeFirewall
	// Links the managed databases a deploy declares; nil without them
	databases Databases

	updates *updateState
	// Dynamic routes' backends that drain, from the replica rows
	// (PrepareRoutes)
	drainMu   sync.Mutex
	drainKeys map[string]bool
	// What each environment is busy with besides deploying, such as a
	// backup or a restore, by <app>-<env>
	ops map[string]string
	// Backups on their way to destinations, by their ID (backupcopies.go)
	copies map[int64]*copying
	// Why the daily backup of an environment didn't start (backupdaily.go)
	dailyErrs map[appEnv]string
	// Held while old backups are deleted
	pruning sync.Mutex
	// Ends the running deploy of an environment, by its ID (quarantine.go)
	cancels map[int64]context.CancelFunc
	// One per environment that was in quarantine
	quarantineLocks sync.Map
	// Which nodes have gVisor, by name (sandbox.go)
	sandboxNodes sync.Map
	// Held while a security trial starts
	trialMu sync.Mutex
	// The deployments running in the background
	running sync.WaitGroup
}

// Wait returns once the deployments started so far have ended, for tests to
// clean up after them.
func (d *Deployer) Wait() { d.running.Wait() }

func New(db *database.DB, box *secrets.Box, cfg Config) *Deployer {
	d := &Deployer{db: db, box: box, cfg: cfg, updates: newUpdateState(), ops: map[string]string{}, copies: map[int64]*copying{}, cancels: map[int64]context.CancelFunc{}}
	if cfg.DNS != nil && cfg.DNS.NoRecord == nil {
		d.cfg.DNS.NoRecord = d.privateWithoutRecord
	}
	return d
}

// privateWithoutRecord says whether host is a private hostname (http: {
// private: true }) whose certificate comes over DNS-01: it needs no
// public address record (dnscheck.Checker.NoRecord).
func (d *Deployer) privateWithoutRecord(host string) bool {
	s, err := d.db.GetLBSettings()
	if err != nil || s.DNSProvider == "" {
		return false
	}
	routes, err := d.db.ListLBRoutes()
	if err != nil {
		return false
	}
	for _, r := range routes {
		if r.Enabled && r.IsPrivateHTTP() && slices.Contains(r.Hostnames, host) {
			return true
		}
	}
	return false
}

// DNS checks hostnames against the gateway; nil if it isn't set up.
func (d *Deployer) DNS() *dnscheck.Checker {
	return d.cfg.DNS
}

func (d *Deployer) Config() Config {
	return d.cfg
}

// Start records a deployment and runs it in the background. Progress is
// appended to the deployment's log, which clients poll.
// hostAccess says whether whoever deploys holds apps.deploy_host on it;
// without it, a deploy that reaches past its own containers and volumes is
// refused (see hostaccess.go).
func (d *Deployer) Start(spec *manifest.Spec, createdBy string, hostAccess bool) (*database.Deployment, error) {
	return d.start(spec, createdBy, startOptions{hostAccess: hostAccess})
}

// StartAs is Start with what whoever deploys may do on each node.
func (d *Deployer) StartAs(spec *manifest.Spec, createdBy string, by Access) (*database.Deployment, error) {
	return d.start(spec, createdBy, startOptions{by: by})
}

// StartFile is StartAs for a deploy of docktrine.yaml: load balancing
// changed since the last one goes back to what the file says.
func (d *Deployer) StartFile(spec *manifest.Spec, createdBy string, by Access) (*database.Deployment, error) {
	return d.start(spec, createdBy, startOptions{by: by, fromFile: true})
}

// Access is what whoever deploys an environment may do on a node, by the
// node's name. A nil func allows every node.
type Access struct {
	// Deploy it there
	Deploy func(server string) bool
	// Use host access there (apps.deploy_host)
	Host func(server string) bool
	// They didn't confirm lately that it's them: host access is refused
	// with ErrUnconfirmed even where Host allows it
	Unconfirmed bool
	// Pull a repository of the built-in registry (registry.pull), on any node
	Pull func(repo string) bool
	// Link the environment to a managed database without anyone else's
	// approval. A nil func allows none
	Database func(*database.ManagedDatabase) bool
}

// environmentReplicas are an existing environment's replicas; none for a
// new one.
func (d *Deployer) environmentReplicas(app, env string) ([]database.Replica, error) {
	e, err := d.db.GetEnvironment(app, env)
	if err != nil || e == nil {
		return nil, err
	}
	return d.db.ListReplicas(e.ID)
}

type startOptions struct {
	// The deployer may use host access
	hostAccess bool
	// They would if they had confirmed that it's them (Access.Unconfirmed)
	unconfirmed bool
	// Redeploying what a restored backup was taken with: the data is
	// already what the deployment expects
	skipBackup bool
	// What they may do on each node, when that decides hostAccess and
	// where replicas go
	by Access
	// Where a replicated deploy's replicas go; nil for one replica
	schedule *Schedule
	// A deploy of docktrine.yaml (StartFile)
	fromFile bool
	// It lifts the environment's quarantine: what's there is removed without
	// running again (LiftWithDeploy)
	clean bool
	// The same version as runs: images that are on the node aren't pulled
	// again (trial.go)
	keepImages bool
}

func (d *Deployer) start(spec *manifest.Spec, createdBy string, opts startOptions) (*database.Deployment, error) {
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	if err := d.checkReplicated(spec); err != nil {
		return nil, err
	}
	if err := d.CheckPull(opts.by.Pull, append(rawComposeImages(spec.Compose), spec.Image)...); err != nil {
		return nil, err
	}
	if err := d.checkConfirmed(spec, opts.by); err != nil {
		return nil, err
	}
	// Held while scheduling too, so two deploys don't place replicas from
	// the same rows
	d.mu.Lock()
	defer d.mu.Unlock()

	// Several replicas, or scaling back to one, go through the scheduler
	spec, err := d.withSecurity(spec)
	if err != nil {
		return nil, err
	}
	if !opts.clean {
		e, err := d.db.GetEnvironment(spec.App, spec.Environment)
		if err != nil {
			return nil, err
		}
		if err := refuseQuarantined(e); err != nil {
			return nil, err
		}
	}
	existing, err := d.environmentReplicas(spec.App, spec.Environment)
	if err != nil {
		return nil, err
	}
	envSpec := spec
	var goesTo []string
	if replicated(spec, existing) {
		sched, err := d.schedule(spec, existing, opts.by.Deploy)
		if err != nil {
			return nil, err
		}
		opts.schedule, goesTo = sched, sched.Servers()
		if opts.by.Host != nil {
			opts.hostAccess = true
			for _, p := range sched.Replicas {
				opts.hostAccess = opts.hostAccess && opts.by.Host(p.Server)
			}
		}
		// The environment's server stays where replica 1 runs
		upsert := *spec
		upsert.Node = sched.Replicas[0].Server
		if e, err := d.db.GetEnvironment(spec.App, spec.Environment); err == nil && e != nil {
			upsert.Node = e.Server
		}
		envSpec = &upsert
	} else {
		server, err := d.db.ResolveServer(spec.Node)
		if err != nil {
			return nil, err
		}
		goesTo = []string{server.Name}
		if opts.by.Host != nil {
			opts.hostAccess = opts.by.Host(server.Name)
		}
	}
	if opts.by.Unconfirmed {
		opts.hostAccess, opts.unconfirmed = false, opts.hostAccess
	}
	reasons, err := d.allReasons(spec, goesTo)
	if err != nil {
		return nil, err
	}
	if len(reasons) > 0 && !opts.hostAccess {
		return nil, target{unconfirmed: opts.unconfirmed}.hostAccessError(reasons)
	}
	if len(specHostAccess(spec)) > 0 {
		if opts.schedule != nil && opts.by.Host != nil {
			// Lost replicas only move where they may use host access too
			opts.schedule.allowed = slices.DeleteFunc(opts.schedule.allowed, func(s string) bool { return !opts.by.Host(s) })
		}
	}
	if err := d.projectFree(spec); err != nil {
		return nil, err
	}

	if busy := d.ops[spec.App+"-"+spec.Environment]; busy != "" {
		return nil, fmt.Errorf("%s/%s can't deploy now: %s", spec.App, spec.Environment, busy)
	}

	env, err := d.db.UpsertEnvironment(envSpec)
	if err != nil {
		return nil, err
	}
	active, err := d.db.HasActiveDeployment(env.ID)
	if err != nil {
		return nil, err
	}
	if active {
		return nil, fmt.Errorf("a deployment of %s/%s is already in progress", spec.App, spec.Environment)
	}

	dep, err := d.db.CreateDeployment(env, spec, createdBy)
	if err != nil {
		return nil, err
	}

	if opts.clean {
		if err := d.db.SetQuarantineState(env.ID, database.QuarantineDeploying, createdBy, dep.ID, time.Now()); err != nil {
			d.db.SetDeploymentStatus(dep.ID, database.DeploymentFailed, err.Error())
			return nil, err
		}
	}

	d.running.Go(func() {
		d.run(env, dep, opts)
		d.settleAfter(spec.App, spec.Environment)
	})
	return dep, nil
}

// Rollback redeploys the spec of an earlier deployment, by default the last
// successful one before the current deployment.
func (d *Deployer) Rollback(env *database.Environment, toID int64, createdBy string, by Access) (*database.Deployment, error) {
	var target *database.Deployment

	if toID != 0 {
		dep, err := d.db.GetDeployment(toID)
		if err != nil {
			return nil, err
		}
		if dep == nil || dep.EnvironmentID != env.ID {
			return nil, fmt.Errorf("deployment %d not found for %s/%s", toID, env.App, env.Name)
		}
		target = dep
	} else {
		history, err := d.db.ListDeployments(env.ID, 50)
		if err != nil {
			return nil, err
		}
		for i := range history {
			dep := &history[i]
			isCurrent := env.CurrentDeploymentID != nil && dep.ID == *env.CurrentDeploymentID
			if dep.Status == database.DeploymentSucceeded && !isCurrent {
				target = dep
				break
			}
		}
		if target == nil {
			return nil, fmt.Errorf("no earlier successful deployment to roll back to")
		}
	}

	return d.StartAs(target.Spec, createdBy+fmt.Sprintf(" (rollback to #%d)", target.ID), by)
}

type deployLog struct {
	db *database.DB
	id int64
}

func (l *deployLog) Printf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	logger.Info(fmt.Sprintf("deployment #%d: %s", l.id, line))
	if err := l.db.AppendDeploymentLog(l.id, line); err != nil {
		logger.Error(err, "Failed to append deployment log")
	}
}

func (d *Deployer) run(env *database.Environment, dep *database.Deployment, opts startOptions) {
	log := &deployLog{db: d.db, id: dep.ID}
	spec := dep.Spec

	fail := func(err error) {
		if q, qerr := d.db.GetQuarantine(env.ID); qerr == nil && q != nil && q.State == database.QuarantineOn {
			err = fmt.Errorf("cut short, since %s/%s was put in quarantine: %w", env.App, env.Name, err)
		}
		log.Printf("FAILED: %v", err)
		if dbErr := d.db.SetDeploymentStatus(dep.ID, database.DeploymentFailed, err.Error()); dbErr != nil {
			logger.Error(dbErr, "Failed to update deployment status")
		}
	}

	defer func() {
		if r := recover(); r != nil {
			fail(fmt.Errorf("internal error: %v", r))
		}
	}()

	if err := d.db.SetDeploymentStatus(dep.ID, database.DeploymentRunning, ""); err != nil {
		logger.Error(err, "Failed to update deployment status")
	}
	// Its databases are there, and their secrets set
	if err := d.linkDatabases(spec, dep.CreatedBy, opts, log); err != nil {
		fail(err)
		return
	}
	// What it's coming to use is open before its containers start
	defer d.deployingUses(spec, log)()

	if opts.schedule != nil {
		each := deployTimeout
		if spec.Setup != nil {
			each = setupDeployTimeout
		}
		ctx, cancel := context.WithTimeout(context.Background(), each*time.Duration(len(opts.schedule.Replicas)+len(opts.schedule.Remove)))
		defer cancel()
		ctx, done := d.cancellable(ctx, env.ID)
		defer done()
		message, err := d.runReplicas(ctx, env, dep, opts, log)
		if err != nil {
			fail(err)
			return
		}
		log.Printf("Deployment succeeded")
		if err := d.db.SetDeploymentStatus(dep.ID, database.DeploymentSucceeded, message); err != nil {
			logger.Error(err, "Failed to update deployment status")
		}
		d.running.Go(func() { d.checkAfterDeploy(spec.App, spec.Environment) })
		return
	}

	server, err := d.db.ResolveServer(spec.Node)
	if err != nil {
		fail(err)
		return
	}

	vars, err := d.environmentVariables(spec)
	if err != nil {
		fail(err)
		return
	}

	timeout := deployTimeout
	if spec.Setup != nil {
		timeout = setupDeployTimeout
	}
	// Room for a backup first, of volumes that may be big
	if policy := spec.BackupBefore(); policy == manifest.BackupBeforeUpgrade || (policy == manifest.BackupBeforeSetup && spec.Setup != nil) {
		timeout += time.Hour
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	ctx, done := d.cancellable(ctx, env.ID)
	defer done()

	target := target{server: server, spec: spec, deploymentID: dep.ID, env: vars, skipBackup: opts.skipBackup, adoption: env.Adoption, hostAccess: opts.hostAccess, unconfirmed: opts.unconfirmed, pull: opts.by.Pull, holdEnv: env.ID, clean: opts.clean, keepImages: opts.keepImages}
	log.Printf("Deploying %s/%s to %s", spec.App, spec.Environment, server.Name)
	d.logUses(spec, log)

	// Hostnames first: a route the load balancer refuses fails the deploy
	// while the old containers still serve
	router, err := d.router()
	if err != nil {
		fail(err)
		return
	}
	// tcp and udp ports too, published on the node at ports the plan picks
	plan, err := d.planAppRoutes(ctx, env, spec, server)
	if err != nil {
		fail(err)
		return
	}
	target.appPorts = plan.ports
	for _, w := range publishWarnings(spec, server.Name, plan.ports) {
		log.Printf("Note: %s", w)
	}
	routes, err := router.Routes(ctx, routing{env: env, spec: spec, server: server, deploymentID: dep.ID, log: log, l4: plan.routes, file: opts.fromFile})
	if err != nil {
		fail(err)
		return
	}

	if spec.Compose != "" || spec.Source != nil {
		err = d.deployCompose(ctx, target, log)
	} else {
		err = d.deployImage(ctx, target, log)
	}
	if err == nil {
		err = d.setCurrent(env.ID, dep.ID, opts.fromFile)
	}
	if err != nil {
		routes.Rollback()
		fail(err)
		return
	}

	message := routes.Commit()
	if message != "" {
		log.Printf("WARNING: %s", message)
	}
	// Who it may open, and who may open it, as it now says
	d.syncServices(ctx, log)

	log.Printf("Deployment succeeded")
	if err := d.db.SetDeploymentStatus(dep.ID, database.DeploymentSucceeded, message); err != nil {
		logger.Error(err, "Failed to update deployment status")
	}
	// What it now runs may be the newest, or not; the last check was about
	// what it replaced
	d.running.Go(func() { d.checkAfterDeploy(spec.App, spec.Environment) })
}

// setCurrent records a deploy that succeeded; one of docktrine.yaml also
// drops the load balancing changed since the last one.
func (d *Deployer) setCurrent(envID, depID int64, file bool) error {
	if file {
		return d.db.SetDeployedFile(envID, depID)
	}
	return d.db.SetCurrentDeployment(envID, depID)
}

// target is everything a deploy strategy needs.
type target struct {
	server       *database.Server
	spec         *manifest.Spec
	deploymentID int64
	env          map[string]string
	// Don't back up first, whatever the spec says
	skipBackup bool
	// What's there is in quarantine: it's removed first (dropQuarantined)
	clean bool
	// Don't pull images that are on the node (startOptions)
	keepImages bool
	// What the environment took over in place, if anything: its project
	// name and volumes stay as they were
	adoption *database.Adoption
	// Whoever deploys may use host access
	hostAccess bool
	// They hold it, but have to confirm that it's them first
	unconfirmed bool
	// The repositories whoever deploys may pull; nil for all, as when
	// Docktrine starts again what was allowed when it was deployed
	pull func(repo string) bool
	// Ports published for tcp and udp routes, on the node's private address
	appPorts []appPort
	// The environment whose deploy hold applies (holds.go); 0 for none, as
	// for replacing a lost replica or rolling back a failed deploy
	holdEnv int64
	// Host entries of what it uses, name:address, for the compose
	// override
	hosts []string
	// The address of the resolver of its containers in gVisor (sandbox.go)
	resolver string
}

// backupPolicy is when this deploy backs up first.
func (t target) backupPolicy() string {
	if t.skipBackup {
		return manifest.BackupNever
	}
	return t.spec.BackupBefore()
}

// project is the compose project the environment runs as, which also
// names its containers, volumes and routes: <app>-<env>, or the project an
// adopted stack already ran as.
func (t target) project() string {
	return t.workload().project
}

// isolated is whether the node's isolation is on: its apps aren't on the
// shared network.
func (t target) isolated() bool { return t.server != nil && t.server.Isolated }

func (t target) labels() map[string]string {
	return map[string]string{
		LabelApp:        t.spec.App,
		LabelEnv:        t.spec.Environment,
		LabelDeployment: strconv.FormatInt(t.deploymentID, 10),
	}
}

// routingLabels tells the node ingress (Traefik) which hostnames go to a container.
func (t target) routingLabels() map[string]string {
	if len(t.spec.Hostnames) == 0 {
		return map[string]string{}
	}
	rules := []string{}
	for _, host := range t.spec.Hostnames {
		rules = append(rules, fmt.Sprintf("Host(`%s`)", host))
	}
	router := t.project()
	return map[string]string{
		"traefik.enable":                                                "true",
		"traefik.docker.network":                                        t.workload().network(),
		"traefik.http.routers." + router + ".rule":                      strings.Join(rules, " || "),
		"traefik.http.routers." + router + ".entrypoints":               "web",
		"traefik.http.routers." + router + ".middlewares":               router + "-retry",
		"traefik.http.middlewares." + router + "-retry.retry.attempts":  "3",
		"traefik.http.services." + router + ".loadbalancer.server.port": strconv.Itoa(t.spec.Port),
	}
}

// secretScope is the environment name secrets are stored under. All preview
// instances of an app share the secrets set for "preview".
func secretScope(spec *manifest.Spec) string {
	if spec.Preview {
		return manifest.PreviewEnvironment
	}
	return spec.Environment
}

func (d *Deployer) environmentVariables(spec *manifest.Spec) (map[string]string, error) {
	values := map[string]string{}
	for k, v := range spec.Env {
		values[k] = v
	}
	// Linked databases' connection strings, listed or not. A preview has
	// its own, not the ones previews share
	linked, err := d.db.ManagedLinkSecrets(spec.App, spec.Environment)
	if err != nil {
		return nil, err
	}
	for key, encrypted := range linked {
		if values[key], err = d.box.Decrypt(encrypted); err != nil {
			return nil, err
		}
	}
	if len(spec.Secrets) == 0 {
		return values, nil
	}

	stored, err := d.db.GetSecretValues(spec.App, secretScope(spec))
	if err != nil {
		return nil, err
	}

	missing := []string{}
	for _, key := range spec.Secrets {
		if _, ok := linked[key]; ok {
			continue
		}
		encrypted, ok := stored[key]
		if !ok {
			if name := databaseOf(spec, key); name != "" {
				return nil, fmt.Errorf("%s is the connection string of the database %s, which %s/%s isn't linked to yet", key, name, spec.App, spec.Environment)
			}
			missing = append(missing, key)
			continue
		}
		value, err := d.box.Decrypt(encrypted)
		if err != nil {
			return nil, err
		}
		values[key] = value
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing secrets for %s/%s: %s (set them with `docktrine secrets set`)",
			spec.App, secretScope(spec), strings.Join(missing, ", "))
	}
	return values, nil
}

// registryAuth returns the encoded credentials for images in the built-in
// registry, or in the external one.
func (d *Deployer) registryAuth(image string) string {
	var config dockerregistry.AuthConfig
	if repo, ok := d.builtinRepo(image); ok {
		b := d.cfg.Builtin
		config = dockerregistry.AuthConfig{
			Username:      "docktrine",
			Password:      b.PullCredential(repo),
			ServerAddress: imageHost(image),
		}
	} else {
		host := d.registryHost()
		if host == "" || d.cfg.RegistryUser == "" || !strings.HasPrefix(image, host+"/") {
			return ""
		}
		config = dockerregistry.AuthConfig{
			Username:      d.cfg.RegistryUser,
			Password:      d.cfg.RegistryPassword,
			ServerAddress: host,
		}
	}
	auth, err := dockerregistry.EncodeAuthConfig(config)
	if err != nil {
		return ""
	}
	return auth
}

func (d *Deployer) registryHost() string {
	host, _, _ := strings.Cut(d.cfg.Registry, "/")
	return host
}

// ImageRegistry is where images Docktrine builds go: the external registry
// if one is set, else the built-in one, at host (where the request came
// in) when DOCKTRINE_URL isn't set. Empty when there's neither.
func (d *Deployer) ImageRegistry(host string) string {
	if d.cfg.Registry != "" {
		return d.cfg.Registry
	}
	if d.cfg.Builtin == nil {
		return ""
	}
	if d.cfg.Builtin.Public != "" || host == "" {
		return d.cfg.Builtin.Default()
	}
	return host
}

// imageHost is the registry host of an image reference.
func imageHost(image string) string {
	named, err := reference.ParseNormalizedNamed(strings.TrimSpace(image))
	if err != nil {
		return ""
	}
	return reference.Domain(named)
}

// dockerConfigJSON is a docker CLI config.json holding the registry logins,
// used when shelling out to docker compose. The built-in registry's only
// opens the repositories pull allows.
func (d *Deployer) dockerConfigJSON(pull func(repo string) bool) ([]byte, error) {
	auths := map[string]any{}
	if host := d.registryHost(); host != "" && d.cfg.RegistryUser != "" {
		token := base64.StdEncoding.EncodeToString([]byte(d.cfg.RegistryUser + ":" + d.cfg.RegistryPassword))
		auths[host] = map[string]string{"auth": token}
	}
	if b := d.cfg.Builtin; b != nil {
		repos, err := d.pullGrants(pull)
		if err != nil {
			return nil, err
		}
		token := base64.StdEncoding.EncodeToString([]byte("docktrine:" + b.PullCredential(repos...)))
		for _, host := range []string{b.Public, "localhost:" + b.Port, "127.0.0.1:" + b.Port} {
			if host != "" {
				auths[host] = map[string]string{"auth": token}
			}
		}
	}
	return json.Marshal(map[string]any{"auths": auths})
}

// Destroy removes everything an environment runs: its routes, containers,
// and with purge also its volumes. The environment record is deleted.
// Backups are kept unless deleteBackups says otherwise, since they are
// what's left of the data once it's purged. Purging never removes volumes
// the environment adopted from an import; the result lists them. One in
// quarantine is only destroyed when quarantined says so.
func (d *Deployer) Destroy(env *database.Environment, purge, deleteBackups, quarantined bool) (*Purged, error) {
	if now, err := d.db.GetEnvironment(env.App, env.Name); err != nil {
		return nil, err
	} else if err := refuseQuarantined(now); err != nil && !quarantined {
		return nil, err
	}
	server, err := d.db.ResolveServer(env.Server)
	if err != nil {
		return nil, err
	}
	if busy := d.Busy(env.App, env.Name); busy != "" {
		return nil, fmt.Errorf("%s/%s can't be destroyed now: %s", env.App, env.Name, busy)
	}

	if err := d.reachReplicas(env); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// Stacks from Git keep files on the node, which purging removes too
	stackFiles := false
	if purge {
		history, err := d.db.ListDeployments(env.ID, 1000)
		if err != nil {
			return nil, err
		}
		for _, dep := range history {
			if dep.Spec != nil && dep.Spec.Source != nil {
				stackFiles = true
				break
			}
		}
	}

	// Routes first, so nothing routes to containers that are gone
	if err := d.removeRoutes(ctx, env); err != nil {
		return nil, err
	}
	if err := d.removeReplicas(ctx, env, purge); err != nil {
		return nil, err
	}
	purged, err := d.removeWorkload(ctx, server, workloadOf(env), purge, stackFiles)
	if err != nil {
		return purged, err
	}
	// Only once the rest is gone, so a failed destroy leaves the backups
	if deleteBackups {
		backups, err := d.db.ListBackups(env.App, env.Name)
		if err != nil {
			return purged, err
		}
		for i := range backups {
			if err := d.DeleteBackup(&backups[i]); err != nil {
				return purged, fmt.Errorf("deleting backup #%d: %w", backups[i].ID, err)
			}
		}
	}
	if err := d.db.DeleteEnvironment(env.ID); err != nil {
		return purged, err
	}
	// Its links go with it, as consumer and as provider
	d.syncServices(ctx, nil)
	if d.databases != nil {
		d.databases.EnvironmentGone()
	}
	return purged, nil
}

// StartJanitor periodically destroys preview environments past their TTL.
func (d *Deployer) StartJanitor(ctx context.Context, interval time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			d.reapPreviews()
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (d *Deployer) reapPreviews() {
	expired, err := d.db.ListExpiredPreviews(time.Now())
	if err != nil {
		logger.Error(err, "Failed to list expired previews")
		return
	}
	for i := range expired {
		env := &expired[i]
		// Kept for whoever put it there
		if env.Quarantine != "" {
			continue
		}
		active, err := d.db.HasActiveDeployment(env.ID)
		if err != nil || active {
			continue
		}
		logger.Info(fmt.Sprintf("Preview %s/%s expired, destroying", env.App, env.Name))
		// A preview's data, backups included, goes with it
		if _, err := d.Destroy(env, true, true, false); err != nil {
			logger.Error(err, fmt.Sprintf("Failed to destroy preview %s/%s", env.App, env.Name))
		}
	}
}

// projectFree refuses a deploy whose compose project, which names its
// containers and volumes, is another environment's: "shop" / "prod-db" and
// "shop-prod" / "db" would both be shop-prod-db, and each deploy would take
// over the other's containers.
func (d *Deployer) projectFree(spec *manifest.Spec) error {
	envs, err := d.db.ListEnvironments()
	if err != nil {
		return err
	}
	project := strings.ToLower(newWorkload(spec.App, spec.Environment, nil).project)
	for i := range envs {
		e := &envs[i]
		if e.App == spec.App && e.Name == spec.Environment {
			// Its own project, adopted or not
			return nil
		}
	}
	for i := range envs {
		e := &envs[i]
		if strings.ToLower(workloadOf(e).project) == project {
			return fmt.Errorf("%s/%s would run as %s, which %s/%s already runs as; pick another app or environment name", spec.App, spec.Environment, project, e.App, e.Name)
		}
	}
	return nil
}
