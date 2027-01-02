package deploy

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/limits"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/storage"
	"github.com/Zeptile/docktrine/internal/storage/destinations"
	"github.com/Zeptile/docktrine/internal/storage/sending"
	"github.com/Zeptile/docktrine/internal/storage/storagekeys"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
)

// Backups in destinations, as well as or in place of those on the app's own
// node (backup.go). Each is a copy with a row and a uid of its own, and its
// objects are below that uid: one for each archive, and then list. A copy
// without its list isn't one.
//
// The design is in docs/roadmap/blob-storage-details.md, "Volume backups".

const (
	// How often what was left is tried again, such as deleting from a
	// destination that didn't answer
	settleEvery = 10 * time.Minute
	// Uploads without a new part for so long are ended
	uploadsKept = 24 * time.Hour
	listName    = "list"
	maxList     = 16 << 20
)

// vault is a destination that is open, for this install's objects.
type vault struct {
	name    string
	store   storage.Store
	sealed  *storage.Encrypted
	keys    storage.Keys
	install string
	// For links: where they go, and its certificate if that's a private one
	address, ca string
	// The node can't connect to it
	away bool
}

func (v *vault) object(uid, name string) string { return v.install + "/backups/" + uid + "/" + name }

// openVault opens a destination. It connects to nothing yet.
func (d *Deployer) openVault(id int64) (*vault, error) {
	dest, err := d.db.StorageDestinationByID(id)
	if err != nil {
		return nil, err
	}
	v := &vault{name: dest.Name}
	if v.install, err = d.db.InstallUID(); err != nil {
		return nil, err
	}
	if v.keys, err = storagekeys.LoadForWriting(d.db, d.box); err != nil {
		return nil, err
	}
	if v.store, err = d.openStore(dest); err != nil {
		return nil, err
	}
	if dest.Kind == database.DestinationS3 {
		var place storage.S3Place
		if err := json.Unmarshal(dest.Settings, &place); err != nil {
			return nil, err
		}
		v.address, v.ca = place.Endpoint, place.CACert
	}
	v.sealed, err = storage.NewEncrypted(v.store, v.install, v.keys)
	return v, err
}

// Beside it nothing is there when a node's disk isn't mounted (nodedisk.go)
const aboutName = "about.json"

// about says whose the objects are and in which format.
type about struct {
	Version int    `json:"version"`
	Install string `json:"install"`
}

// prepare makes sure that the destination answers and that this version may
// write to it.
func (v *vault) prepare(ctx context.Context) error {
	name := v.install + "/" + aboutName
	body, _, err := v.store.Get(ctx, name, 0, storage.End)
	if errors.Is(err, storage.ErrNotFound) {
		text, err := json.Marshal(about{Version: 1, Install: v.install})
		if err != nil {
			return err
		}
		return v.store.Put(ctx, name, int64(len(text)), bytes.NewReader(text))
	}
	if err != nil {
		return err
	}
	defer body.Close()
	var is about
	if err := json.NewDecoder(io.LimitReader(body, 64<<10)).Decode(&is); err != nil {
		return fmt.Errorf("reading %s: %w", name, err)
	}
	if is.Version != 1 || is.Install != v.install {
		return fmt.Errorf("%s is used by a newer Docktrine, in a format that isn't known here", v.name)
	}
	return nil
}

// copyList is the object that makes a copy whole. With it alone, the backup's
// row can be made again.
type copyList struct {
	Version int              `json:"version"`
	Backup  database.Backup  `json:"backup"`
	Objects []storage.Stored `json:"objects"`
}

// readList gives ErrNotFound when the copy was never finished.
func (v *vault) readList(ctx context.Context, uid string) (*copyList, error) {
	body, o, err := v.sealed.Get(ctx, v.object(uid, listName), 0, storage.End)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	if o.Size > maxList {
		return nil, fmt.Errorf("the list of the copy has %d bytes", o.Size)
	}
	// All of it, as only the end says that it's whole
	text, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}
	var l copyList
	if err := json.Unmarshal(text, &l); err != nil {
		return nil, fmt.Errorf("reading the list of the copy: %w", err)
	}
	if l.Version != 1 {
		return nil, fmt.Errorf("the copy is in a format of a newer Docktrine, %d", l.Version)
	}
	return &l, nil
}

// remove deletes a copy's objects, the list first: without it the rest isn't
// offered any more, whatever happens next.
func (v *vault) remove(ctx context.Context, uid string) error {
	if len(uid) != 32 {
		return fmt.Errorf("not the ID of a copy: %q", uid)
	}
	if err := v.store.Delete(ctx, v.object(uid, listName)); err != nil {
		return err
	}
	names := []string{}
	for o, err := range storage.All(ctx, v.store, v.object(uid, "")) {
		if err != nil {
			return err
		}
		names = append(names, o.Name)
	}
	if len(names) == 0 {
		return nil
	}
	return v.store.Delete(ctx, names...)
}

