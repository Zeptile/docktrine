//go:build !linux

package nodedisk

// Nodes run Linux
func room(string) int64 { return -1 }
