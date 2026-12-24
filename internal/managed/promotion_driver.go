package managed

import "context"

// PromotionDriver has a replica take the primary's place, and the primary
// become a replica (docs/roadmap/managed-databases.md#promotion).
type PromotionDriver interface {
	// PreparePromotion has a replica ready to be the primary while it still
	// follows: its log is sent to all of to from the first moment, and it
	// keeps it for the replicas with these numbers. It DELETES the snapshots
	// on the node, from when it was the primary before. It can be repeated,
	// but not once it was promoted
	PreparePromotion(ctx context.Context, n Node, db Spec, replica Instance, to Places, followers []int) error
	// CancelPromotion undoes that
	CancelPromotion(ctx context.Context, n Node, db Spec, replica Instance) error
	// Ended reads where the log of a stopped primary ends, and whether it
	// stopped cleanly: a replica that has more than at has everything
	Ended(ctx context.Context, n Node, db Spec, stopped Instance) (at int64, clean bool, err error)
	// Promote has a replica take writes, and says which timeline its log
	// goes on on: none that was used up to epoch. One that does already only
	// says that
	Promote(ctx context.Context, n Node, replica Instance, epoch int) (*Promoted, error)

	// Demote makes the data of a primary that stopped a replica's. Only for
	// one that has nothing its new primary hasn't
	Demote(ctx context.Context, n Node, db Spec, stopped Instance) error
	// Readmit lets it sign in to the new primary, which keeps its log for it
	// already since PreparePromotion
	Readmit(ctx context.Context, n Node, primary Instance, number int, password string) error
	// Settle has one that was promoted ready for snapshots, and removes what
	// only a replica needs
	Settle(ctx context.Context, n Node, promoted Instance) error
}

// Promoted is where a new primary's log goes on.
type Promoted struct {
	Timeline int
	// Where it left the old one's, in bytes from the beginning. A replica
	// that has more than that has something its primary hasn't
	At int64
}
