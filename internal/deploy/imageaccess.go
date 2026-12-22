package deploy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/docker"
	"github.com/Zeptile/docktrine/internal/registry"
	"github.com/distribution/reference"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/client"
)

// What a deploy may run, on top of host access (hostaccess.go):
//
//   - Images of the built-in registry whoever deploys may pull. Nodes pull
//     with Docktrine's own credential, and may have the image already, so
//     neither says anything about the person.
//   - Images that don't carry labels the node's ingress or Docktrine act
//     on. Docker gives a container its image's labels, so an image could
//     claim another app's hostname. That holds for everyone: whoever
//     deploys an image from elsewhere doesn't know what it says.

// ErrImageAccess marks a deploy refused for an image its deployer may not
// pull.
var ErrImageAccess = errors.New("needs access to the image")

// builtinRepo is the repository of an image in the built-in registry, or
// false for any other image.
func (d *Deployer) builtinRepo(ref string) (string, bool) {
	b := d.cfg.Builtin
	if b == nil {
		return "", false
	}
	named, err := reference.ParseNormalizedNamed(strings.TrimSpace(ref))
	if err != nil || !b.Serves(reference.Domain(named)) {
		return "", false
	}
	return reference.Path(named), true
}

// CheckPull refuses images of the built-in registry that pull doesn't
// allow. A nil pull allows every image.
func (d *Deployer) CheckPull(pull func(repo string) bool, refs ...string) error {
	if pull == nil {
		return nil
	}
	for _, ref := range refs {
		if repo, ok := d.builtinRepo(ref); ok && !pull(repo) {
			return fmt.Errorf("%w %s: it belongs to %s, and you don't have the registry.pull permission there",
				ErrImageAccess, ref, registry.AppOf(repo))
		}
	}
	return nil
}

// Runs reports whether an environment's current deployment runs an image of
// a repository in the built-in registry.
func (d *Deployer) Runs(env *database.Environment, repo string) bool {
	refs := []string{}
	if env.CurrentDeploymentID != nil {
		if dep, err := d.db.GetDeployment(*env.CurrentDeploymentID); err == nil && dep != nil && dep.Spec != nil {
			refs = append(rawComposeImages(dep.Spec.Compose), dep.Spec.Image)
		}
	}
	// What its containers were seen running, stacks from Git included
	if images, err := d.db.ListEnvironmentImages(env.ID); err == nil {
		for _, img := range images {
			refs = append(refs, img.Image)
		}
	}
	return slices.ContainsFunc(refs, func(ref string) bool {
		r, ok := d.builtinRepo(ref)
		return ok && r == repo
	})
}

// pullGrants are the repositories a deploy's credential opens: what pull
// allows, whole apps where it allows all they have.
func (d *Deployer) pullGrants(pull func(repo string) bool) ([]string, error) {
	if pull == nil {
		return []string{"*"}, nil
	}
	repos, err := d.db.ListRegistryRepositories()
	if err != nil {
		return nil, err
	}
	allowed, partial := map[string][]string{}, map[string]bool{}
	for _, repo := range repos {
		app := registry.AppOf(repo)
		if pull(repo) {
			allowed[app] = append(allowed[app], repo)
		} else {
			partial[app] = true
		}
	}
	out := []string{}
	for app, names := range allowed {
		if partial[app] || len(names) == 1 {
			out = append(out, names...)
		} else {
			out = append(out, app+"/*")
		}
	}
	sort.Strings(out)
	return out, nil
}

// rawComposeImages are the images a compose file names outright, before
// its variables are known: enough to refuse a deploy before it starts. The
// resolved file is checked again (composeRefs).
func rawComposeImages(compose string) []string {
	services, err := composeServices(compose)
	if err != nil {
		return nil
	}
	refs := []string{}
	for _, s := range services {
		svc, _ := s.(map[string]any)
		if ref, _ := svc["image"].(string); ref != "" && !strings.Contains(ref, "$") {
			refs = append(refs, ref)
		}
	}
	sort.Strings(refs)
	return refs
}

// composeRefs are all the images a resolved stack names: what services
// run, mount and build from.
func composeRefs(doc map[string]any) []string {
	refs := []string{}
	services, _ := doc["services"].(map[string]any)
	for _, s := range services {
		svc, _ := s.(map[string]any)
		if ref, _ := svc["image"].(string); ref != "" {
			refs = append(refs, ref)
		}
		for _, v := range list(svc["volumes"]) {
			vol, _ := v.(map[string]any)
			if source, _ := vol["source"].(string); vol["type"] == "image" && source != "" {
				refs = append(refs, source)
			}
		}
		build, _ := svc["build"].(map[string]any)
		contexts, _ := build["additional_contexts"].(map[string]any)
		for _, v := range contexts {
			c, _ := v.(string)
			if ref, ok := strings.CutPrefix(c, "docker-image://"); ok {
				refs = append(refs, ref)
			}
		}
	}
	sort.Strings(refs)
	return slices.Compact(refs)
}

// namesByID reports whether ref found the image by its ID and not by a
// name. IDs say nothing about where an image came from, so they'd get
// around CheckPull for images already on the node.
func namesByID(ref, id string) bool {
	hex := strings.TrimPrefix(id, "sha256:")
	ref = strings.TrimPrefix(strings.TrimSpace(ref), "sha256:")
	return len(ref) >= 4 && strings.HasPrefix(hex, ref)
}

