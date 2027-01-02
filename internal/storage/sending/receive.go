package sending

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/storage"
)

// Conn is the connection to a helper.
type Conn struct {
	// Its input
	In io.Writer
	// Its two outputs
	Data, Talk io.Reader
	// Close ends all three, also while they are read
	Close func()
}

const (
	// A link is for one part, and made when the part is ready
	linkLasts = time.Hour
	// After so many links that didn't work, parts go through Docktrine
	brokenLinks = 3
)

// A part that goes through Docktrine is in its memory, so one at a time, of
// all backups.
var passing = make(chan struct{}, 1)

// Receive gives the helper its order, and makes the object in store once all
// of it arrived. After an error there is no object, unless the
// connection broke at the very end: delete it.
func Receive(ctx context.Context, h Conn, store storage.Store, name string, o Order) (_ storage.Stored, err error) {
	if to, ok := store.(storage.Streamer); ok {
		return receiveStream(ctx, h, to, name, o)
	}
	up, ok := store.(storage.Uploader)
	if !ok {
		return storage.Stored{}, errors.New("this kind of destination can't take a backup from a node yet")
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer context.AfterFunc(ctx, h.Close)()
	upload, err := up.NewUpload(ctx, name)
	if err != nil {
		return storage.Stored{}, err
	}
	defer func() {
		if err == nil {
			return
		}
		if cause := context.Cause(ctx); cause != nil {
			err = cause
		}
		// Also when ctx ended. What can't be removed now, Sweep finds
		end, done := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer done()
		up.GiveUp(end, name, upload)
	}()

	r := &receiver{Conn: h, up: up, name: name, upload: upload, links: store.Provides().Links && !o.NoLinks, said: make(chan question, 4), over: make(chan error, 1)}
	go r.listen(ctx, cancel)
	if err := writeLine(h.In, o); err != nil {
		return storage.Stored{}, r.why(err)
	}
	stored, err := r.parts(ctx, o.PartSize)
	if err != nil {
		return storage.Stored{}, err
	}
	stored.Name = name
	if err := r.compare(ctx, stored); err != nil {
		return storage.Stored{}, err
	}
	if err := up.Finish(ctx, name, upload, r.sent); err != nil {
		return storage.Stored{}, err
	}
	is, err := store.Stat(ctx, name)
	if err != nil {
		return storage.Stored{}, fmt.Errorf("looking for what was written: %w", err)
	}
	if is.Size != stored.Size {
		return storage.Stored{}, fmt.Errorf("the destination has %d bytes of %s, not %d", is.Size, name, stored.Size)
	}
	return stored, nil
}

// receiveStream passes the parts on as one piece, to a store that needs neither
// its size nor parts. Little of it is in memory. The store gets the end only
// once all of it arrived with the checksum that the helper gave.
func receiveStream(ctx context.Context, h Conn, store storage.Streamer, name string, o Order) (_ storage.Stored, err error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer context.AfterFunc(ctx, h.Close)()
	r := &receiver{Conn: h, said: make(chan question, 4), over: make(chan error, 1)}
	go r.listen(ctx, cancel)
	if err := writeLine(h.In, o); err != nil {
		return storage.Stored{}, r.why(err)
	}

	from, to := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := store.PutStream(ctx, name, from)
		if err != nil {
			// Also while the next part is waited for
			cancel(err)
		}
		from.CloseWithError(err)
		done <- err
	}()
	stored, err := r.stream(ctx, o.PartSize, to)
	if cause := context.Cause(ctx); err != nil && cause != nil {
		err = cause
	}
	to.CloseWithError(err)
	if put := <-done; err == nil {
		err = put
	}
	stored.Name = name
	return stored, err
}

func (r *receiver) stream(ctx context.Context, size int64, to io.Writer) (storage.Stored, error) {
	sum := sha256.New()
	to = io.MultiWriter(to, sum)
	var total, last int64
	for number := 1; ; number++ {
		q, err := r.next(ctx)
		if err != nil {
			return storage.Stored{}, err
		}
		if q.Done != nil {
			_, err := storage.DataSize(total)
			if err != nil || q.Done.Size != total || q.Done.SHA256 != hex.EncodeToString(sum.Sum(nil)) {
				return storage.Stored{}, fmt.Errorf("the helper on the node says it sent %d bytes, and %d arrived, or others", q.Done.Size, total)
			}
			return *q.Done, nil
		}
		if q.Part != number || q.Size < 1 || q.Size > size || number > 1 && last != size {
			return storage.Stored{}, fmt.Errorf("the helper on the node sends part %d of %d bytes, which can't be", q.Part, q.Size)
		}
		if err := r.answer(answer{Here: true}); err != nil {
			return storage.Stored{}, err
		}
		if _, err := io.CopyN(to, r.Data, q.Size); err != nil {
			return storage.Stored{}, r.why(err)
		}
		if err := r.answer(answer{Next: true}); err != nil {
			return storage.Stored{}, err
		}
		total, last = total+q.Size, q.Size
	}
}

// Reach asks a helper whether it can connect to address, to know before an
// app is stopped for it. ca is the authority to trust, if not a public one.
func Reach(ctx context.Context, h Conn, address, ca string) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer context.AfterFunc(ctx, h.Close)()
	r := &receiver{Conn: h, said: make(chan question, 4), over: make(chan error, 1)}
	go r.listen(ctx, cancel)
	if err := writeLine(h.In, Order{Reach: address, CACert: ca}); err != nil {
		return r.why(err)
	}
	_, err := r.next(ctx)
	return err
}

