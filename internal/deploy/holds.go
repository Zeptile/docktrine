package deploy

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/docker/docker/client"
)

// Deploy holds: an environment with its hold on refuses to deploy images
// with a critical or exploited vulnerability that has a fix (as the
// image-cve alert, EnvFinding.Alerting), unless the risk of that CVE was
// accepted there and hasn't expired. The check runs once the images are on
// the node and before any container changes, so it sees exactly what would
// run: a pulled image is found in the built-in registry by its digests and
// the node's platform, as findings.go does for running images. Images the
// registry doesn't have aren't scanned, and pass.

const (
	// How long a deploy waits for the scan of an image pushed just before
	holdScanWait = 5 * time.Minute
	holdScanPoll = 2 * time.Second
)

// HoldError is a deploy refused by its environment's hold.
type HoldError struct {
	App, Env string
	Findings []database.EnvFinding
}

func (e *HoldError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "held: %s/%s's deploy hold refuses %s:", e.App, e.Env,
		count(len(e.Findings), "critical or exploited vulnerability with a fix", "critical or exploited vulnerabilities with a fix"))
	ids := []string{}
	for _, f := range e.Findings {
		b.WriteString("\n  - " + describeHeld(f))
		if !contains(ids, f.VulnID) {
			ids = append(ids, f.VulnID)
		}
	}
	fmt.Fprintf(&b, "\nTo fix: update the images to the fixed versions and deploy again.")
	fmt.Fprintf(&b, "\nTo deploy anyway, accept the risk (who, why and until when go in the audit log):\n  docktrine waf accept %s %s %s --reason \"...\" --for 30d",
		e.App, e.Env, strings.Join(ids, " "))
	b.WriteString("\n  or on the environment's Vulnerabilities tab, or with the accept_risk MCP tool.")
	return b.String()
}

func describeHeld(f database.EnvFinding) string {
	s := fmt.Sprintf("%s (%s) in %s %s, fixed in %s", f.VulnID, strings.ToLower(f.Severity), f.PkgName, f.InstalledVersion, f.FixedVersion)
	if f.KEV != nil {
		s += ", exploited in the wild"
	}
	if f.EPSS > 0 {
		s += fmt.Sprintf(", EPSS %.0f%%", f.EPSS*100)
	}
	where := f.Services
	if len(where) == 0 {
		where = f.Images
	}
	if len(where) > 0 {
		s += " [" + strings.Join(where, ", ") + "]"
	}
	return s
}

// HeldFindings splits the findings of images into those env's hold
// refuses and those it lets through because their risk is accepted.
func (d *Deployer) HeldFindings(envID int64, images []database.HeldImage, now time.Time) (held, accepted []database.EnvFinding, err error) {
	findings, err := d.db.ImagesFindings(images)
	if err != nil {
		return nil, nil, err
	}
	acceptances, err := d.db.ActiveAcceptances(envID, now)
	if err != nil {
		return nil, nil, err
	}
	for _, f := range findings {
		if !f.Alerting() {
			continue
		}
		if a, ok := acceptances[f.VulnID]; ok {
			f.Accepted = &a
			accepted = append(accepted, f)
			continue
		}
		held = append(held, f)
	}
	return held, accepted, nil
}

// heldImage is an image a deploy is about to start, as the node has it.
type heldImage struct {
	ref      string
	services []string
}

// checkHold refuses the deploy when t's environment holds and the images,
// already on the node, have what it refuses.
func (d *Deployer) checkHold(ctx context.Context, cli *client.Client, t target, refs []heldImage, log *deployLog) error {
	if t.holdEnv == 0 {
		return nil
	}
	hold, err := d.db.GetDeployHold(t.holdEnv)
	if err != nil || !hold.Enabled {
		return err
	}
	if !d.cfg.ImageScanning {
		log.Printf("Deploy hold: image scanning is off, so images aren't checked")
		return nil
	}
	var images []database.HeldImage
	for _, r := range refs {
		inspect, _, err := cli.ImageInspectWithRaw(ctx, r.ref)
		if err != nil {
			// Built on the node as it starts: not from the registry
			continue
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
		digests = append(digests, inspect.ID)
		digest, err := d.db.ScanDigest(digests, platform)
		if err != nil {
			return err
		}
		if digest == "" {
			log.Printf("Deploy hold: %s isn't in Docktrine's registry, so it isn't scanned", r.ref)
			continue
		}
		scanned, err := d.waitScan(ctx, digest, r.ref, log)
		if err != nil {
			return err
		}
		if !scanned {
			continue
		}
		images = append(images, database.HeldImage{Service: strings.Join(r.services, ", "), Image: r.ref, Digest: digest})
	}
	held, accepted, err := d.HeldFindings(t.holdEnv, images, time.Now())
	if err != nil {
		return err
	}
	for _, f := range accepted {
		log.Printf("Deploy hold: %s accepted by %s until %s: %s", f.VulnID, f.Accepted.AcceptedBy,
			f.Accepted.ExpiresAt.Format("2006-01-02 15:04 MST"), f.Accepted.Reason)
	}
	if len(held) > 0 {
		return &HoldError{App: t.spec.App, Env: t.spec.Environment, Findings: held}
	}
	switch {
	case len(accepted) > 0:
		log.Printf("Deploy hold: passes, with %s", count(len(accepted), "accepted risk", "accepted risks"))
	case len(images) > 0:
		log.Printf("Deploy hold: no critical or exploited vulnerability with a fix in %s", count(len(images), "scanned image", "scanned images"))
	}
	return nil
}

// waitScan waits for the scan of an image pushed just before the deploy.
// False when it can't be judged: the scan failed, or took too long.
func (d *Deployer) waitScan(ctx context.Context, digest, ref string, log *deployLog) (bool, error) {
	deadline := time.Now().Add(holdScanWait)
	waiting := false
	for {
		scan, err := d.db.GetImageScan(digest)
		if err != nil {
			return false, err
		}
		if scan != nil && scan.ScannedAt != nil {
			return true, nil
		}
		if scan != nil && scan.Error != "" {
			log.Printf("Deploy hold: the scan of %s failed (%s), so it isn't checked", ref, scan.Error)
			return false, nil
		}
		if time.Now().After(deadline) {
			log.Printf("Deploy hold: %s wasn't scanned within %s, so it isn't checked", ref, holdScanWait)
			return false, nil
		}
		if !waiting {
			log.Printf("Deploy hold: waiting for the scan of %s", ref)
			waiting = true
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(holdScanPoll):
		}
	}
}
