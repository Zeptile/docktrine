package npmmove

import (
	"errors"
	"fmt"
	"net"
	"reflect"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Compose files belong to whoever wrote them, so edits change only the
// lines they need, and anything unusual is refused rather than guessed at.
// The result is parsed again and compared with the original.

type doc struct {
	lines []string
	root  *yaml.Node
}

func parse(src []byte) (*doc, error) {
	var n yaml.Node
	if err := yaml.Unmarshal(src, &n); err != nil {
		return nil, fmt.Errorf("the compose file doesn't parse: %w", err)
	}
	if n.Kind != yaml.DocumentNode || len(n.Content) != 1 || n.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("the compose file isn't a mapping")
	}
	if strings.Contains(string(src), "\r") {
		return nil, errors.New("the compose file has Windows line endings")
	}
	return &doc{lines: strings.Split(strings.TrimRight(string(src), "\n"), "\n"), root: n.Content[0]}, nil
}

func (d *doc) bytes() []byte { return []byte(strings.Join(d.lines, "\n") + "\n") }

func get(m *yaml.Node, key string) (k, v *yaml.Node) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i], m.Content[i+1]
		}
	}
	return nil, nil
}

func lastLine(n *yaml.Node) int {
	max := n.Line
	for _, c := range n.Content {
		if l := lastLine(c); l > max {
			max = l
		}
	}
	return max
}

// insert puts lines after line number n (1 is the first).
func (d *doc) insert(n int, lines ...string) {
	d.lines = slices.Insert(d.lines, n, lines...)
}

// replaceScalar writes a scalar anew where it stands, keeping what's
// around it, such as a comment.
func (d *doc) replaceScalar(n *yaml.Node, old, new string) error {
	line := d.lines[n.Line-1]
	if n.Column-1 > len(line) || n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 || n.Anchor != "" {
		return fmt.Errorf("line %d is written in a way this can't edit", n.Line)
	}
	head, tail := line[:n.Column-1], line[n.Column-1:]
	for _, q := range []string{`"` + old + `"`, `'` + old + `'`, old} {
		if strings.HasPrefix(tail, q) {
			d.lines[n.Line-1] = head + new + tail[len(q):]
			return nil
		}
	}
	return fmt.Errorf("line %d is written in a way this can't edit", n.Line)
}

// shortPort splits [ip:]host:container[/proto].
func shortPort(v string) (ip, host, container, proto string) {
	proto = "tcp"
	if i := strings.LastIndex(v, "/"); i >= 0 {
		v, proto = v[:i], v[i+1:]
	}
	i := strings.LastIndex(v, ":")
	if i < 0 {
		return "", "", v, proto
	}
	container, v = v[i+1:], v[:i]
	if i = strings.LastIndex(v, ":"); i >= 0 {
		return v[:i], v[i+1:], container, proto
	}
	return "", v, container, proto
}

