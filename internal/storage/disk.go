package storage

import (
	"context"
	crand "crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Disk keeps objects as files below a directory of this machine, under their
// own names.
//
// A write goes to a file beside the final one, whose name starts with
// unfinished, and is synced, renamed, and its directories synced. So a file
// with an object's name is always whole.
type Disk struct {
	dir string
}

var (
	_ NewPutter = (*Disk)(nil)
	_ Streamer  = (*Disk)(nil)
)

const unfinished = ".put-"

// NewDisk uses a directory that exists. It's never made here, and every call
// fails while it's away: a disk that isn't mounted must not look like an
// empty one, or be written to beside it.
func NewDisk(dir string) (*Disk, error) {
	d := &Disk{dir: dir}
	root, err := d.open()
	if err != nil {
		return nil, err
	}
	return d, root.Close()
}

func (d *Disk) Provides() Provides {
	return Provides{Ranges: true, Large: true, PutNew: true}
}

// open is done for each call, so nothing keeps the disk from being unmounted.
// Nothing reached through an os.Root is outside of it.
func (d *Disk) open() (*os.Root, error) {
	root, err := os.OpenRoot(d.dir)
	if err != nil {
		// Not wrapped with %w: "not found" here isn't about an object
		return nil, fmt.Errorf("the storage directory can't be used: %v", err)
	}
	return root, nil
}

// gone is when a name leads nowhere: nothing is there, or a file stands where
// a directory would be.
func gone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func (d *Disk) Put(ctx context.Context, name string, size int64, data io.Reader) error {
	if size < 0 {
		return fmt.Errorf("%s: %w: %d", name, ErrSize, size)
	}
	return d.put(ctx, name, size, data, (*os.Root).Rename)
}

// PutStream is Put with data of any size.
func (d *Disk) PutStream(ctx context.Context, name string, data io.Reader) error {
	return d.put(ctx, name, anySize, data, (*os.Root).Rename)
}

// anySize is put's size when it isn't known.
const anySize = -1

// PutNew gives the finished file its name with a hard link, which fails when
// the name is taken.
func (d *Disk) PutNew(ctx context.Context, name string, size int64, data io.Reader) error {
	if size < 0 {
		return fmt.Errorf("%s: %w: %d", name, ErrSize, size)
	}
	if _, err := d.Stat(ctx, name); err == nil {
		return fmt.Errorf("%s: %w", name, ErrExists)
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	return d.put(ctx, name, size, data, func(root *os.Root, from, to string) error {
		err := root.Link(from, to)
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%s: %w", name, ErrExists)
		}
		if err != nil {
			return err
		}
		return root.Remove(from)
	})
}

func (d *Disk) put(ctx context.Context, name string, size int64, data io.Reader,
	place func(root *os.Root, from, to string) error) error {
	if err := CheckName(name); err != nil {
		return err
	}
	root, err := d.open()
	if err != nil {
		return err
	}
	defer root.Close()

	dir := path.Dir(name)
	temp := path.Join(dir, unfinished+crand.Text())
	file, err := create(root, dir, temp)
	if err != nil {
		return fmt.Errorf("writing %s: %w", name, err)
	}
	err = fill(ctx, file, size, data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = place(root, temp, name)
	}
	if err != nil {
		root.Remove(temp)
		// Also the directories that were made for it
		tidy(root, map[string]bool{dir: true})
		return fmt.Errorf("writing %s: %w", name, err)
	}
	// The file's name is in its directory, and the directory's in the one
	// above. All of them, also those that were there: another write may have
	// made them a moment ago and not synced them yet
	for ; ; dir = path.Dir(dir) {
		// Gone again: someone deleted the object
		if err := syncDir(root, dir); err != nil && !gone(err) {
			return fmt.Errorf("writing %s: %w", name, err)
		}
		if dir == "." {
			return nil
		}
	}
}

// create makes the file and its directories. Delete removes directories that
// are empty, so they may go again before the file is in them: then it's tried
// for some seconds.
func create(root *os.Root, dir, temp string) (*os.File, error) {
	end := time.Now().Add(5 * time.Second)
	for try := 1; ; try++ {
		err := root.MkdirAll(dir, 0o700)
		if err == nil {
			var file *os.File
			file, err = root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err == nil {
				return file, nil
			}
		}
		// It exists: MkdirAll found a directory there, and then it was gone.
		// Or a file is in the way, which stays
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrExist) || inTheWay(root, dir) || time.Now().After(end) {
			return nil, err
		}
		if try > 10 {
			time.Sleep(rand.N(time.Millisecond))
		}
	}
}

