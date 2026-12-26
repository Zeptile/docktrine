package runchecks

import (
	"reflect"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
)

func TestCapabilities(t *testing.T) {
	for _, tc := range []struct {
		add, drop string
		has, not  string
		count     int
	}{
		{"", "", "NET_RAW CHOWN", "SYS_ADMIN", 14},
		{"", "NET_RAW", "CHOWN", "NET_RAW", 13},
		{"CAP_CHOWN", "ALL", "CHOWN", "NET_RAW", 1},
		{"NET_RAW", "NET_RAW", "NET_RAW", "", 14},
		{"ALL", "SYS_ADMIN", "NET_ADMIN", "SYS_ADMIN", len(everyCapability) - 1},
		{"SOMETHING_NEW", "ALL", "SOMETHING_NEW", "CHOWN", 1},
	} {
		got := Capabilities(strings.Fields(tc.add), strings.Fields(tc.drop))
		all := " " + strings.Join(got, " ") + " "
		for _, c := range strings.Fields(tc.has) {
			if !strings.Contains(all, " "+c+" ") {
				t.Errorf("+%s -%s: no %s in %v", tc.add, tc.drop, c, got)
			}
		}
		if tc.not != "" && strings.Contains(all, " "+tc.not+" ") || len(got) != tc.count {
			t.Errorf("+%s -%s: %d, %v", tc.add, tc.drop, len(got), got)
		}
	}
}

func of(change func(*container.HostConfig), mounts ...container.MountPoint) Gives {
	pids := int64(2048)
	h := &container.HostConfig{CapDrop: []string{"NET_RAW"}, SecurityOpt: []string{"no-new-privileges:true"}, Resources: container.Resources{PidsLimit: &pids}}
	change(h)
	return Of(&container.Config{User: "101"}, h, mounts, map[string]string{"sneaky": "/etc", "disk": "/dev/sda1"})
}

