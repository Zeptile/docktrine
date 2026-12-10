package deploy

import (
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/manifest"
)

func TestSpecHostAccess(t *testing.T) {
	if r := specHostAccess(&manifest.Spec{Volumes: []string{"data:/data"}}); len(r) != 0 {
		t.Errorf("named volume: %v", r)
	}
	if r := specHostAccess(&manifest.Spec{Volumes: []string{"/etc:/host-etc"}}); len(r) != 1 {
		t.Errorf("host path: %v", r)
	}
	if r := specHostAccess(&manifest.Spec{Setup: &manifest.Setup{Command: "true"}}); len(r) != 1 {
		t.Errorf("setup: %v", r)
	}
}

func TestComposeHostAccess(t *testing.T) {
	owned := func(name string) bool { return strings.HasPrefix(name, "shop-prod_") || name == "adopted-db" }
	plain := map[string]any{
		"services": map[string]any{
			"web": map[string]any{
				"image":   "nginx",
				"volumes": []any{map[string]any{"type": "volume", "source": "data"}, map[string]any{"type": "bind", "source": "/srv/stack/conf"}},
				"labels":  map[string]any{"com.example": "x"},
			},
		},
		"volumes": map[string]any{"data": map[string]any{"name": "shop-prod_data"}, "db": map[string]any{"name": "adopted-db", "external": true}},
		"configs": map[string]any{"site": map[string]any{"file": "/srv/stack/site.conf"}},
	}
	if r := composeHostAccess(plain, "/srv/stack", owned); len(r) != 0 {
		t.Errorf("a plain stack needs no host access: %v", r)
	}
	// Inline compose files have no directory of their own
	if r := composeHostAccess(plain, "", owned); len(r) != 2 {
		t.Errorf("inline binds: %v", r)
	}

	risky := map[string]any{
		"services": map[string]any{
			"a": map[string]any{"privileged": true},
			"b": map[string]any{"network_mode": "host", "pid": "host"},
			"c": map[string]any{"volumes": []any{map[string]any{"type": "bind", "source": "/var/run/docker.sock"}}},
			"d": map[string]any{"volumes": []any{map[string]any{"type": "bind", "source": "/srv/other"}}},
			"e": map[string]any{"cap_add": []any{"SYS_ADMIN"}, "devices": []any{"/dev/sda"}},
			"f": map[string]any{"labels": map[string]any{"traefik.http.routers.x.rule": "Host(`other.example.com`)"}},
			"g": map[string]any{"volumes_from": []any{"container:gitea"}, "cgroup": "host"},
			"h": map[string]any{"network_mode": "service:a", "security_opt": []any{"label=disable"}},
		},
		"volumes": map[string]any{"theirs": map[string]any{"name": "gitea-prod-data", "external": true}},
		"secrets": map[string]any{"key": map[string]any{"file": "/root/.ssh/id_ed25519"}},
	}
	r := composeHostAccess(risky, "/srv/stack", owned)
	for _, want := range []string{"privileged", "network_mode: host", "pid: host", "docker.sock", "/srv/other", "capabilities", "devices", "traefik", "another container's volumes", "cgroup: host", "security options", "gitea-prod-data", "id_ed25519"} {
		if !strings.Contains(strings.Join(r, "\n"), want) {
			t.Errorf("missing %q in %v", want, r)
		}
	}
	if strings.Contains(strings.Join(r, "\n"), "service:a") {
		t.Errorf("sharing a sibling service's network is fine: %v", r)
	}
}
