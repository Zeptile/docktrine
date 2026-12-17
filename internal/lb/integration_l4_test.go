package lb

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// TestAgainstCaddyL4 loads l4Routes into a real docktrine-lb container and
// connects through each kind of tcp and udp route, then checks that an
// open TCP connection carries on through a load that adds and removes
// other routes, and a UDP client is still answered (in a new session). The test runs its own echo servers, so the
// container it runs in must be reachable as "tester"; lb/test-render.sh
// sets that up.
func TestAgainstCaddyL4(t *testing.T) {
	socket, lbHost := os.Getenv("DOCKTRINE_LB_TEST_SOCKET"), os.Getenv("DOCKTRINE_LB_TEST_HOST")
	if socket == "" || lbHost == "" {
		t.Skip("needs a docktrine-lb container: see lb/test-render.sh")
	}
	ctx := context.Background()
	admin := NewAdminClient(socket)
	certs := testCerts(t)

	// The backends
	tcpEcho(t, ":7001", "one")
	tcpEcho(t, ":7004", "two")
	udpEcho(t, ":7002")
	devCert, err := tls.X509KeyPair([]byte(certs[0].CertPEM), []byte(certs[0].KeyPEM))
	if err != nil {
		t.Fatal(err)
	}
	tlsLn, err := tls.Listen("tcp", ":7003", &tls.Config{Certificates: []tls.Certificate{devCert}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tlsLn.Close() })
	go serveEcho(tlsLn, "tls-backend")

	s := DefaultSettings()
	s.ACMECA = ACMEStaging
	s.Traffic = true
	s.DefaultCertificateID = ptr(int64(1))
	load := func(routes []Route) {
		t.Helper()
		for i := range routes {
			if err := Validate(&routes[i]); err != nil {
				t.Fatalf("route %q: %v", routes[i].Name, err)
			}
		}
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
	}
	load(l4Routes())
	t.Log("tcp and udp config loaded")

	expect := func(what string, ok bool, got any) {
		t.Helper()
		if !ok {
			t.Errorf("%s: got %v", what, got)
		} else {
			t.Logf("ok   %s", what)
		}
	}
	addr := func(port int) string { return net.JoinHostPort(lbHost, fmt.Sprint(port)) }
	// Caddy starts new listeners just after /load answers
	dial := func(network string, port int) (net.Conn, error) {
		var c net.Conn
		var err error
		for range 20 {
			if c, err = net.DialTimeout(network, addr(port), 3*time.Second); err == nil {
				return c, nil
			}
			time.Sleep(250 * time.Millisecond)
		}
		return nil, err
	}
	// say sends a line and reads the answer
	say := func(c net.Conn, r *bufio.Reader, line string) string {
		c.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := fmt.Fprintf(c, "%s\n", line); err != nil {
			return "write: " + err.Error()
		}
		got, err := r.ReadString('\n')
		if err != nil {
			return "read: " + err.Error()
		}
		return strings.TrimSpace(got)
	}
	tcpSay := func(port int, line string) string {
		c, err := dial("tcp", port)
		if err != nil {
			return "dial: " + err.Error()
		}
		defer c.Close()
		return say(c, bufio.NewReader(c), line)
	}
	certName := func(cs tls.ConnectionState) string {
		for _, c := range certs {
			block, _ := pem.Decode([]byte(c.CertPEM))
			if x, _ := x509.ParseCertificate(block.Bytes); x != nil && x.Equal(cs.PeerCertificates[0]) {
				return c.Name
			}
		}
		return cs.PeerCertificates[0].Subject.CommonName
	}
	// tlsSay connects with TLS (sni "" sends none) and says a line
	tlsSay := func(port int, sni string, alpn []string, pre func(net.Conn) error) (string, tls.ConnectionState) {
		c, err := dial("tcp", port)
		if err != nil {
			return "dial: " + err.Error(), tls.ConnectionState{}
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		if pre != nil {
			if err := pre(c); err != nil {
				return err.Error(), tls.ConnectionState{}
			}
		}
		tc := tls.Client(c, &tls.Config{ServerName: sni, InsecureSkipVerify: true, NextProtos: alpn})
		if err := tc.Handshake(); err != nil {
			return "handshake: " + err.Error(), tls.ConnectionState{}
		}
		return say(tc, bufio.NewReader(tc), "hi"), tc.ConnectionState()
	}

	// Plain TCP, kept open for the reload below
	keep, err := dial("tcp", 7000)
	if err != nil {
		t.Fatal(err)
	}
	defer keep.Close()
	keepR := bufio.NewReader(keep)
	got := say(keep, keepR, "hi")
	expect("plain tcp", got == "one: hi", got)

	// UDP, on the same port number; its session is kept for the reload
	udp, err := dial("udp", 7000)
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	udpSay := func(msg string) string {
		buf := make([]byte, 512)
		for range 10 {
			udp.SetDeadline(time.Now().Add(time.Second))
			if _, err := udp.Write([]byte(msg)); err != nil {
				return "write: " + err.Error()
			}
			if n, err := udp.Read(buf); err == nil {
				return string(buf[:n])
			}
		}
		return "no answer"
	}
	firstUDP := udpSay("ping")
	expect("udp", strings.HasPrefix(firstUDP, "udp ") && strings.HasSuffix(firstUDP, ": ping"), firstUDP)

	got, cs := tlsSay(7443, "", nil, nil)
	expect("termination alone on a port, no SNI: the route's certificate", got == "one: hi" && certName(cs) == "nas", got)

	got, _ = tlsSay(443, "pass.dev.example.com", nil, nil)
	expect("passthrough on 443, exact name under the HTTP wildcard", got == "tls-backend: hi", got)

	https := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr(443))
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}}
	for host, name := range map[string]string{"notes.dev.example.com": "app", "other.dev.example.com": "nas"} {
		resp, err := https.Get("https://" + host + "/")
		body := ""
		if err == nil {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			body = string(b)
		}
		expect("HTTP on 443 next to the tcp route: "+host, err == nil && strings.Contains(body, "Name: "+name), fmt.Sprint(err, body))
	}

	got, cs = tlsSay(7445, "a.dev.example.com", nil, nil)
	expect("shared port, terminated by SNI", got == "one: hi" && certName(cs) == "dev wildcard", got)
	got, _ = tlsSay(7445, "b.dev.example.com", nil, nil)
	expect("shared port, passed through by SNI", got == "tls-backend: hi", got)
	got, _ = tlsSay(7445, "x.pass.example.com", nil, nil)
	expect("shared port, wildcard SNI", got == "tls-backend: hi", got)
	got, _ = tlsSay(7445, "c.dev.example.com", nil, nil)
	expect("shared port, unknown SNI closed", strings.HasPrefix(got, "handshake: "), got)

	sslRequest := func(c net.Conn) error {
		if _, err := c.Write([]byte{0, 0, 0, 8, 0x04, 0xd2, 0x16, 0x2f}); err != nil {
			return err
		}
		b := make([]byte, 1)
		if _, err := io.ReadFull(c, b); err != nil || b[0] != 'S' {
			return fmt.Errorf("SSLRequest answered %q %v", b, err)
		}
		return nil
	}
	got, cs = tlsSay(5432, "", []string{"postgresql"}, sslRequest)
	expect("postgres: SSLRequest, then TLS with ALPN postgresql and no SNI", got == "one: hi" && cs.NegotiatedProtocol == "postgresql", got)
	got, cs = tlsSay(5432, "db.dev.example.com", []string{"postgresql"}, nil)
	expect("postgres: direct TLS", got == "one: hi" && cs.NegotiatedProtocol == "postgresql", got)

	got = tcpSay(7010, "hi")
	expect("deny list closes the connection", strings.HasPrefix(got, "read: "), got)

	tags := map[string]bool{}
	for range 6 {
		got = tcpSay(7011, "hi")
		if tag, rest, ok := strings.Cut(got, ": "); ok && strings.HasPrefix(rest, "PROXY TCP4 ") {
			tags[tag] = true
		}
	}
	expect("PROXY protocol v1, allow list, both weighted backends", tags["one"] && tags["two"], got)

	if c, err := net.DialTimeout("tcp", addr(7099), time.Second); err == nil {
		c.Close()
		t.Error("a disabled route's port should be closed")
	} else {
		t.Log("ok   disabled route's port is closed")
	}

	// Another route added and one removed: the open connection and the
	// UDP session go on
	routes := l4Routes()
	var changed []Route
	for _, r := range routes {
		if r.Name != "proxied" {
			changed = append(changed, r)
		}
	}
	changed = append(changed, l4Route(20, "added", KindTCP, 7020, "tester:7004"))
	load(changed)
	t.Log("changed config loaded")
	got = tcpSay(7020, "hi")
	expect("added route", got == "two: hi", got)
	closed := false
	for range 20 {
		if c, err := net.DialTimeout("tcp", addr(7011), time.Second); err != nil {
			closed = true
			break
		} else {
			c.Close()
		}
		time.Sleep(250 * time.Millisecond)
	}
	expect("removed route's port is closed", closed, closed)
	got = say(keep, keepR, "still there")
	expect("open tcp connection survives a change to other routes", got == "one: still there", got)
	// caddy-l4 closes UDP sockets on every load, so the client's packets go
	// on, but in a new session: the backend sees a new source port, as
	// after idle_timeout (see "UDP" in the design)
	again := udpSay("pong")
	expect("udp client still answered after a change to other routes", strings.HasSuffix(again, ": pong"), again)
	if before, after := strings.TrimSuffix(firstUDP, ": ping"), strings.TrimSuffix(again, ": pong"); before != after {
		t.Logf("note udp session restarted by the load: backend saw %s, now %s", before, after)
	} else {
		t.Logf("note udp session kept its source port (%s): caddy-l4 may now keep sessions; update the design", after)
	}
}

// tcpEcho answers each line with tag: line.
func tcpEcho(t *testing.T, addr, tag string) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go serveEcho(ln, tag)
}

func serveEcho(ln net.Listener, tag string) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			r := bufio.NewReader(c)
			for {
				line, err := r.ReadString('\n')
				if err != nil {
					return
				}
				fmt.Fprintf(c, "%s: %s", tag, line)
			}
		}()
	}
}

// udpEcho answers each packet with "udp <sender>: <packet>".
func udpEcho(t *testing.T, addr string) {
	pc, err := net.ListenPacket("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			pc.WriteTo([]byte(fmt.Sprintf("udp %s: %s", from, buf[:n])), from)
		}
	}()
}