func TestMoreAndReaches(t *testing.T) {
	bind := func(p string, rw bool) container.MountPoint {
		return container.MountPoint{Type: mount.TypeBind, Source: p, RW: rw}
	}
	same := func(*container.HostConfig) {}
	deployed := of(same, bind("/srv/data", false))
	for name, tc := range map[string]struct {
		running       Gives
		more, reaches []string
	}{
		"as deployed":       {of(same, bind("/srv/data/", false)), nil, []string{"mounts the node's /srv/data, read-only"}},
		"stricter":          {of(func(h *container.HostConfig) { h.CapDrop = []string{"ALL"}; h.ReadonlyRootfs = true }), nil, nil},
		"plain volume":      {of(same, container.MountPoint{Type: mount.TypeVolume, Name: "x", Source: "/var/lib/docker/volumes/x/_data", RW: true}), nil, nil},
		"a time zone":       {of(same, bind("/etc/localtime", false)), []string{"mounts the node's /etc/localtime, read-only"}, nil},
		"written to":        {of(same, bind("/srv/data", true)), []string{"can write to the node's /srv/data, which it was given to read"}, []string{"mounts the node's /srv/data"}},
		"the socket":        {of(same, bind("/var/run/docker.sock", false)), []string{"has the node's Docker socket (/var/run/docker.sock)"}, []string{"has the node's Docker socket (/var/run/docker.sock)"}},
		"its directory":     {of(same, bind("/var/run", true)), []string{"mounts the node's /var/run, with its Docker socket in it"}, []string{"mounts the node's /var/run, with its Docker socket in it"}},
		"everything":        {of(same, bind("/", false)), []string{"mounts the node's /, with its Docker socket in it"}, []string{"mounts the node's /, with its Docker socket in it"}},
		"a volume that's /": {of(same, container.MountPoint{Type: mount.TypeVolume, Name: "sneaky"}), []string{"mounts the node's /etc through the volume sneaky, read-only"}, []string{"mounts the node's /etc through the volume sneaky, read-only"}},
		"privileged, and what Docker does to its labels": {of(func(h *container.HostConfig) {
			h.Privileged = true
			h.SecurityOpt = append(h.SecurityOpt, "label=disable")
		}), []string{"is privileged"}, []string{"is privileged"}},
		"unconfined": {of(func(h *container.HostConfig) {
			h.SecurityOpt = []string{"seccomp=unconfined", "apparmor:unconfined"}
			h.MaskedPaths = []string{}
		}), []string{"has no seccomp filter", "isn't held by AppArmor", "sees all of the node's /proc and /sys", "can gain new privileges"},
			[]string{"has no seccomp filter", "isn't held by AppArmor", "sees all of the node's /proc and /sys"}},
		"capabilities": {of(func(h *container.HostConfig) { h.CapDrop, h.CapAdd = nil, []string{"CAP_SYS_ADMIN"} }),
			[]string{"has the capabilities NET_RAW, SYS_ADMIN"}, []string{"has the capability SYS_ADMIN"}},
		"namespaces": {of(func(h *container.HostConfig) {
			h.NetworkMode, h.PidMode, h.IpcMode = "host", "container:abc", "private"
		}),
			[]string{hostNetwork, "shares another container's pid namespace"}, []string{hostNetwork}},
		"no limit": {of(func(h *container.HostConfig) { h.PidsLimit = nil }), []string{"has no limit on processes"}, nil},
		"a higher limit": {of(func(h *container.HostConfig) { n := int64(9000); h.PidsLimit = &n }),
			[]string{"may have 9000 processes instead of 2048"}, nil},
	} {
		if got := More(tc.running, deployed); len(got)+len(tc.more) > 0 && !reflect.DeepEqual(got, tc.more) {
			t.Errorf("%s: more is %q, want %q", name, got, tc.more)
		}
		if got := tc.running.Reaches(); len(got)+len(tc.reaches) > 0 && !reflect.DeepEqual(got, tc.reaches) {
			t.Errorf("%s: reaches %q, want %q", name, got, tc.reaches)
		}
	}
	privileged := of(func(h *container.HostConfig) { h.Privileged = true })
	if got := More(privileged, Gives{Privileged: true, Writable: true, Capabilities: Capabilities(nil, nil), Pids: 2048}); len(got) > 0 {
		t.Errorf("privileged on purpose: %q", got)
	}
	sandboxed := deployed
	sandboxed.Sandbox = true
	if got := More(deployed, sandboxed); !reflect.DeepEqual(got, []string{"isn't in gVisor"}) {
		t.Errorf("out of gVisor: %q", got)
	}
	if got := More(of(func(h *container.HostConfig) { h.Runtime = "runsc" }), sandboxed); len(got) > 0 {
		t.Errorf("in gVisor: %q", got)
	}
	root := deployed
	root.Root, root.Writable = true, true
	deployed.Writable = false
	if got := More(root, deployed); !reflect.DeepEqual(got, []string{"runs as root", "can write to its own filesystem"}) {
		t.Errorf("root: %q", got)
	}
	if got := More(root, Merge(deployed, root)); len(got) > 0 {
		t.Errorf("merged: %q", got)
	}
}

func TestCovers(t *testing.T) {
	a := &Acceptance{Container: "agent", Image: "reg.example:5000/agent:1", Reaches: []string{"is privileged", hostNetwork}}
	for image, want := range map[string]bool{"reg.example:5000/agent:2": true, "reg.example:5000/agent@sha256:ab": true, "reg.example:5000/other:1": false, "agent:1": false} {
		if got := a.Covers(&Container{Status: Foreign, Name: "agent", Image: image, Reaches: []string{hostNetwork}}); got != want {
			t.Errorf("%s: %v", image, got)
		}
	}
	if a.Covers(&Container{Status: Foreign, Name: "agent", Image: a.Image, Reaches: []string{hostNetwork, "mounts the node's /etc"}}) {
		t.Error("covers a new way to the node")
	}
	if (*Acceptance)(nil).Covers(&Container{Status: Foreign}) {
		t.Error("nothing covers it")
	}
}
