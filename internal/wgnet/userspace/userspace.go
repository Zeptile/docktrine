// Package userspace puts Docktrine itself on the WireGuard network, as
// member .2, without privileges: wireguard-go with its gVisor network stack
// runs inside Docktrine's process, so there's no interface, no NET_ADMIN and
// no /dev/net/tun, only a UDP socket out to the gateway's endpoint.
//
// Connections to member addresses go through that stack: Dial for Go code,
// and a Unix socket that `docktrine-api net-dial` joins to its stdin and
// stdout, which ssh uses as its ProxyCommand for nodes on the network (the
// ssh wrapper's config lists them). Nodes that aren't on the network are
// untouched.
//
// Design: docs/roadmap/load-balancer.md, "Docktrine without privileges".
package userspace

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/wgnet"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

// The gateway's name is looked up again once the handshake is older than
// StaleAfter, and every ResolveEvery after that until it's fresh.
const (
	StaleAfter   = 3 * time.Minute
	ResolveEvery = 5 * time.Minute
)

// ErrOff is returned when dialing a member address while Docktrine isn't
// on the network.
var ErrOff = errors.New("Docktrine isn't on the WireGuard network")

// Options configure the manager; zero values get defaults.
type Options struct {
	// How often to reconcile; 30 s
	Interval time.Duration
	// Resolves the gateway's endpoint name; net.DefaultResolver
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// Called with the node addresses ssh should reach through the stack,
	// whenever they change (nil: none, the network is off)
	SetHosts func(hosts []string) error
	// Called after Docktrine adds its own member, so the gateway gets its
	// peer without waiting for its next reconcile
	Joined func()
}

// Manager runs Docktrine's own member.
type Manager struct {
	db      *database.DB
	decrypt func([]byte) (string, error)
	opts    Options

	mu sync.Mutex
	// The running stack; nil while off
	dev  *device.Device
	tnet *netstack.Net
	// What the stack was built with; a change rebuilds it
	iface wgnet.InterfaceConfig
	// The config last applied (with the endpoint as a name)
	hash string
	// The gateway's peer: its key, endpoint name and port, and what the
	// name last resolved to
	peerKey      string
	endpointName string
	endpointPort int
	resolved     netip.Addr
	resolvedAt   time.Time
	upAt         time.Time
	stale        bool
	prefix       netip.Prefix
	hosts        []string
	lastErr      string

	wake chan struct{}
}

// New returns a manager; decrypt opens Docktrine's private key (the
// secrets box).
func New(db *database.DB, decrypt func([]byte) (string, error), opts Options) *Manager {
	if opts.Interval <= 0 {
		opts.Interval = 30 * time.Second
	}
	if opts.Resolve == nil {
		opts.Resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
		}
	}
	return &Manager{db: db, decrypt: decrypt, opts: opts, wake: make(chan struct{}, 1)}
}

// Run reconciles at once, then every Interval and after each Push, until
// ctx is done, then takes Docktrine off the network. With the network off
// it does nothing beyond reading the network row.
func (m *Manager) Run(ctx context.Context) {
	for {
		wait := m.opts.Interval
		if err := m.Reconcile(ctx); err != nil && ctx.Err() == nil {
			logger.Warn("WireGuard (Docktrine): " + err.Error())
			wait = min(wait, 10*time.Second)
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			m.mu.Lock()
			m.down()
			m.mu.Unlock()
			return
		case <-t.C:
		case <-m.wake:
			t.Stop()
		}
	}
}

// Push asks the loop to reconcile now, after members changed. It doesn't
// wait.
func (m *Manager) Push() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// Reconcile brings Docktrine's stack in line with the database: joins as
// member .2 when the network is on, applies its config, points ssh at the
// node addresses, and re-resolves the gateway's name when the handshake is
// stale. With the network off it takes the stack down.
func (m *Manager) Reconcile(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	err := m.reconcile(ctx)
	if err != nil {
		m.lastErr = err.Error()
	} else {
		m.lastErr = ""
	}
	return err
}

