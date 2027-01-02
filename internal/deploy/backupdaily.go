package deploy

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
)

// Backups every day, for the environments that ask for it
// (database.BackupPlan), and the checks of destinations.

const (
	// How long after its time a daily backup still starts. It stops the app,
	// so not at any time of the day. After that it's late
	dailyFor = 2 * time.Hour
	// How often a destination that works is tried. One that doesn't is tried
	// each time settleEvery is over
	checkEvery = 24 * time.Hour
)

// dailyDue is when a daily backup was last to be taken; false when that was
// before it was asked for.
func dailyDue(p database.BackupPlan, now time.Time) (time.Time, bool) {
	at, err := time.Parse("15:04", p.DailyAt)
	if err != nil {
		return time.Time{}, false
	}
	now = now.UTC()
	due := time.Date(now.Year(), now.Month(), now.Day(), at.Hour(), at.Minute(), 0, 0, time.UTC)
	if due.After(now) {
		due = due.AddDate(0, 0, -1)
	}
	return due, due.After(p.Since)
}

// isLate says whether the daily backup wasn't taken. backups are the
// environment's, the newest first. One that failed isn't late: it failed.
func isLate(p database.BackupPlan, backups []database.BackupBrief, now time.Time) bool {
	due, ok := dailyDue(p, now)
	if !ok {
		return false
	}
	if now.Sub(due) < dailyFor {
		// Until then it's about the day before
		if due = due.AddDate(0, 0, -1); !due.After(p.Since) {
			return false
		}
	}
	// They have whole seconds
	return len(backups) == 0 || backups[0].CreatedAt.Before(due)
}

// everyDay starts the daily backups.
func (d *Deployer) everyDay(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	// The last one started on each node
	last := map[string]appEnv{}
	for {
		if err := d.takeDaily(time.Now(), last); err != nil {
			logger.Error(err, "Failed to take the daily backups")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// takeDaily starts what is due, one at a time on each node: they read and
// write its whole disk. last has those started before, by node.
func (d *Deployer) takeDaily(now time.Time, last map[string]appEnv) error {
	plans, err := d.db.BackupPlans()
	if err != nil {
		return err
	}
	for _, p := range plans {
		due, ok := dailyDue(p, now)
		if !ok || now.Sub(due) >= dailyFor {
			continue
		}
		e, err := d.db.GetEnvironment(p.App, p.Environment)
		if err != nil {
			return err
		}
		if e == nil || e.CurrentDeploymentID == nil || e.Quarantined() {
			continue
		}
		// Also one before a deploy, and one that failed: each stops the app
		backups, err := d.db.BackupBriefs(p.App, p.Environment)
		if err != nil {
			return err
		}
		if len(backups) > 0 && !backups[0].CreatedAt.Before(due) {
			continue
		}
		node, err := d.nodeOf(e)
		if err != nil {
			return err
		}
		if l, ok := last[node]; ok && d.Busy(l.app, l.env) != "" {
			continue
		}
		b, err := d.backupNow(e, "it's taken every day", "")
		if err != nil {
			// Busy, or its node is away: again in a minute
			d.notDaily(appEnv{p.App, p.Environment}, err.Error())
			logger.Warn(fmt.Sprintf("The daily backup of %s/%s didn't start: %v", p.App, p.Environment, err))
			continue
		}
		d.notDaily(appEnv{p.App, p.Environment}, "")
		last[node] = appEnv{p.App, p.Environment}
		logger.Info(fmt.Sprintf("Backing up %s/%s as backup #%d, as every day", p.App, p.Environment, b.ID))
	}
	return nil
}

// keepTrying tries each destination once a day, and those that don't work
// until they do: that is what the age of a backup that can be restored goes
// by.
func (d *Deployer) keepTrying(ctx context.Context) {
	ticker := time.NewTicker(settleEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		all, err := d.db.ListStorageDestinations()
		if err != nil {
			logger.Error(err, "Failed to list destinations")
			continue
		}
		for _, dest := range all {
			if dest.State == database.DestinationOK && dest.CheckedAt != nil && time.Since(*dest.CheckedAt) < checkEvery {
				continue
			}
			if err := d.CheckDestination(ctx, dest); err != nil && ctx.Err() == nil {
				logger.Warn(fmt.Sprintf("The destination %s doesn't work: %v", dest.Name, err))
			}
		}
	}
}

// notDaily remembers why a daily backup didn't start; empty when it did.
func (d *Deployer) notDaily(k appEnv, why string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if why == "" {
		delete(d.dailyErrs, k)
		return
	}
	if d.dailyErrs == nil {
		d.dailyErrs = map[appEnv]string{}
	}
	d.dailyErrs[k] = why
}

// WhyNotDaily is why the daily backup of an environment didn't start, to go
// after that it wasn't taken; empty when that isn't known.
func (d *Deployer) WhyNotDaily(app, env string) string { return d.whyNotDaily(appEnv{app, env}) }

func (d *Deployer) whyNotDaily(k appEnv) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if why := d.dailyErrs[k]; why != "" {
		return ": " + strings.TrimSuffix(why, ".")
	}
	return ""
}
