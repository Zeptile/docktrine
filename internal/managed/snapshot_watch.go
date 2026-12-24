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
	defer m.snaps.lockWatch(d.ID)()
	// It may have waited, and another instance be the primary now
	d, err := m.db.GetManagedDatabaseByID(d.ID)
	if err != nil || d == nil {
		return err
	}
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
	} else if len(ops) > 0 && ops[0].FinishedAt == nil && ops[0].Kind != database.OperationImport {
		if ops[0].Kind == database.OperationRestore && besideStill(ops[0].Phase) || ops[0].Kind == database.OperationUpgrade && !upgradeBegan(ops[0].Phase) {
			// That can take hours, in which nothing happens to it
			return m.watchLog(ctx, d, now)
		}
		return nil // It may be away for a moment
	}
	node, s3, err := m.targets(d)
	if err != nil {
		return err
	}
	list, err := m.db.ListManagedSnapshots(d.ID)
	if err != nil {
		return err
	}
	if err := m.watchArchiving(ctx, d, node, s3, list, now); err != nil {
		return err
	}
	if len(running) > 0 {
		m.startSnapshot(d.ID, &running[0]) // unless it's being taken
	}
	for _, place := range []*database.ManagedTarget{node, s3} {
		// Without the node's archiving there is none for S3 either
		if place == nil || node.State == database.TargetPaused || place.Kind == database.TargetS3 && !place.Sends() ||
			!snapshotDue(only(list, place.Kind), place, d.CreatedAt, now) {
			continue
		}
		s, err := m.db.BeginManagedSnapshot(place, database.SnapshotScheduled, "", "")
		if errors.Is(err, database.ErrSnapshotRunning) || errors.Is(err, database.ErrDatabaseState) {
			continue
		}
		if err != nil {
			return err
		}
		m.startSnapshot(d.ID, s)
	}
	return nil
}

// watchLog looks after a database's log alone.
func (m *Manager) watchLog(ctx context.Context, d *database.ManagedDatabase, now time.Time) error {
	node, s3, err := m.targets(d)
	if err != nil {
		return err
	}
	list, err := m.db.ListManagedSnapshots(d.ID)
	if err != nil {
		return err
	}
	return m.watchArchiving(ctx, d, node, s3, list, now)
}

func (m *Manager) snapshotActive(databaseID int64) bool {
	m.snaps.mu.Lock()
	defer m.snaps.mu.Unlock()
	return m.snaps.running[databaseID] != nil
}

