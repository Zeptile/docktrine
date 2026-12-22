package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/Zeptile/docktrine/internal/wgnet"
)

// The network's DNS, on the gateway (design: "Names on devices"). The
// daemon runs it: it answers the config's devices, on the gateway's
// address, for the names each may see; other names go to the resolvers of
// the gateway's /etc/resolv.conf. Anyone else, nodes included, gets no
// answer at all, whatever the firewall lets through.

// dnsTTL is the TTL of the names it answers: short, so a revoked one goes
// from devices' caches soon.
const dnsTTL = 30

// upstreamTimeout is how long it waits for each upstream resolver.
const upstreamTimeout = 2 * time.Second

// dnsRetry is how often it tries again to listen when it couldn't.
const dnsRetry = 5 * time.Second

type dnsServer struct {
	// /etc/resolv.conf, whose nameservers get the other lookups
	ResolvConf string
	// Where the daemon says how it's going, for status
	StatePath string
	// Tests': the port it listens on (DNSPort), and upstreams' ("53")
	Port         int
	UpstreamPort string

	mu      sync.Mutex
	cfg     *wgnet.DNS
	clients map[netip.Addr]bool
	udp     *net.UDPConn
	tcp     *net.TCPListener
	// The address it listens on, and why it can't
	listening string
	err       string
	retryAt   time.Time
	logged    string
}

// dnsStatePath is where the daemon writes wgnet.DNSStatus.
func (a *Agent) dnsStatePath() string { return filepath.Join(a.Dir, "dns.json") }

// Set makes it answer as cfg says (nil: not at all), listening on cfg's
// address, or trying again every dnsRetry while it can't.
func (s *dnsServer) Set(cfg *wgnet.DNS) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = cfg
	s.clients = map[netip.Addr]bool{}
	if cfg == nil {
		s.close()
		s.err = ""
		s.report()
		return
	}
	for _, c := range cfg.Clients {
		if a, err := netip.ParseAddr(c); err == nil {
			s.clients[a] = true
		}
	}
	if s.listening == cfg.Address {
		return
	}
	s.close()
	if time.Now().Before(s.retryAt) {
		return
	}
	if err := s.listen(cfg.Address); err != nil {
		s.err = err.Error()
		s.retryAt = time.Now().Add(dnsRetry)
	} else {
		s.err = ""
	}
	s.report()
}

// waiting reports whether it should answer and can't yet.
func (s *dnsServer) waiting() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg != nil && s.listening == ""
}

// syncDNS has the daemon's server follow the saved config: when it
// changed (an apply), or while the server waits to listen.
func syncDNS(a *Agent, s *dnsServer, last *time.Time) {
	fi, err := os.Stat(a.configPath())
	var mod time.Time
	if err == nil {
		mod = fi.ModTime()
	}
	if mod.Equal(*last) && !s.waiting() {
		return
	}
	*last = mod
	c, err := a.Saved()
	if err != nil {
		return
	}
	if c == nil {
		s.Set(nil)
		return
	}
	s.Set(c.DNS)
}

// dnsStatus is the daemon's last word on the DNS, for status: nil without
// DNS in the config.
func (a *Agent) dnsStatus(c *wgnet.Config) *wgnet.DNSStatus {
	if c == nil || c.DNS == nil {
		return nil
	}
	st := &wgnet.DNSStatus{}
	if b, err := os.ReadFile(a.dnsStatePath()); err == nil {
		json.Unmarshal(b, st)
	}
	return st
}

// report logs a change and writes the state for status.
func (s *dnsServer) report() {
	st := wgnet.DNSStatus{Listening: s.listening, Error: s.err}
	msg := "off"
	switch {
	case s.err != "":
		msg = "can't answer devices: " + s.err
	case s.listening != "":
		msg = "answering devices on " + s.listening
	}
	if msg != s.logged && (s.logged != "" || msg != "off") {
		log.Print("dns: " + msg)
		s.logged = msg
	}
	if s.StatePath == "" {
		return
	}
	if s.cfg == nil {
		os.Remove(s.StatePath)
		return
	}
	b, _ := json.Marshal(st)
	writeFile(s.StatePath, b, 0o600)
}

