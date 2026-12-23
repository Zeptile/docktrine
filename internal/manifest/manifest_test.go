package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/lb"
)

const sample = `app: invoicer
build:
  dockerfile: Dockerfile
environments:
  prod:
    node: node1
    hostnames: [invoicer.example.com]
    port: 8080
    secrets: [DATABASE_URL]
  preview:
    node: onsite
    hostnames: ["{branch}.invoicer.dev.example.com"]
    port: 8080
    ttl: 72h
`

func TestParseAndResolve(t *testing.T) {
	m, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if got := m.EnvironmentNames(); len(got) != 1 || got[0] != "prod" {
		t.Fatalf("EnvironmentNames() = %v, want [prod]", got)
	}

	spec, err := m.Resolve("prod", "", "registry.example.com/invoicer:abc")
	if err != nil {
		t.Fatal(err)
	}
	if spec.Environment != "prod" || spec.Image != "registry.example.com/invoicer:abc" || spec.Preview {
		t.Fatalf("unexpected spec %+v", spec)
	}
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestResolvePreview(t *testing.T) {
	m, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}

	spec, err := m.Resolve("preview", "feature/New_Login", "img:1")
	if err != nil {
		t.Fatal(err)
	}
	if spec.Environment != "preview-feature-new-login" {
		t.Errorf("Environment = %q", spec.Environment)
	}
	if spec.Hostnames[0] != "feature-new-login.invoicer.dev.example.com" {
		t.Errorf("Hostnames = %v", spec.Hostnames)
	}
	if !spec.Preview || spec.TTL != "72h" || spec.Branch != "feature/New_Login" {
		t.Errorf("unexpected preview spec %+v", spec)
	}

	if _, err := m.Resolve("preview", "", "img:1"); err == nil {
		t.Error("expected an error for a preview without a branch")
	}
}

