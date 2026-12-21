package wgnet

import (
	"slices"
	"strings"
	"testing"
)

// The services of lb/bench/private-network.sh, whose test bed applies these
// golden files: "db" and "other" on node 10.88.0.17, used by "shop" on node
// 10.88.0.16 and on the gateway itself.
func testServices() []GatewayService {
	db, other, node := "10.88.255.254", "10.88.255.253", "10.88.0.17"
	shop := []string{"br-shop"}
	return []GatewayService{
		{Address: other, Protocol: "tcp", Port: 5432, GatewayPort: 20004, Backends: []NodePort{{node, 15433}}},
		{Address: other, Protocol: "udp", Port: 5353, GatewayPort: 20005, Backends: []NodePort{{node, 15433}}},
		{Address: db, Protocol: "tcp", Port: 5432, GatewayPort: 20001, Members: []string{"10.88.0.16"}, Bridges: shop, Backends: []NodePort{{node, 15432}}},
		{Address: db, Protocol: "udp", Port: 5353, GatewayPort: 20002, Members: []string{"10.88.0.16"}, Bridges: shop, Backends: []NodePort{{node, 15432}}},
		// Another port of the same container: one node port, once in the rules
		{Address: db, Protocol: "tcp", Port: 3000, GatewayPort: 20003, Members: []string{"10.88.0.16", "10.88.0.16"}, Bridges: shop, Backends: []NodePort{{node, 15432}}},
	}
}

func renderGateway(t *testing.T, services []GatewayService) (*Config, error) {
	t.Helper()
	members := testMembers()
	c, err := Render(testNetwork(), members, member(t, members, 1), NodeAccess{})
	if err != nil {
		t.Fatal(err)
	}
	return c, c.ServeToNodes([]Port{{Protocol: "tcp", Port: 5432}, {Protocol: "udp", Port: 5353}, {Protocol: "tcp", Port: 3000}}, services)
}

func TestServicesGolden(t *testing.T) {
	c, err := renderGateway(t, testServices())
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "gateway-services", c)

	reversed := testServices()
	slices.Reverse(reversed)
	again, err := renderGateway(t, reversed)
	if err != nil {
		t.Fatal(err)
	}
	h1, _ := c.Hash()
	if h2, _ := again.Hash(); h1 != h2 {
		t.Error("the services' order changes the config")
	}

	n, members := testNetwork(), testMembers()
	for _, tc := range []struct {
		name     string
		id       int64
		routes   []Port
		services NodeServices
	}{
		{"node-consumer", 3, nil, NodeServices{Links: []ServiceLink{
			{"br-shop", "10.88.255.254", "udp", 5353},
			{"br-shop", "10.88.255.254", "tcp", 5432},
			{"br-shop", "10.88.255.254", "tcp", 3000},
			{"br-shop", "10.88.255.254", "tcp", 5432},
		}}},
		// A public route's node port too, which nothing more is asked of
		{"node-provider", 4, []Port{{Protocol: "tcp", Port: 15434}, {Protocol: "udp", Port: 15434}}, NodeServices{Published: []Port{
			{Protocol: "udp", Port: 15432}, {Protocol: "tcp", Port: 15432}, {Protocol: "tcp", Port: 15433}, {Protocol: "udp", Port: 15433}}}},
	} {
		c, err := Render(n, members, member(t, members, tc.id), NodeAccess{IngressPort: 8443, Routes: tc.routes, Services: &tc.services})
		if err != nil {
			t.Fatal(err)
		}
		checkGolden(t, tc.name, c)
	}
}

// A revoked link's connections only end if nothing accepts them for being
// established.
func TestServicesNeverAcceptEstablished(t *testing.T) {
	gw, err := renderGateway(t, testServices())
	if err != nil {
		t.Fatal(err)
	}
	members := testMembers()
	node, err := Render(testNetwork(), members, member(t, members, 3), NodeAccess{Services: &NodeServices{Published: []Port{{Protocol: "tcp", Port: 15432}}}})
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, ch := range append(slices.Clone(gw.Firewall), node.Firewall...) {
		for _, r := range ch.Rules {
			if strings.HasPrefix(ch.Name, "DOCKTRINE-WG-SVC-") {
				seen++
				if slices.Contains(r, "ESTABLISHED,RELATED") {
					t.Errorf("%s: %q", ch.Name, r)
				}
			}
		}
	}
	if seen == 0 {
		t.Error("no service rules")
	}
	// The gateway's own chain may come first: it has to hand them on
	for _, ch := range gw.Firewall {
		for _, r := range ch.Rules {
			if ch.Name == ChainInput && r[len(r)-1] == "ACCEPT" {
				t.Errorf("%s ends the walk: %q", ch.Name, r)
			}
		}
	}
}

func TestServicesRefuse(t *testing.T) {
	ok := testServices()[2]
	for _, tc := range []struct {
		name string
		edit func(*GatewayService)
		want string
	}{
		{"address outside the network", func(s *GatewayService) { s.Address = "10.89.0.1" }, "isn't in"},
		{"protocol", func(s *GatewayService) { s.Protocol = "sctp" }, "want tcp or udp"},
		{"gateway port", func(s *GatewayService) { s.GatewayPort = 5432 }, "must be 20000"},
		{"member outside the network", func(s *GatewayService) { s.Members = []string{"0.0.0.0"} }, "isn't in"},
		{"every bridge", func(s *GatewayService) { s.Bridges = []string{"br-+"} }, "isn't an interface name"},
		{"wg0 as a bridge", func(s *GatewayService) { s.Bridges = []string{"wg0"} }, "isn't an interface name"},
		{"replica", func(s *GatewayService) { s.Backends = []NodePort{{"127.0.0.1", 1}} }, "isn't in"},
	} {
		s := ok
		tc.edit(&s)
		if _, err := renderGateway(t, []GatewayService{s}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want an error with %q", tc.name, err, tc.want)
		}
	}
	if _, err := renderGateway(t, []GatewayService{ok, ok}); err == nil {
		t.Error("two services on one gateway port passed")
	}
	members := testMembers()
	if _, err := Render(testNetwork(), members, member(t, members, 3), NodeAccess{Services: &NodeServices{
		Links: []ServiceLink{{"", "10.88.255.254", "tcp", 5432}}}}); err == nil {
		t.Error("a link with no bridge passed")
	}
}
