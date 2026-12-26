package deploy

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/docker"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// The keeper watches the nodes of replicated environments. A node that's
// lost has its replicas replaced on others after a grace period; one that
// comes back has the replaced ones removed, and the rest brought up to
// date. The gateway's checks moved the traffic long before: this is about
// capacity. Design: "Losing a node".

// DefaultReplaceAfter is how long a node is lost before its replicas are
// replaced: long enough for a reboot.
const DefaultReplaceAfter = 5 * time.Minute

// KeeperOptions are the keeper's times; the zero value's are the design's.
type KeeperOptions struct {
	// How often it looks
	Interval time.Duration
	// How long a node is lost before its replicas are replaced; negative
	// never replaces them
	ReplaceAfter time.Duration
	// How long a node is up before it's back, so a flapping one isn't
	Settle time.Duration
	// How long a replica fails its checks before it's an alert
	AlertAfter time.Duration
}

// KeeperOptionsFromEnv reads DOCKTRINE_REPLACE_AFTER, such as 10m; off
// never replaces lost replicas.
func KeeperOptionsFromEnv() KeeperOptions {
	var o KeeperOptions
	value := strings.TrimSpace(os.Getenv("DOCKTRINE_REPLACE_AFTER"))
	switch value {
	case "":
	case "off", "false", "never":
		o.ReplaceAfter = -1
	default:
		d, err := time.ParseDuration(value)
		if err != nil || d <= 0 {
			logger.Warn(fmt.Sprintf("DOCKTRINE_REPLACE_AFTER=%q is not a duration; replacing lost replicas after %s", value, DefaultReplaceAfter))
			break
		}
		// Sooner than this is a gateway or node restarting
		o.ReplaceAfter = max(d, time.Minute)
	}
	return o
}

func (o KeeperOptions) withDefaults() KeeperOptions {
	if o.Interval == 0 {
		o.Interval = 30 * time.Second
	}
	if o.ReplaceAfter == 0 {
		o.ReplaceAfter = DefaultReplaceAfter
	}
	if o.Settle == 0 {
		o.Settle = 2 * time.Minute
	}
	if o.AlertAfter == 0 {
		o.AlertAfter = time.Minute
	}
	return o
}

// The kind of wgnet/hub's alert for the gateway's agent not working (hub
// imports this package)
const alertHub = "network-hub"

// How long a node's Docker has to answer
const watchTimeout = 15 * time.Second

// nodeWatch is what the keeper knows of a node from its last passes.
type nodeWatch struct {
	// Passes in a row its Docker couldn't be reached
	failures int
	// Since when it's up (its handshake fresh and its Docker answering);
	// zero while it isn't
	upSince time.Time
	// Whether each environment on it, by ID, runs a container there
	running map[int64]bool
	err     error
}

// retry is the backoff of something that failed.
type retry struct {
	failures int
	next     time.Time
	err      string
	// The node it failed on
	server string
}

type keeper struct {
	d    *Deployer
	opts KeeperOptions
	now  func() time.Time
	// Connects to a node's Docker and says which of envs run a container
	// there
	look func(ctx context.Context, s *database.Server, envs []*database.Environment) (map[int64]bool, error)
	// Runs env's work; tests replace it
	work func(env *database.Environment, dep *database.Deployment, p *keepPlan)

	mu    sync.Mutex
	nodes map[string]*nodeWatch
	// By environment, or by environment and node for extra replicas
	retries map[string]*retry
	// Why each environment is short of replicas, for its alert
	short map[int64]string
}

func newKeeper(d *Deployer, opts KeeperOptions) *keeper {
	k := &keeper{d: d, opts: opts.withDefaults(), now: time.Now,
		nodes: map[string]*nodeWatch{}, retries: map[string]*retry{}, short: map[int64]string{}}
	k.look = k.lookDocker
	k.work = k.converge
	return k
}

