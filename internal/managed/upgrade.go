package managed

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/logger"
)

// Minor upgrades (docs/roadmap/managed-databases.md#minor-upgrades): the same
// data with a newer image, and back to the one before if that doesn't work.

const (
	// The new version has this long to answer, after a clean stop
	upgradePatience = 2 * time.Minute

	// Whoever plans an upgrade gets an answer of the registry this old at most
	releasesFresh = time.Hour
	releasesTick  = 10 * time.Minute
	// After one that failed
	releasesRetry   = time.Hour
	releasesTimeout = 30 * time.Second

	// What an image takes unpacked, and then some
	imageRoom = 1 << 30
)

// releases guards asking the registry.
type releases struct {
	mu sync.Mutex
	// When it was last asked, whatever came of it
	tried time.Time
}

func (m *Manager) runReleases(ctx context.Context) {
	if m.net.Tags == nil || m.net.ReleasesEvery <= 0 {
		return
	}
	// Not right away: a server restarting in a loop shouldn't ask each time
	timer := time.NewTimer(time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if err := m.CheckReleases(ctx, m.net.ReleasesEvery, releasesRetry); err != nil {
			logger.Warn("Looking for newer versions of databases failed: " + err.Error())
		}
		timer.Reset(releasesTick)
	}
}

// CheckReleases asks the registry which versions are out, unless that was
// done less than fresh ago, or tried less than retry ago.
func (m *Manager) CheckReleases(ctx context.Context, fresh, retry time.Duration) error {
	if m.net.Tags == nil || m.net.Digest == nil {
		return nil
	}
	m.releases.mu.Lock()
	defer m.releases.mu.Unlock()
	known, err := m.db.ManagedReleases()
	if err != nil {
		return err
	}
	now := time.Now()
	if known != nil && now.Sub(known.CheckedAt) < fresh || now.Sub(m.releases.tried) < retry {
		return nil
	}
	all, err := m.db.ListManagedDatabases()
	if err != nil || len(all) == 0 {
		return err
	}
	m.releases.tried = now
	ctx, cancel := context.WithTimeout(ctx, releasesTimeout)
	defer cancel()
	repository := m.driver.Repository()
	tags, err := m.net.Tags(ctx, repository)
	if err != nil {
		return err
	}
	out := m.pinned()
	for _, tag := range tags {
		out = append(out, repository+":"+tag)
	}
	found := &database.ManagedReleases{CheckedAt: now.UTC(), Images: []string{}}
	for i := range all {
		same, elsewhere := m.driver.Newest(all[i].Image, out)
		if elsewhere != "" && !slices.Contains(found.Images, elsewhere) {
			found.Images = append(found.Images, elsewhere)
		}
		if same == "" || strings.Contains(same, "@") || slices.ContainsFunc(found.Images, func(x string) bool { return strings.HasPrefix(x, same+"@") }) {
			continue
		}
		// What is upgraded to is what was found, not what the tag is by then
		digest, err := m.net.Digest(ctx, same)
		if err != nil {
			return err
		}
		found.Images = append(found.Images, same+"@"+digest)
	}
	return m.db.SetManagedReleases(found)
}

// pinned are the images that this Docktrine comes with.
func (m *Manager) pinned() []string {
	list := []string{}
	for _, v := range m.driver.Versions() {
		list = append(list, v.Image)
	}
	return list
}

// Notice fills in which databases have a newer minor version, by what is
// known, and says when the registry was asked: nil for never.
func (m *Manager) Notice(all ...*database.ManagedDatabase) (*time.Time, error) {
	known, err := m.db.ManagedReleases()
	if err != nil {
		return nil, err
	}
	// Before the registry's: tried with this Docktrine
	images := m.pinned()
	var at *time.Time
	if known != nil {
		images = append(images, known.Images...)
		at = &known.CheckedAt
	}
	for _, d := range all {
		d.Upgrade = nil
		if d.State == database.ManagedCreating || d.State == database.ManagedFailed {
			continue
		}
		same, elsewhere := m.driver.Newest(d.Image, images)
		if same != "" && strings.Contains(same, "@") {
			d.Upgrade = m.upgradeTo(same)
		} else if elsewhere != "" {
			d.Upgrade = m.upgradeTo(elsewhere)
			d.Upgrade.Problem = fmt.Sprintf("%s is only out on another Debian release, where text can sort differently. That breaks indexes without a word, so Docktrine doesn't upgrade to it", d.Upgrade.Version)
		}
	}
	return at, nil
}

