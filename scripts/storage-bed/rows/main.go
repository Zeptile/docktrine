// rows writes to an SQLite database like a small app does, and keeps a list of
// what was confirmed, then checks a database against that list. The storage
// test bed (../litestream.sh) uses it to find what a failure lost.
//
//	rows write -db app.db -list - -for 60s -rate 20
//	rows check -db restored.db -list written
//
// Every transaction adds one row and changes another. A row goes on the list
// only once SQLite has confirmed it: its number, and when. Numbers have no
// gaps, so a database that has row 90 and not row 80 is damaged, and not just
// old.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "rows:", err)
		os.Exit(1)
	}
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 || (args[0] != "write" && args[0] != "check") {
		return errors.New("use: rows write|check -db FILE; -h shows the rest")
	}
	f := flag.NewFlagSet("rows "+args[0], flag.ContinueOnError)
	f.SetOutput(stderr)
	path := f.String("db", "", "the database")
	list := f.String("list", "", "the confirmed rows; - is standard output (write) or input (check)")
	var o writeOptions
	if args[0] == "write" {
		f.DurationVar(&o.duration, "for", 10*time.Second, "how long to write")
		f.IntVar(&o.count, "count", 0, "stop after this many rows, in place of -for")
		f.Float64Var(&o.rate, "rate", 20, "transactions a second; 0 is as fast as it goes")
		f.IntVar(&o.size, "size", 1000, "bytes in each row")
		f.StringVar(&o.synchronous, "synchronous", "FULL", "SQLite's setting: FULL or NORMAL")
		f.StringVar(&o.journal, "journal", "WAL", "SQLite's journal mode")
	}
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if *path == "" || f.NArg() > 0 {
		return errors.New("give -db, and nothing that isn't an option")
	}
	if args[0] == "check" {
		in := stdin
		switch *list {
		case "-":
		case "":
			in = strings.NewReader("")
		default:
			file, err := os.Open(*list)
			if err != nil {
				return err
			}
			defer file.Close()
			in = file
		}
		return check(*path, in, stdout)
	}
	out := io.Discard
	switch *list {
	case "":
	case "-":
		out = stdout
	default:
		file, err := os.OpenFile(*list, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer file.Close()
		out = file
	}
	return write(*path, o, out, stderr)
}

type writeOptions struct {
	duration             time.Duration
	count                int
	rate                 float64
	size                 int
	synchronous, journal string
}

// body is what row id holds, made from its number, so that a check needs
// nothing but the number.
func body(id int64, size int) []byte {
	b := make([]byte, size)
	mrand.NewChaCha8(sha256.Sum256(fmt.Append(nil, id))).Read(b)
	return b
}

func write(path string, o writeOptions, list, stderr io.Writer) error {
	db, err := sql.Open("sqlite3", fmt.Sprintf("file:%s?_busy_timeout=5000&_txlock=immediate&_journal_mode=%s&_synchronous=%s", path, o.journal, o.synchronous))
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS rows (id INTEGER PRIMARY KEY, body BLOB NOT NULL);
		CREATE TABLE IF NOT EXISTS last (one INTEGER PRIMARY KEY CHECK (one = 1), id INTEGER NOT NULL)`); err != nil {
		return err
	}
	var id int64
	if err := db.QueryRow(`SELECT coalesce(max(id), 0) FROM rows`).Scan(&id); err != nil {
		return err
	}

	asked, done := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer done()
	var written, failed int
	var longest time.Duration
	var lastErr error
	start := time.Now()
	for i := 0; asked.Err() == nil; i++ {
		if o.count > 0 && written >= o.count || o.count == 0 && time.Since(start) >= o.duration {
			break
		}
		if o.rate > 0 {
			time.Sleep(time.Until(start.Add(time.Duration(float64(i) / o.rate * float64(time.Second)))))
		}
		began := time.Now()
		err := add(db, id+1, o.size)
		longest = max(longest, time.Since(began))
		if err != nil {
			if failed++; lastErr == nil || lastErr.Error() != err.Error() {
				fmt.Fprintf(stderr, "%s not confirmed: row %d: %v\n", time.Now().Format(time.TimeOnly), id+1, err)
			}
			lastErr = err
			time.Sleep(50 * time.Millisecond)
			continue
		}
		id++
		written++
		if _, err := fmt.Fprintf(list, "%d %d\n", id, time.Now().UnixMilli()); err != nil {
			return err
		}
	}
	fmt.Fprintf(stderr, "%d written in %.1f s, %d failed, the slowest took %d ms\n",
		written, time.Since(start).Seconds(), failed, longest.Milliseconds())
	return nil
}

func add(db *sql.DB, id int64, size int) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO rows (id, body) VALUES (?, ?)`, id, body(id, size)); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO last (one, id) VALUES (1, ?) ON CONFLICT (one) DO UPDATE SET id = excluded.id`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// check prints one line of name=value, and fails when the database is damaged.
// Rows that are missing at the end are not damage: they are what was lost.
func check(path string, list io.Reader, stdout io.Writer) error {
	if _, err := os.Stat(path); err != nil {
		return err // SQLite would make an empty one
	}
	db, err := sql.Open("sqlite3", "file:"+path+"?_busy_timeout=5000")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var integrity string
	if err := db.QueryRow(`PRAGMA integrity_check(1)`).Scan(&integrity); err != nil {
		return err
	}

	rows, err := db.Query(`SELECT id, body FROM rows ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var count, newest, changed int64
	hash := sha256.New()
	for rows.Next() {
		var id int64
		var b []byte
		if err := rows.Scan(&id, &b); err != nil {
			return err
		}
		if !bytes.Equal(b, body(id, len(b))) {
			changed++
		}
		fmt.Fprintf(hash, "%d %x\n", id, sha256.Sum256(b))
		count++
		newest = id
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var last int64
	if err := db.QueryRow(`SELECT coalesce(max(id), 0) FROM last`).Scan(&last); err != nil {
		return err
	}

	var confirmed, lost, keptAt, lastAt int64 // keptAt: the first one, when none was kept
	in := bufio.NewScanner(list)
	for in.Scan() {
		var id, at int64
		if _, err := fmt.Sscan(in.Text(), &id, &at); err != nil {
			continue // the writer died while it wrote this line
		}
		if confirmed++; confirmed == 1 {
			keptAt = at
		}
		lastAt = max(lastAt, at)
		if id > newest {
			lost++
		} else {
			keptAt = max(keptAt, at)
		}
	}
	if err := in.Err(); err != nil {
		return err
	}
	lostFor := 0.0
	if lost > 0 {
		lostFor = float64(lastAt-keptAt) / 1000
	}
	gaps := newest - count
	fmt.Fprintf(stdout, "newest=%d confirmed=%d lost=%d lost_s=%.1f gaps=%d changed=%d last_wrong=%d integrity=%q hash=%s\n",
		newest, confirmed, lost, lostFor, gaps, changed, newest-last, integrity, hex.EncodeToString(hash.Sum(nil))[:16])
	if gaps != 0 || changed != 0 || last != newest || integrity != "ok" {
		return errors.New("the database is damaged")
	}
	return nil
}
