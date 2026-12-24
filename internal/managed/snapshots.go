package managed

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/version"
	"github.com/docker/docker/api/types/container"
)

// Snapshots run beside operations and aren't ones themselves: one that takes
// an hour must not keep an app from being linked. What stops or replaces the
// database's container cancels them (job.stop).

const (
	snapshotTimeout = 24 * time.Hour
	// A full one each week, less some hours: they aren't taken to the minute
	fullEvery = 7*24*time.Hour - 12*time.Hour
	// A scheduled one that failed is tried again
	snapshotRetry = time.Hour
	// One that is this late is worth an alert
	snapshotLate = 2 * time.Hour

	minKeepDays, maxKeepDays = 1, 365
)

// toolsImage has the tools for snapshots: the one that goes with this build,
// or latest for a development build.
func toolsImage() string {
	if image := os.Getenv("DOCKTRINE_DBTOOLS_IMAGE"); image != "" {
		return image
	}
	tag := "latest"
	if version.IsRelease() {
		tag = version.Version
	}
	return "ghcr.io/zeptile/docktrine-dbtools:" + tag
}

// installTools puts the tools in the node's volume for them, or replaces
// those of another version.
func (n *node) installTools(ctx context.Context) error {
	if err := n.ensureTools(ctx); err != nil {
		return err
	}
	image := toolsImage()
	if err := deploy.EnsureImage(ctx, n.cli, image); err != nil {
		return fmt.Errorf("getting the tools for snapshots: %w", err)
	}
	created, err := n.cli.ContainerCreate(ctx,
		&container.Config{Image: image, User: "root", Labels: map[string]string{deploy.LabelRole: roleHelper, labelSnapshot: "true"}},
		&container.HostConfig{Binds: []string{toolsVolume + ":/opt/docktrine"}, NetworkMode: "none"}, nil, nil, "")
	if err != nil {
		return fmt.Errorf("installing the tools for snapshots: %w", err)
	}
	defer n.remove(created.ID)
	wait, errs := n.cli.ContainerWait(ctx, created.ID, container.WaitConditionNextExit)
	if err := n.cli.ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
		return fmt.Errorf("installing the tools for snapshots: %w", err)
	}
	select {
	case res := <-wait:
		if res.StatusCode != 0 {
			out, _ := n.logs(ctx, created.ID, "5")
			return fmt.Errorf("installing the tools for snapshots: %w", failure(out, int(res.StatusCode)))
		}
		return nil
	case err := <-errs:
		return fmt.Errorf("installing the tools for snapshots: %w", err)
	}
}

// snapshotJobs are the snapshots this process takes.
type snapshotJobs struct {
	mu sync.Mutex
	// By the database's ID
	running map[int64]*snapshotJob
	// One at a time per node, by its name
	nodes map[string]chan struct{}
	// One thing at a time sets up or pauses a database's archiving
	setup map[int64]*sync.Mutex
	// What the watch saw last, by the database's ID
	seen map[int64]*seen
	// When to look again whether a node has this build's tools
	tools map[string]time.Time
}

type snapshotJob struct {
	cancel context.CancelCauseFunc
	done   chan struct{}
}

func newSnapshotJobs() *snapshotJobs {
	return &snapshotJobs{running: map[int64]*snapshotJob{}, nodes: map[string]chan struct{}{}, setup: map[int64]*sync.Mutex{}, seen: map[int64]*seen{},
		tools: map[string]time.Time{}}
}

func (s *snapshotJobs) node(name string) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nodes[name] == nil {
		s.nodes[name] = make(chan struct{}, 1)
	}
	return s.nodes[name]
}

func (s *snapshotJobs) toolsDue(node string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Now().After(s.tools[node])
}

func (s *snapshotJobs) toolsChecked(node string, again time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tools[node] = time.Now().Add(again)
}

func (s *snapshotJobs) lockSetup(id int64) (unlock func()) {
	s.mu.Lock()
	if s.setup[id] == nil {
		s.setup[id] = &sync.Mutex{}
	}
	l := s.setup[id]
	s.mu.Unlock()
	l.Lock()
	return l.Unlock
}

var (
	errCancelled = errors.New("the database was stopped meanwhile")
	errDiskFull  = errors.New("the disk is nearly full, so it was given up")
)

