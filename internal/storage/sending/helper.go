package sending

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/storage"
)

// Helper does what the order on in says. Parts that Docktrine takes itself go
// to data, everything else that it says to talk. It ends when in does: then
// Docktrine is gone, and nobody would finish the upload.
func Helper(in io.Reader, data, talk io.Writer) error {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	h := &helper{data: data, talk: talk, answers: make(chan answer, 1)}
	lines := json.NewDecoder(in)
	var o Order
	if err := lines.Decode(&o); err != nil {
		return h.giveUp(fmt.Errorf("reading the order: %w", err))
	}
	go func() {
		for {
			var a answer
			if err := lines.Decode(&a); err != nil {
				cancel(errors.New("Docktrine is gone"))
				return
			}
			select {
			case h.answers <- a:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(alive):
				h.say(question{Alive: true})
			}
		}
	}()
	err := h.send(ctx, o)
	if cause := context.Cause(ctx); cause != nil {
		err = cause
	}
	if err != nil {
		return h.giveUp(err)
	}
	return nil
}

type helper struct {
	data    io.Writer
	mu      sync.Mutex
	talk    io.Writer
	answers chan answer
}

func (h *helper) say(q question) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return writeLine(h.talk, q)
}

func (h *helper) giveUp(err error) error {
	h.say(question{Error: err.Error()})
	return err
}

func (h *helper) ask(ctx context.Context, q question) (answer, error) {
	if err := h.say(q); err != nil {
		return answer{}, err
	}
	select {
	case a := <-h.answers:
		return a, nil
	case <-ctx.Done():
		return answer{}, context.Cause(ctx)
	}
}

// part is the next piece of the object, ready to go.
type part struct {
	data []byte
	last bool
	err  error
}

func (h *helper) send(ctx context.Context, o Order) error {
	links, err := storage.NewLinkSender(o.CACert)
	if err != nil {
		return err
	}
	if o.Reach != "" {
		if err := links.Reach(ctx, o.Reach); err != nil {
			return err
		}
		return h.say(question{Done: &storage.Stored{}})
	}
	if o.PartSize < 1 {
		return errors.New("the order has no size for its parts")
	}
	from, err := o.open(ctx.Done())
	if err != nil {
		return err
	}
	defer from.Close()
	sealer, err := o.Key.Seal(from)
	if err != nil {
		return err
	}

	// One part is read and encrypted while the one before is on its way: the
	// app may be stopped meanwhile
	free, ready := make(chan []byte, 2), make(chan part)
	for range 2 {
		free <- nil
	}
	go func() {
		for {
			var p part
			select {
			case p.data = <-free:
			case <-ctx.Done():
				return
			}
			if p.data == nil {
				p.data = make([]byte, o.PartSize)
			}
			p.data, p.last, p.err = fill(sealer, p.data[:o.PartSize])
			select {
			case ready <- p:
			case <-ctx.Done():
				return
			}
			if p.last || p.err != nil {
				return
			}
		}
	}()
	for number := 1; ; number++ {
		var p part
		select {
		case p = <-ready:
		case <-ctx.Done():
			return context.Cause(ctx)
		}
		if p.err != nil {
			return p.err
		}
		if len(p.data) > 0 {
			if err := h.sendPart(ctx, links, number, p.data); err != nil {
				return err
			}
		}
		if p.last {
			stored := sealer.Stored("")
			return h.say(question{Done: &stored})
		}
		free <- p.data
	}
}

// fill reads until b is full or the data ends. Not io.ReadFull: it says the
// same of an end and of a source that broke off.
func fill(from io.Reader, b []byte) (data []byte, last bool, err error) {
	n := 0
	for n < len(b) {
		m, err := from.Read(b[n:])
		n += m
		if err == io.EOF {
			return b[:n], true, nil
		}
		if err != nil {
			return nil, false, err
		}
	}
	return b, false, nil
}

func (h *helper) sendPart(ctx context.Context, links *storage.LinkSender, number int, data []byte) error {
	a, err := h.ask(ctx, question{Part: number, Size: int64(len(data))})
	if err != nil {
		return err
	}
	if a.Link != "" {
		etag, err := links.Put(ctx, a.Link, data)
		if err != nil {
			a, err = h.ask(ctx, question{Failed: err.Error()})
		} else {
			a, err = h.ask(ctx, question{Sent: etag})
		}
		if err != nil {
			return err
		}
	}
	if a.Here {
		if _, err := io.Copy(h.data, bytes.NewReader(data)); err != nil {
			return fmt.Errorf("the connection broke: %w", err)
		}
		select {
		case a = <-h.answers:
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
	if !a.Next {
		return errors.New("Docktrine gave an answer that isn't known here. Is it another version?")
	}
	return nil
}

// packed is a directory as .tar.gz. It's made by the same program as backups
// on the node, so they are restored the same way.
type packed struct {
	*bufio.Reader
	cmd    *exec.Cmd
	cancel context.CancelFunc
	says   bytes.Buffer
	ended  error
}

func pack(dir string, stop <-chan struct{}) (io.ReadCloser, error) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	p := &packed{cmd: exec.CommandContext(ctx, "tar", "-czf", "-", "-C", dir, "."), cancel: cancel}
	p.cmd.Stderr = &p.says
	out, err := p.cmd.StdoutPipe()
	if err == nil {
		err = p.cmd.Start()
	}
	if err != nil {
		cancel()
		return nil, fmt.Errorf("packing: %w", err)
	}
	p.Reader = bufio.NewReaderSize(out, 1<<20)
	return p, nil
}

// Read ends only once tar says that it packed everything.
func (p *packed) Read(b []byte) (int, error) {
	if p.ended != nil {
		return 0, p.ended
	}
	n, err := p.Reader.Read(b)
	if err == nil {
		return n, nil
	}
	p.ended = err
	if failed := p.cmd.Wait(); failed != nil {
		lines := strings.Split(strings.TrimSpace(p.says.String()), "\n")
		p.ended = fmt.Errorf("packing: %w: %s", failed, strings.Join(lines[max(0, len(lines)-5):], "; "))
	}
	return n, p.ended
}

func (p *packed) Close() error {
	p.cancel()
	if p.ended == nil {
		p.cmd.Wait()
	}
	return nil
}
