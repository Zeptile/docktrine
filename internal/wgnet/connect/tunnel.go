// Package connect is the WireGuard side of `docktrine connect`: a device's
// tunnel inside the CLI's own process (wireguard-go with its gVisor network
// stack, as Docktrine itself runs in internal/wgnet/userspace), so it needs
// no root, no interface and no WireGuard app, and local ports that carry
// connections through it to private services.
//
// Design: docs/roadmap/private-network.md, "docktrine connect".
package connect

import (
	"errors"
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/wgnet"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

// Resolver looks the gateway's endpoint name up.
type Resolver func(ctx context.Context, host string) ([]netip.Addr, error)

// Tunnel is a running device: its stack and its one peer, the gateway.
type Tunnel struct {
	mu      sync.Mutex
	dev     *device.Device
	tnet    *netstack.Net
	address netip.Addr
	peerKey string
	host    string
	port    uint16
	// What the endpoint's name last resolved to
	endpoint netip.Addr
	upAt     time.Time
	// The network's DNS, if the config has it
	dns bool
}

// Start brings a device up with config c and its private key: the stack at
// the device's address, and the gateway as its peer for the network's
// range.
func Start(ctx context.Context, c wgnet.DeviceConfig, privateKey string, resolve Resolver, logf func(string, ...any)) (*Tunnel, error) {
	local, err := netip.ParsePrefix(c.Address)
	if err != nil {
		return nil, fmt.Errorf("the device's address %q: %w", c.Address, err)
	}
	host, portStr, err := net.SplitHostPort(c.Endpoint)
	if err != nil {
		return nil, fmt.Errorf("the gateway's endpoint %q: %w", c.Endpoint, err)
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return nil, fmt.Errorf("the gateway's endpoint %q: %w", c.Endpoint, err)
	}
	t := &Tunnel{address: local.Addr(), host: host, port: uint16(port)}
	if t.endpoint, err = Resolve(ctx, resolve, host); err != nil {
		return nil, err
	}
	key, err := hexKey(privateKey)
	if err != nil {
		return nil, err
	}
	if t.peerKey, err = hexKey(c.GatewayKey); err != nil {
		return nil, err
	}
	mtu := c.MTU
	if mtu == 0 {
		mtu = 1420
	}
	var dns []netip.Addr
	for _, d := range c.DNS {
		if a, err := netip.ParseAddr(d); err == nil {
			dns = append(dns, a)
		}
	}
	t.dns = len(dns) > 0
	tunDev, tnet, err := netstack.CreateNetTUN([]netip.Addr{t.address}, dns, mtu)
	if err != nil {
		return nil, fmt.Errorf("starting the userspace stack: %w", err)
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	t.dev = device.NewDevice(tunDev, conn.NewDefaultBind(), &device.Logger{
		Verbosef: func(string, ...any) {},
		Errorf:   logf,
	})
	t.tnet = tnet
	var uapi strings.Builder
	fmt.Fprintf(&uapi, "private_key=%s\nreplace_peers=true\n", key)
	fmt.Fprintf(&uapi, "public_key=%s\nendpoint=%s\n", t.peerKey, netip.AddrPortFrom(t.endpoint, t.port))
	keepalive := c.Keepalive
	if keepalive == 0 {
		// Behind NAT, and the way the CLI notices a dead tunnel
		keepalive = 25
	}
	fmt.Fprintf(&uapi, "persistent_keepalive_interval=%d\nreplace_allowed_ips=true\n", keepalive)
	for _, a := range c.AllowedIPs {
		fmt.Fprintf(&uapi, "allowed_ip=%s\n", a)
	}
	if err := t.dev.IpcSet(uapi.String()); err != nil {
		t.dev.Close()
		return nil, fmt.Errorf("configuring the userspace stack: %w", err)
	}
	if err := t.dev.Up(); err != nil {
		t.dev.Close()
		return nil, fmt.Errorf("starting the userspace stack: %w", err)
	}
	t.upAt = time.Now()
	return t, nil
}

// Resolve looks host up, an IPv4 address first; an address is itself.
func Resolve(ctx context.Context, resolve Resolver, host string) (netip.Addr, error) {
	if a, err := netip.ParseAddr(host); err == nil {
		return a.Unmap(), nil
	}
	if resolve == nil {
		resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	addrs, err := resolve(ctx, host)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("looking up the gateway (%s): %w", host, err)
	}
	var v6 netip.Addr
	for _, a := range addrs {
		if a = a.Unmap(); a.Is4() {
			return a, nil
		} else if !v6.IsValid() {
			v6 = a
		}
	}
	if v6.IsValid() {
		return v6, nil
	}
	return netip.Addr{}, fmt.Errorf("the gateway's name %s has no address", host)
}

// Address is the device's address on the network.
func (t *Tunnel) Address() netip.Addr { return t.address }

// Endpoint is where the gateway is reached.
func (t *Tunnel) Endpoint() netip.AddrPort {
	t.mu.Lock()
	defer t.mu.Unlock()
	return netip.AddrPortFrom(t.endpoint, t.port)
}

// LastHandshake is the last handshake with the gateway; zero for none yet.
func (t *Tunnel) LastHandshake() time.Time {
	s, err := t.dev.IpcGet()
	if err != nil {
		return time.Time{}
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
		return time.Time{}
	}
	return time.Unix(sec, nsec)
}

// Stale reports whether the tunnel hasn't had a handshake for after: with
// a keepalive, WireGuard makes a new one every 2 minutes while the gateway
// answers.
func (t *Tunnel) Stale(after time.Duration) bool {
	last := t.LastHandshake()
	if last.IsZero() {
		last = t.upAt
	}
	return time.Since(last) > after
}

// Reresolve looks the gateway's name up again (WireGuard only does when
// it's set) and moves the peer when its address changed; it reports
// whether it did.
func (t *Tunnel) Reresolve(ctx context.Context, resolve Resolver) (bool, error) {
	addr, err := Resolve(ctx, resolve, t.host)
	if err != nil {
		return false, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if addr == t.endpoint {
		return false, nil
	}
	ep := netip.AddrPortFrom(addr, t.port)
	if err := t.dev.IpcSet(fmt.Sprintf("public_key=%s\nupdate_only=true\nendpoint=%s\n", t.peerKey, ep)); err != nil {
		return false, err
	}
	t.endpoint = addr
	return true, nil
}

// ErrNoDNS is Lookup's answer for a config made without the network's
// DNS.
var ErrNoDNS = errors.New("the device has no DNS")

// Lookup resolves name, a .internal name, with the network's DNS through
// the tunnel: what a device sees, with its owner's access.
func (t *Tunnel) Lookup(ctx context.Context, name string) (netip.Addr, error) {
	if !t.dns {
		return netip.Addr{}, ErrNoDNS
	}
	addrs, err := t.tnet.LookupContextHost(ctx, name)
	if err != nil {
		return netip.Addr{}, err
	}
	for _, a := range addrs {
		if ip, err := netip.ParseAddr(a); err == nil && ip.Is4() {
			return ip, nil
		}
	}
	return netip.Addr{}, fmt.Errorf("%s has no IPv4 address", name)
}

// Dial opens a connection through the tunnel: network is tcp or udp.
func (t *Tunnel) Dial(ctx context.Context, network string, to netip.AddrPort) (net.Conn, error) {
	switch network {
	case "udp":
		return t.tnet.DialUDPAddrPort(netip.AddrPort{}, to)
	default:
		return t.tnet.DialContextTCPAddrPort(ctx, to)
	}
}

// Close takes the device down; connections through it end.
func (t *Tunnel) Close() {
	t.dev.Close()
}

func hexKey(b64 string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(b) != 32 {
		return "", fmt.Errorf("not a WireGuard key")
	}
	return hex.EncodeToString(b), nil
}
