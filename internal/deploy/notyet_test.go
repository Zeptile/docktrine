package deploy

import (
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/manifest"
)

// private: and uses: are refused before anything is recorded, until deploys
// do something with them.
func TestPrivateAndUsesNotAvailableYet(t *testing.T) {
	d, db := schedulerFixture(t)
	for key, spec := range map[string]*manifest.Spec{
		"private": {App: "db", Environment: "prod", Node: "n1", Image: "postgres", Private: []manifest.PrivateService{{Port: 5432}}},
		"uses":    {App: "shop", Environment: "prod", Node: "n1", Image: "nginx", Uses: []string{"db/prod"}},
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
