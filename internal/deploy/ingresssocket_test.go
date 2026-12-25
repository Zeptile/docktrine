package deploy

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
	"github.com/docker/go-connections/nat"
)

func TestIngressSocketFromMounts(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mounts []types.MountPoint
		want   string
	}{
		{"before the filter", []types.MountPoint{{Type: mount.TypeBind, Source: "/var/run/docker.sock", Destination: "/var/run/docker.sock"}}, SocketDirect},
		{"Docker's socket elsewhere", []types.MountPoint{{Type: mount.TypeBind, Source: "/run/docker.sock", Destination: "/x"}}, SocketDirect},
		{"the filter's", []types.MountPoint{{Type: mount.TypeVolume, Name: socketVolume, Destination: socketDir}}, SocketFiltered},
		{"both", []types.MountPoint{{Type: mount.TypeVolume, Name: socketVolume, Destination: socketDir},
			{Type: mount.TypeBind, Source: "/var/run/docker.sock", Destination: "/var/run/docker.sock"}}, SocketDirect},
		{"neither", nil, SocketUnknown},
	} {
		if got := ingressSocket(types.ContainerJSON{Mounts: tt.mounts}); got != tt.want {
			t.Errorf("%s: %s, want %s", tt.name, got, tt.want)
		}
	}
}

