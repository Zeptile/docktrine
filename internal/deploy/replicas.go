package deploy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/docker"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

// Replicas across nodes: a deploy of an environment with several
// replicas, rolled one replica at a time. Design: "Deploys across nodes".

const (
	// How long a replica waits to drain when docktrine.yaml's drain: is unset
	defaultDrain = 10 * time.Second
	// How long the gateway's checks of a tcp replica take to put it back
	// (2 successes, 2 s apart, after a dial that may time out)
	tcpSettle = 6 * time.Second
	// How long a replica has to be healthy in the gateway's checks
	healthGate = 60 * time.Second
)

// UpstreamReader is the gateway's view of its dynamic routes
// (gateway.Manager); without it, deploys skip the gateway's health gate.
type UpstreamReader interface {
	UpstreamRoutes() map[string]lb.UpstreamStatus
}

// ingressAddress is where the gateway reaches a node's Traefik.
func ingressAddress(s *database.Server) string {
	return net.JoinHostPort(s.IngressHost, strconv.Itoa(s.IngressPort))
}

// PrepareRoutes is the gateway's hook before every render
// (Manager.SetRoutes): the generated HTTP route of an environment with
// several replicas becomes dynamic, with a backend per replica that runs
// (draining ones marked so). Its stored backends are every replica's node;
// these are only the ones past their health gate.
func (d *Deployer) PrepareRoutes(routes []lb.Route) ([]lb.Route, error) {
	envs, err := d.db.ListEnvironments()
	if err != nil {
		return nil, err
	}
	if err := d.db.WithReplicas(envs); err != nil {
		return nil, err
	}
	servers, err := d.db.GetServers()
	if err != nil {
		return nil, err
	}
	byID := map[int64]*database.Environment{}
	for i := range envs {
		byID[envs[i].ID] = &envs[i]
	}
	byName := map[string]*database.Server{}
	for i := range servers {
		byName[servers[i].Name] = &servers[i]
	}
	draining := map[string]bool{}
	if err := d.prepareL4(routes, byID, byName); err != nil {
		return nil, err
	}
	for i := range routes {
		r := &routes[i]
		// Until a clean deploy, or it's lifted (quarantine.go)
		if r.EnvironmentID != nil && byID[*r.EnvironmentID] != nil && byID[*r.EnvironmentID].Quarantine == database.QuarantineOn {
			r.Enabled = false
		}
		if r.Source != lb.SourceGenerated || r.Kind != lb.KindHTTP || r.EnvironmentID == nil {
			continue
		}
		e := byID[*r.EnvironmentID]
		if e == nil || (!e.Replicated() && len(live(e.ReplicaList)) <= 1) {
			continue
		}
		r.Dynamic = true
		r.Backends = []lb.Backend{}
		for _, rep := range e.ReplicaList {
			if rep.State != database.ReplicaRunning && rep.State != database.ReplicaDraining {
				continue
			}
			s := byName[rep.Server]
			if s == nil || s.IngressHost == "" || s.IngressPort == 0 {
				continue
			}
			addr := ingressAddress(s)
			r.Backends = append(r.Backends, lb.Backend{Address: addr, Weight: weightOf(rep, e.ReplicaList)})
			if rep.State == database.ReplicaDraining {
				draining[lb.DrainKey(r.ID, addr)] = true
			}
		}
	}
	d.drainMu.Lock()
	d.drainKeys = draining
	d.drainMu.Unlock()
	return routes, nil
}

// regularWeight is a replica's weight next to extra ones, which weigh 1:
// an intermittent node gets a quarter of the others' share.
const regularWeight = 4

// weightOf is a replica's weight in its routes: 0 (the default, as before)
// in an environment with no extra replicas.
func weightOf(r database.Replica, all []database.Replica) int {
	if !slices.ContainsFunc(all, func(o database.Replica) bool { return o.Extra }) {
		return 0
	}
	if r.Extra {
		return 1
	}
	return regularWeight
}

// away says whether a replica's node is lost or asleep, or the replica is
// known not to run: nothing else takes it out of a udp route.
func away(r database.Replica) bool {
	return r.LostAt != nil || r.NodeStatus == wgnet.StatusAsleep || r.Health == database.HealthUnhealthy
}

