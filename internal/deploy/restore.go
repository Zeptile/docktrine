package deploy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/storage/destinations"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
)

// RestoreOptions is how a backup is restored.
type RestoreOptions struct {
	// The node to restore it on; empty for where the environment is now, or
	// was (RestoreNode)
	Node string
	// Only from this place: a destination's name, or destinations.OwnNode for
	// the node that it was taken on. Empty for the first that has it
	From string
	// Deploy what ran when it was taken again, so the code matches the data
	Redeploy  bool
	CreatedBy string
	// They may use host access on that node
	HostAccess bool
	// The repositories they may pull; nil for all
	Pull func(repo string) bool
}

// RestoreResult says what a restore did.
type RestoreResult struct {
	Backup *database.Backup `json:"backup"`
	// Where the data is now
	Node string `json:"node"`
	// The redeploy of the deployment the backup was taken with, if asked for
	Deployment *database.Deployment `json:"deployment,omitempty"`
	Message    string               `json:"message"`
}

// RestoreNode is where a backup is restored: the node with this name, or
// without one where its environment is, or where the backup was taken when
// that no longer exists.
func (d *Deployer) RestoreNode(b *database.Backup, node string) (*database.Server, error) {
	if node != "" {
		return d.db.ResolveServer(node)
	}
	node = b.Server
	if e, err := d.db.GetEnvironment(b.App, b.Environment); err != nil {
		return nil, err
	} else if e != nil {
		if node, err = d.nodeOf(e); err != nil {
			return nil, err
		}
	}
	server, err := d.db.ResolveServer(node)
	if err != nil {
		return nil, fmt.Errorf("%w. Say on which node to restore it", err)
	}
	return server, nil
}

// nodeOf is the name of the node that an environment is on, also when that
// isn't in Docktrine any more.
func (d *Deployer) nodeOf(e *database.Environment) (string, error) {
	if e.Server != "" {
		return e.Server, nil
	}
	server, err := d.db.ResolveServer("")
	if err != nil {
		return "", err
	}
	return server.Name, nil
}

// checkRestorable refuses a backup that didn't finish or whose record can't be
// right.
func checkRestorable(b *database.Backup) error {
	if b.Status != database.BackupSucceeded && b.Status != database.BackupElsewhere {
		return fmt.Errorf("backup #%d didn't finish, so it can't be restored", b.ID)
	}
	if !validBackupPath(b.Path) {
		return fmt.Errorf("backup #%d has an invalid directory %q", b.ID, b.Path)
	}
	for _, item := range b.Items {
		if !validArchiveName(item.File) {
			return fmt.Errorf("backup #%d has an invalid archive %q", b.ID, item.File)
		}
		if item.Kind == database.BackupItemStack && !validStackDir(item.Name, b.App+"-"+b.Environment) {
			return fmt.Errorf("backup #%d has an invalid stack directory %q", b.ID, item.Name)
		}
		if item.Kind == database.BackupItemVolume && !volumeNamePattern.MatchString(item.Name) {
			return fmt.Errorf("backup #%d has an invalid volume name %q", b.ID, item.Name)
		}
	}
	return nil
}

// checkFrom refuses a place that doesn't have the backup.
func (d *Deployer) checkFrom(b *database.Backup, from string) error {
	if from == "" || from == destinations.OwnNode && b.Status == database.BackupSucceeded {
		return nil
	}
	copies, err := d.db.CopiesOfBackup(b.ID)
	if err != nil {
		return err
	}
	for _, c := range copies {
		if c.Destination == from && c.Status == database.CopySucceeded {
			return nil
		}
	}
	if from == destinations.OwnNode {
		from = b.Server
	}
	return fmt.Errorf("backup #%d isn't in %s", b.ID, from)
}