// copying is a backup on its way from its node to destinations, while the app
// runs again.
type copying struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// joined is errors.Join on one line, as messages are shown.
func joined(errs ...error) error {
	all := slices.DeleteFunc(slices.Clone(errs), func(err error) bool { return err == nil })
	switch len(all) {
	case 0:
		return nil
	case 1:
		return all[0]
	}
	return fmt.Errorf("%w; %w", all[0], joined(all[1:]...))
}

// beginCopies records a copy for each destination a backup goes to.
func (d *Deployer) beginCopies(b *database.Backup, places []database.BackupPlace) ([]*database.BackupCopy, error) {
	copies := []*database.BackupCopy{}
	for _, p := range places {
		if p.Destination == "" {
			continue
		}
		dest, err := d.db.StorageDestinationByUID(p.Destination)
		if err == nil && dest.State == database.DestinationRemoving {
			err = database.ErrNoDestination
		}
		if errors.Is(err, database.ErrNoDestination) {
			logger.Warn(fmt.Sprintf("Backups of %s/%s should go to a destination that is gone", b.App, b.Environment))
			continue
		}
		if err != nil {
			return copies, err
		}
		c := &database.BackupCopy{UID: database.NewUID(), BackupID: b.ID, DestinationID: dest.ID, Destination: dest.Name}
		if err := d.db.AddBackupCopy(c); err != nil {
			return copies, err
		}
		copies = append(copies, c)
	}
	return copies, nil
}

func (d *Deployer) failCopy(c *database.BackupCopy, err error, leftovers bool) {
	if dbErr := d.db.SetCopyFailed(c.UID, err.Error(), leftovers); dbErr != nil {
		logger.Error(dbErr, "Failed to record that a copy of a backup failed")
	}
}

// writeCopy sends a backup to one destination and says which archives it has
// there. archives says that they are on the node already; otherwise the
// volumes are read, and must not change meanwhile. A copy that fails is
// recorded, and removed as far as the destination answers.
func (d *Deployer) writeCopy(ctx context.Context, cli *client.Client, v *vault, c *database.BackupCopy, b *database.Backup, archives bool, log printer) (_ []database.BackupItem, err error) {
	defer func() {
		if err == nil {
			return
		}
		// Also when ctx ended
		end, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		d.failCopy(c, err, v.remove(end, c.UID) != nil)
		err = fmt.Errorf("%s: %w", v.name, err)
	}()
	started := time.Now()
	items := slices.Clone(b.Items)
	objects := []storage.Stored{}
	var size int64
	for i := range items {
		item := &items[i]
		order := sending.Order{CACert: v.ca, NoLinks: v.away}
		bind := item.Name + ":/data:ro"
		if archives {
			bind = b.Path + ":/data:ro"
			order.File, order.PartSize = "/data/"+item.File, sending.PartSize(item.ArchiveSize)
		} else {
			order.Dir, order.PartSize = "/data", sending.PartSize(item.Size)
		}
		// A new key for each try: this one never encrypts anything else
		name := strconv.Itoa(i + 1)
		if order.Key, err = v.keys.All[v.keys.Write].ForObject("backups/" + c.UID + "/" + name); err != nil {
			return nil, err
		}
		stored, err := d.sendFromNode(ctx, cli, v.store, v.object(c.UID, name), bind, order)
		if err != nil {
			return nil, fmt.Errorf("sending %s: %w", describeItem(*item), err)
		}
		if !archives {
			if item.ArchiveSize, err = storage.DataSize(stored.Size); err != nil {
				return nil, err
			}
		}
		objects = append(objects, stored)
		size += stored.Size
	}
	// Before the list: a running copy without objects can't have one
	if err := d.db.SetCopyObjects(c.UID, objects, size); err != nil {
		return nil, err
	}
	whole := *b
	whole.Items, whole.Copies = items, nil
	list, err := json.Marshal(copyList{Version: 1, Backup: whole, Objects: objects})
	if err != nil {
		return nil, err
	}
	if err := v.sealed.Put(ctx, v.object(c.UID, listName), int64(len(list)), bytes.NewReader(list)); err != nil {
		return nil, err
	}
	if err := d.db.SetCopySucceeded(c.UID, nil); err != nil {
		return nil, err
	}
	log.Printf("Backup #%d is in %s too, encrypted: %s in %s", b.ID, v.name, formatBytes(size), since(started))
	return items, nil
}

