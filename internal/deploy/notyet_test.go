package deploy

import (
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/manifest"
)

// uses: is refused before anything is recorded, until deploys do something
// with it.
func TestUsesNotAvailableYet(t *testing.T) {
	d, db := schedulerFixture(t)
	for key, spec := range map[string]*manifest.Spec{
		"uses": {App: "shop", Environment: "prod", Node: "n1", Image: "nginx", Uses: []string{"db/prod"}},
	} {
		_, err := d.StartFile(spec, "test", Access{})
		if err == nil || !strings.HasPrefix(err.Error(), key+": not available yet") {
			t.Errorf("%s: got %v", key, err)
		}
		if env, err := db.GetEnvironment(spec.App, spec.Environment); err != nil || env != nil {
			t.Errorf("%s: environment recorded: %v, %v", key, env, err)
		}
	}
}
