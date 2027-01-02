package manifest

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
)

// Resources is the most memory and CPU an app's containers may use. What is
// left out has no limit.
type Resources struct {
	// As 512MB or 2GB (powers of 1024)
	Memory string `yaml:"memory,omitempty" json:"memory,omitempty"`
	// CPUs' worth of time, as 0.5 or 2
	CPUs float64 `yaml:"cpus,omitempty" json:"cpus,omitempty"`
	// Compose apps: the limits of single services, by name. They replace
	// those of the compose file
	Services map[string]Resources `yaml:"services,omitempty" json:"services,omitempty"`
}

const (
	// Docker refuses less
	minMemory = 6 << 20
	maxMemory = 1 << 50
	minCPUs   = 0.01
	maxCPUs   = 4096
)

// MemoryBytes is the memory limit, 0 for none.
func (r Resources) MemoryBytes() int64 {
	if r.Memory == "" {
		return 0
	}
	n, _ := ParseSize(r.Memory)
	return n
}

// NanoCPUs is the CPU limit as Docker takes it, 0 for none.
func (r Resources) NanoCPUs() int64 {
	return int64(math.Round(r.CPUs * 1e9))
}

// ServiceNames are the services with limits of their own, sorted.
func (r Resources) ServiceNames() []string {
	return slices.Sorted(maps.Keys(r.Services))
}

func (r Resources) empty() bool {
	return r.Memory == "" && r.CPUs == 0
}

func (r Resources) validate(field string) error {
	if r.Memory != "" {
		n, err := ParseSize(r.Memory)
		if err != nil {
			return fmt.Errorf("%s.memory: %w", field, err)
		}
		if _, err := strconv.ParseFloat(strings.TrimSpace(r.Memory), 64); err == nil {
			return fmt.Errorf("%s.memory: %s needs a unit, e.g. %[2]sMB", field, strings.TrimSpace(r.Memory))
		}
		if n < minMemory || n > maxMemory {
			return fmt.Errorf("%s.memory: %s must be at least 6MB, the least Docker takes, and at most 1024TB", field, r.Memory)
		}
	}
	// Written so that NaN doesn't pass
	if r.CPUs != 0 && !(r.CPUs >= minCPUs && r.CPUs <= maxCPUs) {
		return fmt.Errorf("%s.cpus: %v must be at least %v, or left out for no limit", field, r.CPUs, minCPUs)
	}
	return nil
}

// validateResources checks an app's resources: next to what it runs.
func validateResources(r *Resources, stack bool) error {
	if r == nil {
		return nil
	}
	if !stack && len(r.Services) > 0 {
		return fmt.Errorf("resources.services is only for compose apps")
	}
	if stack && !r.empty() {
		return fmt.Errorf("resources: a compose app's limits are each service's own: put memory and cpus under resources.services.<service>")
	}
	if err := r.validate("resources"); err != nil {
		return err
	}
	for _, name := range r.ServiceNames() {
		own, field := r.Services[name], "resources.services."+name
		if len(own.Services) > 0 {
			return fmt.Errorf("%s can't have services of its own", field)
		}
		if own.empty() {
			return fmt.Errorf("%s needs memory, cpus or both", field)
		}
		if err := own.validate(field); err != nil {
			return err
		}
	}
	return nil
}

// Describe says it on one line, e.g. "512MB of memory, 1.5 CPUs"; for a
// stack, "web: 512MB of memory; worker: 2 CPUs".
func (r Resources) Describe() string {
	parts := []string{}
	if r.Memory != "" {
		parts = append(parts, r.Memory+" of memory")
	}
	if r.CPUs != 0 {
		unit := "CPUs"
		if r.CPUs == 1 {
			unit = "CPU"
		}
		parts = append(parts, strconv.FormatFloat(r.CPUs, 'f', -1, 64)+" "+unit)
	}
	all := []string{}
	if len(parts) > 0 {
		all = append(all, strings.Join(parts, ", "))
	}
	for _, name := range r.ServiceNames() {
		all = append(all, name+": "+r.Services[name].Describe())
	}
	if len(all) == 0 {
		return "no limit"
	}
	return strings.Join(all, "; ")
}

// FormatSize writes bytes as ParseSize reads them, exactly: 512MB, 1536KB.
func FormatSize(n int64) string {
	for _, u := range []struct {
		shift int
		name  string
	}{{40, "TB"}, {30, "GB"}, {20, "MB"}, {10, "KB"}} {
		if n > 0 && n%(1<<u.shift) == 0 {
			return fmt.Sprintf("%d%s", n>>u.shift, u.name)
		}
	}
	return fmt.Sprintf("%dB", n)
}