// prepareL4 weighs the replicas in the tcp and udp routes of replicated
// environments, and leaves only the ones that run in the udp ones: nothing
// can check a udp backend, so a replica being replaced, or on a lost node,
// leaves by a config load.
func (d *Deployer) prepareL4(routes []lb.Route, envs map[int64]*database.Environment, servers map[string]*database.Server) error {
	var members map[int64]string
	for i := range routes {
		r := &routes[i]
		if r.Source != lb.SourceGenerated || r.Kind == lb.KindHTTP || r.EnvironmentID == nil || len(r.Backends) < 2 {
			continue
		}
		e := envs[*r.EnvironmentID]
		if e == nil {
			continue
		}
		if members == nil {
			list, err := d.db.ListNetworkMembers()
			if err != nil {
				return err
			}
			members = map[int64]string{}
			for _, m := range list {
				if m.ServerID != nil {
					members[*m.ServerID] = m.Address
				}
			}
		}
		running, weight := map[string]bool{}, map[string]int{}
		for _, rep := range e.ReplicaList {
			s := servers[rep.Server]
			if s == nil {
				continue
			}
			host := members[s.ID]
			if isLocalNode(s) {
				host = "127.0.0.1"
			}
			weight[host] = weightOf(rep, e.ReplicaList)
			running[host] = rep.State == database.ReplicaRunning && !away(rep)
		}
		backends := []lb.Backend{}
		for _, b := range r.Backends {
			host, _, err := net.SplitHostPort(b.Address)
			if err != nil || r.Kind == lb.KindUDP && !running[host] {
				continue
			}
			b.Weight = weight[host]
			backends = append(backends, b)
		}
		// With none (a first deploy), as stored: a route needs one
		if len(backends) > 0 {
			r.Backends = backends
		}
	}
	return nil
}

// DrainingBackends are the backends PrepareRoutes last marked draining
// (Manager.SetDraining).
func (d *Deployer) DrainingBackends() map[string]bool {
	d.drainMu.Lock()
	defer d.drainMu.Unlock()
	return d.drainKeys
}

// RecordUpstreams copies the gateway's view of each replica into its row
// (Manager.SetUpstreamsHook).
func (d *Deployer) RecordUpstreams(status map[string]lb.UpstreamStatus) {
	if len(status) == 0 {
		return
	}
	routes, err := d.db.ListLBRoutes()
	if err != nil {
		return
	}
	servers, err := d.db.GetServers()
	if err != nil {
		return
	}
	byAddress := map[string]string{}
	for i := range servers {
		if servers[i].IngressHost != "" {
			byAddress[ingressAddress(&servers[i])] = servers[i].Name
		}
	}
	for _, r := range routes {
		st, ok := status[strconv.FormatInt(r.ID, 10)]
		if !ok || r.EnvironmentID == nil {
			continue
		}
		for _, b := range st.Backends {
			server := byAddress[b.Address]
			if server == "" || b.CheckedAt == nil {
				continue
			}
			health := database.HealthUnhealthy
			if b.Healthy {
				health = database.HealthHealthy
			}
			if err := d.db.SetReplicaHealth(*r.EnvironmentID, server, health); err != nil {
				logger.Warn(fmt.Sprintf("Replicas: recording health on %s: %v", server, err))
			}
		}
	}
}

// replicaRun is one replicated deploy as it goes.
type replicaRun struct {
	d       *Deployer
	env     *database.Environment
	dep     *database.Deployment
	sched   *Schedule
	servers map[string]*database.Server
	log     *deployLog
	opts    startOptions
	// The previous deployment, to roll back to; nil for a first deploy
	prev *database.Deployment
	// The environment's HTTP route on the load balancer, 0 without one
	routeID int64
	// tcp and udp ports, per node
	ports map[string][]appPort
}

