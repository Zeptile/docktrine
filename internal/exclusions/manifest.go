package exclusions

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Zeptile/docktrine/internal/manifest"
	"gopkg.in/yaml.v3"
)

// ErrByHand is for a docktrine.yaml that's fine, but where the exclusions
// can't be put in by only adding lines: print them (Snippet), with the reason.
var ErrByHand = errors.New("add them by hand")

func byHand(format string, a ...any) error {
	return fmt.Errorf("%s: %w", fmt.Sprintf(format, a...), ErrByHand)
}

// Edit is a docktrine.yaml with exclusions added.
type Edit struct {
	// The whole file; what was given when nothing was added
	Data []byte
	// The lines that are new, and the line the first of them is on
	Lines []string
	Line  int
	Added []Exclusion
	// Those the environment already has, by themselves or in a wider one
	Had []Exclusion
	// The file's other environments with hostnames that don't have them all,
	// sorted
	Without []string
}

// Write adds exclusions to an environment of a docktrine.yaml, by inserting
// lines: every byte that was there stays. Those without a path are refused,
// since nothing here turns a rule off for a whole route.
func Write(data []byte, env string, add []Exclusion) (*Edit, error) {
	before, err := manifest.Parse(data)
	if err != nil {
		return nil, err
	}
	e, ok := before.Environments[env]
	if !ok {
		return nil, fmt.Errorf("%s has no environment %q", manifest.FileName, env)
	}
	if len(e.Hostnames) == 0 {
		return nil, fmt.Errorf("%s has no hostnames in %s, so no firewall", env, manifest.FileName)
	}
	edit := &Edit{Data: data}
	have := exclusionsOf(e)
	for _, x := range add {
		if why := whyNot(x.Path); x.Rule < 1 || why != "" {
			return nil, fmt.Errorf("rule %d under %q can't be added: %s", x.Rule, x.Path, why)
		}
		if covered(have, x) {
			edit.Had = append(edit.Had, x)
			continue
		}
		have = append(have, manifest.FirewallExclusion{Rule: x.Rule, Path: x.Path})
		edit.Added = append(edit.Added, x)
	}
	for _, name := range slices.Sorted(maps.Keys(before.Environments)) {
		other := before.Environments[name]
		if name != env && len(other.Hostnames) > 0 &&
			slices.ContainsFunc(add, func(x Exclusion) bool { return !covered(exclusionsOf(other), x) }) {
			edit.Without = append(edit.Without, name)
		}
	}
	if len(edit.Added) == 0 {
		return edit, nil
	}
	if err := edit.insert(env); err != nil {
		return nil, err
	}

	// It has to say the same as before, and the exclusions
	after, err := manifest.Parse(edit.Data)
	if err != nil {
		return nil, byHand("adding them would break the file")
	}
	if e.HTTP == nil {
		e.HTTP = &manifest.HTTPOptions{}
	}
	if e.HTTP.Firewall == nil {
		e.HTTP.Firewall = &manifest.FirewallOptions{}
	}
	e.HTTP.Firewall.Exclusions = have
	before.Environments[env] = e
	if !reflect.DeepEqual(before, after) {
		return nil, byHand("adding them would change something else in the file")
	}
	return edit, nil
}

func exclusionsOf(e manifest.Environment) []manifest.FirewallExclusion {
	if e.HTTP == nil || e.HTTP.Firewall == nil {
		return nil
	}
	return slices.Clone(e.HTTP.Firewall.Exclusions)
}

func covered(have []manifest.FirewallExclusion, x Exclusion) bool {
	return slices.ContainsFunc(have, func(h manifest.FirewallExclusion) bool {
		return h.Rule == x.Rule && strings.HasPrefix(x.Path, h.Path)
	})
}

// Snippet is what to add to an environment by hand, from http: down and
// indented as in the docs.
func Snippet(add []Exclusion) string {
	lines := append([]string{"    http:", "      firewall:", "        exclusions:"}, items(add, 10)...)
	return strings.Join(lines, "\n") + "\n"
}

var plainPath = regexp.MustCompile(`^/[A-Za-z0-9/_.~+-]*$`)

func items(add []Exclusion, indent int) []string {
	pad := strings.Repeat(" ", indent)
	var out []string
	for _, x := range add {
		if m := comment(x.Message); m != "" {
			out = append(out, pad+"# "+m)
		}
		path := x.Path
		if !plainPath.MatchString(path) {
			// It has no quotes or backslashes, or it wouldn't be offered
			path = `"` + path + `"`
		}
		out = append(out, fmt.Sprintf("%s- { rule: %d, path: %s }", pad, x.Rule, path))
	}
	return out
}

// comment is a rule's message on one line, whatever is in it.
func comment(s string) string {
	s = strings.Map(func(c rune) rune {
		if unicode.IsSpace(c) {
			return ' '
		}
		if !unicode.IsPrint(c) {
			return -1
		}
		return c
	}, strings.ToValidUTF8(s, ""))
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 120 {
		s = strings.TrimSpace(string(r[:119])) + "…"
	}
	return s
}

