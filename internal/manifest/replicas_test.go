package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReplicaKeys(t *testing.T) {
	ok := map[string]string{
		"no keys, as before": "app: a\nimage: x\nenvironments: {prod: {node: a}}",
		"a count":            "app: a\nimage: x\nenvironments: {prod: {node: a, replicas: 3}}",
		"scheduled only":     "app: a\nimage: x\nenvironments: {prod: {replicas: 3}}",
		"pins":               "app: a\nimage: x\nenvironments: {prod: {nodes: [n1, n2]}}",
		"pins and a count":   "app: a\nimage: x\nenvironments: {prod: {nodes: [n1, n2], replicas: 3}}",
		"every key": `app: a
image: x
environments:
  prod:
    replicas: 3
    nodes: [n1, n2]
    placement: {labels: {zone: east}, intermittent: extra}
    hostnames: [a.example.com]
    port: 80
    healthcheck: /healthz
    health: {interval: 2s, timeout: 2s, fall: 2, rise: 2, status: 2xx}
    http:
      balance: least_conn
      sticky: cookie
      retries: {methods: [GET, HEAD, OPTIONS], duration: 5s}
    drain: 10s`,
		"one replica keeps volumes": "app: a\nimage: x\nenvironments: {prod: {node: a, replicas: 1, volumes: [d:/d], backup: {}, publish: ['80:80']}}",
		"previews ignore replicas":  "app: a\nimage: x\nenvironments: {preview: {node: a, replicas: 3, nodes: [n1, n2], volumes: [d:/d]}}",
		"tcp only needs no path":    "app: a\nimage: x\nenvironments: {prod: {replicas: 2, port: 5432, routes: [{port: 5432}]}}",
	}
	for name, input := range ok {
		if _, err := Parse([]byte(input)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	refused := map[string]string{
		"node and nodes":       "app: a\nimage: x\nenvironments: {prod: {node: a, nodes: [b]}}",
		"more pins than count": "app: a\nimage: x\nenvironments: {prod: {nodes: [a, b, c], replicas: 2}}",
		"a pin twice":          "app: a\nimage: x\nenvironments: {prod: {nodes: [a, a]}}",
		"negative count":       "app: a\nimage: x\nenvironments: {prod: {node: a, replicas: -1}}",
		"too many":             "app: a\nimage: x\nenvironments: {prod: {node: a, replicas: 33}}",
		"no node, one replica": "app: a\nimage: x\nenvironments: {prod: {replicas: 1}}",
		"preview without node": "app: a\nimage: x\nenvironments: {preview: {nodes: [a, b]}}",
		"volumes":              "app: a\nimage: x\nenvironments: {prod: {node: a, replicas: 2, volumes: [d:/d]}}",
		"backup":               "app: a\nimage: x\nenvironments: {prod: {nodes: [a, b], backup: {before: never}}}",
		"publish":              "app: a\nimage: x\nenvironments: {prod: {node: a, replicas: 2, publish: ['80:80']}}",
		"no healthcheck":       "app: a\nimage: x\nenvironments: {prod: {node: a, replicas: 2, hostnames: [a.b], port: 80}}",
		"healthcheck not path": "app: a\nimage: x\nenvironments: {prod: {node: a, replicas: 2, hostnames: [a.b], port: 80, healthcheck: healthz}}",
		"bad label":            "app: a\nimage: x\nenvironments: {prod: {node: a, placement: {labels: {Zone: a}}}}",
		"bad intermittent":     "app: a\nimage: x\nenvironments: {prod: {node: a, placement: {intermittent: always}}}",
		"bad interval":         "app: a\nimage: x\nenvironments: {prod: {node: a, health: {interval: soon}}}",
		"bad fall":             "app: a\nimage: x\nenvironments: {prod: {node: a, health: {fall: 11}}}",
		"bad status":           "app: a\nimage: x\nenvironments: {prod: {node: a, health: {status: ok}}}",
		"bad drain":            "app: a\nimage: x\nenvironments: {prod: {node: a, drain: 1h}}",
		"bad balance":          "app: a\nimage: x\nenvironments: {prod: {node: a, port: 1, hostnames: [a.b], http: {balance: ip_hash}}}",
		"bad sticky":           "app: a\nimage: x\nenvironments: {prod: {node: a, port: 1, hostnames: [a.b], http: {sticky: yes}}}",
		"bad retry method":     "app: a\nimage: x\nenvironments: {prod: {node: a, port: 1, hostnames: [a.b], http: {retries: {methods: [get]}}}}",
	}
	for name, input := range refused {
		_, err := Parse([]byte(input))
		if err == nil {
			t.Errorf("%s: expected an error", name)
			continue
		}
		t.Logf("%s: %v", name, err)
	}
}

func TestReplicasResolve(t *testing.T) {
	m, err := Parse([]byte("app: a\nimage: x\nenvironments:\n  prod: {nodes: [n2, n1], replicas: 3}\n  preview: {node: n1, replicas: 3}"))
	if err != nil {
		t.Fatal(err)
	}
	spec, err := m.Resolve("prod", "", "img:1")
	if err != nil {
		t.Fatal(err)
	}
	if spec.Node != "n2" || len(spec.Nodes) != 2 || spec.Replicas != 3 || spec.ReplicaKeys().Wanted() != 3 {
		t.Errorf("spec = %+v", spec)
	}
	if err := spec.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}
	spec.Node = "n1"
	if err := spec.Validate(); err == nil {
		t.Error("a spec whose node isn't the first of nodes passed")
	}

	preview, err := m.Resolve("preview", "main", "img:1")
	if err != nil {
		t.Fatal(err)
	}
	if preview.Replicas != 0 || preview.Nodes != nil || preview.ReplicaKeys().Wanted() != 1 {
		t.Errorf("preview = %+v", preview)
	}
}

func TestComposeVolumesRefused(t *testing.T) {
	cases := map[string]string{
		"named volume":     "services:\n  web:\n    image: x\n    volumes: [data:/data]\nvolumes: {data: {}}",
		"anonymous volume": "services:\n  web:\n    image: x\n    volumes: [/data]",
		"writable bind":    "services:\n  web:\n    image: x\n    volumes: ['./uploads:/uploads']",
		"long named":       "services:\n  web:\n    image: x\n    volumes: [{type: volume, source: data, target: /data}]",
		"long bind":        "services:\n  web:\n    image: x\n    volumes: [{type: bind, source: ./x, target: /x}]",
	}
	for name, compose := range cases {
		if err := composeVolumes(compose); err == nil {
			t.Errorf("%s: expected a refusal", name)
		} else {
			t.Logf("%s: %v", name, err)
		}
	}
	fine := "services:\n  web:\n    image: x\n    volumes: ['./nginx.conf:/etc/nginx/nginx.conf:ro', {type: bind, source: ./a, target: /a, read_only: true}, {type: tmpfs, target: /tmp}]\n  redis:\n    image: redis"
	if err := composeVolumes(fine); err != nil {
		t.Errorf("read-only binds and tmpfs: %v", err)
	}

	// Resolve refuses before anything is built or pulled
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yml")
	os.WriteFile(path, []byte(cases["named volume"]), 0644)
	m, err := Parse([]byte("app: a\ncompose: " + path + "\nexpose: {service: web, port: 80}\nenvironments: {prod: {nodes: [a, b], hostnames: [a.b], healthcheck: /}}"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Resolve("prod", "", ""); err == nil || !strings.Contains(err.Error(), "named volume data") {
		t.Errorf("Resolve: %v", err)
	}
	os.WriteFile(path, []byte(fine), 0644)
	spec, err := m.Resolve("prod", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := spec.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}
}

func TestBalancingInManifest(t *testing.T) {
	b := Balancing{Sticky: "cookie", Health: &HealthOptions{Interval: "5s"}}
	n := 100
	b.MaxRequests = &n
	y := b.YAML("prod")
	m, err := Parse([]byte("app: shop\nimage: shop:1\n" + strings.Replace(y, "  prod:\n", "  prod:\n    replicas: 2\n    hostnames: [shop.example.com]\n    port: 80\n    healthcheck: /healthz\n", 1)))
	if err != nil {
		t.Fatalf("%v\n%s", err, y)
	}
	spec, err := m.Resolve("prod", "", "shop:1")
	if err != nil {
		t.Fatal(err)
	}
	got := spec.Balancing()
	if got.Sticky != "cookie" || *got.MaxRequests != 100 || got.Health.Interval != "5s" {
		t.Fatalf("%+v", got)
	}
	if _, err := Parse([]byte("app: a\nimage: a:1\nenvironments:\n  p:\n    node: n\n    hostnames: [a.example.com]\n    port: 80\n    http: { max_requests: -1 }\n")); err == nil {
		t.Error("negative max_requests")
	}
}