func (s *dnsServer) close() {
	if s.udp != nil {
		s.udp.Close()
	}
	if s.tcp != nil {
		s.tcp.Close()
	}
	s.udp, s.tcp, s.listening = nil, nil, ""
}

// reuseAddr lets it listen beside a resolver of the host's on 0.0.0.0:53
// that allows it too: the more specific address gets the packets.
func reuseAddr(network, address string, c syscall.RawConn) error {
	var err error
	c.Control(func(fd uintptr) {
		err = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
	})
	return err
}

func (s *dnsServer) listen(address string) error {
	port := s.Port
	if port == 0 {
		port = wgnet.DNSPort
	}
	at := net.JoinHostPort(address, strconv.Itoa(port))
	lc := net.ListenConfig{Control: reuseAddr}
	pc, err := lc.ListenPacket(context.Background(), "udp4", at)
	if err != nil {
		return explainListen(err)
	}
	l, err := lc.Listen(context.Background(), "tcp4", at)
	if err != nil {
		pc.Close()
		return explainListen(err)
	}
	s.udp, s.tcp, s.listening = pc.(*net.UDPConn), l.(*net.TCPListener), address
	go s.serveUDP(s.udp)
	go s.serveTCP(s.tcp)
	return nil
}

func explainListen(err error) error {
	if errors.Is(err, syscall.EADDRINUSE) {
		return fmt.Errorf("%w: something else on the gateway listens on port %d (ss -ltunp 'sport = :%d' shows what)", err, wgnet.DNSPort, wgnet.DNSPort)
	}
	return err
}

// snapshot is what to answer with now, and whether from may ask.
func (s *dnsServer) snapshot(from netip.Addr) (*wgnet.DNS, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg, s.cfg != nil && s.clients[from.Unmap()]
}

func (s *dnsServer) serveUDP(conn *net.UDPConn) {
	// Lookups that wait on an upstream don't hold up the others, up to
	// this many at a time
	busy := make(chan struct{}, 64)
	for {
		buf := make([]byte, 4096)
		n, from, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		cfg, ok := s.snapshot(from.Addr())
		if !ok {
			continue
		}
		select {
		case busy <- struct{}{}:
		default:
			continue
		}
		go func() {
			defer func() { <-busy }()
			if out := s.answer(cfg, buf[:n], from.Addr(), false); out != nil {
				conn.WriteToUDPAddrPort(out, from)
			}
		}()
	}
}

func (s *dnsServer) serveTCP(l *net.TCPListener) {
	for {
		conn, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		from, _ := netip.ParseAddrPort(conn.RemoteAddr().String())
		if _, ok := s.snapshot(from.Addr()); !ok {
			conn.Close()
			continue
		}
		go func() {
			defer conn.Close()
			r := bufio.NewReader(conn)
			for {
				conn.SetDeadline(time.Now().Add(10 * time.Second))
				q, err := readTCPMessage(r)
				if err != nil {
					return
				}
				// Asked again for each message: access may have changed
				cfg, ok := s.snapshot(from.Addr())
				if !ok {
					return
				}
				out := s.answer(cfg, q, from.Addr(), true)
				if out == nil || writeTCPMessage(conn, out) != nil {
					return
				}
			}
		}()
	}
}

func readTCPMessage(r io.Reader) ([]byte, error) {
	var n uint16
	if err := binary.Read(r, binary.BigEndian, &n); err != nil {
		return nil, err
	}
	b := make([]byte, n)
	_, err := io.ReadFull(r, b)
	return b, err
}

func writeTCPMessage(w io.Writer, b []byte) error {
	_, err := w.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(b))), b...))
	return err
}

