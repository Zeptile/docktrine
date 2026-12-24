package changelog

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf16"

	docktrine "github.com/Zeptile/docktrine"
)

const sample = `# Change log

Words about it.

## v0.2.1: Two things (2026-01-31)

### New

- **One:** the first
  goes on.
- Two

### Upgrade notes

- Run ` + "`this`" + `

## v0.2.0 (2026-01-02)

### Fixed

- Three
`

func TestParse(t *testing.T) {
	rs, err := Parse(sample)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 2 || rs[0].Name() != "v0.2.1: Two things" || rs[0].Date != "2026-01-31" || rs[1].Name() != "v0.2.0" {
		t.Fatalf("%+v", rs)
	}
	if got := rs[0].Sections[0].Items; len(got) != 2 || got[0] != "**One:** the first goes on." {
		t.Errorf("items: %q", got)
	}
	want := "### New\n\n- **One:** the first goes on.\n- Two\n\n### Upgrade notes\n\n- Run `this`\n"
	if got := rs[0].Markdown(); got != want {
		t.Errorf("markdown:\n%s", got)
	}
	if _, ok := Find(rs, "v0.2.0"); !ok {
		t.Error("v0.2.0 not found")
	}
	if _, ok := Find(rs, "v0.2"); ok {
		t.Error("found v0.2")
	}
}

func TestParseRefusesMistakes(t *testing.T) {
	for name, md := range map[string]string{
		"no date":         "## v0.2.0: Title\n### New\n- a",
		"unknown section": "## v0.2.0 (2026-01-02)\n### Misc\n- a",
		"wrong order":     "## v0.2.0 (2026-01-02)\n### Fixed\n- a\n### New\n- b",
		"section twice":   "## v0.2.0 (2026-01-02)\n### New\n- a\n### New\n- b",
		"no section":      "## v0.2.0 (2026-01-02)\n- a",
		"loose text":      "## v0.2.0 (2026-01-02)\n### New\nhello",
		"empty section":   "## v0.2.0 (2026-01-02)\n### New\n### Fixed\n- a",
		"no notes":        "## v0.2.0 (2026-01-02)",
		"version twice":   "## v0.2.0 (2026-01-02)\n### New\n- a\n## v0.2.0 (2026-01-02)\n### New\n- a",
	} {
		if rs, err := Parse(md); err == nil {
			t.Errorf("%s: accepted as %+v", name, rs)
		}
	}
}

// The real one, as it's built into the server
func TestChangelog(t *testing.T) {
	rs, err := Parse(docktrine.Changelog)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) == 0 {
		t.Fatal("no releases")
	}
}

func TestDiscord(t *testing.T) {
	r := Release{Version: "v1.2.3", Title: "Big", Sections: []Section{
		{Title: "New", Items: []string{"short", strings.Repeat("é", 3000), strings.Repeat("😀", 1000)}},
		{Title: UpgradeNotes, Items: []string{"mind this"}},
	}}
	m := r.Discord("https://example.com/v1.2.3")
	e := m.Embeds[0]
	if n := len(utf16.Encode([]rune(e.Description))); n > discordLimit {
		t.Errorf("%d characters", n)
	}
	if e.Title != "v1.2.3: Big" || !strings.Contains(e.Description, "mind this") ||
		!strings.HasSuffix(e.Description, "[1 more in the full notes](https://example.com/v1.2.3)") {
		t.Errorf("%s\n%s", e.Title, e.Description)
	}
	if len(r.Sections[0].Items) != 3 {
		t.Error("changed the release itself")
	}
	b, _ := json.Marshal(m)
	if !strings.Contains(string(b), `"allowed_mentions":{"parse":[]}`) {
		t.Errorf("mentions aren't off: %s", b)
	}
}
