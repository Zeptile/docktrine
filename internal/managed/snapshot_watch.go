package managed

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
)

// The watch looks at every running database each minute: is its log archived,
// does it wait too long, is there room, and is a snapshot due. It opens and
// resolves the alerts about that.

const (
	watchEvery = time.Minute
	// Setting one up may have to get the tools first
	watchTimeout = 3 * time.Minute

	// The log may wait this long before anyone is told
	behindFor = 15 * time.Minute
	// How fast it piles up is measured over up to an hour, and at least this
	rateOver = 5 * time.Minute
	rateMax  = time.Hour
	fillsIn  = 24 * time.Hour
)

// diskReserve is the room snapshots leave free: a tenth of the disk, and no
// more than 10 GB of a large one.
func diskReserve(total int64) int64 { return min(total/10, 10<<30) }

// seen is what the watch knows of a database from the last looks.
type seen struct {
	*Archiving
	at      time.Time
	samples []sample
}

// sample is how much of the log waited at a time.
type sample struct {
	at      time.Time
	waiting int64
}

func (m *Manager) runSnapshots(ctx context.Context) {
	t := time.NewTicker(watchEvery)
	defer t.Stop()
	for {
		if err := m.WatchSnapshots(ctx, time.Now()); err != nil {
			logger.Error(err, "Looking after the databases' snapshots")
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// WatchSnapshots is one look at every database.
func (m *Manager) WatchSnapshots(ctx context.Context, now time.Time) error {
	all, err := m.db.ListManagedDatabases()
	if err != nil {
		return err
	}
	errs := make([]error, len(all))
	var wg sync.WaitGroup
	for i := range all {
		if all[i].Primary() == nil {
			continue
		}
		wg.Go(func() { errs[i] = m.watchDatabase(ctx, &all[i], now) })
	}
	wg.Wait()
	return errors.Join(append(errs, m.snapshotAlerts(all, now))...)
}

func (m *Manager) watchDatabase(ctx context.Context, d *database.ManagedDatabase, now time.Time) error {
	running, err := m.db.RunningManagedSnapshots(d.ID)
	if err != nil {
		return err
	}
	if d.State != database.ManagedRunning {
		// A restart of Docktrine came between a snapshot and its end
		for i := range running {
			if m.snapshotActive(d.ID) {
				continue
			}
			s := &running[i]
			s.Status, s.Message, s.FinishedAt = database.SnapshotCancelled, errCancelled.Error(), &now
			if err := m.db.SaveManagedSnapshot(s); err != nil {
				return err
			}
		}
		return nil
	}
	if ops, err := m.db.ListManagedOperations(d.ID, 1); err != nil {
		return err
	} else if len(ops) > 0 && ops[0].FinishedAt == nil {
		return nil // It may be away for a moment
	}
	place, err := m.db.EnsureManagedTarget(d.ID, database.TargetNode)
	if err != nil {
		return err
	}
	list, err := m.db.ListManagedSnapshots(d.ID)
	if err != nil {
		return err
	}
	resumed, err := m.watchArchiving(ctx, d, place, list, now)
	if err != nil {
		return err
	}
	if len(running) > 0 {
		m.startSnapshot(d.ID, &running[0]) // unless it's being taken
		return nil
	}
	if place.State == database.TargetPaused {
		return nil
	}
	if !resumed && !snapshotDue(list, place, d.CreatedAt, now) {
		return nil
	}
	s, err := m.db.BeginManagedSnapshot(place, database.SnapshotScheduled, "", "")
	if errors.Is(err, database.ErrSnapshotRunning) || errors.Is(err, database.ErrDatabaseState) {
		return nil
	}
	if err != nil {
		return err
	}
	m.startSnapshot(d.ID, s)
	return nil
}

func (m *Manager) snapshotActive(databaseID int64) bool {
	m.snaps.mu.Lock()
	defer m.snaps.mu.Unlock()
	return m.snaps.running[databaseID] != nil
}

// watchArchiving looks at one database's log, and pauses or resumes it, which
// takes a snapshot at once: nothing after the pause can be restored without
// one. It updates place.
func (m *Manager) watchArchiving(ctx context.Context, d *database.ManagedDatabase, place *database.ManagedTarget,
	list []database.ManagedSnapshot, now time.Time) (resumed bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, watchTimeout)
	defer cancel()
	t := targetOf(d, d.Primary())
	n, err := m.node(t.inst.Server)
	if err != nil {
		return false, nil // The node's own alert says so
	}
	defer n.Close()

	attempt, stop := context.WithTimeout(ctx, 30*time.Second)
	a, err := m.driver.Archiving(attempt, n, t.spec, t.in, place.KeepDays)
	stop()
	if err != nil {
		// It doesn't answer, which isn't about snapshots
		return false, nil
	}
	paused := place.State == database.TargetPaused
	if !paused && !m.lowOnRoom(a) && (!a.On || m.snaps.toolsDue(t.inst.Server)) {
		up, err := m.setUp(ctx, n, t, place)
		if errors.Is(err, errCancelled) {
			return false, nil
		}
		if err != nil {
			place.State, place.Message = database.TargetFailing, err.Error()
			return false, m.saveTarget(place, nil)
		}
		a = up
	}

	samples := m.see(d.ID, a, now)
	state, message := m.judge(a, samples, paused, nextSize(list, now), t.inst.Server)
	switch {
	case state == database.TargetPaused && !paused:
		m.cancelSnapshot(d.ID, errDiskFull)
		if err := func() error {
			defer m.snaps.lockSetup(d.ID)()
			return m.driver.PauseArchiving(ctx, n, t.spec, t.in)
		}(); err != nil {
			return false, err
		}
		logger.Warn(fmt.Sprintf("Database %s: %s", d.Name, message))
		place.PausedAt = &now
	case state != database.TargetPaused && paused:
		if _, err := m.setUp(ctx, n, t, place); err != nil {
			return false, err // Still paused, tried again in a minute
		}
		resumed = true
		logger.Info(fmt.Sprintf("Database %s: archiving goes on", d.Name))
	}
	place.State, place.Message = state, message
	if g := lastGood(list); place.PausedAt != nil && state != database.TargetPaused && g != nil && g.StartedAt.After(*place.PausedAt) {
		place.PausedAt = nil
	}
	if place.PausedAt != nil {
		// Up to the pause, until there is a snapshot after it
		return resumed, m.saveTarget(place, nil)
	}
	to := archivedTo(a, now)
	return false, m.saveTarget(place, &to)
}

func (m *Manager) saveTarget(p *database.ManagedTarget, archivedTo *time.Time) error {
	return m.db.SetManagedTargetState(p.ID, p.State, p.Message, p.PausedAt, archivedTo)
}

// archivedTo is up to when everything is in the archive. A piece of the log
// is finished after a minute at most if there is anything in it, so with
// none waiting only what is newer than that can be missing.
func archivedTo(a *Archiving, now time.Time) time.Time {
	to := now.Add(-time.Minute)
	if a.Waiting > 0 {
		to = to.Add(-a.Behind)
	}
	return to.UTC()
}

func (m *Manager) see(id int64, a *Archiving, now time.Time) []sample {
	m.snaps.mu.Lock()
	defer m.snaps.mu.Unlock()
	s := m.snaps.seen[id]
	if s == nil {
		s = &seen{}
		m.snaps.seen[id] = s
	}
	s.Archiving, s.at = a, now
	if a.Waiting == 0 {
		s.samples = nil
	}
	s.samples = append(s.samples, sample{now, a.WaitingBytes})
	for now.Sub(s.samples[0].at) > rateMax {
		s.samples = s.samples[1:]
	}
	return append([]sample{}, s.samples...)
}

// lowOnRoom: archiving goes on until the disk has only its reserve left. The
// disk of the data counts when the log piles up there.
func (m *Manager) lowOnRoom(a *Archiving) bool {
	return a.Store.Free < m.reserve(a.Store.Total) || a.Waiting > 0 && a.Data.Free < m.reserve(a.Data.Total)
}

// judge is what an archive's state is, and why in a sentence.
func (m *Manager) judge(a *Archiving, samples []sample, paused bool, next int64, node string) (state, message string) {
	if paused {
		// With half as much again and the next snapshot, or it would be
		// paused again at once
		if a.Store.Free-next < m.reserve(a.Store.Total)*3/2 || a.Data.Free < m.reserve(a.Data.Total)*3/2 {
			return database.TargetPaused, m.pausedMessage(a, node)
		}
		return database.TargetOK, ""
	}
	if m.lowOnRoom(a) {
		return database.TargetPaused, m.pausedMessage(a, node)
	}
	if a.Waiting == 0 {
		return database.TargetOK, ""
	}
	why := ""
	if a.Error != "" {
		why = ": " + a.Error
	}
	first, last := samples[0], samples[len(samples)-1]
	over := last.at.Sub(first.at)
	if grown := last.waiting - first.waiting; over >= rateOver && grown > 0 {
		left := time.Duration(float64(a.Data.Free-m.reserve(a.Data.Total)) / float64(grown) * float64(over))
		if left < fillsIn {
			return database.TargetFilling, fmt.Sprintf("%s of its log wait on %s, and at this rate its disk is nearly full in %s%s",
				formatBytes(a.WaitingBytes), node, formatDuration(left), why)
		}
	}
	if a.Behind > behindFor {
		return database.TargetBehind, fmt.Sprintf("its log waits for %s already, %s of it%s", formatDuration(a.Behind), formatBytes(a.WaitingBytes), why)
	}
	return database.TargetOK, ""
}

func (m *Manager) pausedMessage(a *Archiving, node string) string {
	disk := a.Store
	if a.Data.Free < disk.Free {
		disk = a.Data
	}
	return fmt.Sprintf("the disk of %s has only %s free of %s", node, formatBytes(disk.Free), formatBytes(disk.Total))
}

func formatDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "less than a minute"
	case d < 2*time.Hour:
		return fmt.Sprintf("%d minutes", int(d.Minutes()))
	}
	return fmt.Sprintf("%d hours", int(d.Hours()))
}

