//go:build !windows

package commands

import "os"

// isMintty is for Git Bash, on Windows.
func isMintty(*os.File) bool { return false }