// watchArchiving looks at one database's log. It pauses or resumes a target,
// which makes a snapshot due there: nothing after the pause can be restored
// without one. It updates node and s3, which is nil without S3.
func (m *Manager) watchArchiving(ctx context.Context, d *database.ManagedDatabase, node, s3 *database.ManagedTarget,
	list []database.ManagedSnapshot, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, watchTimeout)
	defer cancel()
	t := targetOf(d, d.Primary())
	n, err := m.node(t.inst.Server)
	if err != nil {
		return nil // The node's own alert says so
	}
	defer n.Close()

	to, err := m.places(node, s3)
	if err != nil {
		// The node's copy goes on without it
		s3.State, s3.Message = database.TargetFailing, err.Error()
		if s3.PausedAt == nil {
			s3.PausedAt = &now
		}
		if err := m.saveTarget(s3, nil); err != nil {
			return err
		}
	}
	attempt, stop := context.WithTimeout(ctx, 30*time.Second)
	a, err := m.driver.Archiving(attempt, n, t.spec, t.in, to)
	stop()
	if err != nil {
		// It doesn't answer, which isn't about snapshots
		return nil
	}
	paused := node.State == database.TargetPaused
	if !paused && !m.lowOnRoom(a) && (!a.On || m.snaps.toolsDue(t.inst.Server)) {
		up, err := m.setUp(ctx, n, t, to)
		if errors.Is(err, errCancelled) {
			return nil
		}
		if err != nil {
			node.State, node.Message = database.TargetFailing, err.Error()
			return m.saveTarget(node, nil)
		}
		a = up
	}
	samples := m.see(d.ID, a, now)

	if s3 != nil && s3.Sends() && !paused {
		why, err := m.inTheWay(ctx, n, t, to.S3, a)
		if err != nil {
			return err
		}
		if why != "" {
			return m.pauseS3(ctx, n, t, node, s3, why, now)
		}
	}

	// The node's own copy
	view, own := *a, only(list, database.TargetNode)
	view.Backlog = a.Node
	state, message := m.judge(&view, samples, paused, nextSize(own, now), t.inst.Server)
	if s3 != nil && s3.State == database.TargetPaused && s3.PausedAt != nil && now.Sub(*s3.PausedAt) < drainFor &&
		state == database.TargetPaused && !paused && a.Store.Free > m.reserve(a.Store.Total)/2 && a.Data.Free > m.reserve(a.Data.Total)/2 {
		// The log that waited for S3 is about to go
		state, message = database.TargetOK, ""
	}
	switch {
	case state == database.TargetPaused && !paused:
		m.cancelSnapshot(d.ID, "", errDiskFull)
		if err := func() error {
			defer m.snaps.lockSetup(d.ID)()
			return m.driver.PauseArchiving(ctx, n, t.spec, t.in)
		}(); err != nil {
			return err
		}
		logger.Warn(fmt.Sprintf("Database %s: %s", d.Name, message))
		node.PausedAt = &now
		if s3 != nil && s3.Sends() {
			// The log it would send is thrown away too
			s3.State, s3.Message, s3.PausedAt = database.TargetPaused, message, &now
			if err := m.saveTarget(s3, nil); err != nil {
				return err
			}
		}
	case state != database.TargetPaused && paused:
		if _, err := m.setUp(ctx, n, t, to); err != nil {
			return err // Still paused, tried again in a minute
		}
		logger.Info(fmt.Sprintf("Database %s: archiving goes on", d.Name))
	}
	node.State, node.Message = state, message
	if err := m.saveArchived(node, own, &view, now); err != nil || s3 == nil || state == database.TargetPaused {
		return err
	}

	// S3
	if !s3.Sends() {
		return m.resumeS3(ctx, n, t, node, s3, a)
	}
	s3.State, s3.Message = m.late(a, samples, t.inst.Server)
	return m.saveArchived(s3, only(list, database.TargetS3), a, now)
}

// inTheWay says why the log can't wait for S3 any longer, if so: the disk is
// nearly full, or storage that hangs keeps the node's own copy waiting.
func (m *Manager) inTheWay(ctx context.Context, n *node, t target, s3 *S3, a *Archiving) (why string, err error) {
	if a.Waiting == 0 || a.Behind < min(2*time.Minute, m.behindFor) {
		return "", nil // The disk is full of something else
	}
	late := "its log waits for " + formatDuration(a.Behind) + " already"
	if a.Error != "" {
		late = a.Error
	}
	if m.lowOnRoom(a) {
		return fmt.Sprintf("%s, and %s", late, m.pausedMessage(a, t.inst.Server)), nil
	}
	if a.Node.Waiting == 0 || a.Node.Behind < m.behindFor {
		return "", nil
	}
	if err := m.joinS3(ctx, n, t, s3); errors.Is(err, errCancelled) || err == nil {
		return "", nil
	} else {
		return fmt.Sprintf("%s, and that held up the node's own copy", err), nil
	}
}

// pauseS3 takes S3 out of the way of the log, which goes on to the node.
func (m *Manager) pauseS3(ctx context.Context, n *node, t target, node, s3 *database.ManagedTarget, why string, now time.Time) error {
	m.cancelSnapshot(t.db.ID, database.TargetS3, fmt.Errorf("%w paused", errS3Gone))
	if err := func() error {
		unlock, err := m.whileRunning(t.db.ID)
		if err != nil {
			return err
		}
		defer unlock()
		return m.driver.SetUpSnapshots(ctx, n, t.spec, t.in, Places{KeepDays: node.KeepDays})
	}(); err != nil {
		if errors.Is(err, errCancelled) {
			return nil
		}
		return err
	}
	logger.Warn(fmt.Sprintf("Database %s: snapshots to S3 are paused: %s", t.db.Name, why))
	s3.State, s3.Message, s3.PausedAt = database.TargetPaused, why, &now
	return m.saveTarget(s3, nil)
}

