package managed

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/docker/docker/api/types/container"
)

// Promotion (docs/roadmap/managed-databases.md#promotion): a replica takes
// the primary's place, planned or by force. fence.go stops an old primary
// that couldn't be asked to.

const (
	// A replica that is further behind isn't promoted while the primary is
	// there: apps would wait for it
	promoteWithin = 16 << 20
	// How long a replica gets for the last of a primary's log
	comparePatience = 30 * time.Second
	// How long the old primary is waited for to follow. The watch goes on
	rejoinPatience = 2 * time.Minute
	askPatience    = 20 * time.Second
)

// ErrNeedsForce: the primary can't be asked to stop, so something may be
// lost.
type ErrNeedsForce struct{ Why string }

func (e *ErrNeedsForce) Error() string {
	return e.Why + ". So nobody can say that nothing is lost: promote by force if the primary won't come back soon"
}

// ErrNoForce: the primary is there.
var ErrNoForce = errors.New("the primary answers, so nothing has to be forced: promote without force, and nothing is lost")

// PromotionPlan is what promoting a replica would do.
type PromotionPlan struct {
	Checks []deploy.Check `json:"checks"`
	// From where to where
	From string `json:"from"`
	Node string `json:"node"`
	// The primary can't be asked to stop, and why
	Force bool   `json:"force"`
	Why   string `json:"why,omitempty"`
	// How far behind the replica was when that was last known. By force this
	// is lost, and what was written since
	LagBytes   int64      `json:"lag_bytes"`
	LagSeconds float64    `json:"lag_seconds"`
	LagAt      *time.Time `json:"lag_at,omitempty"`
	// Linked apps, and those on the primary's own node, which may go on
	// writing to it while it's cut off
	Apps     []string `json:"apps"`
	Stranded []string `json:"stranded"`
}

// PlanPromotion checks whether a replica can take the primary's place, and
// says what is lost.
func (m *Manager) PlanPromotion(ctx context.Context, d *database.ManagedDatabase, number int) (*PromotionPlan, error) {
	r, primary := d.Instance(number), d.Primary()
	if r == nil || primary == nil || r.Role != database.RoleReplica {
		return nil, database.ErrNoReplica
	}
	if d.State != database.ManagedRunning && d.State != database.ManagedStopped {
		return nil, fmt.Errorf("%w: it is %s", database.ErrDatabaseState, d.State)
	}
	p := &PromotionPlan{Checks: []deploy.Check{}, From: primary.Server, Node: r.Server, Apps: []string{}, Stranded: []string{},
		LagBytes: r.LagBytes, LagSeconds: r.LagSeconds, LagAt: r.LagAt}
	add := func(id, status, title, detail string) {
		p.Checks = append(p.Checks, deploy.Check{ID: id, Status: status, Title: title, Detail: detail})
	}
	if err := m.promotionApps(d, p); err != nil {
		return nil, err
	}

	// Is the primary there?
	var f *Following
	var health *Health
	err := m.answers(ctx, primary.Server)
	if err != nil {
		p.Force, p.Why = true, fmt.Sprintf("%s doesn't answer: %s", primary.Server, silence(err))
	} else if d.State != database.ManagedRunning {
		add("running", deploy.CheckFailed, d.Name+" is stopped", "Start it first: its primary's node answers.")
		return p, nil
	} else {
		for range 2 {
			err = m.onPrimary(d, func(n *node, t target) (err error) {
				ctx, cancel := context.WithTimeout(ctx, askPatience)
				defer cancel()
				if f, err = m.driver.Following(ctx, n, t.spec, t.in); err == nil {
					health, err = m.driver.Health(ctx, n, t.in)
				}
				return err
			})
			if err == nil {
				break
			}
		}
		if err != nil {
			p.Force, p.Why = true, fmt.Sprintf("The primary on %s doesn't answer: %s", primary.Server, silence(err))
		}
	}

	// Is the replica?
	switch r.State {
	case database.ManagedReplicaCopying, database.ManagedReplicaOutdated:
		add("replica", deploy.CheckFailed, "The replica on "+r.Server+" is being copied", "It has no whole copy of the data yet.")
		return p, nil
	}
	if err := m.answers(ctx, r.Server); err != nil {
		add("replica", deploy.CheckFailed, r.Server+" doesn't answer", err.Error())
		return p, nil
	}
	if _, why, err := m.address(r.Server); err != nil {
		return nil, err
	} else if why != "" {
		add("network", deploy.CheckFailed, strings.ToUpper(why[:1])+why[1:], "The database's name couldn't lead to it.")
		return p, nil
	}
	if p.Force {
		m.forcedChecks(ctx, d, r, p, add)
	} else if err := m.plannedChecks(ctx, d, r, p, f, health, add); err != nil {
		return nil, err
	}
	if err := m.promotionRoom(ctx, d, r, p, health, add); err != nil {
		return nil, err
	}
	node, s3, err := m.targets(d)
	if err != nil {
		return nil, err
	}
	if s3 != nil && s3.Sends() {
		add("snapshots", deploy.CheckInfo, "Snapshots in S3 go on", "The ones on "+primary.Server+" can't be restored any more. A new one is taken right after.")
	} else if list, err := m.db.ListManagedSnapshots(d.ID); err != nil {
		return nil, err
	} else if n := len(only(list, node.Kind)); n > 0 {
		add("snapshots", deploy.CheckWarning, "Its snapshots start over", fmt.Sprintf("The %d on %s can't be restored any more, since they're only there. A new one is taken right after.", n, primary.Server))
	}
	return p, nil
}

