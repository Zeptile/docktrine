package deploy

import (
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
)

func TestSpecHostAccess(t *testing.T) {
	if r := specHostAccess(&manifest.Spec{Volumes: []string{"data:/data"}}); len(r) != 0 {
		t.Errorf("named volume: %v", r)
	}
	if r := specHostAccess(&manifest.Spec{Volumes: []string{"/etc:/host-etc"}}); len(r) != 1 {
		t.Errorf("host path: %v", r)
	}
	if r := specHostAccess(&manifest.Spec{HostPorts: []string{"9100/tcp"}}); len(r) != 1 {
		t.Errorf("a port of the node's: %v", r)
	}
	if r := specHostAccess(&manifest.Spec{Setup: &manifest.Setup{Command: "true"}}); len(r) != 1 {
		t.Errorf("setup: %v", r)
	}
}

func TestComposeHostAccess(t *testing.T) {
	mine := func(name string) bool {
		return strings.HasPrefix(name, "shop-prod_") || name == "adopted-db" || name == Network
	}
	owned := owned{volume: mine, network: mine}
	plain := map[string]any{
		"services": map[string]any{
			"web": map[string]any{
				"image":   "nginx",
				"volumes": []any{map[string]any{"type": "volume", "source": "data"}, map[string]any{"type": "bind", "source": "/srv/stack/conf"}},
				"labels":  map[string]any{"com.example": "x"},
				"command": nil, "privileged": false, "x-note": "y", "network_mode": "none",
				"build": map[string]any{"context": "/srv/stack", "dockerfile": "Dockerfile"},
			},
		},
		"volumes":  map[string]any{"data": map[string]any{"name": "shop-prod_data"}, "db": map[string]any{"name": "adopted-db", "external": true}},
		"networks": map[string]any{"default": map[string]any{"name": "shop-prod_default", "ipam": map[string]any{}}, "docktrine": map[string]any{"name": "docktrine", "external": true}},
		"configs":  map[string]any{"site": map[string]any{"file": "/srv/stack/site.conf"}},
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
			"i": map[string]any{"post_start": []any{map[string]any{"privileged": true}}},
			"j": map[string]any{"use_api_socket": true, "runtime": "sysbox"},
			"k": map[string]any{"build": map[string]any{"context": "/srv/stack", "entitlements": []any{"security.insecure"}, "network": "host"}},
			"l": map[string]any{"network_mode": "gitea_default"},
		},
		"volumes": map[string]any{"theirs": map[string]any{"name": "gitea-prod-data", "external": true},
			"root":   map[string]any{"name": "shop-prod_root", "driver_opts": map[string]any{"type": "none", "o": "bind", "device": "/"}},
			"plugin": map[string]any{"name": "shop-prod_p", "driver": "vieux/sshfs"}},
		"networks": map[string]any{
			"theirs": map[string]any{"name": "wiki_default", "external": true},
			"lan":    map[string]any{"name": "shop-prod_lan", "driver": "macvlan"}},
		"secrets": map[string]any{"key": map[string]any{"file": "/root/.ssh/id_ed25519"}},
	}
	r := composeHostAccess(risky, "/srv/stack", owned)
	for _, want := range []string{"privileged", "network_mode: host", "pid: host", "docker.sock", "/srv/other", "capabilities", "devices", "traefik", "another container's volumes", "cgroup: host", "security options", "gitea-prod-data", "id_ed25519",
		"post_start", "use_api_socket", "runtime", "build.entitlements", "build.network", "gitea_default", "(driver_opts)", "vieux/sshfs", "wiki_default", "macvlan"} {
		if !strings.Contains(strings.Join(r, "\n"), want) {
			t.Errorf("missing %q in %v", want, r)
		}
	}
	if strings.Contains(strings.Join(r, "\n"), "service:a") {
		t.Errorf("sharing a sibling service's network is fine: %v", r)
	}
}

func TestContainerHostAccess(t *testing.T) {
	c := func(h container.HostConfig, labels map[string]string, mounts ...types.MountPoint) types.ContainerJSON {
		return types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{HostConfig: &h}, Config: &container.Config{Labels: labels}, Mounts: mounts}
	}
	bind := func(src string) types.MountPoint { return types.MountPoint{Type: mount.TypeBind, Source: src} }
	stack := map[string]string{"com.docker.compose.project": "shop-prod"}

	for name, plain := range map[string]types.ContainerJSON{
		"plain":            c(container.HostConfig{NetworkMode: "docktrine"}, nil, types.MountPoint{Type: mount.TypeVolume, Source: "/var/lib/docker/volumes/x"}),
		"its stack's file": c(container.HostConfig{}, stack, bind(StacksDir()+"/shop-prod/nginx.conf")),
	} {
		if r := ContainerHostAccess(plain); len(r) != 0 {
			t.Errorf("%s: %v", name, r)
		}
	}
	for name, risky := range map[string]types.ContainerJSON{
		"privileged":      c(container.HostConfig{Privileged: true}, nil),
		"host network":    c(container.HostConfig{NetworkMode: "host"}, nil),
		"host pid":        c(container.HostConfig{PidMode: "host"}, nil),
		"socket":          c(container.HostConfig{}, nil, bind("/var/run/docker.sock")),
		"another's files": c(container.HostConfig{}, stack, bind(StacksDir()+"/shop-prod2/x")),
		"all stacks":      c(container.HostConfig{}, nil, bind(StacksDir())),
		"ingress":         c(container.HostConfig{}, map[string]string{LabelRole: "ingress"}),
		"unreadable":      {},
	} {
		if r := ContainerHostAccess(risky); len(r) == 0 {
			t.Errorf("%s needs host access", name)
		}
	}
}
