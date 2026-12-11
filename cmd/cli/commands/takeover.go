package commands

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Zeptile/docktrine/internal/importer"
	"github.com/Zeptile/docktrine/internal/manifest"
	"gopkg.in/yaml.v3"
)

// takeoverCompose is the file `docktrine init` writes for an imported
// stack, so a compose file the repo already has stays as it is.
const takeoverCompose = "docktrine.compose.yml"

// adoptedEnv is an environment imported from Portainer, as the server
// lists it, with what it runs now.
type adoptedEnv struct {
	App, Env, Node, Source string
	Spec                   *manifest.Spec
}

// findAdopted finds the imported environment of app; from ("app/env")
// picks one by name instead. It returns nil when there is none.
func findAdopted(app, from string) (*adoptedEnv, error) {
	var apps []struct {
		Environment struct {
			App       string `json:"app"`
			Name      string `json:"name"`
			Server    string `json:"server"`
			IsPreview bool   `json:"is_preview"`
			Adoption  *struct {
				Source string `json:"source"`
				Kind   string `json:"kind"`
			} `json:"adoption"`
		} `json:"environment"`
		LatestDeployment *struct {
			Spec *manifest.Spec `json:"spec"`
		} `json:"latest_deployment"`
	}
	if err := apiJSON("GET", "/apps", nil, &apps); err != nil {
		return nil, err
	}
	wantEnv := ""
	if from != "" {
		app, wantEnv, _ = strings.Cut(from, "/")
	}
	var found []*adoptedEnv
	for _, a := range apps {
		e := a.Environment
		if e.App != app || e.IsPreview || (wantEnv != "" && e.Name != wantEnv) {
			continue
		}
		if from == "" && e.Adoption == nil {
			continue
		}
		if a.LatestDeployment == nil || a.LatestDeployment.Spec == nil {
			continue
		}
		source := "an environment Docktrine runs"
		if e.Adoption != nil {
			source = e.Adoption.Source
		}
		found = append(found, &adoptedEnv{App: e.App, Env: e.Name, Node: e.Server, Source: source, Spec: a.LatestDeployment.Spec})
	}
	switch {
	case len(found) == 0 && from != "":
		return nil, fmt.Errorf("no environment %s on the server", from)
	case len(found) == 0:
		return nil, nil
	case len(found) > 1:
		names := []string{}
		for _, f := range found {
			names = append(names, f.App+"/"+f.Env)
		}
		return nil, fmt.Errorf("%s has several imported environments (%s); pick one with --from", app, strings.Join(names, ", "))
	}
	if found[0].Spec.Compose == "" {
		return nil, fmt.Errorf("%s/%s runs a single image, not a compose stack; init can only take over stacks for now", found[0].App, found[0].Env)
	}
	return found[0], nil
}

// takeover is an imported stack's compose file made into one this repo
// deploys: images it can build come from the repo, and inline secrets
// move to Docktrine's secrets.
type takeover struct {
	Compose []byte
	// Built maps services to the build context now used
	Built map[string]string
	// Kept lists services still pulling their image, and why
	Kept []string
	// Secrets are values taken out of the compose file, by variable
	Secrets map[string]string
	// Inline lists the variables left in the file as written, per service
	Inline map[string][]string
	Notes  []string
}

// buildFinder says how the repo builds a service's image, if it does: a
// build section to use, and how it was found.
type buildFinder func(service, image string) (*yaml.Node, string)

// planTakeover rewrites compose, as an imported stack ran it, to build
// what the repo can and to read likely secrets from ${VAR}.
func planTakeover(compose []byte, find buildFinder) (*takeover, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(compose, &doc); err != nil {
		return nil, fmt.Errorf("reading the imported compose file: %w", err)
	}
	if len(doc.Content) == 0 {
		return nil, fmt.Errorf("the imported compose file is empty")
	}
	services := mapValueNode(doc.Content[0], "services")
	if services == nil || services.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("the imported compose file has no services")
	}

	t := &takeover{Built: map[string]string{}, Secrets: map[string]string{}, Inline: map[string][]string{}}
	for i := 0; i+1 < len(services.Content); i += 2 {
		name, def := services.Content[i].Value, services.Content[i+1]
		if def.Kind != yaml.MappingNode {
			continue
		}
		image := ""
		if n := mapValueNode(def, "image"); n != nil {
			image = n.Value
		}
		if mapValueNode(def, "build") == nil {
			if build, how := find(name, image); build != nil {
				replaceImage(def, build)
				t.Built[name] = how
			} else if image != "" {
				t.Kept = append(t.Kept, fmt.Sprintf("%s keeps pulling %s%s", name, image, privateNote(image)))
			}
		}
		t.moveSecrets(name, mapValueNode(def, "environment"))
	}

	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	t.Compose = out.Bytes()
	return t, nil
}

