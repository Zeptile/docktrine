package lb

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBanSettings(t *testing.T) {
	ok := BanSettings{}.WithDefaults()
	if err := ok.Validate(); err != nil || ok.Enabled || ok.Hits != 20 || time.Duration(ok.Longest) != 24*time.Hour {
		t.Fatalf("defaults %+v: %v", ok, err)
	}
	for name, change := range map[string]func(*BanSettings){
		"hits":            func(b *BanSettings) { b.Hits = 1 },
		"window":          func(b *BanSettings) { b.Window = Duration(time.Second) },
		"first":           func(b *BanSettings) { b.First = Duration(time.Second) },
		"longest < first": func(b *BanSettings) { b.Longest = Duration(time.Minute) },
		"longest":         func(b *BanSettings) { b.Longest = Duration(31 * 24 * time.Hour) },
		"allow":           func(b *BanSettings) { b.Allow = []string{"example.com"} },
	} {
		b := ok
		change(&b)
		if b.Validate() == nil {
			t.Errorf("%s: accepted %+v", name, b)
		}
	}
	got, err := ParseBanAllow([]string{"203.0.113.9", " 0.0.0.0/0", "", "203.0.113.9/32", "2001:db8::/48"})
	if want := []string{"0.0.0.0/0", "203.0.113.9/32", "2001:db8::/48"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("%v, %v", got, err)
	}
}

func TestParseBanAddress(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.9": "203.0.113.9", "203.0.113.9/32": "203.0.113.9", "::ffff:203.0.113.9": "203.0.113.9",
		"2001:db8::5": "2001:db8::/64", "2001:db8:0:0:1::/64": "2001:db8::/64",
		"203.0.113.0/24": "", "2001:db8::/48": "", "x": "", "": "", "fe80::1%eth0": "",
	} {
		if got, err := ParseBanAddress(in); got != want || (err != nil) != (want == "") {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
}

func TestNeverBanned(t *testing.T) {
	s := Settings{TrustedProxies: []string{"198.51.100.0/24"}, Network: "172.99.0.0/24",
		Bans: BanSettings{Allow: []string{"203.0.113.9/32", "2001:db8:1::/48", "2001:db8:2::5/128"}}}
	for _, a := range []string{"203.0.113.9", "2001:db8:1:7::/64", "198.51.100.3", "172.99.0.4", "10.0.0.1", "100.64.1.1", "127.0.0.1", "fd00::/64"} {
		if NeverBanned(a, s) == "" {
			t.Errorf("%s could be banned", a)
		}
	}
	// One allowed address doesn't keep the rest of its /64 from a ban
	for _, a := range []string{"203.0.113.8", "2001:db8:2::/64"} {
		if why := NeverBanned(a, s); why != "" {
			t.Errorf("%s: %s", a, why)
		}
	}
}

func TestRenderBans(t *testing.T) {
	routes := []Route{
		{ID: 1, Name: "docktrine", Kind: KindHTTP, Hostnames: []string{"d.example.com"}, Backends: []Backend{{Address: "a:80"}}, TLS: TLSAuto, Source: SourceSystem, Enabled: true},
		{ID: 2, Name: "app", Kind: KindHTTP, Hostnames: []string{"a.example.com"}, Backends: []Backend{{Address: "b:80"}}, TLS: TLSAuto, Source: SourceCustom, Enabled: true,
			Options: Options{DenyIPs: []string{"192.0.2.1/32"}}},
	}
	render := func(can, on, own bool) string {
		s := DefaultSettings()
		s.CanBan, s.Bans.Enabled, s.Bans.OwnHostnames = can, on, own
		out, err := Render(routes, nil, s)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(strings.Fields(string(out)), "")
	}
	off := render(true, false, true)
	if strings.Contains(off, BanHandler) || off != render(false, true, true) || off != render(false, false, false) {
		t.Error("bans that are off, or that the image lacks, changed the config")
	}
	const one, two = `{"handler":"docktrine_ban","route":"1"}`, `{"handler":"docktrine_ban","route":"2"}`
	on := render(true, true, false)
	if strings.Contains(on, one) || !strings.Contains(on, two) {
		t.Error("Docktrine's own hostname should be left out, the app's not")
	}
	if strings.Index(on, two) > strings.Index(on, "192.0.2.1") {
		t.Error("the ban isn't first")
	}
	if own := render(true, true, true); !strings.Contains(own, one) {
		t.Error("Docktrine's own hostname was chosen")
	}
}