// StartKeeper watches replicated environments until ctx ends. Installs
// without any do nothing here, not even a Docker call.
func (d *Deployer) StartKeeper(ctx context.Context, opts KeeperOptions) {
	k := newKeeper(d, opts)
	go func() {
		ticker := time.NewTicker(k.opts.Interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			if err := k.pass(ctx); err != nil {
				logger.Warn("Replicas: " + err.Error())
			}
		}
	}()
}

// keeps says whether an environment is the keeper's business: it runs on
// several nodes, or left something on a node that was lost.
func keeps(e *database.Environment) bool {
	if e.Replicated() {
		return true
	}
	n := 0
	for _, r := range e.ReplicaList {
		if r.State != database.ReplicaStopped {
			n++
		}
	}
	return n > 1
}

func (k *keeper) environments() ([]*database.Environment, error) {
	envs, err := k.d.db.ListEnvironments()
	if err != nil {
		return nil, err
	}
	if err := k.d.db.WithReplicas(envs); err != nil {
		return nil, err
	}
	var out []*database.Environment
	for i := range envs {
		if keeps(&envs[i]) {
			out = append(out, &envs[i])
		}
	}
	return out, nil
}

// pass looks at every node once, marks the lost ones and the ones that
// are back, starts whatever work that leaves, and updates the alerts.
func (k *keeper) pass(ctx context.Context) error {
	envs, err := k.environments()
	if err != nil {
		return err
	}
	if len(envs) == 0 {
		return k.alerts(nil)
	}
	servers, err := k.d.db.GetServers()
	if err != nil {
		return err
	}
	members, err := k.d.db.ListNetworkMembers()
	if err != nil {
		return err
	}
	blind, err := k.blind()
	if err != nil {
		return err
	}
	member := map[int64]wgnet.Member{}
	for _, m := range members {
		if m.ServerID != nil {
			member[*m.ServerID] = m
		}
	}

	k.watch(ctx, servers, member, envs)
	changed := false
	for i := range servers {
		s := &servers[i]
		m, on := member[s.ID]
		if !on || isLocalNode(s) {
			continue
		}
		c, err := k.judge(s, m, blind)
		if err != nil {
			return err
		}
		changed = changed || c
	}
	if c, err := k.recordHealth(envs); err != nil {
		return err
	} else if c {
		changed = true
	}
	if changed {
		for _, e := range envs {
			if e.CurrentDeploymentID != nil {
				// Off the lost node, for what reads the environment's node
				if err := k.d.db.SetEnvironmentServer(e.ID); err != nil {
					return err
				}
			}
		}
		if envs, err = k.environments(); err != nil {
			return err
		}
		// Only udp routes render differently: the others' backends are
		// checked by the gateway
		if k.d.lb != nil {
			k.d.lb.Push("replicas")
		}
	}

	if !blind {
		for _, e := range envs {
			if err := k.keep(e); err != nil {
				logger.Warn(fmt.Sprintf("Replicas of %s/%s: %v", e.App, e.Name, err))
			}
		}
	}
	return k.alerts(envs)
}

// blind says whether the gateway's end of the network is broken: every
// node looks lost then, and none is.
func (k *keeper) blind() (bool, error) {
	open, err := k.d.db.ListAlerts(false, 0)
	if err != nil {
		return false, err
	}
	for _, a := range open {
		if a.Kind == alertHub {
			return true, nil
		}
	}
	return false, nil
}

// watch looks at every node replicas run on or could.
func (k *keeper) watch(ctx context.Context, servers []database.Server, member map[int64]wgnet.Member, envs []*database.Environment) {
	var wg sync.WaitGroup
	for i := range servers {
		s := &servers[i]
		m, on := member[s.ID]
		if !on && !isLocalNode(s) {
			continue
		}
		var here []*database.Environment
		for _, e := range envs {
			for _, r := range e.ReplicaList {
				if r.Server == s.Name {
					here = append(here, e)
				}
			}
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			lctx, cancel := context.WithTimeout(ctx, watchTimeout)
			defer cancel()
			running, err := k.look(lctx, s, here)
			k.mu.Lock()
			defer k.mu.Unlock()
			w := k.nodes[s.Name]
			if w == nil {
				w = &nodeWatch{}
				k.nodes[s.Name] = w
			}
			w.err, w.running = err, running
			if err != nil {
				w.failures++
			} else {
				w.failures = 0
			}
			if err != nil || !isLocalNode(s) && m.Status != wgnet.StatusUp {
				w.upSince = time.Time{}
			} else if w.upSince.IsZero() {
				w.upSince = k.now()
			}
		}()
	}
	wg.Wait()
}

