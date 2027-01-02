package main

import (
	"os"

	"github.com/Zeptile/docktrine/internal/storage/sending"
)

// sendCommand sends a volume or a backup's archive from a node to where
// backups go, in a container of its own beside the data. Docktrine says what
// and where over its input, and holds the other end (internal/storage/sending).
func sendCommand() error { return sending.Helper(os.Stdin, os.Stdout, os.Stderr) }