func labelsError(image string, labels []string) error {
	if more := len(labels) - 3; more > 0 {
		labels = append(slices.Clone(labels[:3]), fmt.Sprintf("and %d more", more))
	}
	return fmt.Errorf("the image %s sets the labels %s itself, which could take another app's hostname or pass for one of its containers. "+
		"Rebuild it without them; hostnames go in Docktrine", image, strings.Join(labels, ", "))
}

// checkImageLabels refuses an image on the node (id, a name or an ID; ref is
// what people call it) with labels only Docktrine may set. own are the
// labels its container gets, which win over the image's.
func checkImageLabels(ctx context.Context, cli *client.Client, id, ref string, own map[string]string) error {
	inspect, _, err := cli.ImageInspectWithRaw(ctx, id)
	if err != nil {
		return fmt.Errorf("reading the labels of %s: %w", ref, err)
	}
	if inspect.Config == nil {
		return nil
	}
	if bad := docker.ReservedLabels(inspect.Config.Labels, own); len(bad) > 0 {
		return labelsError(ref, bad)
	}
	return nil
}

// checkCreated is checkImageLabels for the image a container was made from.
func checkCreated(ctx context.Context, cli *client.Client, id, ref string, own map[string]string) error {
	c, err := cli.ContainerInspect(ctx, id)
	if err != nil {
		return err
	}
	return checkImageLabels(ctx, cli, c.Image, ref, own)
}

// composeImage is an image a service of a stack runs.
type composeImage struct {
	service, ref string
	builds       bool
	// Built again on every deploy (pull_policy: build)
	always bool
	labels map[string]string
}

// composeServiceImages lists what each service of a resolved stack runs.
// A service that only builds gets the name compose gives its image.
func composeServiceImages(doc map[string]any, project string) []composeImage {
	out := []composeImage{}
	services, _ := doc["services"].(map[string]any)
	for name, s := range services {
		svc, _ := s.(map[string]any)
		img := composeImage{service: name, builds: svc["build"] != nil, labels: map[string]string{}}
		img.ref, _ = svc["image"].(string)
		if img.ref == "" {
			img.ref = strings.ToLower(project) + "-" + name
		}
		policy, _ := svc["pull_policy"].(string)
		img.always = policy == "build"
		labels, _ := svc["labels"].(map[string]any)
		for k, v := range labels {
			img.labels[k] = fmt.Sprint(v)
		}
		out = append(out, img)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].service < out[j].service })
	return out
}

// checkComposeImages builds what compose would build while starting, then
// refuses the stack if an image it would run may not be. It comes after the
// pull and before any container changes.
func (d *Deployer) checkComposeImages(ctx context.Context, cli *client.Client, t target, environ, base []string, images []composeImage, log *deployLog) error {
	build := []string{}
	for _, img := range images {
		if !img.builds {
			continue
		}
		_, _, err := cli.ImageInspectWithRaw(ctx, img.ref)
		if err != nil && !client.IsErrNotFound(err) {
			return err
		}
		if err != nil || img.always {
			build = append(build, img.service)
		}
	}
	if len(build) > 0 {
		log.Printf("Building %s", strings.Join(build, ", "))
		args := append(base[:len(base):len(base)], "build")
		if t.pull != nil {
			// Ask the registry for base images, with this deploy's
			// credential, rather than use another app's from the node
			args = append(args, "--pull")
		}
		if err := runLogged(ctx, log, environ, append(args, build...)...); err != nil {
			return fmt.Errorf("docker compose build: %w", err)
		}
	}
	for _, img := range images {
		inspect, _, err := cli.ImageInspectWithRaw(ctx, img.ref)
		if err != nil {
			return fmt.Errorf("reading the image of %s: %w", img.service, err)
		}
		if t.pull != nil && namesByID(img.ref, inspect.ID) {
			return fmt.Errorf("%w %s (%s): name it by its repository, not its ID", ErrImageAccess, img.ref, img.service)
		}
		if err := checkImageLabels(ctx, cli, inspect.ID, img.ref, img.labels); err != nil {
			return fmt.Errorf("%s: %w", img.service, err)
		}
	}
	return nil
}

// checkStarted looks again at what the stack's containers actually run: a
// tag can move on the node between the check and the start. Containers that
// fail are removed.
func checkStarted(ctx context.Context, cli *client.Client, t target, images []composeImage) error {
	labels := map[string]map[string]string{}
	for _, img := range images {
		labels[img.service] = img.labels
	}
	containers, err := cli.ContainerList(ctx, container.ListOptions{
		All:     true,
		Filters: filters.NewArgs(filters.Arg("label", "com.docker.compose.project="+strings.ToLower(t.project()))),
	})
	if err != nil {
		return err
	}
	for _, c := range containers {
		service := c.Labels["com.docker.compose.service"]
		own, ok := labels[service]
		if !ok {
			continue
		}
		if err := checkImageLabels(ctx, cli, c.ImageID, c.Image, own); err != nil {
			removeContainer(cli, c.ID)
			return fmt.Errorf("%s was removed: %w", service, err)
		}
	}
	return nil
}