func (k *keeper) lookDocker(ctx context.Context, s *database.Server, envs []*database.Environment) (map[int64]bool, error) {
	cli, err := docker.Connect(s)
	if err != nil {
		return nil, err
	}
	defer cli.Close()
	if _, err := cli.Ping(ctx); err != nil {
		return nil, err
	}
	running := map[int64]bool{}
	for _, e := range envs {
		containers, err := listWorkload(ctx, cli, workloadOf(e))
		if err != nil {
			return nil, err
		}
		running[e.ID] = false
		for _, c := range containers {
			if c.State == "running" {
				running[e.ID] = true
			}
		}
	}
	return running, nil
}

// node is what the last pass saw of a node.
func (k *keeper) node(name string) nodeWatch {
	k.mu.Lock()
	defer k.mu.Unlock()
	if w := k.nodes[name]; w != nil {
		return *w
	}
	return nodeWatch{}
}

// settled says whether a node has been up long enough to count as back.
func (k *keeper) settled(name string) bool {
	w := k.node(name)
	return !w.upSince.IsZero() && k.now().Sub(w.upSince) >= k.opts.Settle
}

// judge marks a node's replicas lost, or back. Lost is no handshake for
// wgnet.StaleAfter and no answer from its Docker twice: one that only
// fails one of the two hangs, or the network does. An intermittent node
// is asleep instead, never lost.
func (k *keeper) judge(s *database.Server, m wgnet.Member, blind bool) (bool, error) {
	w := k.node(s.Name)
	silent := m.Status == wgnet.StatusStale || m.Status == wgnet.StatusDown
	switch {
	case !blind && !m.Intermittent && silent && w.failures >= 2:
		now := k.now()
		n, err := k.d.db.SetReplicasLost(s.Name, &now)
		if n > 0 {
			logger.Warn(fmt.Sprintf("Replicas: %s is lost, with %d replica(s): network status %s, and its Docker doesn't answer (%v)", s.Name, n, m.Status, w.err))
		}
		return n > 0, err
	case k.settled(s.Name):
		n, err := k.d.db.SetReplicasLost(s.Name, nil)
		if n > 0 {
			logger.Info(fmt.Sprintf("Replicas: %s is back", s.Name))
		}
		return n > 0, err
	}
	return false, nil
}

// checkedByGateway says whether the gateway reports an environment's
// replicas' health: it has a dynamic HTTP route.
func (k *keeper) checkedByGateway(e *database.Environment) (bool, error) {
	routes, err := k.d.db.ListLBEnvironmentRoutes(e.ID)
	if err != nil {
		return false, err
	}
	for _, r := range routes {
		if r.Kind == lb.KindHTTP {
			return true, nil
		}
	}
	return false, nil
}

// recordHealth gives replicas without a hostname the health Docker shows:
// whether a container of theirs runs. The gateway reports the others'.
func (k *keeper) recordHealth(envs []*database.Environment) (bool, error) {
	changed := false
	for _, e := range envs {
		gateway, err := k.checkedByGateway(e)
		if err != nil {
			return changed, err
		}
		if gateway || k.busy(e) {
			continue
		}
		for _, r := range e.ReplicaList {
			w := k.node(r.Server)
			if r.State != database.ReplicaRunning || w.err == nil && w.running == nil {
				continue
			}
			health := database.HealthUnhealthy
			if w.err == nil && w.running[e.ID] {
				health = database.HealthHealthy
			} else if w.err != nil && w.failures < 2 {
				continue
			}
			if health != r.Health {
				if err := k.d.db.SetReplicaHealth(e.ID, r.Server, health); err != nil {
					return changed, err
				}
				changed = true
			}
		}
	}
	return changed, nil
}

