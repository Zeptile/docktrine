package deploy

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
)

type ContainerStatus struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Service    string `json:"service,omitempty"`
	Image      string `json:"image"`
	State      string `json:"state"`
	Status     string `json:"status"`
	Deployment int64  `json:"deployment"`
}

// Containers lists what currently runs for an environment on its node.
func (d *Deployer) Containers(ctx context.Context, env *database.Environment) ([]ContainerStatus, error) {
	server, err := d.db.ResolveServer(env.Server)
	if err != nil {
		return nil, err
	}
	cli, err := connect(server)
	if err != nil {
		return nil, err
	}
	defer cli.Close()

	containers, err := listWorkload(ctx, cli, workloadOf(env))
	if err != nil {
		return nil, err
	}

	statuses := []ContainerStatus{}
	for _, c := range containers {
		deployment, _ := strconv.ParseInt(c.Labels[LabelDeployment], 10, 64)
		statuses = append(statuses, ContainerStatus{
			ID:         c.ID[:12],
			Name:       strings.TrimPrefix(firstName(c.Names), "/"),
			Service:    c.Labels["com.docker.compose.service"],
			Image:      c.Image,
			State:      c.State,
			Status:     c.Status,
			Deployment: deployment,
		})
	}
	return statuses, nil
}

// LogsOptions say which lines Logs streams.
type LogsOptions struct {
	// Lines from the end of each container's logs (of those in the window)
	Tail   int
	Follow bool
	// Only lines in this window; zero values don't bound it
	Since, Until time.Time
}

// Logs streams the logs of every container of an environment to w. With
// several containers (compose), each line is prefixed by its service name.
func (d *Deployer) Logs(ctx context.Context, env *database.Environment, opts LogsOptions, w io.Writer) error {
	server, err := d.db.ResolveServer(env.Server)
	if err != nil {
		return err
	}
	cli, err := connect(server)
	if err != nil {
		return err
	}
	defer cli.Close()

	containers, err := listWorkload(ctx, cli, workloadOf(env))
	if err != nil {
		return err
	}
	if len(containers) == 0 {
		return fmt.Errorf("no containers running for %s/%s", env.App, env.Name)
	}

	out := &lockedWriter{w: w}
	var wg sync.WaitGroup
	errs := make(chan error, len(containers))
	for _, c := range containers {
		prefix := ""
		if len(containers) > 1 {
			name := c.Labels["com.docker.compose.service"]
			if name == "" {
				name = strings.TrimPrefix(firstName(c.Names), "/")
			}
			prefix = name + " | "
		}

		reader, err := OpenLogs(ctx, cli, c.ID, opts)
		if err != nil {
			return err
		}

		wg.Add(1)
		go func(reader io.ReadCloser, prefix string) {
			defer wg.Done()
			if err := copyLogs(reader, prefix, out); err != nil {
				errs <- err
			}
		}(reader, prefix)
	}

	wg.Wait()
	close(errs)
	return <-errs
}

// OpenLogs opens the logs of one container, for CopyLogs.
func OpenLogs(ctx context.Context, cli *client.Client, id string, opts LogsOptions) (io.ReadCloser, error) {
	return cli.ContainerLogs(ctx, id, container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Follow:     opts.Follow,
		Tail:       strconv.Itoa(opts.Tail),
		Since:      logTime(opts.Since),
		Until:      logTime(opts.Until),
	})
}

// CopyLogs writes a container's logs to w, line by line, and closes them.
func CopyLogs(logs io.ReadCloser, w io.Writer) error {
	return copyLogs(logs, "", &lockedWriter{w: w})
}

func copyLogs(logs io.ReadCloser, prefix string, out *lockedWriter) error {
	defer logs.Close()
	pr, pw := io.Pipe()
	defer pr.Close()
	go func() { pw.CloseWithError(demux(pw, logs)) }()

	scanner := bufio.NewScanner(pr)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		if err := out.WriteLine(prefix + scanner.Text()); err != nil {
			return err
		}
	}
	return nil
}

// demux splits Docker's multiplexed stdout/stderr stream into one writer.
func demux(w io.Writer, r io.Reader) error {
	_, err := stdcopy.StdCopy(w, w, r)
	return err
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) WriteLine(line string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, err := io.WriteString(l.w, line+"\n"); err != nil {
		return err
	}
	if f, ok := l.w.(interface{ Flush() error }); ok {
		return f.Flush()
	}
	return nil
}

// logTime is a time as Docker's logs options take it; "" for none.
func logTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return strconv.FormatInt(t.Unix(), 10)
}
