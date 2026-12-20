package deploy

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/wafcandidates"
)

// CVE findings per environment: which images each environment runs, read
// from its containers once a deployment settles, so its findings are the
// image scans' (internal/imagescan) for those images. Alongside, CISA's KEV
// and FIRST's EPSS once a day, and the alert for what needs a redeploy.

// AlertImageCVE is open while an environment runs an image with a critical
// or exploited vulnerability that has a fix; the subject is "<app>/<env>".
const AlertImageCVE = "image-cve"

const (
	findingsTick = 5 * time.Minute
	// A node that didn't answer is asked again after this
	findingsRetry = time.Hour
	feedsEvery    = 24 * time.Hour
	feedsRetry    = 3 * time.Hour
)

// StartFindings records environments' images and keeps the alert, every
// few minutes; with feeds, it also fetches KEV and EPSS when due.
func (d *Deployer) StartFindings(ctx context.Context, feeds *wafcandidates.Feeds) {
	go func() {
		failed := map[int64]time.Time{}
		timer := time.NewTimer(time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			if feeds != nil {
				d.fetchFeedsIfDue(ctx, feeds)
			}
			d.recordImages(ctx, failed)
			if err := d.findingAlerts(); err != nil {
				logger.Error(err, "Failed to update the image vulnerability alerts")
			}
			timer.Reset(findingsTick)
		}
	}()
}

// recordImages reads the images of environments whose current deployment
// hasn't been read yet.
func (d *Deployer) recordImages(ctx context.Context, failed map[int64]time.Time) {
	envs, err := d.db.ListEnvironments()
	if err != nil {
		logger.Error(err, "Failed to list environments for image findings")
		return
	}
	recorded, err := d.db.RecordedDeployments()
	if err != nil {
		logger.Error(err, "Failed to read environments' images")
		return
	}
	for i := range envs {
		env := &envs[i]
		if env.CurrentDeploymentID == nil || recorded[env.ID] == *env.CurrentDeploymentID {
			continue
		}
		if at, ok := failed[env.ID]; ok && time.Since(at) < findingsRetry {
			continue
		}
		if active, err := d.db.HasActiveDeployment(env.ID); err != nil || active {
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, checkTimeout)
		err := d.RecordImages(rctx, env)
		cancel()
		if err != nil {
			failed[env.ID] = time.Now()
			logger.Warn(fmt.Sprintf("Reading the images of %s/%s: %v", env.App, env.Name, err))
		} else {
			delete(failed, env.ID)
		}
		if ctx.Err() != nil {
			return
		}
	}
}

// RecordImages reads which images env's current deployment runs and finds
// each in the built-in registry, by its digests and the node's platform.
func (d *Deployer) RecordImages(ctx context.Context, env *database.Environment) error {
	if env.CurrentDeploymentID == nil {
		return nil
	}
	dep, err := d.db.GetDeployment(*env.CurrentDeploymentID)
	if err != nil || dep == nil {
		return err
	}
	if dep.Spec == nil {
		return d.db.SetEnvironmentImages(env.ID, dep.ID, nil, time.Now())
	}
	server, err := d.db.ResolveServer(env.Server)
	if err != nil {
		return err
	}
	cli, err := connect(server)
	if err != nil {
		return err
	}
	defer cli.Close()
	running, err := runningImages(ctx, cli, env, dep)
	if err != nil {
		return err
	}
	images := []database.RunningImage{}
	for _, img := range running {
		inspect, _, err := cli.ImageInspectWithRaw(ctx, img.id)
		if err != nil {
			return fmt.Errorf("reading image %s: %w", img.ref, err)
		}
		platform := inspect.Os + "/" + inspect.Architecture
		if inspect.Variant != "" {
			platform += "/" + inspect.Variant
		}
		var digests []string
		for _, rd := range inspect.RepoDigests {
			if _, dg, ok := strings.Cut(rd, "@"); ok {
				digests = append(digests, dg)
			}
		}
		// With containerd's image store, the ID is the manifest or index
		digests = append(digests, img.id)
		digest, err := d.db.ScanDigest(digests, platform)
		if err != nil {
			return err
		}
		images = append(images, database.RunningImage{Service: strings.Join(img.services, ", "),
			Image: img.ref, Platform: platform, Digest: digest})
	}
	return d.db.SetEnvironmentImages(env.ID, dep.ID, images, time.Now())
}

