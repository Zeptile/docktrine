package connect

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"golang.org/x/net/dns/dnsmessage"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/wgnet"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

func hexOf(t *testing.T, b64 string) string {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// gateway is a WireGuard peer in this process, at 10.88.0.1 with a TCP and
// a UDP echo on 5432, that knows the device's key: what the CLI's tunnel
// talks to, with no root.
func gateway(t *testing.T, deviceKey string) (string, int) {
	t.Helper()
	private, public, err := wgnet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	gw := netip.MustParseAddr("10.88.0.1")
	tunDev, tnet, err := netstack.CreateNetTUN([]netip.Addr{gw}, nil, 1420)
	if err != nil {
		t.Fatal(err)
	}
	dev := device.NewDevice(tunDev, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	t.Cleanup(dev.Close)
	if err := dev.IpcSet(fmt.Sprintf("private_key=%s\nlisten_port=0\npublic_key=%s\nallowed_ip=10.88.0.254/32\n",
		hexOf(t, private), hexOf(t, deviceKey))); err != nil {
		t.Fatal(err)
	}
	if err := dev.Up(); err != nil {
		t.Fatal(err)
	}
	st, _ := dev.IpcGet()
	port := 0
	for _, line := range strings.Split(st, "\n") {
		if v, ok := strings.CutPrefix(line, "listen_port="); ok {
			port, _ = strconv.Atoi(v)
		}
	}
	ln, err := tnet.ListenTCPAddrPort(netip.AddrPortFrom(gw, 5432))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				io.Copy(c, c)
			}()
		}
	}()
	pc, err := tnet.ListenUDPAddrPort(netip.AddrPortFrom(gw, 5432))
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
			pc.WriteTo(append([]byte("echo "), buf[:n]...), from)
		}
	}()
	// The network's DNS: one name, the rest NXDOMAIN
	dnsConn, err := tnet.ListenUDPAddrPort(netip.AddrPortFrom(gw, 53))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dnsConn.Close() })
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := dnsConn.ReadFrom(buf)
			if err != nil {
				return
			}
			var p dnsmessage.Parser
			h, err := p.Start(buf[:n])
			if err != nil {
				continue
			}
			q, err := p.Question()
			if err != nil {
				continue
			}
			b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: h.ID, Response: true, Authoritative: true})
			b.StartQuestions()
			b.Question(q)
			b.StartAnswers()
			if q.Name.String() != "production.shop-db.internal." {
				b = dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: h.ID, Response: true, RCode: dnsmessage.RCodeNameError})
				b.StartQuestions()
				b.Question(q)
			} else if q.Type == dnsmessage.TypeA {
				b.AResource(dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: 30}, dnsmessage.AResource{A: [4]byte{10, 88, 0, 1}})
			}
			out, _ := b.Finish()
			dnsConn.WriteTo(out, from)
		}
	}()
	return public, port
}

