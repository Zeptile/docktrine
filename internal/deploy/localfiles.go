package deploy

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Compose and git run in Docktrine's own container, next to its database,
// its secret key and its environment. What reads a stack as it was written
// runs as a user that can't open those (apart.go), and is checked before
// that all the same: compose up and builds run as root. A stack is written by
// whoever may deploy an app, and compose reads any file it names before
// anything reaches a node: env_file, include, extends, a build's context.
// So none of it may leave the stack's own directory, whoever deploys: there
// is nothing of theirs outside it, and no permission on a node is one on
// Docktrine's own files.

// passedOn are the variables of Docktrine's environment that git and
// compose need. The rest stays out of their reach, since a compose file can
// read any variable compose has: ${DOCKTRINE_SECRET_KEY}.
var passedOn = []string{
	// PATH holds the ssh wrapper (docker.SetupSSH)
	"PATH", "HOME", "TMPDIR", "LANG", "LC_ALL", "TZ",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY",
	"http_proxy", "https_proxy", "no_proxy", "all_proxy",
	"SSL_CERT_FILE", "SSL_CERT_DIR", "SSH_AUTH_SOCK",
	"DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY", "DOCKER_API_VERSION",
}

// toolEnviron is the environment for a command that handles what people
// deploy, with extra added.
func toolEnviron(extra ...string) []string {
	env := []string{}
	for _, name := range passedOn {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return append(env, extra...)
}

// dropEscapingLinks removes the symlinks of a checkout that lead out of it,
// so nothing that reads or writes the stack's files follows one into
// Docktrine's, and returns them. What stays is relative, climbs only with
// leading "..", from a directory that is really there, and lands inside:
// each link it passes through is held to the same, so it can't get out.
func dropEscapingLinks(root string) ([]string, error) {
	dropped := []string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		target, err := os.Readlink(p)
		if err != nil {
			return err
		}
		if linkStaysIn(root, p, target) {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		dropped = append(dropped, filepath.ToSlash(rel))
		return os.Remove(p)
	})
	return dropped, err
}

func linkStaysIn(root, link, target string) bool {
	if target == "" || filepath.IsAbs(target) {
		return false
	}
	named := false
	for _, part := range strings.Split(target, "/") {
		switch part {
		case "", ".":
		case "..":
			if named {
				return false
			}
		default:
			named = true
		}
	}
	return within(root, filepath.Join(filepath.Dir(link), target))
}

