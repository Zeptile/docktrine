package deploy

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/storage"
	"github.com/Zeptile/docktrine/internal/storage/destinations"
	"github.com/Zeptile/docktrine/internal/storage/nodedisk"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
)

// A node's disk as a destination, for the backups of other nodes: two nodes
// can each keep the other's (internal/storage/nodedisk).

const (
	// NodeDiskDir is where a node keeps objects when nobody says otherwise
	NodeDiskDir = "/var/lib/docktrine/storage"
	// A node that is gone must not hold anyone up for long. Getting the
	// agent's image comes before and has its own time
	helperStarts = time.Minute
	tryDiskFor   = 10 * time.Minute
)

// nodeDiskSettings are a destination's, of the kind node.
type nodeDiskSettings struct {
	Path string `json:"path"`
	// Whose about.json has to be there, or the disk isn't mounted
	Install string `json:"install"`
}

// openStore is the store of any destination. It connects to nothing yet.
func (d *Deployer) openStore(dest *database.StorageDestination) (storage.Store, error) {
	if dest.Kind != database.DestinationNode {
		return destinations.Open(d.box, dest)
	}
	var is nodeDiskSettings
	if err := json.Unmarshal(dest.Settings, &is); err != nil || !goodDiskDir(is.Path) || is.Install == "" {
		return nil, fmt.Errorf("the settings of %s can't be read", dest.Name)
	}
	server, err := d.serverOf(dest)
	if err != nil {
		return nil, err
	}
	return &nodedisk.Store{Connect: d.diskHelper(server, is.Path), Marker: is.Install + "/" + aboutName}, nil
}

// serverOf is the node whose disk a destination is.
func (d *Deployer) serverOf(dest *database.StorageDestination) (*database.Server, error) {
	servers, err := d.db.GetServers()
	if err != nil {
		return nil, err
	}
	for i := range servers {
		if dest.ServerID != nil && servers[i].ID == *dest.ServerID {
			return &servers[i], nil
		}
	}
	return nil, fmt.Errorf("the node of %s isn't in Docktrine any more", dest.Name)
}

func goodDiskDir(dir string) bool { return path.IsAbs(dir) && path.Clean(dir) == dir && dir != "/" }

// diskHelper starts helpers beside the directory dir of a node.
func (d *Deployer) diskHelper(server *database.Server, dir string) func(context.Context) (attached, error) {
	return func(ctx context.Context) (_ attached, err error) {
		cli, err := connect(server)
		if err != nil {
			return attached{}, err
		}
		defer func() {
			if err != nil {
				cli.Close()
				err = fmt.Errorf("on %s: %w", server.Name, err)
			}
		}()
		if err := reachable(ctx, cli); err != nil {
			return attached{}, err
		}
		if err := ensureAgentImage(ctx, cli, d.cfg.AgentImage); err != nil {
			return attached{}, err
		}
		ctx, cancel := context.WithTimeout(ctx, helperStarts)
		defer cancel()
		conn, end, err := d.startHelper(ctx, cli, "disk", &container.HostConfig{
			// Not as Binds, which would make a directory that isn't there
			Mounts:      []mount.Mount{{Type: mount.TypeBind, Source: dir, Target: nodedisk.Dir}},
			NetworkMode: "none",
		}, readsFiles)
		if err != nil {
			return attached{}, err
		}
		closeConn := conn.Close
		conn.Close = func() {
			closeConn()
			// It ends by itself with its connection. This is for when it
			// doesn't, and nobody waits for that
			go func() {
				end()
				cli.Close()
			}()
		}
		return conn, nil
	}
}

// reachable says soon whether a node answers.
func reachable(ctx context.Context, cli *client.Client) error {
	ctx, cancel := context.WithTimeoutCause(ctx, 20*time.Second, errors.New("the node doesn't answer"))
	defer cancel()
	_, err := cli.Ping(ctx)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return context.Cause(ctx)
	}
	return err
}

// AddNodeDisk tries a directory of a node and saves it as a destination. dir is
// NodeDiskDir when it's empty, and only that one is made: another has to
// exist, as it may be where a disk is mounted.
func (d *Deployer) AddNodeDisk(ctx context.Context, name string, server *database.Server, dir, by string) (*database.StorageDestination, error) {
	if err := destinations.CheckName(name); err != nil {
		return nil, err
	}
	usual := dir == "" || dir == NodeDiskDir
	if usual {
		dir = NodeDiskDir
	}
	if !goodDiskDir(dir) {
		return nil, destinations.Invalid("a directory on the node starts with / and isn't / itself, like %s", NodeDiskDir)
	}
	all, err := d.db.ListStorageDestinations()
	if err != nil {
		return nil, err
	}
	for _, other := range all {
		if other.Name == name {
			return nil, database.ErrDestinationExists
		}
		// A second one would be lost with the first
		if other.Kind == database.DestinationNode && other.ServerID != nil && *other.ServerID == server.ID {
			return nil, destinations.Invalid("%s is on %s already", other.Name, server.Name)
		}
	}
	install, err := d.db.InstallUID()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeoutCause(ctx, tryDiskFor, errors.New("trying it took too long"))
	defer cancel()
	if usual {
		if err := makeDiskDir(ctx, server, dir); err != nil {
			return nil, fmt.Errorf("making %s on %s: %w", dir, server.Name, err)
		}
	}
	// Without the marker: this makes it
	store := &nodedisk.Store{Connect: d.diskHelper(server, dir)}
	if err := tryDisk(ctx, store); err != nil {
		return nil, err
	}
	v := &vault{name: name, install: install, store: store}
	if err := v.prepare(ctx); err != nil {
		return nil, err
	}

	now := time.Now()
	dest := &database.StorageDestination{UID: database.NewUID(), Name: name, Kind: database.DestinationNode, ServerID: &server.ID,
		State: database.DestinationOK, CheckedAt: &now, CreatedBy: by}
	if dest.Settings, err = json.Marshal(nodeDiskSettings{Path: dir, Install: install}); err != nil {
		return nil, err
	}
	if dest.Provides, err = json.Marshal(store.Provides()); err != nil {
		return nil, err
	}
	return dest, d.db.AddStorageDestination(dest)
}

