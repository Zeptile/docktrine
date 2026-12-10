// Package scripts holds the install scripts Docktrine serves.
package scripts

import _ "embed"

// InstallNode turns a machine into a node; see install-node.sh. Served at
// /join/<token> with the server's URL and the token filled in.
//
//go:embed install-node.sh
var InstallNode string

// InstallCLI installs the docktrine CLI; see install-cli.sh. Served at
// /cli.sh with the server's URL filled in.
//
//go:embed install-cli.sh
var InstallCLI string

// InstallCLIWindows installs the docktrine CLI on Windows; see
// install-cli.ps1. Served at /cli.ps1 with the server's URL filled in.
//
//go:embed install-cli.ps1
var InstallCLIWindows string
