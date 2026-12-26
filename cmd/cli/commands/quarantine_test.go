package commands

import (
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
)

func TestDescribeQuarantine(t *testing.T) {
	v := &deploy.QuarantineView{App: "shop", Environment: "production", Reads: deploy.Reads{SecretsOf: "production"}}
	if out := describeQuarantine(v); !strings.Contains(out, "shop/production isn't in quarantine") || !strings.Contains(out, "no secrets") {
		t.Error(out)
	}
	v.Quarantine = &database.Quarantine{State: database.QuarantineOn, By: "alex", Reason: "odd traffic", At: time.Now(), RoutesDone: true,
		Nodes: []database.QuarantineNode{
			{Server: "eu-1", Done: true, Containers: []database.QuarantinedContainer{{Name: "shop-1", State: "exited", Running: true}}},
			{Server: "eu-2", Error: "it can't be reached"},
		}}
	v.Reads.Secrets, v.Reads.NodeKnown = []string{"API_KEY"}, true
	v.Reads.Databases = []deploy.ReadsDatabase{{Database: "main", Secret: "DATABASE_URL"}}
	out := describeQuarantine(v)
	for _, want := range []string{"by alex: odd traffic", "routes: stopped", "eu-1: shop-1 is exited (it ended or its node restarted",
		"eu-2: NOT DONE, and finished when it can be: it can't be reached", "--app shop KEY=...): API_KEY", "docktrine db rotate main shop/production"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	v.Quarantine.State, v.Quarantine.LiftedBy = database.QuarantineLifting, "kim"
	if out := describeQuarantine(v); !strings.Contains(out, "lifted by kim") || strings.Contains(out, "shop-1 is") || !strings.Contains(out, "eu-2: NOT DONE") {
		t.Error(out)
	}
}