// Restore replaces an environment's volumes, and its stack directory, with
// a backup's. Its containers are stopped first. With Redeploy, the
// deployment that ran when the backup was taken is deployed again, so the
// code matches the data; otherwise the stopped containers start again.
//
// On another node than the environment is on, as when that one is gone, it
// makes them there, and Redeploy is what moves the environment. Until the data
// is there, whatever runs on the old node goes on.
func (d *Deployer) Restore(b *database.Backup, o RestoreOptions) (*RestoreResult, error) {
	if err := checkRestorable(b); err != nil {
		return nil, err
	}
	if o.Redeploy && b.Spec == nil {
		return nil, fmt.Errorf("backup #%d doesn't record what ran when it was taken, so it can only be restored without redeploying", b.ID)
	}
	if err := d.checkFrom(b, o.From); err != nil {
		return nil, err
	}
	server, err := d.RestoreNode(b, o.Node)
	if err != nil {
		return nil, err
	}
	var spec *manifest.Spec
	if b.Spec != nil {
		copied := *b.Spec
		spec = &copied
		if server.Name != b.Server {
			if spec.ReplicaKeys().Replicated() {
				return nil, fmt.Errorf("%s/%s ran several replicas when backup #%d was taken, so it can't be restored on one other node", b.App, b.Environment, b.ID)
			}
			spec.Node, spec.Nodes = server.Name, nil
		}
	}
	if o.Redeploy && !o.HostAccess {
		on, err := d.db.ResolveServer(spec.Node)
		if err != nil {
			return nil, err
		}
		reasons, err := d.allReasons(spec, []string{on.Name})
		if err != nil {
			return nil, err
		}
		if len(reasons) > 0 {
			return nil, hostAccessError(reasons)
		}
	}
	if o.Redeploy {
		if err := d.CheckPull(o.Pull, append(rawComposeImages(spec.Compose), spec.Image)...); err != nil {
			return nil, err
		}
	}
	if err := d.claim(b.App, b.Environment, "a restore is in progress"); err != nil {
		return nil, err
	}
	released := false
	release := func() {
		if !released {
			released = true
			d.release(b.App, b.Environment)
		}
	}
	defer release()

	// Now that nobody else moves it
	env, err := d.db.GetEnvironment(b.App, b.Environment)
	if err != nil {
		return nil, err
	}
	// Where it is now
	from := server.Name
	if env != nil {
		if from, err = d.nodeOf(env); err != nil {
			return nil, err
		}
	}
	moves := from != server.Name
	if moves && env.Replicated() {
		return nil, fmt.Errorf("%s/%s runs several replicas: scale it to 1 before restoring it on another node", b.App, b.Environment)
	}

	cli, err := connect(server)
	if err != nil {
		return nil, err
	}
	defer cli.Close()
	ctx, cancel := context.WithTimeout(context.Background(), backupTimeout)
	defer cancel()
	if err := reachable(ctx, cli); err != nil {
		return nil, fmt.Errorf("%s can't be reached, so nothing was changed: %w. If it's gone, restore the backup on another node", server.Name, err)
	}

	log := serverLog{prefix: fmt.Sprintf("restore of backup #%d to %s/%s on %s: ", b.ID, b.App, b.Environment, server.Name)}
	started := time.Now()

	w := newWorkload(b.App, b.Environment, nil)
	if env != nil {
		w = workloadOf(env)
	}
	if server.Name != b.Server {
		if err := checkVolumesFree(ctx, cli, w, moves, server, b); err != nil {
			return nil, err
		}
	}
	// Everything is there and was read whole before the app stops
	archives, done, err := d.fetchBackup(ctx, cli, server, b, o.From, log)
	if err != nil {
		return nil, err
	}
	defer done()
	containers, err := environmentContainers(ctx, cli, w)
	if err != nil {
		return nil, err
	}
	stopped, err := stopRunning(ctx, cli, containers)
	if len(stopped) > 0 {
		log.Printf("Stopped %s", containerNames(stopped))
	}
	if err == nil {
		err = d.unpack(ctx, cli, archives, b, log)
	}
	// Without a redeploy, or when restoring fails, what ran starts again
	if (err != nil || !o.Redeploy) && len(stopped) > 0 {
		if err := startAll(cli, stopped); err != nil {
			log.Printf("WARNING: %v", err)
		}
	}
	if err != nil {
		return nil, err
	}
	if err := d.db.SetBackupRestored(b.ID); err != nil {
		return nil, err
	}

	res := &RestoreResult{Backup: b, Node: server.Name}
	where := ""
	if moves || server.Name != b.Server {
		where = " on " + server.Name
	}
	res.Message = fmt.Sprintf("Restored backup #%d from %s%s in %s.", b.ID, b.CreatedAt.Local().Format("Jan 2 15:04"), where, since(started))
	if left := leftBehind(b); server.Name != b.Server && left != "" {
		res.Message += " Not in the backup, so not there either: " + left + "."
	}
	if !o.Redeploy {
		switch {
		case moves:
			res.Message += fmt.Sprintf(" %s/%s itself is still on %s: deploy it to %s to use the data.", b.App, b.Environment, from, server.Name)
		case len(stopped) > 0:
			res.Message += " Its containers are starting again."
		}
		return res, nil
	}

	// From here on it mustn't run in both places
	var old *oldNode
	if moves {
		if old, err = d.stopOld(ctx, from, w, log); err != nil {
			return nil, fmt.Errorf("the data is on %s, but %s/%s can't be stopped on %s, so it wasn't deployed: %w", server.Name, b.App, b.Environment, from, err)
		}
		defer old.close()
	}
	release()
	what := "the deployment"
	if b.DeploymentID != nil {
		what = fmt.Sprintf("#%d", *b.DeploymentID)
	}
	dep, err := d.start(spec, fmt.Sprintf("%s (restoring backup #%d)", o.CreatedBy, b.ID), startOptions{skipBackup: true, hostAccess: o.HostAccess, by: Access{Pull: o.Pull}})
	if err != nil && old != nil && old.cli != nil {
		res.Message += fmt.Sprintf(" Redeploying %s didn't start: %v.", what, err)
		if err := startAll(old.cli, old.stopped); err != nil {
			res.Message += fmt.Sprintf(" On %s: %v.", from, err)
		} else {
			res.Message += fmt.Sprintf(" It runs on %s as before.", from)
		}
		return res, nil
	}
	if err != nil {
		// The data is back; what ran is stopped and shouldn't start on it
		res.Message += fmt.Sprintf(" Redeploying %s didn't start: %v. Its containers are stopped; deploy it to start them.", what, err)
		return res, nil
	}
	res.Deployment = dep
	res.Message += fmt.Sprintf(" Redeploying %s as #%d.", what, dep.ID)
	if moves {
		res.Message += " " + old.keepStopped(ctx, from, log)
	}
	if moves || server.Name != b.Server {
		res.Message += fmt.Sprintf(" If its docktrine.yaml names a node, change it to %s, or its next deploy goes back.", server.Name)
	}
	return res, nil
}