// findingAlerts opens an alert for each environment that runs a critical
// or exploited vulnerability with a fix, and resolves the others. Previews
// come and go, and raise none.
func (d *Deployer) findingAlerts() error {
	envs, err := d.db.ListEnvironments()
	if err != nil {
		return err
	}
	keep := []string{}
	for _, env := range envs {
		if env.IsPreview {
			continue
		}
		findings, err := d.db.EnvironmentFindings(env.ID)
		if err != nil {
			return err
		}
		var exploited, critical []string
		for _, f := range findings {
			if !f.Alerting() {
				continue
			}
			name := f.VulnID + " in " + f.PkgName + " (fixed in " + f.FixedVersion + ")"
			if f.KEV != nil {
				exploited = append(exploited, name)
			} else {
				critical = append(critical, name)
			}
		}
		if len(exploited)+len(critical) == 0 {
			continue
		}
		subject := env.App + "/" + env.Name
		keep = append(keep, subject)
		severity, msg := database.AlertWarning, ""
		if len(exploited) > 0 {
			severity = database.AlertCritical
			msg = fmt.Sprintf("%s runs %s exploited in the wild: %s", subject, count(len(exploited), "vulnerability", "vulnerabilities"), firstOf(exploited, 3))
			if len(critical) > 0 {
				msg += fmt.Sprintf(", and %s", count(len(critical), "critical one", "critical ones"))
			}
		} else {
			msg = fmt.Sprintf("%s runs %s: %s", subject, count(len(critical), "critical vulnerability", "critical vulnerabilities"), firstOf(critical, 3))
		}
		msg += ". Each has a fix: deploy with updated images."
		if err := d.db.OpenAlert(AlertImageCVE, subject, severity, msg); err != nil {
			return err
		}
	}
	return d.db.ResolveAlerts(AlertImageCVE, keep)
}

func count(n int, one, many string) string {
	if n == 1 {
		return "one " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func firstOf(list []string, n int) string {
	if len(list) <= n {
		return strings.Join(list, ", ")
	}
	return strings.Join(list[:n], ", ") + fmt.Sprintf(" and %d more", len(list)-n)
}

// fetchFeedsIfDue fetches KEV and EPSS once a day, and again 3 hours after
// a failure; offline installs keep failing quietly and go without.
func (d *Deployer) fetchFeedsIfDue(ctx context.Context, feeds *wafcandidates.Feeds) {
	state, err := d.db.GetVulnFeeds()
	if err != nil {
		logger.Error(err, "Failed to read the vulnerability feeds' state")
		return
	}
	if state != nil {
		since := time.Since(state.AttemptedAt)
		if since < feedsRetry || (state.Error == "" && since < feedsEvery) {
			return
		}
	}
	if err := FetchFeeds(ctx, d.db, feeds); err != nil {
		logger.Warn("Vulnerability feeds: " + err.Error())
	}
}

// FetchFeeds fetches KEV and EPSS now and stores them.
func FetchFeeds(ctx context.Context, db *database.DB, feeds *wafcandidates.Feeds) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	start := time.Now()
	ex, err := feeds.FetchExploitation(ctx)
	if err != nil {
		if ferr := db.FailVulnFeeds(time.Now(), err.Error()); ferr != nil {
			logger.Error(ferr, "Failed to record the vulnerability feeds' failure")
		}
		return err
	}
	intel := make(map[string]database.VulnIntel, len(ex.EPSS))
	for id, s := range ex.EPSS {
		intel[id] = database.VulnIntel{EPSS: s[0], Percentile: s[1]}
	}
	for id, k := range ex.KEV {
		v := intel[id]
		v.KEVAdded, v.Ransomware = k.Added, k.Ransomware
		intel[id] = v
	}
	if err := db.SaveVulnIntel(intel, ex.KEVVersion, ex.EPSSDate, len(ex.KEV), time.Now()); err != nil {
		return err
	}
	logger.Info(fmt.Sprintf("Vulnerability feeds: %d in KEV, %d EPSS scores, in %s", len(ex.KEV), len(ex.EPSS), time.Since(start).Round(time.Second)))
	return nil
}
