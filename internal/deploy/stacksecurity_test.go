package deploy

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/manifest"
)

type logLines []string

func (l *logLines) Printf(format string, args ...any) { *l = append(*l, fmt.Sprintf(format, args...)) }

func TestSecureService(t *testing.T) {
	const nnp = `"security_opt":["no-new-privileges:true"]`
	def, strict := manifest.Security{Profile: "default"}, manifest.Security{Profile: "strict"}
	for _, c := range []struct {
		name           string
		s              manifest.Security
		named          bool
		in, want       string
		looser, unused string
	}{
		{name: "docker changes nothing", s: manifest.Security{Profile: "docker"}, in: `{"cap_add":["net_raw"],"privileged":true}`, want: `{"cap_add":["net_raw"],"privileged":true}`},
		{name: "default", s: def, in: `{}`, want: `{"cap_drop":["NET_RAW"],"pids_limit":2048,` + nnp + `}`},
		{name: "strict", s: strict, in: `{}`, want: `{"cap_drop":["ALL"],"pids_limit":1024,"read_only":true,` + nnp + `,"tmpfs":["/tmp:mode=1777"]}`},

		// Processes, in the two places compose has for them
		{name: "limits without pids", s: def, in: `{"cap_drop":["ALL"],"deploy":{"resources":{"limits":{"memory":"64"}}}}`,
			want: `{"cap_drop":["ALL"],"pids_limit":2048,"deploy":{"resources":{"limits":{"memory":"64","pids":2048}}},` + nnp + `}`},
		{name: "stricter pids stay", s: def, in: `{"cap_drop":["ALL"],"deploy":{"resources":{"limits":{"pids":50}}}}`,
			want: `{"cap_drop":["ALL"],"deploy":{"resources":{"limits":{"pids":50}}},` + nnp + `}`},
		{name: "looser pids", s: def, in: `{"cap_drop":["ALL"],"pids_limit":5000}`, want: `{"cap_drop":["ALL"],"pids_limit":5000,` + nnp + `}`, looser: "may have 5000 processes"},
		{name: "unlimited pids", s: def, in: `{"cap_drop":["ALL"],"pids_limit":-1}`, want: `{"cap_drop":["ALL"],"pids_limit":-1,` + nnp + `}`, looser: "has no limit on processes"},
		{name: "pids of the profile's own lower both", s: manifest.Security{Profile: "docker", Pids: 9}, in: `{"pids_limit":-1,"deploy":{"resources":{"limits":{"pids":-1}}}}`,
			want: `{"pids_limit":9,"deploy":{"resources":{"limits":{"pids":9}}}}`},
		{name: "and don't raise", s: manifest.Security{Profile: "docker", Pids: 900}, in: `{"pids_limit":5}`, want: `{"pids_limit":5}`},

		// Capabilities
		{name: "NET_RAW added by the file", s: def, in: `{"cap_add":["CAP_NET_RAW"],"pids_limit":1}`, want: `{"cap_add":["CAP_NET_RAW"],"pids_limit":1,` + nnp + `}`, looser: "adds NET_RAW"},
		{name: "NET_RAW given back", s: manifest.Security{Profile: "default", CapAdd: []string{"net_raw"}}, in: `{"pids_limit":1}`, want: `{"pids_limit":1,` + nnp + `}`},
		{name: "NET_RAW dropped by the file", s: manifest.Security{Profile: "default", CapAdd: []string{"net_raw"}}, in: `{"cap_drop":["NET_RAW"],"pids_limit":1}`, want: `{"cap_drop":["NET_RAW"],"pids_limit":1,` + nnp + `}`, unused: "NET_RAW"},
		{name: "drops add up", s: def, in: `{"cap_drop":["cap_mknod"],"cap_add":["CHOWN","SYS_TIME"],"pids_limit":1}`, want: `{"cap_drop":["MKNOD","NET_RAW"],"cap_add":["CHOWN","SYS_TIME"],"pids_limit":1,` + nnp + `}`, looser: "adds SYS_TIME"},
		{name: "strict, dropped and added", s: manifest.Security{Profile: "strict", CapAdd: []string{"CHOWN", "KILL"}}, in: `{"cap_drop":["KILL","setuid"],"cap_add":["SETUID"],"pids_limit":1}`,
			want: `{"cap_drop":["ALL"],"cap_add":["SETUID","CHOWN"],"pids_limit":1,"read_only":true,` + nnp + `,"tmpfs":["/tmp:mode=1777"]}`, looser: "adds SETUID", unused: "KILL"},
		{name: "every capability but one", s: strict, in: `{"cap_drop":["SYS_ADMIN"],"cap_add":["ALL"],"pids_limit":1}`,
			want: `{"cap_drop":["SYS_ADMIN"],"cap_add":["ALL"],"pids_limit":1,"read_only":true,` + nnp + `,"tmpfs":["/tmp:mode=1777"]}`, looser: "adds ALL"},
		{name: "privileged", s: def, in: `{"privileged":true,"pids_limit":1}`, want: `{"privileged":true,"pids_limit":1,` + nnp + `}`, looser: "is privileged"},

		// Security options
		{name: "others stay", s: def, in: `{"cap_drop":["ALL"],"pids_limit":1,"security_opt":["label=disable"]}`, want: `{"cap_drop":["ALL"],"pids_limit":1,"security_opt":["label=disable","no-new-privileges:true"]}`},
		{name: "already on", s: def, in: `{"cap_drop":["ALL"],"pids_limit":1,"security_opt":["no-new-privileges"]}`, want: `{"cap_drop":["ALL"],"pids_limit":1,"security_opt":["no-new-privileges"]}`},
		{name: "off", s: def, in: `{"cap_drop":["ALL"],"pids_limit":1,"security_opt":["no-new-privileges=false"]}`, want: `{"cap_drop":["ALL"],"pids_limit":1,"security_opt":["no-new-privileges=false"]}`, looser: "allows new privileges"},

		// What's mounted already isn't hidden
		{name: "mounts", s: manifest.Security{Profile: "strict", Writable: []string{"/run", "/data", "/cache"}}, in: `{"pids_limit":1,"tmpfs":["/run/:size=1m"],"volumes":[{"type":"volume","target":"/data"},{"type":"bind","target":"/tmp"}]}`,
			want: `{"cap_drop":["ALL"],"pids_limit":1,"read_only":true,` + nnp + `,"tmpfs":["/run/:size=1m","/cache:mode=1777"],"volumes":[{"type":"volume","target":"/data"},{"type":"bind","target":"/tmp"}]}`},

		{name: "one user for all", s: manifest.Security{Profile: "docker", User: "5"}, in: `{"user":"70"}`, want: `{"user":"70"}`},
		{name: "where there's none", s: manifest.Security{Profile: "docker", User: "5"}, in: `{}`, want: `{"user":"5"}`},
		{name: "this service's user", s: manifest.Security{Profile: "docker", User: "5"}, named: true, in: `{"user":"70"}`, want: `{"user":"5"}`},
	} {
		var svc, got, want map[string]any
		if err := json.Unmarshal([]byte(c.in), &svc); err != nil {
			t.Fatal(err)
		}
		looser, unused := secureService(svc, c.s, c.named)
		out, _ := json.Marshal(svc)
		json.Unmarshal(out, &got)
		if err := json.Unmarshal([]byte(c.want), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %s\nwant %s", c.name, out, c.want)
		}
		if l, u := strings.Join(looser, ", "), strings.Join(unused, " "); l != c.looser || u != c.unused {
			t.Errorf("%s: looser %q, unused %q", c.name, l, u)
		}
	}
}

