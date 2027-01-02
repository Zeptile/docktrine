package deploy

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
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

func TestFileLimitsQuota(t *testing.T) {
	for _, c := range []struct {
		svc  map[string]any
		want float64
	}{
		{map[string]any{"cpu_quota": 50000}, 0.5},
		{map[string]any{"cpu_quota": "50000", "cpu_period": 25000}, 2},
		{map[string]any{"cpu_quota": -1}, 0},
		{map[string]any{"cpu_quota": "${QUOTA}"}, 0},
		{map[string]any{"cpu_quota": 50000, "cpus": 3}, 3},
	} {
		if _, got := fileLimits(c.svc); got != c.want {
			t.Errorf("%v: %v", c.svc, got)
		}
	}
}

// A node with so many CPUs, whose clock is 10 minutes ahead. An OOM event
// is there for who asks for a time that ends after it began.
func fakeNode(t *testing.T, name string, cpus int) *database.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Api-Version", "1.47")
		switch {
		case strings.HasSuffix(r.URL.Path, "/info"):
			json.NewEncoder(w).Encode(map[string]any{"NCPU": cpus, "MemTotal": 8 << 30, "SystemTime": time.Now().Add(10 * time.Minute).Format(time.RFC3339Nano)})
		case strings.HasSuffix(r.URL.Path, "/events"):
			since, _ := strconv.ParseFloat(r.URL.Query().Get("since"), 64)
			until, _ := strconv.ParseFloat(r.URL.Query().Get("until"), 64)
			if since > until {
				http.Error(w, `{"message": "since is after until"}`, 400)
				return
			}
			fmt.Fprintln(w, `{"Type": "container", "Action": "oom"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return &database.Server{Name: name, Host: "tcp://" + srv.Listener.Addr().String()}
}

func TestHadOOMByTheNodesClock(t *testing.T) {
	cli, err := connect(fakeNode(t, "n1", 4))
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	in := container.InspectResponse{ContainerJSONBase: &container.ContainerJSONBase{ID: "a", Created: time.Now().Add(595 * time.Second).UTC().Format(time.RFC3339Nano)}}
	if !hadOOM(context.Background(), cli, in) {
		t.Error("missed on a node whose clock is ahead")
	}
}

// Every replica's node is looked at, whatever the order, but for extra ones.
func TestReplicaCPUs(t *testing.T) {
	big, small := fakeNode(t, "big", 4), fakeNode(t, "small", 2)
	check := func(spec *manifest.Spec, vars map[string]string, extra bool) error {
		r := &replicaRun{dep: &database.Deployment{Spec: spec}, servers: map[string]*database.Server{"big": big, "small": small},
			sched: &Schedule{Replicas: []Placed{{Server: "big"}, {Server: "small", Extra: extra}}}}
		return r.checkCPUs(context.Background(), vars)
	}
	image := &manifest.Spec{Image: "nginx", Resources: &manifest.Resources{CPUs: 3}}
	if err := check(image, nil, false); err == nil || !strings.Contains(err.Error(), "more than small has") {
		t.Errorf("3 CPUs with a node of 2: %v", err)
	}
	if err := check(image, nil, true); err != nil {
		t.Errorf("an extra replica's node: %v", err)
	}
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("docker compose is not installed")
	}
	stack := &manifest.Spec{App: "x", Environment: "p", Compose: "services:\n  web: {image: nginx}\n  debug: {image: nginx, profiles: [debug]}\n",
		Resources: &manifest.Resources{Services: map[string]manifest.Resources{"web": {CPUs: 1}, "debug": {CPUs: 3}}}}
	if err := check(stack, nil, false); err != nil {
		t.Errorf("a profile that's off: %v", err)
	}
	if err := check(stack, map[string]string{"COMPOSE_PROFILES": "debug"}, false); err == nil || !strings.Contains(err.Error(), "3 CPUs for debug") {
		t.Errorf("a profile that's on: %v", err)
	}
}

func TestLimitsCheckProfiles(t *testing.T) {
	req := PreflightRequest{Resources: &manifest.Resources{Services: map[string]manifest.Resources{"debug": {CPUs: 8}}}, Profiles: map[string][]string{"debug": {"debug", "dev"}}}
	if got := limitsCheck(req, "n1", 4, 8192); got != nil {
		t.Errorf("off: %+v", got)
	}
	for _, on := range []string{"dev", "x, debug", "*"} {
		req.Variables = map[string]string{"COMPOSE_PROFILES": on}
		if got := limitsCheck(req, "n1", 4, 8192); got == nil || got.Status != CheckFailed {
			t.Errorf("%s: %+v", on, got)
		}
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