func (m *Manager) upgradeTo(image string) *database.ManagedUpgrade {
	v := m.driver.Minor(image)
	return &database.ManagedUpgrade{Version: v, Image: image, Notes: m.driver.ReleaseNotes(v)}
}

// imageFor is what a new database with a copy of d's data gets: never an
// older version than d has, nor another system release.
func (m *Manager) imageFor(d *database.ManagedDatabase) string {
	if same, _ := m.driver.Newest(d.Image, m.pinned()); same != "" {
		return same
	}
	return d.Image
}

// UpgradeRequest is a version to go to.
type UpgradeRequest struct {
	// The newest minor one when empty. It can't be any other: naming it makes
	// sure that it's the one that was looked at
	Version string `json:"version"`
}

// UpgradePlan is what an upgrade would do.
type UpgradePlan struct {
	Checks []deploy.Check `json:"checks"`
	From   string         `json:"from"`
	// Empty when it has the newest already
	To string `json:"to"`
	// What changed in it
	Notes string `json:"notes,omitempty"`
	Node  string `json:"node"`
	// The linked apps, which can't connect for a moment
	Apps []string `json:"apps"`

	image string
}

// PlanUpgrade checks a minor upgrade, and says what it would do. An error
// means that the request itself is wrong, such as for a major version.
func (m *Manager) PlanUpgrade(ctx context.Context, d *database.ManagedDatabase, req UpgradeRequest) (*UpgradePlan, error) {
	version := strings.TrimSpace(req.Version)
	if version != "" {
		if err := m.driver.CheckMinor(d.Image, version); err != nil {
			return nil, &InvalidError{err}
		}
	}
	if d.Primary() == nil || !usable(d) {
		return nil, fmt.Errorf("%w: it is %s", database.ErrDatabaseState, d.State)
	}
	p := &UpgradePlan{From: m.driver.Minor(d.Image), Node: d.Primary().Server, Checks: []deploy.Check{}, Apps: []string{}}
	add := func(id, status, title, detail string) {
		p.Checks = append(p.Checks, deploy.Check{ID: id, Status: status, Title: title, Detail: detail})
	}
	fresh := releasesFresh
	if version != "" {
		fresh = time.Minute // Someone knows of it
	}
	asked := m.CheckReleases(ctx, fresh, time.Minute)
	if asked != nil {
		add("registry", deploy.CheckWarning, "Couldn't ask which versions are out", asked.Error()+". It goes by what is known.")
	}
	if _, err := m.Notice(d); err != nil {
		return nil, err
	}
	up := d.Upgrade
	if up == nil {
		if version != "" && version != d.Version && version != p.From {
			return nil, invalid("%s isn't out: the newest is the %s it has", version, p.From)
		}
		add("version", deploy.CheckOK, "It has the newest version of "+d.Version+" already: "+p.From, "")
		return p, nil
	}
	if version != "" && version != d.Version && version != up.Version {
		return nil, invalid("it can only go to the newest of %s, which is %s", d.Version, up.Version)
	}
	p.To, p.Notes, p.image = up.Version, up.Notes, up.Image
	add("version", deploy.CheckOK, fmt.Sprintf("From %s to %s is a minor upgrade: the data stays as it is", p.From, p.To), "")
	if up.Problem != "" {
		add("debian", deploy.CheckFailed, "Another Debian release", up.Problem+".")
		return p, nil
	}
	add("debian", deploy.CheckOK, "The same Debian release, so indexes stay right", "")

	links, err := m.db.ListManagedLinks(d.ID)
	if err != nil {
		return nil, err
	}
	for i := range links {
		if links[i].State == database.LinkLinked {
			p.Apps = append(p.Apps, links[i].Consumer())
		}
	}
	if d.State == database.ManagedStopped {
		add("running", deploy.CheckFailed, "It's stopped", "Start it first: a snapshot is taken before the upgrade, and that takes a running one.")
		return p, nil
	}
	err = m.inside(ctx, d, true, func(n *node, t target) error {
		room, err := m.roomToUpgrade(ctx, n, t, up.Image)
		p.Checks = append(p.Checks, room...)
		return err
	})
	if err != nil {
		return nil, err
	}
	add("restart", deploy.CheckWarning, "It restarts", fmt.Sprintf("Apps can't connect for about 10 seconds. If %s doesn't answer within %s, %s comes back by itself.",
		p.To, formatDuration(upgradePatience), p.From))
	return p, nil
}

