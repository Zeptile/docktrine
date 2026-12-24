package managed

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/errdefs"
)

// Read replicas (docs/roadmap/managed-databases.md#replication): adding,
// copying again and removing them. replica_watch.go looks after them.

const (
	// A replica that was copied has this long to follow the primary
	followPatience = 15 * time.Minute
	// How often the log says how far a copy is
	copyEvery = time.Minute
)

// copies says whether an operation copies the primary to a replica.
func copies(kind string) bool {
	return kind == database.OperationReplicaAdd || kind == database.OperationReplicaRebuild
}

// replicaTarget is targetOf for a replica, which has to know its primary.
func (m *Manager) replicaTarget(d *database.ManagedDatabase, inst *database.ManagedInstance) (target, error) {
	t := targetOf(d, inst)
	e, err := m.db.GetManagedEndpoint(d.ID, database.EndpointPrimary)
	if err != nil {
		return t, err
	}
	if e == nil {
		return t, errNoName
	}
	t.in.Upstream = &Upstream{Host: Hostname(d.Name), Address: e.Address, Port: e.Port}
	return t, nil
}

var errNoName = errors.New("the primary has no name on the private network yet: restart it once its node is on it")

// ReplicaRequest is a replica that someone wants.
type ReplicaRequest struct {
	Node string `json:"node"`
}

// ReplicaPlan is what adding a replica would take.
type ReplicaPlan struct {
	Checks []deploy.Check `json:"checks"`
	Node   string         `json:"node"`
	// What is copied
	SizeBytes int64 `json:"size_bytes"`
}