// busy says whether a deploy, a backup or the keeper works on e now.
func (k *keeper) busy(e *database.Environment) bool {
	if k.d.Busy(e.App, e.Name) != "" {
		return true
	}
	active, err := k.d.db.HasActiveDeployment(e.ID)
	return err != nil || active
}

// keepPlan is what an environment needs done.
type keepPlan struct {
	sched *Schedule
	// Replicas to start, or bring to the current version, regular first
	starts []Placed
	// Nodes that are back with containers of a replica that was replaced
	cleanups []string
	// Nothing regular left to start: replicas in others' places can stop
	settled bool
}

func (p *keepPlan) empty() bool {
	return len(p.starts) == 0 && len(p.cleanups) == 0 &&
		(!p.settled || len(p.sched.Remove) == 0 && len(p.sched.Lost) == 0)
}

func envKey(e *database.Environment) string { return fmt.Sprint(e.ID) }

func extraKey(e *database.Environment, server string) string {
	return fmt.Sprintf("%d/%s", e.ID, server)
}

func cleanupKey(e *database.Environment, server string) string {
	return fmt.Sprintf("%d/%s/cleanup", e.ID, server)
}

// waits says whether something that failed waits for its backoff.
func (k *keeper) waits(key string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	r := k.retries[key]
	return r != nil && k.now().Before(r.next)
}

func (k *keeper) failed(key, server string, err error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	r := k.retries[key]
	if r == nil {
		r = &retry{}
		k.retries[key] = r
	}
	// 1, 2, 4… up to 30 minutes
	wait := min(time.Minute<<min(r.failures, 5), 30*time.Minute)
	r.failures++
	r.next, r.err, r.server = k.now().Add(wait), err.Error(), server
}

func (k *keeper) succeeded(key string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.retries, key)
}

// plan is what env needs done now.
func (k *keeper) plan(e *database.Environment, dep *database.Deployment) (*keepPlan, error) {
	allowed := map[string]bool{}
	for _, c := range e.Candidates {
		allowed[c] = true
	}
	for _, r := range e.ReplicaList {
		allowed[r.Server] = true
	}
	k.mu.Lock()
	avoid := ""
	if r := k.retries[envKey(e)]; r != nil {
		avoid = r.server
	}
	k.mu.Unlock()
	// One replica (it may keep data on its node) never moves by itself:
	// only what it left elsewhere goes
	sched, err := &Schedule{}, error(nil)
	if dep.Spec.ReplicaKeys().Replicated() {
		sched, err = k.d.place(dep.Spec, e.ReplicaList, placing{
			allowed: func(s string) bool { return allowed[s] },
			keeper:  true,
			gone: func(r database.Replica) bool {
				return r.LostAt != nil && k.opts.ReplaceAfter > 0 &&
					k.now().Sub(*r.LostAt) >= k.opts.ReplaceAfter && k.node(r.Server).upSince.IsZero()
			},
			ready: func(s string) string {
				if !k.settled(s) {
					return fmt.Sprintf("not up for %s yet", k.opts.Settle)
				}
				return k.keptOff(e, dep, s)
			},
			avoid: avoid,
		})
	}
	if err != nil {
		return nil, err
	}
	p := &keepPlan{sched: sched, settled: sched.Short == 0}
	rows := map[string]database.Replica{}
	for _, r := range e.ReplicaList {
		rows[r.Server] = r
	}
	for _, extra := range []bool{false, true} {
		for _, pl := range sched.Replicas {
			r := rows[pl.Server]
			current := !pl.New && r.State == database.ReplicaRunning &&
				r.DeploymentID != nil && *r.DeploymentID == dep.ID
			if pl.Extra != extra || current {
				continue
			}
			key := envKey(e)
			if extra {
				key = extraKey(e, pl.Server)
			}
			if !k.settled(pl.Server) || k.waits(key) {
				if !extra {
					p.settled = false
				}
				continue
			}
			p.starts = append(p.starts, pl)
		}
	}
	servers, err := k.d.db.GetServers()
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, s := range servers {
		known[s.Name] = true
	}
	for _, r := range e.ReplicaList {
		starts := false
		for _, s := range p.starts {
			starts = starts || s.Server == r.Server
		}
		if r.State == database.ReplicaLost && !starts && !k.waits(cleanupKey(e, r.Server)) && (k.settled(r.Server) || !known[r.Server]) {
			p.cleanups = append(p.cleanups, r.Server)
		}
	}
	return p, nil
}

