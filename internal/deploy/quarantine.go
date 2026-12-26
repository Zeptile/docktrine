package deploy

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
)

// Quarantine (docs/plans/container-security.md): an environment's routes
// stop, and its containers are paused and leave every network, on every
// node it runs on, until a person lifts it. The database says what should
// be, and settle makes it so: when it's asked for, when a deploy or a
// backup that was running ends, and every quarantineInterval. So a node
// that couldn't be reached, or restarted, is finished when it's back.
//
// Containers are paused before they leave their networks, so the app never
// sees that it was cut off, and don't restart by themselves: Docker would
// start them again at boot, on the network they were made with.

const (
	quarantineInterval = 30 * time.Second
	// How long a node's Docker has to answer, and to do the work
	quarantineReach = 15 * time.Second
	quarantineWork  = 3 * time.Minute
)

// QuarantinedError refuses what would change an environment in quarantine.
type QuarantinedError struct{ App, Env string }

func (e *QuarantinedError) Error() string {
	return fmt.Sprintf("%s/%s is in quarantine: what it ran is kept as it was until that's lifted (docktrine quarantine lift %s %s)", e.App, e.Env, e.App, e.Env)
}

// ErrNotQuarantined is lifting a quarantine that isn't there.
var ErrNotQuarantined = errors.New("it isn't in quarantine")

func refuseQuarantined(e *database.Environment) error {
	if e != nil && e.Quarantined() {
		return &QuarantinedError{App: e.App, Env: e.Name}
	}
	return nil
}

// lockQuarantine keeps an environment's quarantine to one at a time. It's
// taken before d.mu, never after.
func (d *Deployer) lockQuarantine(envID int64) func() {
	l, _ := d.quarantineLocks.LoadOrStore(envID, &sync.Mutex{})
	mu := l.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// cancellable is a deploy's context, which a quarantine ends.
func (d *Deployer) cancellable(ctx context.Context, envID int64) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cancels[envID] = cancel
	// It may have been put in quarantine just before
	if q, err := d.db.GetQuarantine(envID); err == nil && q != nil && q.State == database.QuarantineOn {
		cancel()
	}
	return ctx, func() {
		cancel()
		d.mu.Lock()
		defer d.mu.Unlock()
		delete(d.cancels, envID)
	}
}

// Quarantine puts an environment in quarantine, and returns once every
// node that can be reached is done. A deploy that's running is cut short.
func (d *Deployer) Quarantine(env *database.Environment, reason, by string) (*database.Quarantine, error) {
	defer d.lockQuarantine(env.ID)()
	d.mu.Lock()
	q, err := d.db.GetQuarantine(env.ID)
	if err == nil && (q == nil || q.State != database.QuarantineOn) {
		err = d.db.PutInQuarantine(env.ID, reason, by, time.Now())
		if cancel := d.cancels[env.ID]; cancel != nil && err == nil {
			cancel()
		}
	}
	d.mu.Unlock()
	if err != nil {
		return nil, err
	}
	logger.Info(fmt.Sprintf("Quarantine: %s/%s, by %s", env.App, env.Name, by))
	if err := d.settleLocked(env.App, env.Name); err != nil {
		return nil, err
	}
	return d.db.GetQuarantine(env.ID)
}

// LiftQuarantine lets an environment go: its containers go on from where
// they were paused, on the networks they had. It returns once every node
// that can be reached is done; the quarantine is nil when none is left.
func (d *Deployer) LiftQuarantine(env *database.Environment, by string) (*database.Quarantine, error) {
	defer d.lockQuarantine(env.ID)()
	if err := d.liftable(env); err != nil {
		return nil, err
	}
	if err := d.db.SetQuarantineState(env.ID, database.QuarantineLifting, by, 0, time.Now()); err != nil {
		return nil, err
	}
	logger.Info(fmt.Sprintf("Quarantine: lifting %s/%s, by %s", env.App, env.Name, by))
	if err := d.settleLocked(env.App, env.Name); err != nil {
		return nil, err
	}
	return d.db.GetQuarantine(env.ID)
}

