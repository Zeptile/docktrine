// objects writes objects and keeps a list of their checksums, then checks
// every object against that list. The storage test bed (../bed.sh) uses it to
// find what a failure lost.
//
//	objects put   -s3 http://172.30.0.11:3900/bucket -list written -for 60s
//	objects check -s3 http://172.30.0.12:3900/bucket -list written
//	objects put   -dir /data/files -list - -count 1000
//	objects put   -disk /data/files -list - -count 1000
//	objects put   -outside http://172.30.0.11:3900/bucket -list - -count 1000
//
// -s3 and -dir write in the simplest way, -outside and -disk as Docktrine does
// (internal/storage), encrypted with -encrypt PASSPHRASE.
//
// An object goes on the list only once the store has confirmed it, so
// everything listed must be there, whatever happened since. One that got no
// answer may be there or not, and isn't listed. The list is what sha256sum
// writes, so for a directory `sha256sum -c` can read it too.
//
// The keys for S3 are in AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY, and the
// region in AWS_REGION (us-east-1).
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	mrand "math/rand/v2"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

// A store keeps objects. put returns nil only when the store confirmed it;
// get returns fs.ErrNotExist when the store says there is no such object.
type store interface {
	put(ctx context.Context, key, sum string, size int64, body io.Reader) error
	get(ctx context.Context, key string) (io.ReadCloser, error)
}

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "objects:", err)
		os.Exit(1)
	}
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 || (args[0] != "put" && args[0] != "check") {
		return errors.New("use: objects put|check (-s3 URL/BUCKET | -outside URL/BUCKET | -dir DIRECTORY | -disk DIRECTORY) -list FILE; -h shows the rest")
	}
	f := flag.NewFlagSet("objects "+args[0], flag.ContinueOnError)
	f.SetOutput(stderr)
	s3URL := f.String("s3", "", "the store's address and the bucket: http://host:port/bucket")
	dir := f.String("dir", "", "a directory, in place of S3")
	disk := f.String("disk", "", "a directory that exists, used through Docktrine's own storage code")
	outside := f.String("outside", "", "as -s3, used through Docktrine's own storage code: it tries again after a failure")
	passphrase := f.String("encrypt", "", "with -disk or -outside: encrypt the objects, with a key made from this")
	list := f.String("list", "", "the list of checksums; - is standard output (put) or input (check)")
	parallel := f.Int("parallel", 4, "how many objects at the same time")
	timeout := f.Duration("timeout", 30*time.Second, "how long one object may take")
	var p putOptions
	var giveUp int
	if args[0] == "check" {
		f.IntVar(&giveUp, "give-up", 20, "stop after this many unreadable objects in a row; 0 reads on")
	}
	if args[0] == "put" {
		f.IntVar(&p.count, "count", 100, "how many objects to write")
		f.DurationVar(&p.duration, "for", 0, "keep writing for this long, in place of -count")
		f.DurationVar(&p.pause, "pause", 0, "wait this long after each object, for steady light use")
		f.Int64Var(&p.min, "min", 1<<10, "smallest object, in bytes")
		f.Int64Var(&p.max, "max", 1<<20, "largest object, in bytes")
		f.StringVar(&p.prefix, "prefix", "", "start of every key (default: a new one each time)")
	}
	sync := f.Bool("sync", false, "with put -dir: a file counts as written once it is on the disk (fsync)")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	switch {
	case f.NArg() > 0:
		return fmt.Errorf("don't know what %q is for", f.Arg(0))
	case *list == "":
		return errors.New("-list is missing")
	case given(*s3URL, *outside, *dir, *disk) != 1:
		return errors.New("give one of -s3, -outside, -dir and -disk")
	case *passphrase != "" && *disk == "" && *outside == "":
		return errors.New("-encrypt only goes with -disk and -outside")
	case *parallel < 1:
		return errors.New("-parallel must be at least 1")
	}

	var s store = dirStore{path: *dir, sync: *sync}
	var err error
	switch {
	case *s3URL != "":
		s, err = newS3(*s3URL)
	case *outside != "":
		s, err = newOutside(*outside, *passphrase)
	case *disk != "":
		s, err = newDisk(*disk, *passphrase)
	}
	if err != nil {
		return err
	}

	if args[0] == "check" {
		in := stdin
		if *list != "-" {
			file, err := os.Open(*list)
			if err != nil {
				return err
			}
			defer file.Close()
			in = file
		}
		return check(s, in, stdout, stderr, *parallel, giveUp, *timeout)
	}

	if p.min < 0 || p.max < p.min {
		return errors.New("-max must be at least -min")
	}
	if p.prefix == "" {
		p.prefix = time.Now().UTC().Format("20060102-150405-") + strings.ToLower(rand.Text()[:6])
	}
	out := stdout
	if *list != "-" {
		file, err := os.OpenFile(*list, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer file.Close()
		out = file
	}
	p.parallel, p.timeout = *parallel, *timeout
	return put(s, p, out, stderr)
}

func given(values ...string) (n int) {
	for _, v := range values {
		if v != "" {
			n++
		}
	}
	return n
}

type putOptions struct {
	count    int
	duration time.Duration
	pause    time.Duration
	min, max int64
	prefix   string
	parallel int
	timeout  time.Duration
}

// content is the object's bytes, made from its key, so nothing has to be kept
// in memory to read it twice.
func content(key string, size int64) io.Reader {
	return io.LimitReader(mrand.NewChaCha8(sha256.Sum256([]byte(key))), size)
}

