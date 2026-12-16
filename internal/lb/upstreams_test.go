package lb

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// dynamicRoutes are replicated routes: their backends go to the module, not
// the config.
func dynamicRoutes() []Route {
	web := httpRoute(21, "web", "web.example.com")
	web.Backends = []Backend{{Address: "10.13.0.2:8080"}, {Address: "10.13.0.3:8080", Weight: 2}}
	web.Options.Health = &Health{Path: "/healthz", Interval: Duration(time.Second)}
	web.Options.MaxRequests = 50
	web.Dynamic = true

	sticky := httpRoute(22, "sticky", "sticky.example.com")
	sticky.Backends = []Backend{{Address: "10.13.0.2:8081"}, {Address: "10.13.0.3:8081"}}
	sticky.Options.Health = &Health{Path: "/"}
	sticky.Options.Sticky = StickyCookie
	sticky.Dynamic = true
	return []Route{web, sticky}
}

func TestRenderDynamic(t *testing.T) {
	routes := dynamicRoutes()
	for i := range routes {
		if err := Validate(&routes[i]); err != nil {
			t.Fatalf("route %q: %v", routes[i].Name, err)
		}
	}
	got, err := Render(routes, nil, DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	golden := filepath.Join("testdata", "dynamic.golden.json")
	if *update {
		if err := os.WriteFile(golden, got, 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/lb -run TestRenderDynamic -update)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("config differs from %s; if the change is meant, run with -update and review the diff", golden)
	}
	s := string(got)
	// The config holds neither backends nor the module's active checks
	for _, no := range []string{"10.13.0", `"active"`, `"upstreams"`, `"weighted_round_robin"`} {
		if strings.Contains(s, no) {
			t.Errorf("dynamic config contains %s", no)
		}
	}
	for _, yes := range []string{`"source": "docktrine"`, `"route": "21"`, `"all_backends": true`, `"passive"`} {
		if !strings.Contains(s, yes) {
			t.Errorf("dynamic config lacks %s", yes)
		}
	}
	// Changing a dynamic route's backends doesn't change its config
	routes[0].Backends = routes[0].Backends[:1]
	again, _ := Render(routes, nil, DefaultSettings())
	if !bytes.Equal(got, again) {
		t.Error("removing a backend changed the config")
	}
}

func TestUpstreamLists(t *testing.T) {
	routes := dynamicRoutes()
	static := httpRoute(23, "static", "static.example.com")
	disabled := dynamicRoutes()[0]
	disabled.ID, disabled.Enabled = 24, false
	routes = append(routes, static, disabled)

	lists := DynamicLists(routes, map[string]bool{"10.13.0.2:8080": true})
	if len(lists) != 2 || lists["23"].Hash != "" || lists["24"].Hash != "" {
		t.Fatalf("lists for %v", SortedRouteIDs(lists))
	}
	web := lists["21"]
	data, _ := json.Marshal(web)
	want := `{"hash":"` + web.Hash + `","backends":[{"address":"10.13.0.2:8080","draining":true},{"address":"10.13.0.3:8080","weight":2}],"health":{"path":"/healthz","interval":"1s"},"max_requests":50}`
	if string(data) != want {
		t.Errorf("list:\n%s\nwant\n%s", data, want)
	}
	// The hash follows the backends, their draining and the checks
	undrained := DynamicLists(routes, nil)["21"]
	if undrained.Hash == web.Hash || undrained.Hash != DynamicLists(routes, nil)["21"].Hash {
		t.Error("hash doesn't follow draining, or isn't stable")
	}
	routes[0].Options.Health.Path = "/up"
	if DynamicLists(routes, nil)["21"].Hash == undrained.Hash {
		t.Error("hash doesn't follow the health path")
	}
}
