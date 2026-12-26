package deploy

import (
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/runchecks"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
)

// What scripts/test-container-checks.sh can't show with real containers:
// one that's been there for a day, and deployments from before the record.
func TestJudgeContainers(t *testing.T) {
	now := time.Now()
	stack := &database.Deployment{ID: 7, App: "shop", Environment: "production"}
	j := &runs{deployments: map[int64]*database.Deployment{7: stack}, now: now}
	judge := func(age time.Duration, labels map[string]string, host container.HostConfig, mounts ...types.MountPoint) string {
		t.Helper()
		c, err := j.judge(&types.ContainerJSON{
			ContainerJSONBase: &types.ContainerJSONBase{ID: "x", Name: "/x", HostConfig: &host,
				State: &container.State{StartedAt: now.Add(-age).UTC().Format(time.RFC3339Nano)}},
			Config: &container.Config{Labels: labels},
			Mounts: mounts,
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if c == nil {
			return ""
		}
		return c.Status + ": " + c.Note
	}
	helper := map[string]string{LabelRole: "helper"}
	onHost := container.HostConfig{NetworkMode: "host"}
	if got := judge(time.Hour, helper, onHost); got != "" {
		t.Errorf("a helper at work: %s", got)
	}
	if got := judge(25*time.Hour, helper, onHost); !strings.HasPrefix(got, "foreign: ") || !strings.Contains(got, "over a day") {
		t.Errorf("one that stayed: %q", got)
	}
	if got := judge(25*time.Hour, helper, container.HostConfig{}); got != "" {
		t.Errorf("one that stayed and reaches nothing: %s", got)
	}
	if got := judge(time.Hour, map[string]string{LabelRole: "nothing-known"}, onHost); !strings.HasPrefix(got, "foreign: ") {
		t.Errorf("a role there isn't: %q", got)
	}
	db := map[string]string{LabelRole: "database"}
	if got := judge(48*time.Hour, db, container.HostConfig{}, types.MountPoint{Type: "bind", Source: DatabasesDir() + "/d86b", RW: true}); got != "" {
		t.Errorf("a managed database with its snapshots: %s", got)
	}
	if got := judge(48*time.Hour, db, container.HostConfig{}, types.MountPoint{Type: "bind", Source: "/etc", RW: true}); !strings.HasPrefix(got, "foreign: ") {
		t.Errorf("one with another directory: %q", got)
	}
	// No spec is as little known as a stack without the record
	shop := map[string]string{LabelApp: "shop", LabelEnv: "production", LabelDeployment: "7"}
	if got := judge(time.Hour, shop, onHost); !strings.HasPrefix(got, "unknown: ") {
		t.Errorf("not recorded: %q", got)
	}
}

func TestSpecGives(t *testing.T) {
	spec := &manifest.Spec{App: "shop", Environment: "prod", Security: &manifest.Security{Profile: manifest.ProfileStrict},
		Volumes: []string{"data:/data", "old:/old:ro", "/srv/:/srv:z,ro"}}
	g := specGives(spec, newWorkload("shop", "prod", &database.Adoption{Volumes: []string{"old"}}))
	want := []runchecks.Mount{{Volume: "shop-prod-data", Write: true}, {Volume: "old"}, {Path: "/srv"}}
	if len(g.Mounts) != len(want) {
		t.Fatalf("%+v", g.Mounts)
	}
	for i := range want {
		if g.Mounts[i] != want[i] {
			t.Errorf("%+v, want %+v", g.Mounts[i], want[i])
		}
	}
	if g.Root || g.Writable || g.NewPrivileges || len(g.Capabilities) > 0 || g.Pids != strictPids {
		t.Errorf("strict gives %+v", g)
	}
}