func (m *Manager) reconcile(ctx context.Context) error {
	n, err := m.db.GetNetwork()
	if err != nil {
		return err
	}
	if n == nil || !n.Enabled {
		m.down()
		return nil
	}
	prefix, err := wgnet.ParseCIDR(n.CIDR)
	if err != nil {
		return err
	}
	members, err := m.db.ListNetworkMembers()
	if err != nil {
		return err
	}
	var self, gw *wgnet.Member
	for i := range members {
		switch members[i].Kind {
		case wgnet.KindDocktrine:
			self = &members[i]
		case wgnet.KindGateway:
			gw = &members[i]
		}
	}
	if gw == nil {
		// The hub adds the gateway first; until then there's no one to talk to
		m.down()
		return nil
	}

	private, err := m.db.NetworkPrivateKey(m.decrypt)
	if err != nil {
		return fmt.Errorf("Docktrine's key: %w", err)
	}
	public, err := wgnet.PublicKey(private)
	if err != nil {
		return fmt.Errorf("Docktrine's key: %w", err)
	}
	if self == nil {
		self = &wgnet.Member{Kind: wgnet.KindDocktrine, PublicKey: public}
		if err := m.db.AddNetworkMember(self); err != nil {
			return fmt.Errorf("joining the network: %w", err)
		}
		logger.Info("WireGuard: Docktrine joined as " + self.Address)
		members = append(members, *self)
		if m.opts.Joined != nil {
			m.opts.Joined()
		}
	} else if self.PublicKey != public {
		// Only Docktrine writes its own key, so this is a restored backup
		// or a hand edit: the key in the network row is the one it has
		logger.Warn("WireGuard: Docktrine's member had another public key; using its own")
		if err := m.db.SetNetworkMemberPublicKey(self.ID, public); err != nil {
			return err
		}
		self.PublicKey = public
		if m.opts.Joined != nil {
			m.opts.Joined()
		}
	}

	config, err := wgnet.Render(*n, members, *self, wgnet.NodeAccess{})
	if err != nil {
		return fmt.Errorf("rendering Docktrine's config: %w", err)
	}
	hash, err := config.Hash()
	if err != nil {
		return err
	}
	if m.dev == nil || hash != m.hash {
		if err := m.apply(ctx, config, private); err != nil {
			return err
		}
		m.hash = hash
		m.prefix = prefix
		if self.ConfigHash != hash {
			if err := m.db.SetNetworkMemberConfigHash(self.ID, hash); err != nil {
				return err
			}
		}
	} else if err := m.followGateway(ctx); err != nil {
		return err
	}
	return m.setHosts(members)
}

