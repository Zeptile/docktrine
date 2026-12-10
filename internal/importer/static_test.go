package importer

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The import's own code can't even name a call that destroys data, or a
// request that would change Portainer.
func TestImportCodeHasNoDestructiveCalls(t *testing.T) {
	forbidden := regexp.MustCompile(`VolumeRemove|VolumesPrune|ContainersPrune|ImagesPrune|NetworksPrune|BuildCachePrune|RemoveVolumes|ContainerRemove|ContainerStop|"down"|"prune"|"rm"|"-v"|http\.Method(Post|Put|Patch|Delete)`)
	files, _ := filepath.Glob("*.go")
	more, _ := filepath.Glob("../portainer/*.go")
	files = append(files, more...)
	files = append(files, "../deploy/adopt.go", "../deploy/workload.go")
	checked := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for i, line := range strings.Split(string(data), "\n") {
			if m := forbidden.FindString(line); m != "" {
				t.Errorf("%s:%d uses %s", f, i+1, m)
			}
		}
	}
	if checked < 6 {
		t.Fatalf("only %d files checked", checked)
	}
}