// runReplicas deploys a replicated environment: pull everywhere, routes,
// then one replica at a time (new ones first, so there's always another to
// take the traffic; then the lowest ordinal last), then the replicas it no
// longer wants. A failed replica rolls every replica back. The message is
// a warning for a deployment that succeeded.
func (d *Deployer) runReplicas(ctx context.Context, env *database.Environment, dep *database.Deployment, opts startOptions, log *deployLog) (message string, err error) {
	spec := dep.Spec
	sched := opts.schedule
	run := d.newReplicaRun(env, dep, sched, log)
	run.opts = opts
	log.Printf("Deploying %s/%s as %s", spec.App, spec.Environment, sched.Describe())
	if spec.Preview {
		return "", fmt.Errorf("previews run one replica")
	}
	d.logUses(spec, log)

	if err := run.resolve(); err != nil {
		return "", err
	}
	if env.CurrentDeploymentID != nil {
		prev, err := d.db.GetDeployment(*env.CurrentDeploymentID)
		if err != nil {
			return "", err
		}
		run.prev = prev
	}
	vars, err := d.environmentVariables(spec)
	if err != nil {
		return "", err
	}

	// Before any replica is replaced; each looks at its own node again
	if err := run.checkCPUs(ctx, vars); err != nil {
		return "", err
	}

	// Pull first, everywhere: a missing image fails with nothing touched
	var warnings []string
	if spec.Image != "" {
		pulled := []Placed{}
		for _, p := range sched.Replicas {
			if err := d.pullOn(ctx, run.servers[p.Server], spec.Image, opts.keepImages, log); err != nil {
				if !p.Extra {
					return "", err
				}
				// An intermittent node never fails a deploy
				warnings = append(warnings, fmt.Sprintf("extra replica %d is left for later: %v", p.Ordinal, err))
				if !p.New {
					sched.Waiting = append(sched.Waiting, p)
				}
				continue
			}
			pulled = append(pulled, p)
		}
		sched.Replicas = pulled
	}

	// tcp and udp routes: a node port on each replica's node
	nodes, l4, err := run.planRoutes(ctx, sched.Replicas)
	if err != nil {
		return "", err
	}

	// The environment's wanted count first: its HTTP route turns dynamic
	// when it goes above one, and the new replicas' rows are pending (out
	// of the gateway's list until their health gate)
	existingRows, err := d.db.ListReplicas(env.ID)
	if err != nil {
		return "", err
	}
	previousWanted, previousPlacement, previousCandidates := env.Replicas, env.Placement, env.Candidates
	// Every node its deployer could use, for replacements later
	if err := d.db.SetEnvironmentReplicas(env.ID, spec.ReplicaKeys().Wanted(), spec.Placement, sched.allowed); err != nil {
		return "", err
	}
	for _, row := range existingRows {
		if row.State == database.ReplicaStopped {
			d.db.DeleteReplica(env.ID, row.Server)
		}
	}
	for _, p := range sched.Replicas {
		if p.New {
			if err := d.db.SetReplica(env.ID, database.Replica{Ordinal: p.Ordinal, Server: p.Server, State: database.ReplicaPending, Pinned: p.Pinned, Extra: p.Extra}); err != nil {
				return "", err
			}
		}
	}
	restoreRows := func() {
		rows, _ := d.db.ListReplicas(env.ID)
		for _, p := range sched.Replicas {
			// One whose node went away before it could be removed stays, as
			// lost: the keeper removes its containers when the node is back
			left := slices.ContainsFunc(rows, func(r database.Replica) bool {
				return r.Server == p.Server && r.State == database.ReplicaLost
			})
			if p.New && !left {
				d.db.DeleteReplica(env.ID, p.Server)
			}
		}
		d.db.SetEnvironmentReplicas(env.ID, previousWanted, previousPlacement, previousCandidates)
	}

	router, err := d.router()
	if err != nil {
		restoreRows()
		return "", err
	}
	routes, err := router.Routes(ctx, routing{env: env, spec: spec, server: nodes[0], deploymentID: dep.ID, log: log, l4: l4, servers: nodes, file: opts.fromFile})
	if err != nil {
		restoreRows()
		return "", err
	}
	run.findRoute()

	// New replicas first, so an existing one always has another to drain
	// to; then the existing ones, highest ordinal first; extra ones last
	order := append([]Placed{}, sched.Replicas...)
	sort.SliceStable(order, func(i, j int) bool {
		if order[i].Extra != order[j].Extra {
			return order[j].Extra
		}
		if order[i].New != order[j].New {
			return order[i].New
		}
		if order[i].New {
			return order[i].Ordinal < order[j].Ordinal
		}
		return order[i].Ordinal > order[j].Ordinal
	})
	var done []Placed
	for _, p := range order {
		t := target{server: run.servers[p.Server], spec: spec, deploymentID: dep.ID, env: vars,
			skipBackup: true, adoption: env.Adoption, hostAccess: opts.hostAccess, unconfirmed: opts.unconfirmed, pull: opts.by.Pull, appPorts: run.ports[p.Server], holdEnv: env.ID, clean: opts.clean, keepImages: opts.keepImages}
		err := run.replica(ctx, p, t)
		if err != nil && p.Extra {
			// Extra capacity: the keeper tries it again
			log.Printf("Extra replica %d on %s failed, and is tried again later: %v", p.Ordinal, p.Server, err)
			warnings = append(warnings, fmt.Sprintf("extra replica %d on %s failed, and is tried again later: %v", p.Ordinal, p.Server, err))
			d.db.SetReplicaState(env.ID, p.Server, database.ReplicaFailed)
			run.sync(ctx)
			continue
		}
		done = append(done, p)
		if err != nil {
			err = fmt.Errorf("replica %d on %s: %w", p.Ordinal, p.Server, err)
			log.Printf("Failed: %v", err)
			// The old routes first: the gateway checks replicas by the
			// hostname and path the old version answers
			routes.Rollback()
			if run.prev == nil {
				run.routeID = 0
			}
			run.rollback(done)
			restoreRows()
			d.lb.Push("replicas:" + env.App + "/" + env.Name)
			return "", err
		}
	}

	// Replicas it no longer wants drain and stop
	for _, p := range sched.Remove {
		if err := run.stop(ctx, p); err != nil {
			warnings = append(warnings, fmt.Sprintf("replica %d on %s couldn't be stopped: %v", p.Ordinal, p.Server, err))
		}
	}

	// Replicas this deploy couldn't reach. They don't run this version, so
	// they stay out of the pool until the keeper has brought them up to
	// date, or removed the ones it no longer wants
	for _, p := range sched.Lost {
		if err := d.db.SetReplicaState(env.ID, p.Server, database.ReplicaLost); err != nil {
			return "", err
		}
	}
	for _, p := range sched.Waiting {
		if err := d.db.SetReplicaState(env.ID, p.Server, database.ReplicaPending); err != nil {
			return "", err
		}
	}
	if sched.Short > 0 {
		warnings = append(warnings, fmt.Sprintf("%d of %d replicas run: a node is lost and no other can take its replica", spec.ReplicaKeys().Wanted()-sched.Short, spec.ReplicaKeys().Wanted()))
	}

	// The environment's node first: the next call takes the replica there
	// to run this deployment, so it can't be one this deploy left out
	if err := d.db.SetEnvironmentServer(env.ID); err != nil {
		return "", err
	}
	if err := d.setCurrent(env.ID, dep.ID, opts.fromFile); err != nil {
		return "", err
	}
	run.sync(ctx)
	d.syncServices(ctx, log)
	if w := routes.Commit(); w != "" {
		warnings = append(warnings, w)
	}
	if message = strings.Join(warnings, "; "); message != "" {
		log.Printf("WARNING: %s", message)
	}
	return message, nil
}

