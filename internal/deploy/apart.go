package deploy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Zeptile/docktrine/internal/logger"
)

// Git clones and `docker compose config` handle files that others wrote. In
// Docktrine's image they run as a user of their own, which can't read data/,
// the SSH keys, the registries' logins or the Docker socket. It only writes
// to a checkout while git runs; the files are root's again before anything
// else reads them, and that user keeps reading them through its group.

// filesUser is that user, which the Dockerfile adds.
const filesUser = "docktrine-files"

// emptyDir is a directory that exists, with nothing in it, in the image.
const emptyDir = "/var/empty"

// sharedMode is the mode of files written for both root and that user. Git
// doesn't make any with it.
const sharedMode fs.FileMode = 0640

// account is who a command runs as.
type account struct{ uid, gid int }

// asFilesUser makes cmd run as the files' user, where there is one. environ
// is what toolEnviron made.
func asFilesUser(cmd *exec.Cmd, environ []string) {
	// It has no business with SSH: git only speaks https
	cmd.Env = withoutEnv(environ, "SSH_AUTH_SOCK")
	if a := filesAccount(); a != nil {
		runAs(cmd, *a)
	}
}

// gitCommand is git with args, for a repository someone named. login, which
// may be nil, is for that repository's host only.
func gitCommand(ctx context.Context, dir string, login *gitLogin, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	environ := append(gitEnviron(), login.environ()...)
	if filesAccount() != nil {
		// Root's home is closed to it, which git takes for an error
		environ = append(withoutEnv(environ, "HOME"), "HOME="+emptyDir)
	}
	asFilesUser(cmd, environ)
	return cmd
}

// composeConfigCommand is `docker compose config` with a stack's args.
// HOME stays as it is, since ~ and ${HOME} in a compose file mean it.
func composeConfigCommand(ctx context.Context, environ, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "docker", append(args[:len(args):len(args)], "config", "--format", "json")...)
	if filesAccount() != nil {
		// The deploy's own directory has the registries' logins
		environ = append(withoutEnv(environ, "DOCKER_CONFIG"), "DOCKER_CONFIG="+emptyDir)
	}
	asFilesUser(cmd, environ)
	return cmd
}

func withoutEnv(environ []string, name string) []string {
	out := make([]string, 0, len(environ)+1)
	for _, v := range environ {
		if !strings.HasPrefix(v, name+"=") {
			out = append(out, v)
		}
	}
	return out
}

// gitLogin is the user and password a repository's URL came with. Git gets
// them from its environment, for one command, so they are neither among its
// arguments nor in the checkout's .git/config.
type gitLogin struct{ host, user, password string }

// splitLogin returns the repository's address without its login.
func splitLogin(repo string) (string, *gitLogin, error) {
	u, err := url.Parse(repo)
	if err != nil {
		// Its message would have the whole URL
		return "", nil, errors.New("the repository's URL can't be read")
	}
	if u.User == nil {
		return repo, nil, nil
	}
	login := &gitLogin{host: u.Host, user: u.User.Username()}
	login.password, _ = u.User.Password()
	if strings.ContainsAny(login.user+login.password, "\r\n\x00") {
		return "", nil, errors.New("the repository's user or password can't have line breaks")
	}
	u.User = nil
	return u.String(), login, nil
}

func (l *gitLogin) environ() []string {
	if l == nil {
		return nil
	}
	// Submodules on the same host get it too, as they did from the URL
	helper := `!f() { test "$1" = get || return 0; printf 'username=%s\n' "$DOCKTRINE_GIT_USER"; ` +
		`test -z "$DOCKTRINE_GIT_PASSWORD" || printf 'password=%s\n' "$DOCKTRINE_GIT_PASSWORD"; }; f`
	return []string{
		"DOCKTRINE_GIT_USER=" + l.user,
		"DOCKTRINE_GIT_PASSWORD=" + l.password,
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=credential.https://" + l.host + ".helper",
		"GIT_CONFIG_VALUE_0=" + helper,
	}
}

// lendDir gives the files' user an empty directory to write a checkout to.
func lendDir(dir string) error {
	a := filesAccount()
	if a == nil {
		return nil
	}
	return os.Lchown(dir, a.uid, a.gid)
}

// takeBack makes everything below dir root's, still readable by the files'
// user. From the top down: once a directory is root's, nothing in it can be
// swapped for something else.
func takeBack(dir string) error {
	a := filesAccount()
	if a == nil {
		return nil
	}
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// WalkDir reads a directory after this
		return os.Lchown(p, os.Geteuid(), a.gid)
	})
}

// shareDir lets the files' user into a directory of root's, but not write
// there.
func shareDir(dir string) error {
	a := filesAccount()
	if a == nil {
		return nil
	}
	if err := os.Lchown(dir, os.Geteuid(), a.gid); err != nil {
		return err
	}
	return os.Chmod(dir, 0750)
}

// writeShared writes a file that the files' user can read, and no other but
// root unless it was there already and open to them.
func writeShared(name string, data []byte) error {
	if err := os.WriteFile(name, data, 0600); err != nil {
		return err
	}
	a := filesAccount()
	if a == nil {
		return nil
	}
	if err := os.Chown(name, os.Geteuid(), a.gid); err != nil {
		return err
	}
	info, err := os.Stat(name)
	if err != nil || info.Mode().Perm() != 0600 {
		return err
	}
	return os.Chmod(name, sharedMode)
}

// newWorkDir makes a deploy's directory, and in it the one for the stack's
// own files.
func newWorkDir(pattern string) (work, root string, err error) {
	if work, err = os.MkdirTemp("", pattern); err != nil {
		return "", "", err
	}
	root = filepath.Join(work, "project")
	if err = os.Mkdir(root, 0700); err == nil {
		err = errors.Join(shareDir(work), shareDir(root))
	}
	if err != nil {
		os.RemoveAll(work)
		return "", "", err
	}
	return work, root, nil
}

// KeepFilesApart closes the data directory to the files' user, which an
// older install may have left open, and warns about what it can still read.
func KeepFilesApart(dataPath, dockerSocket string) {
	a := filesAccount()
	if a == nil {
		if os.Geteuid() == 0 {
			logger.Warn("There is no user " + filesUser + " here, so git and docker compose config run as root; Docktrine's image has one")
		}
		return
	}
	if info, err := os.Stat(dataPath); err != nil {
		logger.Warn("Checking the data directory: " + err.Error())
	} else if info.Mode().Perm()&0007 != 0 {
		if err := os.Chmod(dataPath, info.Mode().Perm()&^0007); err != nil {
			logger.Warn("Closing the data directory to other users: " + err.Error())
		}
	}
	home, _ := os.UserHomeDir()
	open, err := readableBy(*a, dataPath, filepath.Join(home, ".ssh"), "/ssh", dockerSocket)
	if err != nil {
		logger.Warn(fmt.Sprintf("Couldn't check what the user %s can read: %v", filesUser, err))
	}
	for _, p := range open {
		logger.Warn(fmt.Sprintf("%s can be read by the user that handles repositories and compose files. Close it to other users on the server (chmod o-rwx)", p))
	}
}

// readableScript prints the paths among its arguments that whoever runs it
// can read: files and sockets by themselves, directories by a file in them
// that ssh doesn't mean to be public.
const readableScript = `for p; do
	if [ -d "$p" ]; then
		[ -z "$(find "$p" -type f ! -name "*.pub" ! -name "known_hosts*" ! -name config -exec test -r {} \; -print 2>/dev/null | head -n 1)" ] || echo "$p"
	elif [ -r "$p" ] || [ -w "$p" ]; then
		echo "$p"
	fi
done`
