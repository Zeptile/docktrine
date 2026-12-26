//go:build !windows

package deploy

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// filesAccount is the files' user, or nil where commands run as whoever
// runs Docktrine: outside its image, and without root, which it takes to
// become someone else.
var filesAccount = sync.OnceValue(func() *account {
	if os.Geteuid() != 0 {
		return nil
	}
	u, err := user.Lookup(filesUser)
	if err != nil {
		return nil
	}
	uid, err1 := strconv.Atoi(u.Uid)
	gid, err2 := strconv.Atoi(u.Gid)
	if err1 != nil || err2 != nil || uid == 0 || gid == 0 {
		return nil
	}
	return &account{uid, gid}
})

// runAs has cmd run as a, in none of root's groups. Canceling it stops what
// it started too: git leaves the network to a process of its own.
func runAs(cmd *exec.Cmd, a account) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Credential: &syscall.Credential{Uid: uint32(a.uid), Gid: uint32(a.gid)},
		Setpgid:    true,
	}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
}

// readableBy returns the paths that a can read, or with a socket write to.
func readableBy(a account, paths ...string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", append([]string{"-c", readableScript, "sh"}, paths...)...)
	cmd.Dir, cmd.Env = "/", toolEnviron()
	runAs(cmd, a)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%w %s", err, strings.TrimSpace(stderr.String()))
	}
	return strings.FieldsFunc(string(out), func(r rune) bool { return r == '\n' }), nil
}
