package deploy

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
)

const quarantineImage = "busybox:1.37"

// throwawayNode is a Docker of its own in a container (docker:dind).
type throwawayNode struct {
	t    *testing.T
	name string
	cli  *client.Client
	host string
}

func newThrowawayNode(t *testing.T, name string) *throwawayNode {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	// The same one after a restart
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	n := &throwawayNode{t: t, name: name, host: fmt.Sprintf("tcp://127.0.0.1:%d", port)}
	exec.Command("docker", "rm", "-fv", name).Run()
	t.Cleanup(func() { exec.Command("docker", "rm", "-fv", name).Run() })
	n.docker("run", "-d", "--privileged", "--name", name, "-e", "DOCKER_TLS_CERTDIR=", "-p", fmt.Sprintf("127.0.0.1:%d:2375", port), "docker:dind")
	if n.cli, err = client.NewClientWithOpts(client.WithHost(n.host), client.WithAPIVersionNegotiation()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.cli.Close() })
	return n
}

func (n *throwawayNode) load() {
	n.t.Helper()
	n.up()
	if out, err := exec.Command("sh", "-c", "docker save "+quarantineImage+" | docker exec -i "+n.name+" docker load").CombinedOutput(); err != nil {
		n.t.Fatalf("%v: %s", err, out)
	}
}

