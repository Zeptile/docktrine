package storage

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
)

// The format of an encrypted object, as the design has it: a header, then the
// data in pieces, each with a tag of its own.

var (
	// ErrDamaged: the object isn't what was written under this name. It was
	// changed, cut short, or is another one.
	ErrDamaged = errors.New("the object isn't as it was written")
	// ErrNoKey: the storage key that the object names isn't known here.
	ErrNoKey = errors.New("the storage key isn't known")
)

const (
	magic      = "DKTO"
	version    = 1
	pieceBits  = 16
	pieceSize  = 1 << pieceBits
	tagSize    = 16
	sealedSize = pieceSize + tagSize // of a full piece
	headerSize = 48
	saltAt     = 16
)

type header [headerSize]byte

func (h *header) keyID() KeyID { return KeyID(h[8:saltAt]) }

func (h *header) check() error {
	switch {
	case string(h[:4]) != magic:
		return fmt.Errorf("%w: it isn't an encrypted one", ErrDamaged)
	case h[4] != version || h[5] != pieceBits || h[6] != 0 || h[7] != 0:
		return fmt.Errorf("%w: its format, %x, isn't known here", ErrDamaged, h[4:8])
	}
	return nil
}

// KeyID says which storage key an object needs. It's no secret.
type KeyID [8]byte

func (id KeyID) String() string { return hex.EncodeToString(id[:]) }

// Key is a storage key. It never leaves the gateway.
type Key struct {
	ID     KeyID
	Secret [32]byte
}

// NewKey makes a random one.
func NewKey() Key {
	var k Key
	rand.Read(k.ID[:])
	rand.Read(k.Secret[:])
	return k
}

// String keeps the secret out of logs.
func (k Key) String() string { return "storage key " + k.ID.String() }

// ObjectKey encrypts one object, and is of no use for any other. A node gets
// this in place of a storage key.
//
// Use it for one write only. Different data under the same one, as when a
// volume is read again after a failure, would show what differs: make a new
// one for each try.
type ObjectKey struct {
	Header []byte `json:"header"`
	Key    []byte `json:"key"`
}

// ForObject makes the key for writing an object once. inside is its name
// after the install's ID, which then opens only under that name.
func (k Key) ForObject(inside string) (ObjectKey, error) {
	var h header
	copy(h[:], magic)
	h[4], h[5] = version, pieceBits
	copy(h[8:], k.ID[:])
	rand.Read(h[saltAt:])
	return k.forHeader(&h, inside)
}

func (k Key) forHeader(h *header, inside string) (ObjectKey, error) {
	key, err := hkdf.Key(sha256.New, k.Secret[:], h[saltAt:], "docktrine object 1\x00"+inside, 32)
	return ObjectKey{Header: h[:], Key: key}, err
}

func (k ObjectKey) cipher() (*pieceCipher, error) {
	if len(k.Header) != headerSize || len(k.Key) != 32 {
		return nil, errors.New("not the key of an object")
	}
	block, err := aes.NewCipher(k.Key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	return &pieceCipher{aead: aead, header: k.Header}, err
}

type pieceCipher struct {
	aead   cipher.AEAD
	header []byte
}

func nonce(number int64, last bool) []byte {
	n := make([]byte, 12)
	if last {
		n[0] = 1
	}
	binary.BigEndian.PutUint64(n[4:], uint64(number))
	return n
}

// seal works in place: piece needs room for the tag.
func (c *pieceCipher) seal(piece []byte, number int64, last bool) []byte {
	return c.aead.Seal(piece[:0], nonce(number, last), piece, c.header)
}

func (c *pieceCipher) open(piece []byte, number int64, last bool) ([]byte, error) {
	data, err := c.aead.Open(piece[:0], nonce(number, last), piece, c.header)
	if err != nil {
		return nil, fmt.Errorf("%w: piece %d doesn't open", ErrDamaged, number)
	}
	return data, nil
}

// SealedSize is how large size bytes are once encrypted.
func SealedSize(size int64) int64 {
	pieces := max(1, (size+pieceSize-1)/pieceSize)
	return headerSize + size + pieces*tagSize
}

// DataSize is how much data an encrypted object of size bytes holds.
// ErrDamaged when none has that size.
func DataSize(size int64) (int64, error) {
	pieces := pieceCount(size)
	data := size - headerSize - pieces*tagSize
	// Only an empty object has an empty piece
	if data < 0 || SealedSize(data) != size {
		return 0, fmt.Errorf("%w: no encrypted object has %d bytes", ErrDamaged, size)
	}
	return data, nil
}

func pieceCount(size int64) int64 {
	return max(1, (size-headerSize-1)/sealedSize+1)
}

// pieceAt is where a piece starts in the object.
func pieceAt(number int64) int64 { return headerSize + number*sealedSize }

// Stored is what is kept about an object that was written, to tell later
// whether it's still the same. Size and SHA256 are of the object as it's
// stored, so encrypted ones can be checked without a key.
type Stored struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Sealer encrypts what it reads from data.
type Sealer struct {
	from   io.Reader
	cipher *pieceCipher
	number int64
	// The data of the next piece, and one byte more: only that tells whether
	// it's the last one
	next []byte
	have int
	// Encrypted, and not given out yet
	out  []byte
	buf  []byte
	done error

	given int64
	sum   hash.Hash
}

// Seal encrypts data of any length. An error of data is the sealer's too, and
// then what was given out never opens as a whole object.
func (k ObjectKey) Seal(data io.Reader) (*Sealer, error) {
	c, err := k.cipher()
	if err != nil {
		return nil, err
	}
	return &Sealer{from: data, cipher: c, out: k.Header, sum: sha256.New(),
		next: make([]byte, pieceSize+1), buf: make([]byte, sealedSize)}, nil
}

func (s *Sealer) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(s.out) == 0 {
		if s.done == nil {
			s.seal()
		}
		if len(s.out) == 0 {
			return 0, s.done
		}
	}
	n := copy(p, s.out)
	s.sum.Write(s.out[:n])
	s.given += int64(n)
	s.out = s.out[n:]
	return n, nil
}

