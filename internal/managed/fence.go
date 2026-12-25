package managed

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/docker/docker/api/types/container"
)

// Fencing (docs/roadmap/managed-databases.md#fencing): an old primary whose
// node didn't answer when another one was promoted is stopped as soon as it
// does, before anything else is done there. Until then apps on that node may
// write to it, so this has a loop of its own, faster than the watch.

const (
	fencesEvery = 5 * time.Second
	// A node that is away gets this long to answer each time
	fenceReach   = 8 * time.Second
	fenceTimeout = 5 * time.Minute
	// Building a replica on it is tried again after this
	rebuildEvery = time.Minute
)

// fences is what the loop remembers.
type fences struct {
	mu sync.Mutex
	// Instances being worked on, by ID, and when to try again to build a
	// replica in their place
	busy  map[int64]bool
	again map[int64]time.Time
	soon  chan struct{}
}

func newFences() *fences {
	return &fences{busy: map[int64]bool{}, again: map[int64]time.Time{}, soon: make(chan struct{}, 1)}
}

func (f *fences) look() {
	select {
	case f.soon <- struct{}{}:
	default: // It's about to
	}
}

func (m *Manager) runFences(ctx context.Context) {
	t := time.NewTicker(fencesEvery)
	defer t.Stop()
	for {
		if _, err := m.WatchFences(ctx, time.Now()); err != nil {
			logger.Error(err, "Looking after old primaries")
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-m.fences.soon:
		}
	}
}

// WatchFences starts whatever is due for each old primary, and returns
// without waiting for it: one node that hangs mustn't hold up another. done
// waits.
func (m *Manager) WatchFences(ctx context.Context, now time.Time) (done func(), err error) {
	all, err := m.db.ListManagedDatabases()
	if err != nil {
		return func() {}, err
	}
	var wg sync.WaitGroup
	pending := []string{}
	for i := range all {
		d := &all[i]
		for _, in := range d.Fenced() {
			if in.Fence == database.FencePending {
				pending = append(pending, d.Name)
			}
			if !m.fences.take(in.ID) {
				continue
			}
			wg.Add(1)
			m.wg.Go(func() {
				defer wg.Done()
				defer m.fences.leave(in.ID)
				if err := m.fenceOne(ctx, d, in, now); err != nil {
					logger.Error(err, fmt.Sprintf("Database %s: its old primary on %s", d.Name, in.Server))
				}
			})
		}
	}
	return wg.Wait, m.db.ResolveAlerts(database.AlertDatabaseFence, pending)
}

func (f *fences) take(id int64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.busy[id] {
		return false
	}
	f.busy[id] = true
	return true
}

func (f *fences) leave(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.busy, id)
}

// due says whether something that is tried once in a while is, and has it
// wait again.
func (f *fences) due(id int64, now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if now.Before(f.again[id]) {
		return false
	}
	f.again[id] = now.Add(rebuildEvery)
	return true
}

func (m *Manager) fenceOne(ctx context.Context, d *database.ManagedDatabase, in *database.ManagedInstance, now time.Time) error {
	switch in.Fence {
	case database.FencePending:
		if err := m.stopFenced(ctx, d, in); err != nil {
			return m.db.OpenAlert(database.AlertDatabaseFence, d.Name, database.AlertCritical,
				fmt.Sprintf("The old primary of the database %s on %s isn't known to be stopped: %s. Nothing leads to it any more but apps on that node, whose changes there are lost. It's stopped once the node answers", d.Name, in.Server, silence(err)))
		}
		m.fences.look()
		return nil
	case database.FenceStopped:
		if !m.fences.due(in.ID, now) {
			return nil
		}
		return m.replaceFenced(ctx, d, in)
	}
	if in.RetiredAt != nil && now.Sub(*in.RetiredAt) > database.KeepFenced {
		logger.Info(fmt.Sprintf("Database %s: deleting the data of its old primary on %s, which was kept long enough", d.Name, in.Server))
		if err := m.db.RemoveManagedReplica(in.ID); err != nil {
			return err
		}
		m.lookAtReplicas()
	}
	return nil
}

