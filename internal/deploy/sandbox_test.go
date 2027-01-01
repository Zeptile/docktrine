package deploy

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/system"
)

func stackOf(t *testing.T, services string) map[string]any {
	t.Helper()
	doc := map[string]any{}
	if err := json.Unmarshal([]byte(`{"services":`+services+`}`), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestCheckSandboxStack(t *testing.T) {
	for _, tc := range []struct{ services, security, names, refused string }{
		{`{"web":{},"db":{}}`, `"default"`, "", ""},
		{`{"web":{},"db":{}}`, `{"sandbox":"gvisor"}`, "db web", ""},
		// Settings of its own keep the stack's sandbox
		{`{"web":{},"db":{}}`, `{"sandbox":"gvisor","services":{"db":{"user":"70"}}}`, "db web", ""},
		{`{"web":{},"db":{}}`, `{"sandbox":"gvisor","services":{"db":{"sandbox":"none"}}}`, "web", ""},
		{`{"web":{},"db":{}}`, `{"services":{"web":{"sandbox":"gvisor"}}}`, "web", ""},
		{`{"web":{"runtime":"runsc"},"db":{}}`, `"docker"`, "web", ""},
		// What the file sets that is stricter stays
		{`{"web":{"runtime":"runsc"}}`, `{"services":{"web":{"sandbox":"none"}}}`, "web", ""},
		{`{"web":{"network_mode":"none"}}`, `{"sandbox":"gvisor"}`, "web", ""},
		{`{"web":{"runtime":"kata"}}`, `{"sandbox":"gvisor"}`, "", "runtime: kata"},
		{`{"web":{"privileged":true}}`, `{"sandbox":"gvisor"}`, "", "privileged"},
		{`{"web":{"network_mode":"host"}}`, `{"sandbox":"gvisor"}`, "", "network_mode: host"},
		{`{"web":{"runtime":"runsc","pid":"host"}}`, `"default"`, "", "pid: host"},
		{`{"web":{"devices":["/dev/kvm"]}}`, `{"sandbox":"gvisor"}`, "", "devices"},
		{`{"web":{},"db":{"network_mode":"service:web"}}`, `{"services":{"web":{"sandbox":"gvisor"}}}`, "", "db uses the network of web"},
		{`{"web":{},"db":{"network_mode":"service:web"}}`, `{"sandbox":"gvisor"}`, "", "network_mode: service:web"},
		{`{"web":{},"db":{"network_mode":"service:web"}}`, `"default"`, "", ""},
	} {
		var s manifest.Security
		if err := json.Unmarshal([]byte(tc.security), &s); err != nil {
			t.Fatal(err)
		}
		names, err := checkSandboxStack(stackOf(t, tc.services), s)
		if tc.refused != "" {
			if err == nil || !strings.Contains(err.Error(), tc.refused) {
				t.Errorf("%s with %s: %v, want %q", tc.services, tc.security, err, tc.refused)
			}
			continue
		}
		if err != nil || strings.Join(names, " ") != tc.names {
			t.Errorf("%s with %s: %v %v, want %q", tc.services, tc.security, names, err, tc.names)
		}
	}
}

func TestSecureStackSandbox(t *testing.T) {
	doc := stackOf(t, `{"web":{"networks":{"default":null},"volumes":[{"type":"volume","source":"data","target":"/data"}]},
		"own":{"volumes":[{"type":"bind","source":"/x","target":"/etc/resolv.conf"}]},
		"off":{"network_mode":"none"},"db":{}}`)
	tg := target{resolver: "10.89.0.62", spec: &manifest.Spec{App: "shop", Environment: "prod",
		Security: &manifest.Security{Sandbox: "gvisor", Services: map[string]manifest.Security{"db": {Sandbox: "none"}}}}}
	if err := tg.secureStack(doc, nil, quiet{}); err != nil {
		t.Fatal(err)
	}
	services := doc["services"].(map[string]any)
	service := func(name string) map[string]any { return services[name].(map[string]any) }
	for name, want := range map[string]any{"web": "runsc", "own": "runsc", "off": "runsc", "db": nil} {
		if got := service(name)["runtime"]; got != want {
			t.Errorf("%s: runtime %v, want %v", name, got, want)
		}
	}
	web, _ := json.Marshal(map[string]any{"n": service("web")["networks"], "v": service("web")["volumes"]})
	if want := `{"n":{"default":null,"docktrine-shop-prod":{"gw_priority":1}},"v":[{"source":"data","target":"/data","type":"volume"},` +
		`{"read_only":true,"source":"docktrine-resolver","target":"/etc/resolv.conf","type":"volume","volume":{"nocopy":true,"subpath":"10.89.0.62.conf"}}]}`; string(web) != want {
		t.Errorf("web: %s", web)
	}
	if n := len(list(service("own")["volumes"])); n != 1 {
		t.Errorf("a resolv.conf of its own is replaced: %d volumes", n)
	}
	if service("off")["networks"] != nil || service("db")["volumes"] != nil {
		t.Errorf("off: %v, db: %v", service("off"), service("db"))
	}
	if v, _ := json.Marshal(doc["volumes"]); string(v) != `{"docktrine-resolver":{"external":true,"name":"docktrine-resolver"}}` {
		t.Errorf("volumes: %s", v)
	}
}

func TestRuntimeHostAccess(t *testing.T) {
	none := owned{volume: func(string) bool { return true }, network: func(string) bool { return true }}
	for runtime, want := range map[string]int{`"runsc"`: 0, `null`: 0, `""`: 0, `"runc"`: 1, `"runsc-host"`: 1, `["runsc"]`: 1} {
		if r := composeHostAccess(stackOf(t, `{"web":{"runtime":`+runtime+`}}`), "", none); len(r) != want {
			t.Errorf("runtime: %s: %v", runtime, r)
		}
	}
}

func TestSandboxMissing(t *testing.T) {
	with := system.Info{Runtimes: map[string]system.RuntimeWithStatus{"runc": {}, "runsc": {}}}
	if why := sandboxMissing(with, "1.52"); why != "" {
		t.Error(why)
	}
	if why := sandboxMissing(with, "1.44"); !strings.Contains(why, "older than 26") {
		t.Error(why)
	}
	if why := sandboxMissing(system.Info{}, "1.52"); !strings.Contains(why, "--with-gvisor") {
		t.Error(why)
	}
	if why := sandboxMissing(system.Info{OperatingSystem: "NixOS 26.11 (Zokor)"}, "1.52"); !strings.Contains(why, "gvisor.enable = true") {
		t.Error(why)
	}
}

func TestResolverAddresses(t *testing.T) {
	for subnet, want := range map[string]string{
		"10.89.0.64/26": "10.89.0.126 10.89.0.125 10.89.0.124 10.89.0.123",
		"172.18.0.0/16": "172.18.255.254 172.18.255.253 172.18.255.252 172.18.255.251",
		"10.0.0.0/30":   "", "fd00::/64": "",
	} {
		n := network.Inspect{IPAM: network.IPAM{Config: []network.IPAMConfig{{Subnet: subnet}}}}
		got, err := resolverAddresses(n)
		if strings.Join(got, " ") != want || (err != nil) != (want == "") {
			t.Errorf("%s: %v %v", subnet, got, err)
		}
	}
}

func TestSandboxFailed(t *testing.T) {
	cause := errors.New("container exited with code 1")
	err := sandboxFailed(cause)
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), "code 1. It runs in gVisor") {
		t.Error(err)
	}
	if err := sandboxFailed(cause, "db", "web"); !strings.Contains(err.Error(), "db, web run in gVisor") {
		t.Error(err)
	}
}