// nextSize is about what the next snapshot takes.
func nextSize(all []database.ManagedSnapshot, now time.Time) int64 {
	if needsFull(all, now) {
		return lastSize(all, "full")
	}
	return lastSize(all, "incremental")
}

// lastDue is when a snapshot was last to be taken.
func lastDue(dailyAt string, now time.Time) time.Time {
	at, _ := time.Parse("15:04", dailyAt)
	now = now.UTC()
	due := time.Date(now.Year(), now.Month(), now.Day(), at.Hour(), at.Minute(), 0, 0, time.UTC)
	if due.After(now) {
		due = due.AddDate(0, 0, -1)
	}
	return due
}

// missing says whether there is no good one since the last was due.
func missing(all []database.ManagedSnapshot, due, created time.Time) bool {
	if due.Before(created) {
		return false
	}
	for _, s := range all {
		if s.Status == database.SnapshotOK && !s.StartedAt.Before(due) {
			return false
		}
	}
	return true
}

func snapshotDue(all []database.ManagedSnapshot, t *database.ManagedTarget, created, now time.Time) bool {
	// PausedAt stays until there is one after the pause
	if t.PausedAt == nil && !missing(all, lastDue(t.DailyAt, now), created) {
		return false
	}
	for _, s := range all {
		if s.Status == database.SnapshotFailed && s.FinishedAt != nil && now.Sub(*s.FinishedAt) < snapshotRetry {
			return false
		}
	}
	return true
}

