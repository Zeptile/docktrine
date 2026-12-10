package handlers

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
	"gopkg.in/yaml.v3"
)

// Hidden stands in for a value the reader may not see.
const Hidden = "••••••"

// A spec's plain environment values, and those written into its compose
// file, are often secrets in all but name (an imported stack keeps them
// inline). Only those who may deploy the environment, and so could read
// them from inside it anyway, see them; everyone else sees the names.
func canSeeValues(p *middleware.Principal, r access.Resource) bool {
	return p.Can(access.AppsDeploy, r)
}

// redactSpec returns a copy of spec without its environment values.
func redactSpec(spec *manifest.Spec) *manifest.Spec {
	if spec == nil {
		return nil
	}
	data, err := json.Marshal(spec)
	if err != nil {
		return &manifest.Spec{App: spec.App, Environment: spec.Environment, Node: spec.Node}
	}
	var out manifest.Spec
	if err := json.Unmarshal(data, &out); err != nil {
		return &manifest.Spec{App: spec.App, Environment: spec.Environment, Node: spec.Node}
	}
	for k := range out.Env {
		out.Env[k] = Hidden
	}
	if out.Compose != "" {
		out.Compose = redactCompose(out.Compose)
	}
	return &out
}

// redactCompose hides each service's environment values and the inline
// content of configs and secrets. A file that doesn't parse is hidden
// whole.
func redactCompose(compose string) string {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(compose), &doc); err != nil || len(doc.Content) == 0 {
		return "# Hidden: only those who can deploy this environment see its compose file\n"
	}
	root := doc.Content[0]
	if services := mapValue(root, "services"); services != nil && services.Kind == yaml.MappingNode {
		for i := 1; i < len(services.Content); i += 2 {
			hideEnvironment(mapValue(services.Content[i], "environment"))
		}
	}
	for _, section := range []string{"configs", "secrets"} {
		entries := mapValue(root, section)
		if entries == nil || entries.Kind != yaml.MappingNode {
			continue
		}
		for i := 1; i < len(entries.Content); i += 2 {
			if content := mapValue(entries.Content[i], "content"); content != nil {
				content.Value, content.Style, content.Kind, content.Tag = Hidden, 0, yaml.ScalarNode, "!!str"
				content.Content = nil
			}
		}
	}
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return "# Hidden: only those who can deploy this environment see its compose file\n"
	}
	return b.String()
}

func hideEnvironment(env *yaml.Node) {
	if env == nil {
		return
	}
	switch env.Kind {
	case yaml.MappingNode:
		for i := 1; i < len(env.Content); i += 2 {
			v := env.Content[i]
			v.Kind, v.Tag, v.Style, v.Value, v.Content = yaml.ScalarNode, "!!str", 0, Hidden, nil
		}
	case yaml.SequenceNode:
		for _, item := range env.Content {
			if name, _, ok := strings.Cut(item.Value, "="); ok {
				item.Value, item.Style = name+"="+Hidden, 0
			}
		}
	}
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

// forReader returns the deployment as the principal may see it.
func forReader(p *middleware.Principal, r access.Resource, d database.Deployment) database.Deployment {
	if !canSeeValues(p, r) {
		d.Spec = redactSpec(d.Spec)
	}
	return d
}