// PlanReplica checks that a node can take a replica.
func (m *Manager) PlanReplica(ctx context.Context, d *database.ManagedDatabase, req ReplicaRequest) (*ReplicaPlan, error) {
	if strings.TrimSpace(req.Node) == "" {
		return nil, invalid("say which node the replica goes on")
	}
	server, err := m.db.GetServerByName(req.Node)
	if err != nil {
		return nil, err
	}
	if server == nil {
		return nil, invalid("there is no node called %s", req.Node)
	}
	p := &ReplicaPlan{Checks: []deploy.Check{}, Node: server.Name}
	add := func(id, status, title, detail string) {
		p.Checks = append(p.Checks, deploy.Check{ID: id, Status: status, Title: title, Detail: detail})
	}
	primary := d.Primary()
	if primary == nil || d.State != database.ManagedRunning {
		add("running", deploy.CheckFailed, d.Name+" isn't running", "A replica is copied from it. Start it first.")
		return p, nil
	}
	for i := range d.Instances {
		in := &d.Instances[i]
		if in.Server != server.Name || in.Role == database.RoleFenced && in.Fence != database.FencePending {
			continue
		}
		if in.Role == database.RoleReplica {
			add("node", deploy.CheckFailed, "There is a replica on "+server.Name+" already", "")
		} else if in.Role == database.RoleFenced {
			add("node", deploy.CheckFailed, "The old primary on "+server.Name+" hasn't been seen stopped yet", "")
		} else {
			add("node", deploy.CheckFailed, "The primary is on "+server.Name, "A replica is for when that node is lost, or busy: choose another one.")
		}
		return p, nil
	}
	if len(d.Replicas()) >= database.MaxReplicas {
		add("replicas", deploy.CheckFailed, fmt.Sprintf("It has %d replicas, the most there can be", database.MaxReplicas), "")
		return p, nil
	}
	if ok, err := m.replicaNetwork(d, server, add); err != nil || !ok {
		return p, err
	}

	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	usage, err := deploy.MeasureServer(ctx, server)
	if err != nil {
		add("server", deploy.CheckFailed, "Can't reach "+server.Name, err.Error())
		return p, nil
	}
	n, err := connect(server)
	if err != nil {
		return nil, err
	}
	defer n.Close()
	err = m.inside(ctx, d, false, func(from *node, t target) error {
		h, err := m.driver.Health(ctx, from, t.in)
		if err != nil {
			add("running", deploy.CheckFailed, d.Name+" doesn't answer", err.Error())
			return nil
		}
		p.SizeBytes = h.SizeBytes
		here, err := n.cli.Info(ctx)
		if err != nil {
			return err
		}
		there, err := from.cli.Info(ctx)
		if err != nil {
			return err
		}
		if here.Architecture != there.Architecture {
			add("cpu", deploy.CheckFailed, fmt.Sprintf("%s has another kind of processor (%s) than %s (%s)", server.Name, here.Architecture, primary.Server, there.Architecture),
				"PostgreSQL's files can't be read on it.")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if failed(p.Checks) {
		return p, nil
	}
	free, reserve := usage.DiskTotal-usage.DiskUsed, m.reserve(usage.DiskTotal)
	needs := p.SizeBytes + int64(m.driver.DiskMB(d.MemoryMB))<<20
	disk := deploy.Check{ID: "disk", Status: deploy.CheckOK, Title: fmt.Sprintf("Enough room for a copy of its %s", formatBytes(p.SizeBytes)),
		Detail: fmt.Sprintf("It needs %s of the %s free on %s.", formatBytes(needs), formatBytes(free), server.Name)}
	if free-needs < reserve {
		disk.Status, disk.Title = deploy.CheckFailed, fmt.Sprintf("Not enough room for a copy of its %s", formatBytes(p.SizeBytes))
		disk.Detail = fmt.Sprintf("It needs %s, %s are free on %s, and %s stay free.", formatBytes(needs), formatBytes(free), server.Name, formatBytes(reserve))
	}
	p.Checks = append(p.Checks, disk, memoryCheck(usage, d.MemoryMB))
	if d.CPUs > float64(usage.CPUs) {
		add("cpus", deploy.CheckFailed, fmt.Sprintf("%s has %d CPUs, fewer than the %g that %s has", server.Name, usage.CPUs, d.CPUs, d.Name), "")
	}
	found, err := n.inTheWay(ctx, targetOf(d, &database.ManagedInstance{Number: nextNumber(d), Server: server.Name, Volume: containerName(d.Name, nextNumber(d))}))
	if err != nil {
		return nil, err
	}
	if found != nil {
		add("leftovers", deploy.CheckFailed, strings.ToUpper(found.Error()[:1])+found.Error()[1:], "")
	}
	add("primary", deploy.CheckInfo, d.Name+" keeps running", "It's read once from beginning to end for the copy, which makes it slower on a busy disk.")
	return p, nil
}

func (m *Manager) replicaNetwork(d *database.ManagedDatabase, server *database.Server, add func(id, status, title, detail string)) (bool, error) {
	const needs = "A replica gets the primary's changes over the private network."
	for _, name := range []string{d.Primary().Server, server.Name} {
		_, why, err := m.address(name)
		if err != nil {
			return false, err
		}
		if why != "" {
			add("network", deploy.CheckFailed, strings.ToUpper(why[:1])+why[1:], needs)
			return false, nil
		}
	}
	e, err := m.db.GetManagedEndpoint(d.ID, database.EndpointPrimary)
	if err != nil {
		return false, err
	}
	if e == nil {
		add("network", deploy.CheckFailed, d.Name+" has no name on the private network yet", needs+" Restart it to give it one.")
		return false, nil
	}
	add("network", deploy.CheckOK, "Both nodes are on the private network", "")
	return true, nil
}

func nextNumber(d *database.ManagedDatabase) int {
	number := d.Epoch
	for _, in := range d.Instances {
		number = max(number, in.Number)
	}
	return number + 1
}

// inTheWay finds something on the node that isn't ours with the name of what
// is to be made, or nil.
func (n *node) inTheWay(ctx context.Context, t target) (found, err error) {
	if _, err := n.container(ctx, t); errors.Is(err, errNotOurs) {
		return err, nil
	} else if err != nil {
		return nil, err
	}
	for _, name := range []string{t.in.Data, t.in.Config, t.in.Runtime} {
		if _, err := n.volume(ctx, t, name); errors.Is(err, errNotOurs) {
			return err, nil
		} else if err != nil {
			return nil, err
		}
	}
	name := networkName(t.db.Name)
	net, err := n.cli.NetworkInspect(ctx, name, network.InspectOptions{})
	if errdefs.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if net.Labels[LabelID] != t.db.Stanza {
		return notOurs("network", name), nil
	}
	return nil, nil
}

// AddReplica copies a database to another node, in the background, and has
// the copy follow it.
func (m *Manager) AddReplica(ctx context.Context, d *database.ManagedDatabase, req ReplicaRequest, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	p, err := m.PlanReplica(ctx, d, req)
	if err != nil {
		return nil, nil, err
	}
	if failed(p.Checks) {
		return nil, nil, &PreflightError{p.Checks}
	}
	op, err := m.db.BeginManagedReplica(d, p.Node, func(number int) string { return containerName(d.Name, number) }, by)
	if err != nil {
		return nil, nil, err
	}
	return m.begun(op)
}

// RebuildReplica copies the primary to a replica again. It DELETES the
// replica's data first, which is only a copy.
func (m *Manager) RebuildReplica(d *database.ManagedDatabase, number int, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	return m.changeReplica(d, number, database.OperationReplicaRebuild, by)
}

// RemoveReplica removes a replica with its data. If its node doesn't answer,
// that goes once it does.
func (m *Manager) RemoveReplica(d *database.ManagedDatabase, number int, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	return m.changeReplica(d, number, database.OperationReplicaRemove, by)
}

func (m *Manager) changeReplica(d *database.ManagedDatabase, number int, kind, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	op, err := m.db.BeginManagedReplicaChange(d, number, kind, by)
	if err != nil {
		return nil, nil, err
	}
	return m.begun(op)
}

// onPrimary does something on the primary's node, which must answer.
func (m *Manager) onPrimary(d *database.ManagedDatabase, do func(*node, target) error) error {
	inst := d.Primary()
	if inst == nil {
		return ErrNoContainer
	}
	n, err := m.node(inst.Server)
	if err != nil {
		return err
	}
	defer n.Close()
	return do(n, targetOf(d, inst))
}

// kept are the numbers of the replicas that a primary keeps its log for.
func kept(d *database.ManagedDatabase) []int {
	list := []int{}
	for _, r := range d.Replicas() {
		if r.State != database.ManagedReplicaLost && r.State != database.ManagedReplicaOutdated {
			list = append(list, r.Number)
		}
	}
	return list
}

// stopReplica removes a replica's container before it's copied again.
func (j *job) stopReplica(ctx context.Context) error {
	defer j.m.replicas.lock(j.db.ID)()
	// Whoever reads from it goes elsewhere first
	if err := j.m.reroute(ctx, j.db); err != nil {
		j.logf("WARNING: %v", err)
	}
	return j.n.stopAndRemove(ctx, j.target)
}

func (n *node) stopAndRemove(ctx context.Context, t target) error {
	c, err := n.container(ctx, t)
	if err != nil || c == nil {
		return err
	}
	if c.State.Running || c.State.Restarting {
		if err := n.cli.ContainerStop(ctx, c.ID, container.StopOptions{}); err != nil {
			return fmt.Errorf("stopping its container: %w", err)
		}
	}
	return n.removeContainer(ctx, t)
}

// copyPrimary fills the replica's data volume with a copy of the primary,
// which runs on. Killed anywhere it starts over, with another password.
func (j *job) copyPrimary(ctx context.Context) error {
	if c, err := j.n.container(ctx, j.target); err != nil {
		return err
	} else if c != nil {
		return errors.New("there is a container on its data already")
	}
	d := j.m.driver
	usage, err := j.measure(ctx)
	if err != nil {
		return err
	}
	password, err := newPassword()
	if err != nil {
		return err
	}
	if err := j.m.onPrimary(j.db, func(n *node, p target) error {
		// One from before there were replicas doesn't look for what KeepLog
		// writes
		if err := n.WriteFiles(ctx, p.in.Config, d.Files(p.spec, p.in)); err != nil {
			return fmt.Errorf("writing the primary's config: %w", err)
		}
		f, err := d.Following(ctx, n, p.spec, p.in)
		if err != nil {
			return fmt.Errorf("asking the primary: %w", err)
		}
		if err := d.KeepLog(ctx, n, p.spec, p.in, j.m.keepFor(f)); err != nil {
			return fmt.Errorf("having the primary keep its log: %w", err)
		}
		if err := d.AllowReplica(ctx, n, p.in, j.inst.Number, password); err != nil {
			return fmt.Errorf("letting it sign in to the primary: %w", err)
		}
		return nil
	}); err != nil {
		return err
	}
	if err := d.SetUpReplica(ctx, j.n, j.in, password); err != nil {
		return err
	}
	// Its node's containers may open the primary's address now
	if err := j.open(ctx); err != nil {
		return err
	}
	s3, _, err := j.m.replicaS3(j.db)
	if err != nil {
		return err
	}
	if err := j.n.giveS3(ctx, d, j.target, s3); err != nil {
		return err
	}

	j.logf("Copying %s from %s to %s", j.db.Name, j.db.Primary().Server, j.inst.Server)
	began := time.Now()
	done := make(chan struct{})
	go j.sayCopied(ctx, done)
	err = d.CopyPrimary(ctx, j.n, j.spec, j.in, j.m.reserve(usage.DiskTotal))
	close(done)
	if err != nil {
		return fmt.Errorf("copying the primary: %w", err)
	}
	j.logf("Copied in %s", time.Since(began).Round(time.Second))
	_, err = j.m.writeReplica(ctx, j.n, j.target)
	return err
}

func (j *job) measure(ctx context.Context) (*deploy.Usage, error) {
	server, err := j.m.db.GetServerByName(j.inst.Server)
	if err != nil {
		return nil, err
	}
	if server == nil {
		return nil, errNodeRemoved
	}
	return deploy.MeasureServer(ctx, server)
}

func (j *job) sayCopied(ctx context.Context, done <-chan struct{}) {
	t := time.NewTicker(copyEvery)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		case <-t.C:
		}
		var at, total int64
		err := j.m.onPrimary(j.db, func(n *node, p target) (err error) {
			ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			at, total, err = j.m.driver.CopyProgress(ctx, n, p.in)
			return err
		})
		if err == nil && total > 0 {
			j.logf("Copied %s of %s", formatBytes(min(at, total)), formatBytes(total))
		}
	}
}

// writeReplica writes a replica's config, with what its data asks for: with
// less than its primary had it wouldn't start. held says that it has more of
// something than the database's config, until it has replayed that the
// primary has less.
func (m *Manager) writeReplica(ctx context.Context, n *node, t target) (held bool, err error) {
	plain := sum(m.driver.Files(t.spec, t.in))
	if t.in.Least, err = m.driver.Least(ctx, n, t.spec, t.in); err != nil {
		return false, err
	}
	files := m.driver.Files(t.spec, t.in)
	if err := n.WriteFiles(ctx, t.in.Config, files); err != nil {
		return false, fmt.Errorf("writing its config: %w", err)
	}
	return sum(files) != plain, nil
}

// replicaS3 is where replicas get what the primary no longer has, or nil,
// and a sum of it.
func (m *Manager) replicaS3(d *database.ManagedDatabase) (*S3, string, error) {
	_, s3, err := m.targets(d)
	if err != nil || s3 == nil || !s3.Sends() {
		return nil, "", err
	}
	keys, err := m.openS3(s3)
	if err != nil {
		return nil, "", err
	}
	return keys, sum(*keys), nil
}

func (n *node) giveS3(ctx context.Context, d Driver, t target, s3 *S3) error {
	if s3 != nil {
		if err := n.installTools(ctx); err != nil {
			return err
		}
	}
	return d.ReplicaS3(ctx, n, t.spec, t.in, s3)
}

// follow waits until the replica gets the primary's log as it's written, and
// has the replicas' name lead to it.
func (j *job) follow(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, followPatience)
	defer cancel()
	for {
		var f *Following
		err := j.m.onPrimary(j.db, func(n *node, p target) (err error) {
			f, err = j.m.driver.Following(ctx, n, p.spec, p.in)
			return err
		})
		if err == nil {
			r := f.replica(j.inst.Number)
			if r != nil && r.Streaming {
				break
			}
			if r == nil || r.Lost {
				return errors.New("the primary no longer has the log it needs next: too much was written meanwhile")
			}
			err = errors.New("it isn't connected to the primary")
			if out, lerr := j.n.logs(ctx, j.in.Container, "5"); lerr == nil && out != "" {
				err = fmt.Errorf("%w: %s", err, excerpt(out))
			}
		}
		if pause(ctx) != nil {
			return fmt.Errorf("it doesn't follow the primary: %w", err)
		}
	}
	if err := j.recordApplied(); err != nil {
		return err
	}
	now := time.Now().UTC()
	if err := j.m.db.SetReplicaCopied(j.inst.ID, database.ReplicaStatus{State: database.ManagedReplicaStreaming, StreamedAt: &now, LagAt: &now, Reads: true}); err != nil {
		return err
	}
	if err := j.m.reroute(ctx, j.db); err != nil {
		return err
	}
	return j.open(ctx)
}

