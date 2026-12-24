package commands

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/managed"
)

func TestPrintUpgradePlan(t *testing.T) {
	var out bytes.Buffer
	plan := &managed.UpgradePlan{From: "18.6", To: "18.7", Node: "eu-1", Notes: "https://example.com/18.7", Apps: []string{"shop/prod"},
		Checks: []deploy.Check{{ID: "disk", Status: deploy.CheckOK, Title: "Enough room"}, {ID: "restart", Status: deploy.CheckWarning, Title: "It restarts", Detail: "18.6 comes back"}}}
	if printUpgradePlan(&out, "shop-db", plan) {
		t.Error("it's refused")
	}
	for _, w := range []string{"shop-db on eu-1 from 18.6 to 18.7", "https://example.com/18.7", "for a moment: shop/prod", "18.6 comes back"} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("lacks %q:\n%s", w, out.String())
		}
	}
	out.Reset()
	if printUpgradePlan(&out, "shop-db", &managed.UpgradePlan{From: "18.7", Checks: []deploy.Check{{Status: deploy.CheckOK, Title: "The newest"}}}) || strings.Contains(out.String(), "Upgrades") {
		t.Errorf("nothing to do:\n%s", out.String())
	}
}

func TestPrintDatabaseWithAnUpgrade(t *testing.T) {
	d := database.ManagedDatabase{Name: "shop-db", Version: "18", Image: "postgres:18.6-trixie", State: database.ManagedRunning, Upgrade: &database.ManagedUpgrade{Version: "18.7"}}
	var out bytes.Buffer
	if err := printDatabase(&out, &databaseDetails{ManagedDatabase: d}); err != nil || !strings.Contains(out.String(), "18.7 is out: docktrine db upgrade shop-db") {
		t.Errorf("%v\n%s", err, out.String())
	}
	out.Reset()
	if err := printDatabases(&out, []database.ManagedDatabase{d}); err != nil || !strings.Contains(out.String(), "18 (18.7 is out)") {
		t.Errorf("%v\n%s", err, out.String())
	}
}