// block is a mapping or list of the file, or a key that has none yet.
type block struct {
	// Its key's line and column, from 1
	line, column int
	node         *yaml.Node
	// Where the first line after it that isn't its own or a comment is, and
	// that line's column; the line after the last, and 0, at the end
	next, nextColumn int
}

// insert puts the lines for e.Added in e.Data.
func (e *Edit) insert(env string) error {
	if !utf8.Valid(e.Data) || strings.ContainsAny(string(e.Data), "\u0085\u2028\u2029") || bytes.Count(e.Data, []byte("\r")) != bytes.Count(e.Data, []byte("\r\n")) {
		return byHand("the file has unusual line breaks or isn't UTF-8")
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(e.Data, &doc); err != nil || len(doc.Content) == 0 {
		return byHand("the file can't be read line by line")
	}
	lines := bytes.SplitAfter(e.Data, []byte("\n"))
	if len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}

	at := block{node: doc.Content[0], next: len(lines) + 1}
	if err := at.writable("the file"); err != nil {
		return err
	}
	// Another document may follow
	for i := at.node.Line; i < len(lines); i++ {
		if documentEnd.Match(lines[i]) {
			at.next = i + 1
			break
		}
	}
	// How far a level is indented, as the file does it around there
	step := 2
	keys := []string{"environments", env, "http", "firewall", "exclusions"}
	for i, key := range keys {
		child, ok := at.child(key)
		if !ok {
			if i < 2 {
				return byHand("%s isn't written out in the file", key)
			}
			return e.add(lines, at, at.node.Content[0].Column, keys[i:], step)
		}
		if err := child.writable(key); err != nil {
			return err
		}
		if child.empty() {
			return e.add(lines, child, child.column+step, keys[i+1:], step)
		}
		if child.node.Kind == yaml.MappingNode {
			step = max(1, child.node.Content[0].Column-child.column)
		}
		at = child
	}
	return e.add(lines, at, at.node.Column, nil, step)
}

var documentEnd = regexp.MustCompile(`^(---|\.\.\.)(\s|$)`)

func (b block) empty() bool {
	return b.node.Kind == yaml.ScalarNode && b.node.Tag == "!!null" && b.node.Value == ""
}

// writable says why lines can't be added to b.
func (b block) writable(name string) error {
	n := b.node
	switch {
	case n.Kind == yaml.AliasNode || n.Anchor != "":
		return byHand("%s is shared with an anchor (& or *)", name)
	case b.empty():
		return nil
	case n.Kind == yaml.ScalarNode, n.Style&yaml.FlowStyle != 0, len(n.Content) == 0:
		return byHand("%s is written on one line", name)
	}
	if n.Kind == yaml.MappingNode {
		for i := 0; i < len(n.Content); i += 2 {
			if n.Content[i].Tag == "!!merge" {
				return byHand("%s takes keys from an anchor (<<)", name)
			}
		}
	}
	return nil
}

func (b block) child(key string) (block, bool) {
	c := b.node.Content
	for i := 0; i < len(c); i += 2 {
		if c[i].Kind != yaml.ScalarNode || c[i].Value != key {
			continue
		}
		out := block{line: c[i].Line, column: c[i].Column, node: c[i+1], next: b.next, nextColumn: b.nextColumn}
		if i+2 < len(c) {
			out.next, out.nextColumn = c[i+2].Line, c[i+2].Column
		}
		return out, true
	}
	return block{}, false
}

// add puts the exclusions at the end of a block, in lines that start at
// column, under the keys that aren't there yet.
func (e *Edit) add(lines [][]byte, b block, column int, keys []string, step int) error {
	// Back over what's between the block and the next: blank lines, and the
	// comments that aren't indented like the block, which are the next one's
	last := b.next - 1
	for ; last > max(b.line, 1); last-- {
		text := bytes.TrimRight(lines[last-1], " \t\r\n")
		words := bytes.TrimLeft(text, " \t")
		if len(words) == 0 {
			continue
		}
		at := len(text) - len(words) + 1
		if words[0] != '#' || at >= column && at > b.nextColumn {
			break
		}
	}
	for _, key := range keys {
		e.Lines = append(e.Lines, strings.Repeat(" ", column-1)+key+":")
		column += step
	}
	e.Lines = append(e.Lines, items(e.Added, column-1)...)
	e.Line = last + 1

	newline := "\n"
	if bytes.HasSuffix(lines[0], []byte("\r\n")) {
		newline = "\r\n"
	}
	text := strings.Join(e.Lines, newline)
	if bytes.HasSuffix(lines[last-1], []byte("\n")) {
		text += newline
	} else {
		text = newline + text
	}
	e.Data = slices.Concat(bytes.Join(lines[:last], nil), []byte(text), bytes.Join(lines[last:], nil))
	return nil
}