// EditNPMPorts publishes the service's ports 80 and 443 at other
// addresses ([ip:]port), leaving every other port alone.
func EditNPMPorts(src []byte, service, http, https string) ([]byte, error) {
	d, err := parse(src)
	if err != nil {
		return nil, err
	}
	_, services := get(d.root, "services")
	_, svc := get(services, service)
	if svc == nil {
		return nil, fmt.Errorf("the compose file has no service %s", service)
	}
	if _, v := get(svc, "network_mode"); v != nil {
		return nil, errors.New("NPM uses network_mode, so it has no ports to move")
	}
	_, ports := get(svc, "ports")
	if ports == nil || ports.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("service %s has no list of ports of its own in this file", service)
	}
	want := map[string]string{"80": http, "443": https}
	done := map[string]bool{}
	type change struct {
		line int
		do   func() error
	}
	var changes []change
	for _, p := range ports.Content {
		switch p.Kind {
		case yaml.ScalarNode:
			_, _, container, proto := shortPort(p.Value)
			if strings.ContainsAny(container, "$-{}") {
				return nil, fmt.Errorf("port %q is a range or a variable", p.Value)
			}
			to, ok := want[container]
			if !ok || proto != "tcp" {
				continue
			}
			if done[container] {
				// A second one, such as [::]:80:80 for IPv6
				if ports.Style&yaml.FlowStyle != 0 {
					return nil, fmt.Errorf("port %s is published twice", container)
				}
				changes = append(changes, change{p.Line, func() error {
					d.lines = slices.Delete(d.lines, p.Line-1, p.Line)
					return nil
				}})
				continue
			}
			done[container] = true
			changes = append(changes, change{p.Line, func() error {
				return d.replaceScalar(p, p.Value, `"`+to+":"+container+`"`)
			}})
		case yaml.MappingNode:
			_, target := get(p, "target")
			_, proto := get(p, "protocol")
			if target == nil || strings.Contains(target.Value, "$") {
				return nil, fmt.Errorf("the port on line %d has no plain target", p.Line)
			}
			to, ok := want[target.Value]
			if !ok || (proto != nil && proto.Value != "tcp") {
				continue
			}
			published, pub := get(p, "published")
			if done[target.Value] || pub == nil || p.Style&yaml.FlowStyle != 0 {
				return nil, fmt.Errorf("the port on line %d is written in a way this can't edit", p.Line)
			}
			done[target.Value] = true
			ip, port := "0.0.0.0", to
			if i := strings.LastIndex(to, ":"); i >= 0 {
				ip, port = to[:i], to[i+1:]
			}
			_, hostIP := get(p, "host_ip")
			changes = append(changes, change{pub.Line, func() error {
				if err := d.replaceScalar(pub, pub.Value, `"`+port+`"`); err != nil {
					return err
				}
				if hostIP != nil {
					return d.replaceScalar(hostIP, hostIP.Value, `"`+ip+`"`)
				}
				if ip != "0.0.0.0" {
					d.insert(pub.Line, strings.Repeat(" ", published.Column-1)+`host_ip: "`+ip+`"`)
				}
				return nil
			}})
		default:
			return nil, fmt.Errorf("the ports on line %d come from somewhere else in the file", p.Line)
		}
	}
	for port := range want {
		if !done[port] {
			return nil, fmt.Errorf("service %s doesn't publish port %s in this file", service, port)
		}
	}
	// From the bottom, so line numbers above stay right
	slices.SortStableFunc(changes, func(a, b change) int { return b.line - a.line })
	for _, c := range changes {
		if err := c.do(); err != nil {
			return nil, err
		}
	}
	out := d.bytes()
	return out, onlyChanged(src, out, func(m map[string]any) {
		if s, ok := dig(m, "services", service); ok {
			delete(s, "ports")
		}
	})
}

