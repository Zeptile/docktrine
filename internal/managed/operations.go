package managed

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/docker/docker/api/types/container"
)

// phase is a step of an operation that can be repeated: after a restart of
// Docktrine it runs again from its start.
type phase struct {
	name string
	run  func(j *job, ctx context.Context) error
}

// job is an operation being worked on.
type job struct {
	m  *Manager
	op *database.ManagedOperation
	n  *node
	target
	// How long it may take to answer; readyTimeout when 0
	patience time.Duration
	// What the source of an import had, once it's copied
	counts []Count
}

func (j *job) logf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	logger.Info(fmt.Sprintf("Database %s, %s: %s", j.db.Name, j.op.Kind, line))
	if err := j.m.db.AppendManagedOperationLog(j.op.ID, time.Now().UTC().Format("15:04:05 ")+line); err != nil {
		logger.Error(err, "Failed to write a database operation's log")
	}
}

func phasesOf(op *database.ManagedOperation) []phase {
	start := []phase{
		{"image", (*job).image},
		{"network", (*job).network},
		{"volumes", (*job).volumes},
		{"publish", (*job).publish},
		{"container", (*job).container},
		{"ready", (*job).ready},
	}
	switch op.Kind {
	case database.OperationCreate:
		// Deletes what is in the data volume, so nothing may have run on it
		// before: only a create that hasn't got further is here
		fill := phase{"init", (*job).init}
		if op.Params.Restore != nil {
			fill = phase{"restore", (*job).restore}
		}
		return []phase{
			{"image", (*job).image},
			{"network", (*job).network},
			{"volumes", (*job).volumes},
			fill,
			{"publish", (*job).publish},
			{"container", (*job).container},
			{"ready", (*job).ready},
		}
	case database.OperationStart:
		return start
	case database.OperationRestart:
		return append([]phase{{"stop", (*job).stop}}, start...)
	case database.OperationConfigure:
		if op.Params.Restart {
			return []phase{{"try", (*job).try}, {"apply", (*job).reconfigure}, {"ready", (*job).ready}}
		}
		return []phase{{"apply", (*job).reload}}
	case database.OperationRestore:
		// Beside the primary, which has the name until the switch
		return []phase{
			{"image", (*job).image},
			{"network", (*job).network},
			{"volumes", (*job).volumes},
			{"restore", (*job).restore},
			{"snapshot", (*job).snapshotFirst},
			{"start", (*job).startBeside},
			{"users", (*job).takeUsers},
			{"switch", (*job).switchOver},
			{"publish", (*job).publish},
			{"container", (*job).container},
			{"ready", (*job).ready},
			{"refuse", (*job).open}, // The old one's port, at the gateway
			{"tidy", (*job).tidy},
		}
	case database.OperationRestoreUndo:
		return []phase{
			{"snapshot", (*job).snapshotFirst},
			{"start", (*job).startBeside},
			{"users", (*job).takeUsers},
			{"switch", (*job).switchOver},
			{"publish", (*job).publish},
			{"container", (*job).container},
			{"ready", (*job).ready},
			{"refuse", (*job).open}, // The old one's port, at the gateway
			{"tidy", (*job).tidy},
		}
	case database.OperationRestoreConfirm:
		return []phase{{"data", (*job).removeRetired}}
	case database.OperationUpgrade:
		// Nothing happens to it before the switch
		return []phase{
			{"image", (*job).upgradeImage},
			{"try", (*job).tryUpgrade},
			{"snapshot", (*job).snapshotUpgrade},
			{"replicas", (*job).upgradeReplicas},
			{"switch", (*job).switchImage},
			{"ready", (*job).ready},
			{"check", (*job).checkUpgrade},
		}
	case database.OperationStop:
		return []phase{{"stop", (*job).stop}, {"replicas", (*job).stopReplicas}}
	case database.OperationReplicaAdd, database.OperationReplicaRebuild:
		phases := []phase{
			{"image", (*job).image},
			{"network", (*job).network},
			{"volumes", (*job).volumes},
			{"copy", (*job).copyPrimary},
			{"publish", (*job).publish},
			{"container", (*job).container},
			{"ready", (*job).ready},
			{"follow", (*job).follow},
		}
		if op.Kind == database.OperationReplicaRebuild {
			phases = append([]phase{{"stop", (*job).stopReplica}}, phases...)
		}
		return phases
	case database.OperationReplicaRemove:
		return []phase{{"remove", (*job).removeReplica}}
	case database.OperationPromote:
		return []phase{
			{"prepare", (*job).preparePromotion},
			{"fence", (*job).fencePrimary},
			{"compare", (*job).compareEnds},
			{"promote", (*job).promote},
			{"switch", (*job).switchPromoted},
			{"rejoin", (*job).rejoin},
		}
	case database.OperationDestroy:
		phases := []phase{{"replicas", (*job).removeReplicas}, {"stop", (*job).stop}, {"container", (*job).removeContainer}, {"network", (*job).removeNetwork}}
		if op.Params.DeleteData {
			phases = append(phases, phase{"data", (*job).removeData})
		}
		return phases
	case database.OperationLink:
		// Its container is made again if it isn't published yet
		return append(start, phase{"access", (*job).link}, phase{"open", (*job).open})
	case database.OperationImport:
		return []phase{{"look", (*job).lookAgain}, {"copy", (*job).copySource}, {"compare", (*job).compareCopy}}
	case database.OperationUnlink:
		return []phase{{"open", (*job).open}, {"access", (*job).unlink}}
	case database.OperationRotate:
		return []phase{{"password", (*job).newPassword}, {"deploy", (*job).deployConsumer}, {"retire", (*job).retirePassword}}
	}
	return nil
}

