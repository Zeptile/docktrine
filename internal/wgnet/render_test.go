package wgnet

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// Fixed public keys: any 32 bytes in base64 will do
const (
	gatewayKey   = "hJ2ZbQx1Jm3GIxv0W5f2b5mtDnN9a0nPpQ1yW3bWtBk="
	docktrineKey = "c2y8w6K2ErrYQ0n5O9a6M8QZ2+Ve4r9oYw7nFQm3mXI="
	nodeAKey     = "Wl0tIt9rG6YQ1k6p4X0b4f8xQ3aPpH8a1y0nE2c9nWY="
	nodeBKey     = "q9n4k1mZ8eV6r2tY0uI3oP5aS7dF9gH1jK3lZ5xC7vA="
	leavingKey   = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
)

func testNetwork() Network {
	n := Network{CIDR: "10.88.0.0/16", Endpoint: "wg.example.com"}
	if _, err := n.Validate(); err != nil {
		panic(err)
	}
	return n
}

func testMembers() []Member {
	a, b := int64(3), int64(4)
	return []Member{
		// Out of address order, to check peers come out sorted
		{ID: 4, Kind: KindNode, ServerID: &b, Address: "10.88.0.17", PublicKey: nodeBKey,
			Intermittent: true, MTU: 1380, Status: StatusAsleep},
		{ID: 1, Kind: KindGateway, Address: "10.88.0.1", PublicKey: gatewayKey, Status: StatusUp},
		{ID: 2, Kind: KindDocktrine, Address: "10.88.0.2", PublicKey: docktrineKey, Status: StatusUp},
		{ID: 3, Kind: KindNode, ServerID: &a, Address: "10.88.0.16", PublicKey: nodeAKey, Status: StatusUp},
		{ID: 5, Kind: KindNode, Address: "10.88.0.18", PublicKey: leavingKey, Status: StatusLeaving},
	}
}

func member(t *testing.T, members []Member, id int64) Member {
	for _, m := range members {
		if m.ID == id {
			return m
		}
	}
	t.Fatalf("no member %d", id)
	return Member{}
}