// newReplicaRun is a run of dep on env's replicas, as sched places them.
func (d *Deployer) newReplicaRun(env *database.Environment, dep *database.Deployment, sched *Schedule, log *deployLog) *replicaRun {
	return &replicaRun{d: d, env: env, dep: dep, sched: sched, log: log,
		servers: map[string]*database.Server{}, ports: map[string][]appPort{}}
}

// resolve finds the nodes of the replicas the run deploys and removes.
func (r *replicaRun) resolve() error {
	for _, p := range append(append([]Placed{}, r.sched.Replicas...), r.sched.Remove...) {
		s, err := r.d.db.ResolveServer(p.Server)
		if err != nil {
			return err
		}
		r.servers[p.Server] = s
	}
	return nil
}

// checkCPUs refuses limits that the node of any replica would. An extra
// one never fails a deploy, so it's left to its own check.
func (r *replicaRun) checkCPUs(ctx context.Context, vars map[string]string) error {
	spec, limited := r.dep.Spec, false
	namedLimits(spec.Resources, func(_ string, l manifest.Resources) { limited = limited || l.CPUs != 0 })
	if !limited {
		return nil
	}
	resources, read := spec.Resources, !r.compose()
	for _, p := range r.sched.Replicas {
		if p.Extra {
			continue
		}
		server := r.servers[p.Server]
		if !read {
			work, root, err := newWorkDir("docktrine-check-")
			if err != nil {
				return err
			}
			doc, err := target{server: server, spec: spec, env: vars}.readStack(ctx, work, root)
			os.RemoveAll(work)
			if err != nil {
				return err
			}
			resources, read = stackResources(spec.Resources, doc), true
		}
		if err := checkServerCPUs(ctx, server, resources); err != nil {
			return err
		}
	}
	return nil
}

// planRoutes are the nodes of replicas, and the environment's tcp and udp
// routes with a node port on each.
func (r *replicaRun) planRoutes(ctx context.Context, replicas []Placed) ([]*database.Server, []lb.Route, error) {
	nodes := []*database.Server{}
	var l4 []lb.Route
	for _, p := range replicas {
		s := r.servers[p.Server]
		nodes = append(nodes, s)
		plan, err := r.d.planAppRoutes(ctx, r.env, r.dep.Spec, s)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", s.Name, err)
		}
		r.ports[s.Name] = plan.ports
		l4 = mergeBackends(l4, plan.routes)
	}
	if r.dep.Spec.ReplicaKeys().Replicated() {
		for i := range l4 {
			if l4[i].Kind == lb.KindTCP && l4[i].Options.Health == nil {
				l4[i].Options.Health = &lb.Health{}
			}
		}
	}
	return nodes, l4, nil
}