// answer is the reply to query from client, a device that may ask; nil:
// none. A name client may see is answered here, as is anything else under
// .internal (it doesn't exist); the rest is passed on.
func (s *dnsServer) answer(cfg *wgnet.DNS, query []byte, client netip.Addr, tcp bool) []byte {
	var p dnsmessage.Parser
	h, err := p.Start(query)
	if err != nil || h.Response {
		return nil
	}
	q, err := p.Question()
	if err != nil {
		return reply(h, nil, dnsmessage.RCodeFormatError, false, nil)
	}
	if h.OpCode != 0 {
		return reply(h, &q, dnsmessage.RCodeNotImplemented, false, nil)
	}
	name := strings.ToLower(strings.TrimSuffix(q.Name.String(), "."))
	if addr, ok := lookup(cfg, name, client); ok {
		var a []netip.Addr
		if q.Class == dnsmessage.ClassINET && (q.Type == dnsmessage.TypeA || q.Type == dnsmessage.TypeALL) {
			a = []netip.Addr{addr}
		}
		// Other types: the name exists, with nothing of that type
		return reply(h, &q, dnsmessage.RCodeSuccess, true, a)
	}
	if name == strings.TrimPrefix(wgnet.InternalSuffix, ".") || strings.HasSuffix(name, wgnet.InternalSuffix) {
		return reply(h, &q, dnsmessage.RCodeNameError, true, nil)
	}
	if out := s.forward(cfg, query, h.ID, tcp); out != nil {
		return out
	}
	return reply(h, &q, dnsmessage.RCodeServerFailure, false, nil)
}

// lookup is name's address, if client may see it.
func lookup(cfg *wgnet.DNS, name string, client netip.Addr) (netip.Addr, bool) {
	i, found := slices.BinarySearchFunc(cfg.Names, name, func(n wgnet.DNSName, name string) int {
		return strings.Compare(n.Name, name)
	})
	if !found || !slices.Contains(cfg.Names[i].Devices, client.Unmap().String()) {
		return netip.Addr{}, false
	}
	a, err := netip.ParseAddr(cfg.Names[i].Address)
	return a, err == nil
}

func reply(h dnsmessage.Header, q *dnsmessage.Question, rcode dnsmessage.RCode, authoritative bool, a []netip.Addr) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{
		ID: h.ID, Response: true, OpCode: h.OpCode, Authoritative: authoritative,
		RecursionDesired: h.RecursionDesired, RecursionAvailable: true, RCode: rcode,
	})
	b.EnableCompression()
	if q != nil {
		b.StartQuestions()
		b.Question(*q)
	}
	b.StartAnswers()
	for _, addr := range a {
		if addr.Is4() {
			b.AResource(dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: dnsTTL},
				dnsmessage.AResource{A: addr.As4()})
		}
	}
	out, err := b.Finish()
	if err != nil {
		return nil
	}
	return out
}

// upstreams are the nameservers of the gateway's resolv.conf, but for the
// network's DNS itself.
func (s *dnsServer) upstreams(self string) []string {
	b, err := os.ReadFile(s.ResolvConf)
	if err != nil {
		return nil
	}
	port := s.UpstreamPort
	if port == "" {
		port = "53"
	}
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "nameserver" {
			continue
		}
		a, err := netip.ParseAddr(f[1])
		if err != nil || a.String() == self || a.IsUnspecified() {
			continue
		}
		out = append(out, net.JoinHostPort(a.WithZone("").String(), port))
	}
	if len(out) > 3 {
		out = out[:3]
	}
	return out
}

// forward asks the upstreams in turn, over the protocol the device used;
// nil when none answered.
func (s *dnsServer) forward(cfg *wgnet.DNS, query []byte, id uint16, tcp bool) []byte {
	for _, up := range s.upstreams(cfg.Address) {
		var out []byte
		var err error
		if tcp {
			out, err = exchangeTCP(up, query)
		} else {
			out, err = exchangeUDP(up, query, id)
		}
		if err == nil {
			return out
		}
	}
	return nil
}

func exchangeUDP(server string, query []byte, id uint16) ([]byte, error) {
	conn, err := net.DialTimeout("udp", server, upstreamTimeout)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(upstreamTimeout))
	if _, err := conn.Write(query); err != nil {
		return nil, err
	}
	buf := make([]byte, 65535)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return nil, err
		}
		if n >= 2 && binary.BigEndian.Uint16(buf) == id {
			return buf[:n], nil
		}
	}
}

func exchangeTCP(server string, query []byte) ([]byte, error) {
	conn, err := net.DialTimeout("tcp", server, upstreamTimeout)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(upstreamTimeout))
	if err := writeTCPMessage(conn, query); err != nil {
		return nil, err
	}
	return readTCPMessage(conn)
}