// sendFromNode runs the helper that packs, encrypts and sends, and is its
// other end.
func (d *Deployer) sendFromNode(ctx context.Context, cli *client.Client, store storage.Store, name, bind string, order sending.Order) (stored storage.Stored, err error) {
	err = d.withSender(ctx, cli, []string{bind}, func(c sending.Conn) (err error) {
		stored, err = sending.Receive(ctx, c, store, name, order)
		return err
	})
	return stored, err
}

// attached is the connection to a helper of the agent's image.
type attached = sending.Conn

// withSender starts the helper that sends and hands over its connection. The
// helper goes when Docktrine does.
func (d *Deployer) withSender(ctx context.Context, cli *client.Client, binds []string, use func(sending.Conn) error) error {
	conn, end, err := d.startHelper(ctx, cli, "send", &container.HostConfig{Binds: binds}, readsFiles)
	if err != nil {
		return err
	}
	defer end()
	defer conn.Close()
	return use(conn)
}

// startHelper starts the agent's image in one of its modes, with what host
// mounts. It ends when the connection does; end removes it in any case.
func (d *Deployer) startHelper(ctx context.Context, cli *client.Client, mode string, host *container.HostConfig, capabilities []string) (_ attached, end func(), err error) {
	host.AutoRemove = true
	// What the image declares and this has no use for (ingresssocket.go)
	host.Tmpfs = map[string]string{"/var/lib/docktrine-wg": "ro,size=4k"}
	// Or a backup that goes through Docktrine is also in the node's logs
	host.LogConfig = container.LogConfig{Type: "none"}
	created, err := cli.ContainerCreate(ctx, &container.Config{
		Image: d.cfg.AgentImage, Cmd: []string{mode}, Labels: map[string]string{LabelRole: "helper"},
		// The order comes this way: it may have a key in it, which `docker
		// inspect` shouldn't show
		OpenStdin: true, StdinOnce: true, AttachStdin: true, AttachStdout: true, AttachStderr: true,
	}, limits.Helper(host, capabilities...), nil, nil, "")
	if err != nil {
		return attached{}, nil, fmt.Errorf("creating the helper container: %w", err)
	}
	end = func() { removeContainer(cli, created.ID) }
	conn, err := cli.ContainerAttach(ctx, created.ID, container.AttachOptions{Stream: true, Stdin: true, Stdout: true, Stderr: true})
	if err != nil {
		end()
		return attached{}, nil, fmt.Errorf("connecting to the helper container: %w", err)
	}
	if err := cli.ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
		conn.Close()
		end()
		return attached{}, nil, fmt.Errorf("starting the helper container: %w", err)
	}
	data, toData := io.Pipe()
	talk, toTalk := io.Pipe()
	go func() {
		_, err := stdcopy.StdCopy(toData, toTalk, conn.Reader)
		toData.CloseWithError(err)
		toTalk.CloseWithError(err)
	}()
	return attached{In: conn.Conn, Data: data, Talk: talk, Close: func() {
		conn.Close()
		data.CloseWithError(io.ErrClosedPipe)
		talk.CloseWithError(io.ErrClosedPipe)
	}}, end, nil
}

// openAll opens the destinations of copies, before the app is stopped for
// them. Those that don't answer fail, and are left out.
func (d *Deployer) openAll(ctx context.Context, cli *client.Client, copies []*database.BackupCopy) (open []*database.BackupCopy, vaults []*vault, err error) {
	if err := ensureAgentImage(ctx, cli, d.cfg.AgentImage); err != nil {
		for _, c := range copies {
			d.failCopy(c, err, false)
		}
		return nil, nil, err
	}
	failed := []error{}
	for _, c := range copies {
		v, err := d.openVault(c.DestinationID)
		if err == nil {
			err = v.prepare(ctx)
		}
		if err == nil && v.store.Provides().Links {
			// Now, and not for each part while the app is down
			if far := d.withSender(ctx, cli, nil, func(c sending.Conn) error { return sending.Reach(ctx, c, v.address, v.ca) }); far != nil {
				v.away = true
				logger.Info(fmt.Sprintf("Backups to %s go through Docktrine, as the node can't connect to it: %v", v.name, far))
			}
		}
		if err != nil {
			d.failCopy(c, err, false)
			failed = append(failed, fmt.Errorf("%s: %w", c.Destination, err))
			continue
		}
		open, vaults = append(open, c), append(vaults, v)
	}
	return open, vaults, joined(failed...)
}

