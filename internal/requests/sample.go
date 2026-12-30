package requests

import (
	"encoding/json"
	"errors"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
)

// Making a value a schema allows. Only what the firewall can see matters:
// the names, how they're nested and the kind of value. Patterns aren't
// followed.

const (
	// Values in one made request. Rule 200005 refuses a thousand or more, and
	// no client sends every optional one at once.
	maxValues = 500
	// Schemas looked at for them, and values copied from an example
	maxSteps  = 5000
	maxCopied = 100000
	// A string with a minLength gets no longer than this
	maxMadeText = 4096
	// How often a schema can be inside itself: once, so that a member with
	// the same kind of thing in it is there
	maxInside = 2
)

var errTooLarge = errors.New("its schema is too large to make a value for")

type sampler struct {
	d *description
	// Optional members are left out from this depth on
	depth int
	// Which of the outermost oneOf or anyOf to take, or -1 for the first
	// that works
	pick int
	// Schemas being made, and how often
	inside        map[*node]int
	steps, values int
	copied        int
	// Something optional was left out for its size
	cut bool
}

// sample makes a value for a schema: with everything optional if that isn't
// too much, or else with less of what's deepest.
func (d *description) sample(schema *node, name string, pick int) (v *node, cut bool, err error) {
	for _, depth := range []int{20, 8, 5, 3, 2, 1, 0} {
		s := &sampler{d: d, depth: depth, pick: pick, inside: map[*node]int{}}
		if v, err = s.value(schema, name, 0, false); !errors.Is(err, errTooLarge) {
			return v, s.cut, err
		}
	}
	return nil, false, err
}

// alternatives is how many ways a schema has to be written, by its outermost
// oneOf or anyOf; 0 when it has none.
func (d *description) alternatives(schema *node) int {
	s := &sampler{d: d}
	sh := newShape()
	if s.gather(schema, sh, 0) != nil || len(sh.choices) == 0 {
		return 0
	}
	return len(sh.choices[0])
}

// shape is a schema with its references and allOf put together.
type shape struct {
	names    []string
	members  map[string]*node
	required []string
	// Any other keyword, from the outermost schema that has it
	words map[string]*node
	// Each a list of which one is to be picked
	choices [][]*node
}

func newShape() *shape { return &shape{members: map[string]*node{}, words: map[string]*node{}} }

func (sh *shape) clone() *shape {
	return &shape{slices.Clone(sh.names), maps.Clone(sh.members), slices.Clone(sh.required), maps.Clone(sh.words), slices.Clone(sh.choices)}
}

func (s *sampler) step() error {
	if s.steps++; s.steps > maxSteps {
		return errTooLarge
	}
	return nil
}