// TestIngressSocket puts a real Traefik behind the filter on a throwaway
// node, which wg/socket-test.sh starts:
//
//	DOCKTRINE_INGRESS_TEST_HOST  the node's Docker
//	DOCKTRINE_INGRESS_TEST_URL   its port 8880
//	DOCKTRINE_INGRESS_TEST_IMAGE the agent's image, on the node already
func TestIngressSocket(t *testing.T) {
	host, url, image := os.Getenv("DOCKTRINE_INGRESS_TEST_HOST"), os.Getenv("DOCKTRINE_INGRESS_TEST_URL"), os.Getenv("DOCKTRINE_INGRESS_TEST_IMAGE")
	if host == "" {
		t.Skip("needs a throwaway node: wg/socket-test.sh")
	}
	ctx := context.Background()
	n := &socketNode{t: t, url: url}
	server := &database.Server{Name: "node", Host: host}
	var err error
	if n.cli, err = connect(server); err != nil {
		t.Fatal(err)
	}
	defer n.cli.Close()
	if err := ensureNetwork(ctx, n.cli); err != nil {
		t.Fatal(err)
	}
	d := New(nil, nil, Config{AgentImage: image})

	// An ingress from before the filter
	n.run(IngressContainer, &container.Config{Image: IngressImage, Cmd: []string{"--providers.docker=true",
		"--providers.docker.exposedbydefault=false", "--providers.docker.network=" + Network, "--entrypoints.web.address=:80"},
		Labels: map[string]string{LabelRole: "ingress"}},
		&container.HostConfig{NetworkMode: Network, Binds: []string{"/var/run/docker.sock:/var/run/docker.sock:ro"},
			PortBindings: nat.PortMap{"80/tcp": {{HostPort: "8880"}}}})
	n.app("one-a", "one", nil)
	n.routed("one", "one-a", 20*time.Second)
	if s := InspectIngress(ctx, n.cli); s.Socket != SocketDirect || s.Status != "running" || s.Binding.Port != 8880 {
		t.Errorf("before the switch: %+v", s)
	}

	// An image that isn't a filter: the ingress stays
	before := n.id(IngressContainer)
	socketWait = 3 * time.Second
	if err := New(nil, nil, Config{AgentImage: IngressImage}).InstallIngress(server, IngressOptions{Port: 8880}); err == nil {
		t.Error("the switch went ahead without a filter")
	} else {
		t.Logf("refused: %v", err)
	}
	if n.id(IngressContainer) != before || n.exists(SocketContainer) {
		t.Error("a failed switch changed something")
	}
	n.routed("one", "one-a", 0)

	socketWait = 20 * time.Second
	if err := d.InstallIngress(server, IngressOptions{Port: 8880}); err != nil {
		t.Fatal(err)
	}
	n.routed("one", "one-a", 20*time.Second)
	if s := InspectIngress(ctx, n.cli); s.Socket != SocketFiltered || s.Status != "running" || s.Binding.Port != 8880 {
		t.Errorf("after the switch: %+v", s)
	}

	t.Run("limits", func(t *testing.T) {
		for _, name := range []string{SocketContainer, IngressContainer} {
			out, _, _, err := execOutput(ctx, n.cli, name, "cat", "/proc/1/status")
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"CapPrm:\t0000000000000000", "CapEff:\t0000000000000000", "CapBnd:\t0000000000000000", "NoNewPrivs:\t1"} {
				if !strings.Contains(out, want) {
					t.Errorf("%s: no %q in\n%s", name, want, out)
				}
			}
			for _, dir := range []string{"/", "/tmp", "/usr/bin"} {
				if _, errOut, code, _ := execOutput(ctx, n.cli, name, "touch", dir+"/x"); code == 0 || !strings.Contains(errOut, "Read-only") {
					t.Errorf("%s can write to %s (%d %s)", name, dir, code, errOut)
				}
			}
		}
		if _, errOut, code, _ := execOutput(ctx, n.cli, IngressContainer, "touch", socketDir+"/x"); code == 0 || !strings.Contains(errOut, "Read-only") {
			t.Errorf("the ingress can write beside the socket (%d %s)", code, errOut)
		}
		out, _, _, _ := execOutput(ctx, n.cli, SocketContainer, "ls", "/sys/class/net")
		for _, i := range strings.Fields(out) {
			// The kernel puts its own tunnel stubs in every namespace
			if strings.HasPrefix(i, "eth") {
				t.Errorf("the filter has a network: %s", out)
			}
		}
		if _, _, code, _ := execOutput(ctx, n.cli, IngressContainer, "ls", dockerSocketPath); code == 0 {
			t.Error("the ingress still has Docker's socket")
		}
		vols, err := n.cli.VolumeList(ctx, volume.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range vols.Volumes {
			if v.Name != socketVolume {
				t.Errorf("a volume is left: %s", v.Name)
			}
		}
	})

	t.Run("requests from the ingress", func(t *testing.T) {
		n.t = t
		app := n.id("one-a")
		// nc closes its side with its input, which cancels a request that
		// Docker is still answering: hold it open for those
		ask := func(method, target, hold string) string {
			t.Helper()
			out, errOut, _, err := execOutput(ctx, n.cli, IngressContainer, "sh", "-c",
				fmt.Sprintf(`{ printf '%s %s HTTP/1.0\r\nHost: docker\r\n\r\n'; sleep %s; } | timeout 5 nc local:%s`, method, target, hold, socketPath))
			if err != nil || out == "" {
				t.Fatalf("%s %s: %q %v", method, target, errOut, err)
			}
			return out
		}
		if out := ask("GET", "/containers/"+app+"/json", "2"); !strings.Contains(out, "200 OK") || !strings.Contains(out, "one-a") {
			t.Errorf("reading a container: %s", out)
		} else if strings.Contains(out, "SECRET") || strings.Contains(out, "Cmd") || strings.Contains(out, "Mounts") {
			t.Errorf("it says too much: %s", out)
		}
		for _, r := range []string{"GET /info", "GET /images/json", "GET /containers/" + app + "/logs?stdout=1", "GET /containers/" + app + "/archive?path=/",
			"POST /containers/create", "POST /containers/" + app + "/exec", "POST /containers/" + app + "/stop", "POST /containers/" + app + "/restart",
			"DELETE /containers/" + app + "?force=1", "PUT /containers/" + app + "/archive?path=/", "POST /containers/prune", "GET /volumes", "GET /networks", "GET /events"} {
			method, target, _ := strings.Cut(r, " ")
			for _, v := range []string{"", "/v1.54"} {
				if out := ask(method, v+target, "0"); !strings.HasPrefix(out, "HTTP/1.0 403") {
					t.Errorf("%s %s%s: %s", method, v, target, out)
				}
			}
		}
		if n.id("one-a") != app {
			t.Error("the app changed")
		}
	})
	n.t = t

	// Apps come, go and are replaced
	n.app("two-a", "two", nil)
	n.routed("two", "two-a", 10*time.Second)
	n.app("one-b", "one", nil)
	n.routed("one", "one-b", 10*time.Second)
	n.remove("one-a")
	n.gone("one", "one-a")
	n.routed("one", "one-b", 0)
	n.remove("two-a")
	n.gone("two", "two-a")

	// The deploy's own check, which asks the ingress
	if servers, err := ingressServers(ctx, n.cli, "one@docker"); err != nil || len(servers) != 1 {
		t.Errorf("the ingress says it routes one to %v (%v)", servers, err)
	}

	// Routed once it's healthy, not before
	// (whoami -h exits 0, an option it doesn't know 2)
	n.app("slow-a", "slow", &container.HealthConfig{Test: []string{"CMD", "/whoami", "-h"}, Interval: 4 * time.Second, Retries: 1})
	n.app("sick-a", "sick", &container.HealthConfig{Test: []string{"CMD", "/whoami", "-sick"}, Interval: time.Second, Retries: 1})
	for n.healthOf("sick-a") == "starting" {
		time.Sleep(100 * time.Millisecond)
	}
	if h, got := n.healthOf("slow-a"), n.get("slow"); h != "starting" || got != "" {
		t.Errorf("slow is %s and answered by %q before its health check", h, got)
	}
	n.routed("slow", "slow-a", 15*time.Second)
	if h, got := n.healthOf("sick-a"), n.get("sick"); h != "unhealthy" || got != "" {
		t.Errorf("sick is %s and answered by %q", h, got)
	}

	// The filter restarts
	if err := n.cli.ContainerRestart(ctx, SocketContainer, container.StopOptions{}); err != nil {
		t.Fatal(err)
	}
	n.app("three-a", "three", nil)
	n.routed("three", "three-a", 30*time.Second)

	// It's killed, and stays away for a while
	if err := n.cli.ContainerKill(ctx, SocketContainer, "SIGKILL"); err != nil {
		t.Fatal(err)
	}
	if s := InspectIngress(ctx, n.cli); s.Socket != SocketStopped {
		t.Errorf("with the filter killed: %+v", s)
	}
	n.app("four-a", "four", nil)
	for i := 0; i < 20; i++ {
		n.routed("one", "one-b", 0)
		time.Sleep(200 * time.Millisecond)
	}
	if got := n.get("four"); got != "" {
		t.Errorf("four was routed to %s without the filter", got)
	}
	if err := n.cli.ContainerStart(ctx, SocketContainer, container.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	n.routed("four", "four-a", 30*time.Second)

	// Installed again, with a filter that doesn't work: the old one is back
	ingress, filter := n.id(IngressContainer), n.id(SocketContainer)
	socketWait = 3 * time.Second
	if err := New(nil, nil, Config{AgentImage: IngressImage}).InstallIngress(server, IngressOptions{Port: 8880}); err == nil {
		t.Error("it went ahead with a filter that doesn't work")
	}
	if n.id(IngressContainer) != ingress || n.id(SocketContainer) != filter || n.exists(SocketContainer+"-old") {
		t.Error("a failed update changed something")
	}
	n.app("five-a", "five", nil)
	n.routed("five", "five-a", 30*time.Second)

	// And with one that does
	socketWait = 20 * time.Second
	if err := d.InstallIngress(server, IngressOptions{Port: 8880}); err != nil {
		t.Fatal(err)
	}
	if n.id(SocketContainer) == filter || n.exists(SocketContainer+"-old") {
		t.Error("the filter wasn't replaced")
	}
	n.routed("one", "one-b", 20*time.Second)
	if out := n.logs(SocketContainer); strings.Contains(out, "refused") {
		t.Errorf("Traefik asked for something the filter refuses:\n%s", out)
	}
}

type socketNode struct {
	t   *testing.T
	cli *client.Client
	url string
}

func (n *socketNode) run(name string, c *container.Config, h *container.HostConfig) {
	n.t.Helper()
	created, err := n.cli.ContainerCreate(context.Background(), c, h, nil, nil, name)
	if err == nil {
		err = n.cli.ContainerStart(context.Background(), created.ID, container.StartOptions{})
	}
	if err != nil {
		n.t.Fatalf("%s: %v", name, err)
	}
}

// app starts a container that answers with its name, routed at <app>.test.
func (n *socketNode) app(name, app string, health *container.HealthConfig) {
	n.t.Helper()
	n.run(name, &container.Config{Image: "traefik/whoami:v1.10.3", Env: []string{"WHOAMI_NAME=" + name, "PASSWORD=SECRET"}, Healthcheck: health,
		Labels: map[string]string{"traefik.enable": "true", "traefik.http.routers." + app + ".rule": "Host(`" + app + ".test`)",
			"traefik.http.services." + app + ".loadbalancer.server.port": "80"}},
		&container.HostConfig{NetworkMode: Network, RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped}})
}

