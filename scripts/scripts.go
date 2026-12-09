// Package scripts holds shell scripts Docktrine serves.
package scripts

import _ "embed"

// InstallNode turns a machine into a node; see install-node.sh. Served at
// /join/<token> with the server's URL and the token filled in.
//
//go:embed install-node.sh
var InstallNode string
