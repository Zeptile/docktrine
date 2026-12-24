package managed

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/errdefs"
)

// Preflight checks that a node can take a new database: its name, the
// version, and the node's memory and disk. It fills in the request's
// defaults. An error means that the request itself is wrong.
func (m *Manager) Preflight(ctx context.Context, req *CreateRequest) ([]deploy.Check, error) {
	return m.preflight(ctx, req, 0)
}

// preflight is for a database that starts with so many bytes of data.
func (m *Manager) preflight(ctx context.Context, req *CreateRequest, data int64) ([]deploy.Check, error) {
	if err := m.Normalize(req); err != nil {
		return nil, err
	}
	server, err := m.db.ResolveServer(req.Node)
	if err != nil {
		return nil, err
	}
	req.Node = server.Name

	nameCheck, err := m.nameCheck(req.Name)
	if err != nil {
		return nil, err
	}
	checks := []deploy.Check{nameCheck, versionCheck(m.version(req.Version), req.Version, m.Versions(), time.Now())}

	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	usage, err := deploy.MeasureServer(ctx, server)
	if err != nil {
		title := "Couldn't measure " + server.Name
		if unreachable := (*deploy.UnreachableError)(nil); errors.As(err, &unreachable) {
			title = "Can't reach " + server.Name
		}
		return append(checks, deploy.Check{ID: "server", Status: deploy.CheckFailed, Title: title, Detail: err.Error()}), nil
	}
	disk := diskCheck(usage, m.driver.DiskMB(req.MemoryMB)+int(data>>20))
	if data > 0 {
		disk.Detail = strings.Replace(disk.Detail, "For a small database, its log and a snapshot.", "For "+formatBytes(data)+" of data, its log and a snapshot.", 1)
	}
	checks = append(checks, memoryCheck(usage, req.MemoryMB), disk)
	if req.CPUs > float64(usage.CPUs) {
		checks = append(checks, deploy.Check{ID: "cpus", Status: deploy.CheckFailed,
			Title: fmt.Sprintf("%s has %d CPUs, fewer than the %g asked for", server.Name, usage.CPUs, req.CPUs)})
	}
	leftovers, err := m.leftoverCheck(ctx, server, req.Name)
	if err != nil {
		return nil, err
	}
	// With a database of that name, they are that one's
	if leftovers != nil && checks[0].Status == deploy.CheckOK {
		checks = append(checks, *leftovers)
	}
	networkCheck, err := m.networkCheck(server)
	if err != nil {
		return nil, err
	}
	return append(checks, networkCheck), nil
}

func (m *Manager) nameCheck(name string) (deploy.Check, error) {
	c := deploy.Check{ID: "name", Status: deploy.CheckOK, Title: "The name " + name + " is free"}
	d, err := m.db.GetManagedDatabase(name)
	if err != nil || d == nil || d.State == database.ManagedFailed {
		return c, err
	}
	c.Status, c.Title = deploy.CheckFailed, "There is a database called "+name+" already"
	if d.State == database.ManagedDestroyed {
		c.Title = "The data of a destroyed database called " + name + " is still there"
		c.Detail = "Start it to bring it back, or destroy it again with its data to free the name."
	}
	return c, nil
}

func versionCheck(v *Version, asked string, offered []Version, now time.Time) deploy.Check {
	c := deploy.Check{ID: "version"}
	if v == nil {
		c.Status, c.Title = deploy.CheckFailed, fmt.Sprintf("PostgreSQL %s isn't offered", asked)
		c.Detail = "Choose one of"
		for i, o := range offered {
			if i > 0 {
				c.Detail += ","
			}
			c.Detail += " " + o.Major
		}
		c.Detail += "."
		return c
	}
	end := v.EndOfLife.Format("January 2006")
	switch {
	case now.After(v.EndOfLife):
		c.Status, c.Title = deploy.CheckWarning, fmt.Sprintf("PostgreSQL %s gets no more fixes since %s", v.Major, end)
	case now.AddDate(1, 0, 0).After(v.EndOfLife):
		c.Status, c.Title = deploy.CheckWarning, fmt.Sprintf("PostgreSQL %s gets fixes only until %s", v.Major, end)
	default:
		c.Status, c.Title = deploy.CheckOK, fmt.Sprintf("PostgreSQL %s, with fixes until %s", v.Minor, end)
	}
	return c
}