func TestSecureStack(t *testing.T) {
	doc := func() map[string]any {
		return map[string]any{
			"services": map[string]any{"web": map[string]any{"configs": []any{map[string]any{"source": "site"}}}, "worker": map[string]any{}},
			"configs":  map[string]any{"site": map[string]any{"content": "x"}},
		}
	}
	written := map[string]any{"web": nil, "worker": nil, "debug": map[string]any{"profiles": []any{"debug"}}}
	run := func(s *manifest.Security) (map[string]any, string, error) {
		d, log := doc(), logLines{}
		err := target{spec: &manifest.Spec{Security: s}}.secureStack(d, written, &log)
		return d["services"].(map[string]any), strings.Join(log, "\n"), err
	}
	for _, s := range []*manifest.Security{nil, {Profile: "docker"}} {
		if got, _, err := run(s); err != nil || !reflect.DeepEqual(got, doc()["services"]) {
			t.Errorf("%v: %v %v", s, got, err)
		}
	}
	got, log, err := run(&manifest.Security{Profile: "strict", Services: map[string]manifest.Security{"web": {Profile: "docker"}, "debug": {}}})
	if err != nil {
		t.Fatal(err)
	}
	if web, worker := got["web"].(map[string]any), got["worker"].(map[string]any); web["read_only"] != nil || worker["read_only"] != true {
		t.Errorf("web %v, worker %v", web, worker)
	}
	if !strings.Contains(log, "strict; debug: strict; web: docker") {
		t.Error(log)
	}
	if _, _, err := run(&manifest.Security{Profile: "strict"}); err == nil || !strings.Contains(err.Error(), "config site") {
		t.Errorf("an inline config under strict: %v", err)
	}
	if _, _, err := run(&manifest.Security{Services: map[string]manifest.Security{"wrker": {}}}); err == nil || !strings.Contains(err.Error(), `"wrker" is not a service`) {
		t.Errorf("a service that isn't there: %v", err)
	}
}

