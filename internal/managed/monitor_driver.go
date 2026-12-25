package managed

import "context"

// MonitorDriver measures a running instance.
type MonitorDriver interface {
	Measure(ctx context.Context, n Node, db Spec, in Instance) (*Measured, error)
	// QueryCounts are what every query took since the engine began to count
	QueryCounts(ctx context.Context, n Node, in Instance) (*QueryCounts, error)
	// QueryTexts are the queries with these IDs, without the values in them.
	// One that is gone is left out
	QueryTexts(ctx context.Context, n Node, in Instance, ids []string) (map[string]string, error)
}

// Measured is what is looked at every minute.
type Measured struct {
	SizeBytes                   int64
	Connections, MaxConnections int
	// The one the data is on
	Disk Disk
}

// QueryCounts only go up, until the engine starts over, as after a crash.
type QueryCounts struct {
	// Milliseconds, of all queries together
	All float64
	// Those that took any time worth mentioning. Docktrine's own are left out
	Queries []QueryCount
}

type QueryCount struct {
	ID       string  `json:"id"`
	Database string  `json:"database"`
	Calls    int64   `json:"calls"`
	MS       float64 `json:"ms"`
}
