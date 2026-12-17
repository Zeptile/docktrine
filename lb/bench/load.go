package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// phase is what the clients saw between two lines on stdin.
type phase struct {
	Name     string         `json:"phase"`
	Seconds  float64        `json:"seconds"`
	Requests int            `json:"requests"`
	RPS      int            `json:"rps"`
	Failed   int            `json:"failed"`
	Errors   map[string]int `json:"errors,omitempty"`
	P50      float64        `json:"p50_ms"`
	P99      float64        `json:"p99_ms"`
	Max      float64        `json:"max_ms"`
	// With -by: who answered, and when in the phase
	By map[string]*answers `json:"by,omitempty"`

	start time.Time
	lat   []time.Duration
}

// answers is what one backend answered in a phase, its first and last
// answers in milliseconds since the phase began.
type answers struct {
	Requests int     `json:"requests"`
	First    float64 `json:"first_ms"`
	Last     float64 `json:"last_ms"`
}

// load sends GETs to a URL until stdin closes, from the failover drill
// (failover.sh). Every line on stdin starts a new phase with that name, and
// the one before is printed as JSON. A request counts in the phase it ends
// in. Anything but a 200 is a failed request; nothing is tried again.
//
//	-connect A   dial A (host:port) whatever the URL's host resolves to
//	-c N         clients, each one request at a time
//	-q N         requests a second, all clients together (0: as fast as it goes)
//	-by HEADER   count answers by this response header: which backend it was
//	-keep        keep connections alive (default: a new one per request)
func load(args []string) error {
	fs := flag.NewFlagSet("load", flag.ExitOnError)
	target := fs.String("url", "", "URL to GET")
	connect := fs.String("connect", "", "host:port to dial instead of the URL's")
	clients := fs.Int("c", 4, "clients")
	rate := fs.Int("q", 0, "requests a second in total (0: as fast as it goes)")
	keep := fs.Bool("keep", false, "keep connections alive")
	by := fs.String("by", "", "response header that names the backend")
	fs.Parse(args)
	if *target == "" {
		return fmt.Errorf("-url is required")
	}

	var mu sync.Mutex
	cur := &phase{Name: "start", start: time.Now(), Errors: map[string]int{}, By: map[string]*answers{}}
	ctx, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for i := 0; i < *clients; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// With -keep, Go's transport sends a GET again when a reused
			// connection turns out closed, as browsers do: those don't count
			c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
				DisableKeepAlives: !*keep,
				TLSClientConfig:   &tls.Config{InsecureSkipVerify: true},
				DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
					if *connect != "" {
						addr = *connect
					}
					return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, addr)
				},
			}}
			var tick <-chan time.Time
			if *rate > 0 {
				t := time.NewTicker(time.Second * time.Duration(*clients) / time.Duration(*rate))
				defer t.Stop()
				tick = t.C
			}
			for {
				if tick != nil {
					select {
					case <-tick:
					case <-ctx.Done():
					}
				}
				if ctx.Err() != nil {
					return
				}
				start := time.Now()
				who, why := get(c, *target, *by)
				took := time.Since(start)
				mu.Lock()
				cur.Requests++
				cur.lat = append(cur.lat, took)
				if why != "" {
					cur.Failed++
					cur.Errors[why]++
				} else if *by != "" {
					at := ms(time.Since(cur.start))
					a := cur.By[who]
					if a == nil {
						a = &answers{First: at}
						cur.By[who] = a
					}
					a.Requests++
					a.Last = at
				}
				mu.Unlock()
				if why != "" {
					fmt.Fprintf(os.Stderr, "%s %s after %s\n", time.Now().Format("15:04:05.000"), why, took.Round(time.Millisecond))
				}
			}
		}()
	}

	next := func(name string) {
		mu.Lock()
		done := cur
		cur = &phase{Name: name, start: time.Now(), Errors: map[string]int{}, By: map[string]*answers{}}
		mu.Unlock()
		done.Seconds = time.Since(done.start).Seconds()
		done.RPS = int(float64(done.Requests) / done.Seconds)
		sort.Slice(done.lat, func(i, j int) bool { return done.lat[i] < done.lat[j] })
		if n := len(done.lat); n > 0 {
			done.P50, done.P99, done.Max = ms(done.lat[n/2]), ms(done.lat[n*99/100]), ms(done.lat[n-1])
		}
		json.NewEncoder(os.Stdout).Encode(done)
	}
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		next(in.Text())
	}
	stop()
	wg.Wait()
	next("")
	return nil
}

// get returns the answer's header by, and why a request failed, or "".
func get(c *http.Client, target, by string) (who, why string) {
	resp, err := c.Get(target)
	if err == nil {
		_, err = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if err == nil && resp.StatusCode != http.StatusOK {
			return "", resp.Status
		}
	}
	if err == nil {
		return resp.Header.Get(by), ""
	}
	var u *url.Error
	if errors.As(err, &u) {
		err = u.Err
	}
	// Without the client's own port, so the same failure counts as one
	msg := err.Error()
	if i := strings.LastIndex(msg, "->"); i >= 0 {
		msg = msg[i+2:]
	}
	return "", msg
}
