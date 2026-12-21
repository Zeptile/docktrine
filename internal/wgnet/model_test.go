package wgnet

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestValidateNetwork(t *testing.T) {
	n := Network{Endpoint: " WG.Example.com. "}
	warnings, err := n.Validate()
	if err != nil || len(warnings) != 0 {
		t.Fatal(warnings, err)
	}
	if n.CIDR != DefaultCIDR || n.ListenPort != 51820 || n.MTU != 1420 || n.Keepalive != 25 || n.Endpoint != "wg.example.com" {
		t.Errorf("defaults not filled in: %+v", n)
	}

	n = Network{Endpoint: "203.0.113.7"}
	if warnings, err := n.Validate(); err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], "IP address") {
		t.Errorf("an IP endpoint: %v, %v", warnings, err)
	}

	bad := []struct {
		n    Network
		want string
	}{
		{Network{}, "endpoint is required"},
		{Network{Endpoint: "wg.example.com:51820"}, "the name only"},
		{Network{Endpoint: "localhost"}, "valid DNS name"},
		{Network{Endpoint: "wg_1.example.com"}, "valid DNS name"},
		{Network{Endpoint: "wg.example.com", CIDR: "8.8.0.0/16"}, "must be inside"},
		{Network{Endpoint: "wg.example.com", CIDR: "10.88.0.1/16"}, "base address, 10.88.0.0/16"},
		{Network{Endpoint: "wg.example.com", CIDR: "10.88.0.0/28"}, "/8 to /27"},
		{Network{Endpoint: "wg.example.com", CIDR: "fd00::/64"}, "IPv4"},
		{Network{Endpoint: "wg.example.com", CIDR: "172.32.0.0/16"}, "must be inside"},
		{Network{Endpoint: "wg.example.com", ListenPort: 70000}, "listen port"},
		{Network{Endpoint: "wg.example.com", MTU: 1000}, "MTU"},
		{Network{Endpoint: "wg.example.com", Keepalive: -1}, "keepalive"},
	}
	for _, tc := range bad {
		n := tc.n
		if _, err := n.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: got %v, want %q", tc.n, err, tc.want)
		}
	}
	if CheckMemberMTU(0) != nil || CheckMemberMTU(1380) != nil || CheckMemberMTU(9001) == nil {
		t.Error("member MTU checks")
	}
}

func TestAddresses(t *testing.T) {
	p := netip.MustParsePrefix("10.88.0.0/16")
	if a, _ := ReservedAddress(p, KindGateway); a.String() != "10.88.0.1" {
		t.Error("gateway", a)
	}
	if a, _ := ReservedAddress(p, KindDocktrine); a.String() != "10.88.0.2" {
		t.Error("docktrine", a)
	}
	if _, err := ReservedAddress(p, KindNode); err == nil {
		t.Error("a node got a fixed address")
	}
	if a := At(p, 300); a.String() != "10.88.1.44" {
		t.Error("offset across an octet", a)
	}

	addr := netip.MustParseAddr
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

	// The first node gets .16
	a, err := NodeAddress(p, nil, nil)
	if err != nil || a != addr("10.88.0.16") {
		t.Fatal(a, err)
	}

	// .16 was given out and released: the next node gets .17, not .16
	given := map[netip.Addr]time.Time{addr("10.88.0.16"): now}
	if a, _ := NodeAddress(p, given, nil); a != addr("10.88.0.17") {
		t.Error("reused a released address while fresh ones remain:", a)
	}

	// A small network: once every address was given out, the one released
	// the longest ago is next; held ones never are
	small := netip.MustParsePrefix("192.168.50.0/27")
	given, held := map[netip.Addr]time.Time{}, map[netip.Addr]bool{}
	for off := uint32(16); off <= 30; off++ {
		a := At(small, off)
		given[a] = now
		held[a] = true
	}
	if _, err := NodeAddress(small, given, held); !errors.Is(err, ErrNoAddress) {
		t.Errorf("full network: %v", err)
	}
	delete(held, addr("192.168.50.20"))
	delete(held, addr("192.168.50.25"))
	given[addr("192.168.50.20")] = now.Add(time.Hour)
	given[addr("192.168.50.25")] = now.Add(-time.Hour)
	if a, _ := NodeAddress(small, given, held); a != addr("192.168.50.25") {
		t.Error("didn't take the address released longest ago:", a)
	}
	// The broadcast address is never handed out
	for off := uint32(16); off <= 30; off++ {
		if At(small, off) == addr("192.168.50.31") {
			t.Error("broadcast in range")
		}
	}
}

