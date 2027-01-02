package nodedisk

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/storage"
	"github.com/Zeptile/docktrine/internal/storage/sending"
)

// Store is a node's disk, for Docktrine.
type Store struct {
	// Connect starts a helper. Close of what it gives ends that too. ctx is
	// only for starting it
	Connect func(ctx context.Context) (sending.Conn, error)
	// An object that is always there once the directory was set up. Without
	// it nothing is done: the disk isn't mounted. Empty to set it up
	Marker string
}

var (
	_ storage.Store     = (*Store)(nil)
	_ storage.NewPutter = (*Store)(nil)
	_ storage.Streamer  = (*Store)(nil)
)

// Provides is what storage.Disk does.
func (s *Store) Provides() storage.Provides { return (&storage.Disk{}).Provides() }

// call is a helper at work.
type call struct {
	sending.Conn
	ctx   context.Context
	watch *watch
	// Ends the call, and why
	cancel context.CancelCauseFunc
	over   func()
	// What it said, and then why it says no more
	said chan reply
	gone error
	in   sync.Mutex
}

func (s *Store) call(ctx context.Context, o order) (*call, error) {
	o.Marker = s.Marker
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	conn, err := s.Connect(ctx)
	if err != nil {
		return nil, err
	}
	c := &call{Conn: conn, said: make(chan reply, 4)}
	c.ctx, c.cancel = context.WithCancelCause(ctx)
	c.watch = &watch{late: func() { c.cancel(errors.New("the node doesn't answer any more")) }}
	stop := context.AfterFunc(c.ctx, conn.Close)
	c.over = sync.OnceFunc(func() {
		c.watch.stop()
		stop()
		c.cancel(errors.New("the call is over"))
		conn.Close()
	})
	go c.listen()
	c.watch.wait()
	if err := writeLine(conn.In, o); err != nil {
		err = c.why(err)
		c.over()
		return nil, err
	}
	go func() {
		for {
			select {
			case <-c.ctx.Done():
				return
			case <-time.After(alive):
				c.frame(frameAlive, nil)
			}
		}
	}()
	return c, nil
}

func (c *call) listen() {
	defer close(c.said)
	lines := bufio.NewScanner(c.Talk)
	lines.Buffer(nil, maxLine)
	// What isn't ours, as when the program doesn't start
	other := []string{}
	for lines.Scan() {
		c.watch.heard()
		var r reply
		if json.Unmarshal(lines.Bytes(), &r) != nil {
			if text := strings.TrimSpace(lines.Text()); text != "" && len(other) < 5 {
				other = append(other, text)
			}
			continue
		}
		if r.Alive {
			continue
		}
		select {
		case c.said <- r:
		default:
			c.gone = errors.New("the helper on the node says too much")
			return
		}
	}
	c.gone = errors.New("the helper on the node ended before it was done")
	if len(other) > 0 {
		c.gone = fmt.Errorf("%w: %s", c.gone, strings.Join(other, "; "))
	}
}

// answer is the next thing that the helper says.
func (c *call) answer() (reply, error) {
	c.watch.wait()
	select {
	case r, ok := <-c.said:
		// Called off: then it's gone for that reason
		if cause := context.Cause(c.ctx); cause != nil && !ok {
			return r, cause
		}
		if !ok {
			return r, c.gone
		}
		return r, r.err()
	case <-c.ctx.Done():
		return reply{}, context.Cause(c.ctx)
	}
}

// why prefers what the helper said to a broken connection.
func (c *call) why(err error) error {
	if cause := context.Cause(c.ctx); cause != nil {
		return cause
	}
	select {
	case r, ok := <-c.said:
		if !ok {
			return c.gone
		}
		if r.Error != "" {
			return r.err()
		}
	case <-time.After(time.Second):
	}
	return err
}

func (c *call) frame(kind uint32, data []byte) error {
	c.in.Lock()
	defer c.in.Unlock()
	_, err := c.In.Write(append(binary.BigEndian.AppendUint32(make([]byte, 0, 4+len(data)), kind), data...))
	return err
}

// end says that the data is complete, with its checksum.
func (c *call) end(sum hash.Hash) error {
	if err := c.frame(frameEnd, sum.Sum(nil)); err != nil {
		return fmt.Errorf("the connection broke: %w", err)
	}
	return nil
}

