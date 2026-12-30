package main

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

const adminSocket = "/run/docktrine-lb/admin.sock"

// event is what's kept of the gateway's (lb/docktrine/events.go), with who
// sent it. The new fields are pointers: an older gateway doesn't have them.
type event struct {
	Time       time.Time `json:"time"`
	RequestID  string    `json:"request_id"`
	Route      string    `json:"route"`
	Client     string    `json:"client"`
	Method     string    `json:"method"`
	Path       string    `json:"path"`
	RuleID     int       `json:"rule_id"`
	Message    string    `json:"message"`
	Severity   string    `json:"severity,omitempty"`
	Variable   string    `json:"variable,omitempty"`
	Value      string    `json:"value,omitempty"`
	Blocked    bool      `json:"blocked,omitempty"`
	WouldBlock bool      `json:"would_block,omitempty"`
	Patch      string    `json:"patch,omitempty"`
	OverLimit  string    `json:"over_limit,omitempty"`
	Status     *int      `json:"status"`
	// Every 2xx and 3xx, and only 2xx and 304 to requests that matched nothing
	ClientAny   *int  `json:"client_any"`
	ClientOK    *int  `json:"client_ok"`
	Credentials *bool `json:"credentials"`

	// The label
	Kind string `json:"kind,omitempty"`
	Case string `json:"case,omitempty"`
}

// collector reads the gateway's events into a file.
type collector struct {
	client *http.Client
	file   *os.File
	w      *bufio.Writer
	after  uint64
	n      int
}

func newCollector(socket, out string) (*collector, error) {
	f, err := os.OpenFile(out, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	return &collector{file: f, w: bufio.NewWriter(f), client: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}}, nil
}

func (c *collector) drain() error {
	for {
		resp, err := c.client.Get(fmt.Sprintf("http://lb/docktrine/waf/events?after=%d", c.after))
		if err != nil {
			return err
		}
		var page struct {
			Lost   uint64            `json:"lost"`
			More   bool              `json:"more"`
			Events []json.RawMessage `json:"events"`
		}
		err = json.NewDecoder(resp.Body).Decode(&page)
		resp.Body.Close()
		if err != nil {
			return err
		}
		if page.Lost > 0 {
			return fmt.Errorf("%d events were lost: send slower", page.Lost)
		}
		for _, raw := range page.Events {
			var s struct {
				Seq uint64 `json:"seq"`
			}
			if err := json.Unmarshal(raw, &s); err != nil {
				return err
			}
			c.after = s.Seq
			c.w.Write(raw)
			c.w.WriteByte('\n')
			c.n++
		}
		if !page.More {
			return nil
		}
	}
}

func (c *collector) close() error {
	if err := c.w.Flush(); err != nil {
		return err
	}
	return c.file.Close()
}

// collect puts labels on collected events.
func collect(args []string) error {
	fs := flag.NewFlagSet("events", flag.ExitOnError)
	labels := fs.String("labels", "labels.jsonl", "who each visitor is")
	in := fs.String("in", "events.jsonl", "what send collected")
	out := fs.String("out", "labelled.jsonl.gz", "gets the labelled events")
	few := fs.Int("few", 0, "keep this many attacks per rule of the kinds that have them all (0: all)")
	fs.Parse(args)
	who := map[string]visitor{}
	err := lines(*labels, func(b []byte) error {
		var v visitor
		err := json.Unmarshal(b, &v)
		who[v.Client] = v
		return err
	})
	if err != nil {
		return err
	}
	f, err := os.Create(*out)
	if err != nil {
		return err
	}
	defer f.Close()
	z, _ := gzip.NewWriterLevel(f, gzip.BestCompression)
	enc := json.NewEncoder(z)
	enc.SetEscapeHTML(false)
	kept := map[string]map[string]bool{}
	err = lines(*in, func(b []byte) error {
		var e event
		if err := json.Unmarshal(b, &e); err != nil {
			return err
		}
		v, ok := who[e.Client]
		if !ok {
			return fmt.Errorf("nobody has the address %s", e.Client)
		}
		e.Kind, e.Case = v.Kind, v.Case
		if *few > 0 && (v.Kind == "attack-alone" || v.Kind == "attack-fooler" || v.Kind == "attack-mixed") {
			rule, _, _ := strings.Cut(v.Case, "-")
			k := v.Kind + rule
			if v.Kind == "attack-mixed" {
				// One case has all of a rule's
				k = "attack-mixed"
			}
			if kept[k] == nil {
				kept[k] = map[string]bool{}
			}
			if kept[k][v.Case] = kept[k][v.Case] || len(kept[k]) < *few; !kept[k][v.Case] {
				delete(kept[k], v.Case)
				return nil
			}
		}
		return enc.Encode(e)
	})
	if err != nil {
		return err
	}
	return z.Close()
}

// lines calls f with each line of a file, gzipped or not.
func lines(file string, f func([]byte) error) error {
	r, err := os.Open(file)
	if err != nil {
		return err
	}
	defer r.Close()
	var in io.Reader = r
	if strings.HasSuffix(file, ".gz") {
		if in, err = gzip.NewReader(r); err != nil {
			return err
		}
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		if err := f(sc.Bytes()); err != nil {
			return err
		}
	}
	return sc.Err()
}
