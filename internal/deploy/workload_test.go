package deploy

import (
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/volume"
)

func TestAdoptedWorkloadKeepsItsNames(t *testing.T) {
	stack := &database.Adoption{Kind: "compose", Project: "pimport-app", Volumes: []string{"pimport-app_db"}}
	tg := target{spec: &manifest.Spec{App: "shop", Environment: "prod"}, adoption: stack}
	if tg.project() != "pimport-app" {
		t.Errorf("project %s", tg.project())
	}
	plain := target{spec: &manifest.Spec{App: "shop", Environment: "prod"}}
	if plain.project() != "shop-prod" {
		t.Errorf("project %s", plain.project())
	}

	all := []*volume.Volume{
		{Name: "pimport-app_db", Labels: map[string]string{"com.docker.compose.project": "pimport-app"}},
		{Name: "pimport-app_cache", Labels: map[string]string{"com.docker.compose.project": "pimport-app"}},
		{Name: "solo-data"},
		{Name: "shop-prod_x", Labels: map[string]string{"com.docker.compose.project": "shop-prod"}},
	}
	names := func(vs []*volume.Volume) string {
		s := ""
		for _, v := range vs {
			s += v.Name + " "
		}
		return s
	}
	if got := names(environmentVolumes(all, tg.workload())); got != "pimport-app_cache pimport-app_db " {
		t.Errorf("stack volumes: %s", got)
	}
	image := newWorkload("solo", "prod", &database.Adoption{Kind: "image", Project: "solo", Volumes: []string{"solo-data"}, Containers: []string{"abc"}})
	if got := names(environmentVolumes(all, image)); got != "solo-data " {
		t.Errorf("image volumes: %s", got)
	}

	adopted := types.Container{ID: "abc", Labels: map[string]string{}}
	replaced := types.Container{ID: "def", Labels: map[string]string{LabelDeployment: "4"}}
	if !image.adoptedContainer(adopted) || image.adoptedContainer(replaced) || newWorkload("solo", "prod", nil).adoptedContainer(adopted) {
		t.Error("adoptedContainer")
	}
}

// A managed database's volume is never an app's, even one an import took
// over by name: a purge would delete it, a restore overwrite it.
func TestDatabaseVolumesAreNoApps(t *testing.T) {
	w := newWorkload("shop", "prod", &database.Adoption{Volumes: []string{"docktrine-db.shop-db.1", "shop-data"}})
	labels := map[string]string{LabelApp: "shop", LabelEnv: "prod"}
	got := w.volumesOf([]*volume.Volume{{Name: "docktrine-db.shop-db.1", Labels: labels}, {Name: "shop-data"}})
	if len(got) != 1 || got[0].Name != "shop-data" {
		t.Errorf("volumes: %+v", got)
	}
}