type receiver struct {
	Conn
	up           storage.Uploader
	name, upload string
	links        bool
	broken       int
	sent         []storage.Part
	// What the helper said and isn't answered yet, and why it says no more
	said chan question
	over chan error
}

// listen never waits for anyone, or data couldn't come either: both outputs
// share a connection.
func (r *receiver) listen(ctx context.Context, cancel context.CancelCauseFunc) {
	quiet := time.AfterFunc(silent, func() { cancel(errors.New("the node doesn't answer any more")) })
	defer quiet.Stop()
	lines := bufio.NewScanner(r.Talk)
	lines.Buffer(nil, 64<<10)
	// What isn't ours, as when the program doesn't start
	other := []string{}
	for lines.Scan() {
		quiet.Reset(silent)
		var q question
		if json.Unmarshal(lines.Bytes(), &q) != nil {
			if text := strings.TrimSpace(lines.Text()); text != "" && len(other) < 5 {
				other = append(other, text)
			}
			continue
		}
		if q.Alive {
			continue
		}
		select {
		case r.said <- q:
		default:
			r.over <- errors.New("the helper on the node says too much at once")
			return
		}
	}
	err := errors.New("the helper on the node ended before it was done")
	if len(other) > 0 {
		err = fmt.Errorf("%w: %s", err, strings.Join(other, "; "))
	}
	r.over <- err
}

// why prefers what the helper said to a broken connection.
func (r *receiver) why(err error) error {
	select {
	case q := <-r.said:
		if q.Error != "" {
			return errors.New(q.Error)
		}
	case over := <-r.over:
		return over
	case <-time.After(time.Second):
	}
	return err
}

func (r *receiver) next(ctx context.Context) (question, error) {
	var q question
	select {
	case q = <-r.said:
	default:
		select {
		case q = <-r.said:
		case err := <-r.over:
			// It may have said something last
			select {
			case q = <-r.said:
			default:
				return q, err
			}
		case <-ctx.Done():
			return q, context.Cause(ctx)
		}
	}
	if q.Error != "" {
		return q, errors.New(q.Error)
	}
	return q, nil
}

func (r *receiver) answer(a answer) error {
	if err := writeLine(r.In, a); err != nil {
		return r.why(err)
	}
	return nil
}

// parts takes one after the other, until the helper says that it's done.
func (r *receiver) parts(ctx context.Context, size int64) (storage.Stored, error) {
	for number := 1; ; number++ {
		q, err := r.next(ctx)
		if err != nil {
			return storage.Stored{}, err
		}
		if q.Done != nil {
			return *q.Done, nil
		}
		// All but the last have the same size
		short := len(r.sent) > 0 && r.sent[len(r.sent)-1].Size != size
		if q.Part != number || q.Size < 1 || q.Size > size || short {
			return storage.Stored{}, fmt.Errorf("the helper on the node sends part %d of %d bytes, which can't be", q.Part, q.Size)
		}
		p, err := r.part(ctx, number, q.Size)
		if err != nil {
			return storage.Stored{}, err
		}
		r.sent = append(r.sent, p)
		if err := r.answer(answer{Next: true}); err != nil {
			return storage.Stored{}, err
		}
	}
}

func (r *receiver) part(ctx context.Context, number int, size int64) (storage.Part, error) {
	linkError := ""
	if r.links && r.broken < brokenLinks {
		link, err := r.up.LinkPart(r.name, r.upload, number, linkLasts)
		if err != nil {
			return storage.Part{}, err
		}
		if err := r.answer(answer{Link: link}); err != nil {
			return storage.Part{}, err
		}
		q, err := r.next(ctx)
		if err != nil {
			return storage.Part{}, err
		}
		if q.Sent != "" {
			return storage.Part{Number: number, Size: size, ETag: q.Sent}, nil
		}
		r.broken++
		linkError = q.Failed
	}
	select {
	case passing <- struct{}{}:
	case <-ctx.Done():
		return storage.Part{}, context.Cause(ctx)
	}
	defer func() { <-passing }()
	if err := r.answer(answer{Here: true}); err != nil {
		return storage.Part{}, err
	}
	p, err := r.up.PutPart(ctx, r.name, r.upload, number, size, io.LimitReader(r.Data, size))
	if err != nil && linkError != "" {
		err = fmt.Errorf("%w. From the node: %s", err, linkError)
	}
	return p, err
}

// compare asks the store what it has, rather than to trust the node.
func (r *receiver) compare(ctx context.Context, stored storage.Stored) error {
	there, err := r.up.Parts(ctx, r.name, r.upload)
	if err != nil {
		return err
	}
	if len(there) != len(r.sent) {
		return fmt.Errorf("the destination has %d of %d parts", len(there), len(r.sent))
	}
	var total int64
	plain := func(etag string) string { return strings.Trim(etag, `"`) }
	for i, p := range there {
		if was := r.sent[i]; p.Number != was.Number || p.Size != was.Size || plain(p.ETag) != plain(was.ETag) {
			return fmt.Errorf("the destination has another part %d than was sent", was.Number)
		}
		total += p.Size
	}
	if _, err := storage.DataSize(total); err != nil || total != stored.Size || len(stored.SHA256) != 64 {
		return fmt.Errorf("the helper on the node says it sent %d bytes, and %d arrived", stored.Size, total)
	}
	return nil
}