// Snapshot takes one in the background, on demand.
func (m *Manager) Snapshot(d *database.ManagedDatabase, note, by string) (*database.ManagedSnapshot, error) {
	note = strings.TrimSpace(note)
	if len([]rune(note)) > 200 || strings.ContainsAny(note, "\n\r") {
		return nil, &InvalidError{errors.New("the note can have 200 characters at most, on one line")}
	}
	t, err := m.db.EnsureManagedTarget(d.ID, database.TargetNode)
	if err != nil {
		return nil, err
	}
	if t.State == database.TargetPaused {
		return nil, fmt.Errorf("%w: archiving is paused, since the disk of its node is nearly full", database.ErrDatabaseState)
	}
	// New settings may stop it for a moment, while it counts as running
	if ops, err := m.db.ListManagedOperations(d.ID, 1); err != nil {
		return nil, err
	} else if len(ops) > 0 && ops[0].FinishedAt == nil && ops[0].Kind == database.OperationConfigure {
		return nil, database.ErrDatabaseBusy
	}
	s, err := m.db.BeginManagedSnapshot(t, database.SnapshotManual, note, by)
	if err != nil {
		return nil, err
	}
	answer := *s
	m.startSnapshot(d.ID, s)
	return &answer, nil
}

func (m *Manager) startSnapshot(databaseID int64, s *database.ManagedSnapshot) {
	m.snaps.mu.Lock()
	defer m.snaps.mu.Unlock()
	if m.snaps.running[databaseID] != nil {
		return
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	job := &snapshotJob{cancel: cancel, done: make(chan struct{})}
	m.snaps.running[databaseID] = job
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer func() {
			m.snaps.mu.Lock()
			delete(m.snaps.running, databaseID)
			m.snaps.mu.Unlock()
			cancel(nil)
			close(job.done)
		}()
		m.runSnapshot(ctx, cancel, databaseID, s)
	}()
}

// cancelSnapshot ends one that is being taken, and waits until its helper
// is gone: it has the database's volumes.
func (m *Manager) cancelSnapshot(databaseID int64, why error) {
	m.snaps.mu.Lock()
	job := m.snaps.running[databaseID]
	m.snaps.mu.Unlock()
	if job != nil {
		job.cancel(why)
		<-job.done
	}
}

func (m *Manager) runSnapshot(ctx context.Context, cancel context.CancelCauseFunc, databaseID int64, s *database.ManagedSnapshot) {
	err := m.takeSnapshot(ctx, cancel, databaseID, s)
	if errors.Is(err, errKilled) {
		return
	}
	now := time.Now().UTC()
	switch {
	case err == nil:
		s.Status = database.SnapshotOK
	case errors.Is(err, errCancelled):
		s.Status, s.Message, s.FinishedAt = database.SnapshotCancelled, err.Error(), &now
	default:
		s.Status, s.Message, s.FinishedAt = database.SnapshotFailed, err.Error(), &now
		logger.Error(err, fmt.Sprintf("Taking a snapshot of database %d failed", databaseID))
	}
	if err := m.db.SaveManagedSnapshot(s); err != nil {
		// Its row stays running, and the watch takes it up again
		logger.Error(err, "Failed to record a snapshot")
	}
}

