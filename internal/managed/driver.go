// Package managed runs databases on nodes (docs/roadmap/managed-databases.md):
// it creates, starts, stops and destroys them, in operations that survive a
// restart of Docktrine. What it takes to run one engine is in its Driver.
package managed

import (
	"context"
	"time"

	"github.com/Zeptile/docktrine/internal/console"
)

// Driver knows one database engine, and nothing about Docktrine's tables,
// nodes or load balancer.
type Driver interface {
	// Versions offered, newest first
	Versions() []Version
	// Container is what an instance runs as. Pure
	Container(db Spec, in Instance) Container
	// Files are its config, for the config volume. Pure
	Files(db Spec, in Instance) []File
	// DiskMB is the free disk a new database needs: what it starts with,
	// its log at its largest, and a snapshot
	DiskMB(memoryMB int) int
	// Prepare gives the engine's user the volumes that aren't data
	Prepare(ctx context.Context, n Node, db Spec, in Instance) error
	// Init makes an empty cluster in the data volume. It DELETES what is
	// there: only for a volume this same create made
	Init(ctx context.Context, n Node, db Spec, in Instance) error
	// Health asks a running instance how it is; an error when it doesn't
	// answer (yet)
	Health(ctx context.Context, n Node, in Instance) (*Health, error)
	// Console is the engine's own client, as the superuser. Pure
	Console(db Spec) console.Command

	// Port is what clients connect to
	Port() int
	// CheckDatabase says why an app's database can't have a name. Pure
	CheckDatabase(name string) error
	// EnsureDatabase makes a database for an app, with an owner of the same
	// name and two roles that act as it, which can't sign in yet. It
	// refuses one of the name that it didn't make
	EnsureDatabase(ctx context.Context, n Node, in Instance, name string) error
	// LoginRole is one of the two roles, slot a or b. Pure
	LoginRole(database, slot string) string
	// EnableRole lets a role sign in with a new password
	EnableRole(ctx context.Context, n Node, in Instance, role, password string) error
	// DisableRoles takes the passwords of roles, those that exist, and cuts
	// their connections: how many
	DisableRoles(ctx context.Context, n Node, in Instance, roles ...string) (int, error)
	// Connections counts a role's
	Connections(ctx context.Context, n Node, in Instance, role string) (int, error)
	// DropDatabase DELETES an app's database, and its roles
	DropDatabase(ctx context.Context, n Node, in Instance, name string) error
	// URL is the connection string. Pure
	URL(host string, port int, database, role, password string) string

	SnapshotDriver
}

// Node is what a driver may do on a node: Docker, wrapped.
type Node interface {
	// WriteFiles replaces files in a volume
	WriteFiles(ctx context.Context, volume string, files []File) error
	// Exec runs a command in a container, as user, and returns its output
	Exec(ctx context.Context, container, user string, cmd ...string) (string, error)
	// Input is Exec with something on standard input, where secrets go
	Input(ctx context.Context, container, user, input string, cmd ...string) (string, error)
	// Helper runs a one-off container, and returns its output
	Helper(ctx context.Context, h Helper) (string, error)
}

// Version is a major version on offer.
type Version struct {
	Major string `json:"major"`
	// The minor version new databases get
	Minor string `json:"minor"`
	// Pinned to it and its digest
	Image string `json:"image"`
	// When the project stops fixing it
	EndOfLife time.Time `json:"end_of_life"`
	Default   bool      `json:"default,omitempty"`
}

// Spec is what a driver needs to know of a database.
type Spec struct {
	Name     string
	Version  string // major
	Image    string
	MemoryMB int
	CPUs     float64
}

// Instance is where an instance keeps its things on its node.
type Instance struct {
	// Marks its containers and volumes
	Stanza    string
	Number    int
	Container string
	// Volumes. Each one is mounted from the first create, even those only
	// snapshots will use: adding a mount takes a new container
	Data, Config, Runtime, Tools string
	// A directory on the node
	Snapshots string
}

// Container is what an instance runs as.
type Container struct {
	Image string
	User  string
	Cmd   []string
	Env   []string
	Binds []string
	// Bytes
	ShmSize     int64
	StopTimeout time.Duration
}

// File is a config file in a volume.
type File struct {
	Name string
	Data string
	Mode int64
	UID  int
	GID  int
}

// Helper is a one-off container of an instance, without a network.
type Helper struct {
	// Its instance's, so that one Docktrine left behind can be found
	Stanza string
	Image  string
	Cmd    []string
	Env    []string
	Binds  []string
	// Takes or lists snapshots: it may run beside an operation, which leaves
	// it alone
	Snapshot bool
	// Its limit; none when 0
	MemoryMB int
}

// Health is how an instance is, by its own account.
type Health struct {
	Version        string    `json:"version"`
	Primary        bool      `json:"primary"`
	StartedAt      time.Time `json:"started_at"`
	SizeBytes      int64     `json:"size_bytes"`
	Connections    int       `json:"connections"`
	MaxConnections int       `json:"max_connections"`
	// Connections of the linked apps, by the name of their database; those
	// without any are left out
	Apps map[string]int `json:"apps"`
}