func (m *Manager) promotionApps(d *database.ManagedDatabase, p *PromotionPlan) error {
	links, err := m.db.ListManagedLinks(d.ID)
	if err != nil {
		return err
	}
	bridges, err := m.db.ListEnvironmentBridges()
	if err != nil {
		return err
	}
	for i := range links {
		l := &links[i]
		if l.State != database.LinkLinked {
			continue
		}
		p.Apps = append(p.Apps, l.Consumer())
		if slices.ContainsFunc(bridges, func(b database.EnvironmentBridge) bool {
			return b.Server == p.From && b.Ref.App == l.App && b.Ref.Environment == l.Environment
		}) {
			p.Stranded = append(p.Stranded, l.Consumer())
		}
	}
	return nil
}

func (m *Manager) plannedChecks(ctx context.Context, d *database.ManagedDatabase, r *database.ManagedInstance, p *PromotionPlan, f *Following, health *Health,
	add func(id, status, title, detail string)) error {
	if d.Retired() != nil {
		add("restore", deploy.CheckFailed, "A restore waits to be confirmed", "The data from before it is on "+p.From+". Confirm or undo it first.")
	}
	follower, now := f.replica(r.Number), time.Now().UTC()
	if follower == nil || !follower.Streaming {
		add("streams", deploy.CheckFailed, "The replica on "+r.Server+" doesn't get the primary's changes", "Wait until it does, or build it again.")
		return nil
	}
	p.LagBytes, p.LagSeconds, p.LagAt = max(0, f.End-follower.Replayed), follower.Delay.Seconds(), &now
	if p.LagBytes == 0 {
		p.LagSeconds = 0
	}
	if p.LagBytes >= promoteWithin {
		add("lag", deploy.CheckFailed, fmt.Sprintf("The replica on %s is %s behind", r.Server, formatBytes(p.LagBytes)), "Apps would wait until it has caught up. Try again once it's less than "+formatBytes(promoteWithin)+".")
	} else {
		add("lag", deploy.CheckOK, "The replica on "+r.Server+" is up to date", "Nothing is lost: the primary stops first, and the replica has to have all of it.")
	}
	n, err := m.node(r.Server)
	if err != nil {
		return err
	}
	defer n.Close()
	ctx, cancel := context.WithTimeout(ctx, askPatience)
	defer cancel()
	h, err := m.driver.Health(ctx, n, targetOf(d, r).in)
	if err != nil {
		add("replica", deploy.CheckFailed, "The replica on "+r.Server+" doesn't answer", err.Error())
	} else if h.Version != health.Version {
		add("version", deploy.CheckFailed, fmt.Sprintf("The replica on %s runs version %s, the primary %s", r.Server, h.Version, health.Version), "It's upgraded by itself shortly.")
	}
	away := "Whoever is connected has to connect again."
	if len(p.Apps) > 0 {
		away = strings.Join(p.Apps, ", ") + " can't connect meanwhile. The name stays the same."
	}
	add("away", deploy.CheckInfo, d.Name+" is away for a few seconds", away)
	add("after", deploy.CheckInfo, "The one on "+p.From+" becomes a replica", "It has the same data, so nothing is copied.")
	return nil
}

