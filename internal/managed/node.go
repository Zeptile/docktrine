package managed

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/docker"
	"github.com/Zeptile/docktrine/internal/limits"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/docker/go-connections/nat"
)

const (
	// Role is the docktrine.role of a database's containers, volumes and
	// network. App code leaves everything with a role alone.
	Role       = "database"
	roleHelper = "database-helper"

	LabelDatabase = "docktrine.database"
	LabelInstance = "docktrine.database.instance"
	// The stanza: whose it really is, whatever its name
	LabelID = "docktrine.database.id"
	// On helpers for snapshots, which run beside operations
	labelSnapshot = "docktrine.database.snapshot"

	toolsVolume = "docktrine-dbtools"
)

// node is Docker on one node.
type node struct {
	cli *client.Client
}

func connect(s *database.Server) (*node, error) {
	cli, err := docker.Connect(s)
	if err != nil {
		return nil, err
	}
	return &node{cli: cli}, nil
}

func (n *node) Close() { n.cli.Close() }

func (n *node) WriteFiles(ctx context.Context, vol string, files []File) error {
	if err := deploy.EnsureHelperImage(ctx, n.cli); err != nil {
		return err
	}
	// Files are copied into a container that never starts
	created, err := n.cli.ContainerCreate(ctx,
		&container.Config{Image: deploy.HelperImage, Labels: map[string]string{deploy.LabelRole: roleHelper}},
		limits.Helper(&container.HostConfig{Binds: []string{vol + ":/files"}, NetworkMode: "none"}), nil, nil, "")
	if err != nil {
		return fmt.Errorf("creating the helper container: %w", err)
	}
	defer n.remove(created.ID)
	return n.copyFiles(ctx, created.ID, "/files", files, true)
}

func (n *node) copyFiles(ctx context.Context, id, dir string, files []File, owners bool) error {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, f := range files {
		if err := tw.WriteHeader(&tar.Header{Name: f.Name, Mode: f.Mode, Uid: f.UID, Gid: f.GID, Size: int64(len(f.Data)), ModTime: time.Now()}); err != nil {
			return err
		}
		if _, err := tw.Write([]byte(f.Data)); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return n.cli.CopyToContainer(ctx, id, dir, &buf, container.CopyToContainerOptions{CopyUIDGID: owners})
}

func (n *node) Exec(ctx context.Context, name, user string, cmd ...string) (string, error) {
	return n.exec(ctx, name, user, nil, cmd)
}

func (n *node) Input(ctx context.Context, name, user, input string, cmd ...string) (string, error) {
	return n.exec(ctx, name, user, &input, cmd)
}

func (n *node) exec(ctx context.Context, name, user string, input *string, cmd []string) (string, error) {
	created, err := n.cli.ContainerExecCreate(ctx, name, container.ExecOptions{User: user, Cmd: cmd,
		AttachStdin: input != nil, AttachStdout: true, AttachStderr: true})
	if err != nil {
		return "", err
	}
	attached, err := n.cli.ContainerExecAttach(ctx, created.ID, container.ExecAttachOptions{})
	if err != nil {
		return "", err
	}
	defer attached.Close()
	// Reading doesn't end with the context by itself
	stop := context.AfterFunc(ctx, attached.Close)
	defer stop()
	if input != nil {
		go func() {
			// A command that ended early says why by itself
			io.WriteString(attached.Conn, *input)
			attached.CloseWrite()
		}()
	}
	var stdout, stderr bytes.Buffer
	if _, err := stdcopy.StdCopy(&stdout, &stderr, attached.Reader); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", err
	}
	res, err := n.cli.ContainerExecInspect(ctx, created.ID)
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", failure(stderr.String()+stdout.String(), res.ExitCode)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// How a helper is joined to another one.
const (
	alone = iota
	// Its output is the other's input, too much of it for Docker's logs
	writes
	reads
)

// helperCapabilities are what a helper's scripts do as root: hand the
// database's files to its user, whatever their modes, run its tools as that
// user, and stop them.
var helperCapabilities = []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "KILL", "SETGID", "SETUID"}

