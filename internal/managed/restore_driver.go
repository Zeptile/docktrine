package managed

import (
	"context"
	"errors"
	"time"
)

// RestoreDriver is what an engine does to bring back an earlier moment.
type RestoreDriver interface {
	// Restore fills an instance's data volume with a database as it was, has
	// the engine check it, and leaves it stopped. It DELETES what is in the
	// volume, so nothing may run on it. It can be repeated
	Restore(ctx context.Context, n Node, db Spec, in Instance, from Source) (*Restored, error)
	// Access is how each user signs in now, to give to a restored instance
	Access(ctx context.Context, n Node, in Instance) ([]Login, error)
	// SetAccess has users sign in as in the list. Those who aren't in it
	// can't any longer; the ones that aren't there are returned
	SetAccess(ctx context.Context, n Node, in Instance, logins []Login) (missing []string, err error)
}

// ErrDiskFull: a restore was given up, to leave room for the rest.
var ErrDiskFull = errors.New("the disk got nearly full, so it was given up")

// Source is where the data of a restore comes from.
type Source struct {
	// Whose snapshots they are
	Stanza string
	// Their directory on this node, when S3 is nil
	Snapshots string
	S3        *S3
	// The snapshot to begin with, and the moment to go on to: nil for how
	// it was when that one ended
	Snapshot string
	Moment   *time.Time
	// The highest timeline its log had: the restored one begins another
	Epoch int
	// Give up when the disk has less than this, in bytes
	Reserve int64
}

// Restored is what came of a restore.
type Restored struct {
	// When the last change in it was committed; nil without any since the
	// snapshot
	Last  *time.Time
	Epoch int
	// What the check found damaged, if anything
	Damage string
}

// Login is how a user signs in. The verifier isn't the password, but as
// secret.
type Login struct {
	Name     string `json:"name"`
	Verifier string `json:"verifier"`
	May      bool   `json:"may"`
	Limit    int    `json:"limit"`
}