func (j *job) recordApplied() error {
	_, s3, err := j.m.replicaS3(j.db)
	if err != nil {
		return err
	}
	return j.m.db.SetManagedApplied(j.inst.ID, j.m.wants(j.target, s3).String())
}

// failReplica ends an operation on a replica that failed. The primary was
// never touched.
func (j *job) failReplica(failed error) error {
	switch j.op.Kind {
	case database.OperationReplicaAdd:
		j.op.Message = failed.Error()
		if err := j.m.db.UndoManagedOperation(j.op.ID, j.op.Message); err != nil {
			return err
		}
		j.op.Status = database.OperationUndoing
		return j.undoReplica()
	case database.OperationReplicaRebuild:
		// There may be half a copy on it. The watch has the primary keep
		// nothing more for it
		if err := j.m.db.SetReplicaCopied(j.inst.ID, database.ReplicaStatus{State: database.ManagedReplicaLost, StreamedAt: j.inst.StreamedAt,
			Message: "copying it again failed: " + failed.Error()}); err != nil {
			return err
		}
	}
	return j.finishReplica(database.OperationFailed, failed.Error())
}

func (j *job) finishReplica(status, message string) error {
	state := j.op.Params.Before
	if primary := j.db.Primary(); primary != nil && state == database.ManagedRunning {
		state = j.with(primary).found()
	}
	return j.m.db.FinishManagedOperation(j.op, status, message, state)
}

