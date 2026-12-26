package deploy

import (
	"reflect"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
)

func TestApplySecurity(t *testing.T) {
	pids := func(n int64) *int64 { return &n }
	noNew := []string{"no-new-privileges:true"}
	for name, c := range map[string]struct {
		s     manifest.Security
		binds []string
		user  string
		want  container.HostConfig
	}{
		"docker":      {s: manifest.Security{Profile: "docker"}},
		"docker pids": {s: manifest.Security{Profile: "docker", Pids: 9}, want: container.HostConfig{Resources: container.Resources{PidsLimit: pids(9)}}},
		"default": {s: manifest.Security{Profile: "default"},
			want: container.HostConfig{CapDrop: []string{"NET_RAW"}, SecurityOpt: noNew, Resources: container.Resources{PidsLimit: pids(2048)}}},
		"no name": {s: manifest.Security{},
			want: container.HostConfig{CapDrop: []string{"NET_RAW"}, SecurityOpt: noNew, Resources: container.Resources{PidsLimit: pids(2048)}}},
		"default with NET_RAW": {s: manifest.Security{Profile: "default", CapAdd: []string{"cap_net_raw"}},
			want: container.HostConfig{SecurityOpt: noNew, Resources: container.Resources{PidsLimit: pids(2048)}}},
		"strict": {s: manifest.Security{Profile: "strict", User: "101", Writable: []string{"/run"}}, user: "101",
			want: container.HostConfig{CapDrop: []string{"ALL"}, SecurityOpt: noNew, ReadonlyRootfs: true,
				Tmpfs:     map[string]string{"/tmp": "mode=1777", "/run": "mode=1777"},
				Resources: container.Resources{PidsLimit: pids(1024)}}},
		"strict root, /tmp a volume": {s: manifest.Security{Profile: "strict", User: "root", CapAdd: []string{"cap_chown"}, Pids: 5},
			binds: []string{"shop-tmp:/tmp/"}, user: "root",
			want: container.HostConfig{Binds: []string{"shop-tmp:/tmp/"}, CapDrop: []string{"ALL"}, CapAdd: []string{"CHOWN"}, SecurityOpt: noNew,
				ReadonlyRootfs: true, Tmpfs: map[string]string{}, Resources: container.Resources{PidsLimit: pids(5)}}},
	} {
		config, host := &container.Config{}, &container.HostConfig{Binds: c.binds}
		applySecurity(c.s, config, host)
		if !reflect.DeepEqual(*host, c.want) || config.User != c.user {
			t.Errorf("%s: user %q, %+v", name, config.User, *host)
		}
		// Whatever the profile, a shell in it isn't one on the node
		info := types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{HostConfig: host}, Config: config}
		if r := ContainerHostAccess(info); len(r) > 0 {
			t.Errorf("%s: %v", name, r)
		}
	}
	added := types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{HostConfig: &container.HostConfig{CapAdd: []string{"CHOWN", "SYS_ADMIN"}}}, Config: &container.Config{}}
	if len(ContainerHostAccess(added)) == 0 {
		t.Error("SYS_ADMIN isn't host access")
	}
}

// Which profile a deploy gets, by what it says and what's there.
func TestWithSecurity(t *testing.T) {
	d, db := schedulerFixture(t)
	spec := func(env string, s *manifest.Security) *manifest.Spec {
		return &manifest.Spec{App: "shop", Environment: env, Node: "n1", Image: "nginx", Security: s}
	}
	for name, s := range map[string]*manifest.Security{"old": nil, "hard": {Profile: "strict", User: "101", Writable: []string{"/run"}}} {
		env, err := db.UpsertEnvironment(spec(name, s))
		if err != nil {
			t.Fatal(err)
		}
		dep, err := db.CreateDeployment(env, spec(name, s), "x")
		if err != nil {
			t.Fatal(err)
		}
		if err := db.SetCurrentDeployment(env.ID, dep.ID); err != nil {
			t.Fatal(err)
		}
	}
	// Its first deploy failed
	if _, err := db.UpsertEnvironment(spec("failed", &manifest.Security{Profile: "strict"})); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		env  string
		s    *manifest.Security
		want string
	}{
		{"new", nil, "default"},
		{"new", &manifest.Security{Pids: 9}, "default, 9 processes"},
		{"preview-x", nil, "default"},
		{"failed", nil, "default"},
		{"old", nil, "docker"},
		{"old", &manifest.Security{Profile: "strict"}, "strict"},
		{"hard", nil, "strict, as user 101, writable /run"},
		{"hard", &manifest.Security{Profile: "docker"}, "docker"},
	} {
		in := spec(c.env, c.s)
		out, err := d.withSecurity(in)
		if err != nil {
			t.Errorf("%s: %v", c.env, err)
			continue
		}
		if got := out.Security.Describe(); got != c.want || out.Security.Profile == "" {
			t.Errorf("%s: %s, want %s", c.env, got, c.want)
		}
		if in.Security != c.s {
			t.Errorf("%s: the caller's spec changed", c.env)
		}
	}
	clash := spec("hard", nil)
	clash.Volumes = []string{"run:/run"}
	if _, err := d.withSecurity(clash); err == nil {
		t.Error("a volume over a kept writable directory is accepted")
	}
	// Stacks the same; one that an import took over keeps Docker's settings
	stack := &manifest.Spec{App: "shop", Environment: "stack", Node: "n1", Compose: "services: {web: {image: nginx}}"}
	if out, err := d.withSecurity(stack); err != nil || out.Security.Describe() != "default" {
		t.Errorf("a new stack: %+v %v", out, err)
	}
	if _, _, err := d.Adopt(stack, &database.Adoption{From: "portainer", Key: "k", Project: "old", Kind: "compose"}, "x", nil); err != nil {
		t.Fatal(err)
	}
	stack.Security = nil
	if out, err := d.withSecurity(stack); err != nil || out.Security.Describe() != "docker" {
		t.Errorf("an adopted stack: %+v %v", out, err)
	}
}
