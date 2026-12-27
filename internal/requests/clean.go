package requests

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// How many times a value can be inside another: JSON in a form's field, an
// address in that. What's deeper and still has a shape is replaced whole.
const maxDepth = 6

// cleaner replaces the secrets in a request. Everything else stays as it was
// sent, byte for byte: the firewall may trip on how it's written.
type cleaner struct {
	// Values replaced
	replaced int
}

// swap is what to put for a secret. Empty ones and placeholders stay, so
// that a cleaned list can be cleaned again.
func (c *cleaner) swap(old, with string) string {
	if old == "" || old == with || old == placeholder || old == pathPlaceholder {
		return old
	}
	c.replaced++
	return with
}

var (
	// Recognised by their shape, whatever their name
	jwtPattern      = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}(?:\.[A-Za-z0-9_-]*)*`)
	userinfoPattern = regexp.MustCompile(`(://)([^/\s:@?#"'<>]*:[^/\s@?#"'<>]+)(@)`)
	pemPattern      = regexp.MustCompile(`(-----BEGIN [A-Z ]*PRIVATE KEY-----)([^-]+)(-----END)`)

	schemePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*$`)
	pathParam     = regexp.MustCompile(`;([^;=/]+)=([^;/]*)`)
)

// shapes replaces what looks like a secret by itself.
func (c *cleaner) shapes(s, with string) string {
	s = jwtPattern.ReplaceAllStringFunc(s, func(m string) string { return c.swap(m, with) })
	for _, p := range []*regexp.Regexp{userinfoPattern, pemPattern} {
		s = replaceGroup(p, s, 2, func(m []string) string { return c.swap(m[2], with) })
	}
	return s
}

// replaceGroup replaces one group of each match by what f makes of the match.
func replaceGroup(p *regexp.Regexp, s string, group int, f func(m []string) string) string {
	var b strings.Builder
	last := 0
	for _, at := range p.FindAllStringSubmatchIndex(s, -1) {
		if at[2*group] < 0 {
			continue
		}
		m := make([]string, len(at)/2)
		for i := range m {
			if at[2*i] >= 0 {
				m[i] = s[at[2*i]:at[2*i+1]]
			}
		}
		b.WriteString(s[last:at[2*group]])
		b.WriteString(f(m))
		last = at[2*group+1]
	}
	return b.String() + s[last:]
}

// target cleans a path with its query.
func (c *cleaner) target(s string) string {
	path, query, has := strings.Cut(s, "?")
	path = c.path(path)
	if has {
		path += "?" + c.shapes(c.form(query, 0), placeholder)
	}
	return path
}

// path cleans ;jsessionid=... and what follows a name: /reset-password/...
func (c *cleaner) path(s string) string {
	s = replaceGroup(pathParam, s, 2, func(m []string) string {
		if secretValue(unescaped(m[1]), unescaped(m[2])) {
			return c.swap(m[2], pathPlaceholder)
		}
		return m[2]
	})
	segments := strings.Split(s, "/")
	for i := 1; i < len(segments); i++ {
		name, value := unescaped(segments[i-1]), unescaped(segments[i])
		if madeByMachine(value) && secretValue(name, value) {
			segments[i] = c.swap(segments[i], pathPlaceholder)
		}
	}
	return c.shapes(strings.Join(segments, "/"), pathPlaceholder)
}

// unescaped is s as a form or query has it decoded, or s when it can't be.
func unescaped(s string) string {
	if u, err := url.QueryUnescape(s); err == nil {
		return u
	}
	return s
}

// form cleans a query or a urlencoded form.
func (c *cleaner) form(s string, depth int) string {
	pairs := strings.Split(s, "&")
	for i, pair := range pairs {
		name, value, ok := strings.Cut(pair, "=")
		if !ok {
			// ?eyJ... or the only field of a form without names
			name, value = "", pair
		}
		plain := unescaped(value)
		clean := value
		if secretValue(unescaped(name), plain) {
			clean = c.swap(value, placeholder)
		} else if t := c.text(plain, depth+1); t != plain {
			clean = url.QueryEscape(t)
		}
		if ok {
			clean = name + "=" + clean
		}
		pairs[i] = clean
	}
	return strings.Join(pairs, "&")
}

func (c *cleaner) header(low, v string) string {
	if isSecretHeader(low) {
		// The scheme is worth keeping: Bearer, Basic
		if scheme, rest, ok := strings.Cut(v, " "); ok && rest != "" && schemePattern.MatchString(scheme) {
			return scheme + " " + c.swap(rest, placeholder)
		}
		return c.swap(v, placeholder)
	}
	if low == "sec-websocket-protocol" {
		// Browsers can't set a websocket's headers, so apps put a token here
		items := strings.Split(v, ",")
		for i, item := range items {
			if t := strings.TrimSpace(item); madeByMachine(t) {
				items[i] = strings.Replace(item, t, c.swap(t, placeholder), 1)
			}
		}
		return strings.Join(items, ",")
	}
	if t := c.text(v, 0); t != v || strings.ContainsAny(v[:min(1, len(v))], `{["/`) || strings.Contains(v, "://") {
		return t
	}
	return c.pairs(barePair, v)
}

var (
	oneAddress = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9+.-]*://|/)[^\s"'<>]*$`)
	// name: "value", name='value', "name": "value", \"name\": \"value\"
	quotedPair = regexp.MustCompile(`([\w$.\[\]-]+)\\*["']?\s*(?:=>|[:=])\s*(?:\\*"((?:[^"\\]|\\[^"])*)|'([^']*)')`)
	// name=value, name: value, to the end of the word
	barePair   = regexp.MustCompile(`([\w$.\[\]-]+)["']?[ \t]*[:=][ \t]*([^\s"'&,;<>{}()\[\]\\]+)`)
	xmlElement = regexp.MustCompile(`<(?:[\w.-]+:)?([\w.-]+)(?:\s[^<>]*)?>\s*(?:<!\[CDATA\[)?([^<\]]+)`)
)