// lastTry is the newest one that ended well or badly.
func lastTry(all []database.ManagedSnapshot) *database.ManagedSnapshot {
	for i := range all {
		if all[i].Status == database.SnapshotOK || all[i].Status == database.SnapshotFailed {
			return &all[i]
		}
	}
	return nil
}

func lastGood(all []database.ManagedSnapshot) *database.ManagedSnapshot {
	for i := range all {
		if all[i].Status == database.SnapshotOK {
			return &all[i]
		}
	}
	return nil
}

// overdue: the last one that was due is missing for too long. A database
// that started a moment ago first gets the time to take it.
func overdue(d *database.ManagedDatabase, t *database.ManagedTarget, all []database.ManagedSnapshot, now time.Time) bool {
	for _, s := range all {
		if s.Status == database.SnapshotRunning {
			return false
		}
	}
	due := lastDue(t.DailyAt, now)
	return d.State == database.ManagedRunning && t.State != database.TargetPaused && missing(all, due, d.CreatedAt) && now.Sub(due) > snapshotLate && now.Sub(d.UpdatedAt) > snapshotLate
}

// snapshotAlerts opens and resolves the alerts, from what is stored: so a
// restart neither misses nor repeats one.
func (m *Manager) snapshotAlerts(all []database.ManagedDatabase, now time.Time) error {
	keepSnapshot, keepArchive := []string{}, []string{}
	for i := range all {
		d := &all[i]
		if d.Primary() == nil || !usable(d) {
			continue
		}
		t, err := m.db.EnsureManagedTarget(d.ID, database.TargetNode)
		if err != nil {
			return err
		}
		list, err := m.db.ListManagedSnapshots(d.ID)
		if err != nil {
			return err
		}
		if severity, message := snapshotAlert(d, t, list, now); message != "" {
			keepSnapshot = append(keepSnapshot, d.Name)
			if err := m.db.OpenAlert(database.AlertDatabaseSnapshot, d.Name, severity, message); err != nil {
				return err
			}
		}
		if severity, message := archiveAlert(d, t); message != "" {
			keepArchive = append(keepArchive, d.Name)
			if err := m.db.OpenAlert(database.AlertDatabaseArchive, d.Name, severity, message); err != nil {
				return err
			}
		}
	}
	return errors.Join(m.db.ResolveAlerts(database.AlertDatabaseSnapshot, keepSnapshot),
		m.db.ResolveAlerts(database.AlertDatabaseArchive, keepArchive))
}

