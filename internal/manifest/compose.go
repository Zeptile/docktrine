package manifest

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// ComposeBuild is a compose service with a build section, which
// `docktrine deploy` builds and pushes before the node runs the stack.
type ComposeBuild struct {
	Service    string
	Context    string // relative to the manifest
	Dockerfile string // relative to Context
	Target     string
	Args       map[string]string
}

// ComposeService is what `docktrine init` needs to know about a service.
type ComposeService struct {
	Name  string
	Image string
	Build *ComposeBuild
	// Container ports from ports: and expose:, in file order
	Ports []int
}

func composeServices(data []byte) (*yaml.Node, *yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, nil, fmt.Errorf("reading compose file: %w", err)
	}
	if len(doc.Content) == 0 {
		return &doc, nil, nil
	}
	return &doc, mapValue(doc.Content[0], "services"), nil
}

func mapValue(n *yaml.Node, key string) *yaml.Node {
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

// ParseCompose lists a compose file's services in file order. dir is the
// compose file's directory relative to the manifest, so build contexts come
// out relative to the manifest too.
func ParseCompose(data []byte, dir string) ([]ComposeService, error) {
	_, services, err := composeServices(data)
	if err != nil || services == nil {
		return nil, err
	}
	var out []ComposeService
	for i := 0; i+1 < len(services.Content); i += 2 {
		name, def := services.Content[i].Value, services.Content[i+1]
		s := ComposeService{Name: name}
		if img := mapValue(def, "image"); img != nil {
			s.Image = img.Value
		}
		if b := mapValue(def, "build"); b != nil {
			build, err := parseBuild(name, b, dir)
			if err != nil {
				return nil, err
			}
			s.Build = build
		}
		s.Ports = servicePorts(def)
		out = append(out, s)
	}
	return out, nil
}

func parseBuild(service string, b *yaml.Node, dir string) (*ComposeBuild, error) {
	build := &ComposeBuild{Service: service, Context: ".", Dockerfile: "Dockerfile"}
	switch b.Kind {
	case yaml.ScalarNode:
		build.Context = b.Value
	case yaml.MappingNode:
		for i := 0; i+1 < len(b.Content); i += 2 {
			k, v := b.Content[i].Value, b.Content[i+1]
			switch k {
			case "context":
				build.Context = v.Value
			case "dockerfile":
				build.Dockerfile = v.Value
			case "target":
				build.Target = v.Value
			case "args":
				build.Args = map[string]string{}
				if v.Kind == yaml.MappingNode {
					for j := 0; j+1 < len(v.Content); j += 2 {
						build.Args[v.Content[j].Value] = v.Content[j+1].Value
					}
				} else {
					for _, item := range v.Content {
						key, val, _ := strings.Cut(item.Value, "=")
						build.Args[key] = val
					}
				}
			}
		}
	default:
		return nil, fmt.Errorf("compose service %s: build must be a path or a mapping", service)
	}
	if strings.Contains(build.Context, "://") || strings.HasPrefix(build.Context, "git@") {
		return nil, fmt.Errorf("compose service %s: building from a remote context isn't supported", service)
	}
	if !filepath.IsAbs(build.Context) {
		build.Context = filepath.Join(dir, build.Context)
	}
	return build, nil
}

var portRe = regexp.MustCompile(`(\d+)(?:-\d+)?(?:/\w+)?$`)

func servicePorts(def *yaml.Node) []int {
	var ports []int
	for _, key := range []string{"ports", "expose"} {
		list := mapValue(def, key)
		if list == nil {
			continue
		}
		for _, item := range list.Content {
			value := item.Value
			if item.Kind == yaml.MappingNode { // long syntax
				if t := mapValue(item, "target"); t != nil {
					value = t.Value
				}
			}
			if m := portRe.FindStringSubmatch(value); m != nil {
				if p, err := strconv.Atoi(m[1]); err == nil {
					ports = append(ports, p)
				}
			}
		}
	}
	return ports
}

// ComposeWithImages returns the compose file with each service in images
// set to run that image instead of building: its build section is dropped.
func ComposeWithImages(data []byte, images map[string]string) ([]byte, error) {
	doc, services, err := composeServices(data)
	if err != nil {
		return nil, err
	}
	if services == nil {
		return data, nil
	}
	for i := 0; i+1 < len(services.Content); i += 2 {
		image, ok := images[services.Content[i].Value]
		def := services.Content[i+1]
		if !ok || def.Kind != yaml.MappingNode {
			continue
		}
		var content []*yaml.Node
		replaced := false
		for j := 0; j+1 < len(def.Content); j += 2 {
			switch def.Content[j].Value {
			case "build":
				continue
			case "image":
				def.Content[j+1] = &yaml.Node{Kind: yaml.ScalarNode, Value: image}
				replaced = true
			}
			content = append(content, def.Content[j], def.Content[j+1])
		}
		if !replaced {
			content = append([]*yaml.Node{
				{Kind: yaml.ScalarNode, Value: "image"},
				{Kind: yaml.ScalarNode, Value: image},
			}, content...)
		}
		def.Content = content
	}
	return yaml.Marshal(doc)
}

var varRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::?-([^}]*))?\}`)

// ComposeImages lists the images a compose file runs, short (without a
// registry host), sorted, with ${VAR} filled in from env. It labels
// compose deployments in history.
func ComposeImages(compose string, env map[string]string) []string {
	services, err := ParseCompose([]byte(compose), ".")
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var images []string
	for _, s := range services {
		if s.Image == "" {
			continue
		}
		image := varRe.ReplaceAllStringFunc(s.Image, func(v string) string {
			m := varRe.FindStringSubmatch(v)
			if val, ok := env[m[1]]; ok && val != "" {
				return val
			}
			return m[2]
		})
		if first, rest, ok := strings.Cut(image, "/"); ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
			image = rest
		}
		if !seen[image] {
			seen[image] = true
			images = append(images, image)
		}
	}
	sort.Strings(images)
	return images
}

// ComposeVariables lists the ${VAR}s a compose file uses without a
// default, sorted: values Docktrine has to supply, as env or secrets.
func ComposeVariables(compose string) []string {
	seen := map[string]bool{}
	var vars []string
	for _, m := range varRe.FindAllStringSubmatch(compose, -1) {
		if strings.Contains(m[0], "-") || seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		vars = append(vars, m[1])
	}
	sort.Strings(vars)
	return vars
}