func TestTopAddress(t *testing.T) {
	addr := netip.MustParseAddr
	p, _ := ParseCIDR("192.168.50.0/27")
	given, held := map[netip.Addr]time.Time{}, map[netip.Addr]bool{}
	now := time.Now()
	// Down from below the broadcast address, to the first node's
	for i := 30; i >= 16; i-- {
		a, err := TopAddress(p, given, held)
		if err != nil || a != At(p, uint32(i)) {
			t.Fatal(i, a, err)
		}
		given[a], held[a] = now.Add(-time.Duration(i)*time.Minute), true
	}
	if _, err := TopAddress(p, given, held); !errors.Is(err, ErrNoAddress) {
		t.Fatal("full:", err)
	}
	// The one released the longest ago
	delete(held, addr("192.168.50.20"))
	delete(held, addr("192.168.50.25"))
	if a, _ := TopAddress(p, given, held); a != addr("192.168.50.25") {
		t.Error(a)
	}
}

func TestServicePort(t *testing.T) {
	taken := map[int]bool{FirstServicePort: true}
	if p, err := ServicePort(taken); err != nil || p != FirstServicePort+1 {
		t.Fatal(p, err)
	}
	for p := FirstServicePort; p <= LastServicePort; p++ {
		taken[p] = true
	}
	if _, err := ServicePort(taken); !errors.Is(err, ErrNoServicePort) {
		t.Fatal("none left:", err)
	}
}

func TestHandshakeStatus(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) *time.Time { t := now.Add(-d); return &t }
	cases := []struct {
		current      string
		last         *time.Time
		intermittent bool
		want         string
	}{
		{"", nil, false, StatusJoining},
		{StatusJoining, nil, false, StatusJoining},
		{StatusJoining, nil, true, StatusJoining},
		{StatusJoining, ago(time.Second), false, StatusUp},
		{StatusUp, ago(2*time.Minute + 59*time.Second), false, StatusUp},
		{StatusUp, ago(3 * time.Minute), false, StatusStale},
		{StatusUp, ago(9 * time.Minute), false, StatusStale},
		{StatusStale, ago(10 * time.Minute), false, StatusDown},
		{StatusUp, ago(3 * time.Minute), true, StatusAsleep},
		{StatusUp, ago(48 * time.Hour), true, StatusAsleep},
		{StatusAsleep, ago(time.Second), true, StatusUp},
		// The gateway restarted and forgot the handshake
		{StatusUp, nil, false, StatusDown},
		{StatusUp, nil, true, StatusAsleep},
		{StatusLeaving, ago(time.Second), false, StatusLeaving},
	}
	for _, tc := range cases {
		if got := HandshakeStatus(tc.current, tc.last, tc.intermittent, now); got != tc.want {
			t.Errorf("%+v: got %s, want %s", tc, got, tc.want)
		}
	}
}

func TestSortPortsPublicWins(t *testing.T) {
	got := SortPorts([]Port{
		{Protocol: "tcp", Port: 5432, Private: true},
		{Protocol: "udp", Port: 53},
		{Protocol: "tcp", Port: 5432},
		{Protocol: "tcp", Port: 6379, Private: true},
		{Protocol: "tcp", Port: 6379, Private: true},
	})
	want := []Port{{Protocol: "tcp", Port: 5432}, {Protocol: "tcp", Port: 6379, Private: true}, {Protocol: "udp", Port: 53}}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v", got)
	}
}
