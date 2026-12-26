package nodeports

import (
	"net/netip"
	"reflect"
	"testing"

	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/wgnet"
)

func TestBuild(t *testing.T) {
	shop, old := &links.Ref{App: "shop", Environment: "prod"}, &links.Ref{App: "old", Environment: "prod"}
	r := Build(Input{
		Node: "n1", Seconds: 10,
		Network: netip.MustParsePrefix("10.88.0.0/16"), Machines: []string{"10.88.0.1", "10.88.0.16"},
		Before: []Container{
			{Name: "shop-1", Environment: shop, Addresses: []string{"172.20.0.2"}, Networks: []string{"shop"}},
			{Name: "old-1", Environment: old, Addresses: []string{"172.21.0.2"}},
			// Its address was given to another app's container meanwhile
			{Name: "job-1", Environment: old, Addresses: []string{"172.20.0.9"}},
		},
		After: []Container{
			// Replaced during the sample
			{Name: "shop-2", Environment: shop, Addresses: []string{"172.20.0.3", "fd00::3"}, Networks: []string{"shop"}},
			{Name: "shop-web", Environment: shop, Addresses: []string{"172.20.0.9"}, Networks: []string{"shop"},
				Published: []wgnet.Port{{Protocol: "tcp", Port: 8080}}},
			{Name: "by-hand", Addresses: []string{"172.17.0.2"}},
			{Name: "docktrine-ingress", Own: true, Addresses: []string{"172.18.0.2"}},
			{Name: "netdata", HostNetwork: true},
			{Name: "docktrine-wg", Own: true, HostNetwork: true},
		},
		Flows: []wgnet.NodeFlow{
			{Protocol: "tcp", Client: "172.20.0.2", Address: "192.0.2.10", Port: 9100},
			{Protocol: "tcp", Client: "fd00::3", Address: "fd00::1", Port: 9100},
			{Protocol: "udp", Client: "172.20.0.3", Address: "192.0.2.10", Port: 8125},
			{Protocol: "tcp", Client: "172.20.0.3", Address: "192.0.2.10", Port: 8080},
			// Another network's client on the same port isn't docker-proxy's
			{Protocol: "tcp", Client: "172.21.0.2", Address: "10.88.0.16", Port: 8080},
			// A private service, redirected on the gateway
			{Protocol: "tcp", Client: "172.21.0.2", Address: "10.88.255.254", Port: 20001},
			{Protocol: "tcp", Client: "172.17.0.2", Address: "172.17.0.1", Port: 53},
			{Protocol: "tcp", Client: "172.18.0.2", Address: "192.0.2.10", Port: 22},
			{Protocol: "tcp", Client: "172.20.0.9", Address: "192.0.2.10", Port: 25},
		},
	})
	want := []Connection{
		{Environment: old, Containers: []string{"old-1"}, Protocol: "tcp", Port: 8080, Addresses: []string{"10.88.0.16"}},
		{Environment: shop, Containers: []string{"shop-2"}, Protocol: "tcp", Port: 8080, Addresses: []string{"192.0.2.10"}, PublishedBy: "shop-web"},
		{Environment: shop, Containers: []string{"shop-2"}, Protocol: "udp", Port: 8125, Addresses: []string{"192.0.2.10"}},
		{Environment: shop, Containers: []string{"shop-1", "shop-2"}, Protocol: "tcp", Port: 9100, Addresses: []string{"192.0.2.10", "fd00::1"}},
		{Containers: []string{}, Client: "172.20.0.9", Protocol: "tcp", Port: 25, Addresses: []string{"192.0.2.10"}},
		{Containers: []string{"by-hand"}, Protocol: "tcp", Port: 53, Addresses: []string{"172.17.0.1"}},
		{Containers: []string{"docktrine-ingress"}, Own: true, Protocol: "tcp", Port: 22, Addresses: []string{"192.0.2.10"}},
	}
	if !reflect.DeepEqual(r.Connections, want) {
		t.Errorf("connections:\n%+v\nwant\n%+v", r.Connections, want)
	}
	lines := []Lines{
		{*old, "host_ports: [8080/tcp]\n"},
		{*shop, "host_ports: [8080/tcp, 8125/udp, 9100/tcp]\n"},
	}
	if !reflect.DeepEqual(r.Manifest, lines) {
		t.Errorf("manifest: %+v", r.Manifest)
	}
	if !reflect.DeepEqual(r.HostNetwork, []string{"netdata"}) {
		t.Errorf("host network: %v", r.HostNetwork)
	}
}

