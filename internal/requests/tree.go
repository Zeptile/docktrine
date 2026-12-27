package requests

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// node is a value of an API description, from JSON or YAML. Objects keep
// their order, and a YAML alias is the node it stands for, so a tree can have
// loops: whoever walks it has to count.
type node struct {
	// Of an object, in the file's order
	keys   []string
	fields map[string]*node
	items  []*node
	// string, json.Number, bool or nil, when it's neither of those
	scalar any
	kind   nodeKind
	// A made value that stands for a file's content
	file bool
}

type nodeKind int

const (
	isScalar nodeKind = iota
	isObject
	isArray
)

// How deep a description may be nested. References don't count.
const maxNesting = 500

var errNesting = fmt.Errorf("nested over %d deep", maxNesting)

func newObject() *node { return &node{kind: isObject, fields: map[string]*node{}} }

func scalarNode(v any) *node { return &node{scalar: v} }

func (n *node) set(key string, v *node) {
	if _, ok := n.fields[key]; !ok {
		n.keys = append(n.keys, key)
	}
	n.fields[key] = v
}

// get is a member, or nil: of nil and of what isn't an object, too.
func (n *node) get(key string) *node {
	if n == nil {
		return nil
	}
	return n.fields[key]
}

// str is a member that's a string, or empty.
func (n *node) str(key string) string {
	if v := n.get(key); v != nil {
		s, _ := v.scalar.(string)
		return s
	}
	return ""
}

// flag is a member that's a boolean, and whether there is one.
func (n *node) flag(key string) (value, ok bool) {
	if v := n.get(key); v != nil {
		value, ok = v.scalar.(bool)
	}
	return value, ok
}

func (n *node) object() bool { return n != nil && n.kind == isObject }

// text is how a scalar is written in an address or a form.
func (n *node) text() string {
	switch v := n.scalar.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case json.Number:
		return v.String()
	}
	return ""
}

// json writes a node as JSON, the way a browser's JSON.stringify does. Only
// for made values, which have no loops.
func (n *node) json() string {
	var b strings.Builder
	n.writeJSON(&b)
	return b.String()
}

func (n *node) writeJSON(b *strings.Builder) {
	switch n.kind {
	case isObject:
		b.WriteByte('{')
		for i, k := range n.keys {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(jsonText(k) + ":")
			n.fields[k].writeJSON(b)
		}
		b.WriteByte('}')
	case isArray:
		b.WriteByte('[')
		for i, v := range n.items {
			if i > 0 {
				b.WriteByte(',')
			}
			v.writeJSON(b)
		}
		b.WriteByte(']')
	default:
		v := n.scalar
		if n.file {
			// JSON can't have a file's bytes
			v = "text"
		}
		b.WriteString(jsonText(v))
	}
}

func jsonText(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return "null"
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// jsonTree reads all of r as one JSON value.
func jsonTree(r io.Reader) (*node, error) {
	dec := json.NewDecoder(r)
	dec.UseNumber()
	n, err := jsonNode(dec, 0)
	if err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			err = errors.New("something follows it")
		}
		return nil, err
	}
	return n, nil
}

func jsonNode(dec *json.Decoder, depth int) (*node, error) {
	if depth > maxNesting {
		return nil, errNesting
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return scalarNode(tok), nil
	}
	n := &node{kind: isArray}
	if d == '{' {
		n = newObject()
	}
	for dec.More() {
		key := ""
		if n.kind == isObject {
			k, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key = k.(string)
		}
		v, err := jsonNode(dec, depth+1)
		if err != nil {
			return nil, err
		}
		if n.kind == isObject {
			n.set(key, v)
		} else {
			n.items = append(n.items, v)
		}
	}
	_, err = dec.Token()
	return n, err
}

// yamlTree reads YAML. Aliases aren't written out, so a small file can't
// become a large tree.
func yamlTree(b []byte) (*node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		return nil, ErrUnknown
	}
	return (&yamlReader{seen: map[*yaml.Node]*node{}}).node(doc.Content[0], 0)
}