func (m *Manager) forcedChecks(ctx context.Context, d *database.ManagedDatabase, r *database.ManagedInstance, p *PromotionPlan, add func(id, status, title, detail string)) {
	add("primary", deploy.CheckWarning, p.Why, "Whether it still runs isn't known. The name leads to "+r.Server+" from now on, and the old primary is stopped as soon as its node answers.")
	lost := "What was written since then may be lost as well."
	switch {
	case r.LagAt == nil || r.StreamedAt == nil:
		add("lag", deploy.CheckWarning, "Nobody knows how far behind the replica is", "It hasn't been seen getting the primary's changes. All that was written since it was copied may be lost.")
	case r.StreamedAt.Before(*r.LagAt):
		add("lag", deploy.CheckWarning, "The replica didn't get the primary's changes any more", fmt.Sprintf("It last did at %s. Everything written since is lost, whole tables too.", utc(*r.StreamedAt)))
	case r.LagBytes > 0:
		add("lag", deploy.CheckWarning, fmt.Sprintf("The last %s are lost", formatBytes(r.LagBytes)), fmt.Sprintf("The replica was %s behind at %s. %s", formatDuration(time.Duration(r.LagSeconds*float64(time.Second))), utc(*r.LagAt), lost))
	default:
		add("lag", deploy.CheckWarning, "The replica had everything at "+utc(*r.LagAt), lost)
	}
	if len(p.Stranded) > 0 {
		add("stranded", deploy.CheckWarning, strings.Join(p.Stranded, ", ")+" may still write to the old primary",
			"On the same node, it reaches the database without the gateway. If "+p.From+" is only cut off, what it writes there until the node is back is lost.")
	}
	mine, err := m.received(ctx, d, r)
	for _, other := range d.Replicas() {
		if other.Number == r.Number {
			continue
		}
		theirs, oerr := m.received(ctx, d, other)
		if oerr != nil {
			add("others", deploy.CheckWarning, "The replica on "+other.Server+" doesn't answer", "It may have more of the changes than this one.")
		} else if err == nil && theirs > mine {
			add("others", deploy.CheckWarning, fmt.Sprintf("The replica on %s has %s more", other.Server, formatBytes(theirs-mine)), "Promote that one to lose less. Otherwise it's copied again.")
		}
	}
	add("after", deploy.CheckInfo, "A new replica is built on "+p.From+" once it's back", fmt.Sprintf("The data of the old primary stays there for %d days, in case something in it is missed.", int(database.KeepFenced.Hours()/24)))
}

// received is up to where a replica has the log.
func (m *Manager) received(ctx context.Context, d *database.ManagedDatabase, r *database.ManagedInstance) (int64, error) {
	n, err := m.node(r.Server)
	if err != nil {
		return 0, err
	}
	defer n.Close()
	ctx, cancel := context.WithTimeout(ctx, askPatience)
	defer cancel()
	at, err := m.driver.Replayed(ctx, n, targetOf(d, r).in)
	if err != nil {
		return 0, err
	}
	return at.Received, nil
}