// copyLater sends a backup that is on its node to destinations, in the
// background: the app runs again, and a deploy needn't wait.
func (d *Deployer) copyLater(server *database.Server, id int64, copies []*database.BackupCopy) {
	ctx, cancel := context.WithTimeout(context.Background(), backupTimeout)
	running := &copying{cancel: cancel, done: make(chan struct{})}
	d.mu.Lock()
	d.copies[id] = running
	d.mu.Unlock()
	d.running.Go(func() {
		var log printer = serverLog{prefix: fmt.Sprintf("backup #%d: ", id)}
		b, err := d.copyNow(ctx, server, id, copies, log)
		cancel()
		d.mu.Lock()
		delete(d.copies, id)
		d.mu.Unlock()
		close(running.done)
		if err != nil {
			log.Printf("FAILED elsewhere, and is on %s: %v", server.Name, err)
		}
		if b != nil {
			d.pruneElsewhere(context.Background(), b.App, b.Environment, log)
		}
	})
}

func (d *Deployer) copyNow(ctx context.Context, server *database.Server, id int64, copies []*database.BackupCopy, log printer) (*database.Backup, error) {
	failAll := func(err error) error {
		for _, c := range copies {
			d.failCopy(c, err, false)
		}
		return err
	}
	b, err := d.db.GetBackup(id)
	if err != nil || b == nil {
		return nil, failAll(errors.Join(errors.New("the backup's record can't be read"), err))
	}
	cli, err := connect(server)
	if err != nil {
		return b, failAll(err)
	}
	defer cli.Close()
	open, vaults, err := d.openAll(ctx, cli, copies)
	failed := []error{err}
	for i, c := range open {
		if _, err := d.writeCopy(ctx, cli, vaults[i], c, b, true, log); err != nil {
			failed = append(failed, err)
		}
	}
	return b, joined(failed...)
}

// stopCopying ends what copyLater does for a backup, and waits for it.
func (d *Deployer) stopCopying(id int64) {
	d.mu.Lock()
	running := d.copies[id]
	d.mu.Unlock()
	if running != nil {
		running.cancel()
		<-running.done
	}
}

// expiredCopies picks the copies in one destination that retention deletes,
// newest first: good ones beyond the newest keep that are also older than
// days, and failed ones older than a good one. The newest good one stays.
func expiredCopies(copies []database.BackupCopy, keep, days int, now time.Time) []database.BackupCopy {
	expired := []database.BackupCopy{}
	good := 0
	for _, c := range copies {
		switch c.Status {
		case database.CopySucceeded:
			good++
			if good > max(keep, 1) && !keptByAge(c.CreatedAt, days, now) {
				expired = append(expired, c)
			}
		case database.CopyFailed:
			if good > 0 {
				expired = append(expired, c)
			}
		}
	}
	return expired
}

func keptByAge(at time.Time, days int, now time.Time) bool {
	return days > 0 && now.Sub(at) < time.Duration(days)*24*time.Hour
}

// placeKeeps is how many good backups a place keeps, and for how many days.
func placeKeeps(p database.BackupPlace, otherwise int) (keep, days int) {
	switch {
	case p.Keep > 0:
		return p.Keep, p.KeepDays
	case p.KeepDays > 0:
		return 1, p.KeepDays
	}
	return otherwise, 0
}

// pruneElsewhere deletes an environment's copies beyond what each destination
// keeps.
func (d *Deployer) pruneElsewhere(ctx context.Context, app, env string, log printer) {
	warn := func(err error) { log.Printf("WARNING: couldn't look for old backups elsewhere: %v", err) }
	d.pruning.Lock()
	defer d.pruning.Unlock()
	places, err := d.db.BackupPlaces(app, env)
	if err != nil {
		warn(err)
		return
	}
	copies, err := d.db.CopiesOf(app, env)
	if err != nil {
		warn(err)
		return
	}
	current, err := d.runningDeployment(app, env)
	if err != nil {
		warn(err)
		return
	}
	otherwise := DefaultBackupsKept()
	if current != nil {
		otherwise = backupsKept(current.Spec)
	}
	for _, p := range places {
		if p.Destination == "" {
			continue
		}
		dest, err := d.db.StorageDestinationByUID(p.Destination)
		if errors.Is(err, database.ErrNoDestination) {
			continue
		}
		if err != nil {
			warn(err)
			return
		}
		there := slices.DeleteFunc(slices.Clone(copies), func(c database.BackupCopy) bool { return c.DestinationID != dest.ID })
		keep, days := placeKeeps(p, otherwise)
		for _, c := range expiredCopies(there, keep, days, time.Now()) {
			if err := d.deleteCopy(ctx, c); err != nil {
				log.Printf("WARNING: couldn't delete backup #%d from %s yet: %v", c.BackupID, dest.Name, err)
			} else if c.Status == database.CopySucceeded {
				log.Printf("Deleted backup #%d from %s, as newer ones are there", c.BackupID, dest.Name)
			}
			if err := d.forgetEmpty(c.BackupID); err != nil {
				warn(err)
			}
		}
	}
}

