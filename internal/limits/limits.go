// Package limits says what a container Docktrine makes may do. Every
// ContainerCreate takes its HostConfig from here (a test checks that), so
// that a new one can't start with Docker's settings by oversight. Which
// container has what, and why: docs/plans/container-security.md.
package limits

import (
	"slices"

	"github.com/docker/docker/api/types/container"
)

const noNewPrivileges = "no-new-privileges"

// helperPids is plenty for a shell and a few tools.
const helperPids = 256

// Least gives a container a read-only filesystem apart from its mounts, no
// new privileges, and only the capabilities named.
func Least(host *container.HostConfig, capabilities ...string) *container.HostConfig {
	host = Writable(host, capabilities...)
	host.ReadonlyRootfs = true
	return host
}

// Writable is Least for a container that writes to its own filesystem.
func Writable(host *container.HostConfig, capabilities ...string) *container.HostConfig {
	host.CapDrop = []string{"ALL"}
	host.CapAdd = capabilities
	if !slices.ContainsFunc(host.SecurityOpt, isNoNewPrivileges) {
		host.SecurityOpt = append(host.SecurityOpt, noNewPrivileges)
	}
	return host
}

// Helper is Least for a container that does one thing and goes, with a
// limit on its processes too.
func Helper(host *container.HostConfig, capabilities ...string) *container.HostConfig {
	host = Least(host, capabilities...)
	if host.PidsLimit == nil {
		pids := int64(helperPids)
		host.PidsLimit = &pids
	}
	return host
}

// Elsewhere leaves host as it is, for a container whose limits aren't
// Docktrine's to choose here. why says who does, for whoever reads the call.
func Elsewhere(host *container.HostConfig, why string) *container.HostConfig {
	return host
}

// Are says whether a container has the limits of Least with exactly these
// capabilities; one from before them hasn't.
func Are(host *container.HostConfig, capabilities ...string) bool {
	if host == nil || !host.ReadonlyRootfs || host.Privileged ||
		!slices.Equal([]string(host.CapDrop), []string{"ALL"}) || !slices.ContainsFunc(host.SecurityOpt, isNoNewPrivileges) ||
		len(host.CapAdd) != len(capabilities) {
		return false
	}
	return !slices.ContainsFunc(capabilities, func(c string) bool {
		return !slices.Contains(host.CapAdd, c) && !slices.Contains(host.CapAdd, "CAP_"+c)
	})
}

func isNoNewPrivileges(option string) bool {
	return option == noNewPrivileges || option == noNewPrivileges+":true" || option == noNewPrivileges+"=true"
}
