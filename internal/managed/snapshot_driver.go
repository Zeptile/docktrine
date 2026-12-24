package managed

import (
	"context"
	"time"
)

// SnapshotDriver is what an engine does for snapshots, which are taken while
// it runs. With its log, which it archives all the time, they can be
// restored to any moment.
type SnapshotDriver interface {
	// SetUpSnapshots prepares the place for them and turns archiving on. It
	// can be repeated, and changes what is kept for how long
	SetUpSnapshots(ctx context.Context, n Node, db Spec, in Instance, keepDays int) error
	// PauseArchiving throws the log away from now on, so that it doesn't
	// fill the disk, and removes what a snapshot cut short left behind
	PauseArchiving(ctx context.Context, n Node, db Spec, in Instance) error
	// Archiving says how far behind a running instance is
	Archiving(ctx context.Context, n Node, db Spec, in Instance, keepDays int) (*Archiving, error)
	// Snapshot takes one, and removes those kept long enough
	Snapshot(ctx context.Context, n Node, db Spec, in Instance, full bool) error
	// Inventory is what is kept
	Inventory(ctx context.Context, n Node, db Spec, in Instance) (*Inventory, error)
}

// Archiving is how a running instance's log gets to its snapshots.
type Archiving struct {
	// Set up, with these settings
	On bool
	// Its container was made before there were snapshots, and archiving
	// from it isn't safe
	Outdated bool
	// What waits to be archived, and for how long already
	Waiting      int
	WaitingBytes int64
	Behind       time.Duration
	// Why the last piece didn't get there, when some wait
	Error string
	// Where the data is, and where the snapshots are: often the same
	Data, Store Disk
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
