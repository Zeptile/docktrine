package storage

import "fmt"

// Provides is what a store can do. For one that Docktrine doesn't run, it is
// what was found by trying, never what the server said: some answer yes to
// things they then don't do. It's kept as JSON with the destination.
type Provides struct {
	// Parts of an object can be read
	Ranges bool `json:"ranges"`
	// Objects of more than 5 GB. S3 takes those only as an upload in parts
	Large bool `json:"large"`
	// Links that let someone without a key read or write one object, for a
	// limited time
	Links bool `json:"links"`
	// An object can be written only if it isn't there (NewPutter)
	PutNew bool `json:"put_new"`
	// Old versions are kept
	Versions bool `json:"versions"`
	// Objects can be locked against deleting
	Lock bool `json:"lock"`
}

// Feature is one of the things in Provides.
type Feature string

const (
	Ranges   Feature = "ranges"
	Large    Feature = "large"
	Links    Feature = "links"
	PutNew   Feature = "put_new"
	Versions Feature = "versions"
	Lock     Feature = "lock"
)

// Has says whether the store can do f.
func (p Provides) Has(f Feature) bool {
	switch f {
	case Ranges:
		return p.Ranges
	case Large:
		return p.Large
	case Links:
		return p.Links
	case PutNew:
		return p.PutNew
	case Versions:
		return p.Versions
	case Lock:
		return p.Lock
	}
	return false
}

// Use is something that Docktrine keeps in a store.
type Use string

const (
	Self    Use = "self"    // Docktrine's own database
	Streams Use = "streams" // SQLite files of apps
	Backups Use = "backups" // of volumes
	Images  Use = "images"  // the registry's
)

// PostgreSQL's snapshots aren't here: pgBackRest talks to S3 itself and
// doesn't go through Store.

// Need is what a use asks of a store.
type Need struct {
	// It can't work without these
	Must []Feature
	// It works without these, but better with them
	Better []Feature
}

// Needs is what each use asks. Nothing may need PutNew, Versions or Lock: the
// cluster has none of them, and says yes to PutNew and Lock.
var Needs = map[Use]Need{
	// Litestream reads parts of its files. A snapshot is as large as the
	// database
	Self:    {Must: []Feature{Ranges, Large}},
	Streams: {Must: []Feature{Ranges, Large}},
	// With links, a node sends its backup without the gateway in between
	Backups: {Must: []Feature{Large}, Better: []Feature{Links}},
	// Docker goes on in the middle of a layer. With links it fetches them
	// straight from the store
	Images: {Must: []Feature{Ranges, Large}, Better: []Feature{Links}},
}

// Missing is what use needs and a store with p doesn't have.
func Missing(use Use, p Provides) ([]Feature, error) {
	need, ok := Needs[use]
	if !ok {
		return nil, fmt.Errorf("unknown use of storage: %q", use)
	}
	var missing []Feature
	for _, f := range need.Must {
		if !p.Has(f) {
			missing = append(missing, f)
		}
	}
	return missing, nil
}