// ask is a call with one answer.
func (s *Store) ask(ctx context.Context, o order) (reply, error) {
	c, err := s.call(ctx, o)
	if err != nil {
		return reply{}, err
	}
	defer c.over()
	return c.answer()
}

func (s *Store) Put(ctx context.Context, name string, size int64, data io.Reader) error {
	return s.put(ctx, order{Do: doPut, Name: name, Size: size}, data)
}

func (s *Store) PutNew(ctx context.Context, name string, size int64, data io.Reader) error {
	return s.put(ctx, order{Do: doNew, Name: name, Size: size}, data)
}

// PutStream is Put with data of any size.
func (s *Store) PutStream(ctx context.Context, name string, data io.Reader) error {
	return s.put(ctx, order{Do: doStream, Name: name}, data)
}

func (s *Store) put(ctx context.Context, o order, data io.Reader) error {
	if err := storage.CheckName(o.Name); err != nil {
		return err
	}
	if o.Size < 0 {
		return fmt.Errorf("%s: %w: %d", o.Name, storage.ErrSize, o.Size)
	}
	c, err := s.call(ctx, o)
	if err != nil {
		return err
	}
	defer c.over()
	sum := sha256.New()
	buffer := make([]byte, 256<<10)
	for {
		n, err := data.Read(buffer)
		if n > 0 {
			sum.Write(buffer[:n])
			if err := c.frame(uint32(n), buffer[:n]); err != nil {
				return c.why(fmt.Errorf("the connection broke: %w", err))
			}
		}
		if err == io.EOF {
			break
		}
		// It makes no object of what it has
		if err != nil {
			return fmt.Errorf("writing %s: %w", o.Name, err)
		}
		// It may have given up already
		select {
		case r, ok := <-c.said:
			if !ok {
				return c.why(c.gone)
			}
			if err := r.err(); err != nil {
				return err
			}
			return errors.New("the helper on the node was done before it had everything")
		default:
		}
	}
	if err := c.end(sum); err != nil {
		return c.why(err)
	}
	_, err = c.answer()
	return err
}

func (s *Store) Get(ctx context.Context, name string, from, to int64) (io.ReadCloser, storage.Object, error) {
	if err := storage.CheckName(name); err != nil {
		return nil, storage.Object{}, err
	}
	c, err := s.call(ctx, order{Do: doGet, Name: name, From: from, To: to})
	if err != nil {
		return nil, storage.Object{}, err
	}
	r, err := c.answer()
	if err != nil {
		c.over()
		return nil, storage.Object{}, err
	}
	// It has heard: the data may come
	if err := c.end(sha256.New()); err != nil {
		err = c.why(err)
		c.over()
		return nil, storage.Object{}, err
	}
	// From here on only while someone waits for data: what it says comes
	// after the data that nobody took yet
	c.watch.stop()
	if to == storage.End || to > r.Object.Size {
		to = r.Object.Size
	}
	return &body{call: c, left: to - from}, r.Object, nil
}

// body gives left bytes, and an error when there are fewer.
type body struct {
	*call
	left int64
}

func (b *body) Read(p []byte) (int, error) {
	if b.left == 0 {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	if b.ctx.Err() != nil {
		return 0, context.Cause(b.ctx)
	}
	b.watch.wait()
	n, err := b.Data.Read(p[:min(int64(len(p)), b.left)])
	b.watch.stop()
	b.left -= int64(n)
	if b.left == 0 {
		return n, nil
	}
	if err != nil {
		err = b.why(io.ErrUnexpectedEOF)
	}
	return n, err
}

func (b *body) Close() error {
	b.over()
	return nil
}

func (s *Store) Stat(ctx context.Context, name string) (storage.Object, error) {
	if err := storage.CheckName(name); err != nil {
		return storage.Object{}, err
	}
	r, err := s.ask(ctx, order{Do: doStat, Name: name})
	return r.Object, err
}

func (s *Store) List(ctx context.Context, prefix, after string) ([]storage.Object, bool, error) {
	r, err := s.ask(ctx, order{Do: doList, Prefix: prefix, After: after})
	return r.Objects, r.More, err
}

func (s *Store) Delete(ctx context.Context, names ...string) error {
	_, err := s.ask(ctx, order{Do: doDelete, Names: names})
	return err
}

func (s *Store) Sweep(ctx context.Context, before time.Time) (int, error) {
	r, err := s.ask(ctx, order{Do: doSweep, Before: before})
	return r.Count, err
}