// inTheWay: something that isn't a directory is where dir, or one above it,
// would be.
func inTheWay(root *os.Root, dir string) bool {
	for ; dir != "."; dir = path.Dir(dir) {
		if info, err := root.Stat(dir); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// fill copies exactly size bytes, or all when it's anySize.
func fill(ctx context.Context, file io.Writer, size int64, data io.Reader) error {
	data = &reader{ctx: ctx, from: data}
	if size == anySize {
		_, err := io.Copy(file, data)
		return err
	}
	n, err := io.Copy(file, io.LimitReader(data, size))
	if err != nil {
		return err
	}
	if n < size {
		return fmt.Errorf("%w: %d bytes, not %d", ErrSize, n, size)
	}
	return atEnd(data, size)
}

// atEnd checks that nothing comes after the size bytes that were read.
func atEnd(data io.Reader, size int64) error {
	switch n, err := io.ReadFull(data, make([]byte, 1)); {
	case n > 0:
		return fmt.Errorf("%w: more than %d bytes", ErrSize, size)
	case err != io.EOF:
		return err
	}
	return nil
}

// reader stops when ctx does.
type reader struct {
	ctx  context.Context
	from io.Reader
}

func (r *reader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.from.Read(p)
}

func syncDir(root *os.Root, dir string) error {
	f, err := root.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func (d *Disk) Get(ctx context.Context, name string, from, to int64) (io.ReadCloser, Object, error) {
	root, o, err := d.find(ctx, name)
	if err != nil {
		return nil, Object{}, err
	}
	defer root.Close()
	file, err := root.Open(name)
	if gone(err) {
		return nil, Object{}, fmt.Errorf("%s: %w", name, ErrNotFound)
	}
	if err != nil {
		return nil, Object{}, fmt.Errorf("reading %s: %w", name, err)
	}
	// What was opened counts: it may have been replaced since
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, Object{}, fmt.Errorf("reading %s: %w", name, err)
	}
	o.Size, o.Modified = info.Size(), info.ModTime()

	whole := from == 0 && to == End
	if to == End || to > o.Size {
		to = o.Size
	}
	if !whole && (from < 0 || from >= to) {
		file.Close()
		return nil, Object{}, fmt.Errorf("%s: %w", name, ErrRange)
	}
	if _, err := file.Seek(from, io.SeekStart); err != nil {
		file.Close()
		return nil, Object{}, fmt.Errorf("reading %s: %w", name, err)
	}
	return &part{Closer: file, data: &reader{ctx: ctx, from: file}, left: to - from}, o, nil
}

// part gives left bytes, and an error when the file ends before.
type part struct {
	io.Closer
	data io.Reader
	left int64
}

func (p *part) Read(b []byte) (int, error) {
	if p.left == 0 {
		return 0, io.EOF
	}
	n, err := p.data.Read(b[:min(int64(len(b)), p.left)])
	p.left -= int64(n)
	if err == io.EOF && p.left > 0 {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func (d *Disk) Stat(ctx context.Context, name string) (Object, error) {
	root, o, err := d.find(ctx, name)
	if err != nil {
		return Object{}, err
	}
	return o, root.Close()
}

// find looks for an object, and leaves the root open when it's there.
func (d *Disk) find(ctx context.Context, name string) (*os.Root, Object, error) {
	if err := CheckName(name); err != nil {
		return nil, Object{}, err
	}
	if err := ctx.Err(); err != nil {
		return nil, Object{}, err
	}
	root, err := d.open()
	if err != nil {
		return nil, Object{}, err
	}
	info, err := root.Lstat(name)
	switch {
	case gone(err), err == nil && !info.Mode().IsRegular():
		err = fmt.Errorf("%s: %w", name, ErrNotFound)
	case err != nil:
		err = fmt.Errorf("looking for %s: %w", name, err)
	default:
		return root, Object{Name: name, Size: info.Size(), Modified: info.ModTime()}, nil
	}
	root.Close()
	return nil, Object{}, err
}

func (d *Disk) List(ctx context.Context, prefix, after string) ([]Object, bool, error) {
	if err := checkPrefix(prefix); err != nil {
		return nil, false, err
	}
	root, err := d.open()
	if err != nil {
		return nil, false, err
	}
	defer root.Close()

	var objects []Object
	full := errors.New("the page is full")
	dir := prefix[:strings.LastIndexByte(prefix, '/')+1]
	err = walk(ctx, root, dir, func(name string, entry fs.DirEntry) (bool, error) {
		if entry.IsDir() {
			name += "/"
			// All names in it start with its own, so they are all before
			// after or all behind it, unless after is one of them
			return (strings.HasPrefix(name, prefix) || strings.HasPrefix(prefix, name)) &&
				(name > after || strings.HasPrefix(after, name)), nil
		}
		if !entry.Type().IsRegular() || !strings.HasPrefix(name, prefix) || name <= after {
			return false, nil
		}
		if len(objects) == PageSize {
			return false, full
		}
		info, err := entry.Info()
		if gone(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		objects = append(objects, Object{Name: name, Size: info.Size(), Modified: info.ModTime()})
		return false, nil
	}, false)
	if err != nil && err != full {
		return nil, false, fmt.Errorf("listing %q: %w", prefix, err)
	}
	return objects, err == full, nil
}

// walk calls visit for what is below dir ("" or ending in a slash), in the
// order of the objects' names, and goes into the directories it says yes to.
// Files that can't be objects are left out, unless they are unfinished ones
// and wanted.
func walk(ctx context.Context, root *os.Root, dir string,
	visit func(name string, entry fs.DirEntry) (bool, error), wantUnfinished bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := root.Open(path.Clean(dir))
	if gone(err) {
		return nil
	}
	if err != nil {
		return err
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if gone(err) {
		return nil
	}
	if err != nil {
		return err
	}
	// A directory counts with its slash: "a-b" comes before "a/b"
	key := func(e fs.DirEntry) string {
		if e.IsDir() {
			return e.Name() + "/"
		}
		return e.Name()
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(key(a), key(b)) })
	for _, e := range entries {
		temp := !e.IsDir() && strings.HasPrefix(e.Name(), unfinished)
		if temp != wantUnfinished && !e.IsDir() || !temp && !goodPart(e.Name()) {
			continue
		}
		into, err := visit(dir+e.Name(), e)
		if err != nil {
			return err
		}
		if e.IsDir() && into {
			if err := walk(ctx, root, dir+key(e), visit, wantUnfinished); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *Disk) Delete(ctx context.Context, names ...string) error {
	for _, name := range names {
		if err := CheckName(name); err != nil {
			return err
		}
	}
	root, err := d.open()
	if err != nil {
		return err
	}
	defer root.Close()

	dirs := map[string]bool{}
	var failed []error
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			failed = append(failed, err)
			break
		}
		info, err := root.Lstat(name)
		if gone(err) || err == nil && !info.Mode().IsRegular() {
			continue
		}
		if err == nil {
			err = root.Remove(name)
		}
		if err != nil && !gone(err) {
			failed = append(failed, fmt.Errorf("deleting %s: %w", name, err))
			continue
		}
		dirs[path.Dir(name)] = true
	}
	return errors.Join(append(failed, tidy(root, dirs))...)
}

// tidy removes the directories that are empty now, and those above them, and
// syncs the first that stays.
func tidy(root *os.Root, dirs map[string]bool) error {
	stays := map[string]bool{}
	for dir := range dirs {
		for dir != "." {
			if err := root.Remove(dir); err != nil && !gone(err) {
				break
			}
			dir = path.Dir(dir)
		}
		stays[dir] = true
	}
	var failed []error
	for dir := range stays {
		err := syncDir(root, dir)
		for gone(err) && dir != "." {
			dir = path.Dir(dir)
			err = syncDir(root, dir)
		}
		if err != nil {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

func (d *Disk) Sweep(ctx context.Context, before time.Time) (int, error) {
	root, err := d.open()
	if err != nil {
		return 0, err
	}
	defer root.Close()

	swept := 0
	dirs := map[string]bool{}
	err = walk(ctx, root, "", func(name string, entry fs.DirEntry) (bool, error) {
		if entry.IsDir() {
			return true, nil
		}
		info, err := entry.Info()
		if err == nil && info.ModTime().Before(before) {
			err = root.Remove(name)
			if err == nil {
				swept++
				dirs[path.Dir(name)] = true
			}
		}
		if gone(err) {
			err = nil
		}
		return false, err
	}, true)
	return swept, errors.Join(err, tidy(root, dirs))
}
