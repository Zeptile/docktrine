package deploy

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
)

func TestBackendStates(t *testing.T) {
	now := time.Now()
	yes, no := true, false
	two := []lb.Backend{{Address: "a:1"}, {Address: "b:1"}}
	checked := lb.Options{Health: &lb.Health{Path: "/up"}}
	module := func(b ...lb.UpstreamBackendStatus) *lb.GatewayState {
		return &lb.GatewayState{Upstreams: map[string]lb.UpstreamStatus{"1": {Backends: b}}}
	}
	replica := func(addr string, healthy, draining bool) lb.UpstreamBackendStatus {
		return lb.UpstreamBackendStatus{UpstreamBackend: lb.UpstreamBackend{Address: addr, Draining: draining}, Healthy: healthy, CheckedAt: &now}
	}
	proxy := func(a, b bool) *lb.GatewayState {
		return &lb.GatewayState{Proxies: map[string][]lb.ProxyBackend{"1": {{Address: "a:1", Healthy: a}, {Address: "b:1", Healthy: b}}}}
	}
	first := checked
	first.Balance = lb.BalanceFirst
	dynamic := lb.Route{ID: 1, Kind: lb.KindHTTP, Dynamic: true, Backends: two}
	static := func(o lb.Options) lb.Route { return lb.Route{ID: 1, Kind: lb.KindHTTP, Backends: two, Options: o} }
	l4 := func(kind string, o lb.Options) lb.Route {
		return lb.Route{ID: 1, Kind: kind, Backends: two, Options: o}
	}
	unchecked := replica("b:1", true, false)
	unchecked.CheckedAt = nil

	for name, c := range map[string]struct {
		route lb.Route
		state *lb.GatewayState
		// state and whether it takes traffic (?, yes, no) of each
		want string
	}{
		"replicas":                   {dynamic, module(replica("a:1", true, false), replica("b:1", false, false)), "healthy yes, unhealthy no"},
		"draining":                   {dynamic, module(replica("a:1", true, true), replica("b:1", true, false)), "draining no, healthy yes"},
		"all out, tried anyway":      {dynamic, module(replica("a:1", false, false), replica("b:1", false, false)), "unhealthy yes, unhealthy yes"},
		"not checked yet":            {dynamic, module(replica("a:1", true, false), unchecked), "healthy yes, unknown yes"},
		"not in the list yet":        {dynamic, module(replica("a:1", true, false)), "healthy yes, unknown ?"},
		"checked":                    {static(checked), proxy(true, false), "healthy yes, unhealthy no"},
		"all out, refused":           {static(checked), proxy(false, false), "unhealthy no, unhealthy no"},
		"failover":                   {static(first), proxy(true, true), "healthy yes, healthy no"},
		"failed over":                {static(first), proxy(false, true), "unhealthy no, healthy yes"},
		"nothing checks":             {static(lb.Options{}), proxy(true, true), "not_checked yes, not_checked yes"},
		"passive checks saw a death": {static(lb.Options{Balance: lb.BalanceLeastConn}), proxy(true, false), "not_checked yes, unhealthy no"},
		"not loaded":                 {static(checked), &lb.GatewayState{}, "unknown ?, unknown ?"},
		"unreachable":                {static(checked), nil, "unknown ?, unknown ?"},
		"tcp": {l4(lb.KindTCP, lb.Options{Health: &lb.Health{}}), &lb.GatewayState{L4: map[string]lb.L4Counters{
			"a:1": {Healthy: &yes}, "b:1": {Healthy: &no}}}, "healthy yes, unhealthy no"},
		"tcp, first check pending": {l4(lb.KindTCP, lb.Options{Health: &lb.Health{}}), &lb.GatewayState{}, "unknown ?, unknown ?"},
		"tcp without checks":       {l4(lb.KindTCP, lb.Options{}), &lb.GatewayState{}, "not_checked yes, not_checked yes"},
		"udp":                      {l4(lb.KindUDP, lb.Options{}), &lb.GatewayState{}, "not_checked yes, not_checked yes"},
	} {
		var got []string
		for _, b := range backendStates(&c.route, lb.LiveState{State: c.state}, false) {
			takes := "?"
			if b.TakesTraffic != nil {
				takes = map[bool]string{true: "yes", false: "no"}[*b.TakesTraffic]
			}
			got = append(got, fmt.Sprint(b.State, " ", takes))
		}
		if s := strings.Join(got, ", "); s != c.want {
			t.Errorf("%s: %s, want %s", name, s, c.want)
		}
	}
}

