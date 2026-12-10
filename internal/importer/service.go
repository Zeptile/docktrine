package importer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/docker"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/portainer"
	"github.com/Zeptile/docktrine/internal/secrets"
	"github.com/docker/docker/client"
)

// PlanLifetime is how long an analysis can be applied. Its secret values
// are only kept in memory, and only for this long.
const PlanLifetime = 30 * time.Minute

// Node is what the import reads on a Docktrine server: only ever reads.
type Node interface {
	// EngineID and hostname of the server's Docker engine
	Engine(ctx context.Context) (id, hostname string, err error)
	// Inspect a container: its ID and whether it exists
	ContainerID(ctx context.Context, id string) (string, bool, error)
	// When a volume was created, and whether it exists
	VolumeCreated(ctx context.Context, name string) (string, bool, error)
	Close() error
}

// Service runs imports. Plans and runs are kept in memory only.
type Service struct {
	db       *database.DB
	deployer *deploy.Deployer
	box      *secrets.Box
	// Opens a server's Docker engine; tests replace it
	connect func(*database.Server) (Node, error)

	mu    sync.Mutex
	plans map[string]*Plan
	runs  map[string]*Run
	order []string
	// The run in progress, if any: one at a time
	active string
}

func New(db *database.DB, deployer *deploy.Deployer, box *secrets.Box) *Service {
	return &Service{
		db: db, deployer: deployer, box: box,
		connect: connectNode,
		plans:   map[string]*Plan{},
		runs:    map[string]*Run{},
	}
}

type dockerNode struct{ cli *client.Client }

func connectNode(s *database.Server) (Node, error) {
	cli, err := docker.Connect(s, client.WithTimeout(20*time.Second))
	if err != nil {
		return nil, err
	}
	return &dockerNode{cli: cli}, nil
}

func (n *dockerNode) Engine(ctx context.Context) (string, string, error) {
	info, err := n.cli.Info(ctx)
	return info.ID, info.Name, err
}

func (n *dockerNode) ContainerID(ctx context.Context, id string) (string, bool, error) {
	c, err := n.cli.ContainerInspect(ctx, id)
	if client.IsErrNotFound(err) {
		return "", false, nil
	}
	return c.ID, err == nil, err
}

func (n *dockerNode) VolumeCreated(ctx context.Context, name string) (string, bool, error) {
	v, err := n.cli.VolumeInspect(ctx, name)
	if client.IsErrNotFound(err) {
		return "", false, nil
	}
	return v.CreatedAt, err == nil, err
}

func (n *dockerNode) Close() error { return n.cli.Close() }

// AnalyzeRequest is where Portainer is. The token is used for this
// analysis only and never stored.
type AnalyzeRequest struct {
	URL      string `json:"url"`
	Token    string `json:"token"`
	Insecure bool   `json:"insecure"`
}

func newID() string {
	b := make([]byte, 12)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Analyze reads Portainer and makes a plan, without changing anything.
func (s *Service) Analyze(ctx context.Context, req AnalyzeRequest) (*Plan, error) {
	c, err := portainer.New(req.URL, req.Token, req.Insecure)
	if err != nil {
		return nil, err
	}
	inv, err := portainer.Read(ctx, c)
	if err != nil {
		return nil, err
	}
	servers, err := s.serverInfos(ctx)
	if err != nil {
		return nil, err
	}
	existing, err := s.existing()
	if err != nil {
		return nil, err
	}
	plan := Build(inv, servers, existing)
	s.checkNodes(ctx, plan)

	plan.ID = newID()
	plan.ExpiresAt = plan.CreatedAt.Add(PlanLifetime)
	s.mu.Lock()
	for id, p := range s.plans {
		if time.Now().After(p.ExpiresAt) {
			delete(s.plans, id)
		}
	}
	s.plans[plan.ID] = plan
	s.mu.Unlock()
	return plan, nil
}

func (s *Service) existing() (Existing, error) {
	envs, err := s.db.ListEnvironments()
	return Existing{Environments: envs}, err
}

// serverInfos reads every Docktrine server's engine, side by side.
func (s *Service) serverInfos(ctx context.Context) ([]ServerInfo, error) {
	servers, err := s.db.GetServers()
	if err != nil {
		return nil, err
	}
	infos := make([]ServerInfo, len(servers))
	var wg sync.WaitGroup
	for i := range servers {
		infos[i].Name = servers[i].Name
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			node, err := s.connect(&servers[i])
			if err != nil {
				infos[i].Error = err.Error()
				return
			}
			defer node.Close()
			id, host, err := node.Engine(ctx)
			if err != nil {
				infos[i].Error = err.Error()
				return
			}
			infos[i].EngineID, infos[i].Hostname = id, host
		}(i)
	}
	wg.Wait()
	sort.Slice(infos, func(i, j int) bool { return infos[i].Name < infos[j].Name })
	return infos, nil
}

