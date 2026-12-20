package commands

import (
	"encoding/json"
	"strings"
	"testing"
)

// `waf patch list --json` is lb/patches/promote's input: it needs each
// patch's passed test and when it was promoted, as the API sends them.
func TestPatchListJSONKeepsWhatPromoteReads(t *testing.T) {
	api := `{"patches":[{"id":"LP-0001","file":{"id":"LP-0001","cves":["CVE-2023-27350"]},"enabled":true,"detect":false,
		"detect_until":"2026-12-19T09:59:13Z","promoted_at":"2026-12-20T10:00:56Z",
		"test":{"patch":"LP-0001","passed":true},"added_by":"admin","added_at":"2026-12-12T09:58:33Z"}],
		"next_id":"LP-0002","next_rules":"4000200 to 4000299"}`
	var l localPatchList
	if err := json.Unmarshal([]byte(api), &l); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"promoted_at":"2026-12-20T10:00:56Z"`, `"test":{"patch":"LP-0001","passed":true}`, `"added_at":"2026-12-12T09:58:33Z"`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("--json lacks %s:\n%s", want, out)
		}
	}
}