type yamlReader struct{ seen map[*yaml.Node]*node }

func (r *yamlReader) node(y *yaml.Node, depth int) (*node, error) {
	if depth > maxNesting {
		return nil, errNesting
	}
	if y.Kind == yaml.AliasNode {
		return r.node(y.Alias, depth)
	}
	if n := r.seen[y]; n != nil {
		return n, nil
	}
	n := &node{}
	r.seen[y] = n
	switch y.Kind {
	case yaml.MappingNode:
		n.kind, n.fields = isObject, map[string]*node{}
		var merged []*node
		for i := 0; i+1 < len(y.Content); i += 2 {
			v, err := r.node(y.Content[i+1], depth+1)
			if err != nil {
				return nil, err
			}
			key := y.Content[i]
			if key.Kind == yaml.AliasNode {
				key = key.Alias
			}
			if key.Tag == "!!merge" {
				merged = append(merged, v)
				continue
			}
			n.set(key.Value, v)
		}
		for _, m := range merged {
			from := m.items
			if m.kind == isObject {
				from = []*node{m}
			}
			for _, f := range from {
				for _, k := range f.keys {
					if n.fields[k] == nil {
						n.set(k, f.fields[k])
					}
				}
			}
		}
	case yaml.SequenceNode:
		n.kind = isArray
		for _, c := range y.Content {
			v, err := r.node(c, depth+1)
			if err != nil {
				return nil, err
			}
			n.items = append(n.items, v)
		}
	case yaml.ScalarNode:
		n.scalar = yamlScalar(y)
	}
	return n, nil
}

func yamlScalar(y *yaml.Node) any {
	switch y.ShortTag() {
	case "!!null":
		return nil
	case "!!bool":
		var v bool
		if y.Decode(&v) == nil {
			return v
		}
	case "!!int", "!!float":
		// As it's written when JSON can have it: 1.10 stays 1.10
		if json.Valid([]byte(y.Value)) {
			return json.Number(y.Value)
		}
		var v any
		if y.Decode(&v) == nil {
			if b, err := json.Marshal(v); err == nil {
				return json.Number(b)
			}
		}
	}
	// Dates too: they're text in JSON
	return y.Value
}

// Why a reference can't be followed.
var errLoop = errors.New("its references go round in circles")

type refError struct{ why string }

func (e refError) Error() string { return e.why }

// How many references may follow each other.
const maxRefs = 50

// resolve follows a node's $ref, inside the file only: nothing is ever opened
// or fetched for one.
func (d *description) resolve(n *node) (*node, error) {
	for range maxRefs {
		ref := n.get("$ref")
		if ref == nil || ref.kind != isScalar {
			return n, nil
		}
		to, err := d.pointer(ref.text())
		if err != nil {
			return nil, err
		}
		n = to
	}
	return nil, errLoop
}

func (d *description) pointer(ref string) (*node, error) {
	missing := refError{fmt.Sprintf("it refers to %s, which isn't in the file", shorten(ref))}
	path, ok := strings.CutPrefix(ref, "#")
	if !ok {
		return nil, refError{fmt.Sprintf("it refers to another file (%s), which isn't read: bundle them into one", shorten(ref))}
	}
	if u, err := url.PathUnescape(path); err == nil {
		path = u
	}
	n := d.root
	if path == "" {
		return n, nil
	}
	if path[0] != '/' {
		return nil, missing
	}
	for part := range strings.SplitSeq(path[1:], "/") {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		var next *node
		if n.kind == isArray {
			if i, err := strconv.Atoi(part); err == nil && i >= 0 && i < len(n.items) {
				next = n.items[i]
			}
		} else {
			next = n.fields[part]
		}
		if next == nil {
			return nil, missing
		}
		n = next
	}
	return n, nil
}
