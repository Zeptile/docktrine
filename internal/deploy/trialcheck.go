package deploy

import (
	"archive/tar"
	"context"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
)

// What a security trial looks at before it starts: what the app's volumes
// let the user it will have do, as an app may look healthy while it can't
// save anything.

// TrialPlan is what trying a profile would do.
type TrialPlan struct {
	App         string            `json:"app"`
	Environment string            `json:"environment"`
	From        manifest.Security `json:"from"`
	To          manifest.Security `json:"to"`
	Minutes     int               `json:"minutes"`
	// It's down for a moment while its containers are replaced, and why
	Gap string `json:"gap,omitempty"`
	// Files the app can write to now, and couldn't then
	Volumes []VolumeProblem `json:"volumes"`
	// What else to know first
	Notes []string `json:"notes"`
	// Why it can't start like this
	Blocked []string `json:"blocked"`

	before map[string]database.TrialContainer
}

// VolumeProblem is a volume with files the app couldn't write to.
type VolumeProblem struct {
	Node    string `json:"node"`
	Service string `json:"service,omitempty"`
	// The volume's name, or the node's path
	Volume string `json:"volume"`
	Path   string `json:"path"`
	// The user the app would have
	User string `json:"user"`
	// How many of the files looked at, and one of them
	Files   int    `json:"files"`
	Looked  int    `json:"looked"`
	Example string `json:"example"`
	// Who the example belongs to, as user:group
	Owner string `json:"owner"`
}

func (v VolumeProblem) String() string {
	service := ""
	if v.Service != "" {
		service = " (" + v.Service + ")"
	}
	return fmt.Sprintf("%s on %s, at %s%s: user %s can't write to %d of the %d files looked at, such as %s, which is %s's",
		v.Volume, v.Node, v.Path, service, v.User, v.Files, v.Looked, v.Example, v.Owner)
}

// filesLooked is how many files of a volume are looked at.
const filesLooked = 5000

// identity is who a process is, to files.
type identity struct {
	uid    int64
	groups []int64
	// Root with the capability to write anywhere
	all bool
}

// ownedFile is one file of a volume.
type ownedFile struct {
	uid, gid int64
	mode     int64
	path     string
}

func (i identity) writes(f ownedFile) bool {
	switch {
	case i.all, f.uid == i.uid:
		// The owner can give itself the right
		return true
	case slices.Contains(i.groups, f.gid):
		return f.mode&0o020 != 0
	}
	return f.mode&0o002 != 0
}

// identify finds a container's user, as "name", "7" or "7:8", in its image's
// passwd and group files, the way Docker does.
func identify(user, passwd, group string) (identity, error) {
	name, groupName, hasGroup := strings.Cut(user, ":")
	if name == "" {
		name = "0"
	}
	id, known := identity{}, false
	uid, numErr := strconv.ParseInt(name, 10, 64)
	id.uid, id.groups = uid, []int64{0}
	for _, line := range strings.Split(passwd, "\n") {
		f := strings.Split(line, ":")
		if len(f) < 4 || f[0] != name && f[2] != name {
			continue
		}
		u, err1 := strconv.ParseInt(f[2], 10, 64)
		g, err2 := strconv.ParseInt(f[3], 10, 64)
		if err1 == nil && err2 == nil {
			id.uid, id.groups, name, known = u, []int64{g}, f[0], true
			break
		}
	}
	if !known && numErr != nil {
		return id, fmt.Errorf("the image has no user %s", name)
	}
	if hasGroup {
		g, err := strconv.ParseInt(groupName, 10, 64)
		for _, line := range strings.Split(group, "\n") {
			if f := strings.Split(line, ":"); len(f) >= 3 && f[0] == groupName {
				g, err = strconv.ParseInt(f[2], 10, 64)
			}
		}
		if err != nil {
			return id, fmt.Errorf("the image has no group %s", groupName)
		}
		id.groups = []int64{g}
		return id, nil
	}
	for _, line := range strings.Split(group, "\n") {
		if f := strings.Split(line, ":"); len(f) >= 4 && known && slices.Contains(strings.Split(strings.TrimSpace(f[3]), ","), name) {
			if g, err := strconv.ParseInt(f[2], 10, 64); err == nil {
				id.groups = append(id.groups, g)
			}
		}
	}
	return id, nil
}

// writesAnywhere says whether root keeps DAC_OVERRIDE.
func writesAnywhere(profile string, add, drop []string) bool {
	has := func(list []string) bool {
		return slices.ContainsFunc(list, func(c string) bool {
			c = manifest.CapabilityName(c)
			return c == "DAC_OVERRIDE" || c == "ALL"
		})
	}
	return has(add) || profile != manifest.ProfileStrict && !has(drop)
}

