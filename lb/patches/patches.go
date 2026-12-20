// Package patches is the virtual patches bundled in the gateway's image
// (README.md), as Docktrine lists them and checks routes' patches_off
// against them. The gateway's handler reads the same files.
package patches

import (
	"embed"
	"encoding/json"
	"io/fs"
	"path"
	"slices"
	"sync"
	"sync/atomic"
)

//go:embed VP-*/patch.json VP-*/rules.conf withdrawn.json
var files embed.FS

// Patch is what Docktrine shows of one.
type Patch struct {
	ID       string   `json:"id"`
	CVEs     []string `json:"cves"`
	Title    string   `json:"title"`
	Software string   `json:"software"`
	Versions []string `json:"versions"`
	Fixed    []string `json:"fixed,omitempty"`
	// The first advisory among its sources
	Advisory string `json:"advisory,omitempty"`
}

var list = sync.OnceValue(func() []Patch {
	var out []Patch
	dirs, _ := fs.Glob(files, "VP-*")
	for _, d := range dirs {
		b, err := files.ReadFile(path.Join(d, "patch.json"))
		if err != nil {
			panic(err)
		}
		var p struct {
			Patch
			Sources []struct {
				Kind string `json:"kind"`
				URL  string `json:"url"`
			} `json:"sources"`
		}
		// The harness (lb/patches/test) checks the files: a bad one can't
		// be built into a release
		if err := json.Unmarshal(b, &p); err != nil {
			panic(d + ": " + err.Error())
		}
		for _, s := range p.Sources {
			if s.Kind == "advisory" {
				p.Advisory = s.URL
				break
			}
		}
		out = append(out, p.Patch)
	}
	return out
})

// List is every bundled patch, by ID.
func List() []Patch { return slices.Clone(list()) }

// Known reports whether id is a bundled patch, one of the set applied
// since (SetCurrent), a local one (SetLocal), or a withdrawn one (a route
// may still name it in patches_off).
func Known(id string) bool {
	if slices.ContainsFunc(list(), func(p Patch) bool { return p.ID == id }) || IsWithdrawn(id) {
		return true
	}
	if l := local.Load(); l != nil && slices.Contains(*l, id) {
		return true
	}
	if s := Current(); s != nil {
		return slices.ContainsFunc(s.Patches, func(p SetPatch) bool { return p.ID == id })
	}
	return false
}

var local atomic.Pointer[[]string]

// SetLocal records this install's local patches' IDs, so Known accepts
// them.
func SetLocal(ids []string) { c := slices.Clone(ids); local.Store(&c) }