// apply builds the stack when its interface changed (or there's none yet)
// and sets its key and its one peer, the gateway.
func (m *Manager) apply(ctx context.Context, c *wgnet.Config, private string) error {
	if len(c.Peers) != 1 {
		return fmt.Errorf("Docktrine's config has %d peers, want the gateway only", len(c.Peers))
	}
	peer := c.Peers[0]
	host, portStr, err := net.SplitHostPort(peer.Endpoint)
	if err != nil {
		return fmt.Errorf("the gateway's endpoint %q: %w", peer.Endpoint, err)
	}
	port, _ := strconv.Atoi(portStr)
	addr, err := m.resolve(ctx, host)
	if err != nil {
		return err
	}

	if m.dev == nil || m.iface != c.Interface {
		m.down()
		local, err := netip.ParsePrefix(c.Interface.Address)
		if err != nil {
			return err
		}
		tunDev, tnet, err := netstack.CreateNetTUN([]netip.Addr{local.Addr()}, nil, c.Interface.MTU)
		if err != nil {
			return fmt.Errorf("starting the userspace stack: %w", err)
		}
		dev := device.NewDevice(tunDev, conn.NewDefaultBind(), wgLogger())
		m.dev, m.tnet, m.iface = dev, tnet, c.Interface
		m.upAt = time.Now()
		logger.Info("WireGuard: Docktrine's userspace stack is up at " + local.Addr().String())
	}

	var uapi strings.Builder
	key, err := hexKey(private)
	if err != nil {
		return err
	}
	peerKey, err := hexKey(peer.PublicKey)
	if err != nil {
		return err
	}
	fmt.Fprintf(&uapi, "private_key=%s\nreplace_peers=true\n", key)
	fmt.Fprintf(&uapi, "public_key=%s\nendpoint=%s\n", peerKey, netip.AddrPortFrom(addr, uint16(port)))
	if peer.PersistentKeepalive > 0 {
		fmt.Fprintf(&uapi, "persistent_keepalive_interval=%d\n", peer.PersistentKeepalive)
	}
	uapi.WriteString("replace_allowed_ips=true\n")
	for _, a := range peer.AllowedIPs {
		fmt.Fprintf(&uapi, "allowed_ip=%s\n", a)
	}
	if err := m.dev.IpcSet(uapi.String()); err != nil {
		m.down()
		return fmt.Errorf("configuring the userspace stack: %w", err)
	}
	if err := m.dev.Up(); err != nil {
		m.down()
		return fmt.Errorf("starting the userspace stack: %w", err)
	}
	m.peerKey, m.endpointName, m.endpointPort = peerKey, host, port
	m.resolved, m.resolvedAt, m.stale = addr, time.Now(), false
	return nil
}

func (m *Manager) resolve(ctx context.Context, host string) (netip.Addr, error) {
	if a, err := netip.ParseAddr(host); err == nil {
		return a, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	addrs, err := m.opts.Resolve(ctx, host)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("resolving the gateway's endpoint %s: %w", host, err)
	}
	for _, a := range addrs {
		if a = a.Unmap(); a.Is4() {
			return a, nil
		}
	}
	return netip.Addr{}, fmt.Errorf("the gateway's endpoint %s has no IPv4 address", host)
}

// followGateway looks the gateway's name up again when the handshake is
// stale (WireGuard resolves it only when it's set), and every ResolveEvery
// after that until it's fresh. A changed address replaces the endpoint.
func (m *Manager) followGateway(ctx context.Context) error {
	last, err := m.lastHandshake()
	if err != nil {
		return err
	}
	since := m.upAt
	if !last.IsZero() {
		since = last
	}
	if time.Since(since) < StaleAfter {
		m.stale = false
		return nil
	}
	if m.stale && time.Since(m.resolvedAt) < ResolveEvery {
		return nil
	}
	m.stale = true
	if _, err := netip.ParseAddr(m.endpointName); err == nil {
		return nil
	}
	addr, err := m.resolve(ctx, m.endpointName)
	m.resolvedAt = time.Now()
	if err != nil {
		return err
	}
	if addr == m.resolved {
		return nil
	}
	ep := netip.AddrPortFrom(addr, uint16(m.endpointPort))
	if err := m.dev.IpcSet(fmt.Sprintf("public_key=%s\nupdate_only=true\nendpoint=%s\n", m.peerKey, ep)); err != nil {
		return fmt.Errorf("setting the gateway's endpoint: %w", err)
	}
	logger.Info(fmt.Sprintf("WireGuard: %s moved from %s to %s", m.endpointName, m.resolved, addr))
	m.resolved = addr
	return nil
}

// lastHandshake is the stack's last handshake with the gateway; zero for
// none yet.
func (m *Manager) lastHandshake() (time.Time, error) {
	s, err := m.dev.IpcGet()
	if err != nil {
		return time.Time{}, err
	}
	var sec, nsec int64
	for _, line := range strings.Split(s, "\n") {
		k, v, _ := strings.Cut(line, "=")
		switch k {
		case "last_handshake_time_sec":
			sec, _ = strconv.ParseInt(v, 10, 64)
		case "last_handshake_time_nsec":
			nsec, _ = strconv.ParseInt(v, 10, 64)
		}
	}
	if sec == 0 && nsec == 0 {
		return time.Time{}, nil
	}
	return time.Unix(sec, nsec), nil
}

