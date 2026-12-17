package commands

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
)

// Git Bash (MSYS) rewrites arguments that look like Unix paths before a
// Windows program sees them: /healthz arrives as C:/Program
// Files/Git/healthz. That's right for files, and wrong for URL paths and
// secrets. The original is gone, but usually follows from what arrived.

// msysRoot is the directory Git Bash calls "/", like C:/Program Files/Git,
// or "" outside Git Bash or when it's told to leave arguments alone.
// Tests replace it.
var msysRoot = sync.OnceValue(func() string {
	if os.Getenv("MSYSTEM") == "" || os.Getenv("MSYS_NO_PATHCONV") != "" || os.Getenv("MSYS2_ARG_CONV_EXCL") == "*" {
		return ""
	}
	out, err := exec.Command("cygpath", "-m", "/").Output()
	if err != nil {
		return ""
	}
	return strings.TrimRight(strings.TrimSpace(string(out)), "/")
})

var windowsPath = regexp.MustCompile(`^[A-Za-z]:[/\\]`)

// undoMsys returns the argument as it was typed. ok is false when Git Bash
// seems to have changed it and the original can't be told: it may have been
// /c/data or C:/data, /bin/sh or /usr/bin/sh, or a list of paths.
func undoMsys(value string) (original string, ok bool) {
	// Cheap first: finding the root runs a program
	if !strings.Contains(value, `:/`) && !strings.Contains(value, `:\`) {
		return value, true
	}
	root := msysRoot()
	if root == "" {
		return value, true
	}
	if rest, found := strings.CutPrefix(value, root+"/"); found && !strings.Contains(rest, root) {
		// /bin is another name for /usr/bin
		return "/" + rest, !strings.HasPrefix(rest, "usr/bin/")
	}
	mangled := windowsPath.MatchString(value) || strings.Contains(strings.ReplaceAll(value, `\`, "/"), root+"/")
	return value, !mangled
}

const msysHint = "Git Bash changes arguments that look like paths. Put MSYS_NO_PATHCONV=1 before the command: MSYS_NO_PATHCONV=1 docktrine ..."

// msysURLPath undoes it for a flag that takes a URL path or an address
// range.
func msysURLPath(flag, value string) (string, error) {
	original, ok := undoMsys(value)
	if !ok && !strings.HasPrefix(original, "/") {
		return "", fmt.Errorf("%s arrived as %s. %s", flag, value, msysHint)
	}
	return original, nil
}

// msysSecret undoes it for a secret, without showing the value. A wrong one
// would only be noticed when the app fails, so it stops when in doubt.
func msysSecret(key, value string) (string, error) {
	original, ok := undoMsys(value)
	if !ok {
		return "", fmt.Errorf("%s: the value looks like a path that Git Bash changed, and what you typed can't be told from it. Nothing was set. %s", key, msysHint)
	}
	return original, nil
}
