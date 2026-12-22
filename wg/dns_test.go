package main

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

func testDNS() *wgnet.DNS {
	return &wgnet.DNS{Address: "127.0.0.1", Clients: []string{"127.0.0.1", "10.88.255.201"}, Names: []wgnet.DNSName{
		{Name: "prod.notes.internal", Address: "10.88.255.252", Devices: []string{"10.88.255.201"}},
		{Name: "prod.shop-db.internal", Address: "10.88.255.254", Devices: []string{"127.0.0.1"}},
	}}
}

func query(t *testing.T, name string, typ dnsmessage.Type) []byte {
	t.Helper()
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: 4242, RecursionDesired: true})
	b.StartQuestions()
	if err := b.Question(dnsmessage.Question{Name: dnsmessage.MustNewName(name), Type: typ, Class: dnsmessage.ClassINET}); err != nil {
		t.Fatal(err)
	}
	out, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func parse(t *testing.T, b []byte) dnsmessage.Message {
	t.Helper()
	var m dnsmessage.Message
	if err := m.Unpack(b); err != nil {
		t.Fatalf("reply: %v", err)
	}
	if m.ID != 4242 || !m.Response {
		t.Fatalf("reply header: %+v", m.Header)
	}
	return m
}

// upstream is a resolver on 127.0.0.2 that answers every A with 192.0.2.7.
func upstream(t *testing.T) string {
	pc, err := net.ListenPacket("udp4", "127.0.0.2:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			var m dnsmessage.Message
			if m.Unpack(buf[:n]) != nil {
				continue
			}
			m.Response = true
			m.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: m.Questions[0].Name, Class: dnsmessage.ClassINET, TTL: 60},
				Body: &dnsmessage.AResource{A: [4]byte{192, 0, 2, 7}}}}
			out, _ := m.Pack()
			pc.WriteTo(out, from)
		}
	}()
	_, port, _ := net.SplitHostPort(pc.LocalAddr().String())
	return port
}

