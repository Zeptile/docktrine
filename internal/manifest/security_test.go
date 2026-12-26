package manifest

import (
	"encoding/json"
	"strings"
	"testing"
)

func parseSecurity(t *testing.T, source, block string) (*Security, error) {
	t.Helper()
	m, err := Parse([]byte("app: shop\n" + source + "\nenvironments:\n  prod:\n    node: n1\n    volumes: [data:/data]\n" + block))
	if err != nil {
		return nil, err
	}
	return m.Environments["prod"].Security, nil
}

func TestSecurityParses(t *testing.T) {
	for block, want := range map[string]string{
		"":                             "",
		"    security: strict\n":       "strict",
		"    security: docker\n":       "docker",
		"    security: {pids: 4096}\n": "default, 4096 processes",
		"    security: {profile: strict, user: 101, writable: [/run, /var/cache/nginx]}\n": "strict, as user 101, writable /run /var/cache/nginx",
		"    security: {profile: strict, user: root, cap_add: [cap_chown, SETUID]}\n":      "strict, as user root, with CHOWN SETUID",
		"    security: {sandbox: gvisor}\n":                                                "default, in gVisor",
		"    security: {cap_add: [NET_RAW]}\n":                                             "default, with NET_RAW",
	} {
		s, err := parseSecurity(t, "image: nginx", block)
		if err != nil {
			t.Errorf("%q: %v", block, err)
			continue
		}
		got := ""
		if s != nil {
			got = s.Describe()
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", block, got, want)
		}
	}
}

func TestSecurityRefuses(t *testing.T) {
	for block, want := range map[string]string{
		"security: none":                                          "docker, default or strict",
		"security: {profile: strict, usr: x}":                     `no "usr"`,
		"security: {profile: strict, sandbox: runsc}":             "gvisor or none",
		"security: {cap_add: [SYS_ADMIN]}":                        "SYS_ADMIN",
		"security: {cap_add: [ALL]}":                              "ALL",
		"security: {profile: docker, cap_add: [CHOWN]}":           "does nothing",
		"security: {profile: strict, user: 101, cap_add: [KILL]}": "only works for root",
		"security: {writable: [/run]}":                            "strict profile",
		"security: {profile: strict, writable: [run]}":            "full path",
		"security: {profile: strict, writable: [/]}":              "full path",
		"security: {profile: strict, writable: [/a/../proc]}":     "full path",
		"security: {profile: strict, writable: ['/run:exec']}":    "full path",
		"security: {profile: strict, writable: [/proc/sys]}":      "can't be changed",
		"security: {profile: strict, writable: [/run, /run]}":     "twice",
		"security: {profile: strict, writable: [/data]}":          "is a volume",
		"security: {pids: -1}":                                    "security.pids",
		"security: {user: 'a b'}":                                 "security.user",
	} {
		if _, err := parseSecurity(t, "image: nginx", "    "+block+"\n"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", block, err, want)
		}
	}
	if _, err := parseSecurity(t, "image: nginx", "    security: {services: {db: docker}}\n"); err == nil || !strings.Contains(err.Error(), "compose apps") {
		t.Errorf("services of an image: %v", err)
	}
}

func TestStackSecurity(t *testing.T) {
	for block, want := range map[string]string{
		"security: strict":                       "strict",
		"security: {services: {worker: docker}}": "default; worker: docker",
		// A profile left out is the stack's; the rest isn't
		"security: {profile: strict, user: 5, services: {db: {user: 70, writable: [/run]}, api: {}}}": "strict, as user 5; api: strict; db: strict, as user 70, writable /run",
	} {
		s, err := parseSecurity(t, "compose: c.yml", "    "+block+"\n")
		if err != nil || s.Describe() != want {
			t.Errorf("%s: %v %v", block, s, err)
		}
	}
	for block, want := range map[string]string{
		"security: {services: {db: none}}":                    "security.services.db",
		"security: {services: {db: {usr: 5}}}":                `no "usr"`,
		"security: {services: {db: {writable: [/run]}}}":      "strict profile",
		"security: {services: {db: {cap_add: [SYS_ADMIN]}}}":  "SYS_ADMIN",
		"security: {services: {db: {services: {x: docker}}}}": "of its own",
	} {
		if _, err := parseSecurity(t, "compose: c.yml", "    "+block+"\n"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", block, err, want)
		}
	}
	var s Spec
	in := `{"security":{"profile":"strict","services":{"db":"docker"}}}`
	if err := json.Unmarshal([]byte(in), &s); err != nil {
		t.Fatal(err)
	}
	if out, _ := json.Marshal(s.Security); string(out) != `{"profile":"strict","services":{"db":{"profile":"docker"}}}` {
		t.Errorf("%s", out)
	}
}

func TestSecurityJSON(t *testing.T) {
	for in, want := range map[string]string{
		`{"security":"strict"}`:                           `{"profile":"strict"}`,
		`{"security":{"profile":"strict","user":"1000"}}`: `{"profile":"strict","user":"1000"}`,
	} {
		var s Spec
		if err := json.Unmarshal([]byte(in), &s); err != nil {
			t.Fatal(err)
		}
		if out, _ := json.Marshal(s.Security); string(out) != want {
			t.Errorf("%s: %s", in, out)
		}
	}
}

func TestIsRootUser(t *testing.T) {
	for user, want := range map[string]bool{"": true, "root": true, "0": true, "00": true, "0:0": true, "root:app": true,
		"1000": false, "nginx": false, "101:0": false} {
		if IsRootUser(user) != want {
			t.Errorf("%q: %v", user, !want)
		}
	}
}
