package npmmove

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Answer is how a hostname answered on one port.
type Answer struct {
	// Why nothing came back
	Err string `json:"err,omitempty"`
	// More than one when it varies
	Statuses []int  `json:"statuses,omitempty"`
	Location string `json:"location,omitempty"`
	Title    string `json:"title,omitempty"`
	// Why the certificate isn't valid for the hostname; HTTPS only
	CertErr string `json:"cert_err,omitempty"`
}

func (a Answer) ok() bool { return a.Err == "" && len(a.Statuses) > 0 }

// Seen is how a hostname answered on this machine's ports 80 and 443.
type Seen struct {
	HTTP  Answer `json:"http"`
	HTTPS Answer `json:"https"`
	// HTTPS at the address DNS gives, which may go through Cloudflare or
	// the router; often fails from the gateway itself, and then isn't
	// compared
	Public Answer `json:"public"`
}

func (s Seen) String() string {
	switch {
	case s.HTTPS.ok() && s.HTTPS.CertErr != "":
		return fmt.Sprintf("answers %d with an invalid certificate", s.HTTPS.Statuses[0])
	case s.HTTPS.ok():
		return fmt.Sprintf("answers %d", s.HTTPS.Statuses[0])
	case s.HTTP.ok():
		return fmt.Sprintf("answers %d, HTTP only", s.HTTP.Statuses[0])
	}
	return "doesn't answer now"
}

// prober asks for hostnames at fixed addresses, like a visitor would.
type prober struct {
	// host:port for plain HTTP and TLS
	http, https string
	roots       *x509.CertPool
	timeout     time.Duration
}

func newProber() *prober {
	p := &prober{http: "127.0.0.1:80", https: "127.0.0.1:443", timeout: 8 * time.Second}
	p.roots, _ = x509.SystemCertPool()
	if p.roots == nil {
		p.roots = x509.NewCertPool()
	}
	// For tests: the test CA's root
	if pem := os.Getenv("DOCKTRINE_PROBE_ROOTS"); pem != "" {
		if data, err := os.ReadFile(pem); err == nil {
			p.roots.AppendCertsFromPEM(data)
		}
	}
	return p
}

var titleTag = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
var digits = regexp.MustCompile(`\d+`)

// ask gets scheme://host/ once. addr "" goes where DNS says.
func (p *prober) ask(ctx context.Context, scheme, host, addr string) Answer {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	var a Answer
	tr := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, to string) (net.Conn, error) {
			if addr != "" {
				to = addr
			}
			return (&net.Dialer{}).DialContext(ctx, network, to)
		},
		TLSClientConfig: &tls.Config{
			ServerName: host,
			// Checked below: a bad certificate is something to compare,
			// not a failure to answer
			InsecureSkipVerify: true,
			VerifyConnection: func(cs tls.ConnectionState) error {
				opts := x509.VerifyOptions{DNSName: host, Roots: p.roots, Intermediates: x509.NewCertPool()}
				for _, c := range cs.PeerCertificates[1:] {
					opts.Intermediates.AddCert(c)
				}
				if _, err := cs.PeerCertificates[0].Verify(opts); err != nil {
					a.CertErr = err.Error()
				}
				return nil
			},
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, scheme+"://"+host+"/", nil)
	if err != nil {
		return Answer{Err: err.Error()}
	}
	req.Header.Set("User-Agent", "docktrine-migrate")
	req.Header.Set("Accept", "text/html,*/*")
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return Answer{Err: err.Error()}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	a.Statuses = []int{resp.StatusCode}
	if loc, err := resp.Location(); err == nil {
		a.Location = tidyLocation(loc)
	}
	if m := titleTag.FindSubmatch(body); m != nil {
		a.Title = digits.ReplaceAllString(strings.TrimSpace(html.UnescapeString(string(m[1]))), "#")
	}
	return a
}

// tidyLocation drops what changes from one sign-in redirect to the next.
func tidyLocation(u *url.URL) string {
	host := strings.TrimSuffix(strings.TrimSuffix(u.Host, ":443"), ":80")
	path := u.Path
	if path == "" {
		path = "/"
	}
	return u.Scheme + "://" + strings.ToLower(host) + path
}

// look asks times times, and keeps what varies out of the comparison.
func (p *prober) look(ctx context.Context, host string, times int) Seen {
	// A wildcard is checked with a name it covers
	host = strings.Replace(host, "*", "docktrine-check", 1)
	var s Seen
	for i := 0; i < times; i++ {
		s.HTTP = merge(i, s.HTTP, p.ask(ctx, "http", host, p.http))
		s.HTTPS = merge(i, s.HTTPS, p.ask(ctx, "https", host, p.https))
		s.Public = merge(i, s.Public, p.ask(ctx, "https", host, ""))
	}
	return s
}

func merge(i int, a, b Answer) Answer {
	if i == 0 || !a.ok() {
		return b
	}
	if !b.ok() {
		return a
	}
	if !slices.Contains(a.Statuses, b.Statuses[0]) {
		a.Statuses = append(a.Statuses, b.Statuses[0])
	}
	if a.Location != b.Location {
		a.Location = ""
	}
	if a.Title != b.Title {
		a.Title = ""
	}
	return a
}