// checkNodes confirms, on each matched server itself, that the containers
// and volumes Portainer listed are there, so a wrong match can't adopt
// another machine's containers.
func (s *Service) checkNodes(ctx context.Context, plan *Plan) {
	for _, item := range plan.Items {
		if item.Status != StatusReady {
			continue
		}
		if err := s.verifyOnNode(ctx, item); err != nil {
			item.Status = StatusRefused
			item.Reasons = append(item.Reasons, err.Error())
			item.Spec = nil
		}
	}
}

// verifyOnNode checks an item against its server: every container by ID,
// every volume by name and creation time.
func (s *Service) verifyOnNode(ctx context.Context, item *Item) error {
	server, err := s.db.ResolveServer(item.Server)
	if err != nil {
		return err
	}
	node, err := s.connect(server)
	if err != nil {
		return fmt.Errorf("couldn't reach %s: %w", server.Name, err)
	}
	defer node.Close()
	for _, c := range item.Containers {
		id, ok, err := node.ContainerID(ctx, c.ID)
		if err != nil {
			return fmt.Errorf("couldn't read %s on %s: %w", c.Name, server.Name, err)
		}
		if !ok || id != c.ID {
			return fmt.Errorf("Portainer lists the container %s, but %s doesn't have it (anymore). Analyze again; if it still shows, the server match is wrong.", c.Name, server.Name)
		}
	}
	for _, v := range item.Volumes {
		if v.Anonymous {
			continue
		}
		created, ok, err := node.VolumeCreated(ctx, v.Name)
		if err != nil {
			return fmt.Errorf("couldn't read the volume %s on %s: %w", v.Name, server.Name, err)
		}
		if !ok {
			return fmt.Errorf("the volume %s isn't on %s", v.Name, server.Name)
		}
		if v.CreatedAt != "" && created != v.CreatedAt {
			return fmt.Errorf("the volume %s on %s isn't the one Portainer listed (created %s, not %s). Analyze again.", v.Name, server.Name, created, v.CreatedAt)
		}
	}
	return nil
}

// Plan returns a plan that hasn't expired.
func (s *Service) Plan(id string) (*Plan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.plans[id]
	if p == nil || time.Now().After(p.ExpiresAt) {
		delete(s.plans, id)
		return nil, fmt.Errorf("that analysis has expired or doesn't exist; analyze again")
	}
	return p, nil
}

// Selection is one item to take over, as a person adjusted it.
type Selection struct {
	Key         string `json:"key"`
	App         string `json:"app"`
	Environment string `json:"environment"`
	// "adopt" (default) or "redeploy"
	Mode string `json:"mode"`
	// The hostnames to route, of those found; nil keeps the plan's
	Hostnames []string `json:"hostnames"`
	// Variables kept as secrets; nil keeps the plan's
	SecretKeys []string `json:"secret_keys"`
}

type ApplyRequest struct {
	PlanID string      `json:"plan_id"`
	Items  []Selection `json:"items"`
	// Redeploy without backing up first. Required to say so explicitly.
	SkipBackup bool `json:"skip_backup"`
}

