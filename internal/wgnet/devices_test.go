package wgnet

import (
	"strings"
	"testing"
)

func TestGatewayWithDevices(t *testing.T) {
	n, members := testNetwork(), testMembers()
	devKey := "BBECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
	expiredKey := "CCECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
	members = append(members,
		Member{ID: 7, Kind: KindDevice, Address: "10.88.255.254", PublicKey: devKey, Intermittent: true, Status: StatusAsleep},
		// Expired: no peer and no rule until it's renewed
		Member{ID: 8, Kind: KindDevice, Address: "10.88.255.253", PublicKey: expiredKey, Intermittent: true, Status: StatusExpired})
	c, err := Render(n, members, member(t, members, 1), NodeAccess{})
	if err != nil {
		t.Fatal(err)
	}
	// The device is a peer like a node, and dropped in raw PREROUTING
	checkGolden(t, "gateway-devices", c)
	for _, p := range c.Peers {
		if p.PublicKey == expiredKey {
			t.Error("the expired device is still a peer")
		}
	}

	// Nodes don't hear of devices
	node, err := Render(n, members, member(t, members, 3), NodeAccess{IngressPort: 8443})
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "node", node)

	// A device in the gateway's or Docktrine's place is refused
	bad := append(testMembers(), Member{ID: 9, Kind: KindDevice, Address: "10.88.0.5", PublicKey: devKey, Status: StatusJoining})
	if _, err := Render(n, bad, member(t, bad, 1), NodeAccess{}); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Errorf("a device on a reserved address: %v", err)
	}
}

func TestCheckDeviceName(t *testing.T) {
	for _, ok := range []string{"phone", "work-laptop", "a", "pixel8", "abcdefghijklmno"} {
		if err := CheckDeviceName(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "Phone", "8pixel", "-x", "my phone", "a.b", "abcdefghijklmnop", "é"} {
		if err := CheckDeviceName(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestDeviceConfigFile(t *testing.T) {
	n := testNetwork()
	n.Endpoint = "wg.example.com"
	got := NewDeviceConfig(n, "10.88.255.254", gatewayKey).File(docktrineKey)
	want := `[Interface]
PrivateKey = ` + docktrineKey + `
Address = 10.88.255.254/32
MTU = 1420

[Peer]
PublicKey = ` + gatewayKey + `
Endpoint = wg.example.com:51820
AllowedIPs = 10.88.0.0/16
PersistentKeepalive = 25
`
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// A device that may open a service gets a RETURN for its address and port
// above its DROP in the raw table, and the service's ACCEPT like a node;
// another device, none. The golden file is what the test bed applies.
func TestGatewayDevicesServices(t *testing.T) {
	members := append(testMembers(),
		Member{ID: 7, Kind: KindDevice, Address: "10.88.255.200", PublicKey: "BBECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=", Intermittent: true, Status: StatusUp},
		Member{ID: 8, Kind: KindDevice, Address: "10.88.255.201", PublicKey: "CCECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=", Intermittent: true, Status: StatusUp})
	c, err := Render(testNetwork(), members, member(t, members, 1), NodeAccess{})
	if err != nil {
		t.Fatal(err)
	}
	services := testServices()
	for i := range services {
		if services[i].Address == "10.88.255.254" {
			services[i].Members = append(services[i].Members, "10.88.255.200")
		}
	}
	if err := c.ServeToNodes(nil, services); err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "gateway-devices-services", c)
	var raw [][]string
	for _, ch := range c.Firewall {
		if ch.Name == ChainDevices {
			raw = ch.Rules
		}
	}
	want := [][]string{
		{"-s", "10.88.255.200/32", "-d", "10.88.255.254/32", "-p", "tcp", "--dport", "3000", "-j", "RETURN"},
		{"-s", "10.88.255.200/32", "-d", "10.88.255.254/32", "-p", "tcp", "--dport", "5432", "-j", "RETURN"},
		{"-s", "10.88.255.200/32", "-d", "10.88.255.254/32", "-p", "udp", "--dport", "5353", "-j", "RETURN"},
		{"-s", "10.88.255.200/32", "-j", "DROP"},
		{"-s", "10.88.255.201/32", "-j", "DROP"},
	}
	if len(raw) != len(want) {
		t.Fatalf("raw: %v", raw)
	}
	for i := range want {
		if strings.Join(raw[i], " ") != strings.Join(want[i], " ") {
			t.Errorf("raw rule %d: %v, want %v", i, raw[i], want[i])
		}
	}
}