// resumeS3 sends to S3 if it answers: the first time, or after a pause once
// there is room for its log to wait again.
func (m *Manager) resumeS3(ctx context.Context, n *node, t target, node, s3 *database.ManagedTarget, a *Archiving) error {
	if s3.Unconfirmed {
		return nil
	}
	if s3.State == database.TargetPaused && a.Data.Free < m.reserve(a.Data.Total)*3/2 {
		s3.Message = m.pausedMessage(a, t.inst.Server)
		return m.saveTarget(s3, nil)
	}
	keys, err := m.openS3(s3)
	if err == nil {
		err = m.joinS3(ctx, n, t, keys)
	}
	if err == nil {
		_, err = m.setUp(ctx, n, t, Places{KeepDays: node.KeepDays, S3: keys})
	}
	if errors.Is(err, errCancelled) {
		return nil
	}
	if err != nil {
		if s3.Message = err.Error(); s3.State != database.TargetPaused {
			s3.State = database.TargetFailing
		}
		return m.saveTarget(s3, nil)
	}
	logger.Info(fmt.Sprintf("Database %s: its log goes to S3", t.db.Name))
	s3.State, s3.Message = database.TargetOK, ""
	return m.saveTarget(s3, nil)
}

// saveArchived saves a target with up to when its log is in it. PausedAt
// stays until there is a snapshot after the pause.
func (m *Manager) saveArchived(p *database.ManagedTarget, own []database.ManagedSnapshot, a *Archiving, now time.Time) error {
	if g := lastGood(own); p.PausedAt != nil && p.State != database.TargetPaused && g != nil && g.StartedAt.After(*p.PausedAt) {
		p.PausedAt = nil
	}
	if p.PausedAt != nil {
		// Up to the pause, until then
		return m.saveTarget(p, nil)
	}
	to := archivedTo(a, now)
	return m.saveTarget(p, &to)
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
	// The reason is gone while it's tried again, not the problem
	if last := s.Archiving; last != nil && a.Waiting > 0 && a.Error == "" {
		a.Error = last.Error
	}
	if last := s.Archiving; last != nil && a.Node.Waiting > 0 && a.Node.Error == "" {
		a.Node.Error = last.Node.Error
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
	return m.late(a, samples, node)
}

// late says whether the log waits for too long, and why.
func (m *Manager) late(a *Archiving, samples []sample, node string) (state, message string) {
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
	if a.Behind > m.behindFor {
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
	// The first in S3 doesn't wait for the night: someone has just asked for
	// it. PausedAt stays until there is one after the pause
	if first := t.Kind == database.TargetS3 && lastGood(all) == nil; !first && t.PausedAt == nil && !missing(all, lastDue(t.DailyAt, now), created) {
		return false
	}
	for _, s := range all {
		if s.Status == database.SnapshotFailed && s.FinishedAt != nil && now.Sub(*s.FinishedAt) < snapshotRetry &&
			// The pause may be what ended it
			(t.PausedAt == nil || s.FinishedAt.After(t.PausedAt.Add(time.Minute))) {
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
		node, s3, err := m.targets(d)
		if err != nil {
			return err
		}
		list, err := m.db.ListManagedSnapshots(d.ID)
		if err != nil {
			return err
		}
		// One alert for each kind, with both places in it if need be
		var snapshot, archive alert
		for _, t := range []*database.ManagedTarget{node, s3} {
			if t == nil {
				continue
			}
			snapshot.add(snapshotAlert(d, t, only(list, t.Kind), now))
			archive.add(archiveAlert(d, t))
		}
		if snapshot.message != "" {
			keepSnapshot = append(keepSnapshot, d.Name)
			if err := m.db.OpenAlert(database.AlertDatabaseSnapshot, d.Name, snapshot.severity, snapshot.message); err != nil {
				return err
			}
		}
		if archive.message != "" {
			keepArchive = append(keepArchive, d.Name)
			if err := m.db.OpenAlert(database.AlertDatabaseArchive, d.Name, archive.severity, archive.message); err != nil {
				return err
			}
		}
	}
	return errors.Join(m.db.ResolveAlerts(database.AlertDatabaseSnapshot, keepSnapshot),
		m.db.ResolveAlerts(database.AlertDatabaseArchive, keepArchive))
}

type alert struct{ severity, message string }

func (a *alert) add(severity, message string) {
	if message == "" {
		return
	}
	if a.message != "" {
		message = a.message + ". " + message
	}
	if a.severity == database.AlertCritical {
		severity = a.severity
	}
	a.severity, a.message = severity, message
}

func snapshotAlert(d *database.ManagedDatabase, t *database.ManagedTarget, all []database.ManagedSnapshot, now time.Time) (severity, message string) {
	good := "It has no good one"
	if g := lastGood(all); g != nil {
		good = "The last good one is from " + g.StartedAt.UTC().Format("2006-01-02 15:04 MST")
	}
	of := "The snapshot of the database " + d.Name
	if t.Kind == database.TargetS3 {
		if !t.Sends() {
			return "", "" // The other alert says why there is none
		}
		of += " in S3"
	}
	last := lastTry(all)
	switch {
	case last != nil && last.Status == database.SnapshotFailed:
		return database.AlertWarning, fmt.Sprintf("%s failed: %s. %s", of, last.Message, good)
	case last != nil && last.Message == damaged:
		return database.AlertCritical, fmt.Sprintf("The last snapshot of the database %s says that %s. An older one may still be whole", d.Name, damaged)
	case overdue(d, t, all, now):
		return database.AlertWarning, fmt.Sprintf("%s is overdue since %s. %s", of,
			lastDue(t.DailyAt, now).Format("2006-01-02 15:04 MST"), good)
	}
	return "", ""
}

func archiveAlert(d *database.ManagedDatabase, t *database.ManagedTarget) (severity, message string) {
	if t.Kind == database.TargetS3 {
		switch t.State {
		case database.TargetFailing:
			return database.AlertWarning, fmt.Sprintf("Snapshots of the database %s can't be sent to S3: %s", d.Name, t.Message)
		case database.TargetBehind:
			return database.AlertWarning, fmt.Sprintf("The newest changes of the database %s aren't in S3, and are lost if its node is: %s", d.Name, t.Message)
		case database.TargetFilling:
			return database.AlertCritical, fmt.Sprintf("The database %s doesn't get its log to S3: %s. Then S3 is paused", d.Name, t.Message)
		case database.TargetPaused:
			return database.AlertCritical, fmt.Sprintf("Snapshots of the database %s to S3 are paused: %s. They go on by themselves, and what is written until then can't be restored from S3", d.Name, t.Message)
		}
		return "", ""
	}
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
	node, s3, err := m.targets(d)
	if err != nil {
		return nil, nil, err
	}
	list, err := m.db.ListManagedSnapshots(d.ID)
	if err != nil {
		return nil, nil, err
	}
	sum := &SnapshotSummary{Targets: []TargetStatus{}, Last: lastGood(list)}
	for _, place := range []*database.ManagedTarget{node, s3} {
		if place == nil {
			continue
		}
		own := only(list, place.Kind)
		t, err := m.targetStatus(d, place, own, now)
		if err != nil {
			return nil, nil, err
		}
		sum.Targets = append(sum.Targets, *t)
		if place.Kind == database.TargetS3 && !place.Sends() {
			continue // Its state says it
		}
		if last := lastTry(own); last != nil && last.Status == database.SnapshotFailed && sum.Failed == nil {
			sum.Failed = last
		}
		sum.Overdue = sum.Overdue || overdue(d, place, own, now)
	}
	// The oldest first: that's the one being taken
	for i := range list {
		if list[i].Status == database.SnapshotRunning {
			sum.Running = &list[i]
		}
	}
	return sum, list, nil
}

func (m *Manager) targetStatus(d *database.ManagedDatabase, place *database.ManagedTarget, own []database.ManagedSnapshot, now time.Time) (*TargetStatus, error) {
	gaps, err := m.db.ListManagedGaps(place.ID)
	if err != nil {
		return nil, err
	}
	t := &TargetStatus{ManagedTarget: *place, Gaps: gaps, NextAt: lastDue(place.DailyAt, now).AddDate(0, 0, 1)}
	m.snaps.mu.Lock()
	if s := m.snaps.seen[d.ID]; s != nil {
		if place.Kind == database.TargetNode {
			t.WaitingBytes, t.DiskFree, t.DiskTotal = s.Node.WaitingBytes, s.Store.Free, s.Store.Total
		} else if place.Sends() {
			t.WaitingBytes = s.WaitingBytes
		}
	}
	m.snaps.mu.Unlock()
	for i := range own {
		if s := &own[i]; s.Status == database.SnapshotOK && s.FinishedAt != nil && (t.From == nil || s.FinishedAt.Before(*t.From)) {
			t.From = s.FinishedAt
		}
	}
	if t.From != nil {
		t.To = place.ArchivedTo
		if last := lastGood(own); last.FinishedAt != nil && (t.To == nil || t.To.Before(*last.FinishedAt)) {
			t.To = last.FinishedAt
		}
	}
	return t, nil
}