// unpack replaces what the environment has with what is in archives. Volumes
// that it made itself don't stay when it fails: they'd look like the app's
// data.
func (d *Deployer) unpack(ctx context.Context, cli *client.Client, archives string, b *database.Backup, log printer) (err error) {
	made := []string{}
	defer func() {
		if err == nil {
			return
		}
		end, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		for _, name := range made {
			if rmErr := cli.VolumeRemove(end, name, false); rmErr != nil {
				log.Printf("WARNING: volume %s is incomplete and couldn't be removed: %v", name, rmErr)
			}
		}
	}()
	for _, item := range b.Items {
		at := time.Now()
		if item.Kind == database.BackupItemVolume {
			if _, err := cli.VolumeInspect(ctx, item.Name); errdefs.IsNotFound(err) {
				// Destroyed with its volumes, or another node; create it as it
				// was. One that was taken over has no label that says whose it is
				labels := map[string]string{}
				for k, v := range item.Labels {
					labels[k] = v
				}
				labels[LabelApp], labels[LabelEnv] = b.App, b.Environment
				if _, err := cli.VolumeCreate(ctx, volume.CreateOptions{Name: item.Name, Labels: labels}); err != nil {
					return fmt.Errorf("creating volume %s: %w", item.Name, err)
				}
				made = append(made, item.Name)
			} else if err != nil {
				return err
			}
		}
		_, err := runHelper(ctx, cli, restoresFiles,
			[]string{item.Name + ":/data", archives + ":/backup:ro"},
			"sh", "-c", `test -s "/backup/$1" && find /data -mindepth 1 -maxdepth 1 -exec rm -rf {} + && tar -xzf "/backup/$1" -C /data`, "sh", item.File)
		if err != nil {
			return fmt.Errorf("restoring %s: %w", describeItem(item), err)
		}
		log.Printf("Restored %s (%s) in %s", describeItem(item), formatBytes(item.Size), since(at))
	}
	return nil
}

