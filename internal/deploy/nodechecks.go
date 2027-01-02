package deploy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/limits"
	"github.com/Zeptile/docktrine/internal/nodechecks"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
)

// What the checks of a node (internal/nodechecks) are judged from, read with
// two helper containers: one that looks at itself, with Docker's settings for
// seccomp and AppArmor or SELinux, and one that reads a few of the node's
// files.

// insideScript prints what a container is held by, and the node's kernel,
// which it shares.
const insideScript = `echo "seccomp $(sed -n 's/^Seccomp:[[:space:]]*//p' /proc/self/status)"
echo "label $(cat /proc/self/attr/apparmor/current 2>/dev/null || cat /proc/self/attr/current 2>/dev/null)" | tr -d '\000'
echo "kernel $(cat /proc/sys/kernel/osrelease)"
echo "version $(cat /proc/sys/kernel/version)"`

// The files of the node that hostScript reads, where they are in its
// container. Of SSH's directory only the settings, not the keys beside them.
var hostPaths = map[string]string{
	"/lib/modules":            "/node/modules",
	"/run/reboot-required":    "/node/reboot-required",
	"/sys/fs/selinux/enforce": "/node/enforce",
	"/etc/ssh/sshd_config":    "/node/sshd_config",
	"/etc/ssh/sshd_config.d":  "/node/sshd_config.d",
}

// hostScript prints a line per fact. A kernel counts when it can load its
// modules: removed ones can leave a directory. "end" says it got there.
const hostScript = `cd /node 2>/dev/null || { echo end; exit 0; }
[ -e reboot-required ] && echo "reboot yes"
[ -e enforce ] && echo "enforce $(cat enforce 2>/dev/null)"
for m in modules/*/modules.dep; do [ -e "$m" ] && m="${m%/modules.dep}" && echo "module ${m#modules/}"; done
for f in sshd_config sshd_config.d/*; do
	[ -e "$f" ] || [ -L "$f" ] || continue
	if [ -f "$f" ] && [ -r "$f" ]; then echo "file $f"; head -c 65536 "$f" | sed 's/^/| /'; echo; else echo "unread $f"; fi
done
echo end`

// ReadNode reads a node for its checks. What can't be read is in the errors
// of the answer.
func ReadNode(ctx context.Context, server *database.Server) nodechecks.Facts {
	f := nodechecks.Facts{}
	cli, err := connect(server)
	if err != nil {
		f.Err = err
		return f
	}
	defer cli.Close()
	info, err := cli.Info(ctx)
	if err != nil {
		f.Err = err
		return f
	}
	f.OS, f.Docker, f.Options, f.Warnings = info.OperatingSystem, info.ServerVersion, info.SecurityOptions, info.Warnings
	if v, err := cli.ServerVersion(ctx); err == nil {
		f.DockerOwn = strings.HasPrefix(v.Platform.Name, "Docker Engine")
		for _, c := range v.Components {
			if c.Name == "runc" {
				f.Runc = c.Version
			}
		}
	}
	if out, err := runHelper(ctx, cli, nil, nil, "sh", "-c", insideScript); err != nil {
		f.InsideErr = err
	} else {
		parseInside(out, &f)
	}
	if out, err := readHost(ctx, cli); err != nil {
		f.HostErr = err
	} else {
		f.HostErr = parseHost(out, &f)
	}
	return f
}

