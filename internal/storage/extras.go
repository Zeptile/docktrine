package storage

import (
	"context"
	"errors"
	"io"
	"time"
)

// What only some stores can do, apart from Store, as NewPutter. Ask Provides
// too.

// ErrNoUpload: it was finished or given up, or never begun.
var ErrNoUpload = errors.New("no such upload")

// Linker is a store that gives links, when Provides has Links.
type Linker interface {
	// Link lets whoever has it read (GET) or write (PUT) this one object, as
	// often as they like until it runs out: between a second and 7 days. It
	// can't be taken back. It says nothing about whether the object is there.
	Link(name, method string, lasts time.Duration) (string, error)
}

// Streamer is a store that takes an object whose size isn't known before, and
// needs no parts for that.
type Streamer interface {
	// PutStream is Put, with all that data gives until io.EOF. Any other
	// error of data leaves nothing: a source that broke off must not end
	// with io.EOF.
	PutStream(ctx context.Context, name string, data io.Reader) error
}

// Uploader is a store that takes an object in parts, in any order and from
// several places, over days if need be. Put does that by itself for large
// objects. Nobody sees the object before Finish.
//
// All parts but the last have the same size, of at least MinPart: some
// providers insist.
type Uploader interface {
	// NewUpload begins one. What it returns is all that it takes to go on
	// after a restart.
	NewUpload(ctx context.Context, name string) (upload string, err error)
	// PutPart sends a part, in place of one with the same number. They count
	// from 1 to MaxParts. All of it is in memory meanwhile.
	PutPart(ctx context.Context, name, upload string, number int, size int64, data io.Reader) (Part, error)
	// LinkPart is a link to PUT this one part, when Provides has Links.
	LinkPart(name, upload string, number int, lasts time.Duration) (string, error)
	// Parts is what has arrived, in order, also through links. Compare it
	// with what was sent before finishing.
	Parts(ctx context.Context, name, upload string) ([]Part, error)
	// Finish makes the object of these parts, as Put does.
	Finish(ctx context.Context, name, upload string, parts []Part) error
	// GiveUp removes the parts. An upload that isn't there is no error.
	GiveUp(ctx context.Context, name, upload string) error
}

// Part is a piece of an upload that has arrived.
type Part struct {
	Number int   `json:"number"`
	Size   int64 `json:"size"`
	// The store's name for what is in it
	ETag string `json:"etag"`
}

const (
	MinPart  = 5 << 20
	MaxParts = 10_000
)
