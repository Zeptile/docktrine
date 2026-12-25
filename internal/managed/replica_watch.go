package managed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/go-connections/nat"
)

// The watch looks after every replica: is it there with the database's
// config, how far is it behind, does the replicas' name lead to it, and how
// much does the primary keep for it. It opens and resolves the alerts about
// that.

const (
	replicasEvery   = 30 * time.Second
	replicasTimeout = 5 * time.Minute

	// Reads go to a replica that is less than this behind, and back to one
	// that is less than half of it
	readsWithin = time.Minute
	// It has this long to connect again before anyone is told
	awayFor = 3 * time.Minute
	// One that doesn't get on for this long, and misses what the primary no
	// longer has, never will
	stuckFor = 10 * time.Minute
	// How far back it's known where the primary's log ended
	samplesFor = time.Hour

	// What the primary keeps at least, whatever its disk, and what isn't
	// worth cutting a replica off for
	keepLeast  = 1 << 30
	keepLittle = 64 << 20
)

// replicaWatch is what the watch remembers.
type replicaWatch struct {
	mu    sync.Mutex
	locks map[int64]*sync.Mutex
	// By the database's and the replica's ID
	ends     map[int64][]logEnd
	advanced map[int64]advance
	// Look now
	soon    chan struct{}
	started time.Time
}

// logEnd is where a primary's log ended at a time.
type logEnd struct {
	at  time.Time
	end int64
}

// advance is when a replica last got on, and up to where.
type advance struct {
	at time.Time
	to int64
}

func newReplicaWatch() *replicaWatch {
	return &replicaWatch{locks: map[int64]*sync.Mutex{}, ends: map[int64][]logEnd{}, advanced: map[int64]advance{},
		soon: make(chan struct{}, 1), started: time.Now()}
}

// lock is held by whoever changes a database's replicas.
func (w *replicaWatch) lock(id int64) (unlock func()) {
	w.mu.Lock()
	if w.locks[id] == nil {
		w.locks[id] = &sync.Mutex{}
	}
	l := w.locks[id]
	w.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// ended remembers where a primary's log ends now.
func (w *replicaWatch) ended(id, end int64, now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	list := append(w.ends[id], logEnd{now, end})
	for now.Sub(list[0].at) > samplesFor {
		list = list[1:]
	}
	w.ends[id] = list
}

// forget is for another primary, whose log ends elsewhere.
func (w *replicaWatch) forget(id int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.ends, id)
}

// missingSince is when the primary first had what a replica that is at to
// doesn't, as far as that is remembered.
func (w *replicaWatch) missingSince(id, to int64) (time.Time, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, e := range w.ends[id] {
		if e.end > to {
			return e.at, true
		}
	}
	return time.Time{}, false
}

// stillAt is for how long a replica has been where it is.
func (w *replicaWatch) stillAt(id, to int64, now time.Time) time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	if last, ok := w.advanced[id]; !ok || last.to != to {
		w.advanced[id] = advance{now, to}
	}
	return now.Sub(w.advanced[id].at)
}

func (m *Manager) lookAtReplicas() {
	select {
	case m.replicas.soon <- struct{}{}:
	default: // It's about to
	}
}

func (m *Manager) runReplicas(ctx context.Context) {
	t := time.NewTicker(replicasEvery)
	defer t.Stop()
	for {
		if err := m.WatchReplicas(ctx, time.Now()); err != nil {
			logger.Error(err, "Looking after the databases' replicas")
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-m.replicas.soon:
		}
	}
}

// WatchReplicas is one look at every database that has replicas.
func (m *Manager) WatchReplicas(ctx context.Context, now time.Time) error {
	all, err := m.db.ListManagedDatabases()
	if err != nil {
		return err
	}
	errs := make([]error, len(all))
	var wg sync.WaitGroup
	for i := range all {
		wg.Go(func() {
			if err := m.watchReplicas(ctx, all[i].ID, now); err != nil {
				errs[i] = fmt.Errorf("%s: %w", all[i].Name, err)
			}
		})
	}
	wg.Wait()
	// As they are now
	if all, err = m.db.ListManagedDatabases(); err != nil {
		return errors.Join(append(errs, err)...)
	}
	return errors.Join(append(errs, m.replicaAlerts(all, now))...)
}

