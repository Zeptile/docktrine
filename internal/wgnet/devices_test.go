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