// parseFiles reads `stat -c "%u %g %a %n"` lines.
func parseFiles(out string) []ownedFile {
	files := []ownedFile{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.SplitN(line, " ", 4)
		if len(f) != 4 {
			continue
		}
		uid, err1 := strconv.ParseInt(f[0], 10, 64)
		gid, err2 := strconv.ParseInt(f[1], 10, 64)
		mode, err3 := strconv.ParseInt(f[2], 8, 64)
		if err1 == nil && err2 == nil && err3 == nil {
			files = append(files, ownedFile{uid: uid, gid: gid, mode: mode, path: f[3]})
		}
	}
	return files
}

// readFrom reads a small file of a container; "" when it has none.
func readFrom(ctx context.Context, cli *client.Client, id, name string) string {
	r, _, err := cli.CopyFromContainer(ctx, id, name)
	if err != nil {
		return ""
	}
	defer r.Close()
	tr := tar.NewReader(r)
	if h, err := tr.Next(); err != nil || h.Typeflag != tar.TypeReg {
		return ""
	}
	data, _ := io.ReadAll(io.LimitReader(tr, 1<<20))
	return string(data)
}

// planTrial looks at what trying to would do. It changes nothing.
func (d *Deployer) planTrial(ctx context.Context, env *database.Environment, dep *database.Deployment, to manifest.Security, minutes int) (*TrialPlan, error) {
	spec := dep.Spec
	p := &TrialPlan{App: env.App, Environment: env.Name, From: *spec.Security.Resolved(), To: *to.Resolved(), Minutes: minutes,
		Volumes: []VolumeProblem{}, Notes: []string{}, Blocked: []string{}, before: map[string]database.TrialContainer{}}
	stack := spec.Compose != "" || spec.Source != nil
	if !spec.ReplicaKeys().Replicated() {
		switch {
		case stack:
			p.Gap = "a stack's containers are replaced in place"
		case len(spec.Publish)+len(spec.Routes)+len(spec.Private) > 0:
			p.Gap = "only one container at a time can have its published port"
		}
	}
	if spec.Setup != nil && spec.Setup.Always {
		p.Notes = append(p.Notes, "Its setup command runs again, as on every deploy.")
	}
	for _, name := range nodesOf(env) {
		err := d.onNode(name, func(_ context.Context, cli *client.Client, _ *database.Server) error {
			return p.look(ctx, cli, env, name, stack)
		})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	if len(p.before) == 0 {
		p.Blocked = append(p.Blocked, "none of its containers is there to compare with: deploy it first")
	}
	for _, list := range []*[]string{&p.Blocked, &p.Notes} {
		sort.Strings(*list)
		*list = slices.Compact(*list)
	}
	return p, nil
}

func (p *TrialPlan) look(ctx context.Context, cli *client.Client, env *database.Environment, node string, stack bool) error {
	list, err := environmentContainers(ctx, cli, workloadOf(env))
	if err != nil {
		return err
	}
	if p.To.AnySandboxed() {
		info, err := cli.Info(ctx)
		if err != nil {
			return err
		}
		if why := sandboxMissing(info, cli.ClientVersion()); why != "" {
			p.Blocked = append(p.Blocked, node+" can't run it in gVisor: "+why)
		}
	}
	for _, c := range list {
		in, err := cli.ContainerInspect(ctx, c.ID)
		if err != nil {
			return err
		}
		service := c.Labels["com.docker.compose.service"]
		trouble := troubleOf(in)
		name := service
		if name == "" {
			name = "the app"
		}
		p.before[c.ID] = database.TrialContainer{Name: service, Node: node, Trouble: trouble.what != "" || trouble.stopped}
		if trouble.what != "" {
			p.Notes = append(p.Notes, fmt.Sprintf("%s has trouble already (it %s), so the watch leaves it out.", name, trouble.what))
		}
		if !in.State.Running {
			continue
		}
		image, err := cli.ImageInspect(ctx, in.Image)
		imageUser := ""
		if err == nil && image.Config != nil {
			imageUser = image.Config.User
		}
		if now, err := cli.ImageInspect(ctx, in.Config.Image); err == nil && now.ID != in.Image {
			p.Notes = append(p.Notes, fmt.Sprintf("%s has moved on %s since %s started: this also changes its version.", in.Config.Image, node, name))
		}

		from, to := p.From.ForService(service), p.To.ForService(service)
		user := newUser(in.Config.User, imageUser, p.From, p.To, service)
		if to.Profile == manifest.ProfileStrict && to.User == "" && user == imageUser && manifest.IsRootUser(user) {
			hint := ""
			if ids := workerUsers(ctx, cli, c.ID); len(ids) > 0 {
				hint = fmt.Sprintf(" (its processes switch to user %s: try that)", strings.Join(ids, " or "))
			}
			key := "user"
			if stack {
				key = "services." + service + ".user"
			}
			p.Blocked = append(p.Blocked, fmt.Sprintf("%s runs as root, which the strict profile doesn't do by itself: set security.%s%s", name, key, hint))
			continue
		}
		if err := p.volumes(ctx, cli, in, node, service, user, from, to); err != nil {
			p.Notes = append(p.Notes, fmt.Sprintf("Whether %s can still write to its volumes on %s isn't known: %v.", name, node, err))
		}
	}
	return nil
}

// newUser is the user a container would have. now is the one it has, which
// is its image's, the compose file's or the old profile's.
func newUser(now, image string, from, to manifest.Security, service string) string {
	file := now
	if now == image || now == from.ForService(service).User {
		file = ""
	}
	_, named := to.Services[service]
	switch own := to.ForService(service).User; {
	case own != "" && (named || file == ""):
		return own
	case file != "":
		return file
	}
	return image
}

// workerUsers are the users, other than root, that a container's processes
// run as.
func workerUsers(ctx context.Context, cli *client.Client, id string) []string {
	top, err := cli.ContainerTop(ctx, id, []string{"-eo", "pid,uid"})
	if err != nil {
		return nil
	}
	out := []string{}
	for _, row := range top.Processes {
		if len(row) > 1 && row[1] != "0" && !slices.Contains(out, row[1]) {
			out = append(out, row[1])
		}
	}
	sort.Strings(out)
	return out
}

// volumes finds the files the container can write to now, and couldn't as
// user with the new profile.
func (p *TrialPlan) volumes(ctx context.Context, cli *client.Client, in types.ContainerJSON, node, service, user string, from, to manifest.Security) error {
	mounts := slices.DeleteFunc(slices.Clone(in.Mounts), func(m types.MountPoint) bool {
		return !m.RW || m.Type != mount.TypeVolume && m.Type != mount.TypeBind
	})
	if len(mounts) == 0 {
		return nil
	}
	passwd, group := readFrom(ctx, cli, in.ID, "/etc/passwd"), readFrom(ctx, cli, in.ID, "/etc/group")
	old, err := identify(in.Config.User, passwd, group)
	if err != nil {
		return err
	}
	next, err := identify(user, passwd, group)
	if err != nil {
		return err
	}
	old.all = old.uid == 0 && writesAnywhere(from.Profile, in.HostConfig.CapAdd, in.HostConfig.CapDrop)
	next.all = next.uid == 0 && writesAnywhere(to.Profile, to.CapAdd, nil)
	if next.all || next.uid == old.uid && slices.Equal(next.groups, old.groups) && !old.all {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for _, m := range mounts {
		source := m.Name
		if m.Type == mount.TypeBind {
			source = m.Source
		}
		out, err := runHelper(ctx, cli, readsFiles, []string{source + ":/v:ro"}, "sh", "-c",
			fmt.Sprintf(`find /v -xdev ! -type l -exec stat -c "%%u %%g %%a %%n" {} + 2>/dev/null | head -n %d`, filesLooked))
		if err != nil {
			return err
		}
		if v := volumeProblem(parseFiles(out), old, next); v != nil {
			v.Node, v.Service, v.Volume, v.Path = node, service, source, m.Destination
			v.User = user
			if user == "" {
				v.User = "root"
			}
			v.Example = m.Destination + strings.TrimPrefix(v.Example, "/v")
			p.Volumes = append(p.Volumes, *v)
		}
	}
	return nil
}

// volumeProblem counts the files old can write to and next can't; nil when
// there are none.
func volumeProblem(files []ownedFile, old, next identity) *VolumeProblem {
	v := &VolumeProblem{Looked: len(files)}
	for _, f := range files {
		if old.writes(f) && !next.writes(f) {
			if v.Files == 0 {
				v.Example, v.Owner = f.path, fmt.Sprintf("%d:%d", f.uid, f.gid)
			}
			v.Files++
		}
	}
	if v.Files == 0 {
		return nil
	}
	return v
}

// trouble is what's wrong with a container.
type trouble struct {
	// As in "restarted 3 times", "" when nothing is
	what string
	// Someone stopped it, which says nothing about whether it works
	stopped bool
}

func troubleOf(in types.ContainerJSON) trouble {
	if in.ContainerJSONBase == nil || in.State == nil {
		return trouble{}
	}
	s := in.State
	comesBack := in.HostConfig != nil && (in.HostConfig.RestartPolicy.Name == container.RestartPolicyAlways || in.HostConfig.RestartPolicy.Name == container.RestartPolicyUnlessStopped)
	why := fmt.Sprintf(", last with exit code %d", s.ExitCode)
	if s.OOMKilled {
		why = ", out of memory"
	} else if s.Running && s.ExitCode == 0 {
		// Running again, so the code it ended with is gone
		why = ""
	}
	switch {
	case s.Paused:
		return trouble{stopped: true}
	case in.RestartCount == 1:
		return trouble{what: "restarted once" + why}
	case in.RestartCount > 1 || s.Restarting:
		return trouble{what: fmt.Sprintf("restarted %d times%s", in.RestartCount, why)}
	case s.Health != nil && s.Health.Status == "unhealthy":
		return trouble{what: "is unhealthy"}
	case s.Status == "created":
		return trouble{what: "never started"}
	case s.Running:
		return trouble{}
	case comesBack:
		// Docker would have started it again
		return trouble{stopped: true}
	case s.ExitCode != 0:
		return trouble{what: fmt.Sprintf("ended with exit code %d", s.ExitCode)}
	}
	return trouble{}
}