// changing says whether an operation has its hands on the replicas, or on
// the primary they follow.
func changing(op *database.ManagedOperation) bool {
	switch op.Kind {
	case database.OperationImport, database.OperationReplicaAdd, database.OperationReplicaRebuild, database.OperationReplicaRemove:
		// Those are about another one, or have the lock
		return false
	case database.OperationRestore:
		return !besideStill(op.Phase)
	case database.OperationUpgrade:
		return upgradeBegan(op.Phase) || op.Phase == "replicas"
	}
	return true
}

func (m *Manager) watchReplicas(ctx context.Context, id int64, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, replicasTimeout)
	defer cancel()
	defer m.replicas.lock(id)()
	d, err := m.db.GetManagedDatabaseByID(id)
	if err != nil || d == nil {
		return err
	}
	removed, err := m.db.RemovedManagedInstances(id)
	if err != nil {
		return err
	}
	replicas := d.Replicas()
	if len(replicas) == 0 && len(removed) == 0 && !supervised(d) {
		return nil
	}
	busy := false
	if ops, err := m.db.ListManagedOperations(id, 1); err != nil {
		return err
	} else if len(ops) > 0 && ops[0].FinishedAt == nil {
		if changing(&ops[0]) {
			return nil
		}
		busy = true
	}
	for i := range removed {
		if err := m.cleanInstance(ctx, d, &removed[i]); err == nil {
			logger.Info(fmt.Sprintf("Database %s: removed what was left of a replica on %s", d.Name, removed[i].Server))
		}
	}
	switch d.State {
	case database.ManagedStopped:
		for _, r := range replicas {
			s := r.ReplicaStatus
			s.Reads = false
			if err := m.stopOne(ctx, targetOf(d, r)); err != nil {
				s.State, s.Message = database.ManagedReplicaUnreachable, err.Error()
			} else if s.State != database.ManagedReplicaLost && s.State != database.ManagedReplicaOutdated {
				s.State, s.Message = database.ManagedReplicaStopped, ""
			}
			if err := m.db.SetReplicaStatus(r.ID, s); err != nil {
				return err
			}
		}
		return m.reroute(ctx, d)
	case database.ManagedRunning:
	default:
		return nil
	}

	m.supervise(ctx, d)
	s3, s3Sum, s3Err := m.replicaS3(d)
	f := m.askPrimary(ctx, d, now)
	looks := make([]look, len(replicas))
	var wg sync.WaitGroup
	for i, r := range replicas {
		if r.State != database.ManagedReplicaCopying && r.State != database.ManagedReplicaOutdated {
			wg.Go(func() { looks[i] = m.lookAt(ctx, d, r, s3, s3Sum, s3Err != nil) })
		}
	}
	wg.Wait()
	for i, r := range replicas {
		if r.State == database.ManagedReplicaCopying {
			continue
		}
		if r.State == database.ManagedReplicaOutdated {
			if !busy {
				// One at a time
				if _, _, err := m.RebuildReplica(d, r.Number, "docktrine"); err == nil {
					busy = true
				} else if !errors.Is(err, database.ErrDatabaseBusy) && !errors.Is(err, database.ErrDatabaseState) {
					return err
				}
			}
			continue
		}
		s := m.judgeReplica(ctx, d, r, f, looks[i], s3 != nil, now)
		if s.State != r.State {
			logger.Info(strings.TrimSuffix(fmt.Sprintf("Database %s: its replica on %s is %s: %s", d.Name, r.Server, s.State, s.Message), ": "))
		}
		if err := m.db.SetReplicaStatus(r.ID, s); err != nil {
			return err
		}
		r.ReplicaStatus = s
	}
	if err := m.reroute(ctx, d); err != nil {
		return err
	}
	if f == nil {
		return nil
	}
	// As the operations left them by now
	if d, err = m.db.GetManagedDatabaseByID(id); err != nil || d == nil {
		return err
	}
	return m.keepUp(ctx, d, f)
}

// askPrimary returns nil if it doesn't answer.
func (m *Manager) askPrimary(ctx context.Context, d *database.ManagedDatabase, now time.Time) (f *Following) {
	err := m.onPrimary(d, func(n *node, p target) (err error) {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		f, err = m.driver.Following(ctx, n, p.spec, p.in)
		return err
	})
	if err != nil {
		return nil // Its node's own alert, or its app, says so
	}
	m.replicas.ended(d.ID, f.End, now)
	return f
}