// undoReplica removes what was made of a replica that couldn't be added.
func (j *job) undoReplica() error {
	defer j.m.lookAtReplicas()
	ctx, cancel := context.WithTimeout(context.Background(), undoTimeout)
	defer cancel()
	message := j.op.Message
	if inst := j.db.Instance(j.op.Params.Instance); inst != nil {
		if _, err := j.takeAway(ctx, inst); err != nil {
			return err
		}
	}
	return j.finishReplica(database.OperationFailed, message+". Nothing was changed in "+j.db.Name)
}

// takeAway takes a replica out of the database, and removes what it has.
// What couldn't be removed is said, and goes later.
func (j *job) takeAway(ctx context.Context, inst *database.ManagedInstance) (left string, err error) {
	defer j.m.replicas.lock(j.db.ID)()
	if err := j.m.db.RemoveManagedReplica(inst.ID); err != nil {
		return "", err
	}
	d, err := j.m.db.GetManagedDatabaseByID(j.db.ID)
	if err != nil || d == nil {
		return "", err
	}
	if err := j.m.reroute(ctx, d); err != nil {
		j.logf("WARNING: %v", err)
	}
	if d.State == database.ManagedRunning {
		// Or the watch does, once it answers
		attempt, cancel := context.WithTimeout(ctx, time.Minute)
		err := j.m.onPrimary(d, func(n *node, p target) error {
			_, err := j.m.driver.ForgetReplicas(attempt, n, p.in, kept(d))
			return err
		})
		cancel()
		if err != nil {
			j.logf("WARNING: the primary still keeps its log for it, until it answers: %v", err)
		}
	}
	if err := j.m.cleanInstance(ctx, d, inst); err != nil {
		left = fmt.Sprintf("What it has on %s is removed once that answers: %v", inst.Server, err)
		j.logf("WARNING: %s", left)
	}
	// The firewall of its node
	return left, j.open(ctx)
}

