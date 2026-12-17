package lb

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// TestAgainstCaddy loads the rendered configs into a real docktrine-lb
// container and sends requests through it. It needs the container's admin
// socket and address, and whoami backends named app, nas and docktrine;
// lb/test-render.sh sets all of that up and runs it:
//
//	DOCKTRINE_LB_TEST_SOCKET=/run/docktrine-lb/admin.sock DOCKTRINE_LB_TEST_HOST=lb go test -run TestAgainstCaddy
func TestAgainstCaddy(t *testing.T) {
	socket, lbHost := os.Getenv("DOCKTRINE_LB_TEST_SOCKET"), os.Getenv("DOCKTRINE_LB_TEST_HOST")
	if socket == "" || lbHost == "" {
		t.Skip("needs a docktrine-lb container: see lb/test-render.sh")
	}
	ctx := context.Background()
	admin := NewAdminClient(socket)
	if err := admin.Ping(ctx); err != nil {
		t.Fatal(err)
	}

	certs := testCerts(t)
	s := DefaultSettings()
	// Staging, so the hostnames no loaded certificate covers don't spend
	// real rate limits on orders that fail
	s.ACMECA = ACMEStaging
	s.DefaultCertificateID = ptr(int64(1))
	s.Traffic = true
	routes := fullRoutes()
	config, err := Render(routes, certs, s)
	if err != nil {
		t.Fatal(err)
	}
	if config, err = Fill(config, certs, s); err != nil {
		t.Fatal(err)
	}
	if err := admin.Load(ctx, config); err != nil {
		t.Fatal(err)
	}
	t.Log("full config loaded")

	plain := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, lbHost+":80")
			},
		},
	}
	// Every hostname goes to the container; the certificate it gets is
	// checked against the test certificates by hand
	var served *x509.Certificate
	secure := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: plain.CheckRedirect,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, lbHost+":443")
			},
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true,
				VerifyConnection: func(cs tls.ConnectionState) error {
					served = cs.PeerCertificates[0]
					return nil
				},
			},
			ForceAttemptHTTP2: true,
		},
	}
	type result struct {
		status int
		header http.Header
		body   string
		proto  string
	}
	get := func(c *http.Client, url string, mod func(*http.Request)) result {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, url, nil)
		if mod != nil {
			mod(req)
		}
		var resp *http.Response
		var err error
		// Caddy starts the new servers just after /load answers
		for range 20 {
			if resp, err = c.Do(req); err == nil {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		if err != nil {
			t.Fatalf("GET %s: %v", url, err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return result{resp.StatusCode, resp.Header, string(b), resp.Proto}
	}
	certName := func() string {
		for _, c := range certs {
			block, _ := pem.Decode([]byte(c.CertPEM))
			if x, _ := x509.ParseCertificate(block.Bytes); x != nil && x.Equal(served) {
				return c.Name
			}
		}
		return "another certificate (" + served.Subject.CommonName + ")"
	}
	expect := func(what string, ok bool, r result) {
		t.Helper()
		if !ok {
			t.Errorf("%s: got %d %v\n%s", what, r.status, r.header, r.body)
		} else {
			t.Logf("ok   %s", what)
		}
	}
	// whoami echoes the request, headers included
	has := func(r result, line string) bool {
		return strings.Contains(r.body, line+"\r\n") || strings.Contains(r.body, line+"\n")
	}

	r := get(plain, "http://notes.dev.example.com/x?y=1", nil)
	expect("HTTP redirects to HTTPS", r.status == 308 && r.header.Get("Location") == "https://notes.dev.example.com/x?y=1", r)

	r = get(secure, "https://notes.dev.example.com/", func(q *http.Request) {
		q.Header.Set("X-Forwarded-For", "6.6.6.6")
		q.Header.Set("X-Real-Ip", "6.6.6.6")
		q.Header.Set("Accept-Encoding", "identity")
	})
	expect("generated route on HTTPS, HTTP/2, default certificate",
		r.status == 200 && has(r, "Name: app") && has(r, "X-Docktrine-Route: 2") && r.proto == "HTTP/2.0" &&
			certName() == "dev wildcard", r)
	expect("forwarded headers set by the load balancer, not the visitor",
		!strings.Contains(r.body, "6.6.6.6") && strings.Contains(r.body, "X-Forwarded-For: ") &&
			has(r, "X-Forwarded-Proto: https") && has(r, "X-Forwarded-Host: notes.dev.example.com") &&
			strings.Contains(r.body, "X-Real-Ip: "), r)
	expect("HSTS", r.header.Get("Strict-Transport-Security") == "max-age=15552000", r)

	r = get(secure, "https://notes.dev.example.com/api/items", nil)
	expect("longer path prefix wins", has(r, "X-Docktrine-Route: 3") && has(r, "X-Api: 1") &&
		r.header.Get("Cache-Control") == "no-store", r)
	r = get(secure, "https://notes.dev.example.com/apix", nil)
	expect("a prefix is a whole segment", has(r, "X-Docktrine-Route: 2"), r)

	r = get(secure, "https://notes.dev.example.com/", func(q *http.Request) {
		q.Header.Set("Accept-Encoding", "gzip")
		// whoami echoes it, past Caddy's 512-byte minimum for compressing
		q.Header.Set("X-Padding", strings.Repeat("x", 1000))
	})
	expect("compression", r.header.Get("Content-Encoding") == "gzip", r)

	r = get(secure, "https://other.dev.example.com/", nil)
	expect("wildcard catches the rest", has(r, "Name: nas") && has(r, "X-Docktrine-Route: 8"), r)

	r = get(secure, "https://nas.lab.example.com/", nil)
	expect("basic auth, on the route's own certificate", r.status == 401 && certName() == "nas", r)
	r = get(secure, "https://nas.lab.example.com/", func(q *http.Request) { q.SetBasicAuth("me", "secret") })
	expect("basic auth with the password", r.status == 200 && has(r, "Name: nas"), r)

	r = get(secure, "https://blocked.dev.example.com/", nil)
	expect("deny list", r.status == 403, r)

	r = get(plain, "http://old.example.com/a/b?c=1", nil)
	expect("redirect route on plain HTTP", r.status == 301 && r.header.Get("Location") == "https://new.example.com/a/b?c=1", r)

	names := map[string]bool{}
	for range 8 {
		r = get(plain, "http://plain.example.com/", nil)
		for _, n := range []string{"app", "nas"} {
			if has(r, "Name: "+n) {
				names[n] = true
			}
		}
	}
	expect("TLS off: served on HTTP, no HSTS, both backends used",
		has(r, "X-Docktrine-Route: 7") && r.header.Get("Strict-Transport-Security") == "" && names["app"] && names["nas"], r)

	r = get(plain, "http://off.example.com/", nil)
	expect("disabled route isn't served", !strings.Contains(r.body, "Name: "), r)

	// A config Caddy refuses leaves the running one in place
	bad := strings.Replace(string(config), `"handler": "reverse_proxy"`, `"handler": "no_such_handler"`, 1)
	err = admin.Load(ctx, []byte(bad))
	var ae *AdminError
	if !errors.As(err, &ae) || !strings.Contains(ae.Message, "no_such_handler") {
		t.Fatalf("a bad config should be refused with Caddy's message, got %v", err)
	}
	t.Logf("ok   refused config: %s", ae.Message)
	r = get(secure, "https://notes.dev.example.com/", nil)
	expect("old config still serves after a refusal", has(r, "X-Docktrine-Route: 2"), r)

	// The other golden configs load too
	dns := DefaultSettings()
	dns.ACMECA = ACMEStaging
	dns.DNSProvider, dns.DNSToken = "cloudflare", testDNSToken
	dns.HTTP3 = true
	wild := httpRoute(1, "lab", "*.lab.example.com", "lab.example.com")
	wild.Backends = []Backend{{Address: "nas:80"}}
	prod := DefaultSettings()
	prod.ACMEEmail = "ops@example.com"
	for name, c := range map[string]struct {
		routes []Route
		s      Settings
	}{"dns": {[]Route{wild}, dns}, "empty": {nil, prod}} {
		cfg, err := Render(c.routes, nil, c.s)
		if err != nil {
			t.Fatal(err)
		}
		if cfg, err = Fill(cfg, nil, c.s); err != nil {
			t.Fatal(err)
		}
		if err := admin.Load(ctx, cfg); err != nil {
			t.Fatalf("%s config: %v", name, err)
		}
		t.Logf("ok   %s config loaded", name)
	}
	running, err := admin.Config(ctx)
	if err != nil || !strings.Contains(string(running), "admin.sock") {
		t.Fatalf("running config: %v %s", err, running)
	}
	t.Log("ok   running config read back")
}