// promotionRoom: a primary's node needs room for a snapshot.
func (m *Manager) promotionRoom(ctx context.Context, d *database.ManagedDatabase, r *database.ManagedInstance, p *PromotionPlan, health *Health, add func(id, status, title, detail string)) error {
	server, err := m.db.GetServerByName(r.Server)
	if err != nil || server == nil {
		return errors.Join(err, errNodeRemoved)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	usage, err := deploy.MeasureServer(ctx, server)
	if err != nil {
		add("replica", deploy.CheckFailed, "Can't reach "+r.Server, err.Error())
		return nil
	}
	size := m.lastData(d)
	if health != nil {
		size = health.SizeBytes
	}
	free := usage.DiskTotal - usage.DiskUsed
	if free-size >= m.reserve(usage.DiskTotal) {
		add("disk", deploy.CheckOK, "Enough room for its snapshots on "+r.Server, "")
		return nil
	}
	status, detail := deploy.CheckFailed, "Make room first."
	if p.Force {
		status, detail = deploy.CheckWarning, "It works without, but there are no snapshots on the node until there is."
	}
	add("disk", status, fmt.Sprintf("Not enough room for a snapshot on %s: it takes up to %s, and %s are free", r.Server, formatBytes(size), formatBytes(free)), detail)
	return nil
}

// Promote gives a replica the primary's place, in the background. Without
// force only if nothing is lost, and with it only if there is no other way.
func (m *Manager) Promote(ctx context.Context, d *database.ManagedDatabase, number int, force bool, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	p, err := m.PlanPromotion(ctx, d, number)
	if err != nil {
		return nil, nil, err
	}
	if failed(p.Checks) {
		return nil, nil, &PreflightError{p.Checks}
	}
	switch {
	case p.Force && !force:
		return nil, nil, &ErrNeedsForce{p.Why}
	case force && !p.Force:
		return nil, nil, ErrNoForce
	}
	if force {
		if err := m.giveUpUndoing(ctx, d); err != nil {
			return nil, nil, err
		}
	}
	op, err := m.db.BeginManagedPromotion(d, number, force, by)
	if err != nil {
		return nil, nil, err
	}
	return m.begun(op)
}

// giveUpUndoing ends an operation that waits for the lost primary's node, to
// put back what it changed there: it would wait for good.
func (m *Manager) giveUpUndoing(ctx context.Context, d *database.ManagedDatabase) error {
	for end := time.Now().Add(30 * time.Second); ; {
		ops, err := m.db.ListManagedOperations(d.ID, 1)
		if err != nil || len(ops) == 0 || ops[0].FinishedAt != nil {
			return err
		}
		switch ops[0].Kind {
		case database.OperationConfigure, database.OperationUpgrade, database.OperationImport, database.OperationRestore, database.OperationRestoreUndo:
		default:
			return database.ErrDatabaseBusy
		}
		if ops[0].Status == database.OperationUndoing {
			m.mu.Lock()
			if !m.active[ops[0].ID] {
				defer m.mu.Unlock()
				return m.db.FinishManagedOperation(&ops[0], database.OperationFailed, ops[0].Message+". It was given up for a promotion", ops[0].Params.Before)
			}
			m.mu.Unlock()
		}
		if time.Now().After(end) || pause(ctx) != nil {
			return database.ErrDatabaseBusy
		}
	}
}

// oldPrimary is the job on the instance that is replaced, on its own node.
func (j *job) oldPrimary() (*job, error) {
	inst := j.db.Instance(j.op.Params.Promotion.Old)
	if inst == nil {
		return nil, errors.New("the old primary is gone")
	}
	o := j.with(inst)
	var err error
	o.n, err = j.m.node(inst.Server)
	return o, err
}

// preparePromotion has the replica ready to be the primary while that still
// runs: what can fail fails here, with nothing changed.
func (j *job) preparePromotion(ctx context.Context) error {
	c, err := j.n.container(ctx, j.target)
	if err != nil {
		return err
	}
	if c == nil {
		return errors.New("its container is gone")
	}
	if !c.State.Running {
		if err := j.n.cli.ContainerStart(ctx, c.ID, container.StartOptions{}); err != nil {
			return fmt.Errorf("starting it: %w", err)
		}
	}
	if err := j.answersSQL(ctx, readyTimeout); err != nil {
		return err
	}
	j.logf("Preparing %s for snapshots", j.inst.Server)
	if err := j.n.installTools(ctx); err != nil {
		return err
	}
	node, s3, err := j.m.targets(j.db)
	if err != nil {
		return err
	}
	to, err := j.m.places(node, s3)
	if err != nil {
		j.logf("WARNING: snapshots to S3: %v", err)
	}
	followers := []int{}
	for i := range j.db.Instances {
		if in := &j.db.Instances[i]; in.Number != j.inst.Number && (in.Role == database.RolePrimary && !j.op.Params.Promotion.Force || slices.Contains(kept(j.db), in.Number)) {
			followers = append(followers, in.Number)
		}
	}
	if err := j.m.driver.PreparePromotion(ctx, j.n, j.spec, j.in, to, followers); err != nil {
		return fmt.Errorf("preparing it: %w", err)
	}
	return j.n.setRestart(ctx, c, container.RestartPolicyDisabled)
}

func (j *job) answersSQL(ctx context.Context, patience time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	for {
		_, err := j.m.driver.Health(ctx, j.n, j.in)
		if err == nil {
			return nil
		}
		if pause(ctx) != nil {
			return fmt.Errorf("the replica on %s doesn't answer: %w", j.inst.Server, err)
		}
	}
}

// fencePrimary stops the primary and sees that it did. By force it tries.
func (j *job) fencePrimary(ctx context.Context) error {
	defer j.m.replicas.lock(j.db.ID)()
	defer j.m.snaps.lockWatch(j.db.ID)()
	force := j.op.Params.Promotion.Force
	old, err := j.oldPrimary()
	if err == nil {
		defer old.n.Close()
		if force {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, askPatience)
			defer cancel()
		}
		err = old.fence(ctx, !force)
	}
	if force {
		j.m.cancelSnapshot(j.db.ID, "", errCancelled)
		if err != nil {
			j.logf("WARNING: the old primary on %s isn't known to be stopped. It's stopped once that answers", j.op.Params.Promotion.From)
		}
		return nil
	}
	return err
}