// keep starts what env needs done, in the background, unless something
// else works on it.
func (k *keeper) keep(e *database.Environment) error {
	// In quarantine nothing is replaced, or removed
	if e.CurrentDeploymentID == nil || e.IsPreview || e.Quarantined() {
		return nil
	}
	dep, err := k.d.db.GetDeployment(*e.CurrentDeploymentID)
	if err != nil {
		return err
	}
	if dep == nil || dep.Spec == nil {
		return nil
	}
	p, err := k.plan(e, dep)
	if err != nil {
		return err
	}
	k.mu.Lock()
	delete(k.short, e.ID)
	if p.sched.Short > 0 {
		k.short[e.ID] = strings.TrimSpace(p.sched.describeSkipped())
	}
	k.mu.Unlock()
	if p.settled && !slices.ContainsFunc(p.starts, func(s Placed) bool { return !s.Extra }) {
		// Nothing left to replace, whatever failed before
		k.succeeded(envKey(e))
	}
	if p.empty() || k.busy(e) {
		return nil
	}
	if err := k.d.claim(e.App, e.Name, "replicas are being replaced"); err != nil {
		// A deploy got there first; the next pass looks again
		return nil
	}
	// The rows may have changed since they were read (an earlier pass's
	// work just finished, say): plan again, now that nothing else can
	fresh, err := k.d.db.GetEnvironment(e.App, e.Name)
	if err == nil && fresh != nil && fresh.CurrentDeploymentID != nil && *fresh.CurrentDeploymentID == dep.ID {
		if fresh.ReplicaList, err = k.d.db.ListReplicas(fresh.ID); err == nil {
			p, err = k.plan(fresh, dep)
		}
	} else {
		fresh = nil
	}
	if err != nil || fresh == nil || p.empty() {
		k.d.release(e.App, e.Name)
		return err
	}
	go func() {
		defer k.d.release(e.App, e.Name)
		defer func() {
			if r := recover(); r != nil {
				logger.Warn(fmt.Sprintf("Replicas of %s/%s: internal error: %v", e.App, e.Name, r))
				k.failed(envKey(e), "", fmt.Errorf("internal error: %v", r))
			}
		}()
		k.work(fresh, dep, p)
	}()
	return nil
}

