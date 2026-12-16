package main

// The TCP half of the benchmark (lb/bench/bench-l4.sh): a backend, a config
// with one plain TCP route, and a client that measures connection setup,
// round trips and throughput, through the load balancer or straight to a
// port Docker publishes.

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
)

// serve: an echo server (connection setup and round trips) and a sink that
// reads and drops everything (throughput)
func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	echo := fs.String("echo", ":9000", "echo address")
	sink := fs.String("sink", ":9001", "sink address")
	fs.Parse(args)
	listen := func(addr string, handle func(net.Conn)) error {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			return err
		}
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					continue
				}
				go func() { defer c.Close(); handle(c) }()
			}
		}()
		return nil
	}
	if err := listen(*echo, func(c net.Conn) { io.Copy(c, c) }); err != nil {
		return err
	}
	if err := listen(*sink, func(c net.Conn) { io.Copy(io.Discard, c) }); err != nil {
		return err
	}
	select {}
}

// l4: load a config with one plain TCP route per -port, each to its
// -backend, as Docktrine renders it
func l4(args []string) error {
	fs := flag.NewFlagSet("l4", flag.ExitOnError)
	echoPort := fs.Int("echo-port", 17000, "the gateway port for the echo")
	echo := fs.String("echo", "backend:9000", "the echo backend")
	sinkPort := fs.Int("sink-port", 17001, "the gateway port for the sink")
	sink := fs.String("sink", "backend:9001", "the sink backend")
	socket := fs.String("socket", lb.AdminSocket, "docktrine-lb's admin socket")
	fs.Parse(args)
	route := func(id int64, port int, backend string) lb.Route {
		return lb.Route{ID: id, Name: fmt.Sprintf("tcp-%d", port), Kind: lb.KindTCP, ListenPort: port,
			Backends: []lb.Backend{{Address: backend}}, TLS: lb.TLSNone, Source: lb.SourceCustom, Enabled: true}
	}
	s := lb.DefaultSettings()
	s.Router = lb.RouterLB
	config, err := lb.Render([]lb.Route{route(1, *echoPort, *echo), route(2, *sinkPort, *sink)}, nil, s)
	if err != nil {
		return err
	}
	// Only the layer4 app: the load balancer runs on the host's network
	// here, and the HTTP app's 80 and 443 aren't what's measured
	var c map[string]any
	if err := json.Unmarshal(config, &c); err != nil {
		return err
	}
	delete(c["apps"].(map[string]any), "http")
	if config, err = json.Marshal(c); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return lb.NewAdminClient(*socket).Load(ctx, config)
}

// tcp: one measurement against addr, as JSON
//
//	-mode connect  new connections: dial, one byte there and back, close
//	-mode rtt      one byte there and back on kept-open connections
//	-mode bytes    write to the sink as fast as it takes it
func tcpBench(args []string) error {
	fs := flag.NewFlagSet("tcp", flag.ExitOnError)
	addr := fs.String("addr", "", "host:port")
	mode := fs.String("mode", "connect", "connect, rtt or bytes")
	conns := fs.Int("c", 8, "concurrent connections")
	rate := fs.Int("q", 0, "connect, rtt: a second per connection (0: as fast as it goes)")
	d := fs.Duration("d", 10*time.Second, "how long")
	fs.Parse(args)
	if *addr == "" {
		return fmt.Errorf("-addr is required")
	}

	deadline := time.Now().Add(*d)
	var mu sync.Mutex
	var lat []time.Duration
	var bytes int64
	var errs int
	var wg sync.WaitGroup
	one := []byte{'x'}
	for i := 0; i < *conns; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var mine []time.Duration
			var n int64
			var bad int
			defer func() {
				mu.Lock()
				lat = append(lat, mine...)
				bytes += n
				errs += bad
				mu.Unlock()
			}()
			buf := make([]byte, 1)
			var tick <-chan time.Time
			if *rate > 0 {
				t := time.NewTicker(time.Second / time.Duration(*rate))
				defer t.Stop()
				tick = t.C
			}
			switch *mode {
			case "connect":
				for time.Now().Before(deadline) {
					if tick != nil {
						<-tick
					}
					start := time.Now()
					c, err := net.DialTimeout("tcp", *addr, 2*time.Second)
					if err != nil {
						bad++
						continue
					}
					c.SetDeadline(time.Now().Add(2 * time.Second))
					if _, err := c.Write(one); err != nil {
						bad++
					} else if _, err := io.ReadFull(c, buf); err != nil {
						bad++
					} else {
						mine = append(mine, time.Since(start))
					}
					// RST instead of FIN: no TIME_WAIT on the client, so
					// its local ports last the run
					c.(*net.TCPConn).SetLinger(0)
					c.Close()
				}
			case "rtt":
				c, err := net.DialTimeout("tcp", *addr, 2*time.Second)
				if err != nil {
					bad++
					return
				}
				defer c.Close()
				for time.Now().Before(deadline) {
					if tick != nil {
						<-tick
					}
					start := time.Now()
					if _, err := c.Write(one); err != nil {
						bad++
						return
					}
					if _, err := io.ReadFull(c, buf); err != nil {
						bad++
						return
					}
					mine = append(mine, time.Since(start))
				}
			case "bytes":
				c, err := net.DialTimeout("tcp", *addr, 2*time.Second)
				if err != nil {
					bad++
					return
				}
				defer c.Close()
				chunk := make([]byte, 256<<10)
				c.SetWriteDeadline(deadline)
				for {
					w, err := c.Write(chunk)
					n += int64(w)
					if err != nil {
						return
					}
				}
			}
		}()
	}
	wg.Wait()

	out := map[string]any{"mode": *mode, "addr": *addr, "conns": *conns, "seconds": d.Seconds(), "errors": errs}
	if *mode == "bytes" {
		out["mb_per_s"] = float64(bytes) / d.Seconds() / 1e6
		out["gbit_per_s"] = float64(bytes) * 8 / d.Seconds() / 1e9
	} else {
		sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
		pct := func(p float64) float64 {
			if len(lat) == 0 {
				return 0
			}
			return ms(lat[int(p*float64(len(lat)-1))])
		}
		out["count"] = len(lat)
		out["per_s"] = float64(len(lat)) / d.Seconds()
		out["p50_ms"], out["p99_ms"] = pct(0.50), pct(0.99)
	}
	return json.NewEncoder(os.Stdout).Encode(out)
}