// cleanInstance removes everything of a replica that was taken out of its
// database.
func (m *Manager) cleanInstance(ctx context.Context, d *database.ManagedDatabase, inst *database.ManagedInstance) error {
	n, err := m.node(inst.Server)
	if errors.Is(err, errNodeRemoved) {
		logger.Info(fmt.Sprintf("Database %s: the node %s was removed from Docktrine, whatever is left of a replica there stays", d.Name, inst.Server))
		return m.db.DeleteManagedInstance(inst.ID)
	}
	if err != nil {
		return err
	}
	defer n.Close()
	ping, cancel := context.WithTimeout(ctx, 20*time.Second)
	_, err = n.cli.Ping(ping)
	cancel()
	if err != nil {
		return err
	}
	if err := n.removeHelpers(ctx, d.Stanza); err != nil {
		return err
	}
	t := targetOf(d, inst)
	if err := n.removeContainer(ctx, t); err != nil && !errors.Is(err, errNotOurs) {
		return err
	}
	if err := n.removeVolumes(ctx, t); err != nil {
		return err
	}
	alone := true
	for i := range d.Instances {
		alone = alone && (d.Instances[i].Server != inst.Server || d.Instances[i].ID == inst.ID)
	}
	if alone {
		if err := n.removeNetwork(ctx, t); err != nil {
			return err
		}
		// From when it was the primary
		if err := n.removeSnapshots(ctx, t); err != nil {
			return err
		}
	}
	return m.db.DeleteManagedInstance(inst.ID)
}