func TestScheduleSandbox(t *testing.T) {
	d, db := schedulerFixture(t)
	asked := map[string]int{}
	ask := askSandbox
	t.Cleanup(func() { askSandbox = ask })
	askSandbox = func(s *database.Server) string {
		asked[s.Name]++
		if s.Name == "n1" {
			return "no gVisor"
		}
		return ""
	}
	spec := &manifest.Spec{App: "web", Environment: "prod", Image: "web:1", Replicas: 2}
	if s, err := d.schedule(spec, nil, nil); err != nil || servers(s) != "n1,n2" || len(asked) != 0 {
		t.Fatalf("without a sandbox: %v %v, asked %v", s, err, asked)
	}
	spec.Security = &manifest.Security{Sandbox: "gvisor"}
	for range 2 {
		s, err := d.schedule(spec, nil, nil)
		if err != nil || servers(s) != "n2,n3" || s.Skipped["n1"] != "no gVisor" {
			t.Fatalf("%v %v", s, err)
		}
	}
	if asked["n1"] != 1 {
		t.Errorf("asked %v, want each once a minute", asked)
	}
	spec.Nodes = []string{"n1", "n2"}
	if _, err := d.schedule(spec, nil, nil); err == nil || !strings.Contains(err.Error(), "n1 can't take a replica: no gVisor") {
		t.Errorf("pinned: %v", err)
	}
	spec.Nodes = nil
	// Those that run stay where they are, so one on n1 is in the way
	existing := []database.Replica{{Ordinal: 1, Server: "n1", State: database.ReplicaRunning}, {Ordinal: 2, Server: "n2", State: database.ReplicaRunning}}
	if _, err := d.schedule(spec, existing, nil); err == nil || !strings.Contains(err.Error(), "replica 1 runs on n1") {
		t.Errorf("running without: %v", err)
	}
	// A compose file's own word for it
	spec = &manifest.Spec{App: "web", Environment: "prod", Compose: "services: {web: {image: 'web:1', runtime: runsc}}", Replicas: 2}
	if s, err := d.schedule(spec, nil, nil); err != nil || servers(s) != "n2,n3" {
		t.Errorf("compose: %v %v", s, err)
	}
	_ = db
}