// What a file does to harden itself needs no permission.
func TestHardeningIsNoHostAccess(t *testing.T) {
	all := func(string) bool { return true }
	for svc, want := range map[string]bool{
		`{"cap_drop":["ALL"],"cap_add":["CHOWN","cap_net_bind_service"],"security_opt":["no-new-privileges:true"]}`: false,
		`{"security_opt":["no-new-privileges"]}`:                           false,
		`{"security_opt":["no-new-privileges:false"]}`:                     true,
		`{"security_opt":["no-new-privileges:true","seccomp:unconfined"]}`: true,
		`{"security_opt":["no-new-privileges-x"]}`:                         true,
		`{"cap_add":["CHOWN","NET_ADMIN"]}`:                                true,
		`{"cap_add":["ALL"]}`:                                              true,
	} {
		var s map[string]any
		if err := json.Unmarshal([]byte(svc), &s); err != nil {
			t.Fatal(err)
		}
		r := composeHostAccess(map[string]any{"services": map[string]any{"a": s}}, "", owned{volume: all, network: all})
		if len(r) > 0 != want {
			t.Errorf("%s: %v", svc, r)
		}
	}
}

// Compose accepts what comes out, from a file that uses extends and include,
// whose services an override wouldn't reach.
func TestSecureStackThroughCompose(t *testing.T) {
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("docker compose is not installed")
	}
	root := t.TempDir()
	write := func(name, data string) string {
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("other.yml", "services:\n  db: {image: busybox, cap_add: [NET_RAW]}\n")
	file := write("compose.yml", `
include: [other.yml]
services:
  base: {image: busybox, cap_drop: [NET_RAW], deploy: {resources: {limits: {memory: 64M}}}}
  web: {extends: base, cap_add: [NET_RAW, CHOWN]}
`)
	tgt := target{spec: &manifest.Spec{Security: &manifest.Security{Profile: "strict", User: "5"}}}
	args := []string{"compose", "-p", "x", "-f", file}
	out, err := resolveStack(context.Background(), os.Environ(), args, root, root, func(doc map[string]any) error {
		return tgt.secureStack(doc, nil, quiet{})
	})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := composeConfig(context.Background(), os.Environ(), []string{"compose", "-p", "x", "-f", write("resolved.json", string(out))})
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range doc["services"].(map[string]any) {
		svc := s.(map[string]any)
		if fmt.Sprintf("%v %v %v %v %v", svc["cap_drop"], svc["pids_limit"], svc["read_only"], svc["user"], svc["tmpfs"]) != "[ALL] 1024 true 5 [/tmp:mode=1777]" {
			t.Errorf("%s: %v", name, svc)
		}
	}
}
