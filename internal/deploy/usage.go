package deploy

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/docker"
)

// Usage is how busy a server is right now.
type Usage struct {
	At         time.Time `json:"at"`
	CPUs       int       `json:"cpus"`
	CPUPercent float64   `json:"cpu_percent"`
	Load1      float64   `json:"load1"`
	MemTotal   int64     `json:"memory_bytes"`
	MemUsed    int64     `json:"memory_used_bytes"`
	// The disk Docker keeps images, containers and volumes on
	DiskTotal         int64 `json:"disk_bytes"`
	DiskUsed          int64 `json:"disk_used_bytes"`
	Containers        int   `json:"containers"`
	ContainersRunning int   `json:"containers_running"`
}

func (u *Usage) MemPercent() float64  { return percent(u.MemUsed, u.MemTotal) }
func (u *Usage) DiskPercent() float64 { return percent(u.DiskUsed, u.DiskTotal) }

func percent(used, total int64) float64 {
	if total <= 0 {
		return 0
	}
	return float64(used) * 100 / float64(total)
}

// usageScript reads the node's CPU counters a second apart, its load, its
// memory and the disk under Docker's data, mounted at /data. /proc/stat,
// /proc/loadavg and /proc/meminfo aren't namespaced, so a container sees the
// host's.
const usageScript = `head -1 /proc/stat; sleep 1; head -1 /proc/stat; cat /proc/loadavg; ` +
	`grep -E '^(MemTotal|MemAvailable):' /proc/meminfo; df -Pk /data | tail -1`

// UnreachableError is a node whose Docker doesn't answer, as opposed to one
// that couldn't be measured.
type UnreachableError struct{ Err error }

func (e *UnreachableError) Error() string { return e.Err.Error() }
func (e *UnreachableError) Unwrap() error { return e.Err }

// MeasureServer reads a server's CPU, memory and disk use, with a
// short-lived helper container.
func MeasureServer(ctx context.Context, server *database.Server) (*Usage, error) {
	cli, err := docker.Connect(server)
	if err != nil {
		return nil, &UnreachableError{err}
	}
	defer cli.Close()
	info, err := cli.Info(ctx)
	if err != nil {
		return nil, &UnreachableError{err}
	}
	root := info.DockerRootDir
	if root == "" {
		root = "/var/lib/docker"
	}
	out, err := runHelper(ctx, cli, nil, []string{root + ":/data:ro"}, "sh", "-c", usageScript)
	if err != nil {
		return nil, fmt.Errorf("measuring %s: %w", server.Name, err)
	}
	u, err := parseUsage(out)
	if err != nil {
		return nil, fmt.Errorf("measuring %s: %w", server.Name, err)
	}
	u.At = time.Now().UTC()
	u.CPUs = info.NCPU
	u.Containers = info.Containers
	u.ContainersRunning = info.ContainersRunning
	return u, nil
}

// parseUsage reads usageScript's output.
func parseUsage(out string) (*Usage, error) {
	u := &Usage{}
	var stats [][]int64
	var memAvail int64 = -1
	gotLoad, gotDisk := false, false
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		switch {
		case len(f) > 4 && f[0] == "cpu":
			var nums []int64
			for _, s := range f[1:] {
				n, _ := strconv.ParseInt(s, 10, 64)
				nums = append(nums, n)
			}
			stats = append(stats, nums)
		case len(f) >= 2 && f[0] == "MemTotal:":
			u.MemTotal, _ = strconv.ParseInt(f[1], 10, 64)
			u.MemTotal *= 1024
		case len(f) >= 2 && f[0] == "MemAvailable:":
			memAvail, _ = strconv.ParseInt(f[1], 10, 64)
			memAvail *= 1024
		case len(f) == 5 && strings.Contains(f[3], "/"):
			u.Load1, _ = strconv.ParseFloat(f[0], 64)
			gotLoad = true
		case len(f) >= 6 && strings.HasSuffix(f[4], "%"):
			total, err1 := strconv.ParseInt(f[1], 10, 64)
			used, err2 := strconv.ParseInt(f[2], 10, 64)
			if err1 == nil && err2 == nil {
				u.DiskTotal, u.DiskUsed = total*1024, used*1024
				gotDisk = true
			}
		}
	}
	if len(stats) != 2 || u.MemTotal == 0 || memAvail < 0 || !gotLoad || !gotDisk {
		return nil, fmt.Errorf("unexpected output: %q", out)
	}
	u.MemUsed = u.MemTotal - memAvail
	// user nice system idle iowait irq softirq steal: idle and iowait are idle
	var busy, total int64
	for i := range stats[1] {
		if i >= len(stats[0]) || i > 7 {
			break
		}
		d := stats[1][i] - stats[0][i]
		total += d
		if i != 3 && i != 4 {
			busy += d
		}
	}
	if total > 0 {
		u.CPUPercent = float64(busy) * 100 / float64(total)
	}
	return u, nil
}
