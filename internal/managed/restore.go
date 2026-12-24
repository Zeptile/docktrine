package managed

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
)

// Restoring (docs/roadmap/managed-databases.md#restore): into a new database,
// which is a create that begins with data, or in place. There a second
// instance is restored beside the primary and takes its place once it's
// checked. The one from before is kept until someone confirms.

// A large database takes hours to fetch and to look through
const restoreTimeout = 24 * time.Hour

// RestoreRequest is a moment, and where to bring it back.
type RestoreRequest struct {
	// Either a time, or the ID of a snapshot, for how it was when that ended
	Time     *time.Time `json:"time,omitempty"`
	Snapshot int64      `json:"snapshot,omitempty"`
	// node or s3; the first that has it, if empty
	From string `json:"from,omitempty"`
	// The database itself goes back, instead of a new one that begins there
	InPlace bool `json:"in_place,omitempty"`
	// Of the new one. The node and size are the first one's, if left out
	Name     string  `json:"name,omitempty"`
	Node     string  `json:"node,omitempty"`
	MemoryMB int     `json:"memory_mb,omitempty"`
	CPUs     float64 `json:"cpus,omitempty"`
}

// RestorePlan is what a restore would do.
type RestorePlan struct {
	Checks []deploy.Check `json:"checks"`
	// The moment it goes back to, and where that is kept
	Moment time.Time `json:"moment"`
	From   string    `json:"from"`
	Node   string    `json:"node"`
	// The linked apps, which go to the restored data in place
	Apps []string `json:"apps"`

	point  *database.RestorePoint
	create CreateRequest
}