// AddMounts gives Docktrine's service what the load balancer needs: the
// Docker socket (when socket is set), the admin volume, and
// host.docker.internal. What's there already stays; adding twice is fine.
func AddMounts(src []byte, socket bool) ([]byte, error) {
	d, err := parse(src)
	if err != nil {
		return nil, err
	}
	_, services := get(d.root, "services")
	if services == nil || services.Kind != yaml.MappingNode {
		return nil, errors.New("the compose file has no services")
	}
	var name string
	var key, svc *yaml.Node
	for i := 0; i+1 < len(services.Content); i += 2 {
		k, v := services.Content[i], services.Content[i+1]
		_, cn := get(v, "container_name")
		if (cn != nil && cn.Value == "docktrine") || (svc == nil && k.Value == "docktrine") {
			name, key, svc = k.Value, k, v
		}
	}
	if svc == nil || svc.Kind != yaml.MappingNode || svc.Style&yaml.FlowStyle != 0 || len(svc.Content) == 0 {
		return nil, errors.New("the compose file has no docktrine service this can edit")
	}

	type block struct {
		after int
		lines []string
	}
	var blocks []block
	indent := strings.Repeat(" ", svc.Content[0].Column-1)
	addTo := func(list string, items []string) error {
		if len(items) == 0 {
			return nil
		}
		_, seq := get(svc, list)
		if seq == nil {
			b := block{after: key.Line, lines: []string{indent + list + ":"}}
			for _, it := range items {
				b.lines = append(b.lines, indent+"  - "+it)
			}
			blocks = append(blocks, b)
			return nil
		}
		if seq.Kind != yaml.SequenceNode || seq.Style&yaml.FlowStyle != 0 || len(seq.Content) == 0 {
			return fmt.Errorf("%s isn't a plain list", list)
		}
		last := seq.Content[len(seq.Content)-1]
		dash := strings.Index(d.lines[seq.Content[0].Line-1], "-")
		b := block{after: lastLine(last)}
		for _, it := range items {
			b.lines = append(b.lines, strings.Repeat(" ", dash)+"- "+it)
		}
		blocks = append(blocks, b)
		return nil
	}

	var mounts []string
	_, vols := get(svc, "volumes")
	if socket && !mountsTarget(vols, "/var/run/docker.sock") {
		mounts = append(mounts, "/var/run/docker.sock:/var/run/docker.sock")
	}
	if !mountsTarget(vols, "/run/docktrine-lb") {
		mounts = append(mounts, "docktrine-lb-admin:/run/docktrine-lb")
	}
	if err := addTo("volumes", mounts); err != nil {
		return nil, err
	}
	_, hosts := get(svc, "extra_hosts")
	if hosts != nil && hosts.Kind == yaml.MappingNode {
		if _, v := get(hosts, "host.docker.internal"); v == nil {
			return nil, errors.New("extra_hosts has no host.docker.internal")
		}
	} else if hosts == nil || !slices.ContainsFunc(hosts.Content, func(n *yaml.Node) bool {
		return strings.HasPrefix(n.Value, "host.docker.internal")
	}) {
		if err := addTo("extra_hosts", []string{`"host.docker.internal:host-gateway"`}); err != nil {
			return nil, err
		}
	}
	_, top := get(d.root, "volumes")
	if _, v := get(top, "docktrine-lb-admin"); v == nil {
		k, _ := get(d.root, "volumes")
		switch {
		case k == nil:
			blocks = append(blocks, block{len(d.lines), []string{"", "volumes:", "  docktrine-lb-admin:", "    name: docktrine-lb-admin"}})
		case top.Kind == yaml.MappingNode && top.Style&yaml.FlowStyle == 0 && len(top.Content) > 0:
			pad := strings.Repeat(" ", top.Content[0].Column-1)
			blocks = append(blocks, block{lastLine(top), []string{pad + "docktrine-lb-admin:", pad + "  name: docktrine-lb-admin"}})
		default:
			return nil, errors.New("the file's top-level volumes is written in a way this can't edit")
		}
	}
	if len(blocks) == 0 {
		return src, nil
	}
	slices.SortStableFunc(blocks, func(a, b block) int { return b.after - a.after })
	for _, b := range blocks {
		d.insert(b.after, b.lines...)
	}
	out := d.bytes()
	after, err := parse(out)
	if err != nil {
		return nil, err
	}
	_, services = get(after.root, "services")
	_, svc = get(services, name)
	_, vols = get(svc, "volumes")
	if !mountsTarget(vols, "/run/docktrine-lb") || (socket && !mountsTarget(vols, "/var/run/docker.sock")) {
		return nil, errors.New("the mounts can't be added to this file")
	}
	return out, onlyChanged(src, out, func(m map[string]any) {
		if s, ok := dig(m, "services", name); ok {
			for _, k := range []string{"volumes", "extra_hosts"} {
				s[k] = without(s[k], "/var/run/docker.sock:/var/run/docker.sock", "docktrine-lb-admin:/run/docktrine-lb", "host.docker.internal:host-gateway")
			}
		}
		if v, ok := m["volumes"].(map[string]any); ok {
			delete(v, "docktrine-lb-admin")
			if len(v) == 0 {
				delete(m, "volumes")
			}
		}
	})
}