func (s *Sealer) seal() {
	// Not io.ReadFull: it says the same when the data ends and when a
	// connection broke, and half the data would pass for all of it
	for empty := 0; s.have < len(s.next); {
		n, err := s.from.Read(s.next[s.have:])
		s.have += n
		if err == io.EOF {
			s.done = err
			break
		}
		if err != nil {
			s.done = err
			return
		}
		if n > 0 {
			empty = 0
		} else if empty++; empty == 100 {
			s.done = io.ErrNoProgress
			return
		}
	}
	last := s.have < len(s.next)
	if !last {
		// The byte too many may have come together with the end
		s.done = nil
	}
	n := copy(s.buf, s.next[:min(s.have, pieceSize)])
	s.out = s.cipher.seal(s.buf[:n], s.number, last)
	s.have = copy(s.next, s.next[n:s.have])
	s.number++
}

// Stored is about what was given out so far, so ask once all of it was.
func (s *Sealer) Stored(name string) Stored {
	return Stored{Name: name, Size: s.given, SHA256: hex.EncodeToString(s.sum.Sum(nil))}
}

// opener gives the data of some pieces, each after its check.
type opener struct {
	name   string
	body   io.ReadCloser
	cipher *pieceCipher
	// The piece that is next, the one after the last wanted, and how many
	// the object has
	next, end, all int64
	size           int64 // of the object, as it's stored
	skip, left     int64 // bytes of data
	buf, out       []byte
	err            error
	// Of everything in body, when its checksum is known
	sum  hash.Hash
	want string
}

func (o *opener) Read(p []byte) (int, error) {
	for len(o.out) == 0 {
		if o.err == io.EOF {
			return 0, io.EOF
		}
		if o.err != nil {
			return 0, fmt.Errorf("reading %s: %w", o.name, o.err)
		}
		if len(p) == 0 {
			return 0, nil
		}
		o.fill()
	}
	n := copy(p, o.out)
	o.out = o.out[n:]
	return n, nil
}

func (o *opener) Close() error { return o.body.Close() }

// fill opens the next piece, or sets err.
func (o *opener) fill() {
	if o.next == o.end {
		o.err = io.EOF
		return
	}
	at := pieceAt(o.next)
	piece := o.buf[:min(sealedSize, o.size-at)]
	if _, err := io.ReadFull(o.body, piece); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		o.err = err
		return
	}
	last := o.next == o.all-1
	if o.sum != nil {
		o.sum.Write(piece)
		if last {
			if got := hex.EncodeToString(o.sum.Sum(nil)); got != o.want {
				o.err = fmt.Errorf("%w: its SHA-256 is %s, not %s", ErrDamaged, got, o.want)
				return
			}
		}
	}
	data, err := o.cipher.open(piece, o.next, last)
	if err != nil {
		o.err = err
		return
	}
	o.next++
	data = data[o.skip:]
	o.skip = 0
	o.out = data[:min(int64(len(data)), o.left)]
	o.left -= int64(len(o.out))
}
