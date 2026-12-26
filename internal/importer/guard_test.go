package importer

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/secrets"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
	_ "github.com/mattn/go-sqlite3"
)

// These tests run the whole import, analysis to redeploy, against a fake
// Docker engine and a fake docker CLI. The engine fails the test on any
// call that could lose data: removing or pruning a volume, removing a
// container with its volumes, or any prune; the CLI fails it on compose
// down, rm, -v or anything renewing volumes.

type fakeEngine struct {
	t          *testing.T
	mu         sync.Mutex
	containers map[string]*types.ContainerJSON
	volumes    map[string]*volume.Volume
	networks   map[string]*network.Inspect
	requests   []string
	created    int
	// While a purge is tested, volume removes are allowed and recorded,
	// and the test checks which went
	purging bool
	removed []string
}

var versioned = regexp.MustCompile(`^/v[0-9.]+`)

func (e *fakeEngine) forbid(r *http.Request, why string) {
	e.t.Errorf("the import made a call that could lose data: %s %s (%s)", r.Method, r.URL.String(), why)
}

func (e *fakeEngine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p := versioned.ReplaceAllString(r.URL.Path, "")
	e.requests = append(e.requests, r.Method+" "+p)
	w.Header().Set("Api-Version", "1.47")
	w.Header().Set("Content-Type", "application/json")
	reply := func(v any) { json.NewEncoder(w).Encode(v) }
	parts := strings.Split(strings.Trim(p, "/"), "/")

	// Everything that destroys data
	switch {
	case strings.HasSuffix(p, "/prune"):
		e.forbid(r, "prune")
		return
	case r.Method == http.MethodDelete && parts[0] == "volumes" && e.purging && len(parts) == 2:
		e.removed = append(e.removed, parts[1])
		delete(e.volumes, parts[1])
		w.WriteHeader(204)
		return
	case r.Method == http.MethodDelete && parts[0] == "volumes":
		e.forbid(r, "volume remove")
		return
	case r.Method == http.MethodDelete && parts[0] == "containers" && (r.URL.Query().Get("v") == "1" || r.URL.Query().Get("v") == "true"):
		e.forbid(r, "container remove with its volumes")
		return
	}

	switch {
	case p == "/_ping":
		w.Write([]byte("OK"))
	case p == "/info":
		reply(map[string]any{"ID": engineID, "Name": "node1"})
	case p == "/containers/json":
		args, _ := filters.FromJSON(r.URL.Query().Get("filters"))
		list := []types.Container{}
		for _, c := range e.containers {
			if !matches(c, args) {
				continue
			}
			mounts := []types.MountPoint{}
			mounts = append(mounts, c.Mounts...)
			list = append(list, types.Container{ID: c.ID, Names: []string{c.Name}, Image: c.Config.Image,
				Labels: c.Config.Labels, State: c.State.Status, Mounts: mounts})
		}
		reply(list)
	case parts[0] == "containers" && parts[1] == "create":
		var body struct {
			container.Config
			HostConfig *container.HostConfig
		}
		json.NewDecoder(r.Body).Decode(&body)
		e.created++
		id := fmt.Sprintf("%064d", e.created)
		cfg := body.Config
		if cfg.Labels == nil {
			cfg.Labels = map[string]string{}
		}
		name := "/" + r.URL.Query().Get("name")
		if name == "/" {
			name = "/helper-" + id[:6]
		}
		e.containers[id] = &types.ContainerJSON{
			ContainerJSONBase: &types.ContainerJSONBase{ID: id, Name: name, HostConfig: body.HostConfig,
				State: &types.ContainerState{Status: "created"}, Image: "sha256:img"},
			Config: &cfg, NetworkSettings: &types.NetworkSettings{},
		}
		reply(map[string]any{"Id": id})
	case parts[0] == "containers" && len(parts) >= 2:
		c := e.find(parts[1])
		if c == nil {
			w.WriteHeader(404)
			reply(map[string]string{"message": "no such container"})
			return
		}
		action := ""
		if len(parts) > 2 {
			action = parts[2]
		}
		switch {
		case r.Method == http.MethodDelete:
			delete(e.containers, c.ID)
			w.WriteHeader(204)
		case action == "json":
			reply(c)
		case action == "start":
			c.State.Status, c.State.Running = "running", true
			c.State.StartedAt = time.Now().Add(-time.Hour).Format(time.RFC3339Nano)
			w.WriteHeader(204)
		case action == "stop":
			c.State.Status, c.State.Running = "exited", false
			w.WriteHeader(204)
		case action == "wait":
			reply(map[string]any{"StatusCode": 0})
		case action == "logs":
			w.Header().Set("Content-Type", "application/vnd.docker.raw-stream")
			w.Write(frame(helperOutput(c.Config.Cmd)))
		default:
			e.t.Errorf("unexpected container call %s %s", r.Method, p)
			w.WriteHeader(404)
		}
	case p == "/volumes":
		list := []*volume.Volume{}
		for _, v := range e.volumes {
			list = append(list, v)
		}
		reply(volume.ListResponse{Volumes: list})
	case p == "/volumes/create":
		var body volume.CreateOptions
		json.NewDecoder(r.Body).Decode(&body)
		if _, ok := e.volumes[body.Name]; ok {
			e.t.Errorf("the import created the volume %s, which already exists", body.Name)
		}
		e.volumes[body.Name] = &volume.Volume{Name: body.Name, Labels: body.Labels}
		reply(e.volumes[body.Name])
	case parts[0] == "volumes" && len(parts) == 2:
		if v := e.volumes[parts[1]]; v != nil {
			reply(v)
			return
		}
		w.WriteHeader(404)
		reply(map[string]string{"message": "no such volume"})
	case p == "/networks/create":
		var body network.CreateRequest
		json.NewDecoder(r.Body).Decode(&body)
		e.networks[body.Name] = &network.Inspect{Name: body.Name, ID: body.Name, Labels: body.Labels}
		reply(map[string]string{"Id": body.Name})
	case p == "/networks":
		list := []network.Inspect{{Name: deploy.Network}}
		for _, n := range e.networks {
			list = append(list, *n)
		}
		reply(list)
	case parts[0] == "networks" && len(parts) == 2 && r.Method == http.MethodDelete:
		delete(e.networks, parts[1])
		w.WriteHeader(204)
	case parts[0] == "networks" && len(parts) == 2:
		if n := e.networks[parts[1]]; n != nil {
			reply(n)
			return
		}
		if parts[1] == deploy.Network {
			reply(network.Inspect{Name: deploy.Network})
			return
		}
		w.WriteHeader(404)
		reply(map[string]string{"message": "no such network"})
	case parts[0] == "networks":
		w.WriteHeader(200)
	case parts[0] == "images" && parts[1] == "create":
		reply(map[string]string{"status": "pulled"})
	case parts[0] == "images":
		reply(types.ImageInspect{ID: "sha256:img", RepoDigests: []string{"nginx@sha256:abc"}})
	default:
		e.t.Errorf("unexpected Docker call %s %s", r.Method, p)
		w.WriteHeader(404)
	}
}