// converge does what a plan says: start the replicas, one at a time, each
// behind the gateway's health gate; then stop the ones in their place, and
// remove what replaced replicas left on nodes that are back.
func (k *keeper) converge(env *database.Environment, dep *database.Deployment, p *keepPlan) {
	d := k.d
	log := &deployLog{db: d.db, id: dep.ID}
	ctx, cancel := context.WithTimeout(context.Background(), deployTimeout*time.Duration(len(p.starts)+len(p.sched.Remove)+len(p.cleanups)+1))
	defer cancel()
	ctx, done := d.cancellable(ctx, env.ID)
	defer done()
	log.Printf("Replicas of %s/%s: %s", env.App, env.Name, p.sched.Describe())

	for _, server := range p.cleanups {
		k.cleanup(ctx, env, server, log)
	}
	run := d.newReplicaRun(env, dep, p.sched, log)
	// Whoever deployed this was allowed to; it's the same spec
	run.opts = startOptions{hostAccess: true}
	if err := run.resolve(); err != nil {
		k.giveUp(env, Placed{}, err, log)
		return
	}

	if len(p.starts) > 0 {
		vars, err := d.environmentVariables(dep.Spec)
		if err != nil {
			k.giveUp(env, p.starts[0], err, log)
			return
		}
		for _, s := range p.starts {
			if err := k.start(ctx, run, s, vars); err != nil {
				k.giveUp(env, s, fmt.Errorf("replica %d on %s: %w", s.Ordinal, s.Server, err), log)
				if !s.Extra {
					return
				}
				continue
			}
			log.Printf("Replica %d runs on %s", s.Ordinal, s.Server)
			if s.Extra {
				k.succeeded(extraKey(env, s.Server))
			}
			k.audit(env, "env.replica_start", s)
		}
	}
	if !p.settled {
		return
	}
	k.succeeded(envKey(env))
	for _, l := range p.sched.Lost {
		if err := d.db.SetReplicaState(env.ID, l.Server, database.ReplicaLost); err != nil {
			log.Printf("WARNING: %v", err)
		}
	}
	if len(p.sched.Remove)+len(p.sched.Lost) > 0 {
		// The tcp and udp routes without them, before they stop
		if err := run.route(ctx, nil); err != nil {
			log.Printf("WARNING: routes: %v", err)
		}
		for _, r := range p.sched.Remove {
			if err := run.stop(ctx, r); err != nil {
				log.Printf("WARNING: replica %d on %s couldn't be stopped: %v", r.Ordinal, r.Server, err)
				d.db.SetReplicaState(env.ID, r.Server, database.ReplicaLost)
				continue
			}
			k.audit(env, "env.replica_stop", r)
		}
	}
	if err := d.db.SetEnvironmentServer(env.ID); err != nil {
		log.Printf("WARNING: %v", err)
	}
	run.sync(ctx)
}

// start brings one replica up on its node, at the environment's current
// deployment. One that fails is taken away again (a new one), or left out
// of the pool for the next try.
func (k *keeper) start(ctx context.Context, run *replicaRun, p Placed, vars map[string]string) error {
	d, env, spec := k.d, run.env, run.dep.Spec
	server := run.servers[p.Server]
	if spec.Image != "" {
		if err := d.pullOn(ctx, server, spec.Image, false, run.log); err != nil {
			return err
		}
	}
	rows, err := d.db.ListReplicas(env.ID)
	if err != nil {
		return err
	}
	for _, r := range rows {
		// One that's out of the pool has nothing to drain
		if r.Server == p.Server && r.State != database.ReplicaRunning && !p.New {
			if err := d.db.SetReplicaState(env.ID, p.Server, database.ReplicaStarting); err != nil {
				return err
			}
		}
	}
	fresh := p.New
	if fresh {
		if err := d.db.SetReplica(env.ID, database.Replica{Ordinal: p.Ordinal, Server: p.Server, State: database.ReplicaPending, Pinned: p.Pinned, Extra: p.Extra}); err != nil {
			return err
		}
	}
	undo := func(err error) error {
		run.log.Printf("Failed: replica %d on %s: %v", p.Ordinal, p.Server, err)
		if !fresh {
			d.db.SetReplicaState(env.ID, p.Server, database.ReplicaFailed)
			run.sync(ctx)
			return err
		}
		if serr := run.stop(ctx, p); serr != nil {
			run.log.Printf("WARNING: removing replica %d on %s: %v; its containers go when the node can be reached", p.Ordinal, p.Server, serr)
			d.db.SetReplicaState(env.ID, p.Server, database.ReplicaLost)
		}
		if rerr := run.route(ctx, nil); rerr != nil {
			run.log.Printf("WARNING: routes: %v", rerr)
		}
		return err
	}
	// Its tcp and udp node ports, next to the replicas that run
	if err := run.route(ctx, &p); err != nil {
		return undo(err)
	}
	t := target{server: server, spec: spec, deploymentID: run.dep.ID, env: vars, skipBackup: true,
		adoption: env.Adoption, hostAccess: true, appPorts: run.ports[p.Server]}
	for _, r := range rows {
		if r.Server == p.Server && r.State != database.ReplicaRunning {
			// Not in the pool: deploy as a new one, without draining it
			p.New = true
		}
	}
	if p.New {
		// What it left there before its node was lost may be this very
		// deployment, whose container names are the same
		if _, err := d.removeWorkload(ctx, server, workloadOf(env), false, false); err != nil {
			return undo(fmt.Errorf("removing what it ran before: %w", err))
		}
	}
	if err := run.replica(ctx, p, t); err != nil {
		return undo(err)
	}
	return nil
}