func (j *job) fence(ctx context.Context, planned bool) error {
	c, err := j.n.container(ctx, j.target)
	if err != nil {
		return err
	}
	if c == nil {
		return errors.New("the primary has no container")
	}
	if planned && c.State.Running {
		// It may have waited since that was checked
		f, err := j.m.driver.Following(ctx, j.n, j.spec, j.in)
		if err != nil {
			return fmt.Errorf("asking the primary: %w", err)
		}
		if r := f.replica(j.op.Params.Instance); r == nil || !r.Streaming || f.End-r.Replayed >= promoteWithin {
			return errors.New("the replica no longer follows closely")
		}
		if err := j.recordArchived(ctx); err != nil {
			return err
		}
	}
	if err := j.n.setRestart(ctx, c, container.RestartPolicyDisabled); err != nil {
		return err
	}
	if err := j.stop(ctx); err != nil {
		return err
	}
	if c, err = j.n.container(ctx, j.target); err != nil {
		return err
	}
	if c != nil && (c.State.Running || c.State.Restarting) {
		return errors.New("the primary was stopped, and runs again")
	}
	j.logf("The primary on %s is stopped", j.inst.Server)
	return nil
}

// compareEnds: nothing is lost if the replica has the last thing the primary
// wrote, which is that it stopped.
func (j *job) compareEnds(ctx context.Context) error {
	if j.op.Params.Promotion.Force {
		return nil
	}
	old, err := j.oldPrimary()
	if err != nil {
		return err
	}
	defer old.n.Close()
	end, clean, err := j.m.driver.Ended(ctx, old.n, old.spec, old.in)
	if err != nil {
		return err
	}
	if !clean {
		return errors.New("the primary didn't stop cleanly, so nobody can say that the replica has everything")
	}
	ctx, cancel := context.WithTimeout(ctx, comparePatience)
	defer cancel()
	for {
		at, err := j.m.driver.Replayed(ctx, j.n, j.in)
		if err == nil && at.To > end {
			j.logf("The replica has everything the primary wrote")
			return nil
		}
		if pause(ctx) != nil {
			if err != nil {
				return fmt.Errorf("asking the replica: %w", err)
			}
			return fmt.Errorf("the replica lacks the last %s of what the primary wrote", formatBytes(max(1, end-at.To)))
		}
	}
}