func snapshotAlert(d *database.ManagedDatabase, t *database.ManagedTarget, all []database.ManagedSnapshot, now time.Time) (severity, message string) {
	good := "It has no good one"
	if g := lastGood(all); g != nil {
		good = "The last good one is from " + g.StartedAt.UTC().Format("2006-01-02 15:04 MST")
	}
	last := lastTry(all)
	switch {
	case last != nil && last.Status == database.SnapshotFailed:
		return database.AlertWarning, fmt.Sprintf("The snapshot of the database %s failed: %s. %s", d.Name, last.Message, good)
	case last != nil && last.Message == damaged:
		return database.AlertCritical, fmt.Sprintf("The last snapshot of the database %s says that %s. An older one may still be whole", d.Name, damaged)
	case overdue(d, t, all, now):
		return database.AlertWarning, fmt.Sprintf("The snapshot of the database %s is overdue since %s. %s", d.Name,
			lastDue(t.DailyAt, now).Format("2006-01-02 15:04 MST"), good)
	}
	return "", ""
}

func archiveAlert(d *database.ManagedDatabase, t *database.ManagedTarget) (severity, message string) {
	switch t.State {
	case database.TargetFailing:
		return database.AlertWarning, fmt.Sprintf("Snapshots of the database %s couldn't be set up: %s", d.Name, t.Message)
	case database.TargetBehind:
		return database.AlertWarning, fmt.Sprintf("The database %s can't be restored to its newest state: %s", d.Name, t.Message)
	case database.TargetFilling:
		return database.AlertCritical, fmt.Sprintf("The database %s doesn't get its log archived: %s", d.Name, t.Message)
	case database.TargetPaused:
		return database.AlertCritical, fmt.Sprintf("Snapshots of the database %s are paused so that it keeps running: %s. They go on by themselves once there is room", d.Name, t.Message)
	}
	return "", ""
}

// TargetStatus is a place snapshots are kept in, and what can be restored
// from it.
type TargetStatus struct {
	database.ManagedTarget
	// Any moment between them can be restored, but for the gaps
	From *time.Time            `json:"from,omitempty"`
	To   *time.Time            `json:"to,omitempty"`
	Gaps []database.ManagedGap `json:"gaps"`
	// When the next one is due
	NextAt time.Time `json:"next_at"`
	// What of the log waits to be archived, as last seen
	WaitingBytes int64 `json:"waiting_bytes"`
	// The disk they are on, as last seen; 0 before that
	DiskFree  int64 `json:"disk_free_bytes"`
	DiskTotal int64 `json:"disk_bytes"`
}

// SnapshotSummary is how a database's snapshots are.
type SnapshotSummary struct {
	Targets []TargetStatus `json:"targets"`
	// The newest that can be restored
	Last *database.ManagedSnapshot `json:"last,omitempty"`
	// The newest try, when it failed
	Failed  *database.ManagedSnapshot `json:"failed,omitempty"`
	Running *database.ManagedSnapshot `json:"running,omitempty"`
	Overdue bool                      `json:"overdue"`
}

// Snapshots returns a database's snapshots, newest first, and how they are.
// It asks nothing of the node.
func (m *Manager) Snapshots(d *database.ManagedDatabase, now time.Time) (*SnapshotSummary, []database.ManagedSnapshot, error) {
	place, err := m.db.EnsureManagedTarget(d.ID, database.TargetNode)
	if err != nil {
		return nil, nil, err
	}
	list, err := m.db.ListManagedSnapshots(d.ID)
	if err != nil {
		return nil, nil, err
	}
	gaps, err := m.db.ListManagedGaps(place.ID)
	if err != nil {
		return nil, nil, err
	}
	t := TargetStatus{ManagedTarget: *place, Gaps: gaps, NextAt: lastDue(place.DailyAt, now).AddDate(0, 0, 1)}
	m.snaps.mu.Lock()
	if s := m.snaps.seen[d.ID]; s != nil {
		t.WaitingBytes, t.DiskFree, t.DiskTotal = s.WaitingBytes, s.Store.Free, s.Store.Total
	}
	m.snaps.mu.Unlock()
	for i := range list {
		if s := &list[i]; s.Status == database.SnapshotOK && s.FinishedAt != nil && (t.From == nil || s.FinishedAt.Before(*t.From)) {
			t.From = s.FinishedAt
		}
	}
	if t.From != nil {
		t.To = place.ArchivedTo
		if last := lastGood(list); last.FinishedAt != nil && (t.To == nil || t.To.Before(*last.FinishedAt)) {
			t.To = last.FinishedAt
		}
	}
	sum := &SnapshotSummary{Targets: []TargetStatus{t}, Last: lastGood(list), Overdue: overdue(d, place, list, now)}
	if last := lastTry(list); last != nil && last.Status == database.SnapshotFailed {
		sum.Failed = last
	}
	for i := range list {
		if list[i].Status == database.SnapshotRunning {
			sum.Running = &list[i]
		}
	}
	return sum, list, nil
}