// deleteCopy removes a copy from its destination. Until that answered, the
// copy stays as deleting, and is tried again.
func (d *Deployer) deleteCopy(ctx context.Context, c database.BackupCopy) error {
	if c.Status != database.CopyFailed || c.Leftovers {
		if err := d.db.SetCopyDeleting(c.UID); err != nil {
			return err
		}
		v, err := d.openVault(c.DestinationID)
		if err == nil {
			ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			err = v.remove(ctx, c.UID)
		}
		if err != nil {
			return errors.Join(err, d.db.SetCopyMessage(c.UID, err.Error()))
		}
	}
	return d.db.DeleteBackupCopy(c.UID)
}

// forgetEmpty deletes the record of a backup that is nowhere any more.
func (d *Deployer) forgetEmpty(id int64) error {
	b, err := d.db.GetBackup(id)
	if err != nil || b == nil || b.Status != database.BackupElsewhere {
		return err
	}
	copies, err := d.db.CopiesOfBackup(id)
	if err != nil {
		return err
	}
	for _, c := range copies {
		if c.Status == database.CopySucceeded || c.Status == database.CopyRunning {
			return nil
		}
	}
	// What is left of its copies goes with it: see settle
	return d.db.DeleteBackup(id)
}

// StartBackups goes on with what a restart cut short, and with what a
// destination didn't answer to. Call it once, before backups can start.
func (d *Deployer) StartBackups(ctx context.Context) {
	before, err := d.db.UnsettledCopies()
	if err != nil {
		logger.Error(err, "Failed to look for interrupted copies of backups")
	}
	// Running since before the restart: nobody writes them any more
	cut := map[string]bool{}
	for _, c := range before {
		if c.Status == database.CopyRunning {
			cut[c.UID] = true
		}
	}
	d.running.Go(func() { d.startStopped(ctx) })
	go d.everyDay(ctx)
	go d.keepTrying(ctx)
	go func() {
		ticker := time.NewTicker(settleEvery)
		defer ticker.Stop()
		var swept time.Time
		for {
			d.settle(ctx, cut)
			if time.Since(swept) > uploadsKept {
				swept = time.Now()
				d.sweepUploads(ctx)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				d.startStopped(ctx)
			}
		}
	}()
}

// settle does what is left to do for copies. cut are those that were running
// before the restart.
func (d *Deployer) settle(ctx context.Context, cut map[string]bool) {
	copies, err := d.db.UnsettledCopies()
	if err != nil {
		logger.Error(err, "Failed to look for interrupted copies of backups")
		return
	}
	for _, c := range copies {
		b, err := d.db.GetBackup(c.BackupID)
		if err != nil {
			logger.Error(err, "Failed to read a backup")
			return
		}
		switch {
		case c.Status == database.CopyRunning && !cut[c.UID]:
			// On its way
			continue
		case b == nil || c.Status == database.CopyDeleting:
			err = d.deleteCopy(ctx, c)
			if err == nil && b != nil {
				err = d.forgetEmpty(b.ID)
			}
		case c.Status == database.CopyRunning:
			if err = d.settleCut(ctx, c, b); err == nil {
				delete(cut, c.UID)
			}
		case c.Status == database.CopyFailed && c.Leftovers:
			var v *vault
			if v, err = d.openVault(c.DestinationID); err == nil {
				err = v.remove(ctx, c.UID)
			}
			if err == nil {
				err = d.db.SetCopyClean(c.UID)
			}
		}
		if err != nil {
			logger.Warn(fmt.Sprintf("The copy of backup #%d in %s, %s, is tried again later: %v", c.BackupID, c.Destination, c.Status, err))
		}
	}
}

// settleCut finds out whether a copy was finished when Docktrine stopped. An
// error means that it isn't known yet.
func (d *Deployer) settleCut(ctx context.Context, c database.BackupCopy, b *database.Backup) error {
	unknown := func(err error) error {
		return errors.Join(err, d.db.SetCopyMessage(c.UID, "interrupted by server restart; whether it's whole isn't known yet: "+err.Error()))
	}
	v, err := d.openVault(c.DestinationID)
	if err != nil {
		return unknown(err)
	}
	l, err := d.wholeCopy(ctx, v, c)
	if err == nil {
		for _, o := range l.Objects {
			if err = storage.Check(ctx, v.store, o); err != nil {
				break
			}
		}
	}
	switch {
	case errors.Is(err, storage.ErrNotFound), errors.Is(err, storage.ErrDamaged):
		left := v.remove(ctx, c.UID) != nil
		return d.db.SetCopyFailed(c.UID, "interrupted by server restart", left)
	case err != nil:
		return unknown(err)
	}
	now := time.Now()
	if err := d.db.SetCopySucceeded(c.UID, &now); err != nil {
		return err
	}
	logger.Info(fmt.Sprintf("Backup #%d is whole in %s, though a restart interrupted it", b.ID, v.name))
	if b.Status != database.BackupFailed {
		return nil
	}
	// It was to be there only, and what it has wasn't recorded yet
	return d.db.FinishBackup(b.ID, database.BackupElsewhere, "", l.Backup.Items, l.Backup.Skipped)
}

