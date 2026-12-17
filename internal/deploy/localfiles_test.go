package deploy

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, data := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestToolEnvironHoldsNoSecrets(t *testing.T) {
	t.Setenv("DOCKTRINE_SECRET_KEY", "topsecret")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "topsecret")
	env := strings.Join(toolEnviron("DOCKER_HOST=x"), "\n")
	if strings.Contains(env, "topsecret") {
		t.Errorf("a secret reaches compose: %s", env)
	}
	if !strings.Contains(env, "PATH=") || !strings.Contains(env, "DOCKER_HOST=x") {
		t.Errorf("missing PATH or the extras: %s", env)
	}
}

func TestDropEscapingLinks(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{"a/b/file": "x", "c": "y"})
	links := map[string]struct {
		target string
		stays  bool
	}{
		"a/up":       {"../c", true},
		"a/b/dir":    {"..", true},
		"dangling":   {"a/nothing", true},
		"root":       {".", true},
		".env":       {"/proc/self/environ", false},
		"a/out":      {"../../x", false},
		"parent":     {"..", false},
		"sneaky":     {"a/b/dir/../../../x", false},
		"a/b/hidden": {"dir/../../../../etc/new", false},
	}
	for name, l := range links {
		if err := os.Symlink(l.target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dropEscapingLinks(root); err != nil {
		t.Fatal(err)
	}
	for name, l := range links {
		if _, err := os.Lstat(filepath.Join(root, name)); (err == nil) != l.stays {
			t.Errorf("%s -> %s: kept %v, want %v", name, l.target, err == nil, l.stays)
		}
	}
}

func TestCheckLocalFiles(t *testing.T) {
	const svc = "services: {a: {image: x, "
	cases := []struct {
		name, compose string
		files         map[string]string
		ok            bool
	}{
		{"nothing", svc + "}}", nil, true},
		{"env_file", svc + "env_file: ./a.env}}", nil, true},
		{"env_file above the compose file", svc + "env_file: [../shared/a.env, {path: b.env, required: false}]}}", nil, true},
		{"env_file absolute", svc + "env_file: /app/data/secret.key}}", nil, false},
		{"env_file long form", svc + "env_file: [{path: /proc/self/environ, required: false}]}}", nil, false},
		{"env_file climbs out", svc + "env_file: ../../config/config.json}}", nil, false},
		{"label_file", svc + "label_file: [/etc/passwd]}}", nil, false},
		{"variable set in Docktrine", svc + "env_file: \"${GOOD}\"}}", nil, true},
		{"variable that leads out", svc + "env_file: \"${BAD}/x\"}}", nil, false},
		{"default", svc + "env_file: \"${UNSET:-.env}\"}}", nil, true},
		{"default that leads out", svc + "env_file: \"${UNSET:-/app/data/x}\"}}", nil, false},
		{"variable from the repository's .env", svc + "env_file: \"${INREPO:-.env}\"}}", nil, false},
		{"unsupported form", svc + "env_file: \"${UNSET:+/app}\"}}", nil, false},
		{"nested", svc + "env_file: \"${UNSET:-${BAD}}\"}}", nil, false},
		{"environment's", svc + "env_file: \"${HOME}/x\"}}", nil, false},
		{"second document", svc + "}}\n---\n" + svc + "env_file: /etc/passwd}}", nil, false},
		{"merged in", "x-a: &a {env_file: /etc/passwd}\nservices: {a: {<<: *a, image: x}}", nil, false},
		{"provider", "services: {a: {provider: {type: ./evil.sh}}}", nil, false},
		{"include", "include: [inc/c.yml]\n" + svc + "}}", map[string]string{"app/inc/c.yml": svc + "env_file: ../x.env}}"}, true},
		{"include outside", "include: [/app/data/c.yml]\n" + svc + "}}", nil, false},
		{"include remote", "include: [\"https://github.com/a/b.git\"]\n" + svc + "}}", nil, false},
		{"include oci", "include: [{path: \"oci://x/y\"}]\n" + svc + "}}", nil, false},
		{"include env_file", "include: [{path: c.yml, env_file: /app/data/x}]\n" + svc + "}}", nil, false},
		{"include project_directory", "include: [{path: c.yml, project_directory: /app}]\n" + svc + "}}", nil, false},
		{"inside an include", "include: [inc/c.yml]\n" + svc + "}}", map[string]string{"app/inc/c.yml": svc + "env_file: /etc/passwd}}"}, false},
		{"include that moves its base", "include: [{path: inc/deep/c.yml, project_directory: .}]\n" + svc + "}}", map[string]string{"app/inc/deep/c.yml": svc + "env_file: ../../x.env}}"}, false},
		{"extends", svc + "extends: {file: ../base.yml, service: a}}}", map[string]string{"base.yml": svc + "}}"}, true},
		{"extends outside", svc + "extends: {file: /app/x.yml, service: a}}}", nil, false},
		{"inside an extends", svc + "extends: {file: ../base.yml, service: a}}}", map[string]string{"base.yml": svc + "env_file: ../x}}"}, false},
		{"extends itself", svc + "extends: {file: compose.yml, service: b}}}", nil, true},
	}
	env := map[string]string{"GOOD": "conf/a.env", "BAD": "/app/data"}
	for _, c := range cases {
		root := t.TempDir()
		write(t, root, map[string]string{"app/compose.yml": c.compose})
		write(t, root, c.files)
		err := checkLocalFiles(root, filepath.Join(root, "app", "compose.yml"), env, "INREPO=/app/data/x")
		if (err == nil) != c.ok {
			t.Errorf("%s: %v, want ok %v", c.name, err, c.ok)
		}
	}
}

func TestCheckBuilds(t *testing.T) {
	cases := []struct {
		name, build string
		ok          bool
	}{
		{"own context", `{"context": "/w/project/app", "dockerfile": "../docker/Dockerfile"}`, true},
		{"remote", `{"context": "https://github.com/a/b.git", "dockerfile": "Dockerfile"}`, true},
		{"Docktrine's data", `{"context": "/app/data"}`, false},
		{"the registry logins", `{"context": "/w/config"}`, false},
		{"Dockerfile", `{"context": "/w/project", "dockerfile": "/app/data/secret.key"}`, false},
		{"Dockerfile above", `{"context": "/w/project", "dockerfile": "../../app/data/secret.key"}`, false},
		{"more contexts", `{"context": "/w/project", "additional_contexts": {"base": "docker-image://alpine", "b": "service:b", "c": "/w/project/c"}}`, true},
		{"context outside", `{"context": "/w/project", "additional_contexts": {"d": "/app/data"}}`, false},
		{"oci layout", `{"context": "/w/project", "additional_contexts": {"d": "oci-layout:///app/data"}}`, false},
		{"local cache", `{"context": "/w/project", "cache_to": ["type=local,dest=/app/data"]}`, false},
		{"registry cache", `{"context": "/w/project", "cache_from": ["type=registry,ref=x/y", "x/y:cache"]}`, true},
		{"ssh keys", `{"context": "/w/project", "ssh": ["default"]}`, false},
		{"secret inside", `{"context": "/w/project", "secrets": [{"source": "in"}]}`, true},
		{"secret outside", `{"context": "/w/project", "secrets": [{"source": "out"}]}`, false},
	}
	for _, c := range cases {
		var doc map[string]any
		if err := json.Unmarshal([]byte(`{"services": {"a": {"build": `+c.build+`}},
			"secrets": {"in": {"file": "/w/project/x"}, "out": {"file": "/app/data/secret.key"}}}`), &doc); err != nil {
			t.Fatal(err)
		}
		if err := checkBuilds(doc, "/w/project"); (err == nil) != c.ok {
			t.Errorf("%s: %v, want ok %v", c.name, err, c.ok)
		}
	}
}

// The node's side of it: the script the helper runs there
func TestNodeLinksScript(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	write(t, root, map[string]string{"data/real": "x"})
	os.Symlink(outside, filepath.Join(root, "data", "abs"))
	os.Symlink("../..", filepath.Join(root, "data", "up"))
	os.Symlink("real", filepath.Join(root, "data", "fine"))
	os.Symlink("/nowhere/at/all", filepath.Join(root, "data", "dangling"))
	for p, want := range map[string]int{
		"data/real": 0, "data/fine": 0, "data/new/deeper": 0, "new": 0,
		"data/abs": 11, "data/abs/x/y": 11, "data/up": 11, "data/dangling": 11, "data/dangling/x": 11,
	} {
		cmd := exec.Command("sh", "-c", nodeLinksScript, root, filepath.Join(root, "data"), filepath.Join(root, p))
		cmd.Run()
		if got := cmd.ProcessState.ExitCode(); got != want {
			t.Errorf("%s: exit %d, want %d", p, got, want)
		}
	}
}

// The stack's .env can't have compose read another
func TestComposeEnvFilesIsOurs(t *testing.T) {
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("docker compose is not installed")
	}
	dir := t.TempDir()
	other := filepath.Join(t.TempDir(), "other.env")
	os.WriteFile(other, []byte("LEAK=topsecret\n"), 0600)
	write(t, dir, map[string]string{
		"compose.yml": "services: {a: {image: \"x:${TAG}${LEAK}\"}}",
		".env":        "TAG=1\nCOMPOSE_ENV_FILES=" + other + "\n",
	})
	doc, err := composeConfig(context.Background(), toolEnviron("COMPOSE_ENV_FILES="+filepath.Join(dir, ".env")),
		[]string{"compose", "--project-name", "x", "--project-directory", dir, "-f", filepath.Join(dir, "compose.yml")})
	if err != nil {
		t.Fatal(err)
	}
	if image := doc["services"].(map[string]any)["a"].(map[string]any)["image"]; image != "x:1" {
		t.Errorf("image %v, want x:1", image)
	}
}