// makeHelper creates a helper's container. It's the caller's to remove, if
// there is one.
func (n *node) makeHelper(ctx context.Context, h Helper, joined int) (id string, err error) {
	labels := map[string]string{deploy.LabelRole: roleHelper, LabelID: h.Stanza}
	if h.Snapshot {
		labels[labelSnapshot] = "true"
	}
	config := &container.Config{Image: h.Image, Entrypoint: h.Cmd[:1], Cmd: h.Cmd[1:], Env: h.Env, User: "root", Labels: labels}
	host := &container.HostConfig{Binds: h.Binds, ExtraHosts: h.Hosts, NetworkMode: "none", ShmSize: h.ShmSize, Resources: container.Resources{Memory: h.Memory}}
	if h.Network != "" {
		host.NetworkMode = container.NetworkMode(h.Network)
	}
	switch joined {
	case writes:
		host.LogConfig = container.LogConfig{Type: "none"}
	case reads:
		config.OpenStdin, config.StdinOnce, config.AttachStdin = true, true, true
	}
	created, err := n.cli.ContainerCreate(ctx, config, limits.Writable(host, helperCapabilities...), nil, nil, "")
	if err != nil {
		return "", fmt.Errorf("creating the helper container: %w", err)
	}
	if len(h.Files) > 0 {
		// In a container with a user set, that option gives them to that user
		if err := n.copyFiles(ctx, created.ID, "/tmp", h.Files, false); err != nil {
			n.remove(created.ID)
			return "", fmt.Errorf("giving the helper container its files: %w", err)
		}
	}
	return created.ID, nil
}

// startHelper returns what waits for its end, and says its exit code.
func (n *node) startHelper(ctx context.Context, id string) (func() (int, error), error) {
	wait, errs := n.cli.ContainerWait(ctx, id, container.WaitConditionNextExit)
	if err := n.cli.ContainerStart(ctx, id, container.StartOptions{}); err != nil {
		return nil, fmt.Errorf("starting the helper container: %w", err)
	}
	return func() (int, error) {
		select {
		case res := <-wait:
			return int(res.StatusCode), nil
		case err := <-errs:
			if ctx.Err() != nil {
				err = context.Cause(ctx)
			}
			return 0, err
		case <-ctx.Done():
			return 0, context.Cause(ctx)
		}
	}, nil
}

func (n *node) Helper(ctx context.Context, h Helper) (string, error) {
	id, err := n.makeHelper(ctx, h, alone)
	if err != nil {
		return "", err
	}
	defer n.remove(id)
	wait, err := n.startHelper(ctx, id)
	if err != nil {
		return "", err
	}
	code, err := wait()
	if err != nil {
		return "", err
	}
	out, err := n.logs(ctx, id, "all")
	if code != 0 {
		return "", failure(out, code)
	}
	return out, err
}

func (n *node) Pipe(ctx context.Context, from Helper, other Node, into Helper) (string, error) {
	to, ok := other.(*node)
	if !ok {
		return "", errors.New("the other node isn't one of Docker's")
	}
	// With one of them gone, nothing waits for the other
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	source, err := n.makeHelper(ctx, from, writes)
	if err != nil {
		return "", err
	}
	defer n.remove(source)
	target, err := to.makeHelper(ctx, into, reads)
	if err != nil {
		return "", err
	}
	defer to.remove(target)
	read, err := n.cli.ContainerAttach(ctx, source, container.AttachOptions{Stream: true, Stdout: true, Stderr: true})
	if err != nil {
		return "", fmt.Errorf("reading from the helper container: %w", err)
	}
	defer read.Close()
	write, err := to.cli.ContainerAttach(ctx, target, container.AttachOptions{Stream: true, Stdin: true})
	if err != nil {
		return "", fmt.Errorf("writing to the helper container: %w", err)
	}
	defer write.Close()
	defer context.AfterFunc(ctx, func() { read.Close(); write.Close() })()

	targetEnds, err := to.startHelper(ctx, target)
	if err != nil {
		return "", err
	}
	sourceEnds, err := n.startHelper(ctx, source)
	if err != nil {
		return "", err
	}
	var said bytes.Buffer
	carried := make(chan error, 1)
	go func() {
		_, err := stdcopy.StdCopy(write.Conn, &said, read.Reader)
		// It takes this for the end, and knows if there should be more
		write.CloseWrite()
		if err != nil {
			// Nobody reads what the source still prints
			read.Close()
		}
		carried <- err
	}()
	targetCode, err := targetEnds()
	if err != nil {
		return "", err
	}
	if targetCode != 0 {
		// It has a moment to say that it failed first
		time.AfterFunc(5*time.Second, func() { n.remove(source) })
	}
	carryErr := <-carried
	sourceCode, sourceErr := sourceEnds()
	if sourceErr != nil && targetCode == 0 {
		return "", sourceErr
	}
	out, err := to.logs(ctx, target, "all")
	all := strings.TrimSpace(said.String() + "\n" + out)
	switch {
	case targetCode != 0:
		return "", failure(all, targetCode)
	case sourceCode != 0:
		return "", failure(all, sourceCode)
	case carryErr != nil:
		return "", fmt.Errorf("carrying it from one node to the other: %w", carryErr)
	}
	return all, err
}