// wholeCopy reads a copy's list, and compares it with what was recorded.
// ErrNotFound or ErrDamaged when there is none, or another.
func (d *Deployer) wholeCopy(ctx context.Context, v *vault, c database.BackupCopy) (*copyList, error) {
	l, err := v.readList(ctx, c.UID)
	if err != nil {
		return nil, err
	}
	var objects []storage.Stored
	if err := json.Unmarshal(c.Objects, &objects); err != nil {
		return nil, err
	}
	if len(objects) == 0 || len(objects) != len(l.Backup.Items) || !slices.Equal(objects, l.Objects) {
		return nil, fmt.Errorf("%w: its list isn't the one that was written", storage.ErrDamaged)
	}
	return l, nil
}

// startStopped starts what backups stopped and a restart kept them from
// starting again.
func (d *Deployer) startStopped(ctx context.Context) {
	left, err := d.db.StoppedByBackups()
	if err != nil {
		logger.Error(err, "Failed to look for apps that a backup stopped")
		return
	}
	for _, s := range left {
		if ctx.Err() != nil {
			return
		}
		// Someone is at it, or it ended just now
		if d.claim(s.App, s.Environment, "its containers are starting again") != nil {
			continue
		}
		err := d.startAgain(ctx, s)
		d.release(s.App, s.Environment)
		if err != nil {
			logger.Warn(fmt.Sprintf("Couldn't start %s/%s again, which an interrupted backup had stopped: %v", s.App, s.Environment, err))
		} else {
			logger.Info(fmt.Sprintf("Started %s/%s again, which an interrupted backup had stopped", s.App, s.Environment))
		}
	}
}

func (d *Deployer) startAgain(ctx context.Context, s database.StoppedByBackup) error {
	// It runs on another node by now, and not twice
	if e, err := d.db.GetEnvironment(s.App, s.Environment); err != nil {
		return err
	} else if e != nil {
		if now, err := d.nodeOf(e); err != nil {
			return err
		} else if now != s.Server {
			return d.db.SetBackupStopped(s.BackupID, nil)
		}
	}
	server, err := d.db.ResolveServer(s.Server)
	if err != nil {
		return err
	}
	cli, err := connect(server)
	if err != nil {
		return err
	}
	defer cli.Close()
	w, err := d.workloadFor(s.App, s.Environment)
	if err != nil {
		return err
	}
	// Only what is still the environment's
	all, err := environmentContainers(ctx, cli, w)
	if err != nil {
		return err
	}
	if err := startAll(cli, stoppedOf(all, s.Containers)); err != nil {
		return err
	}
	return d.db.SetBackupStopped(s.BackupID, nil)
}

// sweepUploads ends the uploads to destinations that nobody goes on with.
func (d *Deployer) sweepUploads(ctx context.Context) {
	all, err := d.db.ListStorageDestinations()
	if err != nil {
		logger.Error(err, "Failed to list destinations")
		return
	}
	for _, dest := range all {
		store, err := d.openStore(dest)
		if err != nil {
			continue
		}
		n, err := store.Sweep(ctx, time.Now().Add(-uploadsKept))
		if err != nil {
			logger.Warn(fmt.Sprintf("Unfinished uploads in %s: %v", dest.Name, err))
		} else if n > 0 {
			logger.Info(fmt.Sprintf("Ended %d unfinished uploads in %s", n, dest.Name))
		}
	}
}

// stage holds a copy's archives on the node while they are restored, in a
// volume without a name. The container that holds it ends with its
// connection, and the volume goes with the container: also when Docktrine is
// stopped in the middle.
type stage struct {
	volume string
	close  func()
}

// fetchCopy brings a copy's archives to the node, decrypted and each compared
// with its checksum. Docktrine passes them on.
// unpacked is what the data takes beside them afterwards.
func (d *Deployer) fetchCopy(ctx context.Context, cli *client.Client, c database.BackupCopy, items []database.BackupItem, unpacked int64, log printer) (_ *stage, err error) {
	at := time.Now()
	v, err := d.openVault(c.DestinationID)
	if err != nil {
		return nil, err
	}
	l, err := d.wholeCopy(ctx, v, c)
	if err != nil {
		return nil, err
	}
	if len(l.Objects) != len(items) {
		return nil, fmt.Errorf("%w: it has %d archives, not %d", storage.ErrDamaged, len(l.Objects), len(items))
	}
	s, id, err := openStage(ctx, cli)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			s.close()
		}
	}()
	if err := s.fits(ctx, cli, c.Size+unpacked); err != nil {
		return nil, err
	}
	for i, o := range l.Objects {
		if err := copyObject(ctx, cli, id, v, o, items[i].File); err != nil {
			return nil, fmt.Errorf("fetching %s: %w", describeItem(items[i]), err)
		}
	}
	log.Printf("Fetched %s from %s in %s", formatBytes(c.Size), v.name, since(at))
	return s, nil
}

