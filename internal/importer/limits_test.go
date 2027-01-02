package importer

import (
	"testing"

	"github.com/docker/docker/api/types/container"
)

func TestLimitsOf(t *testing.T) {
	if limitsOf(nil) != nil || limitsOf(&container.HostConfig{}) != nil {
		t.Error("limits from none")
	}
	r := limitsOf(&container.HostConfig{Resources: container.Resources{Memory: 512 << 20, CPUQuota: 150000}})
	if r == nil || r.Memory != "512MB" || r.CPUs != 1.5 {
		t.Errorf("%+v", r)
	}
}

func TestOwnSwap(t *testing.T) {
	const m = 512 << 20
	for _, c := range []struct {
		memory, swap int64
		want         bool
	}{{m, m, true}, {m, -1, true}, {m, 3 * m, true}, {m, 2 * m, false}, {m, 0, false}, {0, 0, false}, {0, -1, false}} {
		if got := ownSwap(&container.HostConfig{Resources: container.Resources{Memory: c.memory, MemorySwap: c.swap}}); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}