func utc(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05 MST") }

// restorePoint finds the snapshot to begin with for a request.
func (m *Manager) restorePoint(d *database.ManagedDatabase, req *RestoreRequest, now time.Time) (*database.RestorePoint, *database.ManagedSnapshot, error) {
	if (req.Time == nil) == (req.Snapshot == 0) {
		return nil, nil, invalid("give either a time or a snapshot to go back to")
	}
	if req.From != "" && req.From != database.TargetNode && req.From != database.TargetS3 {
		return nil, nil, invalid("snapshots are kept on the node or in s3, not in %q", req.From)
	}
	sum, list, err := m.Snapshots(d, now)
	if err != nil {
		return nil, nil, err
	}
	p := &database.RestorePoint{DatabaseID: d.ID, Database: d.Name}
	if req.Snapshot != 0 {
		for i := range list {
			s := &list[i]
			if s.ID != req.Snapshot {
				continue
			}
			if s.Status != database.SnapshotOK || s.FinishedAt == nil || s.Label == "" {
				return nil, nil, invalid("that snapshot is %s: there is nothing to restore from it", s.Status)
			}
			if req.From != "" && req.From != s.Target {
				return nil, nil, invalid("that snapshot isn't in %s", req.From)
			}
			p.Target, p.Moment, p.Snapshot, p.Exact = s.Target, s.FinishedAt.UTC(), s.Label, true
			return p, s, nil
		}
		return nil, nil, invalid("there is no such snapshot of %s", d.Name)
	}
	at := req.Time.UTC()
	if at.After(now) {
		return nil, nil, invalid("%s hasn't come yet", utc(at))
	}
	for i := range sum.Targets {
		t := &sum.Targets[i]
		if req.From != "" && req.From != t.Kind || !restores(t, at) {
			continue
		}
		p.Target, p.Moment = t.Kind, at
		s := startsWith(t, only(list, t.Kind), at)
		if s == nil {
			continue
		}
		p.Snapshot = s.Label
		// Its end is only known to the second
		p.Exact = at.Before(s.FinishedAt.Add(time.Second))
		return p, s, nil
	}
	return nil, nil, noMoment(sum.Targets, req.From, at, now)
}

// restores says whether a place has a moment.
func restores(t *TargetStatus, at time.Time) bool {
	if t.From == nil || t.To == nil || at.Before(*t.From) || at.After(*t.To) {
		return false
	}
	return !slices.ContainsFunc(t.Gaps, func(g database.ManagedGap) bool {
		return at.After(g.From) && (g.To == nil || at.Before(*g.To))
	})
}

// startsWith is the newest snapshot that had ended by then. One that ended
// within that second is taken if there is no way there from an earlier one.
func startsWith(t *TargetStatus, own []database.ManagedSnapshot, at time.Time) *database.ManagedSnapshot {
	var best, within *database.ManagedSnapshot
	for i := range own {
		s := &own[i]
		if s.Status != database.SnapshotOK || s.FinishedAt == nil || s.FinishedAt.After(at) {
			continue
		}
		if at.Before(s.FinishedAt.Add(time.Second)) {
			within = s
		} else if best == nil || s.FinishedAt.After(*best.FinishedAt) {
			best = s
		}
	}
	if within != nil && (best == nil || slices.ContainsFunc(t.Gaps, func(g database.ManagedGap) bool {
		return g.From.Before(at) && (g.To == nil || g.To.After(*best.FinishedAt))
	})) {
		return within
	}
	return best
}

// noMoment says why a time can't be restored, with the nearest that can.
func noMoment(targets []TargetStatus, from string, at, now time.Time) error {
	var before, after *time.Time
	for i := range targets {
		t := &targets[i]
		if from != "" && from != t.Kind || t.From == nil || t.To == nil {
			continue
		}
		edges := []time.Time{*t.From, *t.To}
		for _, g := range t.Gaps {
			edges = append(edges, g.From)
			if g.To != nil {
				edges = append(edges, *g.To)
			}
		}
		for _, e := range edges {
			if !restores(t, e) {
				continue
			}
			if e.Before(at) && (before == nil || e.After(*before)) {
				before = &e
			}
			if e.After(at) && (after == nil || e.Before(*after)) {
				after = &e
			}
		}
	}
	switch {
	case before == nil && after == nil:
		return invalid("there is no snapshot to restore from yet")
	case before == nil:
		return invalid("%s is too long ago: the oldest that can be restored is %s", utc(at), utc(*after))
	case after == nil && now.Sub(at) < 5*time.Minute:
		return invalid("%s isn't in the snapshots yet, whose log is a minute behind: try again in a minute, or take %s", utc(at), utc(*before))
	case after == nil:
		return invalid("%s can't be restored: the newest that can is %s", utc(at), utc(*before))
	}
	return invalid("%s can't be restored, since its log is missing. The nearest that can are %s and %s", utc(at), utc(*before), utc(*after))
}

// PlanRestore checks a restore, and says what it would do. An error means
// that the request itself is wrong.
func (m *Manager) PlanRestore(ctx context.Context, d *database.ManagedDatabase, req RestoreRequest) (*RestorePlan, error) {
	if d.State == database.ManagedFailed || d.State == database.ManagedCreating || d.Primary() == nil {
		return nil, fmt.Errorf("%w: it is %s", database.ErrDatabaseState, d.State)
	}
	now := time.Now()
	point, snapshot, err := m.restorePoint(d, &req, now)
	if err != nil {
		return nil, err
	}
	p := &RestorePlan{Moment: point.Moment, From: point.Target, Node: d.Primary().Server, Apps: []string{}, point: point}
	from := "The snapshots on " + p.Node
	if p.From == database.TargetS3 {
		from = "The snapshots in S3"
	}
	have := deploy.Check{ID: "moment", Status: deploy.CheckOK, Title: from + " have " + utc(p.Moment)}

	if !req.InPlace {
		node := cmp.Or(req.Node, p.Node)
		if node != p.Node && p.From == database.TargetNode {
			if req.From != "" {
				return nil, invalid("the snapshots on %s can only be restored there. Another node needs those in S3", p.Node)
			}
			// The one that isn't on a node may have it as well
			req.From = database.TargetS3
			if again, err := m.PlanRestore(ctx, d, req); err == nil {
				return again, nil
			}
			return nil, invalid("another node than %s needs snapshots in S3, and those don't have that moment", p.Node)
		}
		p.create = CreateRequest{Name: req.Name, Node: node, Version: d.Version, MemoryMB: cmp.Or(req.MemoryMB, d.MemoryMB), CPUs: cmp.Or(req.CPUs, d.CPUs)}
		checks, err := m.preflight(ctx, &p.create, snapshot.DataBytes)
		if err != nil {
			return nil, &InvalidError{err}
		}
		// The version it gets is the first one's, if that is newer than ours
		for i, c := range checks {
			if v := m.version(d.Version); c.ID == "version" && v != nil {
				checks[i].Title = strings.Replace(c.Title, v.Minor, m.driver.Minor(m.imageFor(d)), 1)
			}
		}
		p.Node = p.create.Node
		p.Checks = append(append([]deploy.Check{have}, checks...), deploy.Check{ID: "links", Status: "info", Title: "No app is linked to it",
			Detail: "Its users and their passwords are those of that moment. " + d.Name + " and its apps don't notice."})
		return p, nil
	}

	if d.State != database.ManagedRunning && d.State != database.ManagedStopped {
		return nil, fmt.Errorf("%w: it is %s", database.ErrDatabaseState, d.State)
	}
	if d.Retired() != nil {
		return nil, database.ErrRestoreOpen
	}
	p.Checks = []deploy.Check{have}
	links, err := m.db.ListManagedLinks(d.ID)
	if err != nil {
		return nil, err
	}
	later := []string{}
	for i := range links {
		if l := &links[i]; l.State == database.LinkLinked {
			p.Apps = append(p.Apps, l.Consumer())
			if l.At.After(p.Moment) {
				later = append(later, l.Consumer())
			}
		}
	}
	checks, err := m.besideChecks(ctx, d, max(snapshot.DataBytes, m.lastData(d)))
	if err != nil {
		return nil, err
	}
	p.Checks = append(p.Checks, checks...)
	if len(later) > 0 {
		p.Checks = append(p.Checks, deploy.Check{ID: "links", Status: deploy.CheckWarning, Title: strings.Join(later, ", ") + " was linked after that moment",
			Detail: "If its database wasn't there yet, it gets an empty one."})
	}
	users := deploy.Check{ID: "users", Status: "info", Title: "Passwords stay as they are now",
		Detail: "Who was removed since then stays out. Users that were added since are gone."}
	if d.State != database.ManagedRunning {
		users = deploy.Check{ID: "users", Status: deploy.CheckWarning, Title: "People's passwords are those of that moment",
			Detail: "It's stopped, so it can't be asked who may sign in now. Linked apps keep theirs."}
	}
	p.Checks = append(p.Checks, users)
	if n := len(d.Replicas()); n > 0 {
		p.Checks = append(p.Checks, deploy.Check{ID: "replicas", Status: deploy.CheckInfo, Title: "Its replicas are copied again afterwards",
			Detail: "They have the data from before the restore. Until they're done, reads go to the primary."})
	}
	return p, nil
}

// lastData is the size of the data in the newest snapshot.
func (m *Manager) lastData(d *database.ManagedDatabase) int64 {
	list, err := m.db.ListManagedSnapshots(d.ID)
	if g := lastGood(list); err == nil && g != nil {
		return g.DataBytes
	}
	return 0
}

// besideChecks are for a second instance on the primary's node.
func (m *Manager) besideChecks(ctx context.Context, d *database.ManagedDatabase, data int64) ([]deploy.Check, error) {
	name := d.Primary().Server
	server, err := m.db.GetServerByName(name)
	if err != nil {
		return nil, err
	}
	if server == nil {
		return nil, errNodeRemoved
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	usage, err := deploy.MeasureServer(ctx, server)
	if err != nil {
		return []deploy.Check{{ID: "server", Status: deploy.CheckFailed, Title: "Can't reach " + name, Detail: err.Error()}}, nil
	}
	checks := []deploy.Check{}
	free := usage.DiskTotal - usage.DiskUsed
	disk := deploy.Check{ID: "disk", Status: deploy.CheckOK, Title: fmt.Sprintf("Enough room on %s: it takes about %s of %s free", name, formatBytes(data), formatBytes(free)),
		Detail: "The data of now is kept beside it until you confirm."}
	if free-data < m.reserve(usage.DiskTotal) {
		disk.Status, disk.Title = deploy.CheckFailed, fmt.Sprintf("Not enough room on %s: it takes about %s, and %s are free", name, formatBytes(data), formatBytes(free))
		disk.Detail = fmt.Sprintf("The data of now stays beside it until you confirm, and %s stay free. With S3, restore into a new database on another node.", formatBytes(m.reserve(usage.DiskTotal)))
	}
	checks = append(checks, disk)
	if c := memoryCheck(usage, d.MemoryMB); c.Status != deploy.CheckOK {
		c.Status, c.Title = deploy.CheckWarning, "Little memory: "+formatMB((usage.MemTotal-usage.MemUsed)>>20)+" free, and two servers run while it's restored"
		c.Detail = fmt.Sprintf("Each may use up to %s. If the node runs out, the restore fails and %s goes on.", formatMB(int64(d.MemoryMB)), d.Name)
		checks = append(checks, c)
	}
	node, _, err := m.targets(d)
	if err != nil {
		return nil, err
	}
	if node.State == database.TargetPaused {
		// Its log would be thrown away, with the mark that says which
		// timeline it is on
		checks = append(checks, deploy.Check{ID: "archive", Status: deploy.CheckFailed, Title: "Snapshots are paused: " + node.Message, Detail: "They have to go on first."})
	}
	return checks, nil
}

// Restore brings a moment back, in the background: into a new database, or
// in place.
func (m *Manager) Restore(ctx context.Context, d *database.ManagedDatabase, req RestoreRequest, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	p, err := m.PlanRestore(ctx, d, req)
	if err != nil {
		return nil, nil, err
	}
	if failed(p.Checks) {
		return nil, nil, &PreflightError{p.Checks}
	}
	if !req.InPlace {
		return m.create(p.Checks, p.create, m.imageFor(d), d.Settings, database.OperationParams{Restore: p.point}, by)
	}
	op, err := m.db.BeginManagedRestore(d, p.point, func(number int) string { return containerName(d.Name, number) }, by)
	if err != nil {
		return nil, nil, err
	}
	return m.begun(op)
}

// ConfirmRestore deletes the data that the last restore replaced.
func (m *Manager) ConfirmRestore(d *database.ManagedDatabase, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	return m.endRestore(d, database.OperationRestoreConfirm, by)
}

// UndoRestore goes back to the data that the last restore replaced.
func (m *Manager) UndoRestore(d *database.ManagedDatabase, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	return m.endRestore(d, database.OperationRestoreUndo, by)
}

func (m *Manager) endRestore(d *database.ManagedDatabase, kind, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	op, err := m.db.BeginManagedRestoreEnd(d, kind, by)
	if err != nil {
		return nil, nil, err
	}
	return m.begun(op)
}

// besideStill: a restore in place hasn't touched the primary by this phase.
func besideStill(phase string) bool {
	return slices.Contains([]string{"", "image", "network", "volumes", "restore"}, phase)
}

// with is the job on another instance of its database.
func (j *job) with(inst *database.ManagedInstance) *job {
	o := *j
	o.target = targetOf(j.db, inst)
	return &o
}

// switched says whether the operation's instance is the primary already.
func (j *job) switched() (bool, error) {
	if j.op.Params.Instance == 0 {
		return false, nil
	}
	d, err := j.m.db.GetManagedDatabaseByID(j.db.ID)
	if err != nil || d == nil || d.Primary() == nil {
		return false, err
	}
	return d.Primary().Number == j.op.Params.Instance, nil
}

// restore fills the data volume from the snapshots, beside whatever runs.
func (j *job) restore(ctx context.Context) error {
	if c, err := j.n.container(ctx, j.target); err != nil {
		return err
	} else if c != nil {
		return errors.New("there is a container on its data already")
	}
	r := j.op.Params.Restore
	of, err := j.m.db.GetManagedDatabaseByID(r.DatabaseID)
	if err != nil {
		return err
	}
	if of == nil {
		return fmt.Errorf("%s was deleted meanwhile, with its snapshots", r.Database)
	}
	from := Source{Stanza: of.Stanza, Snapshots: SnapshotsDir() + "/" + of.Stanza, Snapshot: r.Snapshot, Epoch: of.Epoch}
	if !r.Exact {
		from.Moment = &r.Moment
	}
	where := "on the node"
	if r.Target == database.TargetS3 {
		s3, err := j.m.needS3(of)
		if err != nil {
			return err
		}
		if from.S3, err = j.m.openS3(s3); err != nil {
			return err
		}
		where = "in S3"
	}
	server, err := j.m.db.GetServerByName(j.inst.Server)
	if err != nil {
		return err
	}
	if server == nil {
		return errNodeRemoved
	}
	usage, err := deploy.MeasureServer(ctx, server)
	if err != nil {
		return err
	}
	from.Reserve = j.m.reserve(usage.DiskTotal)
	if err := j.n.installTools(ctx); err != nil {
		return err
	}
	j.logf("Restoring %s as it was at %s, from the snapshot %s %s", r.Database, utc(r.Moment), r.Snapshot, where)
	began := time.Now()
	got, err := j.m.driver.Restore(ctx, j.n, j.spec, j.in, from)
	if err != nil {
		return fmt.Errorf("restoring: %w", err)
	}
	took := time.Since(began).Round(time.Second)
	if got.Last != nil {
		j.logf("Restored in %s. The last change in it is from %s", took, utc(*got.Last))
	} else {
		j.logf("Restored in %s. Nothing was changed between the snapshot and that moment", took)
	}
	if got.Damage != "" {
		if j.op.Kind == database.OperationRestore {
			return fmt.Errorf("the restored data is damaged, so %s keeps what it has. Restore into a new database to look at it, or choose an earlier moment: %s", j.db.Name, got.Damage)
		}
		// All there may be left of it
		j.op.Message = "Some of the restored data is damaged: " + got.Damage
		j.logf("WARNING: %s", j.op.Message)
	} else {
		j.logf("Checked its tables and indexes: nothing is damaged")
	}
	if err := j.m.db.RaiseManagedEpoch(j.db.ID, got.Epoch); err != nil {
		return err
	}
	if j.op.Kind == database.OperationCreate {
		return j.m.db.SetManagedRestoredTo(j.inst.ID, r.Moment)
	}
	return nil
}

// snapshotFirst keeps the primary as it is now. Its data stays too, so
// going on without one loses nothing.
func (j *job) snapshotFirst(ctx context.Context) error {
	if done, err := j.switched(); err != nil || done {
		return err
	}
	if j.op.Params.Before != database.ManagedRunning {
		j.logf("%s is stopped, so no snapshot is taken first", j.db.Name)
		return nil
	}
	j.logf("Taking a snapshot of how it is now")
	if err := j.takeSnapshot(ctx); err != nil {
		if errors.Is(err, errKilled) || ctx.Err() != nil {
			return err
		}
		j.logf("WARNING: no snapshot was taken: %v. Its data stays on the node", err)
	}
	return nil
}

func (j *job) snapshotReason() string {
	switch j.op.Kind {
	case database.OperationRestoreUndo:
		return database.SnapshotRestoreUndo
	case database.OperationUpgrade:
		return database.SnapshotUpgrade
	}
	return database.SnapshotRestore
}

func (j *job) takeSnapshot(ctx context.Context) error {
	node, _, err := j.m.targets(j.db)
	if err != nil {
		return err
	}
	// One that is being taken may have hours to go
	j.m.cancelSnapshot(j.db.ID, "", errors.New("another change needed one of its own"))
	s, err := j.m.db.BeginManagedSnapshot(node, j.snapshotReason(), "", j.op.CreatedBy)
	if errors.Is(err, database.ErrSnapshotRunning) {
		// From before a restart of Docktrine
		running, lerr := j.m.db.RunningManagedSnapshots(j.db.ID)
		if lerr != nil {
			return lerr
		}
		if own := only(running, database.TargetNode); len(own) > 0 {
			s, err = &own[0], nil
		}
	}
	if err != nil {
		return err
	}
	id := s.ID
	j.m.startSnapshot(j.db.ID, s)
	for {
		active := j.m.snapshotActive(j.db.ID)
		now, err := j.m.db.GetManagedSnapshot(id)
		switch {
		case err != nil:
			return err
		case now == nil:
			return errors.New("it's gone from the list")
		case now.Status == database.SnapshotOK:
			return nil
		case now.Status != database.SnapshotRunning:
			return errors.New(now.Message)
		case !active:
			return errors.New("it was cut short")
		}
		select {
		case <-ctx.Done():
			j.m.cancelSnapshot(j.db.ID, "", ctx.Err())
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// startBeside starts the instance next to the primary, where nobody can
// connect to it yet: it isn't published. Its log is archived from here on.
func (j *job) startBeside(ctx context.Context) error {
	if done, err := j.switched(); err != nil || done {
		return err
	}
	j.published = nil
	c, err := j.n.container(ctx, j.target)
	if err != nil {
		return err
	}
	if c != nil {
		// From before a restart of Docktrine, or from when it was the primary
		if c.State.Running {
			if err := j.n.cli.ContainerStop(ctx, c.ID, container.StopOptions{}); err != nil {
				return fmt.Errorf("stopping its container: %w", err)
			}
		}
		if err := j.n.removeContainer(ctx, j.target); err != nil {
			return err
		}
	}
	// What going back finds may be of other settings
	if err := j.volumes(ctx); err != nil {
		return err
	}
	node, s3, err := j.m.targets(j.db)
	if err != nil {
		return err
	}
	if node.State != database.TargetPaused {
		to, err := j.m.places(node, s3)
		if err != nil {
			return err
		}
		if err := func() error {
			defer j.m.snaps.lockSetup(j.db.ID)()
			return j.m.driver.SetUpSnapshots(ctx, j.n, j.spec, j.in, to)
		}(); err != nil {
			return err
		}
	}
	if err := j.container(ctx); err != nil {
		return err
	}
	return j.ready(ctx)
}

// takeUsers has everyone sign in to the instance as they do now, and not as
// they did when its data is from: a password may have been changed since,
// and someone removed.
func (j *job) takeUsers(ctx context.Context) error {
	if done, err := j.switched(); err != nil || done {
		return err
	}
	links, err := j.m.db.ListManagedLinks(j.db.ID)
	if err != nil {
		return err
	}
	inside, err := j.m.driver.Contents(ctx, j.n, j.in)
	if err != nil {
		return err
	}
	d := j.m.driver
	for i := range links {
		l := &links[i]
		if l.State != database.LinkLinked {
			continue
		}
		if !slices.ContainsFunc(inside.Databases, func(x InnerDatabase) bool { return x.Name == l.DBName }) {
			j.logf("%s was linked after that moment: its database %s is empty", l.Consumer(), l.DBName)
		}
		if err := d.EnsureDatabase(ctx, j.n, j.in, l.DBName); err != nil {
			return fmt.Errorf("the database of %s: %w", l.Consumer(), err)
		}
	}

	primary := j.with(j.db.Primary())
	if j.op.Params.Before == database.ManagedRunning {
		now, err := d.Access(ctx, j.n, primary.in)
		if err == nil {
			missing, err := d.SetAccess(ctx, j.n, j.in, now)
			if err != nil {
				return fmt.Errorf("giving its users their passwords of now: %w", err)
			}
			if len(missing) > 0 {
				j.logf("WARNING: not there, since they were added after that moment: the users %s", strings.Join(missing, ", "))
			}
			return nil
		}
		j.logf("WARNING: %s can't be asked who may sign in now: %v", j.db.Name, err)
	}
	j.logf("People's passwords are those of that moment")
	for i := range links {
		if err := j.takeLink(ctx, &links[i]); err != nil {
			return fmt.Errorf("the password of %s: %w", links[i].Consumer(), err)
		}
	}
	return nil
}

// takeLink gives a linked app the password it has, from its secret, and
// takes one away that was unlinked.
func (j *job) takeLink(ctx context.Context, l *database.ManagedLink) error {
	d := j.m.driver
	if l.DBName == "" {
		return nil
	}
	if l.State != database.LinkLinked {
		_, err := d.DisableRoles(ctx, j.n, j.in, d.LoginRole(l.DBName, "a"), d.LoginRole(l.DBName, "b"))
		return err
	}
	password, err := j.m.linkPassword(l)
	if err != nil {
		return err
	}
	if err := d.EnableRole(ctx, j.n, j.in, d.LoginRole(l.DBName, l.Active), password); err != nil {
		return err
	}
	if l.Retiring {
		return nil
	}
	_, err = d.DisableRoles(ctx, j.n, j.in, d.LoginRole(l.DBName, otherSlot(l.Active)))
	return err
}

// switchOver stops the primary and gives the instance its place. What
// follows is as for a start: it's published, and its name leads to it.
func (j *job) switchOver(ctx context.Context) error {
	if done, err := j.switched(); err != nil || done {
		return err
	}
	// Before anyone has to wait for the one that is stopped
	defer j.m.snaps.lockWatch(j.db.ID)()
	j.logf("Putting it in the place of the one that runs: apps can't connect for a few seconds")
	old := j.with(j.db.Primary())
	if err := old.recordArchived(ctx); err != nil {
		return err
	}
	if err := old.stop(ctx); err != nil {
		return err
	}
	if err := j.m.db.SwitchManagedPrimary(j.db.ID, j.op.Params.Instance, time.Now()); err != nil {
		return err
	}
	// Published anew, wherever it was before
	j.inst.Role, j.inst.NodePort = database.RolePrimary, 0
	return nil
}

// recordArchived saves up to when the log of a primary that is about to be
// replaced is archived.
func (j *job) recordArchived(ctx context.Context) error {
	node, s3, err := j.m.targets(j.db)
	if err != nil {
		return err
	}
	to, err := j.m.places(node, s3)
	if err != nil || node.State != database.TargetOK {
		return nil // It stays at what the watch last saw
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	a, err := j.m.driver.Archiving(ctx, j.n, j.spec, j.in, to)
	if err != nil || !a.On {
		return nil
	}
	for t, b := range map[*database.ManagedTarget]Backlog{node: a.Node, s3: a.Backlog} {
		if t == nil || !t.Sends() {
			continue
		}
		if err := j.m.db.SetManagedArchivedTo(t.ID, archivedTo(&Archiving{Backlog: b}, time.Now())); err != nil {
			return err
		}
	}
	return nil
}

// tidy removes the container of the one that was replaced. After going back
// its data goes too, if there is a snapshot of it.
func (j *job) tidy(ctx context.Context) error {
	d, err := j.m.db.GetManagedDatabaseByID(j.db.ID)
	if err != nil || d == nil || d.Retired() == nil {
		return err
	}
	old := targetOf(d, d.Retired())
	if err := j.n.removeContainer(ctx, old); err != nil {
		return err
	}
	if j.op.Kind == database.OperationRestore {
		j.logf("The data from before is kept in the volume %s on %s until the restore is confirmed", old.in.Data, old.inst.Server)
		return nil
	}
	all, err := j.m.db.ListManagedSnapshots(d.ID)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(all, func(s database.ManagedSnapshot) bool {
		return s.Reason == database.SnapshotRestoreUndo && s.Status == database.SnapshotOK && !s.StartedAt.Before(j.op.CreatedAt)
	}) {
		j.logf("The restored data is kept in the volume %s on %s, since there is no snapshot of it", old.in.Data, old.inst.Server)
		return nil
	}
	return j.removeInstance(ctx, old)
}

// removeRetired deletes what a restore replaced.
func (j *job) removeRetired(ctx context.Context) error {
	if j.inst.Role != database.RoleRetired {
		return errors.New("that is no longer the data from before a restore")
	}
	j.logf("Deleting the volume %s on %s", j.in.Data, j.inst.Server)
	return j.removeInstance(ctx, j.target)
}

func (j *job) removeInstance(ctx context.Context, t target) error {
	if err := j.n.removeContainer(ctx, t); err != nil {
		return err
	}
	if err := j.n.removeVolumes(ctx, t); err != nil {
		return err
	}
	return j.m.db.DeleteManagedInstance(t.inst.ID)
}

// undoSwitch ends a restore, or going back from one, that failed before the
// primary was replaced. What was made for it is removed, but never data
// that was the database's.
func (j *job) undoSwitch() error {
	d, err := j.m.db.GetManagedDatabaseByID(j.db.ID)
	if err != nil || d == nil {
		return err
	}
	j.db = d
	inst := d.Instance(j.op.Params.Instance)
	j.target = targetOf(d, d.Primary())
	ctx, cancel := context.WithTimeout(context.Background(), readyTimeout+undoTimeout)
	defer cancel()
	message := j.op.Message
	n, err := j.m.node(j.inst.Server)
	if err != nil && !errors.Is(err, errNodeRemoved) {
		return err
	}
	if err == nil {
		defer n.Close()
		j.n = n
		if err := j.removeBeside(ctx, inst); err != nil {
			return fmt.Errorf("cleaning up after a restore of %s: %w", j.db.Name, err)
		}
		if j.op.Params.Before == database.ManagedRunning {
			err = j.startAgain(ctx)
			if err != nil && (errdefs.IsUnavailable(err) || client.IsErrConnectionFailed(err)) {
				return err
			}
		}
	} else if inst != nil && inst.Role == database.RoleRestoring {
		if err := j.m.db.DeleteManagedInstance(inst.ID); err != nil {
			return err
		}
	}
	if err != nil {
		j.logf("%s couldn't be started again: %v", j.db.Name, err)
		message += fmt.Sprintf(". %s couldn't be started again: %v", j.db.Name, err)
	} else {
		j.logf("%s has the data it had", j.db.Name)
		message += ". Nothing was changed in " + j.db.Name
	}
	return j.m.db.FinishManagedOperation(j.op, database.OperationFailed, message, j.found())
}

func (j *job) removeBeside(ctx context.Context, inst *database.ManagedInstance) error {
	if err := j.n.removeHelpers(ctx, j.db.Stanza); err != nil {
		return err
	}
	if inst == nil {
		return nil
	}
	if inst.Role == database.RoleRestoring {
		return j.removeInstance(ctx, targetOf(j.db, inst))
	}
	return j.n.removeContainer(ctx, targetOf(j.db, inst))
}

// startAgain has the primary run as before, which it mostly does already.
func (j *job) startAgain(ctx context.Context) error {
	if err := j.findPublished(ctx); err != nil {
		return err
	}
	return j.ready(ctx)
}