// findRoute finds the environment's HTTP route, for the health gate.
func (r *replicaRun) findRoute() {
	if current, err := r.d.db.ListLBEnvironmentRoutes(r.env.ID); err == nil {
		for _, route := range current {
			if route.Kind == lb.KindHTTP {
				r.routeID = route.ID
			}
		}
	}
}

// mergeBackends adds each route's backends to the route of the same name.
func mergeBackends(into, routes []lb.Route) []lb.Route {
	for _, r := range routes {
		found := false
		for i := range into {
			if into[i].Name == r.Name {
				into[i].Backends = append(into[i].Backends, r.Backends...)
				found = true
			}
		}
		if !found {
			into = append(into, r)
		}
	}
	return into
}

// pullOn pulls an image on a node.
func (d *Deployer) pullOn(ctx context.Context, s *database.Server, image string, keep bool, log *deployLog) error {
	cli, err := docker.Connect(s)
	if err != nil {
		return fmt.Errorf("%s: %w", s.Name, err)
	}
	defer cli.Close()
	if keep && hasImage(ctx, cli, image) {
		return nil
	}
	log.Printf("Pulling %s on %s", image, s.Name)
	if err := pullImage(ctx, cli, image, d.registryAuth(image)); err != nil {
		return fmt.Errorf("pulling %s on %s: %w", image, s.Name, err)
	}
	return nil
}

func (r *replicaRun) compose() bool {
	return r.dep.Spec.Compose != "" || r.dep.Spec.Source != nil
}

// replica deploys one replica and waits for the gateway's health gate.
func (r *replicaRun) replica(ctx context.Context, p Placed, t target) error {
	since, err := r.deploy(ctx, p, t)
	if err != nil {
		return err
	}
	return r.gate(ctx, p, since)
}

// deploy drains a replica, deploys on its node, and puts it in the
// gateway's list. Image apps drain too: the switch on the node starts the
// new container first, but its ingress still dials the old one for a
// moment after it's gone, which fails requests under load.
func (r *replicaRun) deploy(ctx context.Context, p Placed, t target) (time.Time, error) {
	d, env := r.d, r.env
	if !p.New && r.others(p.Server) {
		r.drain(ctx, p)
	}
	if p.New {
		d.db.SetReplicaState(env.ID, p.Server, database.ReplicaStarting)
	}
	r.log.Printf("Replica %d on %s", p.Ordinal, p.Server)
	var err error
	if r.compose() {
		err = d.deployCompose(ctx, t, r.log)
	} else {
		err = d.deployImage(ctx, t, r.log)
	}
	if err == nil {
		err = waitIngressSettled(ctx, t)
	}
	if err != nil {
		return time.Time{}, err
	}
	since := time.Now()
	id := t.deploymentID
	if err := d.db.SetReplica(env.ID, database.Replica{Ordinal: p.Ordinal, Server: p.Server, State: database.ReplicaRunning,
		DeploymentID: &id, NodePorts: nodePortsOf(t.appPorts), Pinned: p.Pinned, Extra: p.Extra}); err != nil {
		return time.Time{}, err
	}
	// Its node's rules, if it consumes services: with a replica moved
	// or added, it's another node's bridge
	d.syncServices(ctx, r.log)
	return since, nil
}

// others says whether another replica takes traffic while server's drains.
func (r *replicaRun) others(server string) bool {
	replicas, err := r.d.db.ListReplicas(r.env.ID)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(replicas, func(o database.Replica) bool {
		return o.Server != server && o.State == database.ReplicaRunning && !away(o)
	})
}

