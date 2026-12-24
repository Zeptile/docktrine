package managed

import (
	"context"
	"errors"
)

// ImportDriver is what an engine does to copy a database that runs somewhere
// else into a server here. The source is only ever read.
type ImportDriver interface {
	// ParseSource reads a connection string. Its errors don't repeat it. Pure
	ParseSource(connection string) (*ImportSource, error)
	// SourceIn is how a container's own server is reached from beside it, by
	// the container's environment, and where in it the password is kept if
	// that's a file. ok is false for a container of something else. Pure
	SourceIn(env []string) (s ImportSource, passwordFile string, ok bool)
	// ListSource asks the server in a container for its databases, the
	// largest first. ErrNoServer when none runs in it
	ListSource(ctx context.Context, n Node, container string) (version string, list []SourceDatabase, err error)
	// LookAtSource asks a source what a copy of it takes
	LookAtSource(ctx context.Context, n Node, db Spec, in Instance, from ImportSource) (*SourceFacts, error)
	// CopyDatabase fills an empty database of EnsureDatabase from a source.
	// away is the source's node, or nil when it's reached from this one. It
	// says how much the source had, at the one moment that the copy is of,
	// and whether it was written to meanwhile
	CopyDatabase(ctx context.Context, n, away Node, db Spec, in Instance, from ImportSource, name string, extensions []SourceExtension, reserve int64) (counts []Count, written bool, err error)
	// CountDatabase is how much a database here has
	CountDatabase(ctx context.Context, n Node, in Instance, name string) ([]Count, error)
	// EndImport takes away what CopyDatabase signed in with, also after one
	// that was cut short
	EndImport(ctx context.Context, n Node, in Instance, name string) error
	// MarkImported has Contents say which operation a database came with
	MarkImported(ctx context.Context, n Node, in Instance, name string, operation int64) error
}

// ErrNoServer: the engine's tools are there, but it doesn't run.
var ErrNoServer = errors.New("no server answers in it")

// ImportSource is where a database is, and how to sign in to it.
type ImportSource struct {
	Host     string
	Port     int
	User     string
	Password string
	Database string
	// The connection string's own, if it has them
	SSLMode, ChannelBinding, Options string
	// The Docker network it's reached from; the database's own if empty
	Network string
}

// SourceDatabase is one that can be imported.
type SourceDatabase struct {
	Name      string `json:"name"`
	SizeBytes int64  `json:"size_bytes"`
}

// SourceExtension is one that a source has turned on.
type SourceExtension struct {
	Name   string `json:"name"`
	Schema string `json:"schema"`
}

// SourceFacts are what a source has, as far as it matters for a copy.
type SourceFacts struct {
	Version   string `json:"version"`
	Major     int    `json:"major"`
	SizeBytes int64  `json:"size_bytes"`
	Encoding  string `json:"encoding"`
	Collation string `json:"collation"`
	Tables    int    `json:"tables"`
	// In the order they were made
	Extensions []SourceExtension `json:"extensions"`
	// Others that are connected to it now
	Clients int `json:"clients"`
	// Tables that this user can't read
	Unreadable []string `json:"unreadable"`
	// Things only a superuser can make
	Special []string `json:"special"`
	// Roles that its row policies are for
	PolicyRoles []string `json:"policy_roles"`
	// Set on the database or the user, and not part of a copy
	Settings []string `json:"settings"`
}

// Count is how many rows a table has, or how many there are of something
// else.
type Count struct {
	// rows, or the kind: indexes, views and so on
	Kind   string `json:"kind"`
	Schema string `json:"schema,omitempty"`
	Table  string `json:"table,omitempty"`
	N      int64  `json:"n"`
}