// Lookup asks the network's DNS through the tunnel; a config made
// without it says so.
func TestLookup(t *testing.T) {
	private, public, err := wgnet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	gwKey, port := gateway(t, public)
	config := wgnet.DeviceConfig{Address: "10.88.0.254/32", MTU: 1420, GatewayKey: gwKey,
		Endpoint: "127.0.0.1:" + strconv.Itoa(port), AllowedIPs: []string{"10.88.0.0/24"}, Keepalive: 25, DNS: []string{"10.88.0.1"}}
	tun, err := Start(context.Background(), config, private, nil, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if addr, err := tun.Lookup(ctx, "production.shop-db.internal"); err != nil || addr != netip.MustParseAddr("10.88.0.1") {
		t.Errorf("lookup: %s, %v", addr, err)
	}
	if addr, err := tun.Lookup(ctx, "production.other.internal"); err == nil {
		t.Errorf("an unknown name answered %s", addr)
	}
	tun.Close()

	config.DNS = nil
	tun, err = Start(context.Background(), config, private, nil, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer tun.Close()
	if _, err := tun.Lookup(ctx, "production.shop-db.internal"); !errors.Is(err, ErrNoDNS) {
		t.Errorf("without DNS: %v", err)
	}
}

func TestTunnelAndForwards(t *testing.T) {
	private, public, err := wgnet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	gwKey, port := gateway(t, public)
	// By name, as the network's endpoint usually is
	resolve := func(ctx context.Context, host string) ([]netip.Addr, error) {
		if host != "wg.example.com" {
			return nil, fmt.Errorf("unknown %s", host)
		}
		return []netip.Addr{netip.MustParseAddr("::1"), netip.MustParseAddr("127.0.0.1")}, nil
	}
	tun, err := Start(context.Background(), wgnet.DeviceConfig{Address: "10.88.0.254/32", MTU: 1420, GatewayKey: gwKey,
		Endpoint: "wg.example.com:" + strconv.Itoa(port), AllowedIPs: []string{"10.88.0.0/24"}, Keepalive: 25}, private, resolve, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer tun.Close()
	if tun.Endpoint().Addr().String() != "127.0.0.1" {
		t.Errorf("IPv4 first: %s", tun.Endpoint())
	}
	if !tun.LastHandshake().IsZero() {
		t.Error("a handshake before any packet")
	}

	remote := netip.MustParseAddrPort("10.88.0.1:5432")
	local := netip.MustParseAddrPort("127.0.0.1:0")
	tcp := &Forward{Name: "production.shop-db.internal:5432", Network: "tcp", Remote: remote, Local: local}
	udp := &Forward{Name: "production.dns.internal:5432", Network: "udp", Remote: remote, Local: local}
	for _, f := range []*Forward{tcp, udp} {
		if err := f.Listen(); err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		go f.Serve(tun.Dial, func(err error) { t.Log(err) })
	}

	c, err := net.DialTimeout("tcp", tcp.Local.String(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintln(c, "hello through the tunnel")
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil || line != "hello through the tunnel\n" {
		t.Fatalf("%q %v", line, err)
	}
	c.Close()
	if tun.LastHandshake().IsZero() || tun.Stale(time.Minute) {
		t.Error("no handshake after a connection")
	}

	u, err := net.Dial("udp", udp.Local.String())
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	u.SetDeadline(time.Now().Add(10 * time.Second))
	buf := make([]byte, 100)
	for _, msg := range []string{"one", "two"} {
		u.Write([]byte(msg))
		n, err := u.Read(buf)
		if err != nil || string(buf[:n]) != "echo "+msg {
			t.Fatalf("%q %v", buf[:n], err)
		}
	}

	// The port is taken while it's open, and free once closed
	again := &Forward{Network: "tcp", Local: tcp.Local}
	if err := again.Listen(); err == nil {
		t.Fatal("listened twice on", tcp.Local)
	}
	tcp.Close()
	if err := again.Listen(); err != nil {
		t.Fatal(err)
	}
	again.Close()

	// A name that moved
	moved, err := tun.Reresolve(context.Background(), func(ctx context.Context, host string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.2")}, nil
	})
	if err != nil || !moved || tun.Endpoint().String() != "127.0.0.2:"+strconv.Itoa(port) {
		t.Fatal(moved, err, tun.Endpoint())
	}
}

func TestDialRefused(t *testing.T) {
	// A connection the gateway refuses fails the local one, and is reported
	private, public, _ := wgnet.GenerateKey()
	gwKey, port := gateway(t, public)
	tun, err := Start(context.Background(), wgnet.DeviceConfig{Address: "10.88.0.254/32", GatewayKey: gwKey,
		Endpoint: "127.0.0.1:" + strconv.Itoa(port), AllowedIPs: []string{"10.88.0.0/24"}}, private, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tun.Close()
	f := &Forward{Name: "x", Network: "tcp", Remote: netip.MustParseAddrPort("10.88.0.1:6000"), Local: netip.MustParseAddrPort("127.0.0.1:0")}
	if err := f.Listen(); err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	reported := make(chan error, 1)
	go f.Serve(tun.Dial, func(err error) { reported <- err })
	c, err := net.Dial("tcp", f.Local.String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Error("read from a refused connection")
	}
	select {
	case err := <-reported:
		if !strings.HasPrefix(err.Error(), "x: ") {
			t.Error(err)
		}
	case <-time.After(20 * time.Second):
		t.Error("not reported")
	}
}