// Phases are the names of an operation's phases, in order.
func Phases(op *database.ManagedOperation) []string {
	names := []string{}
	for _, p := range phasesOf(op) {
		names = append(names, p.name)
	}
	return names
}

// run works on an operation until it's finished, or leaves it for later
// when a failed create can't clean up yet.
func (m *Manager) run(op *database.ManagedOperation) {
	if err := m.work(op); err != nil {
		// Its row stays unfinished, and Run takes it up again
		logger.Error(err, fmt.Sprintf("Operation %d on a database isn't finished", op.ID))
	}
}

func (m *Manager) work(op *database.ManagedOperation) error {
	d, err := m.db.GetManagedDatabaseByID(op.DatabaseID)
	if err != nil {
		return err
	}
	if d == nil {
		return nil
	}
	j := &job{m: m, op: op, target: targetOf(d, d.Primary())}
	if op.Status == database.OperationUndoing {
		return j.undo()
	}
	timeout := operationTimeout
	if op.Params.Restore != nil || op.Kind == database.OperationRestoreUndo || op.Kind == database.OperationImport || op.Kind == database.OperationUpgrade || copies(op.Kind) {
		timeout = restoreTimeout
	}
	if op.Params.Instance != 0 {
		inst := d.Instance(op.Params.Instance)
		if inst == nil {
			// Killed between the last thing it did and saying so
			return m.db.FinishManagedOperation(op, database.OperationSucceeded, "", op.Params.Before)
		}
		j.target = targetOf(d, inst)
		if inst.Role == database.RoleReplica {
			if j.target, err = m.replicaTarget(d, inst); err != nil {
				return err
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if op.Kind == database.OperationConfigure {
		j.use(op.Params.Config)
	}
	if op.Kind == database.OperationUpgrade {
		j.spec.Image, j.patience = op.Params.Upgrade.Image, upgradePatience
	}
	err = j.phases(ctx)
	if errors.Is(err, errKilled) {
		return err
	}
	return j.finish(err)
}

func (j *job) phases(ctx context.Context) error {
	if j.op.Params.Before == database.ManagedFailed {
		// Nothing is left of it but its row
		return nil
	}
	if j.op.Kind == database.OperationReplicaRemove {
		// Its node may never answer again
		return j.runPhases(ctx, phasesOf(j.op))
	}
	n, err := j.m.node(j.inst.Server)
	if errors.Is(err, errNodeRemoved) && j.op.Kind == database.OperationDestroy {
		if err := j.orphanedReplicas(ctx); err != nil {
			return err
		}
		j.logf("Its node %s was removed from Docktrine: whatever is left of it there stays", j.inst.Server)
		return nil
	}
	if err != nil {
		return err
	}
	defer n.Close()
	j.n = n
	if err := j.reach(ctx); err != nil {
		return fmt.Errorf("can't reach %s: %w", j.inst.Server, err)
	}
	if err := n.removeHelpers(ctx, j.db.Stanza); err != nil {
		return err
	}
	phases := phasesOf(j.op)
	from := 0
	for i, p := range phases {
		if p.name == j.op.Phase {
			from = i
			j.logf("Docktrine was restarted: going on from %q", p.name)
		}
	}
	if from > 0 {
		// The phases skipped would have said where it's published
		if err := j.findPublished(ctx); err != nil {
			return err
		}
	}
	if err := j.runPhases(ctx, phases[from:]); err != nil {
		return err
	}
	j.forgetOthers(ctx)
	return nil
}

func (j *job) runPhases(ctx context.Context, phases []phase) error {
	for _, p := range phases {
		if err := j.m.db.SetManagedOperationPhase(j.op.ID, p.name); err != nil {
			return err
		}
		j.op.Phase = p.name
		if j.m.before != nil {
			if err := j.m.before(j.op, p.name); err != nil {
				return err
			}
		}
		if err := p.run(j, ctx); err != nil {
			return err
		}
	}
	return nil
}

// reach checks that the node answers. Going on after a restart it gets some
// time: the WireGuard network that leads to it may still be coming up.
func (j *job) reach(ctx context.Context) error {
	deadline := time.Now()
	if j.op.Phase != "" {
		deadline = deadline.Add(reachTimeout)
	}
	for {
		attempt, cancel := context.WithTimeout(ctx, 20*time.Second)
		_, err := j.n.cli.Ping(attempt)
		cancel()
		if err == nil || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(3 * time.Second):
		}
	}
}

// finish records what came of the phases. A failed create is undone; after
// anything else that failed, the state is what's found on the node.
func (j *job) finish(failed error) error {
	db := j.m.db
	// Its replicas follow it wherever it went
	defer j.m.lookAtReplicas()
	if failed == nil {
		switch j.op.Kind {
		case database.OperationReplicaAdd, database.OperationReplicaRebuild:
			j.logf("Ready: it follows the primary")
			return db.FinishManagedOperation(j.op, database.OperationSucceeded, "", database.ManagedRunning)
		case database.OperationPromote:
			j.logf("Ready: %s is the primary", j.inst.Server)
			if err := db.FinishManagedOperation(j.op, database.OperationSucceeded, j.op.Message, database.ManagedRunning); err != nil {
				return err
			}
			// Takes the first snapshot of how it goes on
			j.m.lookSoon(j.db.ID)
			return nil
		case database.OperationReplicaRemove:
			return db.FinishManagedOperation(j.op, database.OperationSucceeded, j.op.Message, j.op.Params.Before)
		case database.OperationCreate, database.OperationStart, database.OperationRestart:
			j.logf("Ready")
			return db.FinishManagedOperation(j.op, database.OperationSucceeded, j.op.Message, database.ManagedRunning)
		case database.OperationStop:
			return db.FinishManagedOperation(j.op, database.OperationSucceeded, "", database.ManagedStopped)
		case database.OperationRestore, database.OperationRestoreUndo:
			j.logf("Ready")
			if err := db.FinishManagedOperation(j.op, database.OperationSucceeded, "", database.ManagedRunning); err != nil {
				return err
			}
			// Takes the first snapshot of how it goes on
			j.m.lookSoon(j.db.ID)
			return nil
		case database.OperationRestoreConfirm:
			return db.FinishManagedOperation(j.op, database.OperationSucceeded, "", j.op.Params.Before)
		case database.OperationLink, database.OperationUnlink, database.OperationRotate, database.OperationConfigure, database.OperationImport, database.OperationUpgrade:
			return db.FinishManagedOperation(j.op, database.OperationSucceeded, "", database.ManagedRunning)
		}
		if j.op.Params.DeleteData {
			logger.Info(fmt.Sprintf("Database %s: destroyed with its data", j.db.Name))
			if err := db.DeleteManagedDatabase(j.db.ID); err != nil {
				return err
			}
			// Its name, and the way to it
			j.m.closed()
			return nil
		}
		j.logf("Destroyed. Its data is kept in the volume %s on %s", j.in.Data, j.inst.Server)
		return db.FinishManagedOperation(j.op, database.OperationSucceeded, "", database.ManagedDestroyed)
	}

	j.logf("Failed: %v", failed)
	if j.op.Kind == database.OperationRestoreConfirm {
		return db.FinishManagedOperation(j.op, database.OperationFailed, failed.Error(), j.op.Params.Before)
	}
	if j.op.Kind == database.OperationUpgrade && !upgradeBegan(j.op.Phase) {
		return db.FinishManagedOperation(j.op, database.OperationFailed, failed.Error()+". Nothing was changed in "+j.db.Name, j.found())
	}
	if copies(j.op.Kind) || j.op.Kind == database.OperationReplicaRemove {
		return j.failReplica(failed)
	}
	if j.op.Kind == database.OperationPromote {
		j.op.Message = failed.Error()
		if err := db.UndoManagedOperation(j.op.ID, j.op.Message); err != nil {
			return err
		}
		j.op.Status = database.OperationUndoing
		return j.undoPromotion()
	}
	switched, err := j.switched()
	if err != nil {
		return err
	}
	if j.op.Kind == database.OperationCreate || j.op.Kind == database.OperationUpgrade || j.op.Kind == database.OperationConfigure && j.op.Phase != "" && j.op.Phase != "try" ||
		(j.op.Kind == database.OperationRestore || j.op.Kind == database.OperationRestoreUndo) && !switched ||
		j.op.Kind == database.OperationImport && importing(j.op.Phase) {
		j.op.Message = failed.Error()
		if err := db.UndoManagedOperation(j.op.ID, j.op.Message); err != nil {
			return err
		}
		j.op.Status = database.OperationUndoing
		return j.undo()
	}
	if j.op.Kind == database.OperationLink {
		if err := j.failLink(); err != nil {
			return err
		}
	}
	return db.FinishManagedOperation(j.op, database.OperationFailed, failed.Error(), j.found())
}

// undo removes everything a failed create made. The volumes are its own
// (they carry its ID) and nobody was told that the database is ready, so
// there is no data to lose.
func (j *job) undo() error {
	switch j.op.Kind {
	case database.OperationReplicaAdd:
		return j.undoReplica()
	case database.OperationPromote:
		return j.undoPromotion()
	case database.OperationConfigure:
		return j.undoInPlace("the old settings", "are back", configurePatience, j.putBack)
	case database.OperationUpgrade:
		// With as long as after a crash: it may not have been stopped cleanly
		return j.undoInPlace("PostgreSQL "+j.op.Params.Upgrade.From, "is back", readyTimeout, j.oldImage)
	case database.OperationImport:
		return j.undoImport()
	}
	if j.op.Params.Instance != 0 {
		return j.undoSwitch()
	}
	err := j.clean()
	if errors.Is(err, errNodeRemoved) {
		j.logf("Its node %s was removed from Docktrine: whatever is left of it there stays", j.inst.Server)
		err = nil
	}
	if err != nil {
		return fmt.Errorf("cleaning up after creating database %s failed: %w", j.db.Name, err)
	}
	if err := j.m.db.DropManagedEndpoints(j.db.ID); err != nil {
		return err
	}
	j.m.closed()
	j.logf("Removed what was made of it")
	return j.m.db.FinishManagedOperation(j.op, database.OperationFailed, j.op.Message, database.ManagedFailed)
}

func (j *job) clean() error {
	ctx, cancel := context.WithTimeout(context.Background(), undoTimeout)
	defer cancel()
	n, err := j.m.node(j.inst.Server)
	if err != nil {
		return err
	}
	defer n.Close()
	if err := n.removeHelpers(ctx, j.db.Stanza); err != nil {
		return err
	}
	// One with this name that isn't ours is why it failed, perhaps
	if err := n.removeContainer(ctx, j.target); err != nil && !errors.Is(err, errNotOurs) {
		return err
	}
	if err := n.removeNetwork(ctx, j.target); err != nil {
		return err
	}
	return n.removeData(ctx, j.target)
}

// found is the database's state by what is on its node.
func (j *job) found() string {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	n, err := j.m.node(j.inst.Server)
	if err != nil {
		return j.op.Params.Before
	}
	defer n.Close()
	c, err := n.container(ctx, j.target)
	switch {
	case err != nil:
		return j.op.Params.Before
	case c == nil:
		return database.ManagedDestroyed
	case c.State.Running || c.State.Restarting:
		return database.ManagedRunning
	}
	return database.ManagedStopped
}

func (j *job) image(ctx context.Context) error {
	// With a container there is the image too, and starting it must work
	// without the registry
	if c, err := j.n.container(ctx, j.target); err != nil || c != nil {
		return err
	}
	j.logf("Getting %s", j.db.Image)
	if err := deploy.EnsureHelperImage(ctx, j.n.cli); err != nil {
		return err
	}
	return deploy.EnsureImage(ctx, j.n.cli, j.db.Image)
}

func (j *job) network(ctx context.Context) error {
	bridge, err := j.n.ensureNetwork(ctx, j.target)
	if err != nil {
		return err
	}
	return j.m.db.SetManagedInstanceBridge(j.inst.ID, bridge)
}

// volumes makes the volumes and writes the config. The data's is only made
// by a create: an empty one in its place later would look like lost data.
func (j *job) volumes(ctx context.Context) error {
	if j.op.Kind == database.OperationCreate || j.op.Kind == database.OperationRestore || copies(j.op.Kind) {
		if err := j.n.ensureVolume(ctx, j.target, j.in.Data); err != nil {
			return err
		}
	} else if there, err := j.n.volume(ctx, j.target, j.in.Data); err != nil {
		return err
	} else if !there {
		return fmt.Errorf("its data is gone: there is no volume %s on %s", j.in.Data, j.inst.Server)
	}
	if c, err := j.n.container(ctx, j.target); err != nil || c != nil {
		return err
	}
	for _, name := range []string{j.in.Config, j.in.Runtime} {
		if err := j.n.ensureVolume(ctx, j.target, name); err != nil {
			return err
		}
	}
	if err := j.n.ensureTools(ctx); err != nil {
		return err
	}
	if err := j.n.WriteFiles(ctx, j.in.Config, j.m.driver.Files(j.spec, j.in)); err != nil {
		return fmt.Errorf("writing its config: %w", err)
	}
	if err := j.m.driver.Prepare(ctx, j.n, j.spec, j.in); err != nil {
		return fmt.Errorf("preparing its volumes: %w", err)
	}
	return nil
}

func (j *job) init(ctx context.Context) error {
	// A container means that a later phase began, so there may be data
	if c, err := j.n.container(ctx, j.target); err != nil {
		return err
	} else if c != nil {
		return errors.New("there is a container on its data already")
	}
	j.logf("Making an empty cluster")
	if err := j.m.driver.Init(ctx, j.n, j.spec, j.in); err != nil {
		return fmt.Errorf("making an empty cluster: %w", err)
	}
	return nil
}

func (j *job) container(ctx context.Context) error {
	c, err := j.n.container(ctx, j.target)
	if err != nil || c != nil && j.isPublished(c) {
		return err
	}
	if c != nil {
		// Docker can't change where a container is published. Its data is
		// in the volumes
		j.logf("Making its container again, to change where it's published: it's away for a few seconds")
		if err := j.stop(ctx); err != nil {
			return err
		}
		if err := j.n.removeContainer(ctx, j.target); err != nil {
			return err
		}
	}
	if err := j.n.createContainer(ctx, j.target, j.m.driver.Container(j.spec, j.in)); err != nil {
		return fmt.Errorf("creating its container: %w", err)
	}
	return nil
}

// ready starts the container and waits until the engine answers.
func (j *job) ready(ctx context.Context) error {
	running := false // linking an app to a database that runs
	if c, err := j.n.cli.ContainerInspect(ctx, j.in.Container); err == nil && c.State != nil {
		running = c.State.Running
	}
	err := j.n.cli.ContainerStart(ctx, j.in.Container, container.StartOptions{})
	for tries := 0; err != nil && portTaken(err) && len(j.published) > 0 && tries < 10; tries++ {
		if err := j.nextPort(ctx); err != nil {
			return err
		}
		err = j.n.cli.ContainerStart(ctx, j.in.Container, container.StartOptions{})
	}
	if err != nil {
		return fmt.Errorf("starting its container: %w", err)
	}
	if !running {
		j.logf("Started %s, waiting for it to answer", j.in.Container)
	}
	patience := j.patience
	if patience == 0 {
		patience = readyTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	var last error
	for {
		c, err := j.n.container(ctx, j.target)
		if err != nil && ctx.Err() == nil {
			return err
		}
		if err == nil && c == nil {
			return errors.New("its container was removed while it started")
		}
		// Restarted by Docker again and again, or stopped by someone
		if err == nil && (c.RestartCount >= 3 || !c.State.Running && !c.State.Restarting) {
			return j.crashed(c)
		}
		if err == nil && c.State.Running {
			if _, last = j.m.driver.Health(ctx, j.n, j.in); last == nil {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			// Left as it is: stopping it would cut a recovery short, that
			// the next start does all over
			return fmt.Errorf("it didn't answer in time: %v", last)
		case <-time.After(time.Second):
		}
	}
}

// crashed stops a container that keeps crashing, and says why it does.
func (j *job) crashed(c *container.InspectResponse) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	why := "it stopped right after it started"
	if c.State.OOMKilled {
		why += ", for lack of memory"
	}
	if out, err := j.n.logs(ctx, c.ID, "10"); err == nil && excerpt(out) != "" {
		why += ": " + excerpt(out)
	}
	if err := j.n.cli.ContainerStop(ctx, c.ID, container.StopOptions{}); err != nil {
		why += fmt.Sprintf(" (and stopping it failed: %v)", err)
	}
	return errors.New(why)
}

func (j *job) stop(ctx context.Context) error {
	// A snapshot has its volumes, and can't go on without it
	j.m.cancelSnapshot(j.db.ID, "", errCancelled)
	defer j.m.snaps.lockSetup(j.db.ID)()
	if err := j.n.removeSnapshotHelpers(ctx, j.db.Stanza); err != nil {
		return err
	}
	c, err := j.n.container(ctx, j.target)
	if err != nil {
		return err
	}
	if c == nil {
		if j.op.Kind != database.OperationStop {
			return nil
		}
		return errors.New("its container is gone: start it to make it again")
	}
	if !c.State.Running && !c.State.Restarting {
		return nil
	}
	j.logf("Stopping %s", j.in.Container)
	// With the image's signal, a fast shutdown, and the container's own
	// timeout
	if err := j.n.cli.ContainerStop(ctx, c.ID, container.StopOptions{}); err != nil {
		return fmt.Errorf("stopping its container: %w", err)
	}
	if c, err := j.n.container(ctx, j.target); err == nil && c != nil && c.State.ExitCode == 137 {
		j.logf("It didn't stop in time and was killed: it recovers from its log at the next start")
	}
	return nil
}

func (j *job) removeContainer(ctx context.Context) error {
	for i := range j.db.Instances {
		if j.db.Instances[i].Server != j.inst.Server {
			continue // A replica's, which removeReplicas took care of
		}
		if err := j.n.removeContainer(ctx, targetOf(j.db, &j.db.Instances[i])); err != nil {
			return err
		}
	}
	return nil
}

func (j *job) removeNetwork(ctx context.Context) error {
	return j.n.removeNetwork(ctx, j.target)
}

func (j *job) removeData(ctx context.Context) error {
	j.logf("Deleting its data")
	for i := range j.db.Instances {
		if j.db.Instances[i].Server != j.inst.Server {
			continue // A replica's, which removeReplicas took care of
		}
		if err := j.n.removeVolumes(ctx, targetOf(j.db, &j.db.Instances[i])); err != nil {
			return err
		}
	}
	return j.n.removeData(ctx, j.target)
}
