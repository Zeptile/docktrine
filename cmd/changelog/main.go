// Command changelog gives the release workflow a version's notes from
// CHANGELOG.md (docs/releasing.md):
//
//	changelog check v0.4.8     # fails unless the version has notes
//	changelog title v0.4.8     # v0.4.8: Security
//	changelog notes v0.4.8     # Markdown, for the GitHub release
//	changelog discord v0.4.8   # JSON, for a Discord webhook
package main

import (
	"encoding/json"
	"fmt"
	"os"

	docktrine "github.com/Zeptile/docktrine"
	"github.com/Zeptile/docktrine/internal/changelog"
)

const releasePage = "https://github.com/Zeptile/docktrine/releases/tag/"

func main() {
	if len(os.Args) != 3 {
		fail("usage: changelog check|title|notes|discord VERSION")
	}
	version := os.Args[2]
	releases, err := changelog.Parse(docktrine.Changelog)
	if err != nil {
		fail(err.Error())
	}
	r, ok := changelog.Find(releases, version)
	if !ok {
		fail(fmt.Sprintf("CHANGELOG.md has no entry for %s: add one on main, then tag that commit (docs/releasing.md)", version))
	}
	switch os.Args[1] {
	case "check":
		fmt.Println(r.Name(), "has notes")
	case "title":
		fmt.Println(r.Name())
	case "notes":
		fmt.Print(r.Markdown())
	case "discord":
		if err := json.NewEncoder(os.Stdout).Encode(r.Discord(releasePage + version)); err != nil {
			fail(err.Error())
		}
	default:
		fail("unknown command " + os.Args[1])
	}
}

func fail(why string) {
	fmt.Fprintln(os.Stderr, why)
	os.Exit(1)
}