// keepUp has the primary let in only the replicas there are, and keep no
// more of its log than there is room for.
func (m *Manager) keepUp(ctx context.Context, d *database.ManagedDatabase, f *Following) error {
	keep := kept(d)
	extra := false
	for _, number := range f.Allowed {
		found := false
		for _, k := range keep {
			found = found || k == number
		}
		extra = extra || !found
	}
	limit := m.keepFor(f)
	other := limit < f.Limit-f.Limit/5 || limit > f.Limit+f.Limit/2
	if !extra && !other {
		return nil
	}
	return m.onPrimary(d, func(n *node, p target) error {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		if extra {
			if _, err := m.driver.ForgetReplicas(ctx, n, p.in, keep); err != nil {
				return err
			}
		}
		if other {
			return m.driver.KeepLog(ctx, n, p.spec, p.in, limit)
		}
		return nil
	})
}

// keepFor is how much of its log a primary keeps for each replica that is
// away: a tenth of its disk, or half of what is free beyond the reserve if
// that is less. What it keeps already counts as free, or the limit would go
// down with it.
func (m *Manager) keepFor(f *Following) int64 {
	var held int64
	for _, r := range f.Replicas {
		held = max(held, r.Held)
	}
	limit := min(f.Disk.Total/10, (f.Disk.Free+held-m.reserve(f.Disk.Total))/2)
	if m.keepMost > 0 {
		limit = min(limit, m.keepMost)
	}
	return max(limit>>28<<28, keepLeast)
}

// look is how a replica was found on its node.
type look struct {
	// Its node, or Docker on it, doesn't answer
	away error
	// It isn't as it should be, and why
	problem string
	// It runs. to is nil while it doesn't answer
	running bool
	to      *Replayed
}

// lookAt makes sure that a replica runs with the database's config, and asks
// it how far it is.
func (m *Manager) lookAt(ctx context.Context, d *database.ManagedDatabase, r *database.ManagedInstance, s3 *S3, s3Sum string, noS3 bool) (l look) {
	n, err := m.node(r.Server)
	if err != nil {
		return look{away: err}
	}
	defer n.Close()
	ping, cancel := context.WithTimeout(ctx, 20*time.Second)
	_, err = n.cli.Ping(ping)
	cancel()
	if err != nil {
		return look{away: err}
	}
	if r.State == database.ManagedReplicaLost {
		// It would only try to connect, for ever
		if err := m.stopOne(ctx, targetOf(d, r)); err != nil {
			return look{away: err}
		}
		return look{}
	}
	t, err := m.replicaTarget(d, r)
	if err != nil {
		return look{problem: err.Error()}
	}
	if err := m.publishedReplica(&t); err != nil {
		return look{problem: err.Error()}
	}
	c, err := n.container(ctx, t)
	if err != nil {
		return look{problem: err.Error()}
	}
	have := parseApplied(r.Applied)
	if noS3 {
		s3Sum = have.s3
	}
	want := m.wants(t, s3Sum)
	if want.s3 != have.s3 {
		if err := n.giveS3(ctx, m.driver, t, s3); err != nil {
			l.problem = err.Error()
			want.s3 = have.s3 // Tried again
		}
	}
	switch {
	case c == nil || want.container != have.container:
		if c != nil {
			logger.Info(fmt.Sprintf("Database %s: making its replica on %s again, with the database's config", d.Name, r.Server))
		}
		if err := m.remake(ctx, n, &t, want.s3); err != nil {
			return look{problem: err.Error()}
		}
	case want.files != have.files:
		held, err := m.writeReplica(ctx, n, t)
		if err != nil {
			return look{problem: err.Error()}
		}
		if held {
			want.files += heldBack
		}
		if c.State.Running {
			if err := m.driver.Reload(ctx, n, t.in, nil); err != nil {
				return look{problem: err.Error()}
			}
		}
		fallthrough
	case want != have:
		if err := m.db.SetManagedApplied(r.ID, want.String()); err != nil {
			return look{problem: err.Error()}
		}
	}
	if c, err = n.container(ctx, t); err != nil || c == nil {
		return look{problem: "its container is gone"}
	}
	if !c.State.Running && !c.State.Restarting {
		if err := n.cli.ContainerStart(ctx, c.ID, container.StartOptions{}); err != nil {
			return look{problem: "it doesn't start: " + err.Error()}
		}
	}
	if c.State.Restarting || c.RestartCount >= 3 && time.Since(startedAt(c)) < time.Minute {
		out, _ := n.logs(ctx, c.ID, "10")
		// Its primary may have had more of something since
		if _, err := m.writeReplica(ctx, n, t); err != nil {
			logger.Warn(fmt.Sprintf("Database %s: its replica on %s: %v", d.Name, r.Server, err))
		}
		return look{problem: "it keeps crashing: " + excerpt(out)}
	}
	l.running = true
	ask, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if l.to, err = m.driver.Replayed(ask, n, t.in); err != nil {
		return l // It may have just started
	}
	if l.to.Restart {
		logger.Info(fmt.Sprintf("Database %s: restarting its replica on %s, for settings that need it", d.Name, r.Server))
		if _, err := m.writeReplica(ctx, n, t); err != nil {
			l.problem = err.Error()
			return l
		}
		if err := n.cli.ContainerRestart(ctx, c.ID, container.StopOptions{}); err != nil {
			l.problem = err.Error()
		}
	}
	return l
}