// moveSecrets replaces the inline values of likely secrets with ${VAR}.
func (t *takeover) moveSecrets(service string, env *yaml.Node) {
	if env == nil {
		return
	}
	take := func(key, value string) (string, bool) {
		if value == "" || strings.Contains(value, "${") {
			return "", false
		}
		if !importer.LooksSecret(key, value) {
			t.Inline[service] = append(t.Inline[service], key)
			return "", false
		}
		// $$ is compose's escape for a literal $
		value = strings.ReplaceAll(value, "$$", "$")
		if prev, ok := t.Secrets[key]; ok && prev != value {
			t.Notes = append(t.Notes, fmt.Sprintf("%s differs between services; left inline in %s", key, service))
			t.Inline[service] = append(t.Inline[service], key)
			return "", false
		}
		t.Secrets[key] = value
		return "${" + key + "}", true
	}
	switch env.Kind {
	case yaml.SequenceNode:
		for _, item := range env.Content {
			key, value, ok := strings.Cut(item.Value, "=")
			if !ok {
				continue
			}
			if ref, moved := take(key, value); moved {
				item.Value = key + "=" + ref
				item.Style = 0
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(env.Content); i += 2 {
			if ref, moved := take(env.Content[i].Value, env.Content[i+1].Value); moved {
				env.Content[i+1].Value = ref
				env.Content[i+1].Style = 0
				env.Content[i+1].Tag = "!!str"
			}
		}
	}
}

// privateNote warns when an image comes from a registry only the old
// setup could reach, such as one on the node's own loopback.
func privateNote(image string) string {
	host, _, ok := strings.Cut(image, "/")
	if !ok || !(strings.ContainsAny(host, ".:") || host == "localhost") {
		return ""
	}
	if strings.HasPrefix(host, "127.") || strings.HasPrefix(host, "localhost") {
		return " (a registry on the node itself: add a build section, or push the image to Docktrine's registry, before it's gone)"
	}
	return ""
}

// repoBuilds finds how this repo builds a service: a compose file here
// with a build section for it, a directory named after the service or the
// end of its image name with a Dockerfile, or ./Dockerfile when the stack
// has a single service built from the repo.
func repoBuilds(single bool) buildFinder {
	composeBuilds := map[string]*yaml.Node{}
	for _, candidate := range []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"} {
		data, err := os.ReadFile(candidate)
		if err != nil {
			continue
		}
		var doc yaml.Node
		if yaml.Unmarshal(data, &doc) != nil || len(doc.Content) == 0 {
			break
		}
		if services := mapValueNode(doc.Content[0], "services"); services != nil {
			for i := 0; i+1 < len(services.Content); i += 2 {
				if b := mapValueNode(services.Content[i+1], "build"); b != nil {
					composeBuilds[services.Content[i].Value] = b
				}
			}
		}
		break
	}

	return func(service, image string) (*yaml.Node, string) {
		if b, ok := composeBuilds[service]; ok {
			return b, "the build section in this repo's compose file"
		}
		// Official images (postgres:17) are never this repo's
		if image != "" && !strings.Contains(image, "/") {
			return nil, ""
		}
		for _, dir := range dirCandidates(service, image) {
			if _, err := os.Stat(filepath.Join(dir, "Dockerfile")); err == nil {
				return &yaml.Node{Kind: yaml.ScalarNode, Value: "./" + dir}, "./" + dir + "/Dockerfile"
			}
		}
		if single {
			if _, err := os.Stat("Dockerfile"); err == nil {
				return &yaml.Node{Kind: yaml.ScalarNode, Value: "."}, "./Dockerfile"
			}
		}
		return nil, ""
	}
}

// dirCandidates are directories that may hold a service's Dockerfile: the
// service name, then the image name and its dash-separated endings
// (gym-track-backend, track-backend, backend).
func dirCandidates(service, image string) []string {
	out := []string{service}
	if image != "" {
		name := image
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
		name, _, _ = strings.Cut(name, "@")
		name, _, _ = strings.Cut(name, ":")
		for name != "" {
			if name != service {
				out = append(out, name)
			}
			_, rest, ok := strings.Cut(name, "-")
			if !ok {
				break
			}
			name = rest
		}
	}
	return out
}

func mapValueNode(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

// replaceImage puts the build section where image was, so the file reads
// the same; the build makes the image, so image goes.
func replaceImage(n *yaml.Node, build *yaml.Node) {
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == "image" {
			n.Content[i].Value = "build"
			n.Content[i+1] = build
			return
		}
	}
	n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "build"}, build)
}

