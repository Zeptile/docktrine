package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/lb"
)

// Endpoints the firewall inspects in full on Docktrine's own route: names,
// passwords and IDs, nothing that looks like an attack by design.
var inspected = []string{
	"/api/approvals/",
	"/api/auth/",
	"/api/containers/restart/",
	"/api/containers/start/",
	"/api/containers/stop/",
	"/api/grants/",
	"/api/join/",
	"/api/joins/",
	"/api/keys/",
	"/api/me",
	"/api/network/",
	"/api/registry/",
	"/api/roles/",
	"/api/system/",
	"/api/teams/",
	"/api/users/",
}

// A new endpoint that writes has to say what the firewall does with its
// body, or it's refused on installs that turned it on for Docktrine itself.
func TestFirewallKnowsEveryEndpoint(t *testing.T) {
	under := func(list []string, path string) bool {
		return slices.ContainsFunc(list, func(p string) bool { return strings.HasPrefix(path, p) })
	}
	for _, e := range endpoints {
		method, path, _ := strings.Cut(e.route, " ")
		content := under(lb.OwnContentPaths, path)
		if content && e.where == public && path != "/mcp" && !strings.HasPrefix(path, "/v2/") {
			t.Errorf("%s: anyone can call it, so it can't be under lb.OwnContentPaths", e.route)
		}
		if method == "GET" {
			continue
		}
		if content == under(inspected, path) {
			t.Errorf("%s: put it under lb.OwnContentPaths if it takes commands, files, secrets or URLs, or else under inspected here (one of them)", e.route)
		}
	}
}
