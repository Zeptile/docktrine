package docktrine

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"go.uber.org/zap"
)

// Caddy runs no active health checks for dynamic upstreams, so the module
// checks each route's backends itself, with the route's settings.

// checkClient sends HTTP checks: no keep-alives (a check is a new
// connection, as a visitor's would be), no redirects followed, no proxy.
var checkClient = &http.Client{
	Transport: &http.Transport{
		DisableKeepAlives: true,
		Proxy:             nil,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// expect returns a status matcher for "200" or "2xx", nil if s is neither.
func expect(s string) func(int) bool {
	if s == "" {
		s = "2xx"
	}
	if len(s) == 3 && s[1:] == "xx" && s[0] >= '1' && s[0] <= '5' {
		class := int(s[0] - '0')
		return func(code int) bool { return code/100 == class }
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 100 || n > 599 {
		return nil
	}
	return func(code int) bool { return code == n }
}

// checkAddress is where a backend's check goes: its address, or its host
// on the health port.
func checkAddress(b string, h Health) string {
	if h.Port == 0 {
		return b
	}
	host, _, err := net.SplitHostPort(b)
	if err != nil {
		host = b
	}
	return net.JoinHostPort(host, strconv.Itoa(h.Port))
}

// probe checks one backend once.
func probe(ctx context.Context, address string, h Health) error {
	ctx, cancel := context.WithTimeout(ctx, h.timeout())
	defer cancel()
	addr := checkAddress(address, h)
	if h.Path == "" {
		var d net.Dialer
		conn, err := d.DialContext(ctx, "tcp", addr)
		if err != nil {
			return err
		}
		return conn.Close()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+h.Path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "docktrine-lb health check")
	if h.Host != "" {
		req.Host = h.Host
	}
	resp, err := checkClient.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if ok := expect(h.Status); ok == nil || !ok(resp.StatusCode) {
		return fmt.Errorf("answered %d", resp.StatusCode)
	}
	return nil
}

// check runs a route's checks every interval until its list is replaced or
// removed. The first round is at once.
func (p *pool) check(id string, r *route) {
	h := r.list.Health
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-r.stop
		cancel()
	}()
	tick := time.NewTicker(h.interval())
	defer tick.Stop()
	for {
		var wg sync.WaitGroup
		for _, b := range r.list.Backends {
			wg.Add(1)
			go func(address string) {
				defer wg.Done()
				err := probe(ctx, address, h)
				if ctx.Err() != nil {
					return
				}
				p.record(id, r, address, err)
			}(b.Address)
		}
		wg.Wait()
		select {
		case <-r.stop:
			return
		case <-tick.C:
		}
	}
}

// record counts a check's result: a backend goes out after fall failures
// in a row and comes back after rise successes in a row.
func (p *pool) record(id string, r *route, address string, err error) {
	h := r.list.Health
	p.mu.Lock()
	s := r.health[address]
	s.checkedAt = time.Now()
	was := s.healthy
	if err != nil {
		s.lastError = err.Error()
		s.passes = 0
		s.fails++
		if s.fails >= h.fall() {
			s.healthy = false
		}
	} else {
		s.lastError = ""
		s.fails = 0
		s.passes++
		if s.passes >= h.rise() {
			s.healthy = true
		}
	}
	now, msg := s.healthy, s.lastError
	p.mu.Unlock()
	if was != now && p.logger != nil {
		p.logger.Info("backend health changed", zap.String("route", id), zap.String("backend", address),
			zap.Bool("healthy", now), zap.String("error", msg))
	}
}