func formatMB(mb int64) string {
	if mb < 1024 {
		return fmt.Sprintf("%d MB", mb)
	}
	return fmt.Sprintf("%.1f GB", float64(mb)/1024)
}

func memoryCheck(u *deploy.Usage, needMB int) deploy.Check {
	free, total, need := (u.MemTotal-u.MemUsed)>>20, u.MemTotal>>20, int64(needMB)
	c := deploy.Check{ID: "memory", Status: deploy.CheckOK,
		Title:  fmt.Sprintf("%s of memory free, of %s needed", formatMB(free), formatMB(need)),
		Detail: fmt.Sprintf("The node has %s in all.", formatMB(total))}
	switch {
	case free < need:
		c.Status, c.Title = deploy.CheckFailed, fmt.Sprintf("Not enough memory: %s free of %s needed", formatMB(free), formatMB(need))
	case free-need < total/10:
		c.Status = deploy.CheckWarning
		c.Detail += " It would have less than a tenth left with the database at its limit."
	}
	return c
}

func diskCheck(u *deploy.Usage, needMB int) deploy.Check {
	free, need := (u.DiskTotal-u.DiskUsed)>>20, int64(needMB)
	c := deploy.Check{ID: "disk", Status: deploy.CheckOK,
		Title:  fmt.Sprintf("%s of disk free, of %s needed", formatMB(free), formatMB(need)),
		Detail: "For a small database, its log and a snapshot. It grows with its data."}
	switch {
	case free < need:
		c.Status, c.Title = deploy.CheckFailed, fmt.Sprintf("Not enough disk: %s free of %s needed", formatMB(free), formatMB(need))
	case u.DiskPercent() > 85:
		c.Status = deploy.CheckWarning
		c.Detail += fmt.Sprintf(" The disk is %.0f%% full: a database stops when there is no room.", u.DiskPercent())
	}
	return c
}

// leftoverCheck finds things on the node with the new database's names,
// that Docktrine doesn't know: a volume there may hold someone's data, for
// example after Docktrine's own database was restored from a backup.
func (m *Manager) leftoverCheck(ctx context.Context, server *database.Server, name string) (*deploy.Check, error) {
	n, err := connect(server)
	if err != nil {
		return nil, err
	}
	defer n.Close()
	inst := &database.ManagedInstance{Number: 1, Volume: containerName(name, 1)}
	in := targetOf(&database.ManagedDatabase{Name: name}, inst).in
	found := ""
	for _, v := range []string{in.Data, in.Config, in.Runtime} {
		if _, err := n.cli.VolumeInspect(ctx, v); err == nil {
			found = "volume " + v
			break
		} else if !errdefs.IsNotFound(err) {
			return nil, err
		}
	}
	if _, err := n.cli.ContainerInspect(ctx, in.Container); err == nil {
		found = "container " + in.Container
	} else if !errdefs.IsNotFound(err) {
		return nil, err
	}
	if _, err := n.cli.NetworkInspect(ctx, networkName(name), network.InspectOptions{}); err == nil && found == "" {
		found = "network " + networkName(name)
	} else if err != nil && !errdefs.IsNotFound(err) {
		return nil, err
	}
	if found == "" {
		return nil, nil
	}
	return &deploy.Check{ID: "leftovers", Status: deploy.CheckFailed,
		Title:  fmt.Sprintf("%s has a %s already, which Docktrine doesn't know", server.Name, found),
		Detail: "It may hold data. Choose another name, or look at it and remove it by hand."}, nil
}

// networkCheck only warns: the database runs without the private network,
// but nothing can connect to it.
func (m *Manager) networkCheck(server *database.Server) (deploy.Check, error) {
	c := deploy.Check{ID: "network", Status: deploy.CheckWarning}
	net, err := m.db.GetNetwork()
	if err != nil {
		return c, err
	}
	if net == nil || !net.Enabled {
		c.Title, c.Detail = "The private network is off", "Apps reach databases over it. Turn it on from Network; the database runs without it."
		return c, nil
	}
	member, err := m.db.GetNetworkMemberByServer(server.ID)
	if err != nil {
		return c, err
	}
	if member == nil {
		c.Title, c.Detail = server.Name+" isn't on the private network", "Apps reach databases over it. Move the node onto it from Network; the database runs without it."
		return c, nil
	}
	c.Status, c.Title = deploy.CheckOK, server.Name+" is on the private network"
	return c, nil
}