// stopFenced stops an old primary, sees that it did, and removes its
// container, so that nothing can start it. Its data stays.
func (m *Manager) stopFenced(ctx context.Context, d *database.ManagedDatabase, in *database.ManagedInstance) error {
	ctx, cancel := context.WithTimeout(ctx, fenceTimeout)
	defer cancel()
	n, err := m.node(in.Server)
	if errors.Is(err, errNodeRemoved) {
		m.warnf(d, "the node %s was removed from Docktrine: its old primary there may still run", in.Server)
		return m.db.DeleteManagedInstance(in.ID)
	}
	if err != nil {
		return err
	}
	defer n.Close()
	t := targetOf(d, in)
	attempt, stop := context.WithTimeout(ctx, fenceReach)
	c, err := n.container(attempt, t)
	stop()
	if err != nil && !errors.Is(err, errNotOurs) {
		return err
	}
	if c != nil {
		// First, should the node go away again in the middle
		if err := n.setRestart(ctx, c, container.RestartPolicyDisabled); err != nil {
			m.warnf(d, "%v", err)
		}
		if err := n.stopAndRemove(ctx, t); err != nil {
			return err
		}
		if c, err = n.container(ctx, t); err != nil {
			return err
		} else if c != nil {
			return errors.New("its container is still there")
		}
	}
	logger.Info(fmt.Sprintf("Database %s: its old primary on %s is stopped", d.Name, in.Server))
	if err := m.db.SetManagedFence(in.ID, database.FenceStopped, ""); err != nil {
		return err
	}
	if m.net.Firewall != nil {
		sync, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		if _, err := m.net.Firewall.SyncServices(sync); err != nil {
			m.warnf(d, "the firewall: %v", err)
		}
	}
	return nil
}

// replaceFenced builds a new replica on the node of an old primary. The old
// data isn't used: it may have changes that nobody else has.
func (m *Manager) replaceFenced(ctx context.Context, d *database.ManagedDatabase, in *database.ManagedInstance) error {
	ops, err := m.db.ListManagedOperations(d.ID, 1)
	if err != nil {
		return err
	}
	if d.State != database.ManagedRunning || len(ops) > 0 && ops[0].FinishedAt == nil {
		return nil // Later
	}
	// The promotion may have ended just now, with this one as a replica
	if d, err = m.db.GetManagedDatabaseByID(d.ID); err != nil || d == nil {
		return err
	}
	if in = d.Instance(in.Number); in == nil || in.Role != database.RoleFenced {
		return nil
	}
	// After a planned promotion that couldn't go on, its container is there
	if err := m.stopFenced(ctx, d, in); err != nil {
		return err
	}
	req := ReplicaRequest{Node: in.Server}
	p, err := m.PlanReplica(ctx, d, req)
	var refused *InvalidError
	if errors.As(err, &refused) {
		return m.db.SetManagedFence(in.ID, database.FenceKept, err.Error())
	}
	if err != nil {
		return err
	}
	if failed(p.Checks) {
		if slices.ContainsFunc(p.Checks, func(c deploy.Check) bool {
			return c.Status == deploy.CheckFailed && slices.Contains([]string{"running", "server", "network"}, c.ID)
		}) {
			return nil // It may only be a moment
		}
		why := (&PreflightError{p.Checks}).Error()
		m.warnf(d, "no replica was built on %s: %s", in.Server, why)
		return m.db.SetManagedFence(in.ID, database.FenceKept, why)
	}
	if _, _, err := m.AddReplica(ctx, d, req, "docktrine"); err != nil {
		if errors.Is(err, database.ErrDatabaseBusy) {
			return nil
		}
		return err
	}
	return m.db.SetManagedFence(in.ID, database.FenceKept, "")
}

// supervisedMark in a primary's Applied says that Docker doesn't start it by
// itself.
const supervisedMark = "supervised"

func supervised(d *database.ManagedDatabase) bool {
	return d.Primary() != nil && d.Primary().Applied == supervisedMark
}

// supervise starts a primary that has replicas after a crash or a reboot,
// which Docker doesn't: only Docktrine knows whether it still is the primary.
// Called with the replicas' lock held.
func (m *Manager) supervise(ctx context.Context, d *database.ManagedDatabase) {
	policy, mark := restartPolicy(d, d.Primary()), ""
	if policy == container.RestartPolicyDisabled {
		mark = supervisedMark
	}
	err := m.onPrimary(d, func(n *node, t target) error {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		c, err := n.container(ctx, t)
		if err != nil || c == nil {
			return nil // Its node's own alert, or its app, says so
		}
		if err := n.setRestart(ctx, c, policy); err != nil {
			return err
		}
		if t.inst.Applied != mark {
			if err := m.db.SetManagedApplied(t.inst.ID, mark); err != nil {
				return err
			}
		}
		if mark == "" || c.State.Running || c.State.Restarting {
			return nil
		}
		// As it is now: an operation may just have stopped it
		now, err := m.db.GetManagedDatabaseByID(d.ID)
		if err != nil || now == nil || now.State != database.ManagedRunning || now.Primary() == nil || now.Primary().ID != t.inst.ID {
			return err
		}
		if ops, err := m.db.ListManagedOperations(d.ID, 1); err != nil || len(ops) > 0 && ops[0].FinishedAt == nil && changing(&ops[0]) {
			return err
		}
		logger.Info(fmt.Sprintf("Database %s: starting its primary on %s, which had ended with %d", d.Name, t.inst.Server, c.State.ExitCode))
		return n.cli.ContainerStart(ctx, c.ID, container.StartOptions{})
	})
	if err != nil {
		m.warnf(d, "its primary: %v", err)
	}
}