// setHosts gives ssh the addresses of the nodes on the network.
func (m *Manager) setHosts(members []wgnet.Member) error {
	var hosts []string
	for _, mem := range members {
		if mem.Kind == wgnet.KindNode {
			hosts = append(hosts, mem.Address)
		}
	}
	if hosts == nil {
		hosts = []string{}
	}
	return m.updateHosts(hosts)
}

func (m *Manager) updateHosts(hosts []string) error {
	// nil is "off": an install that never turns the network on never
	// rewrites ssh's settings
	if slices.Equal(hosts, m.hosts) && (hosts == nil) == (m.hosts == nil) {
		return nil
	}
	if m.opts.SetHosts != nil {
		if err := m.opts.SetHosts(hosts); err != nil {
			return fmt.Errorf("ssh settings: %w", err)
		}
	}
	m.hosts = hosts
	return nil
}

// down takes the stack down and stops sending ssh through it.
func (m *Manager) down() {
	if err := m.updateHosts(nil); err != nil {
		logger.Warn("WireGuard (Docktrine): " + err.Error())
	}
	if m.dev == nil {
		return
	}
	m.dev.Close()
	m.dev, m.tnet, m.hash, m.iface = nil, nil, "", wgnet.InterfaceConfig{}
	logger.Info("WireGuard: Docktrine's userspace stack is down")
}

// Contains reports whether addr (an IP) is on the network, so a dial to it
// must go through the stack.
func (m *Manager) Contains(host string) bool {
	a, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.dev != nil && m.prefix.Contains(a.Unmap())
}

// Dial connects to addr (ip:port on the network) over TCP through the
// stack.
func (m *Manager) Dial(ctx context.Context, addr string) (net.Conn, error) {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return nil, fmt.Errorf("%q: want a member address and port: %w", addr, err)
	}
	m.mu.Lock()
	tnet, prefix := m.tnet, m.prefix
	m.mu.Unlock()
	if tnet == nil {
		return nil, ErrOff
	}
	if !prefix.Contains(ap.Addr().Unmap()) {
		return nil, fmt.Errorf("%s isn't on the WireGuard network (%s)", ap.Addr(), prefix)
	}
	c, err := tnet.DialContextTCPAddrPort(ctx, ap)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// Status is Docktrine's own view of its member.
type Status struct {
	Up            bool       `json:"up"`
	Address       string     `json:"address,omitempty"`
	Endpoint      string     `json:"endpoint,omitempty"`
	LastHandshake *time.Time `json:"last_handshake_at,omitempty"`
	Error         string     `json:"error,omitempty"`
}

// Status reports the stack's state.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := Status{Error: m.lastErr}
	if m.dev == nil {
		return st
	}
	st.Up = true
	if p, err := netip.ParsePrefix(m.iface.Address); err == nil {
		st.Address = p.Addr().String()
	}
	st.Endpoint = netip.AddrPortFrom(m.resolved, uint16(m.endpointPort)).String()
	if t, err := m.lastHandshake(); err == nil && !t.IsZero() {
		t = t.UTC()
		st.LastHandshake = &t
	}
	return st
}

func hexKey(b64 string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(b) != 32 {
		return "", fmt.Errorf("not a WireGuard key")
	}
	return hex.EncodeToString(b), nil
}

func wgLogger() *device.Logger {
	return &device.Logger{
		Verbosef: func(string, ...any) {},
		Errorf: func(format string, args ...any) {
			logger.Warn("WireGuard (Docktrine): " + fmt.Sprintf(format, args...))
		},
	}
}