// fits checks that the node has room for size bytes.
func (s *stage) fits(ctx context.Context, cli *client.Client, size int64) error {
	out, err := runHelper(ctx, cli, nil, []string{s.volume + ":/stage"}, "df", "-Pk", "/stage")
	if err != nil {
		return fmt.Errorf("measuring the node's free space: %w", err)
	}
	if free, ok := parseDfAvailable(out); ok && free < spaceNeeded(size) {
		return fmt.Errorf("not enough space on the node: the backup takes %s while it's restored, and %s are free", formatBytes(spaceNeeded(size)), formatBytes(free))
	}
	return nil
}

func openStage(ctx context.Context, cli *client.Client) (*stage, string, error) {
	if err := ensureImage(ctx, cli, helperImage); err != nil {
		return nil, "", err
	}
	created, err := cli.ContainerCreate(ctx, &container.Config{
		Image: helperImage, Cmd: []string{"sh", "-c", "read -r _"}, Labels: map[string]string{LabelRole: "helper"},
		Volumes: map[string]struct{}{"/stage": {}}, OpenStdin: true, StdinOnce: true, AttachStdin: true,
	}, limits.Helper(&container.HostConfig{NetworkMode: "none", AutoRemove: true}), nil, nil, "")
	if err != nil {
		return nil, "", fmt.Errorf("creating the helper container: %w", err)
	}
	s := &stage{close: func() {
		end, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cli.ContainerRemove(end, created.ID, container.RemoveOptions{Force: true, RemoveVolumes: true})
	}}
	conn, err := cli.ContainerAttach(ctx, created.ID, container.AttachOptions{Stream: true, Stdin: true})
	if err != nil {
		s.close()
		return nil, "", fmt.Errorf("connecting to the helper container: %w", err)
	}
	remove := s.close
	s.close = func() {
		// First, or it's in the way: both remove it
		remove()
		conn.Close()
	}
	if err := cli.ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
		s.close()
		return nil, "", fmt.Errorf("starting the helper container: %w", err)
	}
	is, err := cli.ContainerInspect(ctx, created.ID)
	if err == nil && (len(is.Mounts) != 1 || is.Mounts[0].Name == "") {
		err = errors.New("the helper container has no volume")
	}
	if err != nil {
		s.close()
		return nil, "", err
	}
	s.volume = is.Mounts[0].Name
	return s, created.ID, nil
}

// copyObject decrypts an object into a file in the stage. Any damage breaks
// the transfer off.
func copyObject(ctx context.Context, cli *client.Client, id string, v *vault, o storage.Stored, file string) error {
	size, err := storage.DataSize(o.Size)
	if err != nil {
		return err
	}
	body, _, err := v.sealed.GetStored(ctx, o, 0, storage.End)
	if err != nil {
		return err
	}
	defer body.Close()
	out, in := io.Pipe()
	var broke error
	done := make(chan struct{})
	go func() {
		defer close(done)
		w := tar.NewWriter(in)
		broke = w.WriteHeader(&tar.Header{Name: file, Mode: 0o600, Size: size, Typeflag: tar.TypeReg})
		if broke == nil {
			_, broke = io.Copy(w, body)
		}
		if broke == nil {
			broke = w.Close()
		}
		in.CloseWithError(broke)
	}()
	err = cli.CopyToContainer(ctx, id, "/stage", out, container.CopyToContainerOptions{})
	out.CloseWithError(errors.New("the node took no more"))
	<-done
	// The store's error says more than Docker's about it
	if broke != nil && !errors.Is(broke, io.ErrClosedPipe) && (err == nil || !strings.Contains(broke.Error(), "the node took no more")) {
		return broke
	}
	return err
}

// checkArchives reads archives whole, in the directory or volume at dir on
// the node.
func checkArchives(ctx context.Context, cli *client.Client, dir string, items []database.BackupItem) error {
	files := []string{}
	for _, item := range items {
		if !validArchiveName(item.File) {
			return fmt.Errorf("the backup has an invalid archive %q", item.File)
		}
		files = append(files, item.File)
	}
	out, err := runHelper(ctx, cli, readsFiles, []string{dir + ":/backup:ro"},
		append([]string{"sh", "-c", `cd /backup && for f in "$@"; do gzip -t "$f" && tar -tzf "$f" > /dev/null && echo "ok $f" || exit 1; done`, "sh"}, files...)...)
	if err != nil {
		return err
	}
	if got := strings.Count(out, "ok "); got != len(files) {
		return fmt.Errorf("%d of %d archives read back", got, len(files))
	}
	return nil
}