func put(s store, o putOptions, list, stderr io.Writer) error {
	var mu sync.Mutex
	var written, failed int
	var bytes int64
	var longest time.Duration
	var listErr error

	// Asked to stop: finish what was begun, and say what was written
	asked, done := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer done()

	next := make(chan int)
	stop := make(chan struct{}) // the list can't be written: stop
	start := time.Now()
	go func() {
		defer close(next)
		for i := 0; o.duration > 0 && time.Since(start) < o.duration || o.duration == 0 && i < o.count; i++ {
			select {
			case next <- i:
			case <-stop:
				return
			case <-asked.Done():
				return
			}
		}
	}()

	var wg sync.WaitGroup
	for range o.parallel {
		wg.Go(func() {
			for i := range next {
				key := fmt.Sprintf("%s/%06d", o.prefix, i)
				size := o.min + mrand.Int64N(o.max-o.min+1)
				h := sha256.New()
				io.Copy(h, content(key, size))
				sum := hex.EncodeToString(h.Sum(nil))

				began := time.Now()
				ctx, cancel := context.WithTimeout(context.Background(), o.timeout)
				err := s.put(ctx, key, sum, size, content(key, size))
				cancel()

				mu.Lock()
				longest = max(longest, time.Since(began))
				if err != nil {
					failed++
					fmt.Fprintf(stderr, "%s not confirmed: %s: %v\n", time.Now().Format(time.TimeOnly), key, err)
				} else if _, err := fmt.Fprintf(list, "%s  %s\n", sum, key); err != nil {
					if listErr == nil {
						listErr = err
						close(stop)
					}
				} else {
					written++
					bytes += size
				}
				mu.Unlock()
				time.Sleep(o.pause)
				if err != nil {
					time.Sleep(200 * time.Millisecond) // a store that is gone refuses at once
				}
			}
		})
	}
	wg.Wait()

	took := time.Since(start)
	fmt.Fprintf(stderr, "%d written (%.1f MB) in %s, %.1f MB/s, slowest %s; %d not confirmed\n", written,
		float64(bytes)/1e6, took.Round(time.Millisecond), float64(bytes)/1e6/took.Seconds(),
		longest.Round(time.Millisecond), failed)
	if listErr != nil {
		return fmt.Errorf("writing the list: %w", listErr)
	}
	if failed > 0 {
		return fmt.Errorf("%d objects were not confirmed", failed)
	}
	return nil
}

type entry struct{ key, sum string }

// readList reads the list. When the writer was cut off, its last line can be
// half a line: that one is left out.
func readList(in io.Reader, stderr io.Writer) ([]entry, error) {
	var entries []entry
	at := map[string]int{}
	r := bufio.NewReader(in)
	for n := 1; ; n++ {
		line, err := r.ReadString('\n')
		if err == io.EOF {
			if line != "" {
				fmt.Fprintf(stderr, "the list ends in half a line, left out: %q\n", line)
			}
			return entries, nil
		}
		if err != nil {
			return nil, err
		}
		sum, key, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "  ")
		if raw, err := hex.DecodeString(sum); !ok || key == "" || err != nil || len(raw) != sha256.Size {
			return nil, fmt.Errorf("line %d of the list isn't a checksum and a key: %q", n, line)
		}
		if i, seen := at[key]; seen { // written again: the last one counts
			entries[i].sum = sum
			continue
		}
		at[key] = len(entries)
		entries = append(entries, entry{key, sum})
	}
}

// check reads every object on the list. What is wrong goes to stdout, one
// object a line. Only a missing or changed object is lost: one that can't be
// read may be back when the store is. After giveUp of those in a row the store
// itself is gone, and waiting for each of the others would take hours.
func check(s store, list io.Reader, stdout, stderr io.Writer, parallel, giveUp int, timeout time.Duration) error {
	entries, err := readList(list, stderr)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return errors.New("the list is empty, so there is nothing to check")
	}

	results := make([]string, len(entries)) // "" is good
	var mu sync.Mutex
	next, inARow := 0, 0
	take := func() (int, bool) {
		mu.Lock()
		defer mu.Unlock()
		if next == len(entries) || giveUp > 0 && inARow >= giveUp {
			return 0, false
		}
		next++
		return next - 1, true
	}
	var wg sync.WaitGroup
	for range parallel {
		wg.Go(func() {
			for i, ok := take(); ok; i, ok = take() {
				result := checkOne(s, entries[i], timeout)
				mu.Lock()
				results[i] = result
				if strings.HasPrefix(result, "unreadable") {
					inARow++
				} else {
					inARow = 0
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()

	counts := map[string]int{}
	for i, result := range results[:next] {
		kind, _, _ := strings.Cut(result, ":")
		counts[kind]++
		if result != "" {
			fmt.Fprintf(stdout, "%s  %s\n", entries[i].key, result)
		}
	}
	fmt.Fprintf(stderr, "%d checked: %d good, %d missing, %d changed, %d unreadable\n", next,
		counts[""], counts["missing"], counts["changed"], counts["unreadable"])
	if left := len(entries) - next; left > 0 {
		return fmt.Errorf("the store doesn't answer: gave up after %d in a row, with %d objects not checked", inARow, left)
	}
	if bad := len(entries) - counts[""]; bad > 0 {
		return fmt.Errorf("%d of %d objects are not as written", bad, len(entries))
	}
	return nil
}

func checkOne(s store, e entry, timeout time.Duration) string {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	body, err := s.get(ctx, e.key)
	if errors.Is(err, fs.ErrNotExist) {
		return "missing"
	}
	if err != nil {
		return fmt.Sprintf("unreadable: %v", err)
	}
	defer body.Close()
	h := sha256.New()
	size, err := io.Copy(h, body)
	if err != nil {
		return fmt.Sprintf("unreadable: after %d bytes: %v", size, err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != e.sum {
		return fmt.Sprintf("changed: %d bytes, sha256 %s", size, got)
	}
	return ""
}
