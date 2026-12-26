package gateway

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
	"github.com/docker/docker/pkg/stdcopy"
)

// TestSwapAgainstDocker replaces a container from before the limits, with
// its certificate and config, by one that has them, and goes back to the
// old one when the new one doesn't serve. lb/test-gateway.sh runs it.
func TestSwapAgainstDocker(t *testing.T) {
	image, image2 := os.Getenv("DOCKTRINE_LB_TEST_IMAGE"), os.Getenv("DOCKTRINE_LB_TEST_IMAGE2")
	network, prefix := os.Getenv("DOCKTRINE_LB_TEST_NETWORK"), os.Getenv("DOCKTRINE_LB_TEST_PREFIX")
	bad := strings.Fields(os.Getenv("DOCKTRINE_LB_TEST_BAD_IMAGES"))
	if image == "" || image2 == "" || network == "" || prefix == "" || len(bad) != 3 {
		t.Skip("needs Docker, the docktrine-lb image and Pebble: see lb/test-gateway.sh")
	}
	ctx := context.Background()
	name := prefix + "-lb"
	opts := Options{
		InstanceName: "gateway", Image: image, Container: name,
		DataVolume: prefix + "-data", AdminVolume: prefix + "-admin", Network: network,
		AdminSocket: lb.AdminSocket, DockerHost: "unix://" + database.LocalDockerSocket,
		Interval: time.Minute, TLSAddress: name + ":443",
		ACMEDirectory: "https://pebble:14000/dir", ACMERoots: "/data/pebble.minica.pem",
	}
	with := func(image string) Options {
		o := opts
		o.Image = image
		return o
	}
	docker, err := client.NewClientWithOpts(client.WithHost(opts.DockerHost), client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	defer docker.Close()
	_, db, _, _ := setup(t)
	turnOn(t, db)
	addRoute(t, db, "app.example.com")
	roots := pebbleRoots(t)
	wait := serveWait
	serveWait = 5 * time.Second
	t.Cleanup(func() { serveWait = wait })

	inspect := func() types.ContainerJSON {
		t.Helper()
		c, err := docker.ContainerInspect(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	// inside runs a command in the load balancer's container
	inside := func(cmd ...string) (string, int) {
		t.Helper()
		e, err := docker.ContainerExecCreate(ctx, name, container.ExecOptions{Cmd: cmd, AttachStdout: true, AttachStderr: true})
		if err != nil {
			t.Fatal(err)
		}
		a, err := docker.ContainerExecAttach(ctx, e.ID, container.ExecStartOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		var out bytes.Buffer
		_, _ = stdcopy.StdCopy(&out, &out, a.Reader)
		i, err := docker.ContainerExecInspect(ctx, e.ID)
		if err != nil {
			t.Fatal(err)
		}
		return out.String(), i.ExitCode
	}
	reconcile := func(m *Manager) {
		t.Helper()
		if err := m.Reconcile(ctx, CauseReconcile); err != nil {
			t.Fatal(err)
		}
	}
	// same: the certificate and the config version are what they were
	var serial string
	same := func(m *Manager, when string) {
		t.Helper()
		if s := waitServed(t, name, "app.example.com", roots); s != serial {
			t.Fatalf("%s: another certificate, %s instead of %s", when, s, serial)
		}
		if n := len(history(t, m)); n != 1 {
			t.Fatalf("%s: the config was loaded again: %d versions", when, n)
		}
		if _, err := docker.ContainerInspect(ctx, name+oldSuffix); !errdefs.IsNotFound(err) {
			t.Fatalf("%s: %s%s is still there (%v)", when, name, oldSuffix, err)
		}
	}

	// As releases before the limits ran it
	created, err := docker.ContainerCreate(ctx, &container.Config{Image: image}, &container.HostConfig{
		NetworkMode:   container.NetworkMode(network),
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped},
		Mounts: []mount.Mount{
			{Type: mount.TypeVolume, Source: opts.DataVolume, Target: "/data"},
			{Type: mount.TypeVolume, Source: opts.AdminVolume, Target: "/run/docktrine-lb"},
		},
	}, nil, nil, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := docker.ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
		t.Fatal(err)
	}
	loader := New(db, opts, nil, &fakeRuntime{})
	waitAdmin(t, loader)
	reconcile(loader)
	serial = waitServed(t, name, "app.example.com", roots)

	// A new one that doesn't serve: the old one is back, and stays
	for i, why := range []string{"this one exits", "without the saved config", "app.example.com:443"} {
		m := New(db, with(bad[i]), nil, nil)
		reconcile(m)
		same(m, bad[i])
		back := inspect()
		if back.ID != created.ID {
			t.Fatalf("%s: the old container isn't back", bad[i])
		}
		st, err := m.Status(ctx)
		if err != nil || !strings.Contains(st.Error, why) || st.Image != image || !st.InSync {
			t.Fatalf("%s: status %+v, %v", bad[i], st, err)
		}
		t.Log(st.Error)
		reconcile(m)
		if inspect().State.StartedAt != back.State.StartedAt {
			t.Fatalf("%s: tried again at the next reconcile", bad[i])
		}
	}

	// The same image, with the limits
	m := New(db, opts, nil, nil)
	start := time.Now()
	reconcile(m)
	t.Logf("replaced in %s", time.Since(start).Round(time.Millisecond))
	same(m, "limits")
	withLimits := inspect().ID
	if withLimits == created.ID {
		t.Fatal("the container without limits still runs")
	}
	status, _ := inside("cat", "/proc/1/status")
	for _, want := range []string{"CapPrm:\t0000000000000400", "CapEff:\t0000000000000400", "CapBnd:\t0000000000000400", "NoNewPrivs:\t1"} {
		if !strings.Contains(status, want) {
			t.Errorf("no %q in %s", want, status)
		}
	}
	if out, code := inside("touch", "/etc/x"); code == 0 || !strings.Contains(out, "Read-only") {
		t.Errorf("writing /etc: %d %s", code, out)
	}
	if out, code := inside("touch", "/tmp/x"); code != 0 {
		t.Errorf("writing /tmp: %s", out)
	}
	if out, _ := inside("stat", "-c", "%a %u", lb.AdminSocket); strings.TrimSpace(out) != "600 0" {
		t.Errorf("the admin socket is %s", out)
	}
	reconcile(m)
	if inspect().ID != withLimits {
		t.Fatal("replaced again with nothing to change")
	}

	// Interrupted before the new one started: the old one goes on
	interrupt := func() {
		t.Helper()
		if err := docker.ContainerRename(ctx, name, name+oldSuffix); err != nil {
			t.Fatal(err)
		}
		if err := docker.ContainerStop(ctx, name+oldSuffix, container.StopOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	interrupt()
	reconcile(m)
	same(m, "interrupted before the start")
	if inspect().ID != withLimits {
		t.Fatal("the container set aside wasn't put back")
	}

	// Interrupted after it: the new one serves, the old one goes
	interrupt()
	r := &dockerRuntime{opts: with(image2)}
	cli, err := r.client()
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.start(ctx, cli)
	if err != nil {
		t.Fatal(err)
	}
	m = New(db, with(image2), nil, nil)
	reconcile(m)
	same(m, "interrupted after the start")
	c := inspect()
	if c.ID != id {
		t.Fatalf("%s runs, not the new container", c.Config.Image)
	}

	// An upgrade between two with limits: the old one's /tmp goes with it
	tmp := ""
	for _, v := range c.Mounts {
		if v.Destination == "/tmp" {
			tmp = v.Name
		}
	}
	m = New(db, opts, nil, nil)
	reconcile(m)
	same(m, "upgrade")
	if img := inspect().Config.Image; img != image {
		t.Fatalf("%s runs after the upgrade", img)
	}
	if _, err := docker.VolumeInspect(ctx, tmp); tmp == "" || !errdefs.IsNotFound(err) {
		t.Errorf("the old container's /tmp %q is still there: %v", tmp, err)
	}

	// The saved config removed, as the installer does before a downgrade:
	// the new one starts empty, and Docktrine loads the routes
	if out, code := inside("rm", autosavePath); code != 0 {
		t.Fatal(out)
	}
	m = New(db, with(image2), nil, nil)
	reconcile(m)
	if img := inspect().Config.Image; img != image2 {
		t.Fatalf("%s runs after a downgrade", img)
	}
	if s := waitServed(t, name, "app.example.com", roots); s != serial {
		t.Fatalf("another certificate after a downgrade: %s", s)
	}
}
