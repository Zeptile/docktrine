package sending

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/storage"
)

// failing takes some and then no more.
type failing struct{ *storage.Disk }

func (f failing) PutStream(ctx context.Context, name string, data io.Reader) error {
	io.CopyN(io.Discard, data, 1<<20)
	return errors.New("the disk is full")
}

// A store without parts gets the object in one piece, and only a whole one.
func TestStream(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	disk, err := storage.NewDisk(dir)
	if err != nil {
		t.Fatal(err)
	}
	b := newBed(t, all)
	send := func(name string, to storage.Store, size int, damage func(Conn) Conn) (storage.Stored, []byte, error) {
		key, err := b.keys.All[b.keys.Write].ForObject("backups/x/" + name)
		if err != nil {
			t.Fatal(err)
		}
		from, data := file(t, size)
		c := b.connect()
		if damage != nil {
			c = damage(c)
		}
		stored, err := Receive(t.Context(), c, to, install+"/backups/x/"+name, Order{Key: key, File: from, PartSize: partSize})
		<-b.helper
		return stored, data, err
	}

	for name, size := range map[string]int{"empty": 0, "small": 1000, "parts": 3*partSize + 17} {
		stored, want, err := send(name, disk, size, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		e, err := storage.NewEncrypted(disk, install, b.keys)
		if err != nil {
			t.Fatal(err)
		}
		body, _, err := e.GetStored(t.Context(), stored, 0, storage.End)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, err := io.ReadAll(body)
		body.Close()
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: %d bytes came back of %d: %v", name, len(got), len(want), err)
		}
		if err := disk.Delete(t.Context(), stored.Name); err != nil {
			t.Fatal(err)
		}
	}

	for name, c := range map[string]struct {
		to     storage.Store
		damage func(Conn) Conn
		want   string
	}{
		"cut": {disk, func(c Conn) Conn {
			c.Data = io.MultiReader(io.LimitReader(c.Data, partSize+1000), readerFunc(func([]byte) (int, error) { c.Close(); return 0, io.EOF }))
			return c
		}, ""},
		"changed": {disk, func(c Conn) Conn {
			from, n := c.Data, 0
			c.Data = readerFunc(func(p []byte) (int, error) {
				m, err := from.Read(p)
				if n += m; m > 0 && n > partSize {
					p[0] ^= 1
				}
				return m, err
			})
			return c
		}, "or others"},
		"full": {failing{disk}, nil, "the disk is full"},
	} {
		if _, _, err := send(name, c.to, 3*partSize, c.damage); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
		if left, _ := os.ReadDir(dir); len(left) > 0 {
			t.Errorf("%s: left behind %v", name, left)
		}
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }
