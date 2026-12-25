package managed

import (
	"context"
	"time"
)

// ReplicaDriver copies a server to another node, and has the copy follow it
// (docs/roadmap/managed-databases.md#replication).
type ReplicaDriver interface {
	// AllowReplica lets the replica with a number sign in to the primary
	// with a password, and has the primary keep its log for it from now on.
	// What was kept for that replica before is let go
	AllowReplica(ctx context.Context, n Node, primary Instance, number int, password string) error
	// ForgetReplicas ends that for every replica but those with the numbers
	// in keep. It returns the numbers of the others
	ForgetReplicas(ctx context.Context, n Node, primary Instance, keep []int) ([]int, error)
	// KeepLog sets how much of its log the primary keeps for a replica that
	// is away, in bytes. Beyond, the replica is lost
	KeepLog(ctx context.Context, n Node, db Spec, primary Instance, bytes int64) error
	// KeepAgain keeps the log from now on for a replica that was lost
	KeepAgain(ctx context.Context, n Node, primary Instance, number int) error

	// SetUpReplica writes what a replica signs in with
	SetUpReplica(ctx context.Context, n Node, replica Instance, password string) error
	// CopyPrimary fills a replica's data volume with the primary's data. It
	// DELETES what is there. reserve are the bytes to leave free on the disk
	CopyPrimary(ctx context.Context, n Node, db Spec, replica Instance, reserve int64) error
	// CopyProgress is how far a primary is with being copied; zeros when it
	// isn't, or doesn't know
	CopyProgress(ctx context.Context, n Node, primary Instance) (done, total int64, err error)
	// ReplicaS3 has a replica fetch from S3 what the primary no longer keeps,
	// or no longer with nil
	ReplicaS3(ctx context.Context, n Node, db Spec, replica Instance, s3 *S3) error
	// Least are the settings that a replica can't start with less of: what
	// the primary had, by the log that it replayed so far
	Least(ctx context.Context, n Node, db Spec, replica Instance) (map[string]int, error)

	// ReplicaURL is URL for a name that may lead to the primary too: what
	// connects can only read. Pure
	ReplicaURL(host string, port int, database, role, password string) string

	// Following asks a primary for its replicas
	Following(ctx context.Context, n Node, db Spec, primary Instance) (*Following, error)
	// Replayed asks a replica how far it is, and ends the connections of
	// users who may no longer sign in: that only happens on the primary
	Replayed(ctx context.Context, n Node, replica Instance) (*Replayed, error)
}

// Upstream is where a replica finds its primary.
type Upstream struct {
	// Its name on the private network, and the address of that
	Host, Address string
	Port          int
}

// Following is what a primary knows of its replicas.
type Following struct {
	// Where its log ends, in bytes from its beginning
	End int64
	// Which timeline it's on, and where that began
	Timeline int
	Fork     int64
	// How much of it is kept for a replica that is away
	Limit int64
	// The disk of its data
	Disk     Disk
	Replicas []Follower
	// Numbers of replicas it still lets in, there or not
	Allowed []int
}

// Follower is one replica, as its primary sees it.
type Follower struct {
	Number int
	// It's connected and gets the log as it's written. One that is being
	// copied is connected and isn't streaming
	Streaming bool
	// The log it needs next is gone
	Lost bool
	// How much of the log is kept for it
	Held int64
	// Up to where it has replayed it, and how long that takes it; 0 when it
	// isn't connected
	Replayed int64
	Delay    time.Duration
}

func (f *Following) replica(number int) *Follower {
	for i := range f.Replicas {
		if f.Replicas[i].Number == number {
			return &f.Replicas[i]
		}
	}
	return nil
}

// Replayed is how far a replica is, by its own account.
type Replayed struct {
	// Up to where it has replayed the log
	To int64
	// Up to where it has the log, and the timeline of what it wrote to disk,
	// which may be the one before for a few minutes
	Received int64
	Timeline int
	// It gets the log from its primary as it's written
	Streaming bool
	// It waits for a restart: a setting is lower than the primary's, or was
	// changed and can't be applied without
	Restart bool
}
