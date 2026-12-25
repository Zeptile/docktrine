package gateway

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
	"github.com/docker/docker/pkg/stdcopy"
)

// The instance's container, with the least it needs, and how it's replaced.
// Design: docs/plans/container-security.md, "The gateway".

const (
	// Set aside under this name until the new one serves
	oldSuffix = "-old"
	// Caddy's saved config, which a new container resumes
	autosavePath = "/data/config/caddy/autosave.json"
	// How long the old container gets to stop: nobody is served meanwhile
	stopSeconds = 1
)

// How long a new container has to serve what the old one served
var serveWait = 30 * time.Second

// hostConfig is how the instance runs. lb/smoke-test.sh tests the image
// with the same limits.
func (r *dockerRuntime) hostConfig() *container.HostConfig {
	return &container.HostConfig{
		// Host networking on the gateway: 80 and 443, real client
		// addresses, no NAT hop
		NetworkMode:   container.NetworkMode(r.opts.Network),
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped},
		// It stays root, which its volumes belong to: Docker gives another
		// user no capabilities, and with no new privileges the binary can't
		// bring its own
		CapDrop:        []string{"ALL"},
		CapAdd:         []string{"NET_BIND_SERVICE"},
		SecurityOpt:    []string{"no-new-privileges"},
		ReadonlyRootfs: true,
		Mounts: []mount.Mount{
			{Type: mount.TypeVolume, Source: r.opts.DataVolume, Target: "/data"},
			{Type: mount.TypeVolume, Source: r.opts.AdminVolume, Target: "/run/docktrine-lb"},
			// The firewall keeps uploads here while it inspects them, and
			// doesn't start without it. A volume without a name: on disk,
			// not in the gateway's memory, and gone with the container
			{Type: mount.TypeVolume, Target: "/tmp"},
		},
		LogConfig: container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "10m", "max-file": "3"}},
	}
}

// limited reports whether a container has hostConfig's limits; one from
// before them hasn't.
func limited(h *container.HostConfig) bool {
	return h != nil && h.ReadonlyRootfs && !h.Privileged &&
		slices.Equal([]string(h.CapDrop), []string{"ALL"}) &&
		len(h.CapAdd) == 1 && strings.TrimPrefix(h.CapAdd[0], "CAP_") == "NET_BIND_SERVICE" &&
		slices.ContainsFunc(h.SecurityOpt, func(o string) bool {
			return o == "no-new-privileges" || o == "no-new-privileges:true" || o == "no-new-privileges=true"
		})
}

// start creates and starts the instance's container, and returns its ID.
func (r *dockerRuntime) start(ctx context.Context, cli *client.Client) (string, error) {
	created, err := cli.ContainerCreate(ctx, &container.Config{
		Image:  r.opts.Image,
		Labels: map[string]string{"docktrine.role": "lb"},
	}, r.hostConfig(), nil, nil, r.opts.Container)
	if err != nil {
		return "", fmt.Errorf("creating %s: %w", r.opts.Container, err)
	}
	if err := cli.ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
		return created.ID, fmt.Errorf("starting %s: %w", r.opts.Container, err)
	}
	return created.ID, nil
}

// baseline is what the old container did, for the new one to match.
type baseline struct {
	// There's a saved config to resume. The installer removes it before a
	// downgrade: the new one then starts empty
	saved bool
	// What answered visitors (Manager.answering)
	answered map[string]bool
}

// swap replaces the container old with a new one. If the new one doesn't
// serve what the old one did, the old one is put back and stays (Kept).
func (r *dockerRuntime) swap(ctx context.Context, cli *client.Client, old types.ContainerJSON) error {
	var before baseline
	if _, err := cli.ContainerStatPath(ctx, old.ID, autosavePath); err == nil {
		before.saved = true
	}
	if old.State.Status == "running" {
		if config, err := r.admin.Config(ctx); err == nil && emptyConfig(config) {
			before.saved = false
		}
		if before.saved {
			before.answered = r.answering(ctx)
		}
	}

	name := r.opts.Container
	if err := cli.ContainerRename(ctx, old.ID, name+oldSuffix); err != nil {
		return fmt.Errorf("setting the old %s aside: %w", name, err)
	}
	seconds := stopSeconds
	err := cli.ContainerStop(ctx, old.ID, container.StopOptions{Timeout: &seconds})
	if err == nil {
		var id string
		if id, err = r.start(ctx, cli); err == nil {
			err = r.serves(ctx, cli, id, before)
		}
	}
	if err == nil {
		// It serves: whatever happens to the old one now is no reason to
		// go back. settle tries again
		if err := removeOld(ctx, cli, old); err != nil {
			logger.Warn("Load balancer: removing " + name + oldSuffix + ": " + err.Error())
		}
		r.kept = ""
		return nil
	}

	// Also when ctx ran out
	undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if e := r.putBack(undo, cli); e != nil {
		return errors.Join(err, e)
	}
	if ctx.Err() != nil {
		// Interrupted, which says nothing about the new one
		return err
	}
	r.kept = fmt.Sprintf("the new container (%s) didn't serve, so the old one (%s) was put back: %v. "+
		"Docktrine tries again when it restarts", r.opts.Image, old.Config.Image, err)
	logger.Warn("Load balancer: " + r.kept)
	return nil
}

