package wgnet

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func TestNodePortChains(t *testing.T) {
	c := &Config{Interface: InterfaceConfig{Address: "10.88.0.16/16"}, NodePorts: &NodePorts{
		Declared: []BridgePort{{Bridge: "br-shop", Port: Port{Protocol: "tcp", Port: 9100}}},
		Public:   []Port{{Protocol: "tcp", Port: 443}}, Except: []string{"br-own"}}}
	on := Bridges{Named: []string{"apps0"}, Foreign: []string{"br-lan"}, Resolvers: []netip.Addr{netip.MustParseAddr("192.0.2.10")}}
	rules := func(chains []Chain, name string) string {
		for _, ch := range chains {
			if ch.Name == name {
				lines := []string{}
				for _, r := range ch.Rules {
					lines = append(lines, strings.Join(r, " "))
				}
				return strings.Join(lines, "\n")
			}
		}
		return ""
	}
	v4, err := NodePortChains(c, on, false)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := rules(v4, ChainNodeInput), `-i br-lan -j RETURN
-i br-own -j RETURN
-i docker0 -j DOCKTRINE-WG-NODE-IN
-i br-+ -j DOCKTRINE-WG-NODE-IN
-i apps0 -j DOCKTRINE-WG-NODE-IN`; got != want {
		t.Errorf("by bridge:\n%s", got)
	}
	if got, want := rules(v4, ChainNodeInputRules), `-m conntrack --ctdir REPLY -j RETURN
-p icmp -j RETURN
-m conntrack --ctstate DNAT --ctorigdst 10.88.0.0/16 -j RETURN
-d 192.0.2.10/32 -p tcp -m tcp --dport 53 -j RETURN
-d 192.0.2.10/32 -p udp -m udp --dport 53 -j RETURN
-p tcp -m tcp --dport 443 -j RETURN
-i br-shop -p tcp -m tcp --dport 9100 -j RETURN
-j DROP`; got != want {
		t.Errorf("rules:\n%s", got)
	}
	if got := rules(v4, ChainNodeMetadataRules); !strings.HasPrefix(got, "-p tcp -m tcp --dport 53 -j RETURN\n") ||
		!strings.Contains(got, "-d 169.254.169.254/32 -j DROP") || strings.Contains(got, "fd00") {
		t.Errorf("metadata:\n%s", got)
	}
	v6, err := NodePortChains(c, on, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := rules(v6, ChainNodeInputRules); !strings.Contains(got, "-p ipv6-icmp -j RETURN") || strings.Contains(got, "192.0.2") ||
		strings.Contains(got, "10.88") || !strings.HasSuffix(got, "-j DROP") {
		t.Errorf("IPv6 rules:\n%s", got)
	}
	if got := rules(v6, ChainNodeMetadataRules); !strings.Contains(got, "-d fd00:ec2::254/128 -j DROP") || strings.Contains(got, "169.254") {
		t.Errorf("IPv6 metadata:\n%s", got)
	}
	// What's only jumped to comes first
	if v4[0].From != "" || v4[1].From != "INPUT" || v4[3].OrFrom != "FORWARD" {
		t.Errorf("order: %+v", v4)
	}
	if none, err := NodePortChains(&Config{}, on, false); err != nil || none != nil {
		t.Errorf("open: %v, %v", none, err)
	}
}

func TestNodePortsCheck(t *testing.T) {
	for name, n := range map[string]NodePorts{
		"wildcard bridge": {Declared: []BridgePort{{Bridge: "br-+", Port: Port{Protocol: "tcp", Port: 1}}}},
		"port 0":          {Declared: []BridgePort{{Bridge: "br-a", Port: Port{Protocol: "tcp"}}}},
		"icmp":            {Public: []Port{{Protocol: "icmp", Port: 1}}},
		"left out +":      {Except: []string{"+"}},
		"wg0 left out":    {Except: []string{Interface}},
		"long trial":      {Trial: MaxTrial + 1},
	} {
		if n.Check() == nil {
			t.Errorf("%s passed", name)
		}
	}
	a, b := BridgePort{Bridge: "br-a", Port: Port{Protocol: "tcp", Port: 9100}}, BridgePort{Bridge: "br-a", Port: Port{Protocol: "tcp", Port: 80}}
	n := NodePorts{Declared: []BridgePort{a, b, a}}
	n.Sort()
	if !slices.Equal(n.Declared, []BridgePort{b, a}) {
		t.Errorf("sorted: %+v", n.Declared)
	}
	if IsMetadata("169.254.169.254", 53) || !IsMetadata("169.254.169.254", 80) || !IsMetadata("fd00:ec2::254", 80) || IsMetadata("192.0.2.1", 80) {
		t.Error("metadata addresses")
	}
}
