package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
)

// Keys are the storage keys that are known: those that objects were written
// with, and the one for new objects.
type Keys struct {
	All map[KeyID]Key
	// The zero ID when there is none yet. Then objects are only read
	Write KeyID
}

// Encrypted encrypts what goes to another store, and decrypts and checks what
// comes back. An object that was changed, cut short or put under another name
// is refused with ErrDamaged, by Get or while it's read: nothing is given out
// that wasn't checked, but without io.EOF it wasn't all.
//
// Sizes are those of the data. Stat and List work them out from the size of
// the object, which is only checked when it's read. In a listing it is -1 for
// what can't be an encrypted object.
//
// An older object under the same name opens too. Only GetStored can tell.
type Encrypted struct {
	store   Store
	install string
	keys    Keys
}

var _ NewPutter = (*Encrypted)(nil)

var installID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// NewEncrypted encrypts the objects of one install, whose names all start
// with its ID. An object is bound to the rest of its name.
func NewEncrypted(store Store, install string, keys Keys) (*Encrypted, error) {
	if !installID.MatchString(install) {
		return nil, fmt.Errorf("not the ID of an install: %q", install)
	}
	return &Encrypted{store: store, install: install + "/", keys: keys}, nil
}

// Provides is what the other store does, but for links: who has only a link
// can't decrypt.
func (e *Encrypted) Provides() Provides {
	p := e.store.Provides()
	p.Links = false
	return p
}

func (e *Encrypted) inside(name string) (string, error) {
	if err := CheckName(name); err != nil {
		return "", err
	}
	inside, ok := strings.CutPrefix(name, e.install)
	if !ok {
		return "", fmt.Errorf("%w: %q isn't this install's", ErrName, name)
	}
	return inside, nil
}

func (e *Encrypted) Put(ctx context.Context, name string, size int64, data io.Reader) error {
	_, err := e.write(ctx, name, size, data, e.store.Put)
	return err
}

// PutStored is Put, and says what to keep for GetStored and Check.
func (e *Encrypted) PutStored(ctx context.Context, name string, size int64, data io.Reader) (Stored, error) {
	return e.write(ctx, name, size, data, e.store.Put)
}

func (e *Encrypted) PutNew(ctx context.Context, name string, size int64, data io.Reader) error {
	n, ok := e.store.(NewPutter)
	if !ok {
		return errors.New("the store can't write an object only if it isn't there")
	}
	_, err := e.write(ctx, name, size, data, n.PutNew)
	return err
}

func (e *Encrypted) write(ctx context.Context, name string, size int64, data io.Reader,
	put func(context.Context, string, int64, io.Reader) error) (Stored, error) {
	inside, err := e.inside(name)
	if err != nil {
		return Stored{}, err
	}
	if size < 0 {
		return Stored{}, fmt.Errorf("%s: %w: %d", name, ErrSize, size)
	}
	key, ok := e.keys.All[e.keys.Write]
	if !ok {
		return Stored{}, fmt.Errorf("writing %s: %w: there is none for new objects", name, ErrNoKey)
	}
	objectKey, err := key.ForObject(inside)
	if err != nil {
		return Stored{}, err
	}
	sealer, err := objectKey.Seal(&exactly{from: &reader{ctx: ctx, from: data}, left: size})
	if err != nil {
		return Stored{}, err
	}
	whole := SealedSize(size)
	err = put(ctx, name, whole, sealer)
	if broken := sealer.done; broken != nil && broken != io.EOF && !errors.Is(err, broken) {
		// The store may only say that the data ended too soon
		err = errors.Join(fmt.Errorf("writing %s: %w", name, broken), err)
	}
	if err != nil {
		return Stored{}, err
	}
	stored := sealer.Stored(name)
	if stored.Size != whole {
		return Stored{}, fmt.Errorf("writing %s: the store took %d of %d bytes", name, stored.Size, whole)
	}
	return stored, nil
}

// exactly gives an error when there isn't exactly as much as was said.
type exactly struct {
	from io.Reader
	left int64
}

