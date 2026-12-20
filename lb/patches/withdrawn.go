package patches

// Withdrawn patches: a patch taken out of the official set (README.md,
// "Withdrawing a patch") loses its directory and is listed in
// withdrawn.json, with why. The next set doesn't have it, so every install
// drops it on its next fetch (a set replaces the image's patches). Its ID is
// never given again, and routes' patches_off may still name it.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sync"
)

// WithdrawnFile lists the withdrawn patches, next to the VP-* directories.
const WithdrawnFile = "withdrawn.json"

// Withdrawal is one withdrawn patch.
type Withdrawal struct {
	ID   string   `json:"id"`
	CVEs []string `json:"cves"`
	// The day it was withdrawn, 2026-12-19
	Date   string `json:"date"`
	Reason string `json:"reason"`
}

// ReadWithdrawn reads fsys's withdrawn.json (none: nothing withdrawn) and
// checks it: VP- IDs, each once, with a date and a reason, and no
// directory left for any.
func ReadWithdrawn(fsys fs.FS) ([]Withdrawal, error) {
	b, err := fs.ReadFile(fsys, WithdrawnFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f struct {
		Withdrawn []Withdrawal `json:"withdrawn"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("%s: %w", WithdrawnFile, err)
	}
	var seen []string
	for _, w := range f.Withdrawn {
		if !patchID.MatchString(w.ID) || IsLocal(w.ID) {
			return nil, fmt.Errorf("%s: %q isn't VP-<4 digits>", WithdrawnFile, w.ID)
		}
		if slices.Contains(seen, w.ID) {
			return nil, fmt.Errorf("%s: %s is there twice", WithdrawnFile, w.ID)
		}
		seen = append(seen, w.ID)
		if !setVersion.MatchString(w.Date) || w.Reason == "" {
			return nil, fmt.Errorf("%s: %s needs a date (2026-12-19) and a reason", WithdrawnFile, w.ID)
		}
		if _, err := fs.Stat(fsys, w.ID); err == nil {
			return nil, fmt.Errorf("%s: %s is withdrawn, but its directory is still there: remove it", WithdrawnFile, w.ID)
		}
	}
	return f.Withdrawn, nil
}

var withdrawn = sync.OnceValue(func() []Withdrawal {
	w, err := ReadWithdrawn(files)
	if err != nil {
		panic(err)
	}
	return w
})

// Withdrawn are the patches withdrawn when this build was made.
func Withdrawn() []Withdrawal { return slices.Clone(withdrawn()) }

// IsWithdrawn reports whether id was withdrawn from the official set.
func IsWithdrawn(id string) bool {
	return slices.ContainsFunc(withdrawn(), func(w Withdrawal) bool { return w.ID == id })
}