func makeDiskDir(ctx context.Context, server *database.Server, dir string) error {
	cli, err := connect(server)
	if err != nil {
		return err
	}
	defer cli.Close()
	if err := reachable(ctx, cli); err != nil {
		return err
	}
	_, err = runHelper(ctx, cli, nil, []string{dir + ":/dir"}, "chmod", "700", "/dir")
	return err
}

// CheckDestination tries a destination of any kind again and records how that
// went, in dest too. See destinations.Check.
func (d *Deployer) CheckDestination(ctx context.Context, dest *database.StorageDestination) error {
	if dest.Kind != database.DestinationNode {
		return destinations.Check(ctx, d.db, d.box, dest)
	}
	var can storage.Provides
	store, err := d.openStore(dest)
	if err == nil {
		limited, cancel := context.WithTimeoutCause(ctx, tryDiskFor, errors.New("trying it took too long"))
		defer cancel()
		can, err = store.Provides(), tryDisk(limited, store)
	}
	return destinations.Record(ctx, d.db, dest, can, err)
}

// tryDisk writes an object, reads it and deletes it.
func tryDisk(ctx context.Context, s storage.Store) error {
	name := "check/" + database.NewUID() + "/1"
	want := make([]byte, 100_000)
	rand.Read(want)
	if err := s.Put(ctx, name, int64(len(want)), bytes.NewReader(want)); err != nil {
		return err
	}
	body, _, err := s.Get(ctx, name, 0, storage.End)
	if err == nil {
		var got []byte
		got, err = io.ReadAll(body)
		body.Close()
		if err == nil && !bytes.Equal(got, want) {
			err = errors.New("the disk gave back something else than was written")
		}
	}
	return errors.Join(err, s.Delete(ctx, name))
}

// placesFrom is where the backups of an app on server go. That node's own disk
// is no other place than the node: there they are kept as the app's own node
// keeps them, which needs no Docktrine to read.
func (d *Deployer) placesFrom(app, env, server string) ([]database.BackupPlace, error) {
	places, err := d.db.BackupPlaces(app, env)
	if err != nil {
		return nil, err
	}
	own := slices.ContainsFunc(places, func(p database.BackupPlace) bool { return p.Destination == "" })
	from := []database.BackupPlace{}
	for _, p := range places {
		if p.Destination != "" {
			dest, err := d.db.StorageDestinationByUID(p.Destination)
			if err != nil && !errors.Is(err, database.ErrNoDestination) {
				return nil, err
			}
			if err == nil && dest.Kind == database.DestinationNode {
				if s, err := d.serverOf(dest); err == nil && s.Name == server {
					if own {
						continue
					}
					own, p.Destination = true, ""
				}
			}
		}
		from = append(from, p)
	}
	return from, nil
}

// ChangeS3 changes how outside S3 is reached, or where it is now: see
// destinations.ChangeS3. Something that was sent there has to be there.
func (d *Deployer) ChangeS3(ctx context.Context, dest *database.StorageDestination, to destinations.S3Change) (*database.StorageDestination, error) {
	kept, err := d.db.NewestCopyIn(dest.ID)
	if err != nil {
		return nil, err
	}
	if kept != "" {
		install, err := d.db.InstallUID()
		if err != nil {
			return nil, err
		}
		kept = (&vault{install: install}).object(kept, listName)
	}
	return destinations.ChangeS3(ctx, d.db, d.box, dest, to, kept)
}

// AddS3 tries a bucket and saves it: see destinations.AddS3.
func (d *Deployer) AddS3(ctx context.Context, name string, place storage.S3Place, keys storage.S3Keys, by string) (*database.StorageDestination, error) {
	return destinations.AddS3(ctx, d.db, d.box, name, place, keys, by)
}

// DestinationNode is the name and directory of the node whose disk a
// destination is; empty for others, and the name when that node is gone.
func (d *Deployer) DestinationNode(dest *database.StorageDestination) (node, dir string) {
	if dest.Kind != database.DestinationNode {
		return "", ""
	}
	var is nodeDiskSettings
	_ = json.Unmarshal(dest.Settings, &is)
	if s, err := d.serverOf(dest); err == nil {
		node = s.Name
	}
	return node, is.Path
}

// RemoveDestination forgets a destination that nothing goes to any more. What
// it has stays there.
func (d *Deployer) RemoveDestination(dest *database.StorageDestination) error {
	d.pruning.Lock()
	defer d.pruning.Unlock()
	return d.db.RemoveStorageDestination(dest)
}
