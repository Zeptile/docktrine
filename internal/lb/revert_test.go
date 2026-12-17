package lb

import (
	"slices"
	"testing"
)

func TestBroughtBack(t *testing.T) {
	http := func(id int64, host, address string) Route {
		return Route{ID: id, Name: host, Kind: KindHTTP, Hostnames: []string{host}, TLS: TLSAuto, Enabled: true,
			Backends: []Backend{{Address: address}}}
	}
	port := func(id int64, kind string, listen int, address string) Route {
		return Route{ID: id, Name: kind, Kind: kind, ListenPort: listen, TLS: TLSNone, Enabled: true,
			Backends: []Backend{{Address: address}}}
	}
	limited := http(1, "a.example.com", "10.88.0.2:80")
	limited.Options.AllowIPs = []string{"203.0.113.0/24"}
	two := http(1, "a.example.com", "192.0.2.1:80")
	two.Backends = append(two.Backends, Backend{Address: "10.88.0.2:80", Backup: true})
	a := http(1, "a.example.com", "10.88.0.2:80")
	for name, c := range map[string]struct {
		old, now []Route
		want     []string
	}{
		"same":                     {[]Route{a}, []Route{a}, nil},
		"an ID only":               {[]Route{a}, []Route{http(7, "a.example.com", "10.88.0.2:80")}, nil},
		"one more now":             {[]Route{a}, []Route{a, http(2, "b.example.com", "10.88.0.3:80")}, nil},
		"deleted":                  {[]Route{a}, nil, []string{"10.88.0.2:80"}},
		"another hostname has it":  {[]Route{a}, []Route{http(1, "b.example.com", "10.88.0.2:80")}, []string{"10.88.0.2:80"}},
		"limited since":            {[]Route{a}, []Route{limited}, []string{"10.88.0.2:80"}},
		"a backup":                 {[]Route{two}, []Route{http(1, "a.example.com", "192.0.2.1:80")}, []string{"10.88.0.2:80", "192.0.2.1:80"}},
		"tcp and udp":              {[]Route{port(1, KindTCP, 5432, "10.88.0.2:5432"), port(2, KindUDP, 27015, "10.88.0.2:27015")}, nil, []string{"10.88.0.2:27015", "10.88.0.2:5432"}},
		"the same on another port": {[]Route{port(1, KindTCP, 5432, "10.88.0.2:5432")}, []Route{port(1, KindTCP, 5433, "10.88.0.2:5432")}, []string{"10.88.0.2:5432"}},
		"tcp, the same":            {[]Route{port(1, KindTCP, 5432, "10.88.0.2:5432")}, []Route{port(3, KindTCP, 5432, "10.88.0.2:5432")}, nil},
	} {
		render := func(routes []Route, traffic bool) []byte {
			s := DefaultSettings()
			s.Router, s.Traffic, s.Tiers = RouterLB, traffic, true
			config, err := Render(routes, nil, s)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			return config
		}
		// An older image didn't count traffic
		got, err := BroughtBack(render(c.old, false), render(c.now, true))
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, %v, want %v", name, got, err, c.want)
		}
	}
}
