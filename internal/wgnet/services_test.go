package wgnet

import (
	"net/netip"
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
		// "shop" beside "db": straight to its container, on both ports; a
		// second replica's node port, and a bridge listed twice, once each
		{"node-both", 4, nil, NodeServices{
			Links:     []ServiceLink{{"br-shop", "10.88.255.254", "tcp", 5432}, {"br-shop", "10.88.255.254", "udp", 5353}},
			Published: []Port{{Protocol: "tcp", Port: 15432}, {Protocol: "udp", Port: 15432}, {Protocol: "tcp", Port: 15435}},
			Local: []LocalService{
				{Address: "10.88.255.254", Protocol: "udp", Port: 5353, NodePorts: []int{15432}, Bridges: []string{"br-shop"}},
				{Address: "10.88.255.254", Protocol: "tcp", Port: 5432, NodePorts: []int{15435, 15432}, Bridges: []string{"br-shop", "br-shop"}},
			}}},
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

// The agent's nat chain: each local service to the first of its replicas
// that has a container, for its consumers' bridges; none without one.
func TestLocalNAT(t *testing.T) {
	members := testMembers()
	c, err := Render(testNetwork(), members, member(t, members, 4), NodeAccess{Services: &NodeServices{Local: []LocalService{
		{Address: "10.88.255.254", Protocol: "tcp", Port: 5432, NodePorts: []int{15435, 15432}, Bridges: []string{"br-shop", "br-cart"}},
		{Address: "10.88.255.254", Protocol: "udp", Port: 5353, NodePorts: []int{15432}, Bridges: []string{"br-shop"}},
		// Nobody here may: nothing to do
		{Address: "10.88.255.253", Protocol: "tcp", Port: 5432, NodePorts: []int{15433}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Local) != 2 {
		t.Fatalf("Local: %+v", c.Local)
	}
	containers := map[Port]string{{Protocol: "tcp", Port: 15432}: "10.89.0.2:5432", {Protocol: "tcp", Port: 15435}: "10.89.0.3:5432"}
	find := func(protocol string, port int) (netip.AddrPort, bool) {
		a, ok := containers[Port{Protocol: protocol, Port: port}]
		if !ok {
			return netip.AddrPort{}, false
		}
		return netip.MustParseAddrPort(a), true
	}
	ch, err := LocalNAT(c, find)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"-i", "br-cart", "-d", "10.88.255.254/32", "-p", "tcp", "--dport", "5432", "-j", "DNAT", "--to-destination", "10.89.0.2:5432"},
		{"-i", "br-shop", "-d", "10.88.255.254/32", "-p", "tcp", "--dport", "5432", "-j", "DNAT", "--to-destination", "10.89.0.2:5432"},
	}
	if ch == nil || ch.Table != "nat" || ch.From != "PREROUTING" || !slices.EqualFunc(ch.Rules, want, slices.Equal[[]string]) {
		t.Fatalf("got %+v", ch)
	}

	// 15432's container is gone: the next replica's
	delete(containers, Port{Protocol: "tcp", Port: 15432})
	if ch, _ = LocalNAT(c, find); ch == nil || ch.Rules[0][len(ch.Rules[0])-1] != "10.89.0.3:5432" {
		t.Errorf("got %+v", ch)
	}
	// None: through the gateway
	clear(containers)
	if ch, err = LocalNAT(c, find); ch != nil || err != nil {
		t.Errorf("got %+v, %v", ch, err)
	}
	if _, err := Render(testNetwork(), members, member(t, members, 4), NodeAccess{Services: &NodeServices{Local: []LocalService{
		{Address: "10.88.255.254", Protocol: "tcp", Port: 5432, NodePorts: []int{15432}, Bridges: []string{"br-+"}}}}}); err == nil {
		t.Error("a local service with a wildcard bridge passed")
	}
}

// An old primary's port is closed to the gateway itself, on connections that
// are open too, and nobody else's is.
func TestCutOff(t *testing.T) {
	c, err := renderGateway(t, testServices())
	if err != nil {
		t.Fatal(err)
	}
	before, _ := c.Hash()
	if err := c.CutOff(nil); err != nil {
		t.Fatal(err)
	}
	// Only on the gateway's own machine, which is never cut off
	if err := c.CutOff([]NodePort{{"127.0.0.1", 15432}}); err != nil {
		t.Fatal(err)
	}
	if h, _ := c.Hash(); h != before {
		t.Error("cutting nothing off changes the config")
	}
	if err := c.CutOff([]NodePort{{"10.88.0.17", 15433}, {"10.88.0.17", 15432}}); err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "gateway-fence", c)
	last := c.Firewall[len(c.Firewall)-1]
	if last.Name != ChainServiceFence || last.From != "OUTPUT" || len(last.Rules) != 2 {
		t.Errorf("%+v", last)
	}
	for _, r := range last.Rules {
		if slices.Contains(r, "conntrack") {
			t.Errorf("open connections go on: %v", r)
		}
	}
	for _, p := range []NodePort{{"192.0.2.1", 5432}, {"10.88.0.17", 0}, {"-j", 1}} {
		if err := c.CutOff([]NodePort{p}); err == nil {
			t.Errorf("%v passed", p)
		}
	}
}