// route writes the environment's routes for the replicas that run its
// deployment now, and with (being started), as a deploy does.
func (r *replicaRun) route(ctx context.Context, with *Placed) error {
	rows, err := r.d.db.ListReplicas(r.env.ID)
	if err != nil {
		return err
	}
	stopping := map[string]bool{}
	if with == nil {
		for _, p := range r.sched.Remove {
			stopping[p.Server] = true
		}
	}
	var replicas []Placed
	for _, row := range rows {
		starting := with != nil && row.Server == with.Server
		if stopping[row.Server] || !starting && (row.State != database.ReplicaRunning ||
			row.DeploymentID == nil || *row.DeploymentID != r.dep.ID) {
			continue
		}
		s, err := r.d.db.GetServerByName(row.Server)
		if err != nil {
			return err
		}
		if s == nil {
			continue
		}
		r.servers[row.Server] = s
		replicas = append(replicas, Placed{Ordinal: row.Ordinal, Server: row.Server})
	}
	if len(replicas) == 0 {
		return nil
	}
	nodes, l4, err := r.planRoutes(ctx, replicas)
	if err != nil {
		return err
	}
	router, err := r.d.router()
	if err != nil {
		return err
	}
	if _, err := router.Routes(ctx, routing{env: r.env, spec: r.dep.Spec, server: nodes[0], deploymentID: r.dep.ID, log: r.log, l4: l4, servers: nodes}); err != nil {
		return err
	}
	r.findRoute()
	return nil
}

// giveUp records a start that failed, for its backoff and its alert.
func (k *keeper) giveUp(env *database.Environment, p Placed, err error, log *deployLog) {
	key := envKey(env)
	if p.Extra {
		key = extraKey(env, p.Server)
	}
	k.failed(key, p.Server, err)
	k.mu.Lock()
	next := k.retries[key].next
	k.mu.Unlock()
	log.Printf("Replicas: %v; trying again after %s", err, next.UTC().Format("15:04 MST"))
}

// cleanup removes what a replaced replica left on a node that's back. It
// was never in the pool again.
func (k *keeper) cleanup(ctx context.Context, env *database.Environment, server string, log *deployLog) {
	s, err := k.d.db.GetServerByName(server)
	if err == nil && s != nil {
		log.Printf("Removing the replaced replica on %s", server)
		_, err = k.d.removeWorkload(ctx, s, workloadOf(env), false, false)
	}
	if err == nil {
		err = k.d.db.DeleteReplica(env.ID, server)
	}
	if err != nil {
		log.Printf("WARNING: removing the replaced replica on %s: %v", server, err)
		k.failed(cleanupKey(env, server), server, err)
		return
	}
	k.succeeded(cleanupKey(env, server))
	k.audit(env, "env.replica_cleanup", Placed{Server: server})
}

// audit records what Docktrine did by itself.
func (k *keeper) audit(env *database.Environment, action string, p Placed) {
	detail := map[string]any{"node": p.Server}
	if p.Ordinal > 0 {
		detail["replica"] = p.Ordinal
	}
	if err := k.d.db.RecordAudit(&database.AuditEvent{Actor: "docktrine", Via: "system", Action: action,
		Target: "env:" + env.App + "/" + env.Name, Outcome: database.AuditOK, Detail: detail}); err != nil {
		logger.Warn("Replicas: audit: " + err.Error())
	}
}