// failure is a command's error: the end of what it printed.
func failure(output string, code int) error {
	text := excerpt(output)
	if text == "" {
		text = fmt.Sprintf("exited with %d", code)
		if code == 137 {
			text += ": it was killed, by someone or for lack of memory"
		}
	}
	return errors.New(text)
}

// excerpt is the last few lines of an output as one, without empty ones, and
// with a line that comes again only where it came last.
func excerpt(output string) string {
	var lines []string
	for line := range strings.SplitSeq(output, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(slices.DeleteFunc(lines, func(l string) bool { return l == line }), line)
		}
	}
	return strings.Join(lines[max(0, len(lines)-5):], "; ")
}

// silence is why a node or a server on it doesn't answer, in a few words:
// Docker's own have the address it asked, and ssh's go on over more lines.
func silence(err error) string {
	text := err.Error()
	if _, said, ok := strings.Cut(text, "ssh: "); ok {
		text, _, _ = strings.Cut(strings.TrimSpace(said), "\n")
	} else if errors.Is(err, context.DeadlineExceeded) || strings.Contains(text, context.DeadlineExceeded.Error()) {
		return "it takes too long"
	}
	return excerpt(text)
}

func (n *node) logs(ctx context.Context, id, tail string) (string, error) {
	r, err := n.cli.ContainerLogs(ctx, id, container.LogsOptions{ShowStdout: true, ShowStderr: true, Tail: tail})
	if err != nil {
		return "", err
	}
	defer r.Close()
	var out bytes.Buffer
	_, err = stdcopy.StdCopy(&out, &out, r)
	return strings.TrimSpace(out.String()), err
}

func (n *node) remove(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// Volumes: the unnamed ones its image asks for. Named ones always stay
	n.cli.ContainerRemove(ctx, id, container.RemoveOptions{Force: true, RemoveVolumes: true})
}

// removeHelpers removes what a run of Docktrine that was cut short left
// going, before anything else touches the same volumes. Those for snapshots
// are for removeSnapshotHelpers.
func (n *node) removeHelpers(ctx context.Context, stanza string) error {
	return n.removeHelpersOf(ctx, stanza, false)
}

func (n *node) removeSnapshotHelpers(ctx context.Context, stanza string) error {
	return n.removeHelpersOf(ctx, stanza, true)
}

func (n *node) removeHelpersOf(ctx context.Context, stanza string, snapshot bool) error {
	list, err := n.cli.ContainerList(ctx, container.ListOptions{All: true, Filters: filters.NewArgs(
		filters.Arg("label", deploy.LabelRole+"="+roleHelper), filters.Arg("label", LabelID+"="+stanza))})
	if err != nil {
		return err
	}
	for _, c := range list {
		if (c.Labels[labelSnapshot] != "") != snapshot {
			continue
		}
		if err := n.cli.ContainerRemove(ctx, c.ID, container.RemoveOptions{Force: true, RemoveVolumes: true}); err != nil && !errdefs.IsNotFound(err) {
			return fmt.Errorf("removing a helper left behind: %w", err)
		}
	}
	return nil
}

// target is an instance of a database on its node.
type target struct {
	db   *database.ManagedDatabase
	inst *database.ManagedInstance
	spec Spec
	in   Instance
	// Where its port is published; none until apps can be linked
	published nat.PortMap
}

func containerName(database string, number int) string {
	return deploy.DatabasePrefix + database + "." + strconv.Itoa(number)
}

func networkName(database string) string { return deploy.DatabasePrefix + database }

