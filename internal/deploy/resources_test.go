package deploy

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types/container"
)

func TestApplyResources(t *testing.T) {
	host := &container.HostConfig{}
	applyResources(manifest.Resources{Memory: "512MB", CPUs: 0.1}, host)
	if host.Memory != 512<<20 || host.NanoCPUs != 1e8 || host.MemorySwap != 0 {
		t.Errorf("%+v", host.Resources)
	}
}

func TestLimitService(t *testing.T) {
	both := manifest.Resources{Memory: "512MB", CPUs: 1.5}
	for name, c := range map[string]struct {
		svc  map[string]any
		r    manifest.Resources
		want string
		err  string
	}{
		"none":         {map[string]any{}, both, "map[cpus:1.5 mem_limit:536870912]", ""},
		"only memory":  {map[string]any{"cpus": 3.0}, manifest.Resources{Memory: "512MB"}, "map[cpus:3 mem_limit:536870912]", ""},
		"deploy":       {map[string]any{"deploy": map[string]any{"resources": map[string]any{"limits": map[string]any{"memory": "1024", "pids": 5}}}}, both, "map[cpus:1.5 deploy:map[resources:map[limits:map[cpus:1.5 memory:536870912 pids:5]]] mem_limit:536870912]", ""},
		"less swap":    {map[string]any{"memswap_limit": "1048576"}, both, "map[cpus:1.5 mem_limit:536870912]", ""},
		"no swap":      {map[string]any{"memswap_limit": -1}, both, "map[cpus:1.5 mem_limit:536870912 memswap_limit:-1]", ""},
		"quota":        {map[string]any{"cpu_quota": 50000, "cpu_period": "100000"}, both, "map[cpus:1.5 mem_limit:536870912]", ""},
		"reserves":     {map[string]any{"mem_reservation": "1073741824"}, both, "", "reserves 1GB of memory"},
		"reserves cpu": {map[string]any{"deploy": map[string]any{"resources": map[string]any{"reservations": map[string]any{"cpus": "2"}}}}, both, "", "reserves 2 CPUs"},
	} {
		err := limitService(c.svc, c.r)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: %v", name, err)
			}
		} else if got := fmt.Sprint(c.svc); err != nil || got != c.want {
			t.Errorf("%s: %s %v", name, got, err)
		}
	}
}

// Compose takes what comes out, whichever way the file limits a service.
func TestLimitStackThroughCompose(t *testing.T) {
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("docker compose is not installed")
	}
	root := t.TempDir()
	write := func(name, data string) string {
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	file := write("compose.yml", `
services:
  plain: {image: busybox}
  old: {image: busybox, mem_limit: 1g, memswap_limit: 1g, cpus: 3}
  new: {image: busybox, deploy: {resources: {limits: {memory: 2g, cpus: "3"}}}}
  kept: {image: busybox, mem_limit: 64m}
  debug: {image: busybox, profiles: [debug]}
`)
	own := manifest.Resources{Memory: "1.5GB", CPUs: 0.5}
	tgt := target{spec: &manifest.Spec{Resources: &manifest.Resources{Services: map[string]manifest.Resources{"plain": own, "old": own, "new": own, "debug": own}}}}
	args := []string{"compose", "-p", "x", "-f", file}
	resolve := func() ([]byte, error) {
		return resolveStack(context.Background(), os.Environ(), args, root, root, func(doc map[string]any) error {
			return tgt.limitStack(doc, map[string]any{"debug": map[string]any{}}, quiet{})
		})
	}
	out, err := resolve()
	if err != nil {
		t.Fatal(err)
	}
	doc, err := composeConfig(context.Background(), os.Environ(), []string{"compose", "-p", "x", "-f", write("resolved.json", string(out))})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"plain": "1610612736 0.5", "old": "1610612736 0.5", "new": "1610612736 0.5", "kept": "67108864 0"} {
		svc, _ := doc["services"].(map[string]any)[name].(map[string]any)
		memory, cpus := fileLimits(svc)
		if got := fmt.Sprint(memory, " ", cpus); got != want {
			t.Errorf("%s: %s, want %s: %v", name, got, want, svc)
		}
	}
	tgt.spec.Resources.Services["wrker"] = own
	if _, err := resolve(); err == nil || !strings.Contains(err.Error(), `"wrker" is not a service`) {
		t.Errorf("a service that isn't there: %v", err)
	}
}

func TestLimitsCheck(t *testing.T) {
	needs := &Requirements{Variants: []RequirementVariant{{MemoryMB: 1024}}}
	for _, c := range []struct {
		r      *manifest.Resources
		needs  *Requirements
		status string
		says   string
	}{
		{&manifest.Resources{Memory: "2GB", CPUs: 4}, needs, CheckOK, "At most 2GB of memory, 4 CPUs."},
		{&manifest.Resources{CPUs: 4.5}, nil, CheckFailed, "4.5 CPUs, and n1 has 4"},
		{&manifest.Resources{Services: map[string]manifest.Resources{"web": {CPUs: 8}, "db": {CPUs: 1}}}, nil, CheckFailed, "8 CPUs for web, and"},
		{&manifest.Resources{Memory: "9GB"}, nil, CheckWarning, "limits nothing"},
		{&manifest.Resources{Memory: "512MB"}, needs, CheckWarning, "It needs 1 GB and may use 512MB"},
	} {
		got := limitsCheck(PreflightRequest{Resources: c.r, Requirements: c.needs}, "n1", 4, 8192)
		if got == nil || got.Status != c.status || !strings.Contains(got.Detail, c.says) {
			t.Errorf("%s: %+v", c.r.Describe(), got)
		}
	}
	if limitsCheck(PreflightRequest{}, "n1", 4, 8192) != nil {
		t.Error("a check without limits")
	}
}

func TestReadStats(t *testing.T) {
	var s container.StatsResponse
	s.MemoryStats.Usage, s.MemoryStats.Stats = 100<<20, map[string]uint64{"inactive_file": 30 << 20}
	s.CPUStats.OnlineCPUs = 4
	s.PreCPUStats.SystemUsage, s.CPUStats.SystemUsage = 1e9, 5e9
	s.PreCPUStats.CPUUsage.TotalUsage, s.CPUStats.CPUUsage.TotalUsage = 1e9, 2.5e9
	u := ContainerUse{}
	readStats(s, &u)
	if u.Memory == nil || *u.Memory != 70<<20 || u.CPUs == nil || math.Abs(*u.CPUs-1.5) > 1e-9 {
		t.Errorf("%v %v", u.Memory, u.CPUs)
	}
	// Stopped between the list and here
	u = ContainerUse{}
	if readStats(container.StatsResponse{}, &u); u.Memory != nil || u.CPUs != nil {
		t.Errorf("empty stats read as use: %+v", u)
	}
}

func TestCPULimit(t *testing.T) {
	for want, r := range map[float64]container.Resources{0: {}, 1.5: {NanoCPUs: 15e8}, 0.5: {CPUQuota: 50000}, 2: {CPUQuota: 50000, CPUPeriod: 25000}} {
		if got := cpuLimit(&container.HostConfig{Resources: r}); got != want {
			t.Errorf("%+v: %v", r, got)
		}
	}
}
