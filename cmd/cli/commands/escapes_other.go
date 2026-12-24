//go:build !windows

package commands

import "os"

// enableEscapes is for Windows' console.
func enableEscapes(*os.File) (restore func()) { return func() {} }