func (e *exactly) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if e.left == 0 {
		n, err := e.from.Read(make([]byte, 1))
		if n > 0 {
			return 0, fmt.Errorf("%w: there is more", ErrSize)
		}
		return 0, err
	}
	n, err := e.from.Read(p[:min(int64(len(p)), e.left)])
	e.left -= int64(n)
	if err == io.EOF && e.left > 0 {
		err = fmt.Errorf("%w: %d bytes are missing", ErrSize, e.left)
	}
	return n, err
}

// Get reads a part by its pieces only, and one more: the object's last, as
// nothing else shows that it was cut short.
func (e *Encrypted) Get(ctx context.Context, name string, from, to int64) (io.ReadCloser, Object, error) {
	return e.get(ctx, name, from, to, nil)
}

// GetStored is Get for an object whose size and checksum were kept. Another
// size is refused at once, and another checksum when the whole object is
// read, before its last piece is given out. So it also finds an older object
// under the same name; in a part, only if the size differs.
func (e *Encrypted) GetStored(ctx context.Context, want Stored, from, to int64) (io.ReadCloser, Object, error) {
	return e.get(ctx, want.Name, from, to, &want)
}

func (e *Encrypted) get(ctx context.Context, name string, from, to int64, want *Stored) (io.ReadCloser, Object, error) {
	inside, err := e.inside(name)
	if err != nil {
		return nil, Object{}, err
	}
	for try := 1; ; try++ {
		var h header
		r, o, err := e.open(ctx, name, inside, from, to, want, &h)
		if err == nil {
			return r, o, nil
		}
		err = fmt.Errorf("reading %s: %w", name, err)
		whole := from == 0 && to == End // in one request
		if !errors.Is(err, ErrDamaged) || whole || try == 3 {
			return nil, Object{}, err
		}
		// A part takes several requests. When the object was written again
		// between them, they don't fit together, and nothing is damaged
		var now header
		body, _, again := e.fetch(ctx, name, 0, headerSize, -1)
		if again == nil {
			_, again = io.ReadFull(body, now[:])
			body.Close()
		}
		if again != nil {
			return nil, Object{}, fmt.Errorf("reading %s: %w", name, again)
		}
		if now == h {
			return nil, Object{}, err
		}
	}
}

// fetch reads a part that an object of size bytes has. With -1 the size isn't
// known yet.
func (e *Encrypted) fetch(ctx context.Context, name string, from, to, size int64) (io.ReadCloser, Object, error) {
	body, o, err := e.store.Get(ctx, name, from, to)
	if errors.Is(err, ErrRange) {
		return nil, o, fmt.Errorf("%w: it ends before byte %d", ErrDamaged, from+1)
	}
	if err != nil {
		return nil, o, err
	}
	if size == -1 && o.Size < headerSize || size != -1 && o.Size != size {
		body.Close()
		return nil, o, fmt.Errorf("%w: it has %d bytes", ErrDamaged, o.Size)
	}
	return body, o, nil
}