// text cleans a value that may have others in it: JSON, an address, a query
// in GraphQL. Prose stays as it is, "my password: it doesn't work" included.
func (c *cleaner) text(s string, depth int) string {
	t := strings.TrimSpace(s)
	isJSON := strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") || strings.HasPrefix(t, `"`)
	isAddress := oneAddress.MatchString(t)
	if depth > maxDepth && (isJSON || isAddress) {
		return c.swap(s, placeholder)
	}
	if isJSON {
		if clean, err := c.json(s, depth); err == nil {
			return c.shapes(clean, placeholder)
		}
	}
	if isAddress {
		// What's after a # can have a query's shape: #access_token=...
		rest, fragment, has := strings.Cut(s, "#")
		if base, query, ok := strings.Cut(rest, "?"); ok {
			rest = c.address(base) + "?" + c.form(query, depth)
		} else {
			rest = c.address(rest)
		}
		if has {
			rest += "#" + c.form(fragment, depth)
		}
		return c.shapes(rest, placeholder)
	}
	return c.shapes(c.quoted(s), placeholder)
}

// address cleans an address's path.
func (c *cleaner) address(s string) string {
	scheme, rest, ok := strings.Cut(s, "://")
	if !ok {
		return c.path(s)
	}
	host, path, ok := strings.Cut(rest, "/")
	if !ok {
		return s
	}
	return scheme + "://" + host + c.path("/"+path)
}

func (c *cleaner) quoted(s string) string {
	for _, group := range []int{2, 3} {
		s = replaceGroup(quotedPair, s, group, func(m []string) string {
			if secretValue(m[1], m[group]) {
				return c.swap(m[group], placeholder)
			}
			return m[group]
		})
	}
	return s
}

// loose cleans a body of no known kind: XML, plain text, a .env file, JSON
// that's cut short.
func (c *cleaner) loose(s string) string {
	s = c.quoted(s)
	for _, p := range []*regexp.Regexp{barePair, xmlElement} {
		s = c.pairs(p, s)
	}
	return c.shapes(s, placeholder)
}

// pairs replaces the secrets of a pattern that has a name, then a value.
func (c *cleaner) pairs(p *regexp.Regexp, s string) string {
	return replaceGroup(p, s, 2, func(m []string) string {
		if secretValue(m[1], unescaped(m[2])) {
			return c.swap(m[2], placeholder)
		}
		return m[2]
	})
}

// body cleans a body by what it is, which its type doesn't always say. ok is
// false for a form that can't be taken apart.
func (c *cleaner) body(b []byte, contentType string) (clean []byte, ok bool) {
	if len(b) == 0 {
		return b, true
	}
	kind, attrs, _ := mime.ParseMediaType(contentType)
	if kind == "" {
		kind, _, _ = strings.Cut(strings.ToLower(contentType), ";")
		kind = strings.TrimSpace(kind)
	}
	if first, _, _ := bytes.Cut(b, []byte("\r\n")); strings.HasPrefix(kind, "multipart/") ||
		bytes.HasPrefix(first, []byte("--")) && bytes.Contains(b, []byte("Content-Disposition:")) {
		boundary := attrs["boundary"]
		if boundary == "" && len(first) > 2 {
			boundary = string(first[2:])
		}
		return c.multipart(b, boundary)
	}
	if !utf8.Valid(b) {
		// Not text: nothing in it has a name that can be read
		return b, true
	}
	s := string(b)
	if clean, err := c.json(s, 0); err == nil {
		return []byte(c.shapes(clean, placeholder)), true
	}
	if kind == "application/x-www-form-urlencoded" {
		return []byte(c.shapes(c.form(s, 0), placeholder)), true
	}
	return []byte(c.loose(s)), true
}

var errParts = errors.New("not a multipart body")

// multipart cleans a form's fields, and its files that are text. Between them
// everything stays as it is.
func (c *cleaner) multipart(b []byte, boundary string) ([]byte, bool) {
	if boundary == "" {
		return nil, false
	}
	mark := []byte("--" + boundary)
	pieces := bytes.Split(append([]byte("\r\n"), b...), append([]byte("\r\n"), mark...))
	if len(pieces) < 2 {
		return nil, false
	}
	// Outside the parts nothing should be, and nobody would look there
	if len(bytes.TrimSpace(pieces[0])) > 0 {
		return nil, false
	}
	closed := false
	for i, p := range pieces[1:] {
		if closed {
			return nil, false
		}
		if bytes.HasPrefix(p, []byte("--")) {
			if len(bytes.TrimSpace(p[2:])) > 0 {
				return nil, false
			}
			closed = true
			continue
		}
		clean, err := c.part(p)
		if err != nil {
			return nil, false
		}
		pieces[i+1] = clean
	}
	return bytes.Join(pieces, append([]byte("\r\n"), mark...))[2:], true
}

// part cleans what's between two boundaries, the first one's line end
// included.
func (c *cleaner) part(p []byte) ([]byte, error) {
	head, value, ok := bytes.Cut(p, []byte("\r\n\r\n"))
	if !ok || !bytes.HasPrefix(p, []byte("\r\n")) {
		return nil, errParts
	}
	name, file, kind := "", false, ""
	for line := range strings.SplitSeq(string(head), "\r\n") {
		key, v, _ := strings.Cut(line, ":")
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "content-disposition":
			_, attrs, err := mime.ParseMediaType(v)
			if err != nil {
				// Browsers don't escape a \ in a file's name
				attrs = map[string]string{}
				for _, m := range dispositionAttr.FindAllStringSubmatch(v, -1) {
					attrs[strings.ToLower(m[1])] = m[2]
				}
			}
			name = attrs["name"]
			_, file = attrs["filename"]
		case "content-type":
			kind = v
		default:
			if line != "" && !strings.HasPrefix(strings.ToLower(line), "content-") {
				return nil, errParts
			}
		}
	}
	head = []byte(c.shapes(string(head), placeholder))
	switch {
	case isSecret(name) || !file && secretValue(name, string(value)):
		value = []byte(c.swap(string(value), placeholder))
	case file:
		// A file can be a form itself; one level is enough to look at
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(kind)), "multipart/") {
			return nil, errParts
		}
		if utf8.Valid(value) {
			value, _ = c.body(value, kind)
		}
	case utf8.Valid(value):
		value = []byte(c.text(string(value), 1))
	}
	return bytes.Join([][]byte{head, value}, []byte("\r\n\r\n")), nil
}

var dispositionAttr = regexp.MustCompile(`(?i)[;\s](name|filename)="([^"]*)"`)

