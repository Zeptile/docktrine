package userspace

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/wgnet"
	_ "github.com/mattn/go-sqlite3"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

// The "encryption" of these tests: the key in the clear
func plain(s string) ([]byte, error)   { return []byte(s), nil }
func unplain(b []byte) (string, error) { return string(b), nil }
func hexOf(t *testing.T, b64 string) string {
	b, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// fakeGateway is a gateway in userspace too: a wireguard-go device with
// its own netstack at .1, listening on loopback, with an echo server on
// .1:7.
type fakeGateway struct {
	dev    *device.Device
	public string
	port   int
}

func startGateway(t *testing.T, docktrinePublic string) *fakeGateway {
	t.Helper()
	private, public, err := wgnet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	tunDev, tnet, err := netstack.CreateNetTUN([]netip.Addr{netip.MustParseAddr("10.99.0.1")}, nil, 1420)
	if err != nil {
		t.Fatal(err)
	}
	dev := device.NewDevice(tunDev, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	t.Cleanup(dev.Close)
	// A free UDP port on loopback
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := pc.LocalAddr().(*net.UDPAddr).Port
	pc.Close()
	cfg := fmt.Sprintf("private_key=%s\nlisten_port=%d\n", hexOf(t, private), port)
	if docktrinePublic != "" {
		cfg += fmt.Sprintf("public_key=%s\nallowed_ip=10.99.0.2/32\n", hexOf(t, docktrinePublic))
	}
	if err := dev.IpcSet(cfg); err != nil {
		t.Fatal(err)
	}
	if err := dev.Up(); err != nil {
		t.Fatal(err)
	}
	l, err := tnet.ListenTCPAddrPort(netip.MustParseAddrPort("10.99.0.1:7"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
	return &fakeGateway{dev: dev, public: public, port: port}
}

type hostsLog struct {
	mu    sync.Mutex
	calls [][]string
}

func (h *hostsLog) set(hosts []string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, hosts)
	return nil
}

func (h *hostsLog) last() ([]string, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.calls) == 0 {
		return nil, 0
	}
	return h.calls[len(h.calls)-1], len(h.calls)
}

func setup(t *testing.T) (*database.DB, *Manager, *hostsLog, *int) {
	t.Helper()
	t.Setenv("CONFIG_PATH", t.TempDir())
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	hosts := &hostsLog{}
	joined := 0
	m := New(db, unplain, Options{
		SetHosts: hosts.set,
		Joined:   func() { joined++ },
		Resolve: func(_ context.Context, host string) ([]netip.Addr, error) {
			if host != "wg.example.test" {
				return nil, errors.New("no such host")
			}
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		},
	})
	t.Cleanup(func() { m.mu.Lock(); m.down(); m.mu.Unlock() })
	return db, m, hosts, &joined
}

func TestOffDoesNothing(t *testing.T) {
	_, m, hosts, joined := setup(t)
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, n := hosts.last(); n != 0 || *joined != 0 || m.Contains("10.99.0.1") {
		t.Fatalf("network off: ssh settings written %d times, joined %d", n, *joined)
	}
	if _, err := m.Dial(context.Background(), "10.99.0.1:7"); !errors.Is(err, ErrOff) {
		t.Fatalf("dial while off: %v", err)
	}
}

func TestJoinDialAndLeave(t *testing.T) {
	db, m, hosts, joined := setup(t)
	ctx := context.Background()
	private, public, _ := wgnet.GenerateKey()
	gw := startGateway(t, public)

	n := wgnet.Network{CIDR: "10.99.0.0/16", Endpoint: "wg.example.test", ListenPort: gw.port, Enabled: true}
	if _, err := n.Validate(); err != nil {
		t.Fatal(err)
	}
	enc, _ := plain(private)
	if err := db.CreateNetwork(&n, enc); err != nil {
		t.Fatal(err)
	}

	// No gateway member yet: nothing to join
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if *joined != 0 || m.Contains("10.99.0.1") {
		t.Fatal("joined before the gateway")
	}

	if err := db.AddNetworkMember(&wgnet.Member{Kind: wgnet.KindGateway, PublicKey: gw.public}); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if *joined != 1 {
		t.Fatalf("joined called %d times", *joined)
	}
	members, _ := db.ListNetworkMembers()
	var self *wgnet.Member
	for i := range members {
		if members[i].Kind == wgnet.KindDocktrine {
			self = &members[i]
		}
	}
	if self == nil || self.Address != "10.99.0.2" || self.PublicKey != public || self.ConfigHash == "" {
		t.Fatalf("Docktrine's member: %+v", self)
	}
	if h, _ := hosts.last(); h == nil || len(h) != 0 {
		t.Fatalf("no nodes yet: hosts %v", h)
	}

	// Through the tunnel to the gateway's echo server
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c, err := m.Dial(dctx, "10.99.0.1:7")
	if err != nil {
		t.Fatal(err)
	}
	c.Write([]byte("hello\n"))
	buf := make([]byte, 6)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "hello\n" {
		t.Fatalf("echo: %q %v", buf, err)
	}
	c.Close()

	if _, err := m.Dial(dctx, "192.168.1.1:22"); err == nil {
		t.Fatal("dialed an address off the network")
	}
	if !m.Contains("10.99.0.16") || m.Contains("192.168.1.1") || m.Contains("wg.example.test") {
		t.Fatal("Contains")
	}

	// Through the socket, as ssh's ProxyCommand does
	sock := filepath.Join(t.TempDir(), "net.sock")
	sctx, stop := context.WithCancel(ctx)
	defer stop()
	go m.Serve(sctx, sock)
	for i := 0; i < 50; i++ {
		if c, err := net.Dial("unix", sock); err == nil {
			c.Close()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	var out bytes.Buffer
	if err := NetDial(sock, "10.99.0.1", "7", strings.NewReader("over the socket"), &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "over the socket" {
		t.Fatalf("net-dial echoed %q", out.String())
	}
	if err := NetDial(sock, "192.0.2.1", "22", strings.NewReader(""), &out); err == nil {
		t.Fatal("net-dial off the network worked")
	}

	st := m.Status()
	if !st.Up || st.Address != "10.99.0.2" || st.LastHandshake == nil || st.Endpoint != fmt.Sprintf("127.0.0.1:%d", gw.port) {
		t.Fatalf("status: %+v", st)
	}

	// A node joins: ssh reaches it through the stack
	srv := &database.Server{Name: "node1", Host: "ssh://root@203.0.113.5"}
	if err := db.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	if err := db.AddNetworkMember(&wgnet.Member{Kind: wgnet.KindNode, ServerID: &srv.ID, PublicKey: gw.public[:len(gw.public)-4] + "AAA="}); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if h, _ := hosts.last(); len(h) != 1 || h[0] != "10.99.0.16" {
		t.Fatalf("hosts %v", h)
	}
	// Unchanged: ssh's settings aren't rewritten
	_, before := hosts.last()
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if _, after := hosts.last(); after != before {
		t.Fatal("ssh settings rewritten with nothing changed")
	}

	// The network goes off: the stack goes, ssh goes back to normal
	if err := db.DeleteNetwork(); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if h, _ := hosts.last(); h != nil {
		t.Fatalf("hosts after off: %v", h)
	}
	if _, err := m.Dial(ctx, "10.99.0.1:7"); !errors.Is(err, ErrOff) {
		t.Fatalf("dial after off: %v", err)
	}
}

func TestFollowGateway(t *testing.T) {
	db, m, _, _ := setup(t)
	ctx := context.Background()
	private, _, _ := wgnet.GenerateKey()
	// A gateway that doesn't know Docktrine: no handshake ever
	gw := startGateway(t, "")
	n := wgnet.Network{CIDR: "10.99.0.0/16", Endpoint: "wg.example.test", ListenPort: gw.port, Enabled: true}
	n.Validate()
	enc, _ := plain(private)
	db.CreateNetwork(&n, enc)
	db.AddNetworkMember(&wgnet.Member{Kind: wgnet.KindGateway, PublicKey: gw.public})

	lookups := 0
	addr := "127.0.0.1"
	m.opts.Resolve = func(context.Context, string) ([]netip.Addr, error) {
		lookups++
		return []netip.Addr{netip.MustParseAddr(addr)}, nil
	}
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if lookups != 1 {
		t.Fatalf("lookups %d", lookups)
	}
	// Fresh: no lookup
	m.Reconcile(ctx)
	if lookups != 1 {
		t.Fatalf("looked up while fresh: %d", lookups)
	}
	// Stale: looked up, and the new address set
	m.mu.Lock()
	m.upAt = time.Now().Add(-StaleAfter - time.Second)
	m.mu.Unlock()
	addr = "127.0.0.2"
	m.Reconcile(ctx)
	if lookups != 2 || m.Status().Endpoint != fmt.Sprintf("127.0.0.2:%d", gw.port) {
		t.Fatalf("stale: lookups %d, endpoint %s", lookups, m.Status().Endpoint)
	}
	// Still stale: not again until ResolveEvery
	m.Reconcile(ctx)
	if lookups != 2 {
		t.Fatalf("looked up again too soon: %d", lookups)
	}
	m.mu.Lock()
	m.resolvedAt = time.Now().Add(-ResolveEvery - time.Second)
	m.mu.Unlock()
	m.Reconcile(ctx)
	if lookups != 3 {
		t.Fatalf("not looked up after %s: %d", ResolveEvery, lookups)
	}
	ipc, _ := m.dev.IpcGet()
	if !strings.Contains(ipc, fmt.Sprintf("endpoint=127.0.0.2:%d", gw.port)) {
		t.Fatalf("device endpoint:\n%s", ipc)
	}
}