// LiftWithDeploy deploys what the environment ran again, from its image,
// in place of the containers in quarantine, which are removed without ever
// running again. The quarantine ends when the deploy succeeds; when it
// fails, it's back in force.
func (d *Deployer) LiftWithDeploy(env *database.Environment, createdBy string, by Access) (*database.Deployment, error) {
	defer d.lockQuarantine(env.ID)()
	if err := d.liftable(env); err != nil {
		return nil, err
	}
	if env.CurrentDeploymentID == nil {
		return nil, fmt.Errorf("%s/%s has no successful deployment to deploy again", env.App, env.Name)
	}
	current, err := d.db.GetDeployment(*env.CurrentDeploymentID)
	if err != nil {
		return nil, err
	}
	if current == nil || current.Spec == nil {
		return nil, fmt.Errorf("%s/%s: its current deployment has no spec", env.App, env.Name)
	}
	// A backup first would let its containers run, and may delete older ones
	return d.start(current.Spec, createdBy+" (lifting the quarantine)", startOptions{by: by, skipBackup: true, clean: true})
}

func (d *Deployer) liftable(env *database.Environment) error {
	q, err := d.db.GetQuarantine(env.ID)
	if err != nil {
		return err
	}
	if q == nil {
		return ErrNotQuarantined
	}
	if q.State == database.QuarantineLifting {
		return fmt.Errorf("the quarantine of %s/%s is lifted already; what's left waits for its nodes", env.App, env.Name)
	}
	if busy := d.occupied(env); busy != "" {
		return fmt.Errorf("the quarantine of %s/%s can't be lifted now: %s", env.App, env.Name, busy)
	}
	return nil
}

// occupied is what works on an environment now, or "".
func (d *Deployer) occupied(env *database.Environment) string {
	if busy := d.Busy(env.App, env.Name); busy != "" {
		return busy
	}
	if active, err := d.db.HasActiveDeployment(env.ID); err != nil || active {
		return "a deployment is in progress"
	}
	return ""
}

