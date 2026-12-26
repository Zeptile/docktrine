package runchecks

import (
	"slices"
	"strings"
	"time"
)

// What's said about a container. One that's as it was deployed, or that
// Docktrine didn't start and doesn't reach the node, isn't listed.
const (
	// Its settings give it more than its deployment did
	Looser = "looser"
	// Docktrine didn't start it, and it reaches the node
	Foreign = "foreign"
	// An app's, of a deployment from before Docktrine recorded this
	Unknown = "unknown"
)

// Report is what was found on a node.
type Report struct {
	Node string    `json:"node"`
	At   time.Time `json:"at"`
	// Why the node's containers couldn't be read; nothing is known then
	Error string `json:"error,omitempty"`
	// How many containers run there
	Running    int         `json:"running"`
	Containers []Container `json:"containers"`
}

type Container struct {
	Status  string `json:"status" enums:"looser,foreign,unknown"`
	Name    string `json:"name"`
	ID      string `json:"id"`
	Image   string `json:"image"`
	App     string `json:"app,omitempty"`
	Env     string `json:"environment,omitempty"`
	Service string `json:"service,omitempty"`
	// The deployment it says it's of
	Deployment int64 `json:"deployment,omitempty"`
	// What it has that its deployment didn't give it, as in "is privileged"
	More []string `json:"more"`
	// How it reaches the node, given or not
	Reaches []string `json:"reaches"`
	// What to know about it, such as labels that aren't true
	Note string `json:"note,omitempty"`
	Fix  string `json:"fix,omitempty"`
	// Someone looked at it, and lets it be
	Accepted *Acceptance `json:"accepted,omitempty"`
}

// Acceptance is a person's word that a container Docktrine didn't start may
// reach the node as it does.
type Acceptance struct {
	Container string    `json:"container"`
	Image     string    `json:"image"`
	Reaches   []string  `json:"reaches"`
	Reason    string    `json:"reason"`
	By        string    `json:"by"`
	At        time.Time `json:"at"`
}

// Covers says whether an acceptance is for c as it is now: the same name and
// image, whatever its version, and no new way to the node.
func (a *Acceptance) Covers(c *Container) bool {
	return a != nil && c.Status == Foreign && a.Container == c.Name && Repository(a.Image) == Repository(c.Image) &&
		!slices.ContainsFunc(c.Reaches, func(r string) bool { return !slices.Contains(a.Reaches, r) })
}

// Repository is an image's name without its tag and digest.
func Repository(image string) string {
	image, _, _ = strings.Cut(image, "@")
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		image = image[:i]
	}
	return image
}