// Real compose files, through compose itself, so a change in how it writes
// its resolved output can't quietly empty the checks
func TestHostAccessOfComposeFiles(t *testing.T) {
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("docker compose is not installed")
	}
	mine := func(name string) bool { return strings.HasPrefix(name, "x_") || name == Network }
	for _, c := range []struct{ name, compose, want string }{
		{"plain", "services: {a: {image: x, volumes: [\"data:/data\"], ports: [\"8080:80\"], healthcheck: {test: [CMD, \"true\"]}, deploy: {resources: {limits: {memory: 64m}}}}}\nvolumes: {data: {}}", ""},
		{"own file", "services: {a: {image: x, volumes: [\"./conf:/conf:ro\"]}}", ""},
		{"build", "services: {a: {build: {context: ., args: {A: b}}}}", ""},
		{"shared network", "services: {a: {image: x, networks: [docktrine]}}\nnetworks: {docktrine: {external: true}}", ""},
		{"volume options", "services: {a: {image: x, volumes: [\"data:/h\"]}}\nvolumes: {data: {driver_opts: {type: none, o: bind, device: /}}}", "driver_opts"},
		{"host path", "services: {a: {image: x, volumes: [\"/:/h\"]}}", "mounts the node's /"},
		{"hook", "services: {a: {image: x, post_start: [{command: [id], privileged: true}]}}", "privileged post_start"},
		{"another's network", "services: {a: {image: x, networks: [o]}}\nnetworks: {o: {external: true, name: gitea_default}}", "gitea_default"},
		{"network mode", "services: {a: {image: x, network_mode: gitea_default}}", "gitea_default"},
	} {
		dir := t.TempDir()
		write(t, dir, map[string]string{"compose.yml": c.compose, ".env": ""})
		doc, err := composeConfig(context.Background(), toolEnviron(),
			[]string{"compose", "--project-name", "x", "--project-directory", dir, "-f", filepath.Join(dir, "compose.yml")})
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		got := strings.Join(composeHostAccess(doc, dir, owned{volume: mine, network: mine}), "; ")
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if err := checkBuilds(doc, dir); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
