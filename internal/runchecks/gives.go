// Package runchecks says what a container's settings give it: what a deploy
// asked for, what runs, how the two differ, and what of it reaches the node.
// Reading a node, and what a deploy records, is internal/deploy's. Design:
// docs/plans/container-security.md, "Seeing it".
package runchecks

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
)

// Gives is what one container's settings give it.
type Gives struct {
	Privileged bool `json:"privileged,omitempty"`
	// It runs in gVisor, not on the node's own kernel
	Sandbox bool `json:"sandbox,omitempty"`
	// New privileges (setuid binaries) aren't refused
	NewPrivileges bool `json:"new_privileges,omitempty"`
	// Its own filesystem isn't read-only
	Writable bool `json:"writable,omitempty"`
	// It runs as root, or as its image says, which may be that
	Root bool `json:"root,omitempty"`
	// The most processes; 0 for no limit
	Pids         int64    `json:"pids,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	Mounts       []Mount  `json:"mounts,omitempty"`
	// What else reaches the node, and what doesn't but is loose, each as in
	// "it sees the node's processes"
	Node  []string `json:"node,omitempty"`
	Other []string `json:"other,omitempty"`
}

// Mount is a path of the node's, or a volume.
type Mount struct {
	Path string `json:"path,omitempty"`
	// A volume's name. In what runs, only one that is a path or a device of
	// the node's, which is Path
	Volume string `json:"volume,omitempty"`
	Write  bool   `json:"write,omitempty"`
}

const (
	// gVisor's name among a node's runtimes (deploy.SandboxRuntime)
	sandboxRuntime = "runsc"

	hostNetwork  = "is on the node's own network"
	otherVolumes = "takes another container's volumes"
)

// Every capability Linux has, for `cap_add: [ALL]` and privileged ones.
var everyCapability = strings.Fields(`AUDIT_CONTROL AUDIT_READ AUDIT_WRITE BLOCK_SUSPEND BPF
	CHECKPOINT_RESTORE CHOWN DAC_OVERRIDE DAC_READ_SEARCH FOWNER FSETID IPC_LOCK IPC_OWNER KILL
	LEASE LINUX_IMMUTABLE MAC_ADMIN MAC_OVERRIDE MKNOD NET_ADMIN NET_BIND_SERVICE NET_BROADCAST
	NET_RAW PERFMON SETFCAP SETGID SETPCAP SETUID SYSLOG SYS_ADMIN SYS_BOOT SYS_CHROOT SYS_MODULE
	SYS_NICE SYS_PACCT SYS_PTRACE SYS_RAWIO SYS_RESOURCE SYS_TIME SYS_TTY_CONFIG WAKE_ALARM`)

// Capabilities are what a container has with these, as Docker works it out:
// what's dropped goes first, and what's added counts also when dropped.
func Capabilities(add, drop []string) []string {
	names := func(list []string) []string {
		out := []string{}
		for _, c := range list {
			out = append(out, manifest.CapabilityName(c))
		}
		return out
	}
	add, drop = names(add), names(drop)
	out := []string{}
	for _, c := range everyCapability {
		has := manifest.IsDockerCapability(c) && !slices.Contains(drop, "ALL")
		if slices.Contains(add, "ALL") {
			has = true
		}
		if has && !slices.Contains(drop, c) || slices.Contains(add, c) {
			out = append(out, c)
		}
	}
	// One that's newer than the list
	for _, c := range add {
		if c != "ALL" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// Namespace is what sharing one of the node's namespaces, or another
// container's, gives. value is Docker's or compose's: host, container:<id>,
// service:<name>.
func (g *Gives) Namespace(kind, value string) {
	switch {
	case value == "host":
		g.Node = append(g.Node, map[string]string{
			"network": hostNetwork,
			"pid":     "sees the node's processes",
			"ipc":     "shares the node's memory segments (ipc: host)",
			"uts":     "shares the node's hostname (uts: host)",
			"user":    "is left out of the node's user namespaces (userns: host)",
		}[kind])
	case strings.HasPrefix(value, "container:"), strings.HasPrefix(value, "service:"):
		g.Other = append(g.Other, fmt.Sprintf("shares another container's %s namespace", kind))
	}
}

// SecurityOption adds one of Docker's or compose's security options.
func (g *Gives) SecurityOption(option string) {
	i := strings.IndexAny(option, ":=")
	if i < 0 {
		return
	}
	switch key, value := option[:i], option[i+1:]; {
	case key == "seccomp" && value == "unconfined":
		g.Node = append(g.Node, "has no seccomp filter")
	case key == "seccomp" && value != "builtin":
		g.Other = append(g.Other, "has a seccomp filter of its own")
	case key == "apparmor" && value == "unconfined":
		g.Node = append(g.Node, "isn't held by AppArmor")
	case key == "apparmor" && value != "" && value != "docker-default":
		g.Other = append(g.Other, "has the AppArmor profile "+value)
	case key == "label" && value == "disable":
		g.Node = append(g.Node, "isn't held by SELinux")
	case key == "systempaths" && value == "unconfined":
		g.Node = append(g.Node, "sees all of the node's /proc and /sys")
	}
}

// Device adds a device of the node's.
func (g *Gives) Device(p string) { g.Node = append(g.Node, "has the node's device "+p) }

// DeviceRule adds a device_cgroup_rule.
func (g *Gives) DeviceRule(rule string) {
	g.Node = append(g.Node, "may use the node's devices "+rule)
}

// Sysctl adds a kernel setting of the container's own namespaces.
func (g *Gives) Sysctl(name string) { g.Other = append(g.Other, "sets "+name) }

// OtherVolumes says that it has volumes that aren't named here.
func (g *Gives) OtherVolumes() { g.Other = append(g.Other, otherVolumes) }

// Of is what Docker says a container has. volumes are the node's volumes
// that are a path or a device of its own, by name.
func Of(config *container.Config, host *container.HostConfig, mounts []container.MountPoint, volumes map[string]string) Gives {
	g := Gives{Privileged: host.Privileged, Sandbox: host.Runtime == sandboxRuntime, NewPrivileges: true, Writable: !host.ReadonlyRootfs,
		Root: config == nil || manifest.IsRootUser(config.User), Capabilities: Capabilities(host.CapAdd, host.CapDrop)}
	if host.PidsLimit != nil {
		g.Pids = max(*host.PidsLimit, 0)
	}
	if g.Privileged {
		g.Capabilities = slices.Clone(everyCapability)
	}
	// Docker takes SELinux off these by itself
	unlabelled := host.Privileged || host.PidMode.IsHost() || host.IpcMode.IsHost()
	for _, o := range host.SecurityOpt {
		if rest, ok := strings.CutPrefix(o, "no-new-privileges"); ok {
			g.NewPrivileges = len(rest) > 1 && rest[1:] != "true"
			continue
		}
		if !(unlabelled && strings.HasPrefix(o, "label")) {
			g.SecurityOption(o)
		}
	}
	if !host.Privileged && host.MaskedPaths != nil && len(host.MaskedPaths) == 0 {
		g.SecurityOption("systempaths=unconfined")
	}
	g.Namespace("network", string(host.NetworkMode))
	g.Namespace("pid", string(host.PidMode))
	g.Namespace("ipc", string(host.IpcMode))
	g.Namespace("uts", string(host.UTSMode))
	g.Namespace("user", string(host.UsernsMode))
	for _, d := range host.Devices {
		g.Device(d.PathOnHost)
	}
	for _, r := range host.DeviceCgroupRules {
		g.DeviceRule(r)
	}
	for name := range host.Sysctls {
		g.Sysctl(name)
	}
	if len(host.VolumesFrom) > 0 {
		g.OtherVolumes()
	}
	for _, m := range mounts {
		switch m.Type {
		case mount.TypeBind:
			g.Mounts = append(g.Mounts, Mount{Path: path.Clean(m.Source), Write: m.RW})
		case mount.TypeVolume:
			if p := volumes[m.Name]; p != "" {
				g.Mounts = append(g.Mounts, Mount{Path: path.Clean(p), Volume: m.Name, Write: m.RW})
			}
		}
	}
	return g
}

// Merge is what either gives: a deployment's containers are made again, on
// other nodes or later, and each time it's worked out anew.
func Merge(a, b Gives) Gives {
	a.Privileged = a.Privileged || b.Privileged
	a.Sandbox = a.Sandbox && b.Sandbox
	a.NewPrivileges = a.NewPrivileges || b.NewPrivileges
	a.Writable = a.Writable || b.Writable
	a.Root = a.Root || b.Root
	if a.Pids == 0 || b.Pids == 0 {
		a.Pids = 0
	} else {
		a.Pids = max(a.Pids, b.Pids)
	}
	a.Capabilities = union(a.Capabilities, b.Capabilities)
	a.Mounts = union(a.Mounts, b.Mounts)
	a.Node = union(a.Node, b.Node)
	a.Other = union(a.Other, b.Other)
	return a
}

func union[T comparable](a, b []T) []T {
	out := slices.Clone(a)
	for _, x := range b {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// More is what a running container has that its deployment didn't give it,
// each as in "it is privileged"; none when it's as deployed, or stricter.
func More(running, deployed Gives) []string {
	out := []string{}
	if deployed.Sandbox && !running.Sandbox {
		out = append(out, "isn't in gVisor")
	}
	if running.Privileged && !deployed.Privileged {
		// Every capability and device with it
		out = append(out, "is privileged")
	} else if more := without(running.Capabilities, deployed.Capabilities); len(more) > 0 && !deployed.Privileged {
		out = append(out, "has the "+plural(len(more), "capability", "capabilities")+" "+strings.Join(more, ", "))
	}
	out = append(out, without(running.Node, deployed.Node)...)
	if !slices.Contains(deployed.Other, otherVolumes) {
		for _, m := range running.Mounts {
			there, write := false, false
			for _, d := range deployed.Mounts {
				if m.Volume != "" && d.Volume == m.Volume || m.Volume == "" && d.Volume == "" && d.Path == m.Path {
					there, write = true, write || d.Write
				}
			}
			if !there {
				out = append(out, m.String())
			} else if m.Write && !write {
				out = append(out, "can write to the node's "+m.Path+", which it was given to read")
			}
		}
	}
	if running.NewPrivileges && !deployed.NewPrivileges {
		out = append(out, "can gain new privileges")
	}
	if running.Root && !deployed.Root {
		out = append(out, "runs as root")
	}
	if running.Writable && !deployed.Writable {
		out = append(out, "can write to its own filesystem")
	}
	switch {
	case deployed.Pids == 0 || running.Pids > 0 && running.Pids <= deployed.Pids:
	case running.Pids == 0:
		out = append(out, "has no limit on processes")
	default:
		out = append(out, fmt.Sprintf("may have %d processes instead of %d", running.Pids, deployed.Pids))
	}
	return append(out, without(running.Other, deployed.Other)...)
}

func plural(n int, one, more string) string {
	if n == 1 {
		return one
	}
	return more
}

func without(list, known []string) []string {
	out := []string{}
	for _, x := range list {
		if !slices.Contains(known, x) && !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// Reaches is how a container reaches its node besides the network it's on.
// A container that has Docker's settings reaches it in no way.
func (g Gives) Reaches() []string {
	out := []string{}
	if g.Privileged {
		out = append(out, "is privileged")
	} else {
		more := slices.DeleteFunc(slices.Clone(g.Capabilities), manifest.IsDockerCapability)
		if len(more) > 0 {
			out = append(out, "has the "+plural(len(more), "capability", "capabilities")+" "+strings.Join(more, ", "))
		}
	}
	for _, m := range g.Mounts {
		// The node's time zone, which half of all images are given
		if m.Path != "" && (m.Write || m.Path != "/etc/localtime" && m.Path != "/etc/timezone") {
			out = append(out, m.String())
		}
	}
	return without(append(out, g.Node...), nil)
}

// Sockets that whoever has them can start any container with.
var runtimeSockets = []string{"/run/docker.sock", "/run/containerd/containerd.sock", "/run/podman/podman.sock"}

func (m Mount) String() string {
	p := m.Path
	if rest, ok := strings.CutPrefix(p, "/var/run"); ok && (rest == "" || rest[0] == '/') {
		p = "/run" + rest
	}
	through := ""
	if m.Volume != "" {
		through = " through the volume " + m.Volume
	}
	for _, s := range runtimeSockets {
		if p == s {
			// Read-only is no limit on a socket
			return "has the node's " + map[bool]string{true: "Docker", false: "container"}[s == runtimeSockets[0]] + " socket (" + m.Path + ")" + through
		}
	}
	readOnly := ""
	if !m.Write {
		readOnly = ", read-only"
	}
	if strings.HasPrefix(runtimeSockets[0], strings.TrimSuffix(p, "/")+"/") {
		return "mounts the node's " + m.Path + ", with its Docker socket in it" + through
	}
	return "mounts the node's " + m.Path + through + readOnly
}
