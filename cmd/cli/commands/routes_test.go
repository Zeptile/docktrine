package commands

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/lb"
)

// routes add --backup sends backups, and marks them in the plan.
func TestRoutesAddBackup(t *testing.T) {
	var sent lb.Route
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/routes" {
			w.Write([]byte(`{}`))
			return
		}
		calls++
		json.NewDecoder(r.Body).Decode(&sent)
		json.NewEncoder(w).Encode(routePlan{Action: "create", Route: &sent, DryRun: true})
	}))
	defer srv.Close()
	t.Setenv("DOCKTRINE_API_URL", srv.URL)
	t.Setenv("DOCKTRINE_API_KEY", "k")

	add := []string{"routes", "add", "--dry-run", "--host", "app.example.com", "--backend", "192.0.2.1:80", "--backend", "192.0.2.2:80", "--backup"}
	out := mustRun(t, "", append(add, "192.0.2.9:80")...)
	if len(sent.Backends) != 3 || sent.Backends[1].Backup || sent.Backends[2] != (lb.Backend{Address: "192.0.2.9:80", Backup: true}) {
		t.Errorf("sent %+v", sent.Backends)
	}
	if !strings.Contains(out, "192.0.2.1:80,192.0.2.2:80,192.0.2.9:80 (backup)") {
		t.Errorf("printed %s", out)
	}
	_, err := run(t, "", append(add, "192.0.2.9:80=2")...)
	wantError(t, err, "weights")
	if calls != 1 {
		t.Errorf("%d calls", calls)
	}
}

func TestPrintRouteStatesBackups(t *testing.T) {
	yes, no := true, false
	var b strings.Builder
	err := printRouteStates(&b, []deploy.RouteState{
		{ID: 1, Name: "nas", OnBackups: &yes, Backends: []deploy.BackendState{
			{Address: "192.0.2.1:80", State: deploy.BackendUnhealthy, TakesTraffic: &no},
			{Address: "192.0.2.9:80", Backup: true, State: deploy.BackendHealthy, TakesTraffic: &yes}}},
		{ID: 2, Name: "old", OnBackups: &no, BackupsUnused: "too old"},
		{ID: 3, Name: "plain", OnBackups: &no},
	})
	if err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"192.0.2.9:80 (backup)", "nas is running on its backups", "old doesn't use its backups: too old."} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "192.0.2.1:80 (backup)") || strings.Contains(out, "plain is") {
		t.Errorf("wrong mark in\n%s", out)
	}
}
