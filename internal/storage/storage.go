// Package storage keeps objects, which are named pieces of data that are
// written once: backups, the streams of SQLite files, and images. Where they
// are kept is behind one interface, Store. The suite in storagetest says what
// every store must do, and runs against all of them.
//
// The design is in docs/roadmap/blob-storage-details.md.
package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"strings"
	"time"
)

var (
	// ErrNotFound: the store answered, and has no such object. A store that
	// can't be reached, or a disk that isn't there, is another error.
	ErrNotFound = errors.New("no such object")
	// ErrExists is PutNew's: there is an object with that name already.
	ErrExists = errors.New("the object exists already")
	// ErrSize: the data was shorter or longer than was said.
	ErrSize = errors.New("the data doesn't have the size that was given")
	// ErrRange: the part starts at or after the object's end, or is empty.
	ErrRange = errors.New("the object has no such part")
	// ErrName: a name that CheckName refuses.
	ErrName = errors.New("not a name for an object")
)

// End as the end of a part means the object's end.
const End int64 = -1

// PageSize is how many objects List gives at most.
const PageSize = 1000

// Object is what a store knows about an object without reading it.
type Object struct {
	Name     string
	Size     int64
	Modified time.Time
}

// Store is a place that keeps objects. All methods may be called at the same
// time, from several programs too.
type Store interface {
	// Put writes an object of exactly size bytes, of any size, in place of
	// one with the same name. Once it returns nil the object survives a power
	// cut. Readers see the whole object or none of it, or the one before.
	// After an error, nothing new is there or all of it: a store may have
	// finished when the connection broke. ErrSize always leaves nothing new.
	Put(ctx context.Context, name string, size int64, data io.Reader) error

	// Get reads the bytes from from up to, and without, to: 0 and End for
	// the whole object. An end after the object's is cut to it. The data must
	// be closed. It ends with io.EOF only when all of the part was given, and
	// ctx must last until then. Object is the whole object, also for a part.
	Get(ctx context.Context, name string, from, to int64) (io.ReadCloser, Object, error)

	// Stat is about one object, or ErrNotFound.
	Stat(ctx context.Context, name string) (Object, error)

	// List gives the objects whose names start with prefix and come after
	// after, in the order of their bytes, and whether there are more. The
	// prefix may end in the middle of a word. To go on, give the last name.
	List(ctx context.Context, prefix, after string) (objects []Object, more bool, err error)

	// Delete removes objects, in no particular order. One that isn't there
	// is no error. After an error, some may be gone.
	Delete(ctx context.Context, names ...string) error

	// Sweep removes what was left of writes that never finished and haven't
	// moved since before, and says how many. Objects are never touched.
	Sweep(ctx context.Context, before time.Time) (int, error)

	// Provides says what this store can do.
	Provides() Provides
}

// NewPutter is a store that can write an object only if it isn't there. Ask
// Provides too: some servers say yes and overwrite.
type NewPutter interface {
	// PutNew is Put, but ErrExists when the name is taken. Of several at the
	// same time, one wins.
	PutNew(ctx context.Context, name string, size int64, data io.Reader) error
}

// All goes through every object whose name starts with prefix, in order. It
// stops after an error.
func All(ctx context.Context, s Store, prefix string) iter.Seq2[Object, error] {
	return func(yield func(Object, error) bool) {
		after := ""
		for {
			objects, more, err := s.List(ctx, prefix, after)
			if err != nil {
				yield(Object{}, err)
				return
			}
			for _, o := range objects {
				if !yield(o, nil) {
					return
				}
			}
			if !more {
				return
			}
			if len(objects) == 0 {
				yield(Object{}, errors.New("the store says there are more objects, and gives none"))
				return
			}
			after = objects[len(objects)-1].Name
		}
	}
}

// Names are as strict as the strictest store: a disk takes 255 bytes for each
// part between slashes. S3 has 1,024 for all of them, but Garage only 479, and
// says 503 to more. A destination's folder comes before the name.
const (
	maxName = 400
	maxPart = 255
)

// CheckName refuses names that not every store can keep. A name is made of
// letters, digits, "-", "_" and ".", in parts with "/" between them. No part
// starts with a dot: those are for a store's own files.
//
// A name can't also be the start of another, as in "a" and "a/b": a disk has
// a file or a directory there, not both.
func CheckName(name string) error {
	if name == "" || len(name) > maxName {
		return fmt.Errorf("%w: %d characters", ErrName, len(name))
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || !goodPart(part) {
			return fmt.Errorf("%w: %q", ErrName, name)
		}
	}
	return nil
}

// checkPrefix is CheckName for the start of a name.
func checkPrefix(prefix string) error {
	whole := strings.TrimSuffix(prefix, "/")
	if prefix == "" {
		return nil
	}
	return CheckName(whole)
}

func goodPart(part string) bool {
	if part == "" || len(part) > maxPart || part[0] == '.' {
		return false
	}
	for i := range len(part) {
		switch c := part[i]; {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.':
		default:
			return false
		}
	}
	return true
}
