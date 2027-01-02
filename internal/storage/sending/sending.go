// Package sending moves data from a node to a store, encrypted on the node.
// Helper runs there, in a container beside the data, and Receive in Docktrine.
// They talk over the container's input and outputs, so no port is opened.
//
// The helper gets the key of this one object and, for each part, a link to
// write just that. It can't read, replace or delete anything in the store.
// Where a link doesn't work from the node, or the store has none, the part
// goes through Docktrine, as encrypted as it was.
//
// The design is in docs/roadmap/blob-storage-details.md, under "Volume
// backups".
package sending

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/Zeptile/docktrine/internal/storage"
)

// Order is what the helper is told first.
type Order struct {
	Key storage.ObjectKey `json:"key"`
	// What to send: a file as it is, or a directory as .tar.gz. One of them
	File string `json:"file,omitempty"`
	Dir  string `json:"dir,omitempty"`
	// Of every part but the last
	PartSize int64 `json:"part_size"`
	// In place of sending: only whether the server at this address answers
	Reach string `json:"reach,omitempty"`
	// For Receive: links don't work from there, so don't try
	NoLinks bool `json:"-"`
	// The authority to trust for links, in place of the public ones
	CACert string `json:"ca_cert,omitempty"`
}

const (
	minPart = 64 << 20
	// How often the helper says that it's alive, and for how long it may
	// not. A node that froze or is cut off doesn't close the connection
	alive  = 5 * time.Second
	silent = 2 * time.Minute
)

// PartSize is for an object of about size bytes. An upload has at most
// storage.MaxParts parts.
func PartSize(size int64) int64 {
	const mib = 1 << 20
	return max(minPart, (size/(storage.MaxParts*9/10)/mib+1)*mib)
}

// question is what the helper says, one line of JSON each. One of them is set.
type question struct {
	// It lives
	Alive bool `json:"alive,omitempty"`
	// Part number Part, of Size bytes, is ready
	Part int   `json:"part,omitempty"`
	Size int64 `json:"size,omitempty"`
	// It went to the link, or didn't
	Sent   string `json:"sent,omitempty"`
	Failed string `json:"failed,omitempty"`
	// All parts are sent
	Done *storage.Stored `json:"done,omitempty"`
	// It gives up
	Error string `json:"error,omitempty"`
}

// answer is what Docktrine says to a part, and after one it took itself.
type answer struct {
	Link string `json:"link,omitempty"`
	// Write it to the data output
	Here bool `json:"here,omitempty"`
	Next bool `json:"next,omitempty"`
}

// open gives the data of an order. Its end is only io.EOF when all of it was
// read.
func (o Order) open(stop <-chan struct{}) (io.ReadCloser, error) {
	switch {
	case o.File != "" && o.Dir == "":
		return os.Open(o.File)
	case o.Dir != "" && o.File == "":
		return pack(o.Dir, stop)
	}
	return nil, errors.New("the order has to say what to send")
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
