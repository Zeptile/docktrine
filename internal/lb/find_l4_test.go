package lb

import "testing"

func TestFindL4(t *testing.T) {
	plain := l4Route(1, "echo", KindTCP, 7000, "10.0.0.5:7000")
	udp := l4Route(2, "dns", KindUDP, 5353, "10.0.0.5:53")
	term := sniRoute(3, "mqtt", 8883, TLSAuto, "mqtt.example.com")
	a := sniRoute(4, "a", 8443, TLSPassthrough, "a.example.com", "*.example.com")
	b := sniRoute(5, "b", 8443, TLSPassthrough, "b.example.com")
	pass443 := sniRoute(6, "git", 443, TLSPassthrough, "git.example.com")
	off := l4Route(7, "off", KindTCP, 7001, "10.0.0.5:7001")
	off.Enabled = false
	routes := []Route{plain, udp, term, a, b, pass443, off}

	cases := []struct {
		name, kind string
		port       int
		sni, want  string
		host       string
	}{
		{"plain tcp", KindTCP, 7000, "", "echo", ""},
		{"udp", KindUDP, 5353, "", "dns", ""},
		{"udp is not tcp", KindTCP, 5353, "", "", ""},
		{"terminating alone takes any sni", KindTCP, 8883, "", "mqtt", ""},
		{"exact before wildcard", KindTCP, 8443, "b.example.com", "b", "b.example.com"},
		{"wildcard", KindTCP, 8443, "c.example.com", "a", "*.example.com"},
		{"exact on the wildcard's route", KindTCP, 8443, "a.example.com", "a", "a.example.com"},
		{"unknown sni", KindTCP, 8443, "x.other.com", "", ""},
		{"no sni on shared port", KindTCP, 8443, "", "", ""},
		{"443 by sni", KindTCP, 443, "git.example.com", "git", "git.example.com"},
		{"443 falls to http", KindTCP, 443, "www.example.com", "", ""},
		{"disabled", KindTCP, 7001, "", "", ""},
	}
	for _, c := range cases {
		m := FindL4(routes, c.kind, c.port, c.sni, Settings{})
		got := ""
		if m.Route != nil {
			got = m.Route.Name
		}
		if got != c.want || m.Hostname != c.host || m.Why == "" {
			t.Errorf("%s: got %q %q (%s), want %q %q", c.name, got, m.Hostname, m.Why, c.want, c.host)
		}
	}

	taken := FindL4(routes, KindTCP, 7000, "", Settings{TakenPorts: map[string]bool{"tcp/7000": true}})
	if taken.Route == nil || taken.Why == "" {
		t.Errorf("a taken port names its route and says why: %+v", taken)
	}
}
