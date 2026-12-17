package commands

import (
	"os"
	"regexp"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The pipes Git Bash, MSYS2 and Cygwin use for a terminal, like
// \msys-1888ae32e00d56aa-pty0-from-master.
var ptyPipe = regexp.MustCompile(`^\\(msys|cygwin)-[0-9a-f]+-pty\d+-(from|to)-master`)

// isMintty says whether f is a Git Bash terminal.
func isMintty(f *os.File) bool {
	h := windows.Handle(f.Fd())
	if t, err := windows.GetFileType(h); err != nil || t != windows.FILE_TYPE_PIPE {
		return false
	}
	// FILE_NAME_INFO: the length in bytes, then the name
	var info struct {
		length uint32
		name   [windows.MAX_PATH]uint16
	}
	err := windows.GetFileInformationByHandleEx(h, windows.FileNameInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	if err != nil || int(info.length/2) > len(info.name) {
		return false
	}
	return ptyPipe.MatchString(windows.UTF16ToString(info.name[:info.length/2]))
}
