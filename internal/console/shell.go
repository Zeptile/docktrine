package console

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
)

const (
	// LabelConsole marked the helper containers that held root shells on
	// nodes, which releases up to v0.3 could open. Only SweepNodeShells
	// still looks for it.
	LabelConsole = "docktrine.console"
	// LabelConsoleInstance is the fingerprint of the Docktrine installation
	// that started a helper.
	LabelConsoleInstance = "docktrine.console.instance"

	// Docker's default detach keys are ctrl-p ctrl-q, which would swallow
	// ctrl-p (previous command) in the shell. Nobody types ctrl-] twice in
	// a row by accident.
	detachKeys = "ctrl-],ctrl-]"

	term = "TERM=xterm-256color"
)

// ErrClosed is returned by Wait once the session was closed from our side.
var ErrClosed = errors.New("the shell was closed")

// Shell is one interactive shell: its output to read, its input to write.
type Shell interface {
	// Read returns the shell's output, with the wrapper's marker removed.
	Read(p []byte) (int, error)
	// Write sends keystrokes to the shell.
	Write(p []byte) (int, error)
	Resize(cols, rows uint) error
	// Started returns what the shell announced once it's up, else nil.
	Started() *Marker
	// Wait returns the exit code once the output has ended.
	Wait() (int, error)
	// Close ends the shell and everything it started.
	Close() error
}

// session is a Shell over a hijacked Docker attach stream.
type session struct {
	hijack  types.HijackedResponse
	scanner markerScanner
	pending []byte

	mu     sync.Mutex
	marker *Marker
	closed bool

	resize func(ctx context.Context, cols, rows uint) error
	wait   func() (int, error)
	kill   func(marker *Marker)
	once   sync.Once
}

func (s *session) Read(p []byte) (int, error) {
	for len(s.pending) == 0 {
		n, err := s.hijack.Reader.Read(p)
		out := s.scanner.Feed(p[:n])
		if s.scanner.marker != nil {
			s.mu.Lock()
			s.marker = s.scanner.marker
			s.mu.Unlock()
		}
		// out may alias p; keep a copy for the next call
		s.pending = append(s.pending[:0], out...)
		if err != nil {
			if len(s.pending) > 0 {
				break
			}
			return 0, err
		}
	}
	n := copy(p, s.pending)
	s.pending = s.pending[n:]
	return n, nil
}

func (s *session) Write(p []byte) (int, error) {
	return s.hijack.Conn.Write(p)
}

func (s *session) Resize(cols, rows uint) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.resize(ctx, cols, rows)
}

func (s *session) Started() *Marker {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.marker
}

func (s *session) Wait() (int, error) {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return -1, ErrClosed
	}
	return s.wait()
}

func (s *session) Close() error {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		marker := s.marker
		s.mu.Unlock()
		s.hijack.Close()
		s.kill(marker)
	})
	return nil
}

// OpenContainer starts a shell in a running container with docker exec,
// bash if the container has it, else sh. It returns the container's name.
func OpenContainer(ctx context.Context, cli *client.Client, id string, cols, rows uint) (Shell, string, error) {
	return open(ctx, cli, id, container.ExecOptions{Cmd: []string{"sh", "-c", wrapperScript("")}}, cols, rows)
}

// Command is an interactive program to run instead of a shell.
type Command struct {
	User string
	Cmd  []string
	Env  []string
}

// OpenCommand is OpenContainer for a program, which takes the shell's
// place: the session is over when it ends.
func OpenCommand(ctx context.Context, cli *client.Client, id string, c Command, cols, rows uint) (Shell, string, error) {
	return open(ctx, cli, id, container.ExecOptions{
		User: c.User, Env: c.Env, Cmd: append([]string{"sh", "-c", commandScript, "sh"}, c.Cmd...),
	}, cols, rows)
}

