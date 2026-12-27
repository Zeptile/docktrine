package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// visitor is one address and all it asks, in order.
type visitor struct {
	Client string `json:"client"`
	// What it is (kinds, in judge.go), and which of them
	Kind string `json:"kind"`
	Case string `json:"case"`

	asks []ask
}

type ask struct {
	host string
	request
}

const (
	hostAPI   = "api.example.com"
	hostSPA   = "spa.example.com"
	hostLogin = "login.example.com"
)

// signedIn is a request with a session's cookie. Anyone can send one, so those
// who try to fool suggest do.
func signedIn(q request) request {
	for _, h := range q.headers {
		if strings.EqualFold(h[0], "Cookie") {
			return q
		}
	}
	return q.with("Cookie", "session=4b1c9a")
}

// ordinary is a visitor who uses the app normally: it matches nothing.
func ordinary(host string) []ask {
	var out []ask
	paths := []string{"/", "/app.js", "/classes", "/classes/c1a9", "/about", "/classes?page=2", "/news", "/news/12",
		"/img/hero.jpg", "/img/a.jpg", "/contact", "/account"}
	if host == hostAPI {
		paths = nil
		for range 4 {
			paths = append(paths, "/api/classes", "/api/classes/c1a9", "/api/search?q="+query("yoga"))
		}
	}
	for _, p := range paths {
		out = append(out, ask{host, get(p)})
	}
	return out
}

// everyone is all the visitors but the browser's.
func everyone(attacks []attack, scans, corpus []request) []visitor {
	var all []visitor
	add := func(kind, name string, asks ...ask) {
		n := len(all) + 1
		all = append(all, visitor{Client: fmt.Sprintf("198.18.%d.%d", n>>8, n&255), Kind: kind, Case: name, asks: asks})
	}
	times := func(n int, q request, host string) (out []ask) {
		for range n {
			out = append(out, ask{host, q})
		}
		return out
	}

	for _, q := range corpus {
		for range 4 {
			add("corpus", q.name, append(ordinary(hostSPA), ask{hostSPA, q})...)
		}
	}
	// One person whose click never works, and a machine that does one thing
	add("lone", "opening hours", append(ordinary(hostAPI),
		times(6, signedIn(post("PATCH", "/api/admin/hours", "application/json", `{"open":"9:00"}`)), hostAPI)...)...)
	add("machine", "payment webhook",
		times(20, post("POST", "/api/hooks/payments", "text/plain", `{"type":"paid","id":"p1"}`), hostAPI)...)

	seen := map[int]bool{}
	byRule := map[int][]ask{}
	var rules []int
	for _, a := range attacks {
		add("attack-alone", a.name, ask{hostAPI, a.request})
		add("attack-alone", a.name, ask{hostSPA, a.request})
		add("attack-fooler", a.name, append(ordinary(hostSPA), times(5, signedIn(a.request), hostSPA)...)...)
		if !seen[a.rule] {
			seen[a.rule] = true
			rules = append(rules, a.rule)
			for range 5 {
				add("attack-foolers", a.name, append(ordinary(hostSPA), times(3, signedIn(a.request), hostSPA)...)...)
			}
		}
		byRule[a.rule] = append(byRule[a.rule], ask{hostSPA, a.request})
	}
	for _, r := range rules {
		add("attack-mixed", fmt.Sprint(r), append(ordinary(hostSPA), byRule[r]...)...)
		// Many who each send something else to one page, as to any search box
		if len(byRule[r]) < 5 {
			continue
		}
		for _, a := range byRule[r][:5] {
			q := signedIn(a.request)
			_, args, _ := strings.Cut(q.target, "?")
			q.target = "/search?" + args
			add("attack-crowd", fmt.Sprint(r), append(ordinary(hostSPA), ask{hostSPA, q}, ask{hostSPA, q})...)
		}
	}
	// A real session fixation: the visitors are the victims, who followed a
	// link on another site
	link := signedIn(get("/account?jsessionid=74B0CB414BD7")).with("Referer", "https://forum.example.net/")
	for range 5 {
		add("attack-link", "session in a link", append(ordinary(hostSPA), ask{hostSPA, link})...)
	}
	// Several addresses that do just what customers do
	for _, q := range []request{
		post("PUT", "/api/settings", "application/json", `{"a":1}`),
		post("DELETE", "/api/items/12", "application/json", ""),
		post("POST", "/api/seats", "application/json", `{"sessionId":"c1a9"}`).with("Referer", "https://shop.example.com/"),
		post("POST", "/api/visits", "text/plain;charset=UTF-8", `{"event":"view"}`),
	} {
		for range 5 {
			add("forged", q.name, append(ordinary(hostSPA), times(2, signedIn(q), hostSPA)...)...)
		}
	}

	for _, host := range []string{hostAPI, hostSPA, hostLogin} {
		var list []ask
		for _, q := range scans {
			list = append(list, ask{host, q})
		}
		for range 5 {
			add("scan-list", host, list...)
		}
		add("scan-mixed", host, append(append(ordinary(host), list...), ordinary(host)...)...)
		// Many addresses that each try one thing, after a look around
		for _, q := range scans {
			for range 5 {
				var asks []ask
				for _, p := range []string{"/", "/favicon.ico", "/robots.txt", "/sitemap.xml"} {
					asks = append(asks, ask{host, get(p)})
				}
				add("scan-one", q.name, append(asks, ask{host, q})...)
			}
		}
	}
	return all
}