// fetchFromNode brings the archives that a backup has on its own node to
// another, which cli is. Docktrine passes them on.
func (d *Deployer) fetchFromNode(ctx context.Context, cli *client.Client, b *database.Backup, unpacked int64, log printer) (_ *stage, err error) {
	at := time.Now()
	server, err := d.db.ResolveServer(b.Server)
	if err != nil {
		return nil, err
	}
	from, err := connect(server)
	if err != nil {
		return nil, err
	}
	defer from.Close()
	if err := reachable(ctx, from); err != nil {
		return nil, err
	}
	if err := checkArchives(ctx, from, b.Path, b.Items); err != nil {
		return nil, err
	}
	// Never started: only to read through
	created, err := from.ContainerCreate(ctx, &container.Config{Image: helperImage, Labels: map[string]string{LabelRole: "helper"}},
		limits.Helper(&container.HostConfig{NetworkMode: "none", Binds: []string{b.Path + ":/backup:ro"}}), nil, nil, "")
	if err != nil {
		return nil, fmt.Errorf("creating the helper container: %w", err)
	}
	defer removeContainer(from, created.ID)
	s, id, err := openStage(ctx, cli)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			s.close()
		}
	}()
	var size int64
	for _, item := range b.Items {
		size += item.ArchiveSize
	}
	if err := s.fits(ctx, cli, size+unpacked); err != nil {
		return nil, err
	}
	for _, item := range b.Items {
		packed, _, err := from.CopyFromContainer(ctx, created.ID, "/backup/"+item.File)
		if err == nil {
			err = cli.CopyToContainer(ctx, id, "/stage", packed, container.CopyToContainerOptions{})
			packed.Close()
		}
		if err != nil {
			return nil, fmt.Errorf("fetching %s: %w", describeItem(item), err)
		}
	}
	log.Printf("Fetched %s from %s in %s", formatBytes(size), server.Name, since(at))
	return s, nil
}

// fetchBackup finds a place from which a backup can be restored, and gives
// the directory or volume on server that has its archives, all checked. The
// app's own node comes first when that is server, and last when it isn't: it's
// probably gone. With from, it's only that place. Nothing was touched until then.
func (d *Deployer) fetchBackup(ctx context.Context, cli *client.Client, server *database.Server, b *database.Backup, from string, log printer) (dir string, done func(), err error) {
	failed := []error{}
	own, here := b.Status == database.BackupSucceeded && (from == "" || from == destinations.OwnNode), b.Server == server.Name
	if own && here {
		if err := checkArchives(ctx, cli, b.Path, b.Items); err == nil {
			return b.Path, func() {}, nil
		} else {
			failed = append(failed, fmt.Errorf("on %s: %w", b.Server, err))
		}
	}
	// There it replaces what is as large, and elsewhere mostly nothing
	var unpacked int64
	if !here {
		for _, item := range b.Items {
			unpacked += item.Size
		}
	}
	// The stage is good once all of it was read
	check := func(s *stage, err error) (string, error) {
		if err != nil {
			return "", err
		}
		if err := checkArchives(ctx, cli, s.volume, b.Items); err != nil {
			s.close()
			return "", err
		}
		done = s.close
		return s.volume, nil
	}
	copies, err := d.db.CopiesOfBackup(b.ID)
	if err != nil {
		return "", nil, err
	}
	for _, c := range copies {
		if c.Status != database.CopySucceeded || from != "" && c.Destination != from || ctx.Err() != nil {
			continue
		}
		dir, err := check(d.fetchCopy(ctx, cli, c, b.Items, unpacked, log))
		if err == nil {
			return dir, done, nil
		}
		log.Printf("Can't use the copy in %s: %v", c.Destination, err)
		failed = append(failed, fmt.Errorf("in %s: %w", c.Destination, err))
	}
	if own && !here && ctx.Err() == nil {
		dir, err := check(d.fetchFromNode(ctx, cli, b, unpacked, log))
		if err == nil {
			return dir, done, nil
		}
		failed = append(failed, fmt.Errorf("on %s: %w", b.Server, err))
	}
	if len(failed) == 0 {
		failed = append(failed, errors.New("it's in no place any more"))
	}
	return "", nil, fmt.Errorf("backup #%d can't be used, so nothing was changed: %w", b.ID, joined(failed...))
}
