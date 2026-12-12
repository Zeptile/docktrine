package lb

import (
	"context"
	"net/netip"
	"testing"
)

func TestDenyList(t *testing.T) {
	d := DenyList{
		GatewayHosts:  []string{"203.0.113.10", "gw.example.com"},
		DocktrinePort: 3000,
		SSHPort:       2222,
		Resolve: func(_ context.Context, host string) ([]netip.Addr, error) {
			switch host {
			case "metadata.example.com":
				return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
			case "self.example.com":
				return []netip.Addr{netip.MustParseAddr("203.0.113.10")}, nil
			}
			return []netip.Addr{netip.MustParseAddr("198.51.100.7")}, nil
		},
	}
	ctx := context.Background()
	for _, c := range []struct {
		addr, source string
		refused      bool
	}{
		{"10.0.0.5:8080", SourceCustom, false},
		{"nas.lan:443", SourceCustom, false},
		{"10.0.0.5:2375", SourceCustom, true},
		{"docker.lan:2376", SourceCustom, true},
		{"169.254.169.254:80", SourceCustom, true},
		{"[::ffff:169.254.169.254]:80", SourceCustom, true},
		{"[fd00:ec2::254]:80", SourceCustom, true},
		{"[fe80::1]:80", SourceCustom, true},
		{"metadata.example.com:80", SourceCustom, true},
		{"127.0.0.1:3000", SourceCustom, true},
		{"localhost:3000", SourceGenerated, true},
		{"[::1]:3000", SourceImported, true},
		{"0.0.0.0:3000", SourceCustom, true},
		{"203.0.113.10:3000", SourceCustom, true},
		{"self.example.com:3000", SourceCustom, true},
		{"127.0.0.1:3000", SourceSystem, false},
		{"10.0.0.5:3000", SourceCustom, false},
		{"127.0.0.1:2222", SourceSystem, true},
		{"gw.example.com:2222", SourceCustom, true},
		{"10.0.0.5:2222", SourceCustom, false},
		{"127.0.0.1:22", SourceCustom, false},
		{"127.0.0.1:8080", SourceCustom, false},
	} {
		err := d.Check(ctx, c.addr, c.source)
		if (err != nil) != c.refused {
			t.Errorf("%s from %s: refused=%v, want %v (%v)", c.addr, c.source, err != nil, c.refused, err)
		}
	}

	// SSH defaults to 22; names aren't resolved without a resolver
	plain := DenyList{}
	if err := plain.Check(ctx, "127.0.0.1:22", SourceCustom); err == nil {
		t.Error("the gateway's SSH port should be refused")
	}
	if err := plain.Check(ctx, "metadata.example.com:80", SourceCustom); err != nil {
		t.Errorf("no resolver: %v", err)
	}

	r := httpRoute(1, "r", "a.example.com")
	r.Backends = append(r.Backends, Backend{Address: "10.0.0.6:2375"})
	if err := d.CheckBackends(ctx, r); err == nil {
		t.Error("CheckBackends should check every backend")
	}
}