func mountsTarget(vols *yaml.Node, target string) bool {
	if vols == nil {
		return false
	}
	for _, v := range vols.Content {
		if _, t := get(v, "target"); t != nil && t.Value == target {
			return true
		}
		if parts := strings.Split(v.Value, ":"); len(parts) > 1 && parts[1] == target {
			return true
		}
	}
	return false
}

func dig(m map[string]any, keys ...string) (map[string]any, bool) {
	for _, k := range keys {
		next, ok := m[k].(map[string]any)
		if !ok {
			return nil, false
		}
		m = next
	}
	return m, true
}

func without(v any, items ...string) any {
	list, ok := v.([]any)
	if !ok {
		return v
	}
	var out []any
	for _, it := range list {
		if s, ok := it.(string); !ok || !slices.Contains(items, s) {
			out = append(out, it)
		}
	}
	if out == nil {
		return nil
	}
	return out
}

// onlyChanged parses both versions, drops what was meant to change from
// each, and refuses the edit when anything else differs.
func onlyChanged(before, after []byte, drop func(map[string]any)) error {
	var a, b map[string]any
	if err := yaml.Unmarshal(before, &a); err != nil {
		return err
	}
	if err := yaml.Unmarshal(after, &b); err != nil {
		return fmt.Errorf("the edited file doesn't parse: %w", err)
	}
	drop(a)
	drop(b)
	if !reflect.DeepEqual(prune(a), prune(b)) {
		return errors.New("the edit would change more than it should")
	}
	return nil
}

// prune drops nil values, so a missing list equals an emptied one.
func prune(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := map[string]any{}
	for k, val := range m {
		if val = prune(val); val != nil {
			out[k] = val
		}
	}
	return out
}

// checkConfigStep compares what `docker compose config --format json` says
// before and after the edit (config-before.json, config-after.json): only
// NPM's ports may differ. And networks, the ones NPM's container is on,
// must all be in the file, or recreating it would lose one.
func checkConfigStep(s *store, service string, networks []string) error {
	var before, after map[string]any
	if err := s.read("config-before.json", &before); err != nil {
		return err
	}
	if err := s.read("config-after.json", &after); err != nil {
		return err
	}
	svc, ok := dig(before, "services", service)
	if !ok {
		return fmt.Errorf("docker compose sees no service %s", service)
	}
	declared := map[string]bool{}
	if nets, ok := svc["networks"].(map[string]any); ok {
		for n := range nets {
			name := n
			if def, ok := dig(before, "networks", n); ok {
				if v, ok := def["name"].(string); ok {
					name = v
				}
			}
			declared[strings.ToLower(name)] = true
		}
	}
	for _, n := range networks {
		if !declared[n] {
			return fmt.Errorf("NPM's container is on the network %s, which its compose file doesn't mention: recreating it would lose that network. Add it to the file, or disconnect it, first", n)
		}
	}
	ports := func(m map[string]any) map[string]string {
		out := map[string]string{}
		s, _ := dig(m, "services", service)
		list, _ := s["ports"].([]any)
		for _, p := range list {
			if p, ok := p.(map[string]any); ok {
				ip, _ := p["host_ip"].(string)
				out[fmt.Sprintf("%v/%v", p["target"], p["protocol"])] = net.JoinHostPort(ip, fmt.Sprint(p["published"]))
			}
		}
		delete(s, "ports")
		return out
	}
	pb, pa := ports(before), ports(after)
	for _, p := range []string{"80/tcp", "443/tcp"} {
		delete(pb, p)
		if pa[p] == "" {
			return fmt.Errorf("port %s would no longer be published", p)
		}
		delete(pa, p)
	}
	if !reflect.DeepEqual(pb, pa) || !reflect.DeepEqual(before, after) {
		return errors.New("the edit would change more than NPM's ports 80 and 443")
	}
	return nil
}