// With the ports closed: what was refused, what stays open and why, and the
// whole line for an app that needs more than it declares.
func TestBuildClosed(t *testing.T) {
	shop, web := &links.Ref{App: "shop", Environment: "prod"}, &links.Ref{App: "web", Environment: "prod"}
	flow := func(client, address string, port int) wgnet.NodeFlow {
		return wgnet.NodeFlow{Protocol: "tcp", Client: client, Address: address, Port: port}
	}
	in := Input{
		Node: "local", Seconds: 10,
		Before: []Container{
			{Name: "shop-1", Environment: shop, Addresses: []string{"172.20.0.2"}, Networks: []string{"shop"}},
			{Name: "web-1", Environment: web, Addresses: []string{"172.21.0.2"}, Networks: []string{"web"}},
			{Name: "npm", Addresses: []string{"172.22.0.2"}, Networks: []string{"npm"}},
		},
		Flows: []wgnet.NodeFlow{flow("172.20.0.2", "192.0.2.10", 9100), flow("172.21.0.2", "192.0.2.10", 443),
			flow("172.21.0.2", "192.0.2.10", 53), flow("172.22.0.2", "192.0.2.10", 5432)},
		Refused: []wgnet.NodeFlow{flow("172.20.0.2", "192.0.2.10", 5432), flow("172.21.0.2", "192.0.2.10", 9100)},
		Bridged: []wgnet.Flow{{Protocol: "tcp", Client: "172.21.0.2", Server: "169.254.169.254", Port: 80},
			{Protocol: "udp", Client: "172.21.0.2", Server: "169.254.169.254", Port: 53}, {Protocol: "tcp", Client: "172.21.0.2", Server: "192.0.2.10", Port: 80}},
		Closed:    true,
		Declared:  map[links.Ref][]wgnet.Port{*shop: {{Protocol: "tcp", Port: 9100}}},
		Resolvers: []string{"192.0.2.10"},
		Public:    []wgnet.Port{{Protocol: "tcp", Port: 443}},
		LeftOut:   []LeftOut{{Network: "npm", Containers: []string{"npm"}}},
	}
	addr := []string{"192.0.2.10"}
	want := []Connection{
		{Environment: shop, Containers: []string{"shop-1"}, Protocol: "tcp", Port: 5432, Addresses: addr, Refused: true},
		{Environment: shop, Containers: []string{"shop-1"}, Protocol: "tcp", Port: 9100, Addresses: addr, Open: Declared},
		{Environment: web, Containers: []string{"web-1"}, Protocol: "tcp", Port: 53, Addresses: addr, Open: Resolver},
		{Environment: web, Containers: []string{"web-1"}, Protocol: "tcp", Port: 80, Addresses: []string{"169.254.169.254"}, Metadata: true},
		{Environment: web, Containers: []string{"web-1"}, Protocol: "tcp", Port: 443, Addresses: addr, Open: LoadBalancer},
		{Environment: web, Containers: []string{"web-1"}, Protocol: "tcp", Port: 9100, Addresses: addr, Refused: true},
		{Containers: []string{"npm"}, Protocol: "tcp", Port: 5432, Addresses: addr, Open: OwnNetwork},
	}
	r := Build(in)
	if !reflect.DeepEqual(r.Connections, want) {
		t.Errorf("connections:\n%+v\nwant\n%+v", r.Connections, want)
	}
	if lines := []Lines{{*shop, "host_ports: [9100/tcp, 5432/tcp]\n"}, {*web, "host_ports: [9100/tcp]\n"}}; !reflect.DeepEqual(r.Manifest, lines) {
		t.Errorf("manifest: %+v", r.Manifest)
	}
	// Open: what the node's own firewall drops isn't news
	in.Closed = false
	for _, c := range Build(in).Connections {
		if c.Refused {
			t.Errorf("listed as refused: %+v", c)
		}
	}
}