// roomToUpgrade checks that a snapshot can be taken, and that the image fits.
func (m *Manager) roomToUpgrade(ctx context.Context, n *node, t target, image string) ([]deploy.Check, error) {
	place, _, err := m.targets(t.db)
	if err != nil {
		return nil, err
	}
	if place.State == database.TargetPaused {
		return []deploy.Check{{ID: "archive", Status: deploy.CheckFailed, Title: "Snapshots are paused: " + place.Message, Detail: "They have to go on first."}}, nil
	}
	server, err := m.db.GetServerByName(t.inst.Server)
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
		return []deploy.Check{{ID: "server", Status: deploy.CheckFailed, Title: "Can't reach " + t.inst.Server, Detail: err.Error()}}, nil
	}
	list, err := m.db.ListManagedSnapshots(t.db.ID)
	if err != nil {
		return nil, err
	}
	needs := nextSize(only(list, database.TargetNode), time.Now())
	if needs == 0 {
		h, err := m.driver.Health(ctx, n, t.in)
		if err != nil {
			return []deploy.Check{{ID: "running", Status: deploy.CheckFailed, Title: "It doesn't answer", Detail: "Upgrade it once it runs well: " + err.Error()}}, nil
		}
		needs = h.SizeBytes / 4
	}
	if there, err := n.hasImage(ctx, image); err != nil {
		return nil, err
	} else if !there {
		needs += imageRoom
	}
	free, reserve := usage.DiskTotal-usage.DiskUsed, m.reserve(usage.DiskTotal)
	c := deploy.Check{ID: "disk", Status: deploy.CheckOK, Title: "Enough room for the snapshot and the new version",
		Detail: fmt.Sprintf("They need %s of the %s free on %s.", formatBytes(needs), formatBytes(free), t.inst.Server)}
	if free-needs < reserve {
		c.Status, c.Title = deploy.CheckFailed, "Not enough room for the snapshot and the new version"
		c.Detail = fmt.Sprintf("They need %s, %s are free on %s, and %s stay free for the database.", formatBytes(needs), formatBytes(free), t.inst.Server, formatBytes(reserve))
	}
	return []deploy.Check{c}, nil
}

// Upgrade goes to the newest minor version, in the background. The operation
// is nil when the database has it.
func (m *Manager) Upgrade(ctx context.Context, d *database.ManagedDatabase, req UpgradeRequest, by string) (*database.ManagedDatabase, *database.ManagedOperation, error) {
	p, err := m.PlanUpgrade(ctx, d, req)
	if err != nil {
		return nil, nil, err
	}
	if failed(p.Checks) {
		return nil, nil, &PreflightError{p.Checks}
	}
	if p.To == "" {
		return d, nil, nil
	}
	return m.begin(d, database.OperationUpgrade, database.ManagedRunning,
		database.OperationParams{Upgrade: &database.UpgradeStep{From: p.From, To: p.To, Image: p.image}}, by, database.ManagedRunning)
}

// upgradeBegan: from this phase on the database isn't as it was.
func upgradeBegan(phase string) bool {
	return slices.Contains([]string{"switch", "ready", "check"}, phase)
}