func (e *fakeEngine) find(ref string) *types.ContainerJSON {
	if c := e.containers[ref]; c != nil {
		return c
	}
	for _, c := range e.containers {
		if strings.HasPrefix(c.ID, ref) || c.Name == "/"+ref {
			return c
		}
	}
	return nil
}

func matches(c *types.ContainerJSON, args filters.Args) bool {
	for _, kv := range args.Get("label") {
		k, v, hasValue := strings.Cut(kv, "=")
		got, ok := c.Config.Labels[k]
		if !ok || (hasValue && got != v) {
			return false
		}
	}
	if ids := args.Get("id"); len(ids) > 0 {
		found := false
		for _, id := range ids {
			found = found || strings.HasPrefix(c.ID, id)
		}
		if !found {
			return false
		}
	}
	return true
}

// helperOutput is what Docktrine's busybox helpers print.
func helperOutput(cmd []string) string {
	script := strings.Join(cmd, " ")
	switch {
	case strings.Contains(script, "du -sk"):
		out := ""
		for _, a := range cmd {
			if strings.HasPrefix(a, "/v/") {
				out += "12 " + a + "\n"
			}
		}
		return out + "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/fake 100000000 1 99999999 1% /backups\n"
	case strings.Contains(script, "tar -czf"):
		return "715\n"
	case strings.Contains(script, "gzip -t"):
		out := ""
		for _, a := range cmd[4:] {
			out += "ok " + a + "\n"
		}
		return out
	}
	return ""
}

