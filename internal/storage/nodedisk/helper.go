package nodedisk

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/storage"
)

// keepFree is what writing leaves of the disk: it's often the one that the
// node's apps write to as well.
const keepFree = 512 << 20

// free is the room on the disk of dir, or -1 where that isn't known. A test
// has another one.
var free = room

// Helper does what the order on in says, in the directory dir. What is read
// goes to data, everything else that it says to talk. It ends when in does:
// then Docktrine is gone.
func Helper(dir string, in io.Reader, data, talk io.Writer) error {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	h := &helper{talk: talk}
	from := bufio.NewReaderSize(in, 64<<10)
	line, err := from.ReadBytes('\n')
	var o order
	if err == nil {
		err = json.Unmarshal(line, &o)
	}
	if err != nil {
		return h.end(reply{}, fmt.Errorf("reading the order: %w", err))
	}

	body, toBody := io.Pipe()
	defer body.Close()
	go func() {
		err := frames(from, toBody, func() {
			// The body too: it's waited for
			late := errors.New("Docktrine doesn't answer any more")
			cancel(late)
			toBody.CloseWithError(late)
		})
		cancel(err)
		toBody.CloseWithError(err)
	}()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(alive):
				h.say(reply{Alive: true})
			}
		}
	}()
	r, err := h.do(ctx, dir, o, body, data)
	if cause := context.Cause(ctx); err != nil && cause != nil {
		err = cause
	}
	return h.end(r, err)
}

type helper struct {
	mu   sync.Mutex
	talk io.Writer
}

func (h *helper) say(r reply) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return writeLine(h.talk, r)
}

func (h *helper) end(r reply, err error) error {
	if err != nil {
		r = failed(err)
	}
	return errors.Join(err, h.say(r))
}

// frames passes on the data, and then only listens, until the connection ends
// or Docktrine is silent.
func frames(from io.Reader, to *io.PipeWriter, late func()) error {
	gone := errors.New("Docktrine is gone")
	w := &watch{late: late}
	defer w.stop()
	sum := sha256.New()
	buffer := make([]byte, 64<<10)
	for {
		// Not while the disk takes its time
		w.wait()
		var head [4]byte
		if _, err := io.ReadFull(from, head[:]); err != nil {
			return gone
		}
		w.heard()
		switch size := binary.BigEndian.Uint32(head[:]); {
		case size == frameAlive:
		case size == frameEnd:
			var want [sha256.Size]byte
			if _, err := io.ReadFull(from, want[:]); err != nil {
				return gone
			}
			if !bytes.Equal(want[:], sum.Sum(nil)) {
				to.CloseWithError(errors.New("the data was changed on its way to the node"))
			} else {
				to.Close()
			}
		case size > maxFrame:
			return errors.New("Docktrine says something that isn't known here. Is it another version?")
		default:
			if err := pass(from, to, sum, int64(size), buffer, w); err != nil {
				return gone
			}
		}
	}
}

func pass(from io.Reader, to io.Writer, sum hash.Hash, left int64, buffer []byte, w *watch) error {
	for left > 0 {
		w.wait()
		n, err := from.Read(buffer[:min(left, int64(len(buffer)))])
		w.stop()
		left -= int64(n)
		sum.Write(buffer[:n])
		// When nobody takes it any more, the helper is about to say why
		to.Write(buffer[:n])
		if err != nil && left > 0 {
			return err
		}
	}
	return nil
}

func (h *helper) do(ctx context.Context, dir string, o order, body io.Reader, data io.Writer) (reply, error) {
	disk, err := storage.NewDisk(dir)
	if err != nil {
		return reply{}, err
	}
	if o.Marker != "" {
		if _, err := disk.Stat(ctx, o.Marker); errors.Is(err, storage.ErrNotFound) {
			// Not ErrNotFound: nothing is known about any object
			return reply{}, errors.New("the directory isn't the one that was set up. Is its disk mounted?")
		} else if err != nil {
			return reply{}, err
		}
	}
	var r reply
	to := &roomy{from: body, dir: dir}
	switch o.Do {
	case doPut:
		err = disk.Put(ctx, o.Name, o.Size, to)
	case doNew:
		err = disk.PutNew(ctx, o.Name, o.Size, to)
	case doStream:
		err = disk.PutStream(ctx, o.Name, to)
	case doStat:
		r.Object, err = disk.Stat(ctx, o.Name)
	case doList:
		r.Objects, r.More, err = disk.List(ctx, o.Prefix, o.After)
	case doDelete:
		err = disk.Delete(ctx, o.Names...)
	case doSweep:
		r.Count, err = disk.Sweep(ctx, o.Before)
	case doGet:
		var from io.ReadCloser
		if from, r.Object, err = disk.Get(ctx, o.Name, o.From, o.To); err != nil {
			break
		}
		defer from.Close()
		if err = h.say(r); err != nil {
			break
		}
		// Both outputs share a connection, and Docker may bring the data
		// before what was just said, which nobody would get to then. So
		// Docktrine says when it's ready
		if _, err = io.Copy(io.Discard, body); err == nil {
			_, err = io.Copy(data, from)
		}
	default:
		err = errors.New("Docktrine asks for something that isn't known here. Is it another version?")
	}
	return r, err
}

// roomy stops before the disk is full.
type roomy struct {
	from io.Reader
	dir  string
	// Bytes until it looks again
	left int64
}

func (r *roomy) Read(b []byte) (int, error) {
	if r.left <= 0 {
		if is := free(r.dir); is >= 0 && is < keepFree {
			return 0, fmt.Errorf("the disk is almost full: %d MB are free, and %d have to stay", is>>20, keepFree>>20)
		}
		r.left = 32 << 20
	}
	n, err := r.from.Read(b)
	r.left -= int64(n)
	return n, err
}
