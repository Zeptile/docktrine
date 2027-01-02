// Package nodedisk keeps objects on a node's disk, which Docktrine has no
// other way to than the node's Docker. Each call starts a helper container
// there, which does it with storage.Disk. They talk over the container's input
// and outputs, so no port is opened. Helper runs in the container, and Store in
// Docktrine.
//
// Each side says every few seconds that it lives, so that neither waits
// forever for one that froze or was cut off. A file is only made an object once
// the helper has all of it, with the right checksum.
//
// The design is in docs/roadmap/blob-storage-details.md, under "Backends".
package nodedisk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/storage"
)

// Dir is where the helper finds the disk's directory.
const Dir = "/objects"

// order is the first line that the helper reads.
type order struct {
	Do string `json:"do"`
	// This object has to be there, or the disk isn't mounted
	Marker string    `json:"marker,omitempty"`
	Name   string    `json:"name,omitempty"`
	Names  []string  `json:"names,omitempty"`
	Size   int64     `json:"size,omitempty"`
	From   int64     `json:"from,omitempty"`
	To     int64     `json:"to,omitempty"`
	Prefix string    `json:"prefix,omitempty"`
	After  string    `json:"after,omitempty"`
	Before time.Time `json:"before,omitzero"`
}

const (
	doPut    = "put"
	doNew    = "put-new"
	doStream = "put-stream"
	doGet    = "get"
	doStat   = "stat"
	doList   = "list"
	doDelete = "delete"
	doSweep  = "sweep"
)

// reply is a line that the helper says. With Alive there is nothing else.
type reply struct {
	Alive bool `json:"alive,omitempty"`
	// For get, the data follows on the other output once Docktrine ended its
	// own, which is empty
	Object  storage.Object   `json:"object,omitzero"`
	Objects []storage.Object `json:"objects,omitempty"`
	More    bool             `json:"more,omitempty"`
	Count   int              `json:"count,omitempty"`
	Error   string           `json:"error,omitempty"`
	// Which of the errors that callers ask for
	Kind string `json:"kind,omitempty"`
}

var kinds = map[string]error{
	"not-found": storage.ErrNotFound, "exists": storage.ErrExists, "size": storage.ErrSize,
	"range": storage.ErrRange, "name": storage.ErrName,
}

// said is an error of the helper.
type said struct {
	text string
	kind error
}

func (e *said) Error() string { return e.text }
func (e *said) Unwrap() error { return e.kind }

func (r reply) err() error {
	if r.Error == "" {
		return nil
	}
	return &said{r.Error, kinds[r.Kind]}
}

func failed(err error) reply {
	r := reply{Error: err.Error()}
	for name, kind := range kinds {
		if errors.Is(err, kind) {
			r.Kind = name
		}
	}
	return r
}

// After the order, Docktrine sends frames: a length in 4 bytes and as much
// data. Two lengths are something else.
const (
	frameAlive = 0
	// The data is complete, and its SHA-256 follows
	frameEnd = 0xffffffff
	maxFrame = 1 << 20
	maxLine  = 8 << 20
)

// How often each says that it lives, and for how long it may not. Tests have
// less time.
var (
	alive  = 5 * time.Second
	silent = 2 * time.Minute
)

// watch does something when nothing was heard for too long, while anyone
// waits.
type watch struct {
	mu    sync.Mutex
	timer *time.Timer
	late  func()
}

func (w *watch) wait() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.timer == nil {
		w.timer = time.AfterFunc(silent, w.late)
	}
}

func (w *watch) heard() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.timer != nil {
		w.timer.Reset(silent)
	}
}

func (w *watch) stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
}

func writeLine(w io.Writer, v any) error {
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err := w.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("the connection broke: %w", err)
	}
	return nil
}
