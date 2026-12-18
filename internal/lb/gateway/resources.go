package gateway

import (
	"context"
	"sync"
	"time"

	"github.com/docker/docker/client"

	"github.com/Zeptile/docktrine/internal/lb"
)

// How long the gateway's CPUs and memory are remembered: they only change
// when it's resized, which restarts it.
const resourcesTTL = 10 * time.Minute

type resources struct {
	mu     sync.Mutex
	at     time.Time
	cpus   int
	memory int64
}

// FirewallSuggestion is the firewall body limit suggested for the gateway,
// from its CPUs and memory as its Docker reports them; nil when Docker
// doesn't answer.
func (m *Manager) FirewallSuggestion(ctx context.Context) *lb.BodyLimitSuggestion {
	r := &m.resources
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.at.IsZero() || time.Since(r.at) > resourcesTTL {
		cli, err := client.NewClientWithOpts(client.WithHost(m.opts.DockerHost), client.WithAPIVersionNegotiation())
		if err != nil {
			return nil
		}
		defer cli.Close()
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		info, err := cli.Info(ctx)
		if err != nil || info.NCPU < 1 || info.MemTotal <= 0 {
			return nil
		}
		r.at, r.cpus, r.memory = time.Now(), info.NCPU, info.MemTotal
	}
	s := lb.SuggestBodyLimit(r.cpus, r.memory)
	return &s
}
