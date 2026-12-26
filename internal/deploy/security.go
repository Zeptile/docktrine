package deploy

import (
	"context"
	"fmt"
	"slices"

	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
)

const (
	defaultPids = 2048
	strictPids  = 1024

	// Without the mode, a tmpfs over a directory of the image is root's, and
	// the app's user can't write to it
	tmpfsOptions = "mode=1777"
)

// withSecurity is spec with the security profile it will run with. A deploy
// that doesn't name one gets the environment's; a new environment, or one
// where no deploy has succeeded yet, gets default. Specs of earlier
// deployments carry theirs (FillSecurity).
func (d *Deployer) withSecurity(spec *manifest.Spec) (*manifest.Spec, error) {
	out := *spec
	var err error
	if out.Security, err = d.keptSecurity(spec); err != nil {
		return nil, err
	}
	// An environment's setting was checked with the volumes of another deploy
	if err := out.Validate(); err != nil {
		return nil, err
	}
	return &out, nil
}

// keptSecurity is the profile of a deploy of spec, see withSecurity.
func (d *Deployer) keptSecurity(spec *manifest.Spec) (*manifest.Security, error) {
	if spec.Security != nil {
		return spec.Security.Resolved(), nil
	}
	env, err := d.db.GetEnvironment(spec.App, spec.Environment)
	if err != nil {
		return nil, err
	}
	if env != nil && env.CurrentDeploymentID != nil && env.Security != nil {
		return env.Security.Resolved(), nil
	}
	return &manifest.Security{Profile: manifest.ProfileDefault}, nil
}

// applySecurity limits a container as its profile says. The volumes in
// host.Binds have to be there already.
func applySecurity(s manifest.Security, config *container.Config, host *container.HostConfig) {
	s = *s.Resolved()
	if s.User != "" {
		config.User = s.User
	}
	pids := s.Pids
	added := func(name string) bool {
		return slices.ContainsFunc(s.CapAdd, func(c string) bool { return manifest.CapabilityName(c) == name })
	}
	switch s.Profile {
	case manifest.ProfileDefault:
		if !added("NET_RAW") {
			host.CapDrop = []string{"NET_RAW"}
		}
		if pids == 0 {
			pids = defaultPids
		}
	case manifest.ProfileStrict:
		host.CapDrop = []string{"ALL"}
		for _, c := range s.CapAdd {
			host.CapAdd = append(host.CapAdd, manifest.CapabilityName(c))
		}
		if pids == 0 {
			pids = strictPids
		}
		host.ReadonlyRootfs = true
		host.Tmpfs = map[string]string{}
		for _, dir := range append([]string{"/tmp"}, s.Writable...) {
			mounted := slices.ContainsFunc(host.Binds, func(b string) bool { return manifest.VolumeTarget(b) == dir })
			if !mounted {
				host.Tmpfs[dir] = tmpfsOptions
			}
		}
	}
	if s.Profile != manifest.ProfileDocker {
		host.SecurityOpt = append(host.SecurityOpt, "no-new-privileges:true")
	}
	if pids > 0 {
		host.PidsLimit = &pids
	}
}

// ApplyDefaultSecurity limits a container that belongs to no environment as
// the default profile does.
func ApplyDefaultSecurity(config *container.Config, host *container.HostConfig) {
	applySecurity(manifest.Security{Profile: manifest.ProfileDefault}, config, host)
}

// checkImageUser refuses, under strict, an image that would run as root
// without the spec saying so.
func checkImageUser(ctx context.Context, cli *client.Client, image string, s *manifest.Security) error {
	if s == nil || s.Profile != manifest.ProfileStrict || s.User != "" {
		return nil
	}
	info, err := cli.ImageInspect(ctx, image)
	if err != nil {
		return fmt.Errorf("reading %s: %w", image, err)
	}
	user := ""
	if info.Config != nil {
		user = info.Config.User
	}
	if manifest.IsRootUser(user) {
		return fmt.Errorf("%s runs as root, which the strict profile doesn't do by itself: set security.user to the user it should run as, or to root if it needs that", image)
	}
	return nil
}