func (m *Manager) takeSnapshot(ctx context.Context, cancel context.CancelCauseFunc, databaseID int64, s *database.ManagedSnapshot) error {
	ctx, stop := context.WithTimeout(ctx, snapshotTimeout)
	defer stop()
	d, err := m.db.GetManagedDatabaseByID(databaseID)
	if err != nil {
		return err
	}
	if d == nil || d.State != database.ManagedRunning {
		return errCancelled
	}
	t := targetOf(d, d.Primary())
	place, err := m.db.EnsureManagedTarget(d.ID, database.TargetNode)
	if err != nil {
		return err
	}

	if place.State == database.TargetPaused {
		return errDiskFull
	}
	slot := m.snaps.node(t.inst.Server)
	select {
	case slot <- struct{}{}:
		defer func() { <-slot }()
	case <-ctx.Done():
		return context.Cause(ctx)
	}
	n, err := m.node(t.inst.Server)
	if err != nil {
		return err
	}
	defer n.Close()
	// One a restart of Docktrine left going. Its work isn't lost
	if err := n.removeSnapshotHelpers(ctx, d.Stanza); err != nil {
		return cause(ctx, err)
	}
	if m.beforeSnapshot != nil {
		if err := m.beforeSnapshot(s); err != nil {
			return err
		}
	}
	a, err := m.setUp(ctx, n, t, place)
	if err != nil {
		return cause(ctx, err)
	}

	all, err := m.db.ListManagedSnapshots(d.ID)
	if err != nil {
		return err
	}
	full := needsFull(all, time.Now())
	s.Type = "incremental"
	if full {
		s.Type = "full"
	}
	if err := m.db.SaveManagedSnapshot(s); err != nil {
		return err
	}
	needs := lastSize(all, s.Type)
	if needs == 0 && full {
		// Compressed it takes less, how much less nobody knows yet
		if h, err := m.driver.Health(ctx, n, t.in); err == nil {
			needs = h.SizeBytes / 4
		}
	}
	if reserve := m.reserve(a.Store.Total); a.Store.Free-needs < reserve {
		return fmt.Errorf("not enough room on %s: it takes about %s, %s are free and %s stay free for the database",
			t.inst.Server, formatBytes(needs), formatBytes(a.Store.Free), formatBytes(reserve))
	}

	done := make(chan struct{})
	guarded := make(chan struct{})
	go func() {
		defer close(guarded)
		m.guardDisk(ctx, cancel, done, n, t, place.KeepDays)
	}()
	err = m.driver.Snapshot(ctx, n, t.spec, t.in, full)
	close(done)
	<-guarded
	if err != nil {
		return cause(ctx, err)
	}
	inv, err := m.driver.Inventory(ctx, n, t.spec, t.in)
	if err != nil {
		return cause(ctx, fmt.Errorf("it was taken, but reading it back failed: %w", err))
	}
	if len(inv.Snapshots) == 0 {
		return errors.New("it was taken, but it isn't there")
	}
	newest := inv.Snapshots[0]
	for _, x := range inv.Snapshots {
		if x.Stop.After(newest.Stop) {
			newest = x
		}
	}
	record := stored(newest)
	s.Label, s.Type, s.Message, s.SizeBytes, s.DataBytes = record.Label, record.Type, record.Message, record.SizeBytes, record.DataBytes
	s.WALStart, s.FinishedAt, s.Status = record.WALStart, record.FinishedAt, database.SnapshotOK
	if err := m.db.SaveManagedSnapshot(s); err != nil {
		return err
	}
	return m.sync(place, inv)
}

// cause is why ctx ended, if that is why err happened.
func cause(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return err
}

// guardDisk gives a snapshot up that would fill the disk.
func (m *Manager) guardDisk(ctx context.Context, cancel context.CancelCauseFunc, done <-chan struct{}, n *node, t target, keepDays int) {
	tick := time.NewTicker(m.guardEvery)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		attempt, stop := context.WithTimeout(ctx, 30*time.Second)
		a, err := m.driver.Archiving(attempt, n, t.spec, t.in, keepDays)
		stop()
		if err == nil && a.Store.Free < m.reserve(a.Store.Total) {
			cancel(errDiskFull)
			return
		}
	}
}

func stored(x StoredSnapshot) database.ManagedSnapshot {
	s := database.ManagedSnapshot{Label: x.Label, Type: "incremental", SizeBytes: x.SizeBytes, DataBytes: x.DataBytes,
		WALStart: x.WALStart, StartedAt: x.Start, FinishedAt: &x.Stop, Status: database.SnapshotOK}
	if x.Full {
		s.Type = "full"
	}
	if x.Damaged {
		s.Message = damaged
	}
	return s
}

const damaged = "damaged pages were found in the database's data"

func (m *Manager) sync(place *database.ManagedTarget, inv *Inventory) error {
	found, gaps := []database.ManagedSnapshot{}, []database.ManagedGap{}
	for _, x := range inv.Snapshots {
		found = append(found, stored(x))
	}
	for _, g := range inv.Gaps {
		gaps = append(gaps, database.ManagedGap{From: g.From, To: g.To})
	}
	return m.db.SyncManagedTarget(place, found, gaps, inv.UsedBytes, time.Now().AddDate(0, 0, -place.KeepDays))
}