func (n *throwawayNode) docker(args ...string) string {
	n.t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		n.t.Fatalf("docker %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func (n *throwawayNode) up() {
	n.t.Helper()
	for range 200 {
		if _, err := n.cli.Ping(context.Background()); err == nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	n.t.Fatalf("%s doesn't come up", n.name)
}

func (n *throwawayNode) inspect(name string) types.ContainerJSON {
	n.t.Helper()
	c, err := n.cli.ContainerInspect(context.Background(), name)
	if err != nil {
		n.t.Fatal(err)
	}
	return c
}

// count is how far the app got, read from outside: a paused one can't be
// asked.
func (n *throwawayNode) count(name string) int {
	n.t.Helper()
	i, err := strconv.Atoi(strings.TrimSpace(n.docker("exec", n.name, "sh", "-c", "docker cp "+name+":/n - | tar -xO")))
	if err != nil {
		n.t.Fatal(err)
	}
	return i
}

// Two replicas on real nodes, one of which is down when they are put in
// quarantine, and again when that's lifted.
func TestQuarantineNodes(t *testing.T) {
	if os.Getenv("DOCKTRINE_QUARANTINE_TEST") == "" {
		t.Skip("set DOCKTRINE_QUARANTINE_TEST=1 to run throwaway nodes (docker:dind) on the local Docker")
	}
	ctx := context.Background()
	if exec.Command("docker", "image", "inspect", quarantineImage).Run() != nil {
		if out, err := exec.Command("docker", "pull", "-q", quarantineImage).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	f := newKeeperFixture(t, &manifest.Spec{App: "web", Environment: "prod", Image: quarantineImage, Replicas: 2}, "n1", "n2")
	d := f.k.d
	nodes := map[string]*throwawayNode{"n1": newThrowawayNode(t, "docktrine-quarantine-test-n1"), "n2": newThrowawayNode(t, "docktrine-quarantine-test-n2")}
	for name, n := range nodes {
		n.load()
		// n1 is isolated later on
		if _, err := f.db.Exec(`UPDATE servers SET host = ?, isolated = 0 WHERE name = ?`, n.host, name); err != nil {
			t.Fatal(err)
		}
		if err := ensureNetwork(ctx, n.cli); err != nil {
			t.Fatal(err)
		}
		own, _, err := ensureEnvNetwork(ctx, n.cli, workloadOf(f.env))
		if err != nil {
			t.Fatal(err)
		}
		created, err := n.cli.ContainerCreate(ctx, &container.Config{Image: quarantineImage,
			// n is only in its memory: one that starts again counts from 1
			Cmd:    []string{"sh", "-c", "trap exit TERM; n=0; while :; do n=$((n+1)); echo $n > /m; mv /m /n; sleep 0.2; done"},
			Labels: map[string]string{LabelApp: "web", LabelEnv: "prod", LabelShared: "true", LabelDeployment: strconv.FormatInt(f.dep.ID, 10)},
		}, &container.HostConfig{NetworkMode: Network, RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped}}, nil, nil, "web")
		if err != nil {
			t.Fatal(err)
		}
		if err := n.cli.NetworkConnect(ctx, own, created.ID, &network.EndpointSettings{GwPriority: 1, Aliases: []string{"shop"}}); err != nil {
			t.Fatal(err)
		}
		if err := n.cli.ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	env, err := f.db.GetEnvironment("web", "prod")
	if err != nil {
		t.Fatal(err)
	}
	n1, n2 := nodes["n1"], nodes["n2"]
	networks := func(c types.ContainerJSON) string {
		var names []string
		for _, n := range networksOf(c) {
			names = append(names, n.Name)
		}
		return strings.Join(names, " ")
	}
	held := func(n *throwawayNode, state string) {
		t.Helper()
		c := n.inspect("web")
		if c.State.Status != state || networks(c) != "" || !c.HostConfig.RestartPolicy.IsNone() {
			t.Errorf("%s: %s, on %q, restarts %q; want %s", n.name, c.State.Status, networks(c), c.HostConfig.RestartPolicy.Name, state)
		}
	}
	runs := func(n *throwawayNode, on string) {
		t.Helper()
		c := n.inspect("web")
		if c.State.Status != "running" || networks(c) != on || c.HostConfig.RestartPolicy.Name != "unless-stopped" {
			t.Errorf("%s: %s, on %q, restarts %q; want it running on %q", n.name, c.State.Status, networks(c), c.HostConfig.RestartPolicy.Name, on)
		}
		own := c.NetworkSettings.Networks[Network+"-web-prod"]
		if own == nil || own.GwPriority != 1 || !slices.Contains(own.Aliases, "shop") || own.IPAddress == "" {
			t.Errorf("%s: its own network isn't as it was: %+v", n.name, own)
		}
	}
	node := func(name string) database.QuarantineNode {
		t.Helper()
		q := f.quarantine()
		if q == nil {
			t.Fatal("no quarantine")
		}
		return nodeOf(q, name)
	}
	time.Sleep(time.Second)

	n2.docker("kill", n2.name)
	if _, err := d.Quarantine(env, "", "ana"); err != nil {
		t.Fatal(err)
	}
	held(n1, "paused")
	if !node("n1").Done || node("n2").Done || !strings.Contains(node("n2").Error, "can't be reached") {
		t.Errorf("%+v", f.quarantine().Nodes)
	}
	at := n1.count("web")

	// n2's Docker starts the container at boot, as it was told to
	n2.docker("start", n2.name)
	n2.up()
	d.settleQuarantines()
	held(n2, "paused")
	if n := node("n2"); !n.Done || n.Error != "" || len(n.Containers) != 1 || !n.Containers[0].Running {
		t.Errorf("%+v", n)
	}
	// And doesn't once it's in quarantine
	n2.docker("restart", "-t", "15", n2.name)
	n2.up()
	held(n2, "exited")
	d.settleQuarantines()
	held(n2, "exited")
	if n := node("n2"); !n.Done || n.Containers[0].State != "exited" || !n.Containers[0].Running {
		t.Errorf("%+v", n)
	}
	// What someone starts by hand is stopped again
	n2.docker("exec", n2.name, "docker", "start", "web")
	n2.docker("exec", n2.name, "docker", "network", "connect", Network, "web")
	d.settleQuarantines()
	held(n2, "paused")

	n2.docker("kill", n2.name)
	if now := n1.count("web"); now != at {
		t.Errorf("it went on from %d to %d in quarantine", at, now)
	}
	if err := f.db.SetServerIsolated("n1", true); err != nil {
		t.Fatal(err)
	}
	if _, err := d.LiftQuarantine(env, "ana"); err != nil {
		t.Fatal(err)
	}
	runs(n1, Network+"-web-prod")
	time.Sleep(time.Second)
	if now := n1.count("web"); now <= at {
		t.Errorf("it doesn't go on from %d: %d", at, now)
	}
	if q := f.quarantine(); q == nil || q.State != database.QuarantineLifting || len(q.Nodes) != 1 || q.Nodes[0].Server != "n2" || q.Nodes[0].Error == "" {
		t.Errorf("%+v", q)
	}
	n2.docker("start", n2.name)
	n2.up()
	d.settleQuarantines()
	runs(n2, Network+" "+Network+"-web-prod")
	if q := f.quarantine(); q != nil {
		t.Errorf("not over: %+v", q)
	}
}
