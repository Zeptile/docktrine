package gateway

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
)

// TestBackupsAcrossImages takes a route whose main backend is down and whose
// backup is up through a gateway on an older release's image, an upgrade to
// this one's, and a downgrade with the installer's LB_FORGET (given by
// lb/test-gateway.sh, like the images). The backup only answers on the new
// image; on the old one, another route still loads and serves.
func TestBackupsAcrossImages(t *testing.T) {
	image, oldImage := os.Getenv("DOCKTRINE_LB_TEST_IMAGE"), os.Getenv("DOCKTRINE_LB_TEST_OLD_IMAGE")
	network, prefix := os.Getenv("DOCKTRINE_LB_TEST_NETWORK"), os.Getenv("DOCKTRINE_LB_TEST_PREFIX")
	forget := os.Getenv("DOCKTRINE_LB_TEST_FORGET")
	if image == "" || oldImage == "" || network == "" || prefix == "" || forget == "" {
		t.Skip("needs Docker and two docktrine-lb images: see lb/test-gateway.sh")
	}
	ctx := context.Background()
	options := func(image string) Options {
		return Options{
			InstanceName: "gateway",
			Image:        image,
			Container:    prefix + "-lb",
			DataVolume:   prefix + "-tiers-data",
			AdminVolume:  prefix + "-admin",
			Network:      network,
			AdminSocket:  lb.AdminSocket,
			DockerHost:   "unix://" + database.LocalDockerSocket,
			Interval:     time.Minute,
		}
	}
	docker, err := client.NewClientWithOpts(client.WithHost("unix://"+database.LocalDockerSocket), client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	_, db, _, _ := setup(t)
	turnOn(t, db)
	save := func(r *lb.Route) {
		t.Helper()
		if err := db.SaveLBRoute(r); err != nil {
			t.Fatal(err)
		}
	}
	// TCP only, so that docktrine_tiers is the one thing in the saved config
	// an old image can't load
	save(&lb.Route{Name: "db", Kind: lb.KindTCP, ListenPort: 7000, Source: lb.SourceCustom, Enabled: true,
		Backends: []lb.Backend{{Address: "app:80", Backup: true}, {Address: "app:9"}}})
	save(&lb.Route{Name: "other", Kind: lb.KindTCP, ListenPort: 7001, Source: lb.SourceCustom, Enabled: true,
		Backends: []lb.Backend{{Address: "app:80"}}})

	answers := func(port string) bool {
		c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		resp, err := c.Get("http://" + prefix + "-lb:" + port + "/")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return strings.Contains(string(body), "Name: app")
	}
	check := func(when, image string, backups bool) {
		t.Helper()
		m := New(db, options(image), nil, nil)
		if err := m.Reconcile(ctx, CauseReconcile); err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if st, err := m.Status(ctx); err != nil || !st.InSync || st.Image != image {
			t.Fatalf("%s: %+v %v", when, st, err)
		}
		if m.NoBackups(ctx) == backups {
			t.Errorf("%s: NoBackups is %v", when, !backups)
		}
		for i := 0; !answers("7001"); i++ {
			if i == 20 {
				t.Fatalf("%s: the other route isn't served", when)
			}
			time.Sleep(250 * time.Millisecond)
		}
		if got := answers("7000"); got != backups {
			t.Errorf("%s: the backup answers: %v, want %v", when, got, backups)
		}
		t.Logf("ok   %s: the backup answers: %v, the other route is served", when, backups)
	}
	remove := func() {
		t.Helper()
		if err := docker.ContainerRemove(ctx, prefix+"-lb", container.RemoveOptions{Force: true}); err != nil {
			t.Fatal(err)
		}
	}

	check("old image", oldImage, false)
	check("upgraded", image, true)

	// Why LB_FORGET is there: the old image can't start from this config
	remove()
	run := func(image string, entrypoint, cmd []string) (int64, string) {
		t.Helper()
		name := prefix + "-forget"
		c, err := docker.ContainerCreate(ctx, &container.Config{Image: image, Entrypoint: entrypoint, Cmd: cmd},
			&container.HostConfig{NetworkMode: "none", Mounts: []mount.Mount{{Type: mount.TypeVolume, Source: prefix + "-tiers-data", Target: "/data"}}}, nil, nil, name)
		if err != nil {
			t.Fatal(err)
		}
		defer docker.ContainerRemove(ctx, c.ID, container.RemoveOptions{Force: true})
		if err := docker.ContainerStart(ctx, c.ID, container.StartOptions{}); err != nil {
			t.Fatal(err)
		}
		wctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		done, failed := docker.ContainerWait(wctx, c.ID, container.WaitConditionNotRunning)
		logs := func() string {
			r, err := docker.ContainerLogs(ctx, c.ID, container.LogsOptions{ShowStdout: true, ShowStderr: true})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			b, _ := io.ReadAll(r)
			return string(b)
		}
		select {
		case res := <-done:
			return res.StatusCode, logs()
		case err := <-failed:
			t.Fatalf("%s didn't end: %v\n%s", image, err, logs())
		}
		return 0, ""
	}
	if code, logs := run(oldImage, nil, nil); code == 0 || !strings.Contains(logs, lb.TiersPolicy) {
		t.Fatalf("the old image should refuse the saved config: exit %d\n%s", code, logs)
	}
	if code, logs := run(image, []string{"sh"}, []string{"-c", forget}); code != 0 {
		t.Fatalf("LB_FORGET: exit %d\n%s", code, logs)
	}
	check("downgraded", oldImage, false)
	check("upgraded again", image, true)
}