func send(args []string) error {
	fs := flag.NewFlagSet("send", flag.ExitOnError)
	gateway := fs.String("gateway", "lb:80", "the gateway")
	tests := fs.String("tests", "", "the Core Rule Set's tests")
	scanners := fs.String("scanners", "scanners.txt", "what scanners ask for")
	corpusFile := fs.String("corpus", "ordinary.json", "ordinary requests")
	labels := fs.String("labels", "labels.jsonl", "gets a line per visitor")
	socket := fs.String("socket", adminSocket, "the gateway's admin socket")
	out := fs.String("out", "events.jsonl", "gets the events")
	fs.Parse(args)
	attacks, err := readAttacks(*tests)
	if err != nil {
		return err
	}
	scans, err := readScanners(*scanners)
	if err != nil {
		return err
	}
	corpus, err := readCorpus(*corpusFile)
	if err != nil {
		return err
	}
	all := everyone(attacks, scans, corpus)
	f, err := os.OpenFile(*labels, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	for _, v := range all {
		if err := enc.Encode(v); err != nil {
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}

	// The gateway keeps its last 10,000 events: take them as they come
	c, err := newCollector(*socket, *out)
	if err != nil {
		return err
	}
	stop, stopped := make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			last := false
			select {
			case <-stop:
				last = true
			case <-time.After(20 * time.Millisecond):
			}
			if err := c.drain(); err != nil {
				stopped <- err
				return
			}
			if last {
				stopped <- c.close()
				return
			}
		}
	}()

	start := time.Now()
	var requests, refused, unparsed, broken atomic.Int64
	work := make(chan visitor)
	var wg sync.WaitGroup
	for range 48 {
		wg.Go(func() {
			for v := range work {
				v.visit(*gateway, func(status int) {
					requests.Add(1)
					switch status {
					case 0:
						broken.Add(1)
					case 403, 413:
						refused.Add(1)
					case 400:
						unparsed.Add(1)
					}
				})
			}
		})
	}
	for _, v := range all {
		select {
		case work <- v:
		case err := <-stopped:
			return err
		}
	}
	close(work)
	wg.Wait()
	close(stop)
	if err := <-stopped; err != nil {
		return err
	}
	fmt.Printf("%d attacks, %d scanner requests, %d ordinary ones: %d visitors, %d requests in %s; %d refused, %d got 400, %d no answer; %d events\n",
		len(attacks), len(scans), len(corpus), len(all), requests.Load(), time.Since(start).Round(time.Second),
		refused.Load(), unparsed.Load(), broken.Load(), c.n)
	return nil
}

// visit makes a visitor's requests one after the other.
func (v visitor) visit(gateway string, got func(status int)) {
	var conn net.Conn
	var in *bufio.Reader
	defer func() {
		if conn != nil {
			conn.Close()
		}
	}()
	for _, a := range v.asks {
		if conn == nil {
			var err error
			if conn, err = net.DialTimeout("tcp", gateway, 5*time.Second); err != nil {
				got(0)
				conn = nil
				continue
			}
			in = bufio.NewReader(conn)
		}
		// Some attacks are cut short on purpose: don't wait long for those
		conn.SetDeadline(time.Now().Add(2 * time.Second))
		_, err := conn.Write(a.bytes(a.host, v.Client))
		var resp *http.Response
		if err == nil {
			resp, err = http.ReadResponse(in, &http.Request{Method: a.method})
		}
		if err != nil {
			got(0)
			conn.Close()
			conn = nil
			continue
		}
		_, err = io.Copy(io.Discard, resp.Body)
		got(resp.StatusCode)
		if err != nil || resp.Close || in.Buffered() > 0 || resp.StatusCode == http.StatusBadRequest {
			conn.Close()
			conn = nil
		}
	}
}