func checkGolden(t *testing.T, name string, c *Config) {
	t.Helper()
	got, err := c.JSON()
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", name+".golden.json")
	if *update {
		if err := os.WriteFile(path, got, 0644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from the golden file (run with -update if the change is intended):\n%s", name, got)
	}
}

func TestRenderGolden(t *testing.T) {
	n, members := testNetwork(), testMembers()
	cases := []struct {
		name   string
		id     int64
		access NodeAccess
	}{
		// Every peer but itself and the leaving node; the forward rule
		{"gateway", 1, NodeAccess{}},
		// One peer, the gateway, with no firewall
		{"docktrine", 2, NodeAccess{}},
		// SSH on 22 from Docktrine, the ingress from the gateway
		{"node", 3, NodeAccess{IngressPort: 8443}},
		// Its own MTU, SSH on another port and no ingress
		{"node-no-ingress", 4, NodeAccess{SSHPort: 2222}},
		// Routes' node ports from the gateway, tcp and udp, sorted
		{"node-routes", 3, NodeAccess{IngressPort: 8443, Routes: []Port{{Protocol: "udp", Port: 40001}, {Protocol: "tcp", Port: 40000}}}},
		// Isolation on: apps' old private routes closed to its containers
		{"node-isolated", 3, NodeAccess{IngressPort: 8443, Closed: []Port{{Protocol: "udp", Port: 4317}, {Protocol: "tcp", Port: 5432}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Render(n, members, member(t, members, tc.id), tc.access)
			if err != nil {
				t.Fatal(err)
			}
			checkGolden(t, tc.name, c)
		})
	}
}

func TestRenderIsStable(t *testing.T) {
	n, members := testNetwork(), testMembers()
	self := member(t, members, 1)
	c1, err := Render(n, members, self, NodeAccess{})
	if err != nil {
		t.Fatal(err)
	}
	// The same members in another order give the same config
	reversed := make([]Member, len(members))
	for i, m := range members {
		reversed[len(members)-1-i] = m
	}
	c2, err := Render(n, reversed, self, NodeAccess{})
	if err != nil {
		t.Fatal(err)
	}
	h1, _ := c1.Hash()
	h2, _ := c2.Hash()
	if h1 != h2 || len(h1) != 64 {
		t.Errorf("hashes differ: %s, %s", h1, h2)
	}

	// A new peer changes the gateway's hash
	members = append(members, Member{ID: 9, Kind: KindNode, Address: "10.88.0.40", PublicKey: nodeAKey[:40] + "AAA="})
	c3, err := Render(n, members, self, NodeAccess{})
	if err != nil {
		t.Fatal(err)
	}
	if h3, _ := c3.Hash(); h3 == h1 {
		t.Error("adding a peer didn't change the hash")
	}
}

func TestRenderRefuses(t *testing.T) {
	n, members := testNetwork(), testMembers()
	cases := []struct {
		name    string
		members []Member
		self    Member
		want    string
	}{
		{"node before the gateway", members[2:], member(t, members, 3), "gateway hasn't joined"},
		{"node on a reserved address", members,
			Member{Kind: KindNode, Address: "10.88.0.5", PublicKey: nodeAKey}, "is reserved"},
		{"node on the broadcast address", members,
			Member{Kind: KindNode, Address: "10.88.255.255", PublicKey: nodeAKey}, "is reserved"},
		{"node outside the network", members,
			Member{Kind: KindNode, Address: "10.89.0.16", PublicKey: nodeAKey}, "isn't in"},
		{"docktrine off its address", members,
			Member{Kind: KindDocktrine, Address: "10.88.0.3", PublicKey: docktrineKey}, "want 10.88.0.2"},
		{"gateway with a bad peer key",
			append(testMembers(), Member{Kind: KindNode, Address: "10.88.0.30", PublicKey: "nope"}),
			member(t, members, 1), "not a WireGuard key"},
		{"unknown kind", members, Member{Kind: "router", Address: "10.88.0.20"}, "unknown member kind"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Render(n, tc.members, tc.self, NodeAccess{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
}

func TestKeys(t *testing.T) {
	priv, pub, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckKey(priv); err != nil {
		t.Fatal(err)
	}
	again, err := PublicKey(priv)
	if err != nil || again != pub {
		t.Fatalf("public key %q, again %q, %v", pub, again, err)
	}
	if _, pub2, _ := GenerateKey(); pub2 == pub {
		t.Error("two keys were the same")
	}
	// The private and public keys from RFC 7748's test vector (Alice)
	alice := "dwdtCnMYpX08FsFyUbJmRd9ML4frwJkqsXf7pR25LCo="
	if got, err := PublicKey(alice); err != nil || got != "hSDwCYkwp1R0i33ctD73Wg2/Og0mOBr066SpjqqbTmo=" {
		t.Errorf("RFC 7748 vector: got %q, %v", got, err)
	}
	if CheckKey("abc") == nil || CheckKey("") == nil {
		t.Error("bad keys passed")
	}
}

// The gateway's firewall towards nodes: Docktrine, replies and the served
// ports go on to the host's own rules, the rest is dropped.
func TestServeToNodes(t *testing.T) {
	members := testMembers()
	c, err := Render(testNetwork(), members, member(t, members, 1), NodeAccess{})
	if err != nil {
		t.Fatal(err)
	}
	// 443 twice: a tcp route on the load balancer's own port
	if err := c.ServeToNodes([]Port{{Protocol: "udp", Port: 19132}, {Protocol: "tcp", Port: 443}, {Protocol: "tcp", Port: 5432}, {Protocol: "tcp", Port: 3000}}, nil); err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "gateway-serving", c)
}