// get is the name of the container that answers for the app, "" for none.
func (n *socketNode) get(app string) string {
	req, _ := http.NewRequest("GET", n.url, nil)
	req.Host = app + ".test"
	req.Close = true
	res, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	for _, line := range strings.Split(string(body), "\n") {
		if name, ok := strings.CutPrefix(line, "Name: "); ok {
			return name
		}
	}
	return ""
}

func (n *socketNode) routed(app, name string, within time.Duration) {
	n.t.Helper()
	start := time.Now()
	for {
		got := n.get(app)
		if got == name {
			if within > 0 {
				n.t.Logf("%s answers after %s", name, time.Since(start).Round(100*time.Millisecond))
			}
			return
		}
		if time.Since(start) > within {
			n.t.Fatalf("%s.test is answered by %q, want %s", app, got, name)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// gone waits until the ingress has no route to the container.
func (n *socketNode) gone(app, name string) {
	n.t.Helper()
	for i := 0; i < 100; i++ {
		if n.get(app) != name {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	n.t.Fatalf("%s still answers", name)
}

func (n *socketNode) healthOf(name string) string {
	c, err := n.cli.ContainerInspect(context.Background(), name)
	if err != nil || c.State.Health == nil {
		return "unknown"
	}
	return c.State.Health.Status
}

func (n *socketNode) id(name string) string {
	return containerIDOf(context.Background(), n.cli, name)
}

func (n *socketNode) exists(name string) bool {
	l, err := n.cli.ContainerList(context.Background(), container.ListOptions{All: true, Filters: filters.NewArgs(filters.Arg("name", "^/"+name+"$"))})
	if err != nil {
		n.t.Fatal(err)
	}
	return len(l) > 0
}

func (n *socketNode) remove(name string) {
	n.t.Helper()
	if err := n.cli.ContainerRemove(context.Background(), name, container.RemoveOptions{Force: true}); err != nil {
		n.t.Fatal(err)
	}
}

func (n *socketNode) logs(name string) string {
	r, err := n.cli.ContainerLogs(context.Background(), name, container.LogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		n.t.Fatal(err)
	}
	defer r.Close()
	b, _ := io.ReadAll(r)
	return string(b)
}