// Run statuses.
const (
	RunRunning   = "running"
	RunSucceeded = "succeeded"
	RunFailed    = "failed"
)

// Run is an import being applied, or applied.
type Run struct {
	ID         string     `json:"id"`
	PlanID     string     `json:"plan_id"`
	Source     string     `json:"source"`
	Status     string     `json:"status"`
	CreatedBy  string     `json:"created_by"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	SkipBackup bool       `json:"skip_backup"`
	// Whoever started it holds apps.deploy_host everywhere, so redeploys
	// may use host access
	HostAccess bool       `json:"host_access"`
	Items      []*RunItem `json:"items"`
}

// RunItem statuses.
const (
	ItemPending   = "pending"
	ItemChecking  = "checking"
	ItemAdopting  = "adopting"
	ItemBackingUp = "backing_up"
	ItemDeploying = "deploying"
	ItemDone      = "done"
	ItemFailed    = "failed"
)

type RunItem struct {
	Key         string   `json:"key"`
	Name        string   `json:"name"`
	Kind        string   `json:"kind"`
	App         string   `json:"app"`
	Environment string   `json:"environment"`
	Mode        string   `json:"mode"`
	Status      string   `json:"status"`
	Message     string   `json:"message,omitempty"`
	Volumes     []string `json:"volumes"`
	// The deployment that records the takeover
	AdoptedAs    *int64   `json:"adopted_as,omitempty"`
	BackupID     *int64   `json:"backup_id,omitempty"`
	DeploymentID *int64   `json:"deployment_id,omitempty"`
	Log          []string `json:"log"`

	item *Item
}

// Apply checks the selections against the plan and starts taking them
// over, one after another, in the background.
func (s *Service) Apply(req ApplyRequest, createdBy string, hostAccess bool) (*Run, error) {
	plan, err := s.Plan(req.PlanID)
	if err != nil {
		return nil, err
	}
	if len(req.Items) == 0 {
		return nil, fmt.Errorf("pick at least one item to import")
	}
	existing, err := s.existing()
	if err != nil {
		return nil, err
	}

	run := &Run{
		ID: newID(), PlanID: plan.ID, Source: plan.Source.URL, Status: RunRunning,
		CreatedBy: createdBy, StartedAt: time.Now().UTC(), SkipBackup: req.SkipBackup, HostAccess: hostAccess,
	}
	names := map[string]bool{}
	for _, sel := range req.Items {
		mode := sel.Mode
		if mode == "" {
			mode = ModeAdopt
		}
		if mode != ModeAdopt && mode != ModeRedeploy {
			return nil, fmt.Errorf("%s: mode must be adopt or redeploy", sel.Key)
		}
		item, err := plan.Rebuild(sel.Key, existing, Options{
			App: sel.App, Environment: sel.Environment, Hostnames: sel.Hostnames, SecretKeys: sel.SecretKeys,
		})
		if err != nil {
			return nil, err
		}
		if item.Status != StatusReady {
			why := strings.Join(item.Reasons, " ")
			if item.Status == StatusImported {
				why = "it is already imported as " + item.ImportedAs + "."
			}
			return nil, fmt.Errorf("%s can't be imported: %s", item.Name, why)
		}
		name := item.App + "/" + item.Environment
		if names[name] {
			return nil, fmt.Errorf("two items would both be %s; rename one", name)
		}
		names[name] = true
		volumes := []string{}
		for _, v := range item.Volumes {
			if !v.Anonymous {
				volumes = append(volumes, v.Name)
			}
		}
		run.Items = append(run.Items, &RunItem{
			Key: item.Key, Name: item.Name, Kind: item.Kind, App: item.App, Environment: item.Environment,
			Mode: mode, Status: ItemPending, Volumes: volumes, Log: []string{}, item: item,
		})
	}

	s.mu.Lock()
	if s.active != "" {
		s.mu.Unlock()
		return nil, fmt.Errorf("an import is already running")
	}
	s.active = run.ID
	s.runs[run.ID] = run
	s.order = append(s.order, run.ID)
	if len(s.order) > 20 {
		delete(s.runs, s.order[0])
		s.order = s.order[1:]
	}
	snapshot := run.copy()
	s.mu.Unlock()

	go s.run(run, plan)
	return snapshot, nil
}

// GetRun returns a copy of a run, for polling.
func (s *Service) GetRun(id string) *Run {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.runs[id]; r != nil {
		return r.copy()
	}
	return nil
}

// Runs lists recent runs, newest first.
func (s *Service) Runs() []*Run {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := []*Run{}
	for i := len(s.order) - 1; i >= 0; i-- {
		list = append(list, s.runs[s.order[i]].copy())
	}
	return list
}

func (r *Run) copy() *Run {
	c := *r
	c.Items = make([]*RunItem, len(r.Items))
	for i, it := range r.Items {
		ci := *it
		ci.Log = append([]string{}, it.Log...)
		ci.Volumes = append([]string{}, it.Volumes...)
		c.Items[i] = &ci
	}
	return &c
}

// update changes a run item under the lock.
func (s *Service) update(it *RunItem, f func(*RunItem)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(it)
}

// itemLog is where an item's progress goes: its own log, and the server's.
type itemLog struct {
	s  *Service
	it *RunItem
}

func (l itemLog) Printf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	logger.Info(fmt.Sprintf("import of %s: %s", l.it.Name, line))
	l.s.update(l.it, func(it *RunItem) { it.Log = append(it.Log, line) })
}

func (s *Service) run(run *Run, plan *Plan) {
	defer func() {
		if r := recover(); r != nil {
			logger.Error(fmt.Errorf("%v", r), "Import panicked")
		}
		s.mu.Lock()
		failed := false
		for _, it := range run.Items {
			if it.Status != ItemDone {
				failed = true
				if it.Status != ItemFailed {
					it.Status, it.Message = ItemFailed, "stopped before it ran"
				}
			}
		}
		now := time.Now().UTC()
		run.FinishedAt = &now
		run.Status = RunSucceeded
		if failed {
			run.Status = RunFailed
		}
		s.active = ""
		s.mu.Unlock()
	}()

	for _, it := range run.Items {
		log := itemLog{s: s, it: it}
		if err := s.applyItem(run, plan, it, log); err != nil {
			log.Printf("FAILED: %v", err)
			s.update(it, func(it *RunItem) { it.Status, it.Message = ItemFailed, err.Error() })
			continue
		}
		s.update(it, func(it *RunItem) { it.Status = ItemDone })
	}
}

func (s *Service) applyItem(run *Run, plan *Plan, it *RunItem, log itemLog) error {
	item := it.item
	set := func(status string) { s.update(it, func(it *RunItem) { it.Status = status }) }

	// Nothing on the node may have moved since the analysis
	set(ItemChecking)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	err := s.verifyOnNode(ctx, item)
	cancel()
	if err != nil {
		return err
	}
	if e, err := s.db.FindAdoption(From, item.Key); err != nil {
		return err
	} else if e != nil {
		return fmt.Errorf("it is already imported as %s/%s", e.App, e.Name)
	}

	set(ItemAdopting)
	for _, key := range item.SecretKeys {
		encrypted, err := s.box.Encrypt(item.secrets[key])
		if err != nil {
			return err
		}
		if err := s.db.SetSecret(item.App, item.Environment, key, encrypted); err != nil {
			return err
		}
	}
	if len(item.SecretKeys) > 0 {
		log.Printf("Stored %s as %s: %s", plural(len(item.SecretKeys), "a variable", "variables"), plural(len(item.SecretKeys), "a secret", "secrets"), strings.Join(item.SecretKeys, ", "))
	}

	adoption := &database.Adoption{
		From:    From,
		Source:  fmt.Sprintf("%s %s on %s, Portainer %s", item.Kind, item.Name, item.Endpoint, plan.Source.URL),
		Key:     item.Key,
		Project: item.Project,
		Kind:    "image",
		Volumes: it.Volumes,
	}
	if item.Kind == "stack" {
		adoption.Kind = "compose"
	}
	for _, c := range item.Containers {
		adoption.Containers = append(adoption.Containers, c.ID)
	}
	spec := *item.Spec
	_, dep, err := s.deployer.Adopt(&spec, adoption, run.CreatedBy+" (import from Portainer)", adoptLog(plan, item))
	if err != nil {
		return err
	}
	s.update(it, func(it *RunItem) { it.AdoptedAs = &dep.ID })
	log.Printf("Took over %s as %s/%s (deployment #%d), without restarting anything", item.Name, item.App, item.Environment, dep.ID)
	if it.Mode == ModeAdopt {
		return nil
	}

	env, err := s.db.GetEnvironment(item.App, item.Environment)
	if err != nil || env == nil {
		return fmt.Errorf("reading %s/%s back: %v", item.App, item.Environment, err)
	}
	if run.SkipBackup {
		log.Printf("Not backing up first, as asked")
	} else if len(it.Volumes) == 0 {
		log.Printf("Nothing to back up: it has no named volumes")
	} else {
		set(ItemBackingUp)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		b, err := s.deployer.BackupAndVerify(ctx, env, run.CreatedBy+" (import from Portainer)",
			"before its first deploy after importing it from Portainer", it.Volumes, log)
		cancel()
		if err != nil {
			return fmt.Errorf("the backup before redeploying failed, so it wasn't redeployed (it keeps running as it was): %w", err)
		}
		if b != nil {
			s.update(it, func(it *RunItem) { it.BackupID = &b.ID })
		}
	}

	set(ItemDeploying)
	redeploy := *item.Spec
	d, err := s.deployer.Start(&redeploy, run.CreatedBy+" (import from Portainer)", run.HostAccess)
	if err != nil {
		return fmt.Errorf("redeploying: %w", err)
	}
	s.update(it, func(it *RunItem) { it.DeploymentID = &d.ID })
	log.Printf("Redeploying as deployment #%d", d.ID)
	ctx, cancel = context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	d, err = s.deployer.WaitDeployment(ctx, d.ID)
	if err != nil {
		return err
	}
	if d.Status != database.DeploymentSucceeded {
		return fmt.Errorf("deployment #%d failed: %s. Its volumes are untouched; roll back to #%d to run what was imported", d.ID, d.Message, dep.ID)
	}
	log.Printf("Deployment #%d succeeded", d.ID)
	return nil
}

// adoptLog is the log of the deployment that records a takeover: where it
// came from, and what it kept.
func adoptLog(plan *Plan, item *Item) []string {
	lines := []string{
		fmt.Sprintf("Imported from Portainer %s (%s): %s %s on %s", plan.Source.URL, plan.Source.Version, item.Kind, item.Name, item.Endpoint),
		"Nothing was restarted: the containers below run as they did, and the next deploy replaces them",
	}
	for _, c := range item.Containers {
		lines = append(lines, fmt.Sprintf("  container %s (%s, %s)", c.Name, c.Image, short(c.ID)))
	}
	for _, v := range item.Volumes {
		if v.Anonymous {
			lines = append(lines, fmt.Sprintf("  anonymous volume %s at %s, kept by compose but not backed up", short(v.Name), strings.Join(v.Targets, ", ")))
		} else {
			lines = append(lines, fmt.Sprintf("  volume %s, kept by its name (created %s)", v.Name, v.CreatedAt))
		}
	}
	for _, b := range item.Binds {
		lines = append(lines, fmt.Sprintf("  directory %s at %s in %s, kept", b.Source, b.Target, b.Container))
	}
	if item.Kind == "stack" {
		lines = append(lines, fmt.Sprintf("Deploys keep the compose project %s", item.Project))
	}
	for _, c := range item.Changes {
		lines = append(lines, "Change: "+c)
	}
	for _, w := range item.Warnings {
		lines = append(lines, "Note: "+w)
	}
	return lines
}

var _ = manifest.OriginUI