// open sets h as soon as it has the header.
func (e *Encrypted) open(ctx context.Context, name, inside string, from, to int64, want *Stored, h *header) (_ io.ReadCloser, _ Object, err error) {
	whole := from == 0 && to == End
	if to > 1<<60 {
		to = End
	}
	// A part that starts in the first piece comes with the header
	together := from >= 0 && from < pieceSize && (to == End || to > from)
	until := int64(headerSize)
	if together {
		until = End
		if to != End {
			until = pieceAt((to-1)/pieceSize + 1)
		}
	}
	size := int64(-1)
	if want != nil {
		size = want.Size
	}
	body, o, err := e.fetch(ctx, name, 0, until, size)
	if err != nil {
		return nil, o, err
	}
	defer func() {
		if err != nil && body != nil {
			body.Close()
		}
	}()
	size = o.Size
	if o.Size, err = DataSize(size); err != nil {
		return nil, o, err
	}
	if _, err = io.ReadFull(body, h[:]); err != nil {
		return nil, o, err
	}
	if err = h.check(); err != nil {
		return nil, o, err
	}
	key, ok := e.keys.All[h.keyID()]
	if !ok {
		return nil, o, fmt.Errorf("%w: %s", ErrNoKey, h.keyID())
	}
	objectKey, err := key.forHeader(h, inside)
	if err != nil {
		return nil, o, err
	}
	c, err := objectKey.cipher()
	if err != nil {
		return nil, o, err
	}

	if to == End || to > o.Size {
		to = o.Size
	}
	outside := !whole && (from < 0 || from >= to)
	r := &opener{name: name, cipher: c, all: pieceCount(size), size: size, buf: make([]byte, sealedSize)}
	if !outside {
		r.next, r.end = from/pieceSize, max(0, to-1)/pieceSize+1
		r.skip, r.left = from%pieceSize, to-from
	}
	if want == nil && r.end != r.all {
		// Its size isn't known to be right, so neither is the answer that
		// there is no such part
		if err = e.checkEnd(ctx, name, r); err != nil {
			return nil, o, err
		}
	}
	if outside {
		return nil, o, fmt.Errorf("%w: %d to %d of %d bytes", ErrRange, from, to, o.Size)
	}
	if !together {
		body.Close()
		if body, _, err = e.fetch(ctx, name, pieceAt(r.next), min(pieceAt(r.end), size), size); err != nil {
			return nil, o, err
		}
	}
	if want != nil && r.next == 0 && r.end == r.all {
		r.sum, r.want = sha256.New(), want.SHA256
		r.sum.Write(h[:])
	}
	r.body = body
	// The first piece now: most damage then shows before anyone was told
	// that there is an answer
	r.fill()
	if r.err != nil {
		return nil, o, r.err
	}
	return r, o, nil
}

// checkEnd opens the object's last piece.
func (e *Encrypted) checkEnd(ctx context.Context, name string, r *opener) error {
	last := r.all - 1
	body, _, err := e.fetch(ctx, name, pieceAt(last), r.size, r.size)
	if err != nil {
		return err
	}
	defer body.Close()
	piece := make([]byte, r.size-pieceAt(last))
	if _, err := io.ReadFull(body, piece); err != nil {
		return err
	}
	_, err = r.cipher.open(piece, last, true)
	return err
}

func (e *Encrypted) Stat(ctx context.Context, name string) (Object, error) {
	if _, err := e.inside(name); err != nil {
		return Object{}, err
	}
	o, err := e.store.Stat(ctx, name)
	if err != nil {
		return Object{}, err
	}
	if o.Size, err = DataSize(o.Size); err != nil {
		return Object{}, fmt.Errorf("%s: %w", name, err)
	}
	return o, nil
}

func (e *Encrypted) List(ctx context.Context, prefix, after string) ([]Object, bool, error) {
	objects, more, err := e.store.List(ctx, prefix, after)
	for i := range objects {
		var bad error
		if objects[i].Size, bad = DataSize(objects[i].Size); bad != nil {
			objects[i].Size = -1
		}
	}
	return objects, more, err
}

func (e *Encrypted) Delete(ctx context.Context, names ...string) error {
	for _, name := range names {
		if _, err := e.inside(name); err != nil {
			return err
		}
	}
	return e.store.Delete(ctx, names...)
}

func (e *Encrypted) Sweep(ctx context.Context, before time.Time) (int, error) {
	return e.store.Sweep(ctx, before)
}

// Check reads an object as it's stored and compares it with what was kept
// when it was written. It needs no key: for an encrypted object, give the
// store below the Encrypted. ErrDamaged when it's another, ErrNotFound when
// it's gone; any other error says nothing about the object.
func Check(ctx context.Context, s Store, want Stored) error {
	body, o, err := s.Get(ctx, want.Name, 0, End)
	if err != nil {
		return err
	}
	defer body.Close()
	if o.Size != want.Size {
		return fmt.Errorf("%s: %w: it has %d bytes, not %d", want.Name, ErrDamaged, o.Size, want.Size)
	}
	sum := sha256.New()
	if _, err := io.Copy(sum, body); err != nil {
		return fmt.Errorf("checking %s: %w", want.Name, err)
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != want.SHA256 {
		return fmt.Errorf("%s: %w: its SHA-256 is %s, not %s", want.Name, ErrDamaged, got, want.SHA256)
	}
	return nil
}