// Backups get traffic only once every main backend is out, whatever the
// order they're saved in: here the backup c is first.
func TestBackupStates(t *testing.T) {
	yes, no := true, false
	checked := lb.Options{Health: &lb.Health{Path: "/up"}}
	route := func(kind string, o lb.Options) lb.Route {
		return lb.Route{ID: 1, Kind: kind, Options: o,
			Backends: []lb.Backend{{Address: "c:1", Backup: true}, {Address: "a:1"}, {Address: "b:1"}}}
	}
	http := func(c, a, b bool) *lb.GatewayState {
		return &lb.GatewayState{Tiers: true, Proxies: map[string][]lb.ProxyBackend{"1": {
			{Address: "a:1", Healthy: a}, {Address: "b:1", Healthy: b}, {Address: "c:1", Healthy: c}}}}
	}
	tcp := func(c, a, b *bool) *lb.GatewayState {
		return &lb.GatewayState{Tiers: true, L4: map[string]lb.L4Counters{"a:1": {Healthy: a}, "b:1": {Healthy: b}, "c:1": {Healthy: c}}}
	}
	dial := lb.Options{Health: &lb.Health{}}
	for name, c := range map[string]struct {
		route lb.Route
		live  lb.LiveState
		// of c (the backup), a and b, then whether it's on its backups
		want string
	}{
		"all up":              {route(lb.KindHTTP, checked), lb.LiveState{State: http(true, true, true)}, "healthy no, healthy yes, healthy yes: no"},
		"one main down":       {route(lb.KindHTTP, checked), lb.LiveState{State: http(true, false, true)}, "healthy no, unhealthy no, healthy yes: no"},
		"both main down":      {route(lb.KindHTTP, checked), lb.LiveState{State: http(true, false, false)}, "healthy yes, unhealthy no, unhealthy no: yes"},
		"backup down":         {route(lb.KindHTTP, checked), lb.LiveState{State: http(false, true, true)}, "unhealthy no, healthy yes, healthy yes: no"},
		"all down":            {route(lb.KindHTTP, checked), lb.LiveState{State: http(false, false, false)}, "unhealthy no, unhealthy no, unhealthy no: no"},
		"http without health": {route(lb.KindHTTP, lb.Options{}), lb.LiveState{State: http(true, false, false)}, "not_checked yes, unhealthy no, unhealthy no: yes"},
		"tcp, all up":         {route(lb.KindTCP, dial), lb.LiveState{State: tcp(&yes, &yes, &yes)}, "healthy no, healthy yes, healthy yes: no"},
		"tcp, both main down": {route(lb.KindTCP, dial), lb.LiveState{State: tcp(&yes, &no, &no)}, "healthy yes, unhealthy no, unhealthy no: yes"},
		"tcp, one main not checked yet": {route(lb.KindTCP, dial), lb.LiveState{State: tcp(&yes, &no, nil)},
			"healthy ?, unhealthy no, unknown ?: ?"},
		"tcp, the backup not checked yet": {route(lb.KindTCP, dial), lb.LiveState{State: tcp(nil, &yes, &no)},
			"unknown no, healthy yes, unhealthy no: no"},
		"tcp without health": {route(lb.KindTCP, lb.Options{}), lb.LiveState{State: tcp(nil, nil, nil)},
			"not_checked ?, not_checked ?, not_checked ?: ?"},
		"old image": {route(lb.KindHTTP, checked), lb.LiveState{State: http(true, false, false), NoBackups: true},
			"unknown no, unhealthy no, unhealthy no: no"},
		"old image, tcp without health": {route(lb.KindTCP, lb.Options{}), lb.LiveState{State: tcp(nil, nil, nil), NoBackups: true},
			"unknown no, not_checked yes, not_checked yes: no"},
		"unreachable": {route(lb.KindHTTP, checked), lb.LiveState{}, "unknown ?, unknown ?, unknown ?: ?"},
	} {
		say := func(b *bool) string {
			if b == nil {
				return "?"
			}
			return map[bool]string{true: "yes", false: "no"}[*b]
		}
		states := backendStates(&c.route, c.live, false)
		var got []string
		for i, b := range states {
			if b.Backup != (i == 0) {
				t.Errorf("%s: %s backup: %v", name, b.Address, b.Backup)
			}
			got = append(got, b.State+" "+say(b.TakesTraffic))
		}
		if s := strings.Join(got, ", ") + ": " + say(onBackups(states)); s != c.want {
			t.Errorf("%s: %s, want %s", name, s, c.want)
		}
	}
	if on := onBackups([]BackendState{{Address: "a:1"}}); on == nil || *on {
		t.Error("a route without backups isn't on them")
	}
}

// What nobody measured is null, not 0.
func TestNotMeasured(t *testing.T) {
	http := &lb.Route{ID: 1, Kind: lb.KindHTTP}
	tcp := &lb.Route{ID: 2, Kind: lb.KindTCP}
	if v := routeTraffic(http, lb.LiveState{State: &lb.GatewayState{}}, false); v.Measured || v.Requests != nil || v.Why == "" {
		t.Errorf("not loaded: %+v", v)
	}
	live := lb.LiveState{State: &lb.GatewayState{Traffic: map[string]lb.RouteCounters{"1": {}}}}
	if v := routeTraffic(http, live, false); !v.Measured || *v.Requests != 0 || v.P95 != nil || v.Connections != nil {
		t.Errorf("quiet: %+v", v)
	}
	if v := routeTraffic(tcp, live, false); !v.Measured || *v.Connections != 0 || v.Requests != nil || v.Err5xx != nil {
		t.Errorf("tcp: %+v", v)
	}
	if v := routeTraffic(tcp, live, true); v.Measured || v.Connections != nil {
		t.Errorf("shared tcp backend: %+v", v)
	}
	tcp.Backends = []lb.Backend{{Address: "a:1"}}
	if b := backendStates(tcp, live, true)[0]; b.Requests != nil {
		t.Errorf("shared tcp backend: %+v", b)
	}
}
