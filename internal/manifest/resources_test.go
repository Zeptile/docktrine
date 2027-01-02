package manifest

import (
	"strings"
	"testing"
)

func TestResources(t *testing.T) {
	const image, stack = "app: shop\nimage: nginx\nenvironments:\n  prod:\n    node: n1\n    resources: ", "app: shop\ncompose: c.yml\nenvironments:\n  prod:\n    node: n1\n    resources: "
	for _, c := range []struct{ file, resources, err string }{
		{image, "{memory: 512MB, cpus: 1.5}", ""},
		{image, "{memory: 6mb}", ""},
		{image, "{cpus: 2}", ""},
		{image, "{memory: 512}", "needs a unit, e.g. 512MB"},
		{image, "{memory: lots}", "invalid size"},
		{image, "{memory: 5MB}", "at least 6MB"},
		{image, "{memory: 99999999999999999999TB}", "at most"},
		{image, "{cpus: 0.001}", "at least 0.01"},
		{image, "{cpus: -1}", "at least 0.01"},
		{image, "{cpus: .nan}", "at least 0.01"},
		{image, "{cpu: 1}", "field cpu not found"},
		{image, "{services: {web: {cpus: 1}}}", "only for compose apps"},
		{stack, "{services: {web: {memory: 1GB}, worker: {cpus: 0.5}}}", ""},
		{stack, "{memory: 1GB}", "resources.services.<service>"},
		{stack, "{services: {web: {}}}", "resources.services.web needs memory, cpus or both"},
		{stack, "{services: {web: {memory: 1}}}", "resources.services.web.memory"},
		{stack, "{services: {web: {cpus: 1, services: {x: {cpus: 1}}}}}", "services of its own"},
	} {
		m, err := Parse([]byte(c.file + c.resources + "\n"))
		if c.err == "" {
			if err != nil || m.Environments["prod"].Resources == nil {
				t.Errorf("%s: %v", c.resources, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), c.err) || !strings.Contains(err.Error(), "prod") && !strings.Contains(c.err, "not found") {
			t.Errorf("%s: %v, want %q", c.resources, err, c.err)
		}
	}

	m, err := Parse([]byte(image + "{memory: 1.5GB, cpus: 0.5}\n"))
	if err != nil {
		t.Fatal(err)
	}
	spec, err := m.Resolve("prod", "", "nginx")
	if err != nil {
		t.Fatal(err)
	}
	if r := spec.Resources; r == nil || r.MemoryBytes() != 1536<<20 || r.NanoCPUs() != 5e8 || r.Describe() != "1.5GB of memory, 0.5 CPUs" {
		t.Errorf("%+v", spec.Resources)
	}
	// What the API is sent is checked too
	spec.Resources = &Resources{Memory: "1"}
	if err := spec.Validate(); err == nil {
		t.Error("a memory limit of 1 passes")
	}
}

func TestResourcesDescribe(t *testing.T) {
	r := Resources{Services: map[string]Resources{"worker": {CPUs: 1}, "db": {Memory: "1GB", CPUs: 2}}}
	if got := r.Describe(); got != "db: 1GB of memory, 2 CPUs; worker: 1 CPU" {
		t.Error(got)
	}
	if got := (Resources{}).Describe(); got != "no limit" {
		t.Error(got)
	}
}

func TestFormatSize(t *testing.T) {
	for n, want := range map[int64]string{512 << 20: "512MB", 2 << 30: "2GB", 1536 << 20: "1536MB", 7<<20 + 1024: "7169KB", 6291457: "6291457B"} {
		got := FormatSize(n)
		if back, err := ParseSize(got); got != want || err != nil || back != n {
			t.Errorf("%d: %s, read back as %d %v", n, got, back, err)
		}
	}
}

func TestTemplateResources(t *testing.T) {
	for _, o := range []TemplateOptions{
		{App: "a", Port: 80, Node: "n", Domain: "x.com"},
		{App: "a", Port: 80, Node: "n", Domain: "x.com", Compose: "c.yml", Service: "web"},
	} {
		text := strings.Replace(Template(o), "# resources:", "resources:", 1)
		if m, err := Parse([]byte(text)); err != nil || m.Environments["dev"].Resources == nil {
			t.Errorf("%v\n%s", err, text)
		}
	}
}
