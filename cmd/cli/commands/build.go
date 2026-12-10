package commands

import (
	"bytes"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Zeptile/docktrine/internal/manifest"
)

const defaultPlatform = "linux/amd64"

// nodePlatform asks the server what a node runs on, e.g. linux/arm64, so
// images are built for it without anyone writing it down. Servers that
// don't say get linux/amd64.
func nodePlatform(node string) string {
	var health struct {
		Platform string `json:"platform"`
	}
	if node == "" || apiJSON("GET", "/servers/"+url.PathEscape(node)+"/health", nil, &health) != nil || health.Platform == "" {
		return defaultPlatform
	}
	return health.Platform
}

// emulationHint explains, when this machine can't run the target
// platform's programs, the cryptic "exec format error" RUN steps then fail
// with. Many Dockerfiles cross-compile and never hit it, so it's only shown
// when a build fails that way.
func emulationHint(platform string) string {
	local := "linux/" + runtime.GOARCH
	if platform == local {
		return ""
	}
	out, err := exec.Command("docker", "buildx", "inspect", "--bootstrap").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		name, list, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(name) != "Platforms" {
			continue
		}
		for _, p := range strings.Split(list, ",") {
			if strings.Trim(strings.TrimSpace(p), "*") == platform {
				return ""
			}
		}
	}
	arch := strings.TrimPrefix(platform, "linux/")
	hint := fmt.Sprintf(`This machine is %s but the node runs %s, and Docker here can't run %s
programs, so RUN steps in an %s build stage fail with "exec format error". Either:
  - let Docker emulate it, once:  docker run --privileged --rm tonistiigi/binfmt --install %s
  - or cross-compile: FROM --platform=$BUILDPLATFORM in the build stage, no RUN in the final one`,
		local, platform, arch, arch, arch)
	return hint
}

type buildJob struct {
	// File is the Dockerfile's path from the working directory
	Context, File, Target, Platform, Image string
	Args                                   map[string]string
}

// buildAndPush builds and pushes one image. If the registry refuses the
// push because Docker's saved login is stale, it logs in again and retries.
func buildAndPush(job buildJob, cfg *registryConfig, emulationHint string) error {
	args := []string{"buildx", "build", "--platform", job.Platform, "-f", job.File, "-t", job.Image, "--push"}
	if job.Target != "" {
		args = append(args, "--target", job.Target)
	}
	for k, v := range job.Args {
		args = append(args, "--build-arg", k+"="+v)
	}
	args = append(args, job.Context)

	fmt.Printf("Building %s for %s\n", job.Image, job.Platform)
	for attempt := 0; ; attempt++ {
		var stderr bytes.Buffer
		cmd := exec.Command("docker", args...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = io.MultiWriter(os.Stderr, &limitedBuffer{buf: &stderr, max: 1 << 20})
		err := cmd.Run()
		if err == nil {
			return nil
		}
		out := strings.ToLower(stderr.String())
		if attempt == 0 && cfg.Builtin && (strings.Contains(out, "unauthorized") || strings.Contains(out, "authentication required") || strings.Contains(out, "401")) {
			fmt.Println("The registry refused the push; logging Docker in again")
			if err := dockerLogin(cfg.Registry, apiKey); err != nil {
				return err
			}
			continue
		}
		if emulationHint != "" && strings.Contains(out, "exec format error") {
			return fmt.Errorf("docker build failed: the node's platform can't run here.\n%s", emulationHint)
		}
		return fmt.Errorf("docker build failed: %w", err)
	}
}

// buildComposeServices builds and pushes every compose service that has a
// build section, as <registry>/<app>-<service>:<tag>, and returns the
// compose file rewritten to run those images.
func buildComposeServices(m *manifest.Manifest, cfg *registryConfig, tag, platform string, build bool) ([]byte, error) {
	data, err := os.ReadFile(m.Compose)
	if err != nil {
		return nil, fmt.Errorf("reading compose file: %w", err)
	}
	services, err := manifest.ParseCompose(data, filepath.Dir(m.Compose))
	if err != nil {
		return nil, err
	}

	images := map[string]string{}
	hint := ""
	for _, s := range services {
		if s.Build == nil {
			continue
		}
		if cfg.Registry == "" {
			return nil, fmt.Errorf("compose service %s needs building, but the Docktrine server has nowhere to push images", s.Name)
		}
		if tag == "" {
			if tag, err = gitTag(); err != nil {
				return nil, err
			}
		}
		image := fmt.Sprintf("%s/%s-%s:%s", cfg.Registry, m.App, s.Name, tag)
		images[s.Name] = image
		if !build {
			continue
		}
		if len(images) == 1 {
			if cfg.Builtin {
				if err := ensureDockerLogin(cfg.Registry); err != nil {
					return nil, err
				}
			}
			hint = emulationHint(platform)
		}
		file := s.Build.Dockerfile
		if !filepath.IsAbs(file) {
			file = filepath.Join(s.Build.Context, file)
		}
		job := buildJob{Context: s.Build.Context, File: file, Target: s.Build.Target,
			Args: s.Build.Args, Platform: platform, Image: image}
		if err := buildAndPush(job, cfg, hint); err != nil {
			return nil, fmt.Errorf("%s: %w", s.Name, err)
		}
	}
	if len(images) == 0 {
		return data, nil
	}
	return manifest.ComposeWithImages(data, images)
}

type limitedBuffer struct {
	buf *bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.max - l.buf.Len(); room > 0 {
		if len(p) > room {
			l.buf.Write(p[:room])
		} else {
			l.buf.Write(p)
		}
	}
	return len(p), nil
}