// within reports whether the path p is root or below it.
func within(root, p string) bool {
	if root == "" || !filepath.IsAbs(p) {
		return false
	}
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// localFiles checks the files a compose file makes compose read while
// loading it.
type localFiles struct {
	root string
	// What was set in Docktrine, the last word on a variable
	env map[string]string
	// The stack's own .env: a variable it mentions has a value only
	// compose's parser knows
	dotEnv  string
	visited map[string]bool
}

// checkLocalFiles refuses a compose file that has compose read anything
// outside root, the stack's own directory, or run a program of its own.
// Symlinks out of root must be gone already. Build paths are checked once
// compose has resolved them (checkBuilds).
func checkLocalFiles(root, composePath string, env map[string]string, dotEnv string) error {
	l := &localFiles{root: root, env: env, dotEnv: dotEnv, visited: map[string]bool{}}
	return l.file(composePath, filepath.Dir(composePath), false)
}

// file checks one compose file. base is what its paths are relative to.
// included files read variables of their own (include.env_file), so theirs
// aren't expanded here.
func (l *localFiles) file(name, base string, included bool) error {
	key := name + "\x00" + base
	if l.visited[key] {
		return nil
	}
	if len(l.visited) >= 500 {
		return fmt.Errorf("the stack includes too many compose files")
	}
	l.visited[key] = true

	f, err := os.Open(name)
	if errors.Is(err, os.ErrNotExist) {
		// Compose says so better
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()

	// The directories a path may be relative to; compose's rules differ
	// between include, extends and the first file, so it must be inside
	// from each
	bases := []string{base}
	if dir := filepath.Dir(name); dir != base {
		bases = append(bases, dir)
	}
	// Compose merges every document in the file
	dec := yaml.NewDecoder(f)
	for {
		var doc map[string]any
		if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return fmt.Errorf("invalid compose file: %w", err)
		}
		if err := l.document(doc, bases, included); err != nil {
			return err
		}
	}
}

func (l *localFiles) document(doc map[string]any, bases []string, included bool) error {
	for _, item := range list(doc["include"]) {
		paths, projectDir := []any{item}, ""
		if m, ok := item.(map[string]any); ok {
			paths = list(m["path"])
			for _, p := range list(m["env_file"]) {
				if _, err := l.paths("include.env_file", p, bases, included); err != nil {
					return err
				}
			}
			if p, ok := m["project_directory"]; ok {
				if _, err := l.paths("include.project_directory", p, bases, included); err != nil {
					return err
				}
				projectDir, _ = p.(string)
			}
		}
		for _, p := range paths {
			files, err := l.paths("include", p, bases, included)
			if err != nil {
				return err
			}
			for i, file := range files {
				dirs := []string{filepath.Dir(file)}
				if projectDir != "" {
					dirs = append(dirs, filepath.Join(bases[i], projectDir))
				}
				// With several paths, the first one's directory is the base
				if first, ok := paths[0].(string); ok {
					dirs = append(dirs, filepath.Dir(filepath.Join(bases[i], first)))
				}
				for _, dir := range dirs {
					if err := l.file(file, dir, true); err != nil {
						return err
					}
				}
			}
		}
	}

	services, ok := doc["services"].(map[string]any)
	if !ok && doc["services"] != nil {
		return fmt.Errorf("invalid compose file: services must be a mapping")
	}
	for name, s := range services {
		svc, ok := s.(map[string]any)
		if !ok {
			if s == nil {
				continue
			}
			return fmt.Errorf("invalid compose file: service %s must be a mapping", name)
		}
		if _, ok := svc["provider"]; ok {
			return fmt.Errorf("service %s has a provider, which compose runs as a program on the Docktrine server; that isn't supported", name)
		}
		for _, key := range []string{"env_file", "label_file"} {
			for _, p := range list(svc[key]) {
				if m, ok := p.(map[string]any); ok {
					p = m["path"]
				}
				if _, err := l.paths(name+"."+key, p, bases, included); err != nil {
					return err
				}
			}
		}
		if ext, ok := svc["extends"].(map[string]any); ok && ext["file"] != nil {
			files, err := l.paths(name+".extends", ext["file"], bases, included)
			if err != nil {
				return err
			}
			for _, file := range files {
				if err := l.file(file, filepath.Dir(file), included); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// paths is the file v names, seen from each base, all inside the stack.
func (l *localFiles) paths(key string, v any, bases []string, included bool) ([]string, error) {
	written, ok := v.(string)
	if !ok || written == "" {
		return nil, fmt.Errorf("invalid compose file: %s must be a path", key)
	}
	p, err := l.expand(written, included)
	if err != nil {
		return nil, fmt.Errorf("%s: %s: %w", key, written, err)
	}
	// What compose fetches from elsewhere names files nobody checked
	if strings.Contains(p, "://") || strings.HasPrefix(p, "git@") || strings.HasPrefix(p, "github.com/") {
		return nil, fmt.Errorf("%s: %s is remote; only files of the stack itself can be used", key, written)
	}
	out := []string{}
	for _, base := range bases {
		file := p
		if !filepath.IsAbs(file) {
			file = filepath.Join(base, p)
		}
		if strings.HasPrefix(p, "~") || !within(l.root, file) {
			return nil, fmt.Errorf("%s: %s is outside the stack's own files, which is all a stack can read on the Docktrine server", key, written)
		}
		out = append(out, file)
	}
	return out, nil
}

// pathVariable is a variable in a path, in the forms expand can tell the
// value of.
var pathVariable = regexp.MustCompile(`\$(?:([A-Za-z_][A-Za-z0-9_]*)|\{([A-Za-z_][A-Za-z0-9_]*)(?:(:?-)([^${}]*))?\})`)

// expand fills in a path's variables as compose will, or fails where it
// can't be sure to agree with compose.
func (l *localFiles) expand(p string, included bool) (string, error) {
	if !strings.Contains(p, "$") {
		return p, nil
	}
	if included {
		return "", fmt.Errorf("paths in included files can't use variables")
	}
	var fail error
	out := pathVariable.ReplaceAllStringFunc(p, func(s string) string {
		m := pathVariable.FindStringSubmatch(s)
		name := m[1] + m[2]
		if slices.Contains(passedOn, name) || strings.HasPrefix(name, "DOCKER_") || strings.HasPrefix(name, "COMPOSE_") {
			fail = fmt.Errorf("paths can't use $%s", name)
			return ""
		}
		value, set := l.env[name]
		switch {
		case set && strings.ContainsAny(value, "'\\$\n"):
			fail = fmt.Errorf("the value of %s can't be used in a path", name)
		case !set && strings.Contains(l.dotEnv, name):
			fail = fmt.Errorf("set %s in Docktrine to use it in a path; the repository's .env isn't enough", name)
		case !set || (value == "" && m[3] == ":-"):
			return m[4]
		}
		return value
	})
	if fail != nil {
		return "", fail
	}
	if strings.Contains(pathVariable.ReplaceAllString(p, ""), "$") || strings.Contains(out, "$") {
		return "", fmt.Errorf("only ${NAME} and ${NAME:-default} can be used in a path")
	}
	return out, nil
}

// checkBuilds refuses builds that read Docktrine's own files: compose sends
// a build's context, Dockerfile and secrets from here. doc is the stack as
// `docker compose config` resolved it, with absolute paths.
func checkBuilds(doc map[string]any, root string) error {
	secrets, _ := doc["secrets"].(map[string]any)
	services, _ := doc["services"].(map[string]any)
	for name, s := range services {
		svc, _ := s.(map[string]any)
		if svc["provider"] != nil {
			return fmt.Errorf("service %s has a provider, which compose runs as a program on the Docktrine server; that isn't supported", name)
		}
		build, _ := svc["build"].(map[string]any)
		if build == nil {
			if svc["build"] != nil {
				return fmt.Errorf("service %s: its build couldn't be read", name)
			}
			continue
		}
		outside := func(what, p string) error {
			return fmt.Errorf("service %s: %s %s is outside the stack's own files, which is all a build can use", name, what, p)
		}
		context, _ := build["context"].(string)
		remote := remoteContext(context)
		if !remote && !within(root, context) {
			return outside("build context", context)
		}
		if file, _ := build["dockerfile"].(string); file != "" {
			switch {
			case remote && (filepath.IsAbs(file) || strings.HasPrefix(path.Clean(file), "..")):
				return outside("Dockerfile", file)
			case !remote && !filepath.IsAbs(file) && !within(root, filepath.Join(context, file)),
				!remote && filepath.IsAbs(file) && !within(root, file):
				return outside("Dockerfile", file)
			}
		}
		extra, _ := build["additional_contexts"].(map[string]any)
		if extra == nil && present(build["additional_contexts"]) {
			return fmt.Errorf("service %s: additional_contexts couldn't be read", name)
		}
		for _, v := range extra {
			c, _ := v.(string)
			if !remoteContext(c) && !strings.HasPrefix(c, "docker-image://") && !strings.HasPrefix(c, "service:") && !within(root, c) {
				return outside("additional context", c)
			}
		}
		for _, key := range []string{"cache_from", "cache_to"} {
			for _, v := range list(build[key]) {
				// Either an image, or type=<kind>,...
				c, _ := v.(string)
				if strings.Contains(c, "=") && !slices.Contains(strings.Split(c, ","), "type=registry") && c != "type=inline" {
					return fmt.Errorf("service %s: %s %s isn't supported; use a registry", name, key, c)
				}
			}
		}
		if present(build["ssh"]) {
			return fmt.Errorf("service %s: build.ssh isn't supported, since it would use Docktrine's own SSH keys", name)
		}
		for _, v := range list(build["secrets"]) {
			source, _ := v.(string)
			if m, ok := v.(map[string]any); ok {
				source, _ = m["source"].(string)
			}
			def, _ := secrets[source].(map[string]any)
			if file, _ := def["file"].(string); file != "" && !within(root, file) {
				return outside("build secret", file)
			}
		}
	}
	return nil
}

func remoteContext(c string) bool {
	return strings.HasPrefix(c, "https://") || strings.HasPrefix(c, "http://")
}

// list is v as a list: compose takes one item or several in many places.
func list(v any) []any {
	switch x := v.(type) {
	case nil:
		return nil
	case []any:
		return x
	}
	return []any{v}
}
