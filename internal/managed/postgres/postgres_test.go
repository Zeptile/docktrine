package postgres

import (
	"regexp"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/managed"
)

func TestVersionsArePinned(t *testing.T) {
	pinned := regexp.MustCompile(`^postgres:(\d+)\.\d+-trixie@sha256:[0-9a-f]{64}$`)
	defaults := 0
	for _, v := range New().Versions() {
		if m := pinned.FindStringSubmatch(v.Image); m == nil || m[1] != v.Major || !strings.Contains(v.Image, ":"+v.Minor+"-") {
			t.Errorf("%s: %s", v.Major, v.Image)
		}
		if v.Default {
			defaults++
		}
	}
	if defaults != 1 {
		t.Errorf("%d defaults", defaults)
	}
}

func TestInstance(t *testing.T) {
	in := managed.Instance{Data: "d", Config: "c", Runtime: "r", Tools: "t", Snapshots: "/s"}
	for version, data := range map[string]string{"17": "d:/var/lib/postgresql/data", "18": "d:/var/lib/postgresql"} {
		db := managed.Spec{Name: "shop-db", Version: version, MemoryMB: 1024}
		c := New().Container(db, in)
		if c.Binds[0] != data || len(c.Binds) != 5 {
			t.Errorf("%s: %v", version, c.Binds)
		}
		conf := New().Files(db, in)[0].Data
		for _, line := range []string{"archive_mode = 'on'", "archive_command = '" + archiveCommand + "'", "shared_buffers = '256MB'", "max_connections = '100'"} {
			if !strings.Contains(conf, line+"\n") {
				t.Errorf("%s lacks %s:\n%s", version, line, conf)
			}
		}
		// PostgreSQL 16 doesn't start with a setting it doesn't know
		if strings.Contains(conf, "allow_alter_system") != (version >= "17") {
			t.Errorf("allow_alter_system in %s", version)
		}
	}
}

// All connections at work, each with one sort, fit next to the buffers.
func TestTuningFitsTheMemory(t *testing.T) {
	for _, mb := range []int{512, 1024, 2048, 4096, 8192, 65536} {
		v := tune(mb)
		if used := v.sharedBuffers + v.connections*v.workMem; used > mb || v.workMem < 1 {
			t.Errorf("%d MB: %+v uses %d", mb, v, used)
		}
	}
}
