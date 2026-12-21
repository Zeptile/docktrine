package manifest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestPrivateAndUsesResolve(t *testing.T) {
	compose := filepath.Join(t.TempDir(), "compose.yml")
	if err := os.WriteFile(compose, []byte("services: {db: {image: postgres}, metrics: {image: statsd}}"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := Parse([]byte("app: shop-db\ncompose: " + compose + `
expose: {service: db, port: 5432}
environments:
  prod:
    node: n1
    private:
      - port: 5432
        allow: [shop/prod, shop/preview, tools/*, shop-db/staging]
      - {port: 5432, protocol: udp, service: metrics, target: 8125}
    uses: [vault/prod, shop-db/staging]
  preview:
    node: n1
    uses: [vault/dev, shop-db/prod]
`))
	if err != nil {
		t.Fatal(err)
	}
	spec, err := m.Resolve("prod", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	// As the API gets it
	data, _ := json.Marshal(spec)
	var got Spec
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want := []PrivateService{
		{Port: 5432, Allow: []string{"shop/prod", "shop/preview", "tools/*", "shop-db/staging"}},
		{Port: 5432, Protocol: "udp", Service: "metrics", Target: 8125},
	}
	if !reflect.DeepEqual(got.Private, want) {
		t.Errorf("private = %+v", got.Private)
	}
	if !reflect.DeepEqual(got.Uses, []string{"vault/prod", "shop-db/staging"}) {
		t.Errorf("uses = %v", got.Uses)
	}
	if p := got.Private[0]; p.Proto() != "tcp" || p.ContainerPort() != 5432 {
		t.Errorf("defaults: %s %d", p.Proto(), p.ContainerPort())
	}
	if p := got.Private[1]; p.Proto() != "udp" || p.ContainerPort() != 8125 {
		t.Errorf("set: %s %d", p.Proto(), p.ContainerPort())
	}

	// Every preview gets the preview environment's uses
	preview, err := m.Resolve("preview", "feature/login", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := preview.Validate(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(preview.Uses, []string{"vault/dev", "shop-db/prod"}) || preview.Private != nil {
		t.Errorf("preview uses = %v, private = %v", preview.Uses, preview.Private)
	}
}

// Each mistake is refused in the file and, for other clients, in the spec.
func TestPrivateAndUsesMistakes(t *testing.T) {
	long := strings.Repeat("a", 64)
	for _, c := range []struct{ name, keys, want string }{
		{"no port", "private: [{target: 80}]", "private[0].port is required"},
		{"port too high", "private: [{port: 70000}]", "private[0].port: 70000 isn't a port"},
		{"negative port", "private: [{port: -1}]", "private[0].port: -1 isn't a port"},
		{"target", "private: [{port: 80, target: 70000}]", "private[0].target: 70000 isn't a port"},
		{"protocol", "private: [{port: 80, protocol: http}]", `private[0].protocol: "http", expected tcp or udp`},
		{"service of an image", "private: [{port: 80, service: db}]", "private[0].service: only compose apps have services"},
		{"port twice", "private: [{port: 80}, {port: 80, protocol: tcp, target: 81}]", "private[1]: port 80/tcp is listed twice"},
		{"allow without environment", "private: [{port: 80, allow: [web]}]", `private[0].allow: "web" must be app/environment`},
		{"allow every app", "private: [{port: 80, allow: ['*/prod']}]", `"*" isn't an app name`},
		{"allow part of a name", "private: [{port: 80, allow: ['web/pre*']}]", `"pre*" isn't an environment name`},
		{"allow twice", "private: [{port: 80, allow: [web/prod, web/prod]}]", "private[0].allow: web/prod is listed twice"},
		{"allow itself", "private: [{port: 80, allow: [shop/prod]}]", "private[0].allow: shop/prod is this environment itself"},
		{"uses without environment", "uses: [db]", `uses: "db" must be app/environment`},
		{"uses with a port", "uses: ['db/prod:5432']", `"prod:5432" isn't an environment name`},
		{"uses bad app", "uses: [DB/prod]", `"DB" isn't an app name`},
		{"uses long app", "uses: [" + long + "/prod]", "isn't an app name (up to 63"},
		{"uses every environment", "uses: [db/*]", "uses: db/*: name one environment"},
		{"uses a preview", "uses: [db/preview]", "uses: db/preview: previews can't have private services"},
		{"uses twice", "uses: [db/prod, db/prod]", "uses: db/prod is listed twice"},
		{"uses itself", "uses: [shop/prod]", "uses: shop/prod is this environment itself"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse([]byte("app: shop\nimage: nginx\nenvironments:\n  prod:\n    node: n1\n    " + c.keys))
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.HasPrefix(err.Error(), "environments.prod.") {
				t.Errorf("manifest: got %v, want %q", err, c.want)
			}
			m := Manifest{}
			if err := yaml.Unmarshal([]byte("environments: {prod: {node: n1, "+c.keys+"}}"), &m); err != nil {
				t.Fatal(err)
			}
			m.App = "shop"
			spec, err := m.Resolve("prod", "", "nginx")
			if err != nil {
				t.Fatal(err)
			}
			if err := spec.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("spec: got %v, want %q", err, c.want)
			}
		})
	}
}

func TestPrivateRefused(t *testing.T) {
	port := []PrivateService{{Port: 80}}
	long := strings.Repeat("a", 64)
	for _, c := range []struct {
		name, file, want string
		spec             Spec
	}{
		{"previews", "app: shop\nimage: x\nenvironments: {preview: {node: n1, private: [{port: 80}]}}",
			"private",
			Spec{App: "shop", Environment: "preview-a", Preview: true, Image: "x", Private: port}},
		{"compose without a service", "app: shop\ncompose: c.yml\nenvironments: {prod: {node: n1, private: [{port: 80}]}}",
			"private[0].service: needed in compose apps",
			Spec{App: "shop", Environment: "prod", Compose: "services: {}", Private: port}},
		{"app too long for a name", "app: " + long + "\nimage: x\nenvironments: {prod: {node: n1, private: [{port: 80}]}}",
			"too long for the name",
			Spec{App: long, Environment: "prod", Image: "x", Private: port}},
	} {
		if _, err := Parse([]byte(c.file)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: manifest: got %v", c.name, err)
		}
		if err := c.spec.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: spec: got %v", c.name, err)
		}
	}
	// Any name still works without private
	if _, err := Parse([]byte("app: " + long + "\nimage: x\nenvironments: {prod: {node: n1}}")); err != nil {
		t.Error(err)
	}
}
