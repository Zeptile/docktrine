package manifest

import (
	"reflect"
	"strings"
	"testing"
)

const sampleCompose = `services:
  web:
    build: ./web
    ports: ["8080:80"]
  api:
    image: old/api:latest
    build:
      context: api
      dockerfile: Dockerfile.prod
      target: release
      args: [VERSION=1.2]
    expose: ["9000"]
  db:
    image: postgres:${PG_VERSION:-17}-alpine
`

func TestParseCompose(t *testing.T) {
	services, err := ParseCompose([]byte(sampleCompose), "deploy")
	if err != nil {
		t.Fatal(err)
	}
	if len(services) != 3 || services[0].Name != "web" || services[2].Name != "db" {
		t.Fatalf("services out of order: %+v", services)
	}
	if b := services[0].Build; b == nil || b.Context != "deploy/web" || b.Dockerfile != "Dockerfile" {
		t.Errorf("web build = %+v", b)
	}
	want := &ComposeBuild{Service: "api", Context: "deploy/api", Dockerfile: "Dockerfile.prod", Target: "release", Args: map[string]string{"VERSION": "1.2"}}
	if !reflect.DeepEqual(services[1].Build, want) {
		t.Errorf("api build = %+v", services[1].Build)
	}
	if !reflect.DeepEqual(services[0].Ports, []int{80}) || !reflect.DeepEqual(services[1].Ports, []int{9000}) {
		t.Errorf("ports: web %v, api %v", services[0].Ports, services[1].Ports)
	}
	if services[2].Build != nil {
		t.Error("db has no build section")
	}
}

func TestComposeWithImages(t *testing.T) {
	out, err := ComposeWithImages([]byte(sampleCompose), map[string]string{"web": "reg/app-web:abc", "api": "reg/app-api:abc"})
	if err != nil {
		t.Fatal(err)
	}
	services, err := ParseCompose(out, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range services {
		if s.Build != nil {
			t.Errorf("%s still has a build section", s.Name)
		}
	}
	if services[0].Image != "reg/app-web:abc" || services[1].Image != "reg/app-api:abc" {
		t.Errorf("images not set: %+v", services)
	}
	if !strings.Contains(string(out), "postgres:${PG_VERSION:-17}-alpine") || services[0].Ports[0] != 80 {
		t.Errorf("other settings changed:\n%s", out)
	}
}

func TestComposeImages(t *testing.T) {
	compose := `services:
  web: {image: "docktrine.example.com/notes-web:${TAG}"}
  db: {image: "postgres:${PG:-17}"}
  built: {build: .}
`
	got := ComposeImages(compose, map[string]string{"TAG": "v2"})
	if want := []string{"notes-web:v2", "postgres:17"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ComposeImages = %v, want %v", got, want)
	}
}

func TestParseComposeRejectsRemoteContext(t *testing.T) {
	if _, err := ParseCompose([]byte("services:\n  x:\n    build: https://github.com/a/b.git\n"), "."); err == nil {
		t.Error("expected an error for a git build context")
	}
}

func TestComposeVariables(t *testing.T) {
	got := ComposeVariables("a: ${DB_PASS}\nb: ${PG:-17}\nc: ${API_KEY} ${DB_PASS}\nd: $$escaped")
	if want := []string{"API_KEY", "DB_PASS"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ComposeVariables = %v, want %v", got, want)
	}
}