func (p *prober) lookAll(ctx context.Context, hosts []string, times int) map[string]Seen {
	out := map[string]Seen{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for _, h := range hosts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			s := p.look(ctx, h, times)
			mu.Lock()
			out[h] = s
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

// worse says what got worse for host, "" when nothing did. What was
// broken before can't get worse.
func worse(host string, before, now Seen) string {
	if w := worseHTTPS(before.HTTPS, now.HTTPS); w != "" {
		return w
	}
	if before.Public.ok() {
		if w := worseHTTPS(before.Public, now.Public); w != "" {
			return w + " (at its public address)"
		}
	}
	b, n := before.HTTP, now.HTTP
	if !b.ok() || broken(b) {
		return ""
	}
	if !n.ok() {
		return "port 80 no longer answers: " + n.Err
	}
	// HTTP now redirects to HTTPS: fine as long as that works
	if strings.HasPrefix(n.Location, "https://"+strings.ToLower(host)+"/") && now.HTTPS.ok() && now.HTTPS.CertErr == "" && !broken(now.HTTPS) {
		if before.HTTPS.ok() || sameAnswer(b, now.HTTPS) == "" {
			return ""
		}
	}
	if w := sameAnswer(b, n); w != "" {
		return "over HTTP, " + w
	}
	return ""
}

func worseHTTPS(b, n Answer) string {
	if !b.ok() {
		return ""
	}
	if !n.ok() {
		return "HTTPS no longer answers: " + n.Err
	}
	if b.CertErr == "" && n.CertErr != "" {
		return "its certificate isn't valid: " + n.CertErr
	}
	if broken(b) {
		return ""
	}
	return sameAnswer(b, n)
}

func broken(a Answer) bool {
	return !slices.ContainsFunc(a.Statuses, func(s int) bool { return s < 500 })
}

func sameAnswer(b, n Answer) string {
	got := n.Statuses[0]
	redirect := func(s int) bool { return s == 301 || s == 302 || s == 303 || s == 307 || s == 308 }
	if !slices.ContainsFunc(b.Statuses, func(s int) bool {
		return s == got || (redirect(s) && redirect(got)) || (s/100 == 2 && got/100 == 2)
	}) {
		return fmt.Sprintf("it answers %d instead of %d", got, b.Statuses[0])
	}
	if b.Location != "" && n.Location != "" && b.Location != n.Location {
		return fmt.Sprintf("it redirects to %s instead of %s", n.Location, b.Location)
	}
	if b.Title != "" && n.Title != "" && b.Title != n.Title {
		return fmt.Sprintf("its page is titled %q instead of %q", n.Title, b.Title)
	}
	return ""
}

// answerWait is how long a wrong answer gets once HTTPS itself works:
// waiting only helps while a certificate is on its way.
const answerWait = 15 * time.Second

// until keeps looking at the hosts that answer worse than base, each until
// its own limit, and returns what's still worse.
func (p *prober) until(ctx context.Context, base map[string]Seen, limit map[string]time.Duration) map[string]string {
	start := time.Now()
	bad := map[string]string{}
	wrongSince := map[string]time.Time{}
	var left []string
	for h := range limit {
		left = append(left, h)
	}
	for {
		now := p.lookAll(ctx, left, 1)
		var again []string
		for _, h := range left {
			w := worse(h, base[h], now[h])
			if w == "" {
				delete(bad, h)
				continue
			}
			bad[h] = w
			if tls := now[h].HTTPS; !tls.ok() || tls.CertErr != "" {
				delete(wrongSince, h)
			} else if wrongSince[h].IsZero() {
				wrongSince[h] = time.Now()
			} else if time.Since(wrongSince[h]) > answerWait {
				continue
			}
			if time.Since(start) < limit[h] {
				again = append(again, h)
			}
		}
		if left = again; len(left) == 0 {
			return bad
		}
		time.Sleep(time.Second)
	}
}

func hostnames(p *Plan) []string {
	var out []string
	for _, h := range p.Hosts {
		for _, n := range h.Hostnames {
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	return out
}

func baselineStep(ctx context.Context, s *store) error {
	var p Plan
	if err := s.read("plan.json", &p); err != nil {
		return err
	}
	return s.write("baseline.json", newProber().lookAll(ctx, hostnames(&p), 3))
}

// compareStep compares every hostname with the baseline.
func compareStep(ctx context.Context, s *store, wait, certWait time.Duration, out io.Writer) error {
	var p Plan
	var base map[string]Seen
	if err := s.read("plan.json", &p); err != nil {
		return err
	}
	if err := s.read("baseline.json", &base); err != nil {
		return err
	}
	limit := map[string]time.Duration{}
	for _, h := range p.Hosts {
		for _, n := range h.Hostnames {
			limit[n] = wait
			// Served by the load balancer, with a certificate it may
			// still be getting
			if h.Class == ClassSystem || slices.Contains(h.OnLB, n) {
				limit[n] = certWait
			}
		}
	}
	bad := newProber().until(ctx, base, limit)
	if len(bad) == 0 {
		return nil
	}
	var names []string
	for h := range bad {
		names = append(names, h)
	}
	slices.Sort(names)
	for _, h := range names {
		fmt.Fprintf(out, "%s: %s\n", h, bad[h])
	}
	return exitCode{exitWorse, ""}
}

// firewallStep runs on Docktrine's network and dials the gateway's ports
// from there. Unlike loopback, that goes through the host's firewall.
func firewallStep(ctx context.Context) error {
	for _, port := range []string{"80", "443"} {
		var err error
		for i := 0; i < 5; i++ {
			var c net.Conn
			c, err = (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", "host.docker.internal:"+port)
			if err == nil {
				c.Close()
				break
			}
			time.Sleep(time.Second)
		}
		if err != nil {
			return fmt.Errorf("port %s can't be reached through the host's firewall: %w", port, err)
		}
	}
	return nil
}