// putBack removes the new container and starts the one set aside.
func (r *dockerRuntime) putBack(ctx context.Context, cli *client.Client) error {
	name := r.opts.Container
	err := cli.ContainerRemove(ctx, name, container.RemoveOptions{Force: true, RemoveVolumes: true})
	if err != nil && !errdefs.IsNotFound(err) {
		return fmt.Errorf("removing the new %s: %w", name, err)
	}
	if err := cli.ContainerRename(ctx, name+oldSuffix, name); err != nil {
		return fmt.Errorf("putting the old %s back: %w", name, err)
	}
	if err := cli.ContainerStart(ctx, name, container.StartOptions{}); err != nil {
		return fmt.Errorf("starting the old %s again: %w", name, err)
	}
	return nil
}

// settle finishes a swap that was interrupted, by a restart of Docktrine or
// of the gateway: the new container stays if it answers, else the old one
// is put back, and started: restarted says so.
func (r *dockerRuntime) settle(ctx context.Context, cli *client.Client) (restarted bool, err error) {
	old, err := cli.ContainerInspect(ctx, r.opts.Container+oldSuffix)
	if errdefs.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("the gateway's Docker at %s: %w", r.opts.DockerHost, err)
	}
	c, err := cli.ContainerInspect(ctx, r.opts.Container)
	if err == nil {
		_, statErr := cli.ContainerStatPath(ctx, c.ID, autosavePath)
		if err = r.serves(ctx, cli, c.ID, baseline{saved: statErr == nil}); err == nil {
			return false, removeOld(ctx, cli, old)
		}
		if ctx.Err() != nil {
			return false, err
		}
	} else if !errdefs.IsNotFound(err) {
		return false, err
	}
	logger.Warn("Load balancer: replacing " + r.opts.Container + " was interrupted, putting the old one back: " + err.Error())
	return true, r.putBack(ctx, cli)
}

// removeOld removes a container that was replaced, with its /tmp if it's
// one of ours that has it.
func removeOld(ctx context.Context, cli *client.Client, old types.ContainerJSON) error {
	err := cli.ContainerRemove(ctx, old.ID, container.RemoveOptions{Force: true, RemoveVolumes: limited(old.HostConfig)})
	if errdefs.IsNotFound(err) {
		return nil
	}
	return err
}

// serves waits until the new container does what the old one did.
func (r *dockerRuntime) serves(ctx context.Context, cli *client.Client, id string, before baseline) error {
	deadline := time.Now().Add(serveWait)
	for {
		c, err := cli.ContainerInspect(ctx, id)
		if err != nil {
			return err
		}
		if c.RestartCount > 0 || c.State.Status != "running" {
			// Caddy exits when it can't run its saved config
			return fmt.Errorf("it stopped: %s", lastLog(ctx, cli, id))
		}
		if err = r.matches(ctx, before); err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (r *dockerRuntime) matches(ctx context.Context, before baseline) error {
	// Caddy answers once the config is loaded, its ports bound
	config, err := r.admin.Config(ctx)
	if err != nil {
		return err
	}
	if before.saved && emptyConfig(config) {
		return errors.New("it started without the saved config")
	}
	if len(before.answered) == 0 {
		return nil
	}
	now := r.answering(ctx)
	var missing []string
	for what := range before.answered {
		if !now[what] {
			missing = append(missing, what)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	slices.Sort(missing)
	n := len(missing)
	if n > 5 {
		missing = append(missing[:5], "...")
	}
	return fmt.Errorf("%d of %d checks that passed before fail: %s", n, len(before.answered), strings.Join(missing, ", "))
}

func emptyConfig(config []byte) bool {
	config = bytes.TrimSpace(config)
	return len(config) == 0 || string(config) == "null"
}

// lastLog is the last line a container logged, or its state.
func lastLog(ctx context.Context, cli *client.Client, id string) string {
	out, err := cli.ContainerLogs(ctx, id, container.LogsOptions{ShowStdout: true, ShowStderr: true, Tail: "1"})
	if err != nil {
		return err.Error()
	}
	defer out.Close()
	var b bytes.Buffer
	_, _ = stdcopy.StdCopy(&b, &b, out)
	line := strings.TrimSpace(b.String())
	if line == "" {
		return "it logged nothing"
	}
	if len(line) > 400 {
		line = strings.ToValidUTF8(line[:400], "") + "..."
	}
	return line
}

// answering is what the load balancer answers a visitor now: ports 80 and
// 443, and a TLS handshake for each hostname that has a certificate.
// Callers hold m.mu.
func (m *Manager) answering(ctx context.Context) map[string]bool {
	type check struct {
		what string
		run  func(context.Context) error
	}
	var checks []check
	for _, port := range []int{80, 443} {
		checks = append(checks, check{fmt.Sprintf("port %d", port), func(ctx context.Context) error {
			conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", m.PortAddress(port))
			if err == nil {
				conn.Close()
			}
			return err
		}})
	}
	routes, err := m.db.ListLBRoutes()
	if err != nil {
		logger.Warn("Load balancer: " + err.Error())
	}
	for _, t := range lb.CertTargets(routes, m.takenKeys()) {
		checks = append(checks, check{fmt.Sprintf("%s:%d", t.Hostname, t.Port), func(ctx context.Context) error {
			_, err := HandshakeLeaf(ctx, m.PortAddress(t.Port), lb.CheckName(t.Hostname), t.Postgres)
			return err
		}})
	}

	answered := map[string]bool{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 16)
	for _, c := range checks {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			ctx, cancel := context.WithTimeout(ctx, certCheckTimeout)
			defer cancel()
			if c.run(ctx) == nil {
				mu.Lock()
				answered[c.what] = true
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return answered
}
