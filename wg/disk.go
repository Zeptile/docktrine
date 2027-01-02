package main

import (
	"os"

	"github.com/Zeptile/docktrine/internal/storage/nodedisk"
)

// diskCommand keeps and reads objects in a directory of a node, in a container
// of its own. Docktrine says what over its input, and holds the other end
// (internal/storage/nodedisk).
func diskCommand() error { return nodedisk.Helper(nodedisk.Dir, os.Stdin, os.Stdout, os.Stderr) }