// waitIngressSettled waits until the node's ingress sends the
// environment's hostnames only to containers that run: Traefik takes a
// moment to drop a removed one.
func waitIngressSettled(ctx context.Context, t target) error {
	if len(t.spec.Hostnames) == 0 {
		return nil
	}
	cli, err := docker.Connect(t.server)
	if err != nil {
		return err
	}
	defer cli.Close()
	deadline := time.Now().Add(routeTimeout)
	for {
		servers, err := ingressServers(ctx, cli, t.project()+"@docker")
		if errors.Is(err, errNoIngressAPI) {
			// An older ingress can't say; it normally takes 2 seconds
			time.Sleep(drainPeriod)
			return nil
		}
		if err != nil {
			return err
		}
		containers, err := listWorkload(ctx, cli, t.workload())
		if err != nil {
			return err
		}
		have := []string{}
		for _, c := range containers {
			if c.State != "running" || c.NetworkSettings == nil {
				continue
			}
			if n := c.NetworkSettings.Networks[routedNetwork(c.Labels)]; n != nil && n.IPAddress != "" {
				have = append(have, fmt.Sprintf("http://%s:%d", n.IPAddress, t.spec.Port))
			}
		}
		if len(servers) > 0 && len(missingURLs(servers, have)) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the ingress on %s still routes to a container that's gone after %s", t.server.Name, routeTimeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func nodePortsOf(ports []appPort) map[string]int {
	if len(ports) == 0 {
		return nil
	}
	out := map[string]int{}
	for _, p := range ports {
		out[fmt.Sprintf("%d/%s", p.ListenPort, p.Protocol)] = p.NodePort
	}
	return out
}

// sync pushes the replica rows to the gateway now: lists change without a
// config load.
func (r *replicaRun) sync(ctx context.Context) {
	if r.d.lb == nil {
		return
	}
	if _, err := r.d.lb.Apply(ctx, "replicas:"+r.env.App+"/"+r.env.Name); err != nil {
		r.log.Printf("The load balancer couldn't be reached: %v", err)
	}
}

// backend is a replica's status in the gateway's list, if it's there.
func (r *replicaRun) backend(server string) (lb.UpstreamBackendStatus, bool) {
	ur, ok := r.d.lb.(UpstreamReader)
	if !ok || r.routeID == 0 {
		return lb.UpstreamBackendStatus{}, false
	}
	addr := ingressAddress(r.servers[server])
	for _, b := range ur.UpstreamRoutes()[strconv.FormatInt(r.routeID, 10)].Backends {
		if b.Address == addr {
			return b, true
		}
	}
	return lb.UpstreamBackendStatus{}, false
}

// drain takes a replica out of the gateway's list for new requests, and
// waits for the ones in flight, up to drain:.
func (r *replicaRun) drain(ctx context.Context, p Placed) {
	udp := len(r.ports[p.Server]) > 0 && slices.ContainsFunc(r.dep.Spec.Routes, func(rs manifest.RouteSpec) bool { return rs.Proto() == lb.KindUDP })
	if r.routeID == 0 && !udp {
		return
	}
	wait := defaultDrain
	spec := r.dep.Spec
	if !r.opts.fromFile {
		spec = r.d.balancedSpec(spec)
	}
	if v := spec.Drain; v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			wait = d
		}
	}
	r.d.db.SetReplicaState(r.env.ID, p.Server, database.ReplicaDraining)
	r.sync(ctx)
	if r.routeID == 0 {
		return
	}
	r.log.Printf("Draining replica %d on %s (up to %s)", p.Ordinal, p.Server, wait)
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
		r.sync(ctx)
		// In flight counts every route to the node's ingress, other apps'
		// too, so a busy node drains for the whole of drain:
		if b, ok := r.backend(p.Server); ok && b.InFlight == 0 {
			break
		}
	}
}