func (j *job) removeReplica(ctx context.Context) error {
	j.logf("Removing the replica on %s", j.inst.Server)
	left, err := j.takeAway(ctx, j.inst)
	j.op.Message = left
	return err
}

// stopReplicas stops them after the primary, which gives them the last of
// its log when it stops. One whose node is away is stopped by the watch.
func (j *job) stopReplicas(ctx context.Context) error {
	defer j.m.replicas.lock(j.db.ID)()
	for _, r := range j.db.Replicas() {
		if err := j.m.stopOne(ctx, targetOf(j.db, r)); err != nil {
			j.logf("WARNING: the replica on %s is stopped once that answers: %v", r.Server, err)
			continue
		}
		j.logf("Stopped the replica on %s", r.Server)
	}
	return nil
}

func (m *Manager) stopOne(ctx context.Context, t target) error {
	n, err := m.node(t.inst.Server)
	if err != nil {
		return err
	}
	defer n.Close()
	c, err := n.container(ctx, t)
	if err != nil || c == nil || !c.State.Running && !c.State.Restarting {
		return err
	}
	return n.cli.ContainerStop(ctx, c.ID, container.StopOptions{})
}

// removeReplicas is the first of destroying a database. Nothing is removed
// of it while a replica's copy can't be.
func (j *job) removeReplicas(ctx context.Context) error {
	removed, err := j.m.db.RemovedManagedInstances(j.db.ID)
	if err != nil {
		return err
	}
	all := j.db.Replicas()
	if j.op.Params.DeleteData {
		all = append(all, j.db.Fenced()...)
	}
	for i := range removed {
		all = append(all, &removed[i])
	}
	if j.op.Params.DeleteData {
		for _, r := range all {
			if err := j.m.answers(ctx, r.Server); err != nil && !errors.Is(err, errNodeRemoved) {
				return fmt.Errorf("nothing was destroyed: the copy on %s can't be deleted while that doesn't answer (%w). Try again once it does, or remove the node from Docktrine", r.Server, err)
			}
		}
	}
	for _, r := range all {
		if r.Role != database.RoleRemoved {
			j.logf("Removing the replica on %s", r.Server)
			if _, err := j.takeAway(ctx, r); err != nil {
				return err
			}
		} else if err := j.m.cleanInstance(ctx, j.db, r); err != nil {
			j.logf("WARNING: what is left on %s is removed once that answers: %v", r.Server, err)
		}
	}
	if !j.op.Params.DeleteData {
		return nil
	}
	if removed, err = j.m.db.RemovedManagedInstances(j.db.ID); err != nil {
		return err
	}
	if len(removed) > 0 {
		return fmt.Errorf("the primary has its data still: the copy on %s couldn't be deleted. Try again", removed[0].Server)
	}
	return nil
}