func targetOf(db *database.ManagedDatabase, inst *database.ManagedInstance) target {
	return target{db: db, inst: inst,
		spec: Spec{Name: db.Name, Version: db.Version, Image: db.Image, MemoryMB: db.MemoryMB, CPUs: db.CPUs, Settings: db.Settings},
		in: Instance{Stanza: db.Stanza, Number: inst.Number, Container: containerName(db.Name, inst.Number),
			Data: inst.Volume, Config: inst.Volume + ".conf", Runtime: inst.Volume + ".run", Tools: toolsVolume,
			Snapshots: SnapshotsDir() + "/" + db.Stanza, Network: networkName(db.Name)},
	}
}

func (t target) labels() map[string]string {
	return map[string]string{deploy.LabelRole: Role, LabelDatabase: t.db.Name,
		LabelInstance: strconv.Itoa(t.inst.Number), LabelID: t.db.Stanza}
}

func (t target) networkLabels() map[string]string {
	return map[string]string{deploy.LabelRole: Role, LabelDatabase: t.db.Name, LabelID: t.db.Stanza}
}

// notOurs is something on the node with the name of one of ours, that
// isn't. It is never used, nor removed.
func notOurs(kind, name string) error {
	return fmt.Errorf("the node has a %s %s %w: remove or rename it first", kind, name, errNotOurs)
}

// What Create makes
var stanzaPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

var errNotOurs = errors.New("that isn't this database's")

// container is the instance's, or nil if it has none.
func (n *node) container(ctx context.Context, t target) (*container.InspectResponse, error) {
	c, err := n.cli.ContainerInspect(ctx, t.in.Container)
	if errdefs.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if c.Config == nil || c.Config.Labels[LabelID] != t.db.Stanza {
		return nil, notOurs("container", t.in.Container)
	}
	return &c, nil
}

// volume says whether the volume is there, and an error if it's not ours.
func (n *node) volume(ctx context.Context, t target, name string) (bool, error) {
	v, err := n.cli.VolumeInspect(ctx, name)
	if errdefs.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if v.Labels[LabelID] != t.db.Stanza {
		return true, notOurs("volume", name)
	}
	return true, nil
}

func (n *node) ensureVolume(ctx context.Context, t target, name string) error {
	if there, err := n.volume(ctx, t, name); err != nil || there {
		return err
	}
	if _, err := n.cli.VolumeCreate(ctx, volume.CreateOptions{Name: name, Labels: t.labels()}); err != nil {
		return fmt.Errorf("creating the volume %s: %w", name, err)
	}
	// Creating returns one that was there already, whoever's it is
	_, err := n.volume(ctx, t, name)
	return err
}

func (n *node) ensureTools(ctx context.Context) error {
	_, err := n.cli.VolumeCreate(ctx, volume.CreateOptions{Name: toolsVolume,
		Labels: map[string]string{deploy.LabelRole: "database-tools"}})
	return err
}

// ensureNetwork makes the database's own network, and returns its bridge.
func (n *node) ensureNetwork(ctx context.Context, t target) (string, error) {
	name := networkName(t.db.Name)
	inspect := func() (network.Inspect, error) { return n.cli.NetworkInspect(ctx, name, network.InspectOptions{}) }
	found, err := inspect()
	if errdefs.IsNotFound(err) {
		if err := deploy.CreatePoolNetwork(ctx, n.cli, name, t.networkLabels()); err != nil {
			return "", err
		}
		found, err = inspect()
	}
	if err != nil {
		return "", err
	}
	if found.Labels[LabelID] != t.db.Stanza {
		return "", notOurs("network", name)
	}
	return deploy.BridgeName(found), nil
}

func (n *node) createContainer(ctx context.Context, t target, c Container) error {
	stop := int(c.StopTimeout.Seconds())
	// Not the engine as the first process: that one inherits what the
	// archiving tool leaves in the background, and PostgreSQL takes a failure
	// of it for a crash of its own and restarts, over and over
	init := true
	host := &container.HostConfig{
		Init:          &init,
		Binds:         c.Binds,
		ExtraHosts:    c.Hosts,
		NetworkMode:   container.NetworkMode(networkName(t.db.Name)),
		RestartPolicy: container.RestartPolicy{Name: restartPolicy(t.db, t.inst)},
		ShmSize:       c.ShmSize,
		LogConfig:     container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "10m", "max-file": "5"}},
		Resources:     container.Resources{Memory: int64(t.spec.MemoryMB) << 20, NanoCPUs: int64(t.spec.CPUs * 1e9)},
	}
	config := &container.Config{Image: c.Image, User: c.User, Cmd: c.Cmd, Env: c.Env, StopTimeout: &stop, Labels: t.labels()}
	if len(t.published) > 0 {
		host.PortBindings, config.ExposedPorts = t.published, nat.PortSet{}
		for port := range t.published {
			config.ExposedPorts[port] = struct{}{}
		}
	}
	// It runs as the engine's user and never needs to be another
	_, err := n.cli.ContainerCreate(ctx, config, limits.Writable(host), nil, nil, t.in.Container)
	return err
}

