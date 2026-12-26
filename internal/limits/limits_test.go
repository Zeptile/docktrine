package limits

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/container"
	"gopkg.in/yaml.v3"
)

const root = "../.."

// unlimited are the calls in a file that make a container without saying
// what it may do: the HostConfig has to come straight from this package.
func unlimited(t *testing.T, name string, src any) (calls int, bad []token.Position) {
	t.Helper()
	files := token.NewFileSet()
	f, err := parser.ParseFile(files, name, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if fn, ok := call.Fun.(*ast.SelectorExpr); !ok || fn.Sel.Name != "ContainerCreate" {
			return true
		}
		calls++
		if len(call.Args) > 2 {
			if from, ok := call.Args[2].(*ast.CallExpr); ok {
				if fn, ok := from.Fun.(*ast.SelectorExpr); ok {
					if pkg, ok := fn.X.(*ast.Ident); ok && pkg.Name == "limits" {
						return true
					}
				}
			}
		}
		bad = append(bad, files.Position(call.Pos()))
		return true
	})
	return calls, bad
}

func TestEveryContainerStatesItsLimits(t *testing.T) {
	total := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "node_modules" || path != root && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(src), "ContainerCreate") {
			return err
		}
		calls, bad := unlimited(t, path, src)
		total += calls
		for _, at := range bad {
			t.Errorf("%s: makes a container without stating its limits: pass its HostConfig through limits.Helper, Least or Writable, or limits.Elsewhere if something else sets them", at)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if total < 10 {
		t.Errorf("only %d calls found: is this test still looking in the right place?", total)
	}
}

func TestUnlimitedIsFound(t *testing.T) {
	for host, want := range map[string]int{
		"nil":                       1,
		"&container.HostConfig{}":   1,
		"host":                      1,
		"r.hostConfig()":            1,
		"limits.Helper(host)":       0,
		"limits.Least(host, \"X\")": 0,
	} {
		calls, bad := unlimited(t, "x.go", "package x\nfunc f() { cli.ContainerCreate(ctx, config, "+host+", nil, nil, \"\") }")
		if calls != 1 || len(bad) != want {
			t.Errorf("%s: %d calls, %d without limits, want %d", host, calls, len(bad), want)
		}
	}
}

// The installers start containers too.
func TestInstallersStateLimits(t *testing.T) {
	run := regexp.MustCompile(`docker run (?:[^\n]*\\\n)*[^\n]*`)
	for _, name := range []string{"install-node.sh", "install-server.sh"} {
		src, err := os.ReadFile(filepath.Join(root, "scripts", name))
		if err != nil {
			t.Fatal(err)
		}
		found := 0
		for _, line := range strings.SplitAfter(string(src), "\n") {
			if !strings.HasPrefix(strings.TrimSpace(line), "#") && strings.Contains(line, "docker run ") {
				found++
			}
		}
		runs := run.FindAllString(string(src), -1)
		if found == 0 || len(runs) < found {
			t.Errorf("%s: found %d of %d docker run", name, len(runs), found)
		}
		for _, r := range runs {
			if !strings.Contains(r, "--cap-drop ALL") || !strings.Contains(r, "--security-opt no-new-privileges") {
				t.Errorf("%s: without limits: %s", name, r)
			}
		}
	}
}

// Docktrine's own container: the compose file of deploy/ and the one the
// installer writes give it the same.
func TestComposeFilesStateLimits(t *testing.T) {
	installer, err := os.ReadFile(filepath.Join(root, "scripts/install-server.sh"))
	if err != nil {
		t.Fatal(err)
	}
	_, written, _ := strings.Cut(string(installer), "write_compose_base() {\n\tcat <<'EOF'\n")
	written, _, _ = strings.Cut(written, "\nEOF\n")
	deploy, err := os.ReadFile(filepath.Join(root, "deploy/docker-compose.yml"))
	if err != nil {
		t.Fatal(err)
	}
	// SETUID and SETGID are what internal/deploy/apart.go can't do without
	want := []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "KILL", "SETGID", "SETUID"}
	for name, text := range map[string]string{"the installer's": written, "deploy/": string(deploy)} {
		var file struct {
			Services map[string]struct {
				CapDrop     []string `yaml:"cap_drop"`
				CapAdd      []string `yaml:"cap_add"`
				SecurityOpt []string `yaml:"security_opt"`
				Pids        int      `yaml:"pids_limit"`
				Privileged  bool     `yaml:"privileged"`
			} `yaml:"services"`
		}
		if err := yaml.Unmarshal([]byte(text), &file); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(file.Services) != 1 {
			t.Errorf("%s: %d services: check each one's limits here", name, len(file.Services))
		}
		s := file.Services["docktrine"]
		if !slices.Equal(s.CapDrop, []string{"ALL"}) || !slices.Equal(s.CapAdd, want) || s.Pids == 0 || s.Privileged ||
			!slices.ContainsFunc(s.SecurityOpt, isNoNewPrivileges) {
			t.Errorf("%s: %+v", name, s)
		}
	}
}

func TestAre(t *testing.T) {
	if !Are(Least(&container.HostConfig{}, "KILL", "CHOWN"), "CHOWN", "KILL") {
		t.Error("what Least makes doesn't pass")
	}
	named := Least(&container.HostConfig{}, "CAP_KILL")
	if !Are(named, "KILL") {
		t.Error("Docker's own names for capabilities don't pass")
	}
	if Are(Writable(&container.HostConfig{})) || Are(Least(&container.HostConfig{}, "KILL")) || Are(Least(&container.HostConfig{}), "KILL") {
		t.Error("other limits pass")
	}
}
