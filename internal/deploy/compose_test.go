package deploy

import (
	"sort"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types/container"
	"gopkg.in/yaml.v3"
)

func TestComposeOverride(t *testing.T) {
	spec := &manifest.Spec{
		App: "site", Environment: "dev", Port: 3000,
		Hostnames: []string{"site.dev.example.com", "www.site.dev.example.com"},
		Compose:   "services:\n  web:\n    image: web\n  db:\n    image: postgres\n  worker:\n    image: w\n    networks: [back]\n  side:\n    image: s\n    network_mode: service:web\n",
	}
	tg := target{server: &database.Server{}, spec: spec, deploymentID: 7, env: map[string]string{"TOKEN": "x"},
		hosts: []string{"prod.db.internal:10.88.255.254"}}

	services, err := composeServices(spec.Compose)
	if err != nil {
		t.Fatal(err)
	}
	data, err := tg.composeOverride(services, "web")
	if err != nil {
		t.Fatal(err)
	}

	var doc struct {
		Services map[string]struct {
			Labels      map[string]string         `yaml:"labels"`
			Networks    map[string]map[string]int `yaml:"networks"`
			Environment map[string]string         `yaml:"environment"`
			ExtraHosts  []string                  `yaml:"extra_hosts"`
		} `yaml:"services"`
		Networks map[string]map[string]bool `yaml:"networks"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}

	web, db := doc.Services["web"], doc.Services["db"]
	if web.Labels[LabelEnv] != "dev" || db.Labels[LabelApp] != "site" {
		t.Errorf("missing docktrine labels: %s", data)
	}
	if _, ok := web.Labels[LabelDeployment]; ok {
		t.Errorf("deployment label would force compose to recreate every service: %s", data)
	}
	rule := web.Labels["traefik.http.routers.site-dev.rule"]
	if rule != "Host(`site.dev.example.com`) || Host(`www.site.dev.example.com`)" {
		t.Errorf("router rule = %q", rule)
	}
	if web.Labels["traefik.http.services.site-dev.loadbalancer.server.port"] != "3000" {
		t.Errorf("missing service port label")
	}
	if _, ok := db.Labels["traefik.enable"]; ok {
		t.Error("only the exposed service should be routed")
	}
	own := "docktrine-site-dev"
	names := func(n map[string]map[string]int) string {
		out := []string{}
		for k := range n {
			out = append(out, k)
		}
		sort.Strings(out)
		return strings.Join(out, ",")
	}
	worker, side := doc.Services["worker"], doc.Services["side"]
	if names(web.Networks) != "default,"+Network+","+own || names(db.Networks) != "default,"+own ||
		names(worker.Networks) != own || side.Networks != nil {
		t.Errorf("networks web=%v db=%v worker=%v side=%v", web.Networks, db.Networks, worker.Networks, side.Networks)
	}
	if web.Networks[own]["gw_priority"] != 1 || db.Networks[own]["gw_priority"] != 1 || web.Networks[Network]["gw_priority"] != 0 {
		t.Errorf("services should leave by their own network: %s", data)
	}
	// What it uses is a name in every service, but one on another's
	// namespace, which Docker refuses them with
	for name, s := range doc.Services {
		if got := strings.Join(s.ExtraHosts, ","); got != "prod.db.internal:10.88.255.254" && name != "side" || name == "side" && got != "" {
			t.Errorf("%s: extra_hosts %q", name, got)
		}
	}
	if web.Labels["traefik.docker.network"] != own {
		t.Errorf("the ingress should reach it on its own network: %s", data)
	}
	if web.Environment["TOKEN"] != "x" || db.Environment != nil {
		t.Errorf("env should only be injected into the exposed service")
	}
	if !doc.Networks[Network]["external"] || !doc.Networks[own]["external"] {
		t.Errorf("docktrine networks should be external")
	}
	if web.Labels[LabelShared] != "true" || db.Labels[LabelShared] != "" {
		t.Errorf("only the exposed service is on the shared network: %s", data)
	}

	// With isolation on, nobody is on the shared network, which the
	// exposed service still knows it would join
	tg.server.Isolated = true
	data, err = tg.composeOverride(services, "web")
	if err != nil {
		t.Fatal(err)
	}
	doc.Services, doc.Networks = nil, nil
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	web = doc.Services["web"]
	if names(web.Networks) != "default,"+own || doc.Networks[Network] != nil || web.Labels[LabelShared] != "true" {
		t.Errorf("isolated: %s", data)
	}
}

func TestDotenvQuoting(t *testing.T) {
	got := string(dotenv(map[string]string{"B": "it's $HOME", "A": "plain"}))
	want := "A='plain'\nB='it'\\''s $HOME'\n"
	if got != want {
		t.Errorf("dotenv = %q, want %q", got, want)
	}
}

func TestRegistryAuth(t *testing.T) {
	d := &Deployer{cfg: Config{Registry: "registry.example.com/team", RegistryUser: "u", RegistryPassword: "p"}}
	if d.registryAuth("registry.example.com/team/app:1") == "" {
		t.Error("expected credentials for the central registry")
	}
	if d.registryAuth("docker.io/library/nginx") != "" {
		t.Error("credentials must not be sent to other registries")
	}
}

func TestHalfReplaced(t *testing.T) {
	c := func(id, name, state string) container.Summary {
		return container.Summary{ID: id + strings.Repeat("0", 52), Names: []string{"/" + name}, State: state}
	}
	old, other := "13f4bfa50f61", "14dd7f19bb7c"
	got := []string{}
	for _, c := range halfReplaced([]container.Summary{
		c(old, "shop-prod-web-1", "running"),
		c("aaaaaaaaaaaa", old+"_shop-prod-web-1", "created"),
		// The one it replaces is gone: it alone has its volumes
		c("bbbbbbbbbbbb", other+"_shop-prod-db-1", "created"),
		c("cccccccccccc", "shop-prod-new-1", "created"),
		c("dddddddddddd", old+"_shop-prod-web-2", "running"),
	}) {
		got = append(got, c.ID[:12])
	}
	if len(got) != 1 || got[0] != "aaaaaaaaaaaa" {
		t.Errorf("got %v", got)
	}
}
