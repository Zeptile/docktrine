package lb

import (
	"slices"
	"strings"
	"testing"
)

func TestValidateFirewall(t *testing.T) {
	tcp := Route{Name: "pg", Kind: KindTCP, ListenPort: 5432, Backends: []Backend{{Address: "db:5432"}},
		Source: SourceCustom, Firewall: &Firewall{Mode: FirewallDetect}}
	udp := Route{Name: "dns", Kind: KindUDP, ListenPort: 53, Backends: []Backend{{Address: "dns:53"}},
		Source: SourceCustom, Firewall: &Firewall{Paranoia: 2}}
	redirect := httpRoute(1, "old", "old.example.com")
	redirect.Backends = nil
	redirect.Options.Redirect = &Redirect{To: "https://new.example.com/"}
	redirect.Firewall = &Firewall{Mode: FirewallBlock}
	for name, c := range map[string]struct {
		r    Route
		want string
	}{
		"tcp":      {tcp, "a tcp route can't have a firewall"},
		"udp":      {udp, "a udp route can't have a firewall"},
		"redirect": {redirect, "redirects can't have its firewall on"},
	} {
		if err := Validate(&c.r); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	// An empty one is none: tcp takes it, and it's dropped
	tcp.Firewall = &Firewall{}
	if err := Validate(&tcp); err != nil || tcp.Firewall != nil {
		t.Errorf("empty firewall on tcp: %v, %+v", err, tcp.Firewall)
	}
	redirect.Firewall = &Firewall{Mode: FirewallOff}
	if err := Validate(&redirect); err != nil {
		t.Errorf("redirect with the firewall off: %v", err)
	}

	for _, c := range []struct {
		f      Firewall
		global bool
		want   string
	}{
		{Firewall{Mode: "monitor"}, false, `mode must be off, detect or block, not "monitor"`},
		{Firewall{}, true, "mode must be off, detect or block"},
		{Firewall{Paranoia: 5}, false, "paranoia must be 1 to 4"},
		{Firewall{BodyLimit: -1}, false, "body_limit must be 1 byte to 1 GiB"},
		{Firewall{BodyLimit: 2 << 30}, false, "body_limit must be 1 byte to 1 GiB"},
		{Firewall{OverLimit: &OverLimit{Others: "drop"}}, false, `over_limit takes pass or refuse, not "drop"`},
		{Firewall{OverLimit: &OverLimit{UploadTypes: []string{"text/plain; charset=utf-8"}}}, false, "isn't a media type"},
		{Firewall{Exclusions: []FirewallExclusion{{Rule: 0}}}, false, "needs a rule ID"},
		{Firewall{Exclusions: []FirewallExclusion{{Rule: 1, Path: "api"}}}, false, "must start with /"},
		{Firewall{Exclusions: []FirewallExclusion{{Rule: 1, Path: `/a"b`}}}, false, "must start with /"},
		{Firewall{Mode: FirewallDetect, Exclusions: []FirewallExclusion{{Rule: 1}}}, true, "exclusions are set on a route"},
	} {
		if err := ValidateFirewall(&c.f, c.global); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.f, err, c.want)
		}
	}

	f := Firewall{
		OverLimit:  &OverLimit{UploadTypes: []string{" Application/PDF", "application/pdf"}},
		Exclusions: []FirewallExclusion{{Rule: 942100}, {Rule: 942100}, {Rule: 942100, Path: "/a"}},
	}
	if err := ValidateFirewall(&f, false); err != nil {
		t.Fatal(err)
	}
	if got := f.OverLimit.UploadTypes; len(got) != 1 || got[0] != "application/pdf" {
		t.Errorf("upload types: %v", got)
	}
	if len(f.Exclusions) != 2 {
		t.Errorf("exclusions: %v", f.Exclusions)
	}
	f = Firewall{Mode: FirewallBlock, OverLimit: &OverLimit{}}
	if err := ValidateFirewall(&f, true); err != nil || f.OverLimit != nil {
		t.Errorf("empty over_limit: %v, %+v", err, f.OverLimit)
	}
	s := DefaultSettings()
	s.Firewall = Firewall{Mode: "on"}
	if err := ValidateSettings(s); err == nil || !strings.Contains(err.Error(), "firewall: mode") {
		t.Errorf("settings: %v", err)
	}
}

