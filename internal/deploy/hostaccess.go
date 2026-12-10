package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
)

// Host access is what lets a deploy reach past its own containers and
// volumes: to the node itself (privileged containers, host namespaces,
// host paths, the Docker socket) or to other apps (their volumes, their
// routes). Any of it is as good as a root shell on the node, so it needs
// the apps.deploy_host permission on top of apps.deploy. Admins have it;
// deployers don't.

// ErrHostAccess marks a deploy refused for needing host access.
var ErrHostAccess = errors.New("needs host access")

func hostAccessError(reasons []string) error {
	return fmt.Errorf("%w (the apps.deploy_host permission), since it %s. Ask an admin to deploy it, or to grant you \"Deploy with host access\"",
		ErrHostAccess, strings.Join(reasons, "; "))
}

// specHostAccess is what the spec itself asks for, before any compose file
// is read: setup commands, which run with the node's Docker socket, and
// volumes that are host paths.
func specHostAccess(spec *manifest.Spec) []string {
	reasons := []string{}
	if spec.Setup != nil {
		reasons = append(reasons, "runs a setup command, which gets the node's Docker socket")
	}
	for _, v := range spec.Volumes {
		if source, _, _ := strings.Cut(v, ":"); strings.HasPrefix(source, "/") {
			reasons = append(reasons, fmt.Sprintf("mounts the node's %s", source))
		}
	}
	return reasons
}

// hostNamespaces are the service options that share something of the
// node's, or of another container's, when set to host or container:<x>.
var hostNamespaces = []string{"network_mode", "pid", "ipc", "uts", "userns_mode", "cgroup"}

// riskyLists are service options that grant the container powers over the
// node when set at all.
var riskyLists = map[string]string{
	"cap_add":             "adds kernel capabilities",
	"devices":             "mounts the node's devices",
	"device_cgroup_rules": "allows device access",
	"security_opt":        "changes security options",
	"volumes_from":        "mounts another container's volumes",
	"sysctls":             "changes kernel settings",
}

// composeHostAccess reads a stack resolved by `docker compose config
// --format json`, before Docktrine's override. root is the stack's own
// directory when it comes from Git: bind mounts inside it are its files.
// owned says whether a named volume is the environment's.
func composeHostAccess(doc map[string]any, root string, owned func(name string) bool) []string {
	reasons := []string{}
	add := func(format string, a ...any) { reasons = append(reasons, fmt.Sprintf(format, a...)) }
	inside := func(source string) bool {
		if root == "" {
			return false
		}
		rel, err := filepath.Rel(root, source)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
	}

	services, _ := doc["services"].(map[string]any)
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		svc, _ := services[name].(map[string]any)
		if svc == nil {
			continue
		}
		if p, _ := svc["privileged"].(bool); p {
			add("runs %s privileged", name)
		}
		for _, key := range hostNamespaces {
			if v, _ := svc[key].(string); v == "host" || strings.HasPrefix(v, "container:") {
				add("sets %s: %s on %s", key, v, name)
			}
		}
		if v, _ := svc["cgroup_parent"].(string); v != "" {
			add("sets cgroup_parent on %s", name)
		}
		for key, what := range riskyLists {
			if present(svc[key]) {
				add("%s (%s on %s)", what, key, name)
			}
		}
		if labels, _ := svc["labels"].(map[string]any); labels != nil {
			for k := range labels {
				if strings.HasPrefix(k, "traefik.") || strings.HasPrefix(k, "docktrine.") {
					add("sets its own %s labels on %s, which could take another app's routes", strings.SplitN(k, ".", 2)[0], name)
					break
				}
			}
		}
		volumes, _ := svc["volumes"].([]any)
		for _, v := range volumes {
			vol, _ := v.(map[string]any)
			source, _ := vol["source"].(string)
			switch vol["type"] {
			case "bind":
				if !inside(source) {
					add("mounts the node's %s into %s", source, name)
				}
			case "npipe", "cluster":
				add("mounts %s into %s", source, name)
			}
		}
	}

	// Named volumes: compose prefixes its own with the project; any other
	// name, external or not, is a volume something else may own
	volumes, _ := doc["volumes"].(map[string]any)
	for key, v := range volumes {
		vol, _ := v.(map[string]any)
		name, _ := vol["name"].(string)
		if name == "" {
			name = key
		}
		if !owned(name) {
			add("uses the volume %s, which isn't this environment's", name)
		}
	}
	for _, section := range []string{"configs", "secrets"} {
		entries, _ := doc[section].(map[string]any)
		for key, e := range entries {
			entry, _ := e.(map[string]any)
			if file, ok := entry["file"].(string); ok && !inside(file) {
				add("reads the node's %s (%s %s)", file, strings.TrimSuffix(section, "s"), key)
			}
		}
	}
	sort.Strings(reasons)
	return reasons
}

func present(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	case string:
		return x != ""
	}
	return true
}

// composeHostAccessOf resolves the stack's own files, without Docktrine's
// override, and reads what it asks of the node.
func composeHostAccessOf(ctx context.Context, cli *client.Client, t target, environ []string, args []string, root string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "docker", append(args, "config", "--format", "json")...)
	cmd.Env = environ
	var stderr strings.Builder
	cmd.Stderr = &stderr
	// Its output holds every secret; it never goes to the log
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("docker compose config: %s", strings.TrimSpace(stderr.String()))
	}
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, fmt.Errorf("reading the resolved compose file: %w", err)
	}
	project := strings.ToLower(t.project())
	w := t.workload()
	owned := func(name string) bool {
		if w.adoptedVolume(name) {
			return true
		}
		if !strings.HasPrefix(name, project+"_") {
			return false
		}
		// A volume of that name that exists must be this project's: another
		// project's name can share the prefix
		v, err := cli.VolumeInspect(ctx, name)
		if err != nil {
			return errdefs.IsNotFound(err)
		}
		return v.Labels["com.docker.compose.project"] == project
	}
	return composeHostAccess(doc, root, owned), nil
}