// orphanedReplicas is for a database whose primary's node was removed from
// Docktrine: its replicas have the only data left that is known.
func (j *job) orphanedReplicas(ctx context.Context) error {
	if len(j.db.Replicas()) > 0 && !j.op.Params.DeleteData {
		return fmt.Errorf("the node of its primary was removed from Docktrine, so the data on %s is the only that is left. Destroy it with its data to delete that too", j.db.Replicas()[0].Server)
	}
	return j.removeReplicas(ctx)
}

func (m *Manager) answers(ctx context.Context, server string) error {
	n, err := m.node(server)
	if err != nil {
		return err
	}
	defer n.Close()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, err = n.cli.Ping(ctx)
	return err
}

// upgradeReplicas has the replicas go first: a newer one can follow an older
// primary. If one doesn't start with it the primary keeps what it has, and
// the watch puts the replica back.
func (j *job) upgradeReplicas(ctx context.Context) error {
	defer j.m.replicas.lock(j.db.ID)()
	for _, r := range j.db.Replicas() {
		if r.State == database.ManagedReplicaLost || r.State == database.ManagedReplicaOutdated {
			continue
		}
		if err := j.m.answers(ctx, r.Server); err != nil {
			j.logf("WARNING: %s doesn't answer: its replica is upgraded once it does", r.Server)
			continue
		}
		j.logf("Upgrading the replica on %s", r.Server)
		if err := j.upgradeReplica(ctx, r); err != nil {
			return fmt.Errorf("the replica on %s: %w", r.Server, err)
		}
	}
	return nil
}

func (j *job) upgradeReplica(ctx context.Context, r *database.ManagedInstance) error {
	t, err := j.m.replicaTarget(j.db, r)
	if err != nil {
		return err
	}
	t.spec.Image = j.spec.Image
	n, err := j.m.node(r.Server)
	if err != nil {
		return err
	}
	defer n.Close()
	if err := deploy.EnsureImage(ctx, n.cli, t.spec.Image); err != nil {
		return err
	}
	_, s3, err := j.m.replicaS3(j.db)
	if err != nil {
		return err
	}
	if err := j.m.remake(ctx, n, &t, s3); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, upgradePatience)
	defer cancel()
	for {
		h, err := j.m.driver.Health(ctx, n, t.in)
		if err == nil && h.Version == j.op.Params.Upgrade.To {
			return nil
		}
		if err == nil {
			err = fmt.Errorf("%s answers instead", h.Version)
		}
		if c, cerr := n.container(ctx, t); cerr == nil && c != nil && c.RestartCount >= 3 {
			if out, lerr := n.logs(ctx, c.ID, "10"); lerr == nil {
				return errors.New("it doesn't start: " + excerpt(out))
			}
		}
		if pause(ctx) != nil {
			return fmt.Errorf("it didn't answer in time: %w", err)
		}
	}
}

