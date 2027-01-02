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