func TestEffectiveFirewall(t *testing.T) {
	def := Firewall{Mode: FirewallDetect, Paranoia: 2, BodyLimit: 16 << 10,
		OverLimit: &OverLimit{Others: OverLimitPass, UploadTypes: []string{"image/png"}}}
	r := httpRoute(1, "a", "a.example.com")
	got := EffectiveFirewall(r, def)
	if got.Mode != FirewallDetect || got.Paranoia != 2 || got.BodyLimit != 16<<10 ||
		got.OverLimit.Uploads != OverLimitPass || got.OverLimit.Others != OverLimitPass ||
		len(got.OverLimit.UploadTypes) != 1 {
		t.Errorf("follows the default: %+v %+v", got, got.OverLimit)
	}

	r.Firewall = &Firewall{Mode: FirewallBlock, OverLimit: &OverLimit{Uploads: OverLimitRefuse},
		Exclusions: []FirewallExclusion{{Rule: 5}}}
	got = EffectiveFirewall(r, def)
	if got.Mode != FirewallBlock || got.Paranoia != 2 || got.OverLimit.Uploads != OverLimitRefuse ||
		got.OverLimit.Others != OverLimitPass || len(got.Exclusions) != 1 {
		t.Errorf("field by field: %+v %+v", got, got.OverLimit)
	}

	// The handler's defaults under an off default with nothing set
	got = EffectiveFirewall(httpRoute(2, "b", "b.example.com"), Firewall{})
	if got.Mode != FirewallOff || got.Paranoia != 1 || got.BodyLimit != DefaultFirewallBodyLimit ||
		got.OverLimit.Uploads != OverLimitPass || got.OverLimit.Others != OverLimitRefuse {
		t.Errorf("defaults: %+v %+v", got, got.OverLimit)
	}

	sys := httpRoute(3, "docktrine", "d.example.com")
	sys.Source = SourceSystem
	if got := EffectiveFirewall(sys, def); got.Mode != FirewallOff {
		t.Errorf("system route: %s", got.Mode)
	}
	sys.Firewall = &Firewall{Mode: FirewallDetect}
	if got := EffectiveFirewall(sys, def); got.Mode != FirewallDetect {
		t.Errorf("system route turned on: %s", got.Mode)
	}
	tcp := Route{Kind: KindTCP}
	if got := EffectiveFirewall(tcp, def); got.Mode != FirewallOff {
		t.Errorf("tcp: %s", got.Mode)
	}
}

func TestSuggestBodyLimit(t *testing.T) {
	const gib = 1 << 30
	for _, c := range []struct {
		cpus   int
		memory int64
		want   int64
		reason string
	}{
		{1, 2 * gib, 16 << 10, "2 GiB, 1 CPU: 16 KiB. A body of text at the limit costs about 49 ms of CPU to inspect"},
		{2, 4 * gib, 32 << 10, "4 GiB, 2 CPUs: 32 KiB."},
		{4, 8 * gib, 64 << 10, ""},
		{8, 16 * gib, 128 << 10, ""},
		{64, 256 * gib, 1 << 20, ""},
		// Memory binds: 64 in flight at 5x within a tenth of 128 MiB
		{4, 128 << 20, 32 << 10, "stay within a tenth of the memory"},
		{2, 128 << 20, 32 << 10, ""},
		{1, 32 << 20, 8 << 10, ""},
	} {
		s := SuggestBodyLimit(c.cpus, c.memory)
		if s.Bytes != c.want || !strings.Contains(s.Reason, c.reason) {
			t.Errorf("%d CPUs, %d bytes: %d (%s), want %d (%s)", c.cpus, c.memory, s.Bytes, s.Reason, c.want, c.reason)
		}
	}
}

func TestPatchesOff(t *testing.T) {
	f := &Firewall{PatchesOff: []string{"vp-0002", "VP-0001", "VP-0002"}}
	if err := ValidateFirewall(f, false); err != nil || !slices.Equal(f.PatchesOff, []string{"VP-0001", "VP-0002"}) {
		t.Errorf("%v %v", err, f.PatchesOff)
	}
	if err := ValidateFirewall(&Firewall{PatchesOff: []string{"VP-9999"}}, false); err == nil {
		t.Error("unknown patch validated")
	}
	if err := ValidateFirewall(&Firewall{Mode: FirewallDetect, PatchesOff: []string{"VP-0001"}}, true); err == nil {
		t.Error("patches_off on the default validated")
	}
	if (&Firewall{PatchesOff: []string{"VP-0001"}}).IsZero() {
		t.Error("IsZero with a patch off")
	}
	r := Route{ID: 4, Kind: KindHTTP, Firewall: &Firewall{PatchesOff: []string{"VP-0001"}}}
	h := renderWAF(&r, Firewall{Mode: FirewallDetect}, true)
	if got, _ := h["patches_off"].([]string); !slices.Equal(got, []string{"VP-0001"}) {
		t.Errorf("rendered %v", h)
	}
	r.Firewall = nil
	if _, ok := renderWAF(&r, Firewall{Mode: FirewallDetect}, true)["patches_off"]; ok {
		t.Error("patches_off rendered with none off")
	}
}