// gate waits for a replica to be healthy in the gateway's checks, after
// since. Without a gateway route (no hostnames), Docker's check was it.
func (r *replicaRun) gate(ctx context.Context, p Placed, since time.Time) error {
	if len(r.ports[p.Server]) > 0 {
		// tcp and udp: the next replica only goes once this one is back
		r.sync(ctx)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(tcpSettle):
		}
	}
	if r.routeID == 0 {
		return nil
	}
	if _, ok := r.d.lb.(UpstreamReader); !ok {
		return nil
	}
	r.log.Printf("Waiting for the gateway's checks of replica %d on %s", p.Ordinal, p.Server)
	deadline := time.Now().Add(healthGate)
	last := "not in the gateway's list yet"
	for {
		r.sync(ctx)
		if b, ok := r.backend(p.Server); ok && b.CheckedAt != nil && b.CheckedAt.After(since) {
			if b.Healthy {
				r.log.Printf("Replica %d on %s is healthy in the gateway", p.Ordinal, p.Server)
				return nil
			}
			last = "unhealthy: " + b.Error
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("not healthy in the gateway's checks within %s (%s)", healthGate, last)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// stop drains a replica and removes its containers.
func (r *replicaRun) stop(ctx context.Context, p Placed) error {
	r.drain(ctx, p)
	r.d.db.SetReplicaState(r.env.ID, p.Server, database.ReplicaStopping)
	r.log.Printf("Stopping replica %d on %s", p.Ordinal, p.Server)
	// A node that just went away doesn't hold everything else up
	rctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if _, err := r.d.removeWorkload(rctx, r.servers[p.Server], workloadOf(r.env), false, false); err != nil {
		return err
	}
	if err := r.d.db.DeleteReplica(r.env.ID, p.Server); err != nil {
		return err
	}
	r.sync(ctx)
	return nil
}

// rollback puts the replicas a failed deploy touched back: new ones stop,
// the others go back to the previous deployment, one at a time.
func (r *replicaRun) rollback(done []Placed) {
	ctx, cancel := context.WithTimeout(context.Background(), deployTimeout)
	defer cancel()
	// Put in quarantine meanwhile, or still in it: nothing starts again
	if e, err := r.d.db.GetEnvironment(r.env.App, r.env.Name); err == nil && refuseQuarantined(e) != nil {
		r.log.Printf("Not rolling back: %s/%s is in quarantine", r.env.App, r.env.Name)
		return
	}
	for i := len(done) - 1; i >= 0; i-- {
		p := done[i]
		if p.New || r.prev == nil {
			r.log.Printf("Rolling back: removing replica %d on %s", p.Ordinal, p.Server)
			if err := r.stop(ctx, p); err != nil {
				r.log.Printf("WARNING: removing replica %d on %s: %v; its containers go when the node can be reached", p.Ordinal, p.Server, err)
				r.d.db.SetReplicaState(r.env.ID, p.Server, database.ReplicaLost)
			}
			continue
		}
		r.log.Printf("Rolling back replica %d on %s to deployment #%d", p.Ordinal, p.Server, r.prev.ID)
		vars, err := r.d.environmentVariables(r.prev.Spec)
		if err == nil {
			// What it goes back to was confirmed when it was deployed
			t := target{server: r.servers[p.Server], spec: r.prev.Spec, deploymentID: r.prev.ID, env: vars,
				skipBackup: true, adoption: r.env.Adoption, hostAccess: r.opts.hostAccess || r.opts.unconfirmed, appPorts: r.ports[p.Server]}
			prevRun := *r
			prevRun.dep = r.prev
			if !r.compose() && r.d.onDeployment(ctx, t) {
				// The new container never took over: the old one still runs
				id := r.prev.ID
				err = r.d.db.SetReplica(r.env.ID, database.Replica{Ordinal: p.Ordinal, Server: p.Server,
					State: database.ReplicaRunning, DeploymentID: &id, NodePorts: nodePortsOf(t.appPorts), Pinned: p.Pinned, Extra: p.Extra})
				r.sync(ctx)
			} else {
				again := Placed{Ordinal: p.Ordinal, Server: p.Server, Pinned: p.Pinned, Extra: p.Extra}
				var since time.Time
				if since, err = prevRun.deploy(ctx, again, t); err == nil {
					// It runs: the gateway's checks decide whether it's used
					if gerr := prevRun.gate(ctx, again, since); gerr != nil {
						r.log.Printf("WARNING: replica %d on %s runs deployment #%d again, but: %v", p.Ordinal, p.Server, r.prev.ID, gerr)
					}
				}
			}
		}
		if err != nil {
			r.log.Printf("WARNING: rolling back replica %d on %s: %v", p.Ordinal, p.Server, err)
			r.d.db.SetReplicaState(r.env.ID, p.Server, database.ReplicaFailed)
		}
	}
}

// onDeployment says whether every container of t's workload on its node
// already runs t's deployment.
func (d *Deployer) onDeployment(ctx context.Context, t target) bool {
	cli, err := docker.Connect(t.server)
	if err != nil {
		return false
	}
	defer cli.Close()
	containers, err := listWorkload(ctx, cli, t.workload())
	if err != nil || len(containers) == 0 {
		return false
	}
	want := strconv.FormatInt(t.deploymentID, 10)
	for _, c := range containers {
		if c.Labels[LabelDeployment] != want {
			return false
		}
	}
	return true
}

// removeReplicas removes the containers of an environment's replicas on
// nodes other than its own, for a destroy.
func (d *Deployer) removeReplicas(ctx context.Context, env *database.Environment, purge bool) error {
	replicas, err := d.db.ListReplicas(env.ID)
	if err != nil {
		return err
	}
	for _, r := range replicas {
		if r.Server == env.Server || r.State == database.ReplicaStopped {
			continue
		}
		s, err := d.db.ResolveServer(r.Server)
		if err != nil {
			logger.Warn(fmt.Sprintf("Destroy %s/%s: replica on %s: %v", env.App, env.Name, r.Server, err))
			continue
		}
		if _, err := d.removeWorkload(ctx, s, workloadOf(env), purge, false); err != nil {
			return fmt.Errorf("replica %d on %s: %w", r.Ordinal, r.Server, err)
		}
	}
	return nil
}

// reachReplicas refuses to destroy a replicated environment while one of
// its nodes is lost or asleep: the containers there would run on with
// nothing left that knows them.
func (d *Deployer) reachReplicas(env *database.Environment) error {
	replicas, err := d.db.ListReplicas(env.ID)
	if err != nil || len(replicas) < 2 {
		return err
	}
	for _, r := range replicas {
		if s, err := d.db.GetServerByName(r.Server); err != nil || s == nil {
			continue
		}
		if r.LostAt != nil || r.State == database.ReplicaLost && r.NodeStatus != wgnet.StatusUp || r.NodeStatus == wgnet.StatusAsleep {
			return fmt.Errorf("replica %d of %s/%s is on %s, which is lost or asleep, so its containers can't be removed: try again once it's back, or remove the node from Docktrine if it won't be", r.Ordinal, env.App, env.Name, r.Server)
		}
	}
	return nil
}

// ScaleResult is what a scale does, or would.
type ScaleResult struct {
	Schedule   *Schedule            `json:"schedule"`
	Deployment *database.Deployment `json:"deployment,omitempty"`
	DryRun     bool                 `json:"dry_run"`
}

// Scale redeploys an environment's current spec with replicas replicas,
// pinned to nodes when given. A dry run only schedules.
func (d *Deployer) Scale(env *database.Environment, replicas int, nodes []string, createdBy string, by Access, dryRun bool) (*ScaleResult, error) {
	if env.CurrentDeploymentID == nil {
		return nil, fmt.Errorf("%s/%s has no successful deployment to scale", env.App, env.Name)
	}
	if env.IsPreview {
		return nil, fmt.Errorf("previews run one replica")
	}
	current, err := d.db.GetDeployment(*env.CurrentDeploymentID)
	if err != nil {
		return nil, err
	}
	if current == nil || current.Spec == nil {
		return nil, fmt.Errorf("%s/%s: its current deployment has no spec", env.App, env.Name)
	}
	spec := *current.Spec
	spec.Replicas = replicas
	if nodes != nil {
		spec.Nodes, spec.Node = nil, ""
		if len(nodes) > 0 {
			spec.Nodes, spec.Node = nodes, nodes[0]
		}
	} else if len(spec.Nodes) > replicas {
		// Fewer replicas than pins: the highest pins go
		spec.Nodes = spec.Nodes[:replicas]
		spec.Node = spec.Nodes[0]
	}
	if replicas > 1 && len(spec.Nodes) == 0 && spec.Node != "" {
		// node: pinned one replica; the others are scheduled
		spec.Nodes = []string{spec.Node}
	}
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	// Here too, so a dry run doesn't promise what start would refuse
	if err := d.checkReplicated(&spec); err != nil {
		return nil, err
	}
	existing, err := d.db.ListReplicas(env.ID)
	if err != nil {
		return nil, err
	}
	sched, err := d.schedule(&spec, existing, by.Deploy)
	if err != nil {
		return nil, err
	}
	if dryRun {
		return &ScaleResult{Schedule: sched, DryRun: true}, nil
	}
	dep, err := d.start(&spec, createdBy+fmt.Sprintf(" (scale to %d)", replicas), startOptions{by: by})
	if err != nil {
		return nil, err
	}
	return &ScaleResult{Schedule: sched, Deployment: dep}, nil
}

// checkReplicated refuses a replicated deploy Docktrine can't route.
func (d *Deployer) checkReplicated(spec *manifest.Spec) error {
	if !spec.ReplicaKeys().Replicated() {
		return nil
	}
	if len(spec.Hostnames) > 0 || len(spec.Routes) > 0 {
		s, err := d.db.GetLBSettings()
		if err != nil {
			return err
		}
		if d.lb == nil || s.Router != lb.RouterLB {
			return fmt.Errorf("replicas: %d need Docktrine's load balancer to route to every replica; apps still go to NPM here; move the router to the load balancer first (Routes page)", spec.ReplicaKeys().Wanted())
		}
	}
	return nil
}
