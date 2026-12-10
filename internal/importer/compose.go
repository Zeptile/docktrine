package importer

import (
	"bytes"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/docker/docker/api/types"
	"gopkg.in/yaml.v3"
)

// composeRewrite is what Docktrine's copy of a stack's compose file needs
// to keep running exactly what runs now.
type composeRewrite struct {
	project string
	// Volumes on the node, by name
	volumes map[string]bool
	// The stack's containers, for where relative directories really are
	containers []types.ContainerJSON
	// Services whose Traefik labels go, since Docktrine routes their
	// hostnames now
	stripTraefik map[string]bool
}

type rewriteResult struct {
	content  string
	changes  []string
	refusals []string
	warnings []string
	// Volumes pinned by their existing names
	pinned []string
}

// rewrite makes Docktrine's copy of a compose file. It never drops a
// volume or a mount: named volumes that exist are pinned as external by
// their exact names, so no deploy can create a fresh one in their place
// and `down -v` can't remove them; directories given relative to
// Portainer's copy of the stack become the absolute paths the containers
// mount now. What can't be carried over safely refuses the stack.
func (r composeRewrite) rewrite(file string) rewriteResult {
	res := rewriteResult{}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(file), &doc); err != nil {
		res.refusals = append(res.refusals, fmt.Sprintf("Its compose file can't be read: %v", err))
		return res
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		res.refusals = append(res.refusals, "Its compose file is empty.")
		return res
	}
	root := doc.Content[0]

	if mapGet(root, "include") != nil {
		res.refusals = append(res.refusals, "Its compose file includes other files, which Docktrine can't read from Portainer.")
	}
	for _, kind := range []string{"configs", "secrets"} {
		defs := mapGet(root, kind)
		if defs == nil || defs.Kind != yaml.MappingNode {
			continue
		}
		for i := 0; i+1 < len(defs.Content); i += 2 {
			if f := mapGet(defs.Content[i+1], "file"); f != nil && !path.IsAbs(f.Value) {
				res.refusals = append(res.refusals, fmt.Sprintf("Its %s %s is read from %s, a file in Portainer's copy of the stack that Docktrine can't read.", strings.TrimSuffix(kind, "s"), defs.Content[i].Value, f.Value))
			}
		}
	}

	services := mapGet(root, "services")
	if services == nil || services.Kind != yaml.MappingNode {
		res.refusals = append(res.refusals, "Its compose file has no services.")
		return res
	}
	for i := 0; i+1 < len(services.Content); i += 2 {
		r.service(services.Content[i].Value, services.Content[i+1], &res)
	}
	r.topVolumes(root, &res)

	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		res.refusals = append(res.refusals, fmt.Sprintf("Its compose file can't be written back: %v", err))
		return res
	}
	res.content = out.String()
	return res
}

func (r composeRewrite) service(name string, svc *yaml.Node, res *rewriteResult) {
	if svc.Kind != yaml.MappingNode {
		return
	}
	if mapGet(svc, "build") != nil {
		res.refusals = append(res.refusals, fmt.Sprintf("The service %s builds its image from files in Portainer's copy of the stack, which Docktrine can't read. Push the image to a registry and use image: instead.", name))
	}
	if mapGet(svc, "extends") != nil {
		res.refusals = append(res.refusals, fmt.Sprintf("The service %s extends another file, which Docktrine can't read from Portainer.", name))
	}

	// env_file: Portainer writes the stack's variables to stack.env, which
	// Docktrine writes to .env; other files aren't there to read
	if ef := mapGet(svc, "env_file"); ef != nil {
		entries := []*yaml.Node{ef}
		if ef.Kind == yaml.SequenceNode {
			entries = ef.Content
		}
		for _, e := range entries {
			p := e
			if e.Kind == yaml.MappingNode {
				p = mapGet(e, "path")
			}
			if p == nil || p.Kind != yaml.ScalarNode {
				continue
			}
			switch path.Clean(p.Value) {
			case "stack.env":
				p.Value = ".env"
				res.changes = append(res.changes, fmt.Sprintf("%s reads its variables from .env, where Docktrine writes them, instead of Portainer's stack.env.", name))
			case ".env":
			default:
				res.refusals = append(res.refusals, fmt.Sprintf("The service %s reads variables from %s, which isn't there to read outside Portainer. Move them into the stack's variables in Portainer, then analyze again.", name, p.Value))
			}
		}
	}

	if vols := mapGet(svc, "volumes"); vols != nil && vols.Kind == yaml.SequenceNode {
		for _, v := range vols.Content {
			r.serviceVolume(name, v, res)
		}
	}

	if r.stripTraefik[name] {
		if labels := mapGet(svc, "labels"); labels != nil {
			removed := 0
			switch labels.Kind {
			case yaml.MappingNode:
				kept := []*yaml.Node{}
				for i := 0; i+1 < len(labels.Content); i += 2 {
					if strings.HasPrefix(labels.Content[i].Value, "traefik.") {
						removed++
						continue
					}
					kept = append(kept, labels.Content[i], labels.Content[i+1])
				}
				labels.Content = kept
			case yaml.SequenceNode:
				kept := []*yaml.Node{}
				for _, l := range labels.Content {
					if strings.HasPrefix(l.Value, "traefik.") {
						removed++
						continue
					}
					kept = append(kept, l)
				}
				labels.Content = kept
			}
			if len(labels.Content) == 0 {
				mapDelete(svc, "labels")
			}
			if removed > 0 {
				res.changes = append(res.changes, fmt.Sprintf("%s's %d Traefik %s are dropped: Docktrine's ingress routes its hostnames now, and reads Traefik labels too.",
					name, removed, plural(removed, "label", "labels")))
			}
		}
	}
}

