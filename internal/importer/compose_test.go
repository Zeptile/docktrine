package importer

import (
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"gopkg.in/yaml.v3"
)

func svcContainer(service string, mounts ...types.MountPoint) types.ContainerJSON {
	return types.ContainerJSON{
		Config: &container.Config{Labels: map[string]string{"com.docker.compose.service": service}},
		Mounts: mounts,
	}
}

func TestRewriteKeepsDataWhereItIs(t *testing.T) {
	file := `services:
  app:
    image: example/app:1
    env_file: stack.env
    volumes:
      - ./uploads:/srv/uploads
      - type: bind
        source: ./config
        target: /etc/app
        read_only: true
      - data:/var/lib/app
      - /abs/logs:/logs
  db:
    image: postgres:16
    env_file:
      - path: ./stack.env
        required: false
    volumes:
      - db:/var/lib/postgresql/data
      - shared:/shared
volumes:
  data:
    driver: local
    driver_opts: {type: none, o: bind, device: /mnt/data}
  db: {}
  shared:
    external: true
  named:
    name: custom-name
  later:
`
	rw := composeRewrite{
		project: "shop",
		volumes: map[string]bool{"shop_data": true, "shop_db": true, "shared": true, "custom-name": true},
		containers: []types.ContainerJSON{
			svcContainer("app",
				types.MountPoint{Type: mount.TypeBind, Source: "/data/compose/7/uploads", Destination: "/srv/uploads"},
				types.MountPoint{Type: mount.TypeBind, Source: "/data/compose/7/config", Destination: "/etc/app"}),
		},
	}
	res := rw.rewrite(file)
	if len(res.refusals) > 0 {
		t.Fatalf("refused: %v", res.refusals)
	}
	var out struct {
		Services map[string]struct {
			EnvFile any   `yaml:"env_file"`
			Volumes []any `yaml:"volumes"`
		} `yaml:"services"`
		Volumes map[string]map[string]any `yaml:"volumes"`
	}
	if err := yaml.Unmarshal([]byte(res.content), &out); err != nil {
		t.Fatal(err)
	}
	app := out.Services["app"]
	if app.EnvFile != ".env" || app.Volumes[0] != "/data/compose/7/uploads:/srv/uploads" ||
		app.Volumes[1].(map[string]any)["source"] != "/data/compose/7/config" || app.Volumes[3] != "/abs/logs:/logs" {
		t.Errorf("app: %+v", app)
	}
	if !strings.Contains(res.content, "path: .env") {
		t.Errorf("db's env_file path wasn't moved:\n%s", res.content)
	}
	// Existing volumes are pinned by name, their driver options dropped
	// since the volume exists already; one that doesn't exist is left alone
	want := map[string]string{"data": "shop_data", "db": "shop_db", "named": "custom-name"}
	for key, name := range want {
		v := out.Volumes[key]
		if v["name"] != name || v["external"] != true || v["driver"] != nil {
			t.Errorf("volume %s: %v", key, v)
		}
	}
	if out.Volumes["shared"]["external"] != true || out.Volumes["later"] != nil {
		t.Errorf("shared %v, later %v", out.Volumes["shared"], out.Volumes["later"])
	}
	if strings.Join(res.pinned, ",") != "custom-name,shared,shop_data,shop_db" {
		t.Errorf("pinned %v", res.pinned)
	}
	if !strings.Contains(strings.Join(res.warnings, " "), "later") {
		t.Errorf("warnings %v", res.warnings)
	}
}

func TestRewriteRefusesWhatIsOnlyInPortainer(t *testing.T) {
	cases := map[string]string{
		"build":         "services:\n  a:\n    build: .\n",
		"env file":      "services:\n  a:\n    image: x\n    env_file: app.env\n",
		"unknown dir":   "services:\n  a:\n    image: x\n    volumes: [\"./data:/data\"]\n",
		"include":       "include: [other.yml]\nservices:\n  a:\n    image: x\n",
		"extends":       "services:\n  a:\n    extends: {file: base.yml, service: b}\n",
		"config file":   "services:\n  a:\n    image: x\nconfigs:\n  c:\n    file: ./c.conf\n",
		"no services":   "volumes: {}\n",
		"invalid":       "services: [\n",
		"secret file":   "services:\n  a:\n    image: x\nsecrets:\n  s:\n    file: s.txt\n",
		"long relative": "services:\n  a:\n    image: x\n    volumes:\n      - type: bind\n        source: ../up\n        target: /up\n",
	}
	for name, file := range cases {
		res := composeRewrite{project: "p", volumes: map[string]bool{}}.rewrite(file)
		if len(res.refusals) == 0 {
			t.Errorf("%s: not refused", name)
		}
	}
}

func TestHostnamesFromLabels(t *testing.T) {
	c := types.ContainerJSON{Config: &container.Config{
		Labels: map[string]string{
			"traefik.http.routers.a.rule":                      "Host(`a.example.com`) && PathPrefix(`/api`)",
			"traefik.http.routers.b.rule":                      "Host(`b.example.com`, `c.example.com`) || HostRegexp(`{x:.+}`)",
			"traefik.http.services.a.loadbalancer.server.port": "8080",
		},
		Env: []string{"VIRTUAL_HOST=d.example.com,not a host", "VIRTUAL_PORT=9000"},
	}}
	found := containerHostnames(c)
	got := []string{}
	for _, f := range found {
		got = append(got, f.host+":"+itoa(f.port))
	}
	if strings.Join(got, ",") != "a.example.com:8080,b.example.com:8080,c.example.com:8080,d.example.com:9000" {
		t.Errorf("found %v", got)
	}
	// One service, one port: d.example.com is on another port, so only reported
	refs, service, port, hosts := pickHostnames(map[string][]foundHost{"web": found}, nil)
	if service != "web" || port != 8080 || len(hosts) != 3 || len(refs) != 4 || refs[3].Used {
		t.Errorf("picked %s:%d %v from %+v", service, port, hosts, refs)
	}
}

func TestLooksSecret(t *testing.T) {
	for k, v := range map[string]string{"DB_PASSWORD": "x", "API_KEY": "x", "GITHUB_TOKEN": "x", "DATABASE_URL": "postgres://u:p@db/x", "SECRET_KEY_BASE": "x"} {
		if !looksSecret(k, v) {
			t.Errorf("%s isn't a secret", k)
		}
	}
	for k, v := range map[string]string{"APP_MODE": "production", "PUBLIC_URL": "https://example.com", "KEYBOARD": "us", "PORT": "80"} {
		if looksSecret(k, v) {
			t.Errorf("%s is a secret", k)
		}
	}
}