// StartQuarantines keeps quarantines as they should be until ctx ends.
// Installs without any do nothing here, not even a Docker call.
func (d *Deployer) StartQuarantines(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(quarantineInterval)
		defer ticker.Stop()
		for {
			d.settleQuarantines()
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (d *Deployer) settleQuarantines() {
	envs, err := d.db.ListEnvironments()
	if err != nil {
		logger.Error(err, "Quarantine: failed to list environments")
		return
	}
	var wg sync.WaitGroup
	for i := range envs {
		if envs[i].Quarantine != "" {
			wg.Go(func() { d.settleQuarantine(&envs[i]) })
		}
	}
	wg.Wait()
}

func (d *Deployer) settleQuarantine(e *database.Environment) {
	defer d.lockQuarantine(e.ID)()
	if err := d.settleLocked(e.App, e.Name); err != nil {
		logger.Warn(fmt.Sprintf("Quarantine: %s/%s: %v", e.App, e.Name, err))
	}
}

// settleAfter goes over an environment in quarantine once something that
// was running when it was put there, or that lifts it, has ended.
func (d *Deployer) settleAfter(app, env string) {
	if e, err := d.db.GetEnvironment(app, env); err == nil && e != nil && e.Quarantined() {
		d.running.Go(func() { d.settleQuarantine(e) })
	}
}

// settleLocked makes an environment what its quarantine says.
func (d *Deployer) settleLocked(app, name string) error {
	env, err := d.db.GetEnvironment(app, name)
	if err != nil || env == nil {
		return err
	}
	if env.ReplicaList, err = d.db.ListReplicas(env.ID); err != nil {
		return err
	}
	q, err := d.db.GetQuarantine(env.ID)
	if err != nil || q == nil {
		return err
	}
	if q.State == database.QuarantineDeploying {
		if q, err = d.afterCleanDeploy(env, q); err != nil || q.State == database.QuarantineDeploying {
			return err
		}
	}
	if q.State == database.QuarantineLifting {
		return d.letGo(env, q)
	}
	return d.hold(env, q)
}

// afterCleanDeploy moves a quarantine on once the deploy that lifts it has
// ended, a restart of Docktrine included.
func (d *Deployer) afterCleanDeploy(env *database.Environment, q *database.Quarantine) (*database.Quarantine, error) {
	active, err := d.db.HasActiveDeployment(env.ID)
	if err != nil || active {
		return q, err
	}
	state, by, id := database.QuarantineOn, "", int64(0)
	if q.DeploymentID != nil {
		dep, err := d.db.GetDeployment(*q.DeploymentID)
		if err != nil {
			return q, err
		}
		if dep != nil && dep.Status == database.DeploymentSucceeded {
			state, by, id = database.QuarantineLifting, q.LiftedBy, dep.ID
		} else {
			logger.Warn(fmt.Sprintf("Quarantine: %s/%s stays in it: deployment #%d didn't succeed", env.App, env.Name, *q.DeploymentID))
		}
	}
	if err := d.db.SetQuarantineState(env.ID, state, by, id, time.Now()); err != nil {
		return q, err
	}
	return d.db.GetQuarantine(env.ID)
}

// quarantineNodes are the names of the nodes with something of env's.
func quarantineNodes(env *database.Environment, q *database.Quarantine) []string {
	names := []string{}
	add := func(name string) {
		if name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	add(env.Server)
	for _, r := range env.ReplicaList {
		if r.State != database.ReplicaStopped {
			add(r.Server)
		}
	}
	for _, n := range q.Nodes {
		add(n.Server)
	}
	sort.Strings(names)
	return names
}

func nodeOf(q *database.Quarantine, server string) database.QuarantineNode {
	for _, n := range q.Nodes {
		if n.Server == server {
			return n
		}
	}
	return database.QuarantineNode{Server: server}
}

// onNode runs work on a node's Docker, once it answers.
func (d *Deployer) onNode(name string, work func(context.Context, *client.Client, *database.Server) error) error {
	server, err := d.db.GetServerByName(name)
	if err != nil {
		return err
	}
	if server == nil {
		return errNodeGone
	}
	cli, err := connect(server)
	if err != nil {
		return fmt.Errorf("the node can't be reached: %w", err)
	}
	defer cli.Close()
	ctx, cancel := context.WithTimeout(context.Background(), quarantineWork)
	defer cancel()
	reach, stop := context.WithTimeout(ctx, quarantineReach)
	defer stop()
	if _, err := cli.Ping(reach); err != nil {
		return fmt.Errorf("the node can't be reached: %w", err)
	}
	return work(ctx, cli, server)
}

var errNodeGone = errors.New("the node isn't in Docktrine any more, so its containers can't be reached")

// hold keeps an environment in quarantine, on every node.
func (d *Deployer) hold(env *database.Environment, q *database.Quarantine) error {
	busy := d.occupied(env)
	names := quarantineNodes(env, q)
	errs := make([]error, len(names)+1)
	var wg sync.WaitGroup
	// One that waits for a slow gateway doesn't hold the containers up
	wg.Go(func() { errs[len(names)] = d.settleRoutes(env, q) })
	var mu sync.Mutex
	finished := false
	for i, name := range names {
		wg.Go(func() {
			n := nodeOf(q, name)
			before := n
			err := d.onNode(name, func(ctx context.Context, cli *client.Client, _ *database.Server) error {
				return d.holdNode(ctx, cli, env, &n)
			})
			now := time.Now().UTC()
			n.CheckedAt, n.Done, n.Error = &now, true, ""
			if err != nil {
				n.Done, n.Error = false, err.Error()
			} else if busy != "" {
				// What it does may still start something: settleAfter looks again
				n.Done, n.Error = false, "finished once this ends: "+busy
			}
			errs[i] = d.db.SaveQuarantineNode(env.ID, n)
			if n.Done && !before.Done {
				mu.Lock()
				finished = true
				mu.Unlock()
			}
			switch {
			case n.Done && before.Error != "":
				d.auditQuarantine(env, "env.quarantine_node", name)
			case !n.Done && n.Error != before.Error:
				logger.Warn(fmt.Sprintf("Quarantine: %s/%s on %s: %s", env.App, env.Name, name, n.Error))
			}
		})
	}
	wg.Wait()
	if finished {
		d.syncServices(context.Background(), nil)
	}
	return errors.Join(errs...)
}

// holdNode pauses env's containers on a node and takes them off their
// networks. n gets what they were like, which is saved before anything
// changes.
func (d *Deployer) holdNode(ctx context.Context, cli *client.Client, env *database.Environment, n *database.QuarantineNode) error {
	list, err := environmentContainers(ctx, cli, workloadOf(env))
	if err != nil {
		return err
	}
	known := map[string]database.QuarantinedContainer{}
	for _, c := range n.Containers {
		known[c.ID] = c
	}
	n.Containers = []database.QuarantinedContainer{}
	for _, c := range list {
		in, err := cli.ContainerInspect(ctx, c.ID)
		if errdefs.IsNotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		rec, ok := known[c.ID]
		if !ok {
			rec = recordContainer(in)
		}
		rec.State = in.State.Status
		rec.Running = rec.Running || in.State.Running || in.State.Restarting
		// Back on one, by a deploy that was running, say
		for _, net := range networksOf(in) {
			if !slices.ContainsFunc(rec.Networks, func(o database.QuarantinedNetwork) bool { return o.Name == net.Name }) {
				rec.Networks = append(rec.Networks, net)
			}
		}
		n.Containers = append(n.Containers, rec)
	}
	sort.Slice(n.Containers, func(i, j int) bool { return n.Containers[i].Name < n.Containers[j].Name })
	n.Done = false
	if err := d.db.SaveQuarantineNode(env.ID, *n); err != nil {
		return err
	}
	// All of them paused first, so none has time to act on the others
	var errs []error
	each := func(work func(types.ContainerJSON) error) {
		for i := range n.Containers {
			c := &n.Containers[i]
			in, err := cli.ContainerInspect(ctx, c.ID)
			if err == nil {
				err = work(in)
			}
			if err != nil && !errdefs.IsNotFound(err) {
				errs = append(errs, fmt.Errorf("%s: %w", c.Name, err))
			}
		}
	}
	each(func(in types.ContainerJSON) error { return pauseContainer(ctx, cli, in) })
	each(func(in types.ContainerJSON) error {
		for _, net := range networksOf(in) {
			if err := cli.NetworkDisconnect(ctx, net.Name, in.ID, true); err != nil && !errdefs.IsNotFound(err) {
				return fmt.Errorf("leaving the network %s: %w", net.Name, err)
			}
		}
		return nil
	})
	// As it is now, not as it was asked to be
	each(func(in types.ContainerJSON) error {
		for i := range n.Containers {
			if n.Containers[i].ID == in.ID {
				n.Containers[i].State = in.State.Status
			}
		}
		if in.State.Running && !in.State.Paused {
			return errors.New("it still runs")
		}
		if left := networksOf(in); len(left) > 0 {
			return fmt.Errorf("it's still on the network %s", left[0].Name)
		}
		return nil
	})
	return errors.Join(errs...)
}

// pauseContainer pauses a container, and keeps Docker from starting it
// again by itself.
func pauseContainer(ctx context.Context, cli *client.Client, in types.ContainerJSON) error {
	if p := in.HostConfig.RestartPolicy; !p.IsNone() {
		if _, err := cli.ContainerUpdate(ctx, in.ID, container.UpdateConfig{RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled}}); err != nil {
			return fmt.Errorf("turning off its restarts: %w", err)
		}
	}
	if in.State.Restarting {
		// Between two crashes there is nothing to pause
		return cli.ContainerKill(ctx, in.ID, "SIGKILL")
	}
	if !in.State.Running || in.State.Paused {
		return nil
	}
	err := cli.ContainerPause(ctx, in.ID)
	if err != nil {
		// It may have ended just now
		if now, ierr := cli.ContainerInspect(ctx, in.ID); ierr == nil && (now.State.Paused || !now.State.Running) {
			return nil
		}
		return fmt.Errorf("pausing: %w", err)
	}
	return nil
}

func recordContainer(in types.ContainerJSON) database.QuarantinedContainer {
	return database.QuarantinedContainer{
		ID:             in.ID,
		Name:           strings.TrimPrefix(in.Name, "/"),
		Service:        in.Config.Labels[composeService],
		Image:          in.Config.Image,
		Restart:        string(in.HostConfig.RestartPolicy.Name),
		RestartRetries: in.HostConfig.RestartPolicy.MaximumRetryCount,
		Networks:       []database.QuarantinedNetwork{},
		NodeAccess:     nodeAccess(in.HostConfig),
	}
}

// networksOf are the networks a container can leave: not the node's own,
// nor another container's.
func networksOf(in types.ContainerJSON) []database.QuarantinedNetwork {
	out := []database.QuarantinedNetwork{}
	if in.NetworkSettings == nil {
		return out
	}
	for name, ep := range in.NetworkSettings.Networks {
		if name == "host" || name == "none" {
			continue
		}
		n := database.QuarantinedNetwork{Name: name}
		if ep != nil {
			n.Aliases, n.Links, n.Priority = ep.Aliases, ep.Links, ep.GwPriority
			if ep.IPAMConfig != nil {
				n.IPv4, n.IPv6 = ep.IPAMConfig.IPv4Address, ep.IPAMConfig.IPv6Address
			}
		}
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// nodeAccess is how a container reaches its node besides the network: what
// a quarantine can't say was left alone.
func nodeAccess(h *container.HostConfig) []string {
	var out []string
	if h.Privileged {
		out = append(out, "it's privileged")
	}
	if h.NetworkMode.IsHost() {
		out = append(out, "it's on the node's own network, which it can't leave: paused, its connections stay open")
	}
	if h.PidMode.IsHost() {
		out = append(out, "it sees the node's processes")
	}
	paths := []string{}
	for _, b := range h.Binds {
		if source, _, _ := strings.Cut(b, ":"); path.IsAbs(source) {
			paths = append(paths, source)
		}
	}
	for _, m := range h.Mounts {
		if m.Type == "bind" {
			paths = append(paths, m.Source)
		}
	}
	for _, p := range paths {
		if strings.HasSuffix(p, "docker.sock") {
			out = append(out, "it has the node's Docker socket ("+p+")")
		} else {
			out = append(out, "it mounts the node's "+p)
		}
	}
	for _, dev := range h.Devices {
		out = append(out, "it has the node's device "+dev.PathOnHost)
	}
	return out
}

// letGo puts back what a lifted quarantine left, on every node that can
// be reached, and ends it once none is left.
func (d *Deployer) letGo(env *database.Environment, q *database.Quarantine) error {
	if err := d.claim(env.App, env.Name, "its quarantine is being lifted"); err != nil {
		// The next look goes on
		return nil
	}
	defer d.release(env.App, env.Name)
	errs := make([]error, len(q.Nodes))
	left := make([]bool, len(q.Nodes))
	var wg sync.WaitGroup
	for i, n := range q.Nodes {
		wg.Go(func() {
			err := d.onNode(n.Server, func(ctx context.Context, cli *client.Client, s *database.Server) error {
				return d.liftNode(ctx, cli, s, env, q, n)
			})
			if err == nil || errors.Is(err, errNodeGone) {
				errs[i] = d.db.DeleteQuarantineNode(env.ID, n.Server)
				return
			}
			left[i] = true
			if err.Error() != n.Error {
				logger.Warn(fmt.Sprintf("Quarantine: lifting %s/%s on %s: %v", env.App, env.Name, n.Server, err))
			}
			now := time.Now().UTC()
			n.Done, n.Error, n.CheckedAt = false, err.Error(), &now
			errs[i] = d.db.SaveQuarantineNode(env.ID, n)
		})
	}
	wg.Wait()
	d.syncServices(context.Background(), nil)
	if err := errors.Join(append(errs, d.settleRoutes(env, q))...); err != nil {
		return err
	}
	if now, err := d.db.GetQuarantine(env.ID); err != nil || now == nil || !now.RoutesDone || slices.Contains(left, true) {
		return err
	}
	if err := d.db.EndQuarantine(env.ID); err != nil {
		return err
	}
	logger.Info(fmt.Sprintf("Quarantine: %s/%s is out of it", env.App, env.Name))
	d.auditQuarantine(env, "env.quarantine_end", "")
	return nil
}

// liftNode lets env's containers on a node go on, or removes them when a
// deploy took their place.
func (d *Deployer) liftNode(ctx context.Context, cli *client.Client, s *database.Server, env *database.Environment, q *database.Quarantine, n database.QuarantineNode) error {
	current := ""
	if env.CurrentDeploymentID != nil {
		current = strconv.FormatInt(*env.CurrentDeploymentID, 10)
	}
	var replica *database.Replica
	for i := range env.ReplicaList {
		if env.ReplicaList[i].Server == n.Server {
			replica = &env.ReplicaList[i]
		}
	}
	replaced := q.DeploymentID != nil || replica == nil
	if !replaced && (replica.State == database.ReplicaLost || env.Replicated() &&
		(replica.DeploymentID == nil || strconv.FormatInt(*replica.DeploymentID, 10) != current)) {
		// Its place was taken, or it's behind: the keeper removes or
		// replaces what's there, and it doesn't run until then
		return nil
	}
	type held struct {
		rec database.QuarantinedContainer
		in  types.ContainerJSON
	}
	var containers []held
	for _, rec := range n.Containers {
		in, err := cli.ContainerInspect(ctx, rec.ID)
		if errdefs.IsNotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		containers = append(containers, held{rec, in})
	}
	var errs []error
	if replaced {
		for _, c := range containers {
			if q.DeploymentID != nil && c.in.Config.Labels[LabelDeployment] == current {
				continue
			}
			if err := cli.ContainerRemove(ctx, c.in.ID, container.RemoveOptions{Force: true}); err != nil && !errdefs.IsNotFound(err) {
				errs = append(errs, fmt.Errorf("removing %s: %w", c.rec.Name, err))
			}
		}
		return errors.Join(errs...)
	}
	for _, c := range containers {
		if err := d.rejoin(ctx, cli, s, env, c.rec, c.in); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", c.rec.Name, err))
		}
	}
	if len(errs) > 0 {
		// Not half of a stack: it goes on once all of it can
		return errors.Join(errs...)
	}
	// One on another's network needs that one to run
	sort.SliceStable(containers, func(i, j int) bool {
		return !containers[i].in.HostConfig.NetworkMode.IsContainer() && containers[j].in.HostConfig.NetworkMode.IsContainer()
	})
	for _, c := range containers {
		if err := goOn(ctx, cli, c.rec, c.in); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", c.rec.Name, err))
		}
	}
	return errors.Join(errs...)
}

// rejoin puts a container back on the networks it had. The shared one
// follows the node's isolation, which may have changed meanwhile.
func (d *Deployer) rejoin(ctx context.Context, cli *client.Client, s *database.Server, env *database.Environment, rec database.QuarantinedContainer, in types.ContainerJSON) error {
	own := workloadOf(env).network()
	has := func(list []database.QuarantinedNetwork, name string) bool {
		return slices.ContainsFunc(list, func(n database.QuarantinedNetwork) bool { return n.Name == name })
	}
	wanted := slices.Clone(rec.Networks)
	if has(wanted, own) {
		if s.Isolated {
			wanted = slices.DeleteFunc(wanted, func(n database.QuarantinedNetwork) bool { return n.Name == Network })
		} else if !has(wanted, Network) && in.Config.Labels[LabelShared] == "true" {
			// As SetIsolation does
			n := database.QuarantinedNetwork{Name: Network, Priority: -1}
			if rec.Service != "" {
				n.Aliases = []string{rec.Service}
			}
			wanted = append(wanted, n)
		}
	}
	now := networksOf(in)
	for _, n := range wanted {
		if has(now, n.Name) {
			continue
		}
		var err error
		switch n.Name {
		case Network:
			err = ensureNetwork(ctx, cli)
		case own:
			_, _, err = ensureEnvNetwork(ctx, cli, workloadOf(env))
		}
		if err != nil {
			return err
		}
		ep := &network.EndpointSettings{Aliases: n.Aliases, Links: n.Links, GwPriority: n.Priority}
		if n.IPv4 != "" || n.IPv6 != "" {
			ep.IPAMConfig = &network.EndpointIPAMConfig{IPv4Address: n.IPv4, IPv6Address: n.IPv6}
		}
		if err := cli.NetworkConnect(ctx, n.Name, in.ID, ep); err != nil {
			return fmt.Errorf("joining the network %s again: %w", n.Name, err)
		}
	}
	return nil
}

// goOn lets a container run again, if it ran.
func goOn(ctx context.Context, cli *client.Client, rec database.QuarantinedContainer, in types.ContainerJSON) error {
	policy := container.RestartPolicy{Name: container.RestartPolicyMode(rec.Restart), MaximumRetryCount: rec.RestartRetries}
	off := !policy.IsNone() && in.HostConfig.RestartPolicy.IsNone()
	if inSandbox(in) {
		// gVisor only sees the networks a container starts with, and lets
		// nothing about a paused one be changed
		if in.State.Paused {
			if err := cli.ContainerUnpause(ctx, in.ID); err != nil {
				return err
			}
		}
		if in.State.Paused || rec.Running && (off || !in.State.Running) {
			if err := cli.ContainerRestart(ctx, in.ID, container.StopOptions{}); err != nil {
				return err
			}
		}
	}
	if off {
		if _, err := cli.ContainerUpdate(ctx, in.ID, container.UpdateConfig{RestartPolicy: policy}); err != nil {
			return fmt.Errorf("turning its restarts on again: %w", err)
		}
	}
	if inSandbox(in) {
		return nil
	}
	if in.State.Paused {
		return cli.ContainerUnpause(ctx, in.ID)
	}
	if rec.Running && !in.State.Running {
		// Its node restarted meanwhile
		return cli.ContainerStart(ctx, in.ID, container.StartOptions{})
	}
	return nil
}

// dropQuarantined removes what a clean deploy replaces, once its images
// are on the node: paused containers go without running again.
func (d *Deployer) dropQuarantined(ctx context.Context, cli *client.Client, t target, log *deployLog) error {
	if !t.clean {
		return nil
	}
	list, err := environmentContainers(ctx, cli, t.workload())
	if err != nil {
		return err
	}
	for _, c := range list {
		if c.Labels[LabelDeployment] == strconv.FormatInt(t.deploymentID, 10) {
			continue
		}
		log.Printf("Removing %s, which was in quarantine", strings.TrimPrefix(firstName(c.Names), "/"))
		if err := cli.ContainerRemove(ctx, c.ID, container.RemoveOptions{Force: true}); err != nil && !errdefs.IsNotFound(err) {
			return fmt.Errorf("removing what was in quarantine: %w", err)
		}
	}
	return nil
}

// settleRoutes takes an environment's hostnames and ports off the gateway,
// or puts them back once its quarantine is lifted, until that worked once.
func (d *Deployer) settleRoutes(env *database.Environment, q *database.Quarantine) error {
	if q.RoutesDone {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	problem := ""
	if err := d.switchRoutes(ctx, env, q.State != database.QuarantineOn); err != nil {
		problem = err.Error()
		if problem != q.RoutesError {
			logger.Warn(fmt.Sprintf("Quarantine: routes of %s/%s: %v", env.App, env.Name, err))
		}
	}
	return d.db.SetQuarantineRoutes(env.ID, problem == "", problem)
}

func (d *Deployer) switchRoutes(ctx context.Context, env *database.Environment, on bool) error {
	s, err := d.db.GetLBSettings()
	if err != nil {
		return err
	}
	var errs []error
	hosts, err := d.db.ListProxyHosts(env.ID)
	if err != nil {
		return err
	}
	// NPM is retired once the move to the load balancer is over
	if len(hosts) > 0 && d.cfg.NPM != nil && (s.Router != lb.RouterLB || s.SideBySide()) {
		for _, h := range hosts {
			if err := d.cfg.NPM.EnableProxyHost(h.NpmID, on); err != nil {
				errs = append(errs, fmt.Errorf("%s in NPM: %w", h.Domain, err))
			}
		}
	}
	routes, err := d.db.ListLBEnvironmentRoutes(env.ID)
	if err != nil {
		return err
	}
	// PrepareRoutes turns them off
	if len(routes) > 0 && d.lb != nil && s.Active() {
		live, err := d.lb.Apply(ctx, "quarantine:"+env.App+"/"+env.Name)
		if err != nil {
			errs = append(errs, fmt.Errorf("the load balancer: %w", err))
		} else if !live {
			errs = append(errs, errors.New("the load balancer doesn't load changes now, so it still has them as they were"))
		}
	}
	return errors.Join(errs...)
}

// auditQuarantine records what Docktrine finished by itself, on a node.
func (d *Deployer) auditQuarantine(env *database.Environment, action, node string) {
	e := &database.AuditEvent{Actor: "docktrine", Via: "system", Action: action,
		Target: "env:" + env.App + "/" + env.Name, Outcome: database.AuditOK}
	if node != "" {
		e.Detail = map[string]any{"node": node}
	}
	if err := d.db.RecordAudit(e); err != nil {
		logger.Warn("Quarantine: audit: " + err.Error())
	}
}

// QuarantineView is an environment's quarantine, and what it could read.
type QuarantineView struct {
	App         string `json:"app"`
	Environment string `json:"environment"`
	Quarantined bool   `json:"quarantined"`
	// Every node and the routes are done
	Complete bool `json:"complete"`
	// nil when there's none
	Quarantine *database.Quarantine `json:"quarantine,omitempty"`
	Reads      Reads                `json:"reads"`
}

// Reads is what an environment could read, by name: what to change after
// it was taken over.
type Reads struct {
	// The environment its secrets are kept under: preview for previews
	SecretsOf string   `json:"secrets_of"`
	Secrets   []string `json:"secrets"`
	// Managed databases, whose passwords rotate by themselves
	Databases []ReadsDatabase `json:"databases"`
	// Other apps' private services it may connect to
	Links []links.Ref `json:"links"`
	// How its containers reach their node, besides the network
	Node []string `json:"node"`
	// Node is all of it: its containers were looked at, on every node
	NodeKnown bool `json:"node_known"`
}

type ReadsDatabase struct {
	Database string `json:"database"`
	Secret   string `json:"secret"`
}

// ViewQuarantine is an environment's quarantine. Without one it says what
// the environment can read all the same.
func (d *Deployer) ViewQuarantine(env *database.Environment) (*QuarantineView, error) {
	q, err := d.db.GetQuarantine(env.ID)
	if err != nil {
		return nil, err
	}
	v := &QuarantineView{App: env.App, Environment: env.Name, Quarantine: q,
		Reads: Reads{SecretsOf: env.Name, Secrets: []string{}, Databases: []ReadsDatabase{}, Links: []links.Ref{}, Node: []string{}}}
	if q != nil {
		v.Quarantined = q.State != database.QuarantineLifting
		v.Complete = q.RoutesDone && len(q.Nodes) > 0 && !slices.ContainsFunc(q.Nodes, func(n database.QuarantineNode) bool { return !n.Done })
		v.Reads.NodeKnown = v.Quarantined && len(q.Nodes) > 0
		for _, n := range q.Nodes {
			v.Reads.NodeKnown = v.Reads.NodeKnown && n.Done
			for _, c := range n.Containers {
				for _, a := range c.NodeAccess {
					v.Reads.Node = append(v.Reads.Node, c.Name+" on "+n.Server+": "+a)
				}
			}
		}
	}
	databases, err := d.db.ListEnvironmentManagedLinks(env.App, env.Name)
	if err != nil {
		return nil, err
	}
	managed := map[string]bool{}
	for _, l := range databases {
		managed[l.SecretKey], managed[l.ReplicasKey] = true, true
		v.Reads.Databases = append(v.Reads.Databases, ReadsDatabase{Database: l.Database, Secret: l.SecretKey})
	}
	if env.CurrentDeploymentID != nil {
		dep, err := d.db.GetDeployment(*env.CurrentDeploymentID)
		if err != nil {
			return nil, err
		}
		if dep != nil && dep.Spec != nil {
			v.Reads.SecretsOf = secretScope(dep.Spec)
			for _, s := range dep.Spec.Secrets {
				if !managed[s] {
					v.Reads.Secrets = append(v.Reads.Secrets, s)
				}
			}
			if dep.Spec.Setup != nil {
				v.Reads.Node = append(v.Reads.Node, "its setup command gets the node's Docker socket")
			}
		}
	}
	all, err := d.db.ListLinks()
	if err != nil {
		return nil, err
	}
	for _, l := range all {
		if l.Consumer == (links.Ref{App: env.App, Environment: env.Name}) && l.State == links.StateAllowed {
			v.Reads.Links = append(v.Reads.Links, l.Provider)
		}
	}
	return v, nil
}