// promote has the replica take writes. From when that is asked for only the
// replica itself knows whether it happened.
func (j *job) promote(ctx context.Context) error {
	p, err := j.m.driver.Promote(ctx, j.n, j.in, j.db.Epoch)
	if err != nil {
		return fmt.Errorf("promoting it: %w", err)
	}
	j.logf("The one on %s takes writes now", j.inst.Server)
	j.db.Epoch = p.Timeline
	if !j.op.Params.Promotion.Force {
		return nil
	}
	for _, r := range j.db.Replicas() {
		if r.Number == j.inst.Number {
			continue
		}
		if at, err := j.m.received(ctx, j.db, r); err != nil {
			j.logf("WARNING: the replica on %s doesn't answer. If it has more than this one had, it's copied again", r.Server)
		} else if at > p.At {
			j.logf("The replica on %s has changes that this one never got: it's copied again", r.Server)
			if err := j.m.db.OutdateManagedReplica(r.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// switchPromoted has the name lead to the new primary. There is no way back
// from here.
func (j *job) switchPromoted(ctx context.Context) error {
	// It works without what follows, and the watch tries some of it again
	warn := func(what string, err error) {
		if err != nil {
			j.logf("WARNING: %s: %v", what, err)
		}
	}
	if err := j.moveName(ctx, warn); err != nil {
		return err
	}
	d, err := j.m.db.GetManagedDatabaseByID(j.db.ID)
	if err != nil || d == nil {
		return err
	}
	j.db, j.target = d, targetOf(d, d.Instance(j.op.Params.Instance))
	drv := j.m.driver
	warn("writing its config", j.n.WriteFiles(ctx, j.in.Config, drv.Files(j.spec, j.in)))
	warn("having it read its config", drv.Reload(ctx, j.n, j.in, nil))
	warn("having it settle", drv.Settle(ctx, j.n, j.in))
	if f, err := drv.Following(ctx, j.n, j.spec, j.in); err != nil {
		warn("asking it for its replicas", err)
	} else {
		warn("having it keep its log", drv.KeepLog(ctx, j.n, j.spec, j.in, j.m.keepFor(f)))
	}
	keep := kept(d)
	if !j.op.Params.Promotion.Force {
		keep = append(keep, j.op.Params.Promotion.Old)
	}
	_, err = drv.ForgetReplicas(ctx, j.n, j.in, keep)
	warn("removing users of replicas", err)
	return nil
}

func (j *job) moveName(ctx context.Context, warn func(string, error)) error {
	defer j.m.replicas.lock(j.db.ID)()
	defer j.m.snaps.lockWatch(j.db.ID)()
	if j.inst.Role != database.RolePrimary {
		p, err := j.m.driver.Promote(ctx, j.n, j.in, j.db.Epoch)
		if err != nil {
			return err
		}
		fence := database.FenceStopped
		if j.op.Params.Promotion.Force {
			fence = database.FencePending
		}
		if err := j.m.db.PromoteManagedInstance(j.db.ID, j.op.Params.Instance, p.Timeline, fence, time.Now()); err != nil {
			return err
		}
	}
	// Docker was told not to start it by itself: the watch does, or gives
	// that back
	if err := j.m.db.SetManagedApplied(j.inst.ID, supervisedMark); err != nil {
		return err
	}
	j.m.replicas.forget(j.db.ID)
	warn("moving its name", j.m.reroute(ctx, j.db))
	j.logf("%s leads to %s", Hostname(j.db.Name), j.inst.Server)
	// Cuts those who are still connected to the old one, at the gateway
	return j.open(ctx)
}

// rejoin has the old primary follow the new one, on the data it has. If that
// doesn't work it gets a new replica, as after a promotion by force.
func (j *job) rejoin(ctx context.Context) error {
	if j.op.Params.Promotion.Force {
		j.m.fences.look()
		return nil
	}
	old := j.db.Instance(j.op.Params.Promotion.Old)
	if old == nil {
		return nil
	}
	if err := j.follows(ctx, old); err != nil {
		if errors.Is(err, errKilled) {
			return err
		}
		j.op.Message = fmt.Sprintf("The one on %s doesn't follow yet: %v", old.Server, err)
		j.logf("WARNING: %s. It's looked after from here on", j.op.Message)
	}
	return nil
}

func (j *job) follows(ctx context.Context, old *database.ManagedInstance) error {
	if old.Role == database.RoleFenced {
		if err := j.demote(ctx, old); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, rejoinPatience)
	defer cancel()
	for {
		f, err := j.m.driver.Following(ctx, j.n, j.spec, j.in)
		if err == nil {
			if r := f.replica(old.Number); r != nil && r.Streaming {
				j.logf("The one on %s follows it as a replica", old.Server)
				return nil
			}
			err = errors.New("it isn't connected")
		}
		if pause(ctx) != nil {
			return err
		}
	}
}

func (j *job) demote(ctx context.Context, old *database.ManagedInstance) error {
	n, err := j.m.node(old.Server)
	if err != nil {
		return err
	}
	defer n.Close()
	defer j.m.replicas.lock(j.db.ID)()
	t, err := j.m.replicaTarget(j.db, old)
	if err != nil {
		return err
	}
	if c, err := n.container(ctx, t); err != nil {
		return err
	} else if c != nil && (c.State.Running || c.State.Restarting) {
		return errors.New("it runs, and nobody started it")
	}
	password, err := newPassword()
	if err != nil {
		return err
	}
	d := j.m.driver
	if err := d.Demote(ctx, n, t.spec, t.in); err != nil {
		return fmt.Errorf("making it a replica: %w", err)
	}
	if err := d.Readmit(ctx, j.n, j.in, old.Number, password); err != nil {
		return fmt.Errorf("letting it sign in to the new primary: %w", err)
	}
	if err := d.SetUpReplica(ctx, n, t.in, password); err != nil {
		return err
	}
	s3, s3Sum, err := j.m.replicaS3(j.db)
	if err != nil {
		return err
	}
	if err := n.giveS3(ctx, d, t, s3); err != nil {
		return err
	}
	if err := j.m.db.RejoinManagedInstance(old.ID); err != nil {
		return err
	}
	old.Role, old.Fence = database.RoleReplica, ""
	// Its node's containers may open the primary's address now
	if err := j.open(ctx); err != nil {
		return err
	}
	return j.m.remake(ctx, n, &t, s3Sum)
}

// undoPromotion ends a promotion that failed: back to the old primary, unless
// the replica takes writes already. That is never read from the saved phase,
// but asked.
func (j *job) undoPromotion() error {
	ctx, cancel := context.WithTimeout(context.Background(), readyTimeout+undoTimeout)
	defer cancel()
	m := j.m
	switched, err := j.switched()
	if err != nil {
		return err
	}
	if switched {
		// Only what comes after didn't work, and that is looked after
		j.logf("%s is the primary, but not all is done: %s", j.inst.Server, j.op.Message)
		if err := m.db.FinishManagedOperation(j.op, database.OperationSucceeded, j.op.Message, database.ManagedRunning); err != nil {
			return err
		}
		m.lookSoon(j.db.ID)
		return nil
	}
	d, err := m.db.GetManagedDatabaseByID(j.db.ID)
	if err != nil || d == nil {
		return err
	}
	j.db = d
	inst := d.Instance(j.op.Params.Instance)
	if inst == nil || d.Primary() == nil {
		return errors.New("its instances are gone")
	}
	if j.target, err = m.replicaTarget(d, inst); err != nil {
		return err
	}
	force := j.op.Params.Promotion.Force
	unknown := error(nil)
	if n, err := m.node(inst.Server); err != nil {
		unknown = err
	} else {
		defer n.Close()
		j.n = n
		if unknown = j.reach(ctx); unknown == nil && slices.Contains([]string{"promote", "switch"}, j.op.Phase) {
			var out bool
			if out, unknown = j.tookOver(ctx); unknown == nil && out {
				j.logf("It takes writes already, so there is no way back: going on")
				return m.db.ResumeManagedOperation(j.op.ID, "promote")
			}
		}
	}
	message := j.op.Message
	if unknown != nil {
		// Should it have been promoted, nobody has written to it: no name led
		// there. It's copied again
		j.logf("The replica on %s can't be asked: %v", inst.Server, unknown)
		if err := m.db.OutdateManagedReplica(inst.ID); err != nil {
			return err
		}
		// Its log may have gone to S3 under the next timeline
		if err := m.db.RaiseManagedEpoch(d.ID, d.Epoch+1); err != nil {
			return err
		}
	} else {
		if err := m.driver.CancelPromotion(ctx, j.n, j.spec, j.in); err != nil {
			j.logf("WARNING: %s keeps something of the promotion: %v", inst.Server, err)
		}
		if c, err := j.n.container(ctx, j.target); err == nil && c != nil {
			if err := j.n.setRestart(ctx, c, container.RestartPolicyUnlessStopped); err != nil {
				j.logf("WARNING: %v", err)
			}
		}
	}
	if force {
		return m.db.FinishManagedOperation(j.op, database.OperationFailed, message+". Nothing was changed in "+d.Name, j.op.Params.Before)
	}
	old := j.with(d.Primary())
	if old.n, err = m.node(old.inst.Server); err == nil {
		defer old.n.Close()
		old.patience = readyTimeout
		if err = old.n.removeHelpers(ctx, d.Stanza); err == nil {
			err = old.startAgain(ctx)
		}
	}
	if err != nil {
		j.logf("%s couldn't be started again yet: %v", d.Name, err)
		message += fmt.Sprintf(". The primary on %s couldn't be started again yet: %v", old.inst.Server, err)
	} else {
		j.logf("The primary on %s goes on", old.inst.Server)
		message += ". The primary on " + old.inst.Server + " goes on, with nothing lost"
	}
	// The watch starts it once it can
	return m.db.FinishManagedOperation(j.op, database.OperationFailed, message, database.ManagedRunning)
}

// tookOver asks a replica that was told to take writes whether it does. One
// that hasn't yet is restarted, which makes it forget: asked only once, it
// could still do it a moment later, beside the old primary.
func (j *job) tookOver(ctx context.Context) (bool, error) {
	c, err := j.n.container(ctx, j.target)
	if err != nil {
		return false, err
	}
	if c == nil {
		return false, errors.New("its container is gone")
	}
	ask := func() (bool, error) {
		if err := j.answersSQL(ctx, 3*time.Minute); err != nil {
			return false, err
		}
		h, err := j.m.driver.Health(ctx, j.n, j.in)
		return err == nil && h.Primary, err
	}
	if c.State.Running {
		if out, err := ask(); err != nil || out {
			return out, err
		}
	}
	if err := j.n.cli.ContainerRestart(ctx, c.ID, container.StopOptions{}); err != nil {
		return false, err
	}
	return ask()
}

func (m *Manager) warnf(d *database.ManagedDatabase, format string, args ...any) {
	logger.Warn(fmt.Sprintf("Database %s: ", d.Name) + fmt.Sprintf(format, args...))
}