// forgetOthers takes away the users of replicas that came with a copy or
// snapshot of another primary's data.
func (j *job) forgetOthers(ctx context.Context) {
	if !(j.op.Kind == database.OperationCreate && j.op.Params.Restore != nil) && j.op.Kind != database.OperationRestore && j.op.Kind != database.OperationRestoreUndo {
		return
	}
	if _, err := j.m.driver.ForgetReplicas(ctx, j.n, j.in, nil); err != nil {
		j.logf("WARNING: users of replicas from before are still in it: %v", err)
	}
}

// setRoutes has a database's names lead to where its instances are now. It
// says whether that changed anything.
func (m *Manager) setRoutes(id int64) (changed bool, err error) {
	d, err := m.db.GetManagedDatabaseByID(id)
	if err != nil || d == nil || d.Primary() == nil || d.Primary().NodePort == 0 {
		return false, err
	}
	at := func(in *database.ManagedInstance) (string, error) {
		address, why, err := m.address(in.Server)
		if err != nil || why != "" || in.NodePort == 0 {
			return "", err
		}
		return net.JoinHostPort(address, strconv.Itoa(in.NodePort)), nil
	}
	primary, err := at(d.Primary())
	if err != nil || primary == "" {
		return false, err
	}
	routes := []lb.Route{}
	for _, kind := range []string{database.EndpointPrimary, database.EndpointReplicas} {
		e, err := m.db.GetManagedEndpoint(id, kind)
		if err != nil {
			return false, err
		}
		if e == nil {
			continue
		}
		name, service := database.ManagedHostname(d.Name, kind), net.JoinHostPort(e.Address, strconv.Itoa(e.Port))
		if kind == database.EndpointPrimary {
			routes = append(routes, lb.DatabaseRoute(name, id, service, e.GatewayPort, primary))
			continue
		}
		reads := []string{}
		for _, r := range d.Replicas() {
			if !r.Reads {
				continue
			}
			address, err := at(r)
			if err != nil && !errors.Is(err, errNodeRemoved) {
				return false, err
			}
			if address != "" {
				reads = append(reads, address)
			}
		}
		routes = append(routes, lb.ReplicasRoute(name, id, service, e.GatewayPort, primary, reads))
	}
	return m.db.SetManagedRoutes(id, routes)
}

// reroute is setRoutes, and tells the load balancer.
func (m *Manager) reroute(ctx context.Context, d *database.ManagedDatabase) error {
	if m.net.Firewall == nil || m.net.LoadBalancer == nil {
		return nil
	}
	changed, err := m.setRoutes(d.ID)
	if err != nil || !changed {
		return err
	}
	// One that doesn't answer gets it once it does
	_, err = m.loadRoutes(ctx, d.Name)
	return err
}

// nameReplicas gives a database the replicas' name before there are any: it
// leads to the primary until then.
func (m *Manager) nameReplicas(ctx context.Context, id int64) error {
	d, err := m.db.GetManagedDatabaseByID(id)
	if err != nil || d == nil {
		return err
	}
	if _, err := m.db.EnsureManagedEndpoint(id, database.EndpointReplicas, m.driver.Port()); err != nil {
		return err
	}
	if err := m.reroute(ctx, d); err != nil {
		return err
	}
	if m.net.Firewall == nil {
		return nil
	}
	if _, err := m.net.Firewall.SyncServices(ctx); err != nil {
		logger.Warn("Databases: the firewall: " + err.Error())
	}
	return nil
}