// checkVolumesFree refuses to write over volumes of something else, which on
// another node may have the same names.
func checkVolumesFree(ctx context.Context, cli *client.Client, w workload, moves bool, server *database.Server, b *database.Backup) error {
	list, err := cli.VolumeList(ctx, volume.ListOptions{})
	if err != nil {
		return fmt.Errorf("listing volumes: %w", err)
	}
	if moves {
		// Those it took over by name are on the node it's on
		w.adoption = nil
	}
	named := func(name string) func(*volume.Volume) bool {
		return func(v *volume.Volume) bool { return v != nil && v.Name == name }
	}
	ours := w.volumesOf(list.Volumes)
	for _, item := range b.Items {
		if item.Kind == database.BackupItemVolume && slices.ContainsFunc(list.Volumes, named(item.Name)) && !slices.ContainsFunc(ours, named(item.Name)) {
			return fmt.Errorf("%s has a volume %s that isn't %s/%s's, so nothing was changed. Remove or rename it there, or restore on another node", server.Name, item.Name, b.App, b.Environment)
		}
	}
	return nil
}

// leftBehind names what a backup doesn't have and another node won't either.
func leftBehind(b *database.Backup) string {
	names := []string{}
	for _, s := range b.Skipped {
		// Docker's own socket and the like are on every node
		if !strings.HasSuffix(s.Source, ".sock") && !slices.Contains(names, s.Source) {
			names = append(names, s.Source)
		}
	}
	return strings.Join(names, ", ")
}

// oldNode is where an environment was before a restore on another node.
type oldNode struct {
	// nil when it doesn't answer
	cli     *client.Client
	stopped []types.Container
	all     []types.Container
}

func (o *oldNode) close() {
	if o.cli != nil {
		o.cli.Close()
	}
}

// stopOld stops an environment on the node it's moving from, if that answers.
func (d *Deployer) stopOld(ctx context.Context, name string, w workload, log printer) (_ *oldNode, err error) {
	server, err := d.db.GetServerByName(name)
	if err != nil {
		return nil, err
	}
	if server == nil {
		return &oldNode{}, nil
	}
	cli, err := connect(server)
	if err != nil {
		return nil, err
	}
	o := &oldNode{cli: cli}
	if err := reachable(ctx, cli); err != nil {
		log.Printf("%s doesn't answer: %v", server.Name, err)
		cli.Close()
		return &oldNode{}, nil
	}
	if o.all, err = environmentContainers(ctx, cli, w); err == nil {
		o.stopped, err = stopRunning(ctx, cli, o.all)
	}
	if err != nil {
		err = errors.Join(err, startAll(cli, o.stopped))
		cli.Close()
		return nil, err
	}
	if len(o.stopped) > 0 {
		log.Printf("Stopped %s on %s", containerNames(o.stopped), server.Name)
	}
	return o, nil
}

// keepStopped makes sure that a restart of the old node doesn't start the
// containers again, and says what is left there.
func (o *oldNode) keepStopped(ctx context.Context, name string, log printer) string {
	if o.cli == nil {
		return fmt.Sprintf("%s doesn't answer: if it comes back, the app's old containers start there again, on the old data. Stop them then.", name)
	}
	if len(o.all) == 0 {
		return "Nothing of it ran on " + name + "."
	}
	for _, c := range o.all {
		if _, err := o.cli.ContainerUpdate(ctx, c.ID, container.UpdateConfig{RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled}}); err != nil {
			log.Printf("WARNING: %s on %s may start again with the node: %v", containerName(c), name, err)
		}
	}
	return fmt.Sprintf("On %s its containers are stopped, and its volumes are still there.", name)
}