// relativeSource says whether a short-syntax volume source is a directory
// relative to the stack, which compose resolves against Portainer's copy.
func relativeSource(source string) bool {
	return strings.HasPrefix(source, ".") || strings.HasPrefix(source, "~")
}

func (r composeRewrite) serviceVolume(service string, v *yaml.Node, res *rewriteResult) {
	var source, target *yaml.Node
	switch v.Kind {
	case yaml.ScalarNode:
		parts := strings.Split(v.Value, ":")
		if len(parts) < 2 || !relativeSource(parts[0]) {
			return
		}
		actual, ok := r.mountSource(service, parts[1])
		if !ok {
			res.refusals = append(res.refusals, fmt.Sprintf("The service %s mounts %s, a directory relative to Portainer's copy of the stack, and no running container says where that is on the node.", service, parts[0]))
			return
		}
		was := parts[0]
		parts[0] = actual
		v.Value = strings.Join(parts, ":")
		res.changes = append(res.changes, fmt.Sprintf("%s mounts %s, where %s is on the node, by its full path.", service, actual, was))
		return
	case yaml.MappingNode:
		source, target = mapGet(v, "source"), mapGet(v, "target")
		typ := mapGet(v, "type")
		if typ == nil || typ.Value != "bind" || source == nil || target == nil || !relativeSource(source.Value) {
			return
		}
		actual, ok := r.mountSource(service, target.Value)
		if !ok {
			res.refusals = append(res.refusals, fmt.Sprintf("The service %s mounts %s, a directory relative to Portainer's copy of the stack, and no running container says where that is on the node.", service, source.Value))
			return
		}
		res.changes = append(res.changes, fmt.Sprintf("%s mounts %s, where %s is on the node, by its full path.", service, actual, source.Value))
		source.Value = actual
	}
}

// mountSource is where on the node the service's containers mount target.
func (r composeRewrite) mountSource(service, target string) (string, bool) {
	for _, c := range r.containers {
		if c.Config == nil || c.Config.Labels["com.docker.compose.service"] != service {
			continue
		}
		for _, m := range c.Mounts {
			if m.Type == "bind" && path.Clean(m.Destination) == path.Clean(target) && path.IsAbs(m.Source) {
				return m.Source, true
			}
		}
	}
	return "", false
}

// topVolumes pins each declared volume that exists to its exact name.
func (r composeRewrite) topVolumes(root *yaml.Node, res *rewriteResult) {
	vols := mapGet(root, "volumes")
	if vols == nil || vols.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(vols.Content); i += 2 {
		key := vols.Content[i].Value
		def := vols.Content[i+1]
		name := r.project + "_" + key
		external := false
		if def.Kind == yaml.MappingNode {
			if n := mapGet(def, "name"); n != nil && n.Value != "" {
				name = n.Value
			}
			if e := mapGet(def, "external"); e != nil {
				if e.Kind == yaml.ScalarNode {
					external = e.Value == "true"
				} else if e.Kind == yaml.MappingNode {
					external = true
					if n := mapGet(e, "name"); n != nil && n.Value != "" {
						name = n.Value
					}
				}
				if external && mapGet(def, "name") == nil && e.Kind == yaml.ScalarNode {
					name = key
				}
			}
		}
		if strings.Contains(name, "$") {
			res.warnings = append(res.warnings, fmt.Sprintf("The volume %s is named by a variable (%s), so it isn't pinned; the stack's variables pick it as before.", key, name))
			continue
		}
		if !r.volumes[name] {
			if !external {
				res.warnings = append(res.warnings, fmt.Sprintf("The volume %s (%s) doesn't exist yet; compose creates it on the first deploy.", key, name))
			}
			continue
		}
		res.pinned = append(res.pinned, name)
		if external && def.Kind == yaml.MappingNode && mapGet(def, "name") != nil {
			continue
		}
		vols.Content[i+1] = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
			scalar("name"), scalar(name),
			scalar("external"), {Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"},
		}}
		res.changes = append(res.changes, fmt.Sprintf("The volume %s is pinned to the existing volume %s (external), so it is used as it is and never removed with the stack.", key, name))
	}
	sort.Strings(res.pinned)
}

func scalar(s string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
}

// mapGet finds a key's value in a mapping node.
func mapGet(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func mapDelete(m *yaml.Node, key string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}