// readHost runs hostScript with those of hostPaths that the node has. They're
// mounts, not binds: Docker would make a missing directory for a bind.
func readHost(ctx context.Context, cli *client.Client) (string, error) {
	paths := []string{}
	for p := range hostPaths {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for {
		// SELinux would keep a container from the node's files
		host := &container.HostConfig{SecurityOpt: []string{"label=disable"}}
		for _, p := range paths {
			host.Mounts = append(host.Mounts, mount.Mount{Type: mount.TypeBind, Source: p, Target: hostPaths[p], ReadOnly: true})
		}
		out, err := runHelperIn(ctx, cli, host, nil, "sh", "-c", hostScript)
		left := slices.DeleteFunc(slices.Clone(paths), func(p string) bool { return missingSource(err, p) })
		if err == nil || len(left) == len(paths) {
			return out, err
		}
		paths = left
	}
}

// missingSource says whether err is Docker's about a mount whose source, p,
// isn't there.
func missingSource(err error, p string) bool {
	return err != nil && strings.HasSuffix(strings.TrimSpace(err.Error()), "bind source path does not exist: "+p)
}

func parseInside(out string, f *nodechecks.Facts) {
	for _, line := range strings.Split(out, "\n") {
		key, value, _ := strings.Cut(line, " ")
		value = strings.TrimSpace(value)
		switch key {
		case "seccomp":
			f.Seccomp = value
		case "label":
			f.Label = value
		case "kernel":
			f.Kernel = value
		case "version":
			f.KernelVersion = value
		}
	}
}

func parseHost(out string, f *nodechecks.Facts) error {
	f.SSH.Files = map[string]string{}
	file, ended := "", false
	for _, line := range strings.Split(out, "\n") {
		key, value, _ := strings.Cut(line, " ")
		switch key {
		case "reboot":
			f.RebootRequired = true
		case "enforce":
			f.Enforce = value
		case "module":
			f.Kernels = append(f.Kernels, value)
		case "file":
			file = "/etc/ssh/" + value
			f.SSH.Files[file] = ""
		case "|":
			f.SSH.Files[file] += value + "\n"
		case "unread":
			f.SSH.Unread = append(f.SSH.Unread, "/etc/ssh/"+value)
		case "end":
			ended = true
		}
	}
	if !ended {
		return errors.New("the answer was cut short")
	}
	return nil
}

// ReadGateway reads what's only looked at on the machine Docktrine runs on:
// its own containers, and what runs beside them. port is the one Docktrine
// listens on.
func ReadGateway(ctx context.Context, server *database.Server, port string) *nodechecks.Gateway {
	g := &nodechecks.Gateway{}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		g.Container = true
	}
	cli, err := connect(server)
	if err != nil {
		g.OwnErr, g.AppsErr = err, err
		return g
	}
	defer cli.Close()
	if g.Container {
		g.OwnErr = readOwn(ctx, cli, port, g)
	}
	running, err := RunningContainers(ctx, server)
	g.AppsErr = err
	for _, c := range running {
		switch {
		case c.Environment != nil:
			if name := c.Environment.App + "/" + c.Environment.Environment; !slices.Contains(g.Apps, name) {
				g.Apps = append(g.Apps, name)
			}
		case !c.Own:
			g.Others = append(g.Others, c.Name)
		}
	}
	return g
}

func readOwn(ctx context.Context, cli *client.Client, port string, g *nodechecks.Gateway) error {
	own, err := ownContainer(ctx, cli)
	if err != nil {
		return err
	}
	g.HostNetwork = own.HostConfig.NetworkMode.IsHost()
	for p, bindings := range own.HostConfig.PortBindings {
		if p.Port() != port || p.Proto() != "tcp" {
			continue
		}
		for _, b := range bindings {
			g.Published = append(g.Published, b.HostIP)
		}
	}
	if !dropsAll(own.HostConfig) {
		g.Loose = append(g.Loose, "docktrine")
	}
	lb, err := cli.ContainerInspect(ctx, "docktrine-lb")
	if errdefs.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !limits.Are(lb.HostConfig, "NET_BIND_SERVICE") {
		g.Loose = append(g.Loose, "docktrine-lb")
	}
	return nil
}

// ownContainer is the one Docktrine runs in: a container's hostname is its ID
// unless it was given one, and the compose files name it docktrine.
func ownContainer(ctx context.Context, cli *client.Client) (*types.ContainerJSON, error) {
	names := []string{"docktrine"}
	if h, err := os.Hostname(); err == nil {
		names = []string{h, "docktrine"}
	}
	for _, name := range names {
		c, err := cli.ContainerInspect(ctx, name)
		if errdefs.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if c.ContainerJSONBase != nil && c.HostConfig != nil {
			return &c, nil
		}
	}
	return nil, fmt.Errorf("there's no container called docktrine")
}

// dropsAll says whether a container was started without Docker's own
// capabilities and without new privileges, as Docktrine's compose files do.
func dropsAll(h *container.HostConfig) bool {
	return !h.Privileged && slices.ContainsFunc(h.CapDrop, func(c string) bool { return strings.EqualFold(c, "ALL") }) &&
		slices.ContainsFunc(h.SecurityOpt, func(o string) bool {
			return strings.HasPrefix(o, "no-new-privileges") && !strings.HasSuffix(o, "false")
		})
}

// IngressSocket is how the node's ingress reaches Docker, one of Socket…, or
// "not installed".
func IngressSocket(ctx context.Context, server *database.Server) string {
	cli, err := connect(server)
	if err != nil {
		return SocketUnknown
	}
	defer cli.Close()
	s := InspectIngress(ctx, cli)
	if s.Socket == "" {
		return s.Status
	}
	return s.Socket
}
