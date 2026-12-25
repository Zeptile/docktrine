package managed

import (
	"context"
	"errors"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
)

// SnapshotDriver is what an engine does for snapshots, which are taken while
// it runs. With its log, which it archives all the time, they can be
// restored to any moment.
type SnapshotDriver interface {
	// SetUpSnapshots prepares the place on the node, sends the log to all of
	// to, and turns archiving on. It can be repeated, and changes what is
	// kept for how long. S3 has to be joined first
	SetUpSnapshots(ctx context.Context, n Node, db Spec, in Instance, to Places) error
	// PauseArchiving throws the log away from now on, so that it doesn't
	// fill the disk, and removes what a snapshot cut short left behind
	PauseArchiving(ctx context.Context, n Node, db Spec, in Instance) error
	// Archiving says how far behind a running instance is
	Archiving(ctx context.Context, n Node, db Spec, in Instance, to Places) (*Archiving, error)
	// Snapshot takes one, and removes those kept long enough. On the node
	// when s3 is nil
	Snapshot(ctx context.Context, n Node, db Spec, in Instance, s3 *S3, full bool) error
	// Inventory is what is kept, on the node when s3 is nil
	Inventory(ctx context.Context, n Node, db Spec, in Instance, s3 *S3) (*Inventory, error)
	// TryS3 writes, reads and deletes something there, from the node. found
	// says that the database's snapshots are there already; ErrWrongKey
	// that the key doesn't open them
	TryS3(ctx context.Context, n Node, db Spec, in Instance, s3 S3) (found bool, err error)
	// JoinS3 prepares the place for snapshots there. It can be repeated
	JoinS3(ctx context.Context, n Node, db Spec, in Instance, s3 S3) error
}

// ErrWrongKey: what is in S3 was encrypted with another one.
var ErrWrongKey = errors.New("the encryption key isn't the one the snapshots there were made with")

// Places are where the log and the snapshots go: always the node, for so
// many days, and S3 unless it's nil.
type Places struct {
	KeepDays int
	S3       *S3
}

// S3 is a bucket with what opens it.
type S3 struct {
	database.S3Settings
	S3Keys
	KeepDays int
}

// S3Keys are what is stored encrypted.
type S3Keys struct {
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key"`
	// What everything in it is encrypted with before it leaves the node
	Key string `json:"key"`
}

// Archiving is how a running instance's log gets to its snapshots.
type Archiving struct {
	// Set up, with these settings
	On bool
	// Its container was made before there were snapshots, and archiving
	// from it isn't safe
	Outdated bool
	// What waits to be archived, and for how long already: a piece waits
	// until it's in every place
	Backlog
	// What of it isn't on the node yet, which waits less than S3 while
	// that is refused
	Node Backlog
	// Where the data is, and where the snapshots are: often the same
	Data, Store Disk
}

// Backlog is what of the log isn't in a place yet.
type Backlog struct {
	Waiting      int
	WaitingBytes int64
	Behind       time.Duration
	// Why the last piece didn't get there, when some wait
	Error string
}

// Disk is a filesystem's room, in bytes.
type Disk struct{ Free, Total int64 }

// Inventory is what a place holds.
type Inventory struct {
	Snapshots []StoredSnapshot
	// Holes in the archived log
	Gaps      []Gap
	UsedBytes int64
}

// StoredSnapshot is a snapshot, by the account of the tool that took it.
type StoredSnapshot struct {
	Label string
	Full  bool
	// It can be restored to any moment from Stop on
	Start, Stop time.Time
	// What it added, and the data it is of
	SizeBytes, DataBytes int64
	WALStart             string
	// Damaged pages were found in the data
	Damaged bool
}

// Gap is a time whose log is missing. To is the first snapshot after it, if
// there is one.
type Gap struct {
	From time.Time
	To   *time.Time
}