// frame wraps output as Docker's multiplexed stdout stream.
func frame(s string) []byte {
	header := make([]byte, 8)
	header[0] = 1
	binary.BigEndian.PutUint32(header[4:], uint32(len(s)))
	return append(header, s...)
}

// fakeCLI puts a docker executable on PATH that records each call, and
// fails the test on compose commands that remove containers or volumes.
func fakeCLI(t *testing.T) string {
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	// `compose config` has to answer with a stack
	script := "#!/bin/sh\necho \"$*\" >> " + calls + "\ncase \"$*\" in *' config '*) echo '{\"services\":{}}' ;; esac\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return calls
}

func checkCLI(t *testing.T, calls string) []string {
	data, _ := os.ReadFile(calls)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	for _, line := range lines {
		for _, word := range strings.Fields(line) {
			switch word {
			case "down", "rm", "-v", "--volumes", "prune", "-V", "--renew-anon-volumes", "volume":
				t.Errorf("the import ran `docker %s`, which can remove containers or volumes", line)
			}
		}
	}
	return lines
}

// guardSetup is a Docktrine with one server, the fake engine, whose
// containers and volumes are the fixture's.
func guardSetup(t *testing.T) (*Service, *fakeEngine, *database.DB) {
	t.Helper()
	data, err := os.ReadFile("testdata/portainer-2.45.json")
	if err != nil {
		t.Fatal(err)
	}
	answers := map[string]json.RawMessage{}
	json.Unmarshal(data, &answers)
	engine := &fakeEngine{t: t, containers: map[string]*types.ContainerJSON{}, volumes: map[string]*volume.Volume{}, networks: map[string]*network.Inspect{}}
	for path, body := range answers {
		if strings.HasPrefix(path, "/api/endpoints/1/docker/containers/") && strings.HasSuffix(path, "/json") && !strings.HasSuffix(path, "containers/json") {
			var c types.ContainerJSON
			json.Unmarshal(body, &c)
			engine.containers[c.ID] = &c
		}
	}
	var vols volume.ListResponse
	json.Unmarshal(answers["/api/endpoints/1/docker/volumes"], &vols)
	for _, v := range vols.Volumes {
		engine.volumes[v.Name] = v
	}
	srv := httptest.NewServer(engine)
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	t.Setenv("CONFIG_PATH", dir)
	t.Setenv("DOCKTRINE_BACKUPS_DIR", "/var/lib/docktrine-test/backups")
	db, err := database.NewDatabaseConnection()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	// Only the fake engine: the local server can't be reached here
	if err := db.CreateServer(&database.Server{Name: "node1", Host: "tcp://" + strings.TrimPrefix(srv.URL, "http://")}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM servers WHERE name = 'local'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE servers SET is_default = 1 WHERE name = 'node1'`); err != nil {
		t.Fatal(err)
	}
	box, err := secrets.LoadBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	return New(db, deploy.New(db, box, deploy.Config{}), box), engine, db
}

func analyzeFixture(t *testing.T, s *Service) *Plan {
	t.Helper()
	srv := fakePortainer(t, "testdata/portainer-2.45.json")
	plan, err := s.Analyze(context.Background(), AnalyzeRequest{URL: srv.URL, Token: "ptr_test"})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func waitRun(t *testing.T, s *Service, id string) *Run {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		if r := s.GetRun(id); r != nil && r.Status != RunRunning {
			return r
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the import didn't finish")
	return nil
}

func TestAdoptingChangesNothingOnTheNode(t *testing.T) {
	s, engine, db := guardSetup(t)
	plan := analyzeFixture(t, s)
	sel := []Selection{}
	for _, name := range []string{"pimport-app", "pimport-binds", "pimport-solo"} {
		it := itemNamed(t, plan, name)
		if it.Status != StatusReady {
			t.Fatalf("%s: %s %v", name, it.Status, it.Reasons)
		}
		sel = append(sel, Selection{Key: it.Key})
	}

	engine.mu.Lock()
	engine.requests = nil
	engine.mu.Unlock()
	run, err := s.Apply(ApplyRequest{PlanID: plan.ID, Items: sel}, "tester", true)
	if err != nil {
		t.Fatal(err)
	}
	run = waitRun(t, s, run.ID)
	for _, it := range run.Items {
		if it.Status != ItemDone {
			t.Fatalf("%s: %s %s", it.Name, it.Status, it.Message)
		}
	}
	// Taking over only reads the node
	for _, r := range engine.requests {
		if !strings.HasPrefix(r, "GET ") && !strings.HasPrefix(r, "HEAD ") {
			t.Errorf("adopting sent %s", r)
		}
	}

	env, err := db.GetEnvironment("pimport-app", "prod")
	if err != nil || env == nil || env.Adoption == nil {
		t.Fatalf("environment %+v, %v", env, err)
	}
	if env.Adoption.Project != "pimport-app" || len(env.Adoption.Containers) != 3 ||
		strings.Join(env.Adoption.Volumes, ",") != "pimport-app_dbdata,pimport-app_content" {
		t.Errorf("adoption %+v", env.Adoption)
	}
	dep, _ := db.GetDeployment(*env.CurrentDeploymentID)
	if dep.Status != database.DeploymentSucceeded || !strings.Contains(dep.Log, "Nothing was restarted") {
		t.Errorf("deployment %s: %s", dep.Status, dep.Log)
	}
	values, _ := db.GetSecretValues("pimport-app", "prod")
	if _, ok := values["DB_PASSWORD"]; !ok {
		t.Error("DB_PASSWORD wasn't stored as a secret")
	}

	// Applying the same plan again does nothing twice
	if _, err := s.Apply(ApplyRequest{PlanID: plan.ID, Items: sel[:1]}, "tester", true); err == nil || !strings.Contains(err.Error(), "already imported") {
		t.Errorf("second apply: %v", err)
	}
	again := analyzeFixture(t, s)
	if it := itemNamed(t, again, "pimport-app"); it.Status != StatusImported {
		t.Errorf("second analysis: %s", it.Status)
	}
}

func TestRedeployBacksUpFirstAndKeepsVolumes(t *testing.T) {
	calls := fakeCLI(t)
	s, engine, db := guardSetup(t)
	plan := analyzeFixture(t, s)
	app, solo := itemNamed(t, plan, "pimport-app"), itemNamed(t, plan, "pimport-solo")

	run, err := s.Apply(ApplyRequest{PlanID: plan.ID, Items: []Selection{
		{Key: app.Key, Mode: ModeRedeploy, Hostnames: []string{}},
		{Key: solo.Key, Mode: ModeRedeploy},
	}}, "tester", true)
	if err != nil {
		t.Fatal(err)
	}
	run = waitRun(t, s, run.ID)
	for _, it := range run.Items {
		if it.Status != ItemDone || it.BackupID == nil || it.DeploymentID == nil {
			t.Fatalf("%s: %s %s\n%s", it.Name, it.Status, it.Message, strings.Join(it.Log, "\n"))
		}
		if !strings.Contains(strings.Join(it.Log, "\n"), "read back whole") {
			t.Errorf("%s wasn't checked after its backup:\n%s", it.Name, strings.Join(it.Log, "\n"))
		}
		b, _ := db.GetBackup(*it.BackupID)
		if b == nil || b.Status != database.BackupSucceeded || len(b.Items) != len(it.Volumes) {
			t.Errorf("%s: backup %+v", it.Name, b)
		}
	}

	// Compose ran under the stack's own project, and only pulled and up'd
	lines := checkCLI(t, calls)
	ups := 0
	for _, l := range lines {
		if strings.Contains(l, " up ") {
			ups++
			if !strings.Contains(l, "--project-name pimport-app ") {
				t.Errorf("compose up without the stack's project: %s", l)
			}
		}
	}
	if ups != 1 {
		t.Errorf("compose up ran %d times: %v", ups, lines)
	}

	// The backup came before anything was replaced
	engine.mu.Lock()
	defer engine.mu.Unlock()
	for _, name := range []string{"pimport-app_dbdata", "pimport-app_content", "pimport-solo-data"} {
		if engine.volumes[name] == nil {
			t.Errorf("volume %s is gone", name)
		}
	}
	created := false
	for _, c := range engine.containers {
		if c.Name == fmt.Sprintf("/pimport-solo-%d", *run.Items[1].DeploymentID) {
			created = true
			if strings.Join(c.HostConfig.Binds, ",") != "pimport-solo-data:/usr/share/nginx/html" {
				t.Errorf("the new container mounts %v", c.HostConfig.Binds)
			}
		}
		if c.Name == "/pimport-solo" {
			t.Error("the adopted container is still there after its replacement started")
		}
	}
	if !created {
		t.Error("the solo container wasn't redeployed")
	}
}

func TestPurgeKeepsAdoptedVolumes(t *testing.T) {
	// The fixture's volumes all predate the adoption
	s, engine, db := guardSetup(t)
	plan := analyzeFixture(t, s)
	app := itemNamed(t, plan, "pimport-app")
	run, err := s.Apply(ApplyRequest{PlanID: plan.ID, Items: []Selection{{Key: app.Key}}}, "tester", true)
	if err != nil {
		t.Fatal(err)
	}
	if run = waitRun(t, s, run.ID); run.Items[0].Status != ItemDone {
		t.Fatalf("%s: %s", run.Items[0].Status, run.Items[0].Message)
	}

	// A volume Docktrine made for the stack after taking it over
	engine.mu.Lock()
	engine.volumes["pimport-app_cache"] = &volume.Volume{Name: "pimport-app_cache",
		CreatedAt: time.Now().Add(time.Hour).Format(time.RFC3339Nano),
		Labels:    map[string]string{"com.docker.compose.project": "pimport-app"}}
	engine.purging = true
	engine.mu.Unlock()

	env, err := db.GetEnvironment("pimport-app", "prod")
	if err != nil || env == nil {
		t.Fatal(env, err)
	}
	purged, err := s.deployer.Destroy(env, true, false, false)
	if err != nil {
		t.Fatal(err)
	}

	engine.mu.Lock()
	defer engine.mu.Unlock()
	if strings.Join(engine.removed, ",") != "pimport-app_cache" || strings.Join(purged.Removed, ",") != "pimport-app_cache" {
		t.Errorf("removed %v, reported %v", engine.removed, purged.Removed)
	}
	for _, name := range []string{"pimport-app_dbdata", "pimport-app_content"} {
		if engine.volumes[name] == nil {
			t.Errorf("adopted volume %s was deleted", name)
		}
		if !contains(purged.Kept, name) {
			t.Errorf("%s isn't listed as kept: %v", name, purged.Kept)
		}
	}
}