// setUp makes sure that the log is archived, and says how that goes.
func (m *Manager) setUp(ctx context.Context, n *node, t target, place *database.ManagedTarget) (*Archiving, error) {
	defer m.snaps.lockSetup(t.db.ID)()
	// What stops the database waits for the lock. After that its volumes may
	// be gone, and a helper would make new ones
	if d, err := m.db.GetManagedDatabaseByID(t.db.ID); err != nil {
		return nil, err
	} else if d == nil || d.State != database.ManagedRunning {
		return nil, errCancelled
	}
	a, err := m.driver.Archiving(ctx, n, t.spec, t.in, place.KeepDays)
	if err != nil {
		return nil, err
	}
	if a.Outdated {
		return nil, errors.New("its container is from before there were snapshots. Destroy it, which keeps its data, and start it: that makes a new one")
	}
	if m.snaps.toolsDue(t.inst.Server) || !a.On {
		// Also once after an update of Docktrine, for its version of them
		err := n.installTools(ctx)
		switch {
		case err == nil:
			m.snaps.toolsChecked(t.inst.Server, 24*time.Hour)
		case !a.On:
			return nil, err
		default:
			logger.Error(err, "The tools for snapshots on "+t.inst.Server+" stay as they are")
			m.snaps.toolsChecked(t.inst.Server, time.Hour)
		}
	}
	if a.On {
		return a, nil
	}
	if err := m.driver.SetUpSnapshots(ctx, n, t.spec, t.in, place.KeepDays); err != nil {
		return nil, err
	}
	if a, err = m.driver.Archiving(ctx, n, t.spec, t.in, place.KeepDays); err == nil && !a.On {
		err = errors.New("archiving was turned on, but isn't")
	}
	return a, err
}

// needsFull says whether the next snapshot has to be a full one.
func needsFull(all []database.ManagedSnapshot, now time.Time) bool {
	for _, s := range all {
		if s.Status == database.SnapshotOK && s.Type == "full" {
			return now.Sub(s.StartedAt) >= fullEvery
		}
	}
	return true
}

// lastSize is what the last one of a type took, or 0.
func lastSize(all []database.ManagedSnapshot, kind string) int64 {
	for _, s := range all {
		if s.Status == database.SnapshotOK && s.Type == kind {
			return s.SizeBytes
		}
	}
	return 0
}

// SnapshotSchedule is what can be changed about a target.
type SnapshotSchedule struct {
	KeepDays int `json:"keep_days"`
	// HH:MM, UTC
	DailyAt string `json:"daily_at"`
}

// SetSnapshots changes how long snapshots are kept and when one is taken.
// What is left out stays.
func (m *Manager) SetSnapshots(d *database.ManagedDatabase, req SnapshotSchedule) error {
	if !usable(d) {
		return fmt.Errorf("%w: it is %s", database.ErrDatabaseState, d.State)
	}
	t, err := m.db.EnsureManagedTarget(d.ID, database.TargetNode)
	if err != nil {
		return err
	}
	if req.KeepDays == 0 {
		req.KeepDays = t.KeepDays
	}
	if req.DailyAt == "" {
		req.DailyAt = t.DailyAt
	}
	if req.KeepDays < minKeepDays || req.KeepDays > maxKeepDays {
		return &InvalidError{fmt.Errorf("keep them between %d and %d days", minKeepDays, maxKeepDays)}
	}
	if at, err := time.Parse("15:04", req.DailyAt); err != nil || at.Format("15:04") != req.DailyAt {
		return &InvalidError{errors.New("the time of day has to be like 03:00, in UTC")}
	}
	if err := m.db.SetManagedTargetSchedule(t.ID, req.KeepDays, req.DailyAt); err != nil {
		return err
	}
	// Brings the node's config up to date, and takes one if the new time was
	// earlier today
	m.wg.Go(func() {
		if err := m.watchDatabase(context.Background(), d, time.Now()); err != nil {
			logger.Error(err, "Looking after the snapshots of "+d.Name)
		}
	})
	return nil
}

// usable: there is a server, running or not.
func usable(d *database.ManagedDatabase) bool {
	return d.State == database.ManagedRunning || d.State == database.ManagedStopped || d.State == database.ManagedStarting || d.State == database.ManagedStopping
}

func formatBytes(n int64) string {
	switch {
	case n < 1<<20:
		return "less than 1 MB"
	case n < 1<<30:
		return fmt.Sprintf("%.0f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
}