// frame is an object or an array json is in.
type frame struct {
	object bool
	// All that's in it is a secret's
	secret bool
	// The member being read; empty when a name comes next
	key   string
	value bool
	// {"name": "password", "value": "..."}: whether it names a secret, and
	// what to replace if so
	names  bool
	values []edit
}

type edit struct {
	start, end int
	with       string
}

// json cleans JSON, or several one after the other, in place: spaces, order,
// repeated members and how numbers are written stay. It doesn't recurse, so
// depth only counts text in text.
func (c *cleaner) json(s string, depth int) (string, error) {
	// Nothing counts if it turns out not to be JSON
	was := c.replaced
	clean, err := c.editJSON(s, depth)
	if err != nil {
		c.replaced = was
	}
	return clean, err
}

func (c *cleaner) editJSON(s string, depth int) (string, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var edits []edit
	stack := []*frame{{}}
	for any := false; ; any = true {
		before := int(dec.InputOffset())
		tok, err := dec.Token()
		if err == io.EOF {
			if !any || len(stack) > 1 {
				return "", io.ErrUnexpectedEOF
			}
			break
		}
		if err != nil {
			return "", err
		}
		end := int(dec.InputOffset())
		start := before + len(s[before:end]) - len(strings.TrimLeft(s[before:end], " \t\r\n,:"))
		in := stack[len(stack)-1]

		if d, ok := tok.(json.Delim); ok {
			switch d {
			case '{', '[':
				stack = append(stack, &frame{object: d == '{', secret: in.secret || in.object && isSecret(in.key)})
				in.value = false
			default:
				if in.names {
					edits = append(edits, in.values...)
					c.replaced += len(in.values)
				}
				stack = stack[:len(stack)-1]
			}
			continue
		}
		if in.object && !in.value {
			in.key, in.value = tok.(string), true
			continue
		}
		in.value = false
		text, isText := tok.(string)
		number, isNumber := tok.(json.Number)
		if !isText && !isNumber {
			// true, false, null
			continue
		}
		with := `"` + placeholder + `"`
		old := text
		if isNumber {
			with, old = "0", number.String()
		}
		done := old == "" || old == placeholder || isNumber && old == "0"
		if in.secret || in.object && secretValue(in.key, old) {
			if !done {
				edits = append(edits, edit{start, end, with})
				c.replaced++
			}
			continue
		}
		if in.object && isText {
			switch strings.ToLower(in.key) {
			case "name", "key", "field", "id", "label":
				in.names = in.names || isSecret(text)
			}
		}
		if in.object && strings.EqualFold(in.key, "value") && !done {
			// Known at the object's end; its text is cleaned now, in case
			in.values = append(in.values, edit{start, end, with})
		}
		if !isText {
			continue
		}
		if clean := c.text(text, depth+1); clean != text {
			var b bytes.Buffer
			enc := json.NewEncoder(&b)
			enc.SetEscapeHTML(false)
			enc.Encode(clean)
			edits = append(edits, edit{start, end, strings.TrimSuffix(b.String(), "\n")})
		}
	}
	return apply(s, edits), nil
}

// apply makes the edits. Of two in one place, the last wins: an object's
// values are only known to be secrets after their text was cleaned.
func apply(s string, edits []edit) string {
	at := map[int]edit{}
	var starts []int
	for _, e := range edits {
		if _, ok := at[e.start]; !ok {
			starts = append(starts, e.start)
		}
		at[e.start] = e
	}
	slices.Sort(starts)
	var b strings.Builder
	last := 0
	for _, i := range starts {
		b.WriteString(s[last:i] + at[i].with)
		last = at[i].end
	}
	return b.String() + s[last:]
}