func TestValidate(t *testing.T) {
	cases := map[string]string{
		"bad app name":           "app: Invoicer\nimage: x\nenvironments: {prod: {node: a}}",
		"no source":              "app: a\nenvironments: {prod: {node: a}}",
		"two sources":            "app: a\nimage: x\ncompose: c.yml\nenvironments: {prod: {node: a}}",
		"missing node":           "app: a\nimage: x\nenvironments: {prod: {}}",
		"hostname no port":       "app: a\nimage: x\nenvironments: {prod: {node: a, hostnames: [a.b]}}",
		"ttl outside preview":    "app: a\nimage: x\nenvironments: {prod: {node: a, ttl: 1h}}",
		"branch outside preview": "app: a\nimage: x\nenvironments: {prod: {node: a, port: 1, hostnames: ['{branch}.a']}}",
		"unknown field":          "app: a\nimage: x\nenvironments: {prod: {node: a, replica: 2}}",
		"compose no expose":      "app: a\ncompose: c.yml\nenvironments: {prod: {node: a, hostnames: [a.b]}}",
	}
	for name, input := range cases {
		if _, err := Parse([]byte(input)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestResolveCompose(t *testing.T) {
	dir := t.TempDir()
	compose := filepath.Join(dir, "compose.yml")
	os.WriteFile(compose, []byte("services:\n  web:\n    image: nginx\n"), 0644)

	m, err := Parse([]byte("app: site\ncompose: " + compose + "\nexpose: {service: web, port: 80}\n" +
		"environments: {dev: {node: onsite, hostnames: [site.dev.example.com]}}"))
	if err != nil {
		t.Fatal(err)
	}
	spec, err := m.Resolve("dev", "", "ignored")
	if err != nil {
		t.Fatal(err)
	}
	if spec.Image != "" || !strings.Contains(spec.Compose, "nginx") || spec.Port != 80 {
		t.Fatalf("unexpected compose spec %+v", spec)
	}
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestTemplateParses(t *testing.T) {
	for _, compose := range []string{"", "docker-compose.yml"} {
		out := Template(TemplateOptions{App: "my-app", Compose: compose, Service: "web", Port: 80, Node: "node1", Domain: "dev.example.com"})
		if _, err := Parse([]byte(out)); err != nil {
			t.Errorf("Template for compose %q does not parse: %v\n%s", compose, err, out)
		}
	}
}

// The prod example in the template deploys once uncommented: replicas only
// where the app can have them.
func TestTemplateReplicas(t *testing.T) {
	for _, keepsData := range []bool{false, true} {
		out := Template(TemplateOptions{App: "my-app", Port: 80, Node: "node1", Domain: "dev.example.com", KeepsData: keepsData})
		var lines []string
		prod := false
		for _, line := range strings.Split(out, "\n") {
			prod = strings.HasPrefix(line, "  # prod:") || prod && strings.HasPrefix(line, "  #   ")
			if prod {
				line = strings.Replace(line, "# ", "", 1)
			}
			lines = append(lines, line)
		}
		m, err := Parse([]byte(strings.Join(lines, "\n")))
		if err != nil {
			t.Fatalf("%v\n%s", err, strings.Join(lines, "\n"))
		}
		want := 2
		if keepsData {
			want = 0
		}
		if got := m.Environments["prod"].Replicas; got != want {
			t.Errorf("keeps data %v: replicas %d, want %d\n%s", keepsData, got, want, out)
		}
	}
}

func TestSlugify(t *testing.T) {
	cases := map[string]string{
		"main":                  "main",
		"feature/Add-Login":     "feature-add-login",
		"--weird__branch--":     "weird-branch",
		strings.Repeat("a", 60): strings.Repeat("a", 40),
	}
	for in, want := range cases {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRoutesAndHTTP(t *testing.T) {
	const yml = `app: notes
compose: docker-compose.yml
expose: {service: web, port: 8000}
environments:
  production:
    node: n1
    hostnames: [notes.example.com]
    http:
      max_body: 2GB
      headers: {X-Frame-Options: DENY}
      allow: [203.0.113.0/24]
      private: true
    routes:
      - port: 5432
        service: db
        target: 5432
        tls: auto
        hostnames: [db.notes.example.com]
        options: {starttls: postgres, allow: [198.51.100.7/32]}
      - port: 27015
        protocol: udp
        service: game
        options: {idle_timeout: 2m, proxy_protocol: v2}
`
	m, err := Parse([]byte(yml))
	if err != nil {
		t.Fatal(err)
	}
	env := m.Environments["production"]
	if len(env.Routes) != 2 || env.Routes[1].Proto() != "udp" || env.HTTP.Headers["X-Frame-Options"] != "DENY" {
		t.Fatalf("parsed %+v", env)
	}
	if !env.HTTP.Private {
		t.Error("http.private wasn't read")
	}
	if n, _ := ParseSize(env.HTTP.MaxBody); n != 2<<30 {
		t.Fatalf("max_body = %d", n)
	}

	bad := map[string]string{
		"udp with tls":  "routes: [{port: 53, protocol: udp, tls: auto}]",
		"twice":         "routes: [{port: 53}, {port: 53}]",
		"bad protocol":  "routes: [{port: 53, protocol: sctp}]",
		"service":       "routes: [{port: 53, service: db}]",
		"idle on tcp":   "routes: [{port: 53, options: {idle_timeout: 2m}}]",
		"bad allow":     "routes: [{port: 53, options: {allow: [nope]}}]",
		"http no hosts": "http: {max_body: 1GB}",
		"bad size":      "http: {max_body: lots}",
		"firewall mode": "hostnames: [a.example.com]\n    http: {firewall: {mode: on}}",
		"paranoia":      "hostnames: [a.example.com]\n    http: {firewall: {paranoia: 5}}",
		"body limit":    "hostnames: [a.example.com]\n    http: {firewall: {body_limit: 2GB}}",
		"over limit":    "hostnames: [a.example.com]\n    http: {firewall: {over_limit: {others: drop}}}",
		"no rule":       "hostnames: [a.example.com]\n    http: {firewall: {exclusions: [{path: /x}]}}",
		"bad path":      "hostnames: [a.example.com]\n    http: {firewall: {exclusions: [{rule: 1, path: x}]}}",
		"unknown key":   "hostnames: [a.example.com]\n    http: {firewall: {mod: block}}",
	}
	for name, extra := range bad {
		doc := "app: a\nimage: a:1\nenvironments:\n  prod:\n    node: n1\n    port: 80\n    " + extra + "\n"
		if _, err := Parse([]byte(doc)); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
	preview := "app: a\nimage: a:1\nenvironments:\n  preview:\n    node: n1\n    port: 80\n    routes: [{port: 53}]\n"
	if _, err := Parse([]byte(preview)); err == nil || !strings.Contains(err.Error(), "previews") {
		t.Errorf("preview: %v", err)
	}
}

func TestHTTPFirewall(t *testing.T) {
	const yml = `app: shop
image: shop:1
environments:
  production:
    node: n1
    port: 80
    hostnames: [shop.example.com]
    http:
      firewall:
        mode: block
        paranoia: 2
        body_limit: 256KB
        over_limit: {uploads: refuse, upload_types: [Application/PDF]}
        exclusions:
          - rule: 942100
          - {rule: 932200, path: /api/search}
`
	m, err := Parse([]byte(yml))
	if err != nil {
		t.Fatal(err)
	}
	f, err := m.Environments["production"].HTTP.Firewall.LB()
	if err != nil {
		t.Fatal(err)
	}
	if f.Mode != "block" || f.Paranoia != 2 || f.BodyLimit != 256<<10 || f.OverLimit.Uploads != "refuse" ||
		f.OverLimit.UploadTypes[0] != "application/pdf" || len(f.Exclusions) != 2 || f.Exclusions[1].Path != "/api/search" {
		t.Errorf("firewall %+v %+v", f, f.OverLimit)
	}
	// Nothing set: the default
	if f, err := (&FirewallOptions{}).LB(); f != nil || err != nil {
		t.Errorf("empty: %+v %v", f, err)
	}
}

func TestSpecRefusesWhatOnlyLooksLikeAPreviewOrAHostname(t *testing.T) {
	spec := func(env string, preview bool, hosts ...string) error {
		return (&Spec{App: "shop", Environment: env, Image: "nginx", Preview: preview, Port: 80, Hostnames: hosts}).Validate()
	}
	if err := spec("preview-x", true, "x.dev.example.com", "*.example.com", "localhost"); err != nil {
		t.Error(err)
	}
	if spec("staging", true) == nil {
		t.Error("staging passed for a preview, and would get its secrets")
	}
	for _, host := range []string{"a`) || Host(`other.example.com", "a b", "", "a.example.com/x", "a..b"} {
		if spec("prod", false, host) == nil {
			t.Errorf("hostname %q was accepted", host)
		}
	}
}

func TestHTTPRateLimits(t *testing.T) {
	parse := func(limits string) (*Manifest, error) {
		return Parse([]byte("app: shop\nimage: shop\nenvironments:\n  production:\n    node: n1\n    port: 80\n    hostnames: [shop.example.com]\n    http:\n      rate_limits:\n" + limits))
	}
	m, err := parse("        - preset: sign-in\n        - { preset: sign-in, path: /admin/login, requests: 3, per: 5m }\n        - { path: /api, methods: [get], requests: 300, per: 1m, mode: detect }\n")
	if err != nil {
		t.Fatal(err)
	}
	got, err := m.Environments["production"].HTTP.LBRateLimits()
	if want := "POST /login: 10 in 1m, block; POST /admin/login: 3 in 5m, block; GET /api: 300 in 1m, detect"; err != nil || lb.DescribeRateLimits(got) != want {
		t.Fatalf("%s %v", lb.DescribeRateLimits(got), err)
	}
	for bad, why := range map[string]string{
		"{ path: /api, requests: 3, per: 1m }":                "mode",
		"{ path: /api, requests: 3, per: soon, mode: block }": "http.rate_limits[0].per",
		"{ path: api, requests: 3, per: 1m, mode: block }":    "must start with /",
		"{ preset: signin }":                                  "preset",
		"{ path: /api, request: 3, per: 1m, mode: block }":    "request",
		"{ path: /api, requests: 3, per: 48h, mode: block }":  "24h",
	} {
		if _, err := parse("        - " + bad + "\n"); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", bad, err)
		}
	}
}