// restartPolicy: with a replica that may be promoted while its node is away,
// a primary mustn't start by itself when that comes back. The watch starts it
// (supervise). Any other instance can't take writes, or has no rival.
func restartPolicy(d *database.ManagedDatabase, in *database.ManagedInstance) container.RestartPolicyMode {
	if in.Role == database.RolePrimary && len(d.Replicas()) == 0 && len(d.Fenced()) == 0 || in.Role == database.RoleReplica {
		return container.RestartPolicyUnlessStopped
	}
	return container.RestartPolicyDisabled
}

// setRestart changes what Docker does with a container that ended.
func (n *node) setRestart(ctx context.Context, c *container.InspectResponse, policy container.RestartPolicyMode) error {
	if c.HostConfig != nil && c.HostConfig.RestartPolicy.Name == policy {
		return nil
	}
	if _, err := n.cli.ContainerUpdate(ctx, c.ID, container.UpdateConfig{RestartPolicy: container.RestartPolicy{Name: policy}}); err != nil {
		return fmt.Errorf("changing when its container restarts: %w", err)
	}
	return nil
}

func (n *node) removeContainer(ctx context.Context, t target) error {
	c, err := n.container(ctx, t)
	if err != nil || c == nil {
		return err
	}
	err = n.cli.ContainerRemove(ctx, c.ID, container.RemoveOptions{Force: true})
	if errdefs.IsNotFound(err) {
		return nil
	}
	return err
}

func (n *node) removeNetwork(ctx context.Context, t target) error {
	name := networkName(t.db.Name)
	found, err := n.cli.NetworkInspect(ctx, name, network.InspectOptions{})
	if errdefs.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if found.Labels[LabelID] != t.db.Stanza {
		return nil
	}
	if err := n.cli.NetworkRemove(ctx, found.ID); err != nil && !errdefs.IsNotFound(err) {
		return fmt.Errorf("removing the network %s: %w", name, err)
	}
	return nil
}

// removeData removes the instance's volumes and the database's snapshots on
// the node: their directory is named by the stanza, which no other database
// ever has.
func (n *node) removeData(ctx context.Context, t target) error {
	if err := n.removeVolumes(ctx, t); err != nil {
		return err
	}
	return n.removeSnapshots(ctx, t)
}

func (n *node) removeSnapshots(ctx context.Context, t target) error {
	if !stanzaPattern.MatchString(t.db.Stanza) {
		return fmt.Errorf("%q isn't the name of a snapshots' directory", t.db.Stanza)
	}
	if _, err := deploy.RunHelper(ctx, n.cli, []string{SnapshotsDir() + ":/databases"},
		"rm", "-rf", "/databases/"+t.db.Stanza); err != nil {
		return fmt.Errorf("removing its snapshots: %w", err)
	}
	return nil
}

// removeVolumes removes the instance's volumes, those that are its own.
func (n *node) removeVolumes(ctx context.Context, t target) error {
	list, err := n.cli.VolumeList(ctx, volume.ListOptions{Filters: filters.NewArgs(filters.Arg("label", LabelID+"="+t.db.Stanza))})
	if err != nil {
		return err
	}
	for _, v := range list.Volumes {
		if v == nil || v.Name != t.in.Data && v.Name != t.in.Config && v.Name != t.in.Runtime {
			continue
		}
		if err := n.cli.VolumeRemove(ctx, v.Name, false); err != nil && !errdefs.IsNotFound(err) {
			return fmt.Errorf("removing the volume %s: %w", v.Name, err)
		}
	}
	return nil
}

func (n *node) hasImage(ctx context.Context, image string) (bool, error) {
	_, _, err := n.cli.ImageInspectWithRaw(ctx, image)
	if errdefs.IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}
