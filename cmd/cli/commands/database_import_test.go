package commands

import (
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/managed"
)

func TestPrintImportSources(t *testing.T) {
	var out strings.Builder
	if err := printSources(&out, []managed.AppSource{
		{App: "notes", Environment: "production", Service: "db", Node: "n1", Version: "16.4", Databases: []managed.SourceDatabase{{Name: "notes", SizeBytes: 3 << 20}, {Name: "postgres", SizeBytes: 7 << 20}}},
		{App: "wiki", Environment: "staging", Node: "n2", Error: "no server answers in it"},
	}); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 || strings.Join(strings.Fields(lines[1]), " ") != "notes/production db n1 16.4 notes 3.0 MiB" || !strings.Contains(lines[3], "can't be asked: no server answers in it") {
		t.Errorf("%s", out.String())
	}
}

func TestPrintImportSteps(t *testing.T) {
	var out strings.Builder
	printSteps(&out, "To go back:", []managed.GuideStep{{Text: "Deploy the app", Note: "As before."}, {Text: "Unlink it", Command: "docktrine db unlink main notes/prod"}})
	if want := "To go back:\n  1. Deploy the app\n     As before.\n  2. Unlink it\n       docktrine db unlink main notes/prod\n"; out.String() != want {
		t.Errorf("%q, want %q", out.String(), want)
	}
}
