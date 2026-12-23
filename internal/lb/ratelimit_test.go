package lb

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestValidateRateLimits(t *testing.T) {
	r := httpRoute(1, "r", "a.example.com")
	r.Options.RateLimits = []RateLimit{{Path: "/login/", Methods: []string{"put", "POST"}, Requests: 10, Per: Duration(time.Minute), Mode: FirewallBlock},
		{Path: "/", Requests: 100, Per: Duration(time.Second), Mode: FirewallDetect}}
	if err := Validate(&r); err != nil {
		t.Fatal(err)
	}
	if l := r.Options.RateLimits; l[0].Path != "/login" || !reflect.DeepEqual(l[0].Methods, []string{"POST", "PUT"}) || l[1].Path != "" {
		t.Errorf("normalised: %+v", l)
	}
	ok := RateLimit{Path: "/login", Requests: 10, Per: Duration(time.Minute), Mode: FirewallBlock}
	with := func(f func(*RateLimit)) []RateLimit { l := ok; f(&l); return []RateLimit{l} }
	for name, limits := range map[string][]RateLimit{
		"no mode":      with(func(l *RateLimit) { l.Mode = "" }),
		"unknown mode": with(func(l *RateLimit) { l.Mode = "log" }),
		"no requests":  with(func(l *RateLimit) { l.Requests = 0 }),
		"too many":     with(func(l *RateLimit) { l.Requests = 1_000_001 }),
		"no time":      with(func(l *RateLimit) { l.Per = 0 }),
		"too short":    with(func(l *RateLimit) { l.Per = Duration(time.Millisecond) }),
		"too long":     with(func(l *RateLimit) { l.Per = Duration(25 * time.Hour) }),
		"path":         with(func(l *RateLimit) { l.Path = "login" }),
		"wildcard":     with(func(l *RateLimit) { l.Path = "/login*" }),
		"method":       with(func(l *RateLimit) { l.Methods = []string{"P T"} }),
		"twice":        {ok, ok},
		"21":           make([]RateLimit, 21),
	} {
		r := httpRoute(1, "r", "a.example.com")
		r.Options.RateLimits = limits
		if err := Validate(&r); err == nil {
			t.Errorf("%s: should be refused", name)
		}
	}
	tcp := Route{ID: 1, Name: "db", Kind: KindTCP, ListenPort: 5432, Backends: []Backend{{Address: "10.0.0.2:5432"}},
		Source: SourceCustom, Enabled: true, Options: Options{RateLimits: []RateLimit{ok}}}
	if err := Validate(&tcp); err == nil {
		t.Error("a tcp route took a rate limit")
	}
}

func TestParseTrustedProxies(t *testing.T) {
	got, err := ParseTrustedProxies([]string{" 203.0.113.7 ", "2001:db8::/32", "", "10.1.2.3/8", "10.0.0.0/8"})
	if want := []string{"10.0.0.0/8", "203.0.113.7/32", "2001:db8::/32"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v %v", got, err)
	}
	for _, s := range []string{"0.0.0.0/0", "::/0", "128.0.0.0/1", "proxy.example.com", "10.0.0.0/33", "::ffff:10.0.0.0/104", "fe80::1%eth0"} {
		if got, err := ParseTrustedProxies([]string{s}); err == nil {
			t.Errorf("%s was accepted as %v", s, got)
		}
	}
}

func TestRenderRateLimits(t *testing.T) {
	r := httpRoute(3, "shop", "shop.example.com")
	r.Backends = []Backend{{Address: "app:80"}}
	r.Options.BasicAuth = []BasicAuthUser{{Username: "me", PasswordHash: secretHash}}
	r.Options.DenyIPs = []string{"198.51.100.0/24"}
	limits := []RateLimit{{Path: "/login", Methods: []string{"POST"}, Requests: 10, Per: Duration(time.Minute), Mode: FirewallBlock},
		{Requests: 5, Per: Duration(time.Second), Mode: FirewallOff}}
	r.Options.RateLimits = limits
	s := withFirewall(DefaultSettings(), Firewall{Mode: FirewallDetect})
	render := func() string {
		t.Helper()
		b, err := Render([]Route{r}, nil, s)
		if err != nil {
			t.Fatal(err)
		}
		var c any
		if err := json.Unmarshal(b, &c); err != nil {
			t.Fatal(err)
		}
		b, _ = json.Marshal(c)
		return string(b)
	}
	// An image without them gets none, and nothing else changes with none
	old := render()
	if strings.Contains(old, RateLimitHandler) || strings.Contains(old, "client_ip") || strings.Contains(old, "trusted_proxies") {
		t.Errorf("rendered for an old image: %s", old)
	}
	s.RateLimits = true
	got := render()
	if !strings.Contains(got, `{"handler":"docktrine_limit","limits":[{"methods":["POST"],"mode":"block","path":"/login","per":"1m0s","requests":10}],"route":"3"}`) {
		t.Errorf("limits: %s", got)
	}
	if limit := strings.Index(got, RateLimitHandler); limit > strings.Index(got, `"authentication"`) || limit > strings.Index(got, WAFHandler) {
		t.Error("the limits aren't ahead of basic auth and the firewall")
	}
	for _, l := range [][]RateLimit{nil, limits[1:]} {
		if r.Options.RateLimits = l; render() != old {
			t.Errorf("limits %v change the config", l)
		}
	}
	s.TrustedProxies = []string{"203.0.113.0/24"}
	got = render()
	if strings.Count(got, `"trusted_proxies":{"ranges":["203.0.113.0/24"],"source":"static"},"trusted_proxies_strict":1`) != 2 {
		t.Errorf("trusted proxies on both servers: %s", got)
	}
	if strings.Contains(got, "remote_ip") || !strings.Contains(got, `"client_ip":{"ranges":["198.51.100.0/24"]}`) ||
		!strings.Contains(got, `"X-Real-Ip":["{http.vars.client_ip}"]`) {
		t.Errorf("the visitor's address: %s", got)
	}
}

func TestRateLimitPreset(t *testing.T) {
	got, err := ValidateRateLimits([]RateLimit{{Preset: PresetSignIn},
		{Preset: PresetSignIn, Path: "/api/auth/", Methods: []string{"put"}, Requests: 5, Per: Duration(time.Hour), Mode: FirewallDetect}})
	want := []RateLimit{{Path: "/login", Methods: []string{"POST"}, Requests: 10, Per: Duration(time.Minute), Mode: FirewallBlock},
		{Path: "/api/auth", Methods: []string{"PUT"}, Requests: 5, Per: Duration(time.Hour), Mode: FirewallDetect}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v %v", got, err)
	}
	if s := DescribeRateLimits(got); s != "POST /login: 10 in 1m, block; PUT /api/auth: 5 in 1h, detect" {
		t.Errorf("in words: %s", s)
	}
	if s := (RateLimit{Requests: 3, Per: Duration(90 * time.Second), Mode: FirewallOff}).String(); s != "every path: 3 in 1m30s, off" {
		t.Errorf("in words: %s", s)
	}
	for _, l := range []RateLimit{{Preset: "login"}, {Preset: PresetSignIn, Path: "login"}, {Preset: PresetSignIn, Requests: -1}, {}} {
		if _, err := ValidateRateLimits([]RateLimit{l}); err == nil {
			t.Errorf("%+v was taken", l)
		}
	}
	if _, err := ValidateRateLimits([]RateLimit{{Preset: PresetSignIn}, want[0]}); err == nil {
		t.Error("the preset twice was taken")
	}
}