func startedAt(c *container.InspectResponse) time.Time {
	at, _ := time.Parse(time.RFC3339Nano, c.State.StartedAt)
	return at
}

// publishedReplica says where a replica is published on its node.
func (m *Manager) publishedReplica(t *target) error {
	address, why, err := m.address(t.inst.Server)
	if err != nil {
		return err
	}
	if why != "" {
		return errors.New(why)
	}
	if t.inst.NodePort == 0 {
		return errors.New("it has no port on its node")
	}
	t.published = m.portAt(address, t.inst.NodePort)
	return nil
}

func (m *Manager) portAt(address string, port int) nat.PortMap {
	return nat.PortMap{nat.Port(fmt.Sprintf("%d/tcp", m.driver.Port())): {{HostIP: address, HostPort: fmt.Sprint(port)}}}
}

// remake makes a replica's container again, on its data, and starts it.
func (m *Manager) remake(ctx context.Context, n *node, t *target, s3Sum string) error {
	if there, err := n.volume(ctx, *t, t.in.Data); err != nil {
		return err
	} else if !there {
		return fmt.Errorf("its data is gone: there is no volume %s on %s", t.in.Data, t.inst.Server)
	}
	if err := m.publishedReplica(t); err != nil {
		return err
	}
	bridge, err := n.ensureNetwork(ctx, *t)
	if err != nil {
		return err
	}
	if bridge != t.inst.Bridge {
		if err := m.db.SetManagedInstanceBridge(t.inst.ID, bridge); err != nil {
			return err
		}
		if m.net.Firewall != nil {
			if _, err := m.net.Firewall.SyncServices(ctx); err != nil {
				logger.Warn("Databases: the firewall: " + err.Error())
			}
		}
	}
	if err := n.stopAndRemove(ctx, *t); err != nil {
		return err
	}
	held, err := m.writeReplica(ctx, n, *t)
	if err != nil {
		return err
	}
	if err := n.createContainer(ctx, *t, m.driver.Container(t.spec, t.in)); err != nil {
		return fmt.Errorf("creating its container: %w", err)
	}
	if err := n.cli.ContainerStart(ctx, t.in.Container, container.StartOptions{}); err != nil {
		return fmt.Errorf("starting its container: %w", err)
	}
	has := m.wants(*t, s3Sum)
	if held {
		has.files += heldBack
	}
	return m.db.SetManagedApplied(t.inst.ID, has.String())
}

// applied are sums of what a replica runs with, by what it takes to change
// it.
type applied struct{ container, files, s3 string }

// heldBack marks files that aren't as they should be yet, so that they're
// written again at the next look.
const heldBack = "+"

func (a applied) String() string { return a.container + " " + a.files + " " + a.s3 }

func parseApplied(s string) (a applied) {
	parts := strings.Split(s, " ")
	if len(parts) == 3 {
		a.container, a.files, a.s3 = parts[0], parts[1], parts[2]
	}
	return a
}

