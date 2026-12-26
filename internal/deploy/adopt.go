package deploy

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/manifest"
)

// Adopting takes over containers that already run, such as a stack
// imported from Portainer, without touching them. Nothing here stops,
// removes or recreates a container or a volume: the environment and a
// deployment describing what runs are only recorded. The first deploy
// afterwards replaces the containers the usual way, under the same compose
// project and with the same volumes, so the data stays where it is.

// Adopt records an environment for containers that already run, and a
// succeeded deployment of spec as what it runs now, with lines for its
// log. The environment must not exist yet.
func (d *Deployer) Adopt(spec *manifest.Spec, a *database.Adoption, createdBy string, lines []string) (*database.Environment, *database.Deployment, error) {
	if err := spec.Validate(); err != nil {
		return nil, nil, err
	}
	if a == nil || a.Project == "" || (a.Kind != "compose" && a.Kind != "image") {
		return nil, nil, fmt.Errorf("an adoption needs a project and a kind")
	}
	if (a.Kind == "compose") != (spec.Compose != "") {
		return nil, nil, fmt.Errorf("a %s adoption can't run this spec", a.Kind)
	}
	if spec.Preview {
		return nil, nil, fmt.Errorf("previews can't adopt containers")
	}
	if _, err := d.db.ResolveServer(spec.Node); err != nil {
		return nil, nil, err
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	existing, err := d.db.GetEnvironment(spec.App, spec.Environment)
	if err != nil {
		return nil, nil, err
	}
	if existing != nil {
		return nil, nil, fmt.Errorf("%s/%s already exists; pick another name", spec.App, spec.Environment)
	}
	if busy := d.ops[spec.App+"-"+spec.Environment]; busy != "" {
		return nil, nil, fmt.Errorf("%s/%s is busy: %s", spec.App, spec.Environment, busy)
	}

	env, err := d.db.UpsertEnvironment(spec)
	if err != nil {
		return nil, nil, err
	}
	// Nothing ran yet; a half-recorded environment goes again, so trying
	// again starts afresh
	undo := func(err error) (*database.Environment, *database.Deployment, error) {
		if delErr := d.db.DeleteEnvironment(env.ID); delErr != nil {
			logger.Error(delErr, "Failed to remove a half-adopted environment")
		}
		return nil, nil, err
	}
	if a.At.IsZero() {
		a.At = time.Now().UTC()
	}
	if err := d.db.SetAdoption(env.ID, a); err != nil {
		return undo(err)
	}
	dep, err := d.db.CreateDeployment(env, spec, createdBy)
	if err != nil {
		return undo(err)
	}
	for _, line := range lines {
		if err := d.db.AppendDeploymentLog(dep.ID, line); err != nil {
			return undo(err)
		}
	}
	if err := d.db.SetDeploymentStatus(dep.ID, database.DeploymentSucceeded, "took over what runs, without restarting it"); err != nil {
		return undo(err)
	}
	if err := d.db.SetCurrentDeployment(env.ID, dep.ID); err != nil {
		return undo(err)
	}
	if env, err = d.db.GetEnvironment(spec.App, spec.Environment); err != nil {
		return nil, nil, err
	}
	dep, err = d.db.GetDeployment(dep.ID)
	return env, dep, err
}

// BackupAndVerify backs up an environment now and waits for it, then reads
// every archive back whole. want names volumes the backup must hold: a
// backup that leaves one out fails. Its containers stop while it runs.
func (d *Deployer) BackupAndVerify(ctx context.Context, env *database.Environment, createdBy, reason string, want []string, log printer) (*database.Backup, error) {
	server, err := d.db.ResolveServer(env.Server)
	if err != nil {
		return nil, err
	}
	if err := d.claim(env.App, env.Name, "a backup is in progress"); err != nil {
		return nil, err
	}
	defer d.release(env.App, env.Name)
	cli, err := connect(server)
	if err != nil {
		return nil, err
	}
	defer cli.Close()

	current, err := d.runningDeployment(env.App, env.Name)
	if err != nil {
		return nil, err
	}
	stack, err := d.hasStackDir(env.App, env.Name, 0)
	if err != nil {
		return nil, err
	}
	plan, err := planBackup(ctx, cli, server, workloadOf(env), stack)
	if err != nil {
		return nil, fmt.Errorf("planning the backup: %w", err)
	}
	covered := map[string]bool{}
	for _, item := range plan.items {
		covered[item.Name] = true
	}
	missing := []string{}
	for _, name := range want {
		if !covered[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("the backup wouldn't hold %s", strings.Join(missing, ", "))
	}
	if len(plan.items) == 0 {
		return nil, nil
	}

	b, err := d.recordBackup(plan, backupMeta{reason: reason, createdBy: createdBy, current: current})
	if err != nil {
		return nil, err
	}
	if err := d.runBackup(ctx, cli, plan, b, log); err != nil {
		return nil, err
	}
	if b, err = d.db.GetBackup(b.ID); err != nil {
		return nil, err
	}
	if b == nil || b.Status != database.BackupSucceeded {
		return nil, fmt.Errorf("the backup didn't finish")
	}

	// Read back: each archive decompresses whole and lists as a tarball
	files := []string{}
	for _, item := range b.Items {
		if !validArchiveName(item.File) {
			return nil, fmt.Errorf("backup #%d has an invalid archive %q", b.ID, item.File)
		}
		files = append(files, item.File)
	}
	out, err := runHelper(ctx, cli, readsFiles, []string{b.Path + ":/backup:ro"},
		append([]string{"sh", "-c", `cd /backup && for f in "$@"; do gzip -t "$f" && tar -tzf "$f" > /dev/null && echo "ok $f" || exit 1; done`, "sh"}, files...)...)
	if err != nil {
		return nil, fmt.Errorf("checking backup #%d: %w", b.ID, err)
	}
	if got := strings.Count(out, "ok "); got != len(files) {
		return nil, fmt.Errorf("checking backup #%d: %d of %d archives read back", b.ID, got, len(files))
	}
	log.Printf("Checked backup #%d: its %d %s read back whole", b.ID, len(files), plural(len(files), "archive", "archives"))
	return b, nil
}

// WaitDeployment waits for a deployment to finish and returns it.
func (d *Deployer) WaitDeployment(ctx context.Context, id int64) (*database.Deployment, error) {
	for {
		dep, err := d.db.GetDeployment(id)
		if err != nil {
			return nil, err
		}
		if dep == nil {
			return nil, fmt.Errorf("deployment #%s not found", strconv.FormatInt(id, 10))
		}
		if dep.Status == database.DeploymentSucceeded || dep.Status == database.DeploymentFailed {
			return dep, nil
		}
		select {
		case <-ctx.Done():
			return dep, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
