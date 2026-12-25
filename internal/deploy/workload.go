package deploy

import (
	"context"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
)

// workload says which containers and volumes on a node are an
// environment's: those Docktrine labels with its app and environment, and
// for an environment that adopted containers in place (see
// database.Adoption), the compose project or containers it took over.
type workload struct {
	app, env string
	// The compose project: <app>-<env>, or the one an adopted stack kept
	project  string
	adoption *database.Adoption
}

func newWorkload(app, env string, a *database.Adoption) workload {
	w := workload{app: app, env: env, project: app + "-" + env, adoption: a}
	if a != nil && a.Project != "" {
		w.project = a.Project
	}
	return w
}

func workloadOf(e *database.Environment) workload {
	return newWorkload(e.App, e.Name, e.Adoption)
}

// workloadFor finds the workload of an environment by name; one that no
// longer exists has only what Docktrine labelled.
func (d *Deployer) workloadFor(app, env string) (workload, error) {
	e, err := d.db.GetEnvironment(app, env)
	if err != nil {
		return workload{}, err
	}
	if e == nil {
		return newWorkload(app, env, nil), nil
	}
	return workloadOf(e), nil
}

func (t target) workload() workload {
	return newWorkload(t.spec.App, t.spec.Environment, t.adoption)
}

// adoptedVolume says whether the environment uses the volume by its
// existing name, as it was before Docktrine took it over.
func (w workload) adoptedVolume(name string) bool {
	return w.adoption != nil && contains(w.adoption.Volumes, name)
}

// listWorkload lists every container of the environment, stopped ones too.
func listWorkload(ctx context.Context, cli *client.Client, w workload) ([]types.Container, error) {
	labelled, err := cli.ContainerList(ctx, container.ListOptions{
		All: true,
		Filters: filters.NewArgs(
			filters.Arg("label", LabelApp+"="+w.app),
			filters.Arg("label", LabelEnv+"="+w.env),
		),
	})
	if err != nil || w.adoption == nil {
		return labelled, err
	}

	// What it adopted carries no Docktrine labels until a deploy replaces it
	all := labelled
	if w.adoption.Kind == "compose" {
		project, err := cli.ContainerList(ctx, container.ListOptions{
			All:     true,
			Filters: filters.NewArgs(filters.Arg("label", "com.docker.compose.project="+w.project)),
		})
		if err != nil {
			return nil, err
		}
		all = append(all, project...)
	}
	if len(w.adoption.Containers) > 0 {
		args := filters.NewArgs()
		for _, id := range w.adoption.Containers {
			args.Add("id", id)
		}
		adopted, err := cli.ContainerList(ctx, container.ListOptions{All: true, Filters: args})
		if err != nil {
			return nil, err
		}
		all = append(all, adopted...)
	}

	seen := map[string]bool{}
	unique := []types.Container{}
	for _, c := range all {
		if !seen[c.ID] && c.Labels[LabelRole] == "" {
			seen[c.ID] = true
			unique = append(unique, c)
		}
	}
	return unique, nil
}

// EnvironmentContainers lists every container of an environment on its node,
// stopped ones too.
func EnvironmentContainers(ctx context.Context, cli *client.Client, e *database.Environment) ([]types.Container, error) {
	return listWorkload(ctx, cli, workloadOf(e))
}

// adoptedContainer says whether a container is one the environment took
// over as it ran, rather than one a Docktrine deploy created.
func (w workload) adoptedContainer(c types.Container) bool {
	if w.adoption == nil || c.Labels[LabelDeployment] != "" {
		return false
	}
	return contains(w.adoption.Containers, c.ID) ||
		(w.adoption.Kind == "compose" && c.Labels["com.docker.compose.project"] == w.project)
}

// volumesOf picks the environment's volumes from a node's: those image
// deploys create, labelled with the app and environment, those compose
// creates for the project, and those it adopted by name.
func (w workload) volumesOf(all []*volume.Volume) []*volume.Volume {
	picked := []*volume.Volume{}
	for _, v := range all {
		if v == nil || IsDatabaseVolume(v.Name) {
			continue
		}
		ours := v.Labels[LabelApp] == w.app && v.Labels[LabelEnv] == w.env
		if ours || v.Labels["com.docker.compose.project"] == w.project || w.adoptedVolume(v.Name) {
			picked = append(picked, v)
		}
	}
	return picked
}

// keepsVolume says whether purging the environment must leave a volume:
// one it adopted, or any that already existed when it was adopted, such as
// a stack's anonymous volumes. Those hold data Docktrine didn't create, so
// only a person removes them, by hand. A volume whose age can't be read is
// kept too.
func (w workload) keepsVolume(v *volume.Volume) bool {
	if w.adoption == nil {
		return false
	}
	if w.adoptedVolume(v.Name) {
		return true
	}
	created, err := time.Parse(time.RFC3339Nano, v.CreatedAt)
	return err != nil || !created.After(w.adoption.At)
}