func sum(v ...any) string {
	h := sha256.Sum256(fmt.Appendf(nil, "%#v", v))
	return hex.EncodeToString(h[:8])
}

func (m *Manager) wants(t target, s3Sum string) applied {
	// Only its data says that
	t.in.Least = nil
	return applied{sum(m.driver.Container(t.spec, t.in), t.spec.MemoryMB, t.spec.CPUs, fmt.Sprint(t.published)), sum(m.driver.Files(t.spec, t.in)), s3Sum}
}

// judgeReplica says how a replica is, from what the primary and it say. It
// also has the primary let go of a log that there is no more room for.
func (m *Manager) judgeReplica(ctx context.Context, d *database.ManagedDatabase, r *database.ManagedInstance, f *Following, l look, s3 bool, now time.Time) database.ReplicaStatus {
	s := r.ReplicaStatus
	s.Message = l.problem
	if s.State == database.ManagedReplicaLost {
		s.Message, s.Reads, s.HeldBytes = r.Message, false, 0
		return s
	}
	var follower *Follower
	if f != nil {
		if follower = f.replica(r.Number); follower == nil {
			follower = &Follower{Number: r.Number, Lost: true}
		}
		s.HeldBytes, s.HeldLimit = follower.Held, f.Limit
	}
	streaming := follower != nil && follower.Streaming
	switch {
	case streaming:
		s.State = database.ManagedReplicaStreaming
	case l.away != nil:
		s.State, s.Message = database.ManagedReplicaUnreachable, l.away.Error()
	case !l.running:
		s.State = database.ManagedReplicaStopped
	case f == nil:
		s.State = database.ManagedReplicaNoPrimary
	default:
		s.State = database.ManagedReplicaCatchingUp
	}
	if f == nil {
		return s // Its lag stays, and so do its reads: they're all there is
	}

	if gone, why := m.outOfReach(r, f, follower, l, now); gone {
		if !s3 || why == errStuck {
			more := "there are no snapshots in S3 to get it from"
			if s3 {
				more = "S3 doesn't have it either"
			}
			s.State, s.Message, s.Reads, s.HeldBytes = database.ManagedReplicaLost, fmt.Sprintf("%v, and %s", why, more), false, 0
			return s
		}
		if err := m.onPrimary(d, func(n *node, p target) error {
			ctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			return m.driver.KeepAgain(ctx, n, p.in, r.Number)
		}); err != nil {
			logger.Error(err, fmt.Sprintf("Database %s: keeping its log again for the replica on %s", d.Name, r.Server)) // Tried again
		} else {
			logger.Warn(fmt.Sprintf("Database %s: its replica on %s goes on from S3: %v", d.Name, r.Server, why))
		}
		streaming, s.HeldBytes = false, 0
		if s.State == database.ManagedReplicaStreaming {
			s.State = database.ManagedReplicaCatchingUp
		}
	}

	if !streaming && l.to != nil && l.to.Timeline < f.Timeline && f.Fork > 0 && l.to.Received > f.Fork && m.replicas.stillAt(r.ID, l.to.To, now) > stuckFor {
		// It was away when another one was promoted
		s.State, s.Message, s.Reads, s.HeldBytes = database.ManagedReplicaOutdated, "", false, 0
		return s
	}

	at, known := follower.Replayed, streaming
	if !streaming && l.to != nil {
		at, known = l.to.To, true
	}
	if streaming {
		s.StreamedAt = &now
	}
	if known {
		s.LagBytes = max(0, f.End-at)
		lag := follower.Delay
		if s.LagBytes == 0 {
			lag = 0
		} else if since, ok := m.replicas.missingSince(d.ID, at); ok {
			lag = max(lag, now.Sub(since))
		}
		if !streaming && s.LagBytes > 0 && s.StreamedAt != nil {
			lag = max(lag, now.Sub(*s.StreamedAt))
		}
		s.LagSeconds, s.LagAt = lag.Seconds(), &now
	} else if s.StreamedAt != nil {
		// It has nothing since
		s.LagSeconds, s.LagAt = max(s.LagSeconds, now.Sub(*s.StreamedAt).Seconds()), &now
		s.LagBytes = max(s.LagBytes, s.HeldBytes)
	}
	within := readsWithin
	if !s.Reads {
		within /= 2
	}
	s.Reads = streaming && s.LagSeconds < within.Seconds()
	return s
}