// upgradeImage gets the new image while the old one runs.
func (j *job) upgradeImage(ctx context.Context) error {
	j.logf("Getting %s", j.spec.Image)
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	return deploy.EnsureImage(ctx, j.n.cli, j.spec.Image)
}

// tryUpgrade starts an empty cluster on the new version, with the database's
// settings and memory.
func (j *job) tryUpgrade(ctx context.Context) error {
	to := j.op.Params.Upgrade.To
	j.logf("Trying %s on an empty server", to)
	ctx, cancel := context.WithTimeout(ctx, configurePatience)
	defer cancel()
	if err := j.m.driver.TrySettings(ctx, j.n, j.spec, j.in); err != nil {
		return fmt.Errorf("%s doesn't start with its settings on an empty server: %w", to, err)
	}
	return nil
}

// snapshotUpgrade isn't optional, as it is before a restore: the new version
// writes to the only copy of the data.
func (j *job) snapshotUpgrade(ctx context.Context) error {
	j.logf("Taking a snapshot of how it is now")
	if err := j.takeSnapshot(ctx); err != nil {
		if errors.Is(err, errKilled) {
			return err
		}
		return fmt.Errorf("no snapshot could be taken first: %w", err)
	}
	return nil
}

// switchImage stops the database and makes its container with the new image,
// which ready starts.
func (j *job) switchImage(ctx context.Context) error {
	// A look at its archive that began before ends first
	defer j.m.snaps.lockWatch(j.db.ID)()
	j.logf("Going from %s to %s: apps can't connect for a few seconds", j.op.Params.Upgrade.From, j.op.Params.Upgrade.To)
	return j.setImage(ctx, true)
}

// oldImage goes back to the version from before, and waits until it answers.
func (j *job) oldImage(ctx context.Context) error {
	if err := j.n.removeHelpers(ctx, j.db.Stanza); err != nil {
		return err
	}
	if err := j.setImage(ctx, false); err != nil {
		return err
	}
	return j.ready(ctx)
}

// setImage makes the container again if it has another image than it should.
// With clean it refuses after a stop that wasn't: the log is then still to be
// replayed, which the version that wrote it does.
func (j *job) setImage(ctx context.Context, clean bool) error {
	if err := j.findPublished(ctx); err != nil {
		return err
	}
	// It may have been removed from the node. Not once nothing runs
	if err := deploy.EnsureImage(ctx, j.n.cli, j.spec.Image); err != nil {
		return err
	}
	c, err := j.n.container(ctx, j.target)
	if err != nil {
		return err
	}
	if c != nil && c.Config.Image != j.spec.Image {
		if err := j.stop(ctx); err != nil {
			return err
		}
		if c, err = j.n.container(ctx, j.target); err != nil {
			return err
		}
		if clean && c != nil && c.State.ExitCode != 0 {
			return fmt.Errorf("it didn't stop cleanly (exit code %d), so it goes on with %s to recover", c.State.ExitCode, j.op.Params.Upgrade.From)
		}
		if err := j.n.removeContainer(ctx, j.target); err != nil {
			return err
		}
	}
	return j.container(ctx)
}

// checkUpgrade makes sure that it's the new version that answers, and that
// it opens every database.
func (j *job) checkUpgrade(ctx context.Context) error {
	to := j.op.Params.Upgrade.To
	ctx, cancel := context.WithTimeout(ctx, upgradePatience)
	defer cancel()
	h, err := j.m.driver.Health(ctx, j.n, j.in)
	if err != nil {
		return fmt.Errorf("%s doesn't answer: %w", to, err)
	}
	if h.Version != to || !h.Primary {
		return fmt.Errorf("%s answers instead of %s, or not as the primary", h.Version, to)
	}
	// It asks each database for its extensions
	if _, err := j.m.driver.Contents(ctx, j.n, j.in); err != nil {
		return fmt.Errorf("%s doesn't open every database: %w", to, err)
	}
	j.logf("%s answers, and opens its databases", to)
	return nil
}