// takeoverManifest is the docktrine.yaml for an imported environment: the
// same node, hostnames, variables and secrets, plus those moved out.
func takeoverManifest(a *adoptedEnv, secrets []string) string {
	s := a.Spec
	var b strings.Builder
	fmt.Fprintf(&b, "# Takes over %s/%s, imported from %s.\n", a.App, a.Env, a.Source)
	fmt.Fprintf(&b, "# %s is the stack as it ran, with images built from this repo.\n", takeoverCompose)
	fmt.Fprintf(&b, "app: %s\ncompose: %s\n", a.App, takeoverCompose)
	if s.Expose != nil && s.Expose.Service != "" {
		fmt.Fprintf(&b, "expose:\n  service: %s\n  port: %d\n", s.Expose.Service, s.Expose.Port)
	}
	fmt.Fprintf(&b, "\nenvironments:\n  %s:\n    node: %s\n", a.Env, a.Node)
	if len(s.Hostnames) > 0 {
		fmt.Fprintf(&b, "    hostnames: [%s]\n", strings.Join(s.Hostnames, ", "))
	}
	if len(s.Publish) > 0 {
		fmt.Fprintf(&b, "    publish: [%s]\n", strings.Join(quoteAll(s.Publish), ", "))
	}
	if len(s.Env) > 0 {
		b.WriteString("    env:\n")
		keys := make([]string, 0, len(s.Env))
		for k := range s.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v, _ := yaml.Marshal(s.Env[k])
			fmt.Fprintf(&b, "      %s: %s", k, v)
		}
	}
	backup := manifest.Backup{Before: manifest.BackupBeforeUpgrade}
	if s.Backup != nil {
		backup.Keep = s.Backup.Keep
		if s.Backup.Before != "" && s.Backup.Before != manifest.BackupBeforeSetup {
			backup.Before = s.Backup.Before
		}
	}
	if backup.Before == manifest.BackupBeforeUpgrade {
		b.WriteString("    # Backs up the volumes first whenever the images change, starting with\n    # the first deploy, which replaces what was imported\n")
	}
	fmt.Fprintf(&b, "    backup:\n      before: %s\n", backup.Before)
	if backup.Keep > 0 {
		fmt.Fprintf(&b, "      keep: %d\n", backup.Keep)
	}
	all := append(append([]string{}, s.Secrets...), secrets...)
	sort.Strings(all)
	all = dedupe(all)
	if len(all) > 0 {
		fmt.Fprintf(&b, "    secrets: [%s]\n", strings.Join(all, ", "))
	}
	return b.String()
}

func quoteAll(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = fmt.Sprintf("%q", s)
	}
	return out
}

func dedupe(sorted []string) []string {
	out := sorted[:0]
	for i, s := range sorted {
		if i == 0 || s != sorted[i-1] {
			out = append(out, s)
		}
	}
	return out
}

// runTakeover writes the manifest and compose file that take over an
// imported environment, and stores the secrets moved out of the file.
func runTakeover(a *adoptedEnv, yes bool) error {
	if _, err := os.Stat(takeoverCompose); err == nil {
		return fmt.Errorf("%s already exists", takeoverCompose)
	}
	services, err := manifest.ParseCompose([]byte(a.Spec.Compose), ".")
	if err != nil {
		return err
	}
	t, err := planTakeover([]byte(a.Spec.Compose), repoBuilds(len(services) == 1))
	if err != nil {
		return err
	}
	names := make([]string, 0, len(t.Secrets))
	for k := range t.Secrets {
		names = append(names, k)
	}
	sort.Strings(names)

	if err := os.WriteFile(takeoverCompose, t.Compose, 0644); err != nil {
		return err
	}
	if err := os.WriteFile(manifestFile, []byte(takeoverManifest(a, names)), 0644); err != nil {
		return err
	}

	fmt.Printf("%s/%s was imported from %s.\n", a.App, a.Env, a.Source)
	fmt.Printf("Created %s and %s to take it over:\n", manifestFile, takeoverCompose)
	built := make([]string, 0, len(t.Built))
	for s := range t.Built {
		built = append(built, s)
	}
	sort.Strings(built)
	for _, s := range built {
		fmt.Printf("  - %s builds from %s, pushed to Docktrine's registry\n", s, t.Built[s])
	}
	for _, k := range t.Kept {
		fmt.Printf("  - %s\n", k)
	}
	fmt.Printf("  - same node (%s), compose project, volumes and ports, so the data stays put\n", a.Node)
	for _, n := range t.Notes {
		fmt.Printf("  - %s\n", n)
	}
	fmt.Println("  - backs up the volumes before the first deploy replaces what runs")

	if len(names) > 0 {
		fmt.Printf("  - %s moved out of the compose file into secrets\n", strings.Join(names, ", "))
		prompt := fmt.Sprintf("\nStore those %d secrets on %s/%s now, with the values it runs with?", len(names), a.App, a.Env)
		if yes || confirm(prompt) {
			if err := apiJSON("PUT", envPath(a.App, a.Env)+"/secrets", map[string]any{"values": t.Secrets}, nil); err != nil {
				return fmt.Errorf("storing secrets: %w", err)
			}
			fmt.Println("Stored. Its old deployments still show the values: rotate any that matter.")
		} else {
			fmt.Printf("Not stored; set them before deploying: docktrine secrets set %s %s=...\n", a.Env, names[0])
		}
	}
	if len(t.Inline) > 0 {
		fmt.Printf("\nThese values stay in %s as written, in plain text. None looked secret by\nname, but check before committing it; move any secret ones to ${VAR} and secrets:\n", takeoverCompose)
		inline := make([]string, 0, len(t.Inline))
		for s := range t.Inline {
			inline = append(inline, s)
		}
		sort.Strings(inline)
		for _, s := range inline {
			fmt.Printf("  %s: %s\n", s, strings.Join(t.Inline[s], ", "))
		}
	}
	fmt.Printf("\nCheck it over, then run: docktrine deploy %s\n", a.Env)
	return nil
}