var (
	errTooFar   = errors.New("it was away for so long that the primary no longer has the log it needs next")
	errNoRoom   = errors.New("the primary's disk is nearly full, so the log that waited for it was deleted")
	errStuck    = errors.New("the primary no longer has the log it needs next")
	errUnplaced = errors.New("the primary doesn't know it")
)

// outOfReach says whether the primary can't give a replica what it needs
// next, or mustn't keep it any longer.
func (m *Manager) outOfReach(r *database.ManagedInstance, f *Following, follower *Follower, l look, now time.Time) (bool, error) {
	known := false
	for _, other := range f.Replicas {
		known = known || other.Number == r.Number
	}
	switch {
	case !known:
		return true, errUnplaced
	case follower.Lost:
		return true, errTooFar
	case f.Disk.Free < m.reserve(f.Disk.Total) && follower.Held > keepLittle:
		return true, errNoRoom
	case !follower.Streaming && l.to != nil && l.to.To < f.End-follower.Held:
		// It gets it from S3, unless that lacks something
		return m.replicas.stillAt(r.ID, l.to.To, now) > stuckFor, errStuck
	}
	return false, nil
}

// replicaAlerts opens and resolves the alerts, from what is stored.
func (m *Manager) replicaAlerts(all []database.ManagedDatabase, now time.Time) error {
	keep := []string{}
	for i := range all {
		d := &all[i]
		if !usable(d) && d.State != database.ManagedRunning {
			continue
		}
		limits, err := m.db.ManagedAlertLimits(d.ID)
		if err != nil {
			return err
		}
		var a alert
		for _, r := range d.Replicas() {
			a.add(m.replicaAlert(d, r, limits, now))
		}
		if a.message == "" {
			continue
		}
		keep = append(keep, d.Name)
		if err := m.db.OpenAlert(database.AlertDatabaseReplica, d.Name, a.severity, a.message); err != nil {
			return err
		}
	}
	return m.db.ResolveAlerts(database.AlertDatabaseReplica, keep)
}

func (m *Manager) replicaAlert(d *database.ManagedDatabase, r *database.ManagedInstance, limits database.AlertLimits, now time.Time) (severity, message string) {
	of := fmt.Sprintf("The replica of the database %s on %s", d.Name, r.Server)
	why := ""
	if r.Message != "" {
		why = ": " + r.Message
	}
	switch {
	case r.State == database.ManagedReplicaLost:
		return database.AlertCritical, of + " can't catch up any more" + why + ". Build it again"
	case d.State != database.ManagedRunning || r.State == database.ManagedReplicaCopying || r.State == database.ManagedReplicaOutdated || r.State == database.ManagedReplicaNoPrimary:
		return "", ""
	case r.State != database.ManagedReplicaStreaming:
		// A restart of Docktrine is no reason to tell
		since := m.replicas.started
		if r.StreamedAt != nil && r.StreamedAt.After(since) {
			since = *r.StreamedAt
		}
		if d.UpdatedAt.After(since) {
			since = d.UpdatedAt
		}
		if now.Sub(since) < awayFor {
			return "", ""
		}
		message = of + " doesn't get the primary's changes" + why
		if r.StreamedAt != nil {
			message += ". It last did at " + utc(*r.StreamedAt)
		}
	case r.LagSeconds > float64(limits.LagMinutes*60):
		message = fmt.Sprintf("%s is %s behind (%s)", of, formatDuration(time.Duration(r.LagSeconds*float64(time.Second))), formatBytes(r.LagBytes))
	case r.HeldLimit > 0 && r.HeldBytes > r.HeldLimit/2:
		message = of + " is slow to take the primary's changes"
	default:
		return "", ""
	}
	if r.HeldLimit > 0 && r.HeldBytes > r.HeldLimit/2 {
		message += fmt.Sprintf(". The primary keeps %s of its log for it, and stops at %s: then it has to be built again, unless there are snapshots in S3", formatBytes(r.HeldBytes), formatBytes(r.HeldLimit))
	}
	return database.AlertWarning, message
}
