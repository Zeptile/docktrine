package managed

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/Zeptile/docktrine/internal/console"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/docker/docker/api/types/container"
)

// ErrNoContainer is for what takes a container of a database that has none:
// a destroyed one, or one that couldn't be created.
var ErrNoContainer = errors.New("it has no container")

// primary connects to the primary's node and finds its container there.
// Close the node when err is nil.
func (m *Manager) primary(ctx context.Context, d *database.ManagedDatabase) (*node, target, *container.InspectResponse, error) {
	return m.instance(ctx, d, d.Primary())
}

func (m *Manager) instance(ctx context.Context, d *database.ManagedDatabase, inst *database.ManagedInstance) (*node, target, *container.InspectResponse, error) {
	if inst == nil {
		return nil, target{}, nil, ErrNoContainer
	}
	t := targetOf(d, inst)
	n, err := m.node(inst.Server)
	if err != nil {
		return nil, t, nil, err
	}
	c, err := n.container(ctx, t)
	if err == nil && c == nil {
		err = ErrNoContainer
	}
	if err != nil {
		n.Close()
		return nil, t, nil, err
	}
	return n, t, c, nil
}

// Logs are an instance's, opened: Copy or Close them.
type Logs struct {
	n *node
	r io.ReadCloser
}

// Logs opens the logs of the primary's container. They end with ctx.
func (m *Manager) Logs(ctx context.Context, d *database.ManagedDatabase, opts deploy.LogsOptions) (*Logs, error) {
	return m.LogsOf(ctx, d, 0, opts)
}

// LogsOf is Logs of the instance with a number; 0 is the primary.
func (m *Manager) LogsOf(ctx context.Context, d *database.ManagedDatabase, number int, opts deploy.LogsOptions) (*Logs, error) {
	inst := d.Primary()
	if number != 0 {
		inst = d.Instance(number)
	}
	n, _, c, err := m.instance(ctx, d, inst)
	if err != nil {
		return nil, err
	}
	r, err := deploy.OpenLogs(ctx, n.cli, c.ID, opts)
	if err != nil {
		n.Close()
		return nil, err
	}
	return &Logs{n, r}, nil
}

// Copy writes them to w, line by line, and closes them.
func (l *Logs) Copy(w io.Writer) error {
	defer l.n.Close()
	return deploy.CopyLogs(l.r, w)
}

// databaseConsole is a console with its own connection to the node.
type databaseConsole struct {
	console.Shell
	n *node
}

func (c *databaseConsole) Close() error {
	err := c.Shell.Close()
	c.n.Close()
	return err
}

// Console opens the engine's client in the primary's container, as the
// superuser. Who may is up to the caller.
func (m *Manager) Console(ctx context.Context, d *database.ManagedDatabase, cols, rows uint) (console.Shell, error) {
	n, t, c, err := m.primary(ctx, d)
	if err != nil {
		return nil, err
	}
	if c.State == nil || !c.State.Running {
		n.Close()
		return nil, fmt.Errorf("the database %s isn't running", d.Name)
	}
	sh, _, err := console.OpenCommand(ctx, n.cli, c.ID, m.driver.Console(t.spec), cols, rows)
	if err != nil {
		n.Close()
		return nil, err
	}
	return &databaseConsole{sh, n}, nil
}