func resolvConf(t *testing.T, servers ...string) string {
	p := filepath.Join(t.TempDir(), "resolv.conf")
	s := "# test\nsearch example\n"
	for _, a := range servers {
		s += "nameserver " + a + "\n"
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDNSAnswers(t *testing.T) {
	cfg := testDNS()
	// The network's own address isn't asked, nor 0.0.0.0
	s := &dnsServer{ResolvConf: resolvConf(t, "127.0.0.1", "0.0.0.0", "127.0.0.2"), UpstreamPort: upstream(t)}
	dev := netip.MustParseAddr("10.88.255.201")

	// A name the device may see, in any case
	m := parse(t, s.answer(cfg, query(t, "Prod.Notes.Internal.", dnsmessage.TypeA), dev, false))
	if m.RCode != dnsmessage.RCodeSuccess || !m.Authoritative || len(m.Answers) != 1 ||
		m.Answers[0].Body.(*dnsmessage.AResource).A != [4]byte{10, 88, 255, 252} || m.Answers[0].Header.TTL != dnsTTL {
		t.Errorf("visible name: %+v", m)
	}
	// It exists, with no AAAA
	m = parse(t, s.answer(cfg, query(t, "prod.notes.internal.", dnsmessage.TypeAAAA), dev, false))
	if m.RCode != dnsmessage.RCodeSuccess || len(m.Answers) != 0 {
		t.Errorf("AAAA: %+v", m)
	}
	// Another device's name, and one nobody has: they don't exist, and
	// aren't passed on
	for _, name := range []string{"prod.shop-db.internal.", "nothing.internal.", "internal."} {
		m = parse(t, s.answer(cfg, query(t, name, dnsmessage.TypeA), dev, false))
		if m.RCode != dnsmessage.RCodeNameError || len(m.Answers) != 0 {
			t.Errorf("%s: %+v", name, m)
		}
	}
	// Anything else goes to the gateway's resolver
	m = parse(t, s.answer(cfg, query(t, "example.com.", dnsmessage.TypeA), dev, false))
	if m.RCode != dnsmessage.RCodeSuccess || len(m.Answers) != 1 || m.Answers[0].Body.(*dnsmessage.AResource).A != [4]byte{192, 0, 2, 7} {
		t.Errorf("passed on: %+v", m)
	}
	// Not a query: nothing
	if out := s.answer(cfg, []byte{1, 2, 3}, dev, false); out != nil {
		t.Errorf("junk answered: %v", out)
	}
}

func TestDNSDeadUpstream(t *testing.T) {
	// A port nothing listens on, and an address that drops
	pc, _ := net.ListenPacket("udp4", "127.0.0.1:0")
	_, port, _ := net.SplitHostPort(pc.LocalAddr().String())
	pc.Close()
	s := &dnsServer{ResolvConf: resolvConf(t, "127.0.0.3"), UpstreamPort: port}
	start := time.Now()
	m := parse(t, s.answer(testDNS(), query(t, "example.com.", dnsmessage.TypeA), netip.MustParseAddr("10.88.255.201"), false))
	if m.RCode != dnsmessage.RCodeServerFailure {
		t.Errorf("dead upstream: %+v", m)
	}
	if time.Since(start) > upstreamTimeout+time.Second {
		t.Errorf("took %s", time.Since(start))
	}
	// .internal names still answered
	m = parse(t, s.answer(testDNS(), query(t, "prod.notes.internal.", dnsmessage.TypeA), netip.MustParseAddr("10.88.255.201"), false))
	if len(m.Answers) != 1 {
		t.Errorf("with a dead upstream: %+v", m)
	}
	// No resolv.conf at all
	s.ResolvConf = filepath.Join(t.TempDir(), "none")
	m = parse(t, s.answer(testDNS(), query(t, "example.com.", dnsmessage.TypeA), netip.MustParseAddr("10.88.255.201"), false))
	if m.RCode != dnsmessage.RCodeServerFailure {
		t.Errorf("no resolv.conf: %+v", m)
	}
}

// Over the wire, on 127.0.0.1: clients get answers over udp and tcp,
// others nothing; a taken port is an error until it's free.
func TestDNSServe(t *testing.T) {
	// Take a port, without SO_REUSEADDR
	taken, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, p, _ := net.SplitHostPort(taken.LocalAddr().String())
	port, _ := strconv.Atoi(p)
	state := filepath.Join(t.TempDir(), "dns.json")
	s := &dnsServer{ResolvConf: resolvConf(t), Port: port, StatePath: state}
	s.Set(testDNS())
	if !s.waiting() || !strings.Contains(s.err, "something else") {
		t.Fatalf("taken port: listening %q, error %q", s.listening, s.err)
	}
	if b, _ := os.ReadFile(state); !strings.Contains(string(b), "something else") {
		t.Errorf("state: %s", b)
	}
	taken.Close()
	// Not before the retry
	s.Set(testDNS())
	if s.listening != "" {
		t.Error("retried at once")
	}
	s.retryAt = time.Time{}
	s.Set(testDNS())
	if s.listening != "127.0.0.1" || s.err != "" {
		t.Fatalf("freed port: listening %q, error %q", s.listening, s.err)
	}
	defer s.Set(nil)

	at := net.JoinHostPort("127.0.0.1", p)
	for _, network := range []string{"udp", "tcp"} {
		conn, err := net.Dial(network, at)
		if err != nil {
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(3 * time.Second))
		q := query(t, "prod.shop-db.internal.", dnsmessage.TypeA)
		var reply []byte
		if network == "tcp" {
			if err := writeTCPMessage(conn, q); err != nil {
				t.Fatal(err)
			}
			reply, err = readTCPMessage(conn)
		} else {
			conn.Write(q)
			buf := make([]byte, 512)
			n, e := conn.Read(buf)
			reply, err = buf[:n], e
		}
		conn.Close()
		if err != nil {
			t.Fatalf("%s: %v", network, err)
		}
		if m := parse(t, reply); len(m.Answers) != 1 {
			t.Errorf("%s: %+v", network, m)
		}
	}

	// 127.0.0.1 is no longer a client: nothing comes back
	cfg := testDNS()
	cfg.Clients = []string{"10.88.255.201"}
	s.Set(cfg)
	conn, _ := net.Dial("udp", at)
	conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
	conn.Write(query(t, "prod.shop-db.internal.", dnsmessage.TypeA))
	if n, err := conn.Read(make([]byte, 512)); err == nil {
		t.Errorf("a stranger got %d bytes", n)
	}
	conn.Close()

	s.Set(nil)
	if s.listening != "" {
		t.Error("still listening without DNS")
	}
	if _, err := os.Stat(state); err == nil {
		t.Error("state left without DNS")
	}
}
