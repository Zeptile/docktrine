// Package docktrine holds the user guides, built into the server so the web
// UI shows the guides for the version that's running, even offline. It sits
// at the repository root because go:embed can't reach parent directories,
// and deploy/README.md lives outside docs/.
package docktrine

import "embed"

// Guides are the Markdown guides and the pictures they use, at their paths
// in the repository. The contributor guides (docs/development.md,
// docs/releasing.md) are left out: they're for working on Docktrine, not
// running it. A new guide goes here and in the web UI's list
// (web/src/lib/docs.ts). The API reference comes from the generated spec,
// served at /api/swagger/doc.json.
//
//go:embed deploy/README.md
//go:embed docs/access.md docs/alerts.md docs/cli.md docs/dashboard.md docs/databases.md docs/firewall.md docs/import-portainer.md
//go:embed docs/launching.md docs/manifest.md docs/mcp.md docs/migrating.md docs/network.md docs/operations.md docs/routes.md
//go:embed docs/roadmap.md docs/server.md docs/roadmap/*.md
//go:embed docs/assets/*.svg docs/assets/screenshots/*.png docs/assets/designs/*/*.webp
var Guides embed.FS

// Changelog is the release notes up to the running version, which
// internal/changelog reads.
//
//go:embed CHANGELOG.md
var Changelog string
