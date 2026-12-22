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
	d := NewDeviceConfig(n, "10.88.255.254", gatewayKey)
	got := d.File(docktrineKey)
	want := `[Interface]
PrivateKey = ` + docktrineKey + `
Address = 10.88.255.254/32
MTU = 1420
DNS = 10.88.0.1

[Peer]
PublicKey = ` + gatewayKey + `
Endpoint = wg.example.com:51820
AllowedIPs = 10.88.0.0/16
PersistentKeepalive = 25
`
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	// --no-dns
	d.DNS = nil
	if got := d.File(docktrineKey); got != strings.Replace(want, "DNS = 10.88.0.1\n", "", 1) {
		t.Errorf("without DNS:\n%s", got)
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

// Each device may ask the gateway's address on port 53, above its DROP in
// raw and first in the filter's input; a name is kept for the devices that
// may see it, among the peers. The golden file is what the test bed
// applies.
func TestGatewayDNS(t *testing.T) {
	members := append(testMembers(),
		Member{ID: 7, Kind: KindDevice, Address: "10.88.255.200", PublicKey: "BBECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=", Intermittent: true, Status: StatusUp},
		Member{ID: 8, Kind: KindDevice, Address: "10.88.255.201", PublicKey: "CCECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=", Intermittent: true, Status: StatusUp})
	c, err := Render(testNetwork(), members, member(t, members, 1), NodeAccess{})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ServeToNodes(nil, nil); err != nil {
		t.Fatal(err)
	}
	err = c.ServeDNS([]DNSName{
		{Name: ServiceName("shop-db", "prod"), Address: "10.88.255.254", Devices: []string{"10.88.255.200", "10.88.255.200"}},
		// Nobody among the peers: left out
		{Name: ServiceName("ghost", "prod"), Address: "10.88.255.250", Devices: []string{"10.88.255.199"}},
		{Name: "Prod.Notes.internal", Address: "10.88.255.252", Devices: []string{"10.88.255.201", "10.88.255.200"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "gateway-dns", c)
	if err := CheckDNS(c.DNS); err != nil {
		t.Error(err)
	}
	if len(c.DNS.Names) != 2 || c.DNS.Names[0].Name != "prod.notes.internal" || strings.Join(c.DNS.Names[0].Devices, ",") != "10.88.255.200,10.88.255.201" {
		t.Errorf("names: %+v", c.DNS.Names)
	}

	// No devices: no DNS, and the config renders as before
	plain, err := Render(testNetwork(), testMembers(), member(t, testMembers(), 1), NodeAccess{})
	if err != nil {
		t.Fatal(err)
	}
	if err := plain.ServeToNodes(nil, nil); err != nil {
		t.Fatal(err)
	}
	before, _ := plain.JSON()
	if err := plain.ServeDNS([]DNSName{{Name: "prod.shop-db.internal", Address: "10.88.255.254", Devices: []string{"10.88.255.200"}}}); err != nil {
		t.Fatal(err)
	}
	after, _ := plain.JSON()
	if plain.DNS != nil || string(before) != string(after) {
		t.Error("ServeDNS changed a config without devices")
	}
}

// Devices that may open a private hostname reach the gateway's web ports
// (80, 443 and 443/udp) on its own address, above their DROP in raw; the
// names answer with the gateway's address. The golden file is what the
// test bed applies.
func TestGatewayHostnames(t *testing.T) {
	members := append(testMembers(),
		Member{ID: 7, Kind: KindDevice, Address: "10.88.255.200", PublicKey: "BBECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=", Intermittent: true, Status: StatusUp},
		Member{ID: 8, Kind: KindDevice, Address: "10.88.255.201", PublicKey: "CCECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=", Intermittent: true, Status: StatusUp})
	c, err := Render(testNetwork(), members, member(t, members, 1), NodeAccess{})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ServeToNodes(nil, nil); err != nil {
		t.Fatal(err)
	}
	// 10.88.255.199 isn't a peer: skipped
	if err := c.ServeHostnames([]string{"10.88.255.200", "10.88.255.199", "10.88.255.200"}); err != nil {
		t.Fatal(err)
	}
	gw := strings.Split(c.Interface.Address, "/")[0]
	if err := c.ServeDNS([]DNSName{{Name: "admin.example.com", Address: gw, Devices: []string{"10.88.255.200"}}}); err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "gateway-hostnames", c)
	var raw []string
	for _, ch := range c.Firewall {
		if ch.Name == ChainDevices {
			for _, r := range ch.Rules {
				raw = append(raw, strings.Join(r, " "))
			}
		}
	}
	want := []string{
		"-s 10.88.255.200/32 -d " + gw + "/32 -p tcp --dport 53 -j RETURN",
		"-s 10.88.255.200/32 -d " + gw + "/32 -p udp --dport 53 -j RETURN",
		"-s 10.88.255.201/32 -d " + gw + "/32 -p tcp --dport 53 -j RETURN",
		"-s 10.88.255.201/32 -d " + gw + "/32 -p udp --dport 53 -j RETURN",
		"-s 10.88.255.200/32 -d " + gw + "/32 -p tcp --dport 443 -j RETURN",
		"-s 10.88.255.200/32 -d " + gw + "/32 -p tcp --dport 80 -j RETURN",
		"-s 10.88.255.200/32 -d " + gw + "/32 -p udp --dport 443 -j RETURN",
		"-s 10.88.255.200/32 -j DROP",
		"-s 10.88.255.201/32 -j DROP",
	}
	if strings.Join(raw, "\n") != strings.Join(want, "\n") {
		t.Errorf("raw:\n%s\nwant:\n%s", strings.Join(raw, "\n"), strings.Join(want, "\n"))
	}
	if len(c.DNS.Names) != 1 || c.DNS.Names[0].Address != gw {
		t.Errorf("names: %+v", c.DNS.Names)
	}

	// Nobody: the config renders as before
	plain, err := Render(testNetwork(), members, member(t, members, 1), NodeAccess{})
	if err != nil {
		t.Fatal(err)
	}
	if err := plain.ServeToNodes(nil, nil); err != nil {
		t.Fatal(err)
	}
	before, _ := plain.JSON()
	if err := plain.ServeHostnames(nil); err != nil {
		t.Fatal(err)
	}
	after, _ := plain.JSON()
	if string(before) != string(after) {
		t.Error("ServeHostnames(nil) changed the config")
	}
}