func (s *sampler) gather(n *node, sh *shape, depth int) error {
	if err := s.step(); err != nil {
		return err
	}
	if depth > maxRefs {
		return errLoop
	}
	if !n.object() {
		// true, false or nothing: anything goes
		return nil
	}
	for _, k := range n.keys {
		v := n.fields[k]
		switch k {
		case "$ref", "allOf":
		case "properties":
			for _, name := range v.keys {
				if sh.members[name] == nil {
					sh.names = append(sh.names, name)
					sh.members[name] = v.fields[name]
				}
			}
		case "required":
			for _, r := range v.items {
				if name := r.text(); !slices.Contains(sh.required, name) {
					sh.required = append(sh.required, name)
				}
			}
		case "oneOf", "anyOf":
			var list []*node
			for _, c := range v.items {
				if c.str("type") != "null" {
					list = append(list, c)
				}
			}
			if len(list) > 0 {
				sh.choices = append(sh.choices, list)
			}
		default:
			if sh.words[k] == nil {
				sh.words[k] = v
			}
		}
	}
	if ref := n.get("$ref"); ref != nil && ref.kind == isScalar {
		to, err := s.d.pointer(ref.text())
		if err != nil {
			return err
		}
		if err := s.gather(to, sh, depth+1); err != nil {
			return err
		}
	}
	if all := n.get("allOf"); all != nil {
		for _, part := range all.items {
			if err := s.gather(part, sh, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

// value makes a value. name is what it's called where it goes, and secret
// says that it's inside something that's a secret.
func (s *sampler) value(schema *node, name string, depth int, secret bool) (*node, error) {
	if depth > maxNesting {
		return nil, errTooLarge
	}
	in, err := s.d.resolve(schema)
	if err != nil {
		return nil, err
	}
	if s.inside[in] >= maxInside {
		return nil, errLoop
	}
	s.inside[in]++
	defer func() { s.inside[in]-- }()
	sh := newShape()
	if err := s.gather(schema, sh, 0); err != nil {
		return nil, err
	}
	return s.choose(sh, name, depth, secret || isSecret(name))
}

// choose picks one of each oneOf and anyOf: the first that doesn't go round
// in circles.
func (s *sampler) choose(sh *shape, name string, depth int, secret bool) (*node, error) {
	if len(sh.choices) == 0 {
		return s.make(sh, name, depth, secret)
	}
	list := sh.choices[0]
	if s.pick >= 0 && s.pick < len(list) {
		list = list[s.pick : s.pick+1]
	}
	s.pick = -1
	err := errLoop
	for _, c := range list {
		with := sh.clone()
		with.choices = with.choices[1:]
		if err = s.gather(c, with, 0); err != nil {
			return nil, err
		}
		var v *node
		if v, err = s.choose(with, name, depth, secret); !errors.Is(err, errLoop) {
			return v, err
		}
	}
	return nil, err
}

// kind is the type a value should have. Many schemas don't say.
func (sh *shape) kind() string {
	t := sh.words["type"]
	if t != nil && t.kind == isScalar {
		return t.text()
	}
	if t != nil {
		for _, one := range t.items {
			if k := one.text(); k != "null" {
				return k
			}
		}
	}
	switch {
	case len(sh.names) > 0 || len(sh.required) > 0 || sh.words["additionalProperties"].object():
		return "object"
	case sh.words["items"] != nil:
		return "array"
	case sh.words["minimum"] != nil || sh.words["maximum"] != nil || sh.words["multipleOf"] != nil:
		return "number"
	}
	return ""
}

// given is the value a schema has itself, if any.
func (sh *shape) given(kind string) *node {
	first := func(n *node) *node {
		if n == nil || len(n.items) == 0 {
			return nil
		}
		return n.items[0]
	}
	for _, n := range []*node{sh.words["const"], sh.words["example"], first(sh.words["examples"]), first(sh.words["enum"]), sh.words["default"]} {
		if n == nil || n.kind == isScalar && n.scalar == nil {
			continue
		}
		if kind == "object" || kind == "array" {
			if text, ok := n.scalar.(string); ok {
				// Written as JSON in text, as many do
				if n, _ = jsonTree(strings.NewReader(text)); n == nil {
					continue
				}
			}
			if n.kind == isScalar || n.kind == isArray && len(n.items) == 0 {
				continue
			}
		}
		if _, ok := n.scalar.(string); kind == "string" && n.kind == isScalar && !ok {
			// 2026 in YAML is a number, whatever the schema says
			return scalarNode(n.text())
		}
		return n
	}
	return nil
}

func (s *sampler) make(sh *shape, name string, depth int, secret bool) (*node, error) {
	if s.values++; s.values > maxValues {
		return nil, errTooLarge
	}
	kind := sh.kind()
	made := sh.string()
	if made.file && (kind == "string" || kind == "") {
		return made, nil
	}
	if given := sh.given(kind); given != nil {
		v, err := copyNode(given, &s.copied, 0)
		if err != nil || !v.object() {
			return v, err
		}
		// An example rarely has every member
		return s.object(v, sh, depth, secret)
	}
	switch kind {
	case "object":
		return s.object(newObject(), sh, depth, secret)
	case "array":
		n := &node{kind: isArray}
		item, err := s.value(sh.words["items"], name, depth+1, secret)
		switch {
		case err == nil:
			n.items = []*node{item}
		case !errors.Is(err, errLoop):
			return nil, err
		}
		return n, nil
	case "integer", "number":
		if secret {
			return scalarNode(json.Number("0")), nil
		}
		return scalarNode(sh.number()), nil
	case "boolean":
		return scalarNode(true), nil
	case "null":
		return scalarNode(nil), nil
	}
	if secret || secretValue(name, made.text()) {
		made.scalar = placeholder
	}
	return made, nil
}

// object adds the members a schema has to those of v.
func (s *sampler) object(v *node, sh *shape, depth int, secret bool) (*node, error) {
	given := len(v.keys) > 0
	for _, name := range sh.names {
		if v.fields[name] != nil {
			continue
		}
		member, needed := sh.members[name], slices.Contains(sh.required, name)
		if s.readOnly(member) {
			continue
		}
		if !needed && depth >= s.depth {
			s.cut = true
			continue
		}
		m, err := s.value(member, name, depth+1, secret)
		if errors.Is(err, errLoop) && !needed {
			continue
		}
		if err != nil {
			return nil, err
		}
		v.set(name, m)
	}
	for _, name := range sh.required {
		if v.fields[name] == nil && sh.members[name] == nil {
			v.set(name, scalarNode(textFor(name, secret)))
		}
	}
	if more := sh.words["additionalProperties"]; more.object() && len(sh.names) == 0 && !given && depth < s.depth {
		m, err := s.value(more, "name", depth+1, secret)
		if err == nil {
			v.set("name", m)
		} else if !errors.Is(err, errLoop) {
			return nil, err
		}
	}
	return v, nil
}

// readOnly says whether a member only comes in answers.
func (s *sampler) readOnly(schema *node) bool {
	for range maxRefs {
		if only, ok := schema.flag("readOnly"); ok {
			return only
		}
		ref := schema.get("$ref")
		if ref == nil || ref.kind != isScalar {
			return false
		}
		to, err := s.d.pointer(ref.text())
		if err != nil {
			return false
		}
		schema = to
	}
	return false
}

func textFor(name string, secret bool) string {
	if secret || isSecret(name) {
		return placeholder
	}
	return "text"
}

func (sh *shape) limit(word string) (float64, bool) {
	n := sh.words[word]
	if n == nil {
		return 0, false
	}
	num, ok := n.scalar.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := num.Float64()
	return f, err == nil
}

// number is 1, or the nearest one the schema allows.
func (sh *shape) number() json.Number {
	low, high := math.Inf(-1), math.Inf(1)
	if v, ok := sh.limit("minimum"); ok {
		low = v
		if n := sh.words["exclusiveMinimum"]; n != nil && n.scalar == true {
			low++
		}
	}
	if v, ok := sh.limit("exclusiveMinimum"); ok {
		low = max(low, v+1)
	}
	if v, ok := sh.limit("maximum"); ok {
		high = v
		if n := sh.words["exclusiveMaximum"]; n != nil && n.scalar == true {
			high--
		}
	}
	if v, ok := sh.limit("exclusiveMaximum"); ok {
		high = min(high, v-1)
	}
	v := max(min(1, high), low)
	if step, ok := sh.limit("multipleOf"); ok && step > 0 {
		v = math.Ceil(v/step) * step
	}
	return json.Number(strconv.FormatFloat(v, 'f', -1, 64))
}

// What a value of a format looks like. Names and addresses are the ones
// reserved for examples.
var formats = map[string]string{
	"date":                  "2026-01-02",
	"date-time":             "2026-01-02T03:04:05Z",
	"time":                  "03:04:05Z",
	"duration":              "P1D",
	"email":                 "name@example.com",
	"idn-email":             "name@example.com",
	"hostname":              "www.example.com",
	"idn-hostname":          "www.example.com",
	"ipv4":                  "192.0.2.1",
	"ipv6":                  "2001:db8::1",
	"uri":                   "https://www.example.com/",
	"url":                   "https://www.example.com/",
	"iri":                   "https://www.example.com/",
	"uri-reference":         "/text",
	"uuid":                  pathPlaceholder,
	"byte":                  "dGV4dA==",
	"json-pointer":          "/text",
	"relative-json-pointer": "0/text",
	"password":              placeholder,
}

// What a made file has in it: bytes that aren't text, as most files have.
const madeFile = "\x89PNG\r\n\x1a\n\x00\xff"

func (sh *shape) string() *node {
	word := func(k string) string {
		if n := sh.words[k]; n != nil {
			return n.text()
		}
		return ""
	}
	format, encoded := word("format"), word("contentEncoding")
	if format == "binary" || word("contentMediaType") != "" && encoded == "" {
		return &node{scalar: madeFile, file: true}
	}
	if encoded != "" {
		format = "byte"
	}
	if s, ok := formats[format]; ok {
		return scalarNode(s)
	}
	s := "text"
	if low, ok := sh.limit("minLength"); ok && low > 4 {
		s = strings.Repeat(s, int(min(low, maxMadeText)+3)/4)
	}
	if high, ok := sh.limit("maxLength"); ok && high >= 0 && high < float64(len(s)) {
		s = s[:int(high)]
	}
	return scalarNode(s)
}

// copyNode copies an example, which in YAML can have itself in it.
func copyNode(n *node, copied *int, depth int) (*node, error) {
	if *copied++; *copied > maxCopied || depth > 2*maxNesting {
		return nil, errors.New("its example is too large")
	}
	out := &node{kind: n.kind, scalar: n.scalar}
	if n.kind == isObject {
		out.fields = make(map[string]*node, len(n.fields))
	}
	for _, k := range n.keys {
		v, err := copyNode(n.fields[k], copied, depth+1)
		if err != nil {
			return nil, err
		}
		out.set(k, v)
	}
	for _, i := range n.items {
		v, err := copyNode(i, copied, depth+1)
		if err != nil {
			return nil, err
		}
		out.items = append(out.items, v)
	}
	return out, nil
}