func open(ctx context.Context, cli *client.Client, id string, exec container.ExecOptions, cols, rows uint) (Shell, string, error) {
	inspect, err := cli.ContainerInspect(ctx, id)
	if errdefs.IsNotFound(err) {
		return nil, "", fmt.Errorf("container %s not found", id)
	} else if err != nil {
		return nil, "", err
	}
	name := trimSlash(inspect.Name)
	if inspect.State == nil || !inspect.State.Running {
		return nil, name, fmt.Errorf("%s isn't running; start it to open a shell", name)
	}

	size := &[2]uint{rows, cols}
	exec.Tty, exec.AttachStdin, exec.AttachStdout, exec.AttachStderr = true, true, true, true
	exec.DetachKeys, exec.ConsoleSize = detachKeys, size
	exec.Env = append([]string{term}, exec.Env...)
	created, err := cli.ContainerExecCreate(ctx, inspect.ID, exec)
	if err != nil {
		return nil, name, fmt.Errorf("starting a shell in %s: %w", name, err)
	}
	hijack, err := cli.ContainerExecAttach(ctx, created.ID, container.ExecAttachOptions{Tty: true, ConsoleSize: size})
	if err != nil {
		return nil, name, fmt.Errorf("attaching to the shell in %s: %w", name, err)
	}

	s := &session{hijack: hijack}
	s.resize = func(ctx context.Context, cols, rows uint) error {
		return cli.ContainerExecResize(ctx, created.ID, container.ResizeOptions{Width: cols, Height: rows})
	}
	s.wait = func() (int, error) {
		// The stream ends a moment before Docker records the exit code
		for i := 0; i < 20; i++ {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			info, err := cli.ContainerExecInspect(ctx, created.ID)
			cancel()
			if err != nil {
				return -1, err
			}
			if !info.Running {
				return info.ExitCode, nil
			}
			time.Sleep(250 * time.Millisecond)
		}
		return -1, fmt.Errorf("the shell's output ended but it is still running")
	}
	s.kill = func(marker *Marker) {
		killExec(cli, inspect.ID, created.ID, marker)
	}
	return s, name, nil
}

// killExec ends an exec that is still running after its stream closed, as
// one left in `top` or `tail -f` would be. Docker can't kill an exec, so
// this signals the shell's pid from a second exec in the same container.
// When the shell (the session leader) dies, the kernel hangs up whatever
// still runs in its terminal.
func killExec(cli *client.Client, containerID, execID string, marker *Marker) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	running := func() bool {
		info, err := cli.ContainerExecInspect(ctx, execID)
		return err == nil && info.Running
	}
	// A shell at its prompt exits by itself once its input closes
	for i := 0; i < 4 && running(); i++ {
		time.Sleep(250 * time.Millisecond)
	}
	if !running() || marker == nil {
		return
	}
	pid := strconv.Itoa(marker.PID)
	kill, err := cli.ContainerExecCreate(ctx, containerID, container.ExecOptions{
		Cmd: []string{"sh", "-c", `kill -HUP "$0" 2>/dev/null; sleep 1; kill -KILL "$0" 2>/dev/null`, pid},
	})
	if err != nil {
		return
	}
	cli.ContainerExecStart(ctx, kill.ID, container.ExecStartOptions{Detach: true})
}

// SweepNodeShells removes what's left of the root shells older releases
// opened on nodes: privileged helper containers, labelled LabelConsole.
// Nothing makes them any more, so this installation's (by its fingerprint)
// are all leftovers, and so is any older than a session could last, whoever
// made it.
func SweepNodeShells(ctx context.Context, cli *client.Client, instance string) (int, error) {
	list, err := cli.ContainerList(ctx, container.ListOptions{
		All: true,
		Filters: filters.NewArgs(
			filters.Arg("label", deploy.LabelRole+"=helper"),
			filters.Arg("label", LabelConsole),
		),
	})
	if err != nil {
		return 0, err
	}
	removed := 0
	now := time.Now()
	for _, c := range list {
		if !leftover(instance, c.Labels, time.Unix(c.Created, 0), now) {
			continue
		}
		if err := cli.ContainerRemove(ctx, c.ID, container.RemoveOptions{Force: true}); err == nil {
			removed++
		}
	}
	return removed, nil
}

func leftover(instance string, labels map[string]string, created, now time.Time) bool {
	if created.Before(now.Add(-DefaultMaxDuration)) {
		return true
	}
	return instance != "" && labels[LabelConsoleInstance] == instance
}

func trimSlash(name string) string {
	if len(name) > 0 && name[0] == '/' {
		return name[1:]
	}
	return name
}
