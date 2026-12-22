package deploy

import (
	"net/netip"
	"testing"
)

func TestFreeSubnet(t *testing.T) {
	pool := netip.MustParsePrefix("10.89.0.0/16")
	p := func(s string) netip.Prefix { return netip.MustParsePrefix(s) }
	cases := []struct {
		taken []netip.Prefix
		want  string
	}{
		{nil, "10.89.0.0/26"},
		{[]netip.Prefix{p("10.89.0.0/26")}, "10.89.0.64/26"},
		// A route of the host over the start, and a network in the middle
		{[]netip.Prefix{p("10.89.0.0/24"), p("10.89.1.64/26")}, "10.89.1.0/26"},
		{[]netip.Prefix{p("10.89.0.0/25"), p("10.89.0.128/26")}, "10.89.0.192/26"},
		// Unrelated and wider ones
		{[]netip.Prefix{p("172.17.0.0/16"), p("10.88.0.0/16")}, "10.89.0.0/26"},
		{[]netip.Prefix{p("10.0.0.0/8")}, ""},
	}
	for _, c := range cases {
		got, ok := freeSubnet(pool, 26, c.taken)
		if (c.want == "") == ok || ok && got.String() != c.want {
			t.Errorf("freeSubnet(%v) = %v %v, want %q", c.taken, got, ok, c.want)
		}
	}
	// A small pool runs out
	small := netip.MustParsePrefix("10.89.0.0/25")
	if _, ok := freeSubnet(small, 26, []netip.Prefix{p("10.89.0.0/26"), p("10.89.0.64/26")}); ok {
		t.Error("a full pool gave a subnet")
	}
	if got, _ := freeSubnet(netip.MustParsePrefix("10.89.255.192/26"), 26, nil); got.String() != "10.89.255.192/26" {
		t.Errorf("last subnet = %v", got)
	}
}

func TestParseRoutes(t *testing.T) {
	table := `Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask		MTU	Window	IRTT
eth0	00000000	0101A8C0	0003	0	0	100	00000000	0	0	0
eth0	0001A8C0	00000000	0001	0	0	100	00FFFFFF	0	0	0
wg0	0000580A	00000000	0001	0	0	0	0000FFFF	0	0	0
docker0	000011AC	00000000	0001	0	0	0	0000FFFF	0	0	0
`
	got := parseRoutes(table)
	want := []string{"192.168.1.0/24", "10.88.0.0/16", "172.17.0.0/16"}
	if len(got) != len(want) {
		t.Fatalf("routes = %v", got)
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Errorf("route %d = %v, want %s", i, got[i], want[i])
		}
	}
}

func TestRoutedNetwork(t *testing.T) {
	if routedNetwork(nil) != Network || routedNetwork(map[string]string{"traefik.docker.network": "docktrine-shop-prod"}) != "docktrine-shop-prod" {
		t.Error("containers from before their own network are routed on the shared one")
	}
	if EnvNetworkName("shop", "prod") != "docktrine-shop-prod" {
		t.Error("name")
	}
}
