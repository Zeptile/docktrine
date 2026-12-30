package requests

import (
	"bytes"
	"cmp"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/Zeptile/docktrine/internal/exclusions"
)

// An API description (OpenAPI 3): a request for each operation, with its
// examples or made-up values. What it can't make one for is in Unread.

const (
	// The largest public ones are under 15 MB
	maxDescription = 32 << 20
	// Of a path parameter with fixed values, how many are tried
	maxEnum = 10
	// What a client that isn't a program of its own sends
	userAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	// An ID that's still seen as one with something around it, as in {id}.json
	madeID   = "3f2b8c1d-5a7e-4c9b-8d6f-0e1a2b3c4d5e"
	boundary = "----WebKitFormBoundaryMadeByDocktrine"
)

var (
	// Found while reading JSON: it has to be read whole
	errDescription = errors.New("an API description")
	errLarge       = fmt.Errorf("an API description over %d MB", maxDescription>>20)
	errSwagger     = errors.New("an API description in Swagger 2: only OpenAPI 3 is read, so convert it first")

	describes = regexp.MustCompile(`(?m)^["']?(?:openapi|swagger)["']?[ \t]*:`)
)

// kept is what was read of a file so far, up to a description's size.
type kept struct {
	b    []byte
	over bool
}

func (k *kept) Write(p []byte) (int, error) {
	if len(k.b)+len(p) > maxDescription {
		k.drop()
	}
	if !k.over {
		k.b = append(k.b, p...)
	}
	return len(p), nil
}

func (k *kept) drop() { k.b, k.over = nil, true }

// ParseOrigin reads --from: the address of a site, without a path.
func ParseOrigin(s string) (string, error) {
	text := strings.TrimSpace(s)
	if !strings.Contains(text, "://") {
		text = "https://" + text
	}
	u, err := url.Parse(text)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || !validHost(u.Host) || u.User != nil ||
		strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%q isn't a site's address like https://shop.example.com", s)
	}
	return u.Scheme + "://" + serverHost(u), nil
}

// serverHost is an address' host as a client sends it: without a default port.
func serverHost(u *url.URL) string {
	host := strings.ToLower(u.Host)
	if port := u.Port(); u.Scheme == "https" && port == "443" || u.Scheme == "http" && port == "80" {
		host = strings.TrimSuffix(host, ":"+port)
	}
	return host
}

func (rd *reader) readJSON(rest io.Reader) error {
	if rd.kept.over {
		return errLarge
	}
	root, err := jsonTree(&bounded{io.MultiReader(bytes.NewReader(rd.kept.b), rest), maxDescription})
	rd.kept.drop()
	switch {
	case errors.Is(err, errTooBig):
		return errLarge
	case err != nil:
		return fmt.Errorf("reading the API description: %w", err)
	}
	return rd.describe(root)
}

func (rd *reader) readYAML(r io.Reader) error {
	b, err := io.ReadAll(io.LimitReader(r, maxDescription+1))
	switch {
	case err != nil:
		return err
	case !describes.Match(b):
		return ErrUnknown
	case len(b) > maxDescription:
		return errLarge
	}
	root, err := yamlTree(b)
	if err != nil {
		return fmt.Errorf("reading the API description: %w", err)
	}
	return rd.describe(root)
}

type description struct{ root *node }

// operation is one method of one path, and what can be put in it.
type operation struct {
	method, path string
	host, base   string
	params       []parameter
	bodies       []body
	// Of its security scheme
	headers []header
	query   string
	partial bool
}

func (op *operation) name() string { return op.method + " " + op.path }

type parameter struct {
	name, in, style string
	explode         bool
	// The first is what's sent while others are tried
	values []*node
}

type body struct {
	kind  string
	bytes []byte
	// What tells it from the operation's others
	label   string
	partial bool
}

var methods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace", "query"}

func (rd *reader) describe(root *node) error {
	rd.out.Kind = KindDescription
	version := root.get("openapi")
	switch {
	case version == nil && root.get("swagger") != nil:
		return errSwagger
	case version == nil:
		return ErrUnknown
	case !strings.HasPrefix(version.text(), "3."):
		return fmt.Errorf("an API description in OpenAPI %s: only 3 is read", shorten(version.text()))
	}
	d := &description{root}
	var ops []*operation
	found := 0
	paths := root.get("paths")
	if paths != nil {
		for _, path := range paths.keys {
			if !strings.HasPrefix(path, "/") {
				// x-...
				continue
			}
			item, err := d.resolve(paths.fields[path])
			if err != nil {
				found++
				rd.unread(path, err)
				continue
			}
			each := func(method string, n *node) error {
				found++
				if found > maxEntries {
					return fmt.Errorf("over %d operations", maxEntries)
				}
				op := &operation{method: method, path: path}
				if err := rd.server(d, op, n, item); err != nil {
					return err
				}
				if err := rd.prepare(d, op, n, item); err != nil {
					rd.unread(op.name(), err)
					return nil
				}
				ops = append(ops, op)
				return nil
			}
			for _, k := range item.keys {
				if slices.Contains(methods, k) && item.fields[k].object() {
					if err := each(strings.ToUpper(k), item.fields[k]); err != nil {
						return err
					}
				}
			}
			if more := item.get("additionalOperations"); more != nil {
				for _, k := range more.keys {
					if err := each(k, more.fields[k]); err != nil {
						return err
					}
				}
			}
		}
	}
	if found == 0 {
		return errors.New("an API description without any operation")
	}
	// One request of each first: past the limits it's the variations that
	// are missing, not operations
	for _, op := range ops {
		rd.send(op, op.first(), 0, "")
	}
	for _, op := range ops {
		for i := 1; i < len(op.bodies); i++ {
			rd.send(op, op.first(), i, op.bodies[i].label)
		}
		for i, p := range op.params {
			for j, v := range p.values[1:] {
				values := op.first()
				values[i] = v
				rd.send(op, values, 0, fmt.Sprintf("value %d of %s", j+2, p.name))
			}
		}
	}
	return nil
}

func (rd *reader) unread(name string, err error) {
	rd.out.Unread = append(rd.out.Unread, Unread{shorten(name), err.Error()})
}

func (op *operation) first() []*node {
	out := make([]*node, len(op.params))
	for i, p := range op.params {
		out[i] = p.values[0]
	}
	return out
}

// server finds where an operation is: at the first of its servers that's the
// environment's, or else at another host, which add leaves out.
func (rd *reader) server(d *description, op *operation, places ...*node) error {
	var servers *node
	for _, n := range append(places, d.root) {
		if servers = n.get("servers"); servers != nil && len(servers.items) > 0 {
			break
		}
	}
	list := []*node{newObject()}
	if servers != nil && len(servers.items) > 0 {
		list = servers.items
	}
	for i, s := range list {
		address := s.str("url")
		if vars := s.get("variables"); vars != nil {
			for _, k := range vars.keys {
				v := vars.fields[k].get("default")
				if v == nil {
					if enum := vars.fields[k].get("enum"); enum != nil && len(enum.items) > 0 {
						v = enum.items[0]
					}
				}
				if v != nil {
					address = strings.ReplaceAll(address, "{"+k+"}", v.text())
				}
			}
		}
		host, base := "", ""
		if scheme, rest, ok := strings.Cut(address, "://"); ok {
			host, base, _ = strings.Cut(rest, "/")
			host = serverHost(&url.URL{Scheme: strings.ToLower(scheme), Host: host})
		} else if rest, ok := strings.CutPrefix(address, "//"); ok {
			host, base, _ = strings.Cut(rest, "/")
			host = strings.ToLower(host)
		} else {
			// Relative to where the description is, which is the app
			if host, base = rd.host, strings.TrimPrefix(address, "."); host == "" {
				return errors.New("its server has no hostname, and the environment's are only wildcards")
			}
		}
		base, _, _ = strings.Cut(base, "?")
		base, _, _ = strings.Cut(base, "#")
		if base = strings.Trim(base, "/"); base != "" {
			base = "/" + base
		}
		_, mapped := rd.maps[host]
		ours := mapped || rd.ours(host)
		if i == 0 || ours {
			op.host, op.base = host, base
		}
		if ours {
			break
		}
	}
	return nil
}

func (rd *reader) prepare(d *description, op *operation, n, item *node) error {
	// An operation's own parameters go before its path's
	seen := map[string]bool{}
	for _, from := range []*node{n.get("parameters"), item.get("parameters")} {
		if from == nil {
			continue
		}
		for _, p := range from.items {
			p, err := d.resolve(p)
			if err != nil {
				return err
			}
			name, in := p.str("name"), p.str("in")
			if seen[in+" "+name] || name == "" && in != "querystring" {
				continue
			}
			seen[in+" "+name] = true
			if in == "cookie" || in == "header" && slices.Contains([]string{"accept", "content-type", "authorization", "cookie", "host"}, strings.ToLower(name)) {
				continue
			}
			made, err := d.param(op, p, name, in)
			if err != nil {
				return fmt.Errorf("parameter %s: %w", cmp.Or(name, in), err)
			}
			op.params = append(op.params, made)
		}
	}
	d.security(op, n)
	b, err := d.resolve(n.get("requestBody"))
	if err != nil {
		return err
	}
	content := b.get("content")
	if content == nil || len(content.keys) == 0 {
		return nil
	}
	for _, kind := range content.keys {
		media, err := d.resolve(content.fields[kind])
		if err == nil {
			var made []body
			if made, err = d.bodies(kind, media); err == nil {
				op.bodies = append(op.bodies, made...)
				continue
			}
		}
		if len(content.keys) == 1 {
			return err
		}
		rd.unread(op.name()+" ("+kind+")", err)
	}
	if len(op.bodies) == 0 {
		return errors.New("none of its bodies can be made")
	}
	return nil
}

// examples are those next to a schema, of a parameter or a body.
func (d *description) examples(n *node) (values []*node, names []string) {
	copied := 0
	add := func(name string, v *node) {
		if v == nil {
			return
		}
		if v, err := copyNode(v, &copied, 0); err == nil {
			values, names = append(values, v), append(names, name)
		}
	}
	add("", n.get("example"))
	if all := n.get("examples"); all.object() {
		for _, k := range all.keys {
			// A broken one has no value
			e, err := d.resolve(all.fields[k])
			if err != nil {
				continue
			}
			v := e.get("value")
			if v == nil {
				v = e.get("dataValue")
			}
			add(k, v)
		}
	}
	return values, names
}

func (d *description) param(op *operation, n *node, name, in string) (parameter, error) {
	p := parameter{name: name, in: in, style: n.str("style")}
	if p.style == "" {
		p.style = "simple"
		if in == "query" {
			p.style = "form"
		}
	}
	p.explode = p.style == "form"
	if v, ok := n.flag("explode"); ok {
		p.explode = v
	}
	schema := n.get("schema")
	values, _ := d.examples(n)
	if content := n.get("content"); content != nil && len(content.keys) > 0 {
		media, err := d.resolve(content.fields[content.keys[0]])
		if err != nil {
			return p, err
		}
		schema = media.get("schema")
		if more, _ := d.examples(media); len(more) > 0 {
			values = more
		}
		if in != "querystring" {
			// Always one value, whatever is in it
			p.style = "content"
		}
	}
	fixed := false
	if in == "path" && len(values) == 0 {
		values, fixed = d.fixed(schema)
	}
	made := false
	if len(values) == 0 {
		made = !d.hasValue(schema)
		v, cut, err := d.sample(schema, name, -1)
		if err != nil {
			return p, err
		}
		op.partial = op.partial || cut
		values = []*node{v}
	}
	if in == "path" && !fixed {
		values = ids(op, p, values, made)
	}
	p.values = values
	return p, nil
}

// hasValue says whether a schema gives a value itself.
func (d *description) hasValue(schema *node) bool {
	sh := newShape()
	return (&sampler{d: d}).gather(schema, sh, 0) == nil && sh.given(sh.kind()) != nil
}

// fixed is what a path parameter can only be, by its schema.
func (d *description) fixed(schema *node) ([]*node, bool) {
	sh := newShape()
	if (&sampler{d: d}).gather(schema, sh, 0) != nil {
		return nil, false
	}
	var values []*node
	if c := sh.words["const"]; c != nil && c.kind == isScalar {
		values = []*node{c}
	} else if enum := sh.words["enum"]; enum != nil {
		for _, v := range enum.items {
			if v.kind == isScalar && v.text() != "" && len(values) < maxEnum {
				values = append(values, v)
			}
		}
	}
	return values, len(values) > 0
}

// ids puts a value first that's seen as an ID, so that an exclusion is for
// the path before it: one for /classes/yoga wouldn't cover the other classes.
// made says that the value is made up, so no better than another.
func ids(op *operation, p parameter, values []*node, made bool) []*node {
	segment := "{" + p.name + "}"
	for s := range strings.SplitSeq(op.path, "/") {
		if strings.Contains(s, segment) {
			segment = s
		}
	}
	isID := func(v *node) bool {
		path := "/x/" + templated.ReplaceAllLiteralString(strings.ReplaceAll(segment, "{"+p.name+"}", p.text(v)), "text")
		return exclusions.Fold([]string{path})[path] == "/x/"
	}
	if i := slices.IndexFunc(values, isID); i >= 0 {
		id := values[i]
		return append([]*node{id}, slices.Delete(slices.Clone(values), i, i+1)...)
	}
	id := scalarNode(pathPlaceholder)
	if !isID(id) {
		id = scalarNode(madeID)
	}
	if made {
		return []*node{id}
	}
	return append([]*node{id}, slices.DeleteFunc(slices.Clone(values), func(v *node) bool { return p.text(v) == "" })...)
}

// text is a parameter's value where it can only be one: in a path or a header.
func (p parameter) text(v *node) string {
	if p.style == "content" {
		if v.kind == isScalar {
			return v.text()
		}
		return v.json()
	}
	between := ","
	prefix := ""
	switch p.style {
	case "label":
		prefix = "."
		if p.explode {
			between = "."
		}
	case "matrix":
		prefix = ";" + p.name + "="
		if p.explode && v.kind == isArray {
			between = prefix
		} else if p.explode && v.kind == isObject {
			prefix, between = ";", ";"
		}
	}
	var parts []string
	switch v.kind {
	case isScalar:
		parts = []string{v.text()}
	case isArray:
		for _, i := range v.items {
			parts = append(parts, plain(i))
		}
	case isObject:
		for _, k := range v.keys {
			if p.explode {
				parts = append(parts, k+"="+plain(v.fields[k]))
			} else {
				parts = append(parts, k, plain(v.fields[k]))
			}
		}
	}
	return prefix + strings.Join(parts, between)
}

// plain is a value inside another, where only text can be.
func plain(v *node) string {
	if v.kind == isScalar {
		return v.text()
	}
	return v.json()
}

// pairs are the fields a value has in a query or a form.
func pairs(name string, v *node, style string, explode bool) []string {
	field := func(name, value string) string { return url.QueryEscape(name) + "=" + url.QueryEscape(value) }
	switch {
	case v.kind == isScalar || style == "content":
		return []string{field(name, plain(v))}
	case style == "deepObject":
		var out []string
		for _, k := range v.keys {
			out = append(out, pairs(name+"["+k+"]", v.fields[k], style, explode)...)
		}
		for i, item := range v.items {
			key := name + "[]"
			if item.kind != isScalar {
				key = fmt.Sprintf("%s[%d]", name, i)
			}
			out = append(out, pairs(key, item, style, explode)...)
		}
		return out
	case v.kind == isObject && explode:
		var out []string
		for _, k := range v.keys {
			out = append(out, field(k, plain(v.fields[k])))
		}
		return out
	case v.kind == isArray && explode:
		var out []string
		for _, item := range v.items {
			out = append(out, field(name, plain(item)))
		}
		return out
	}
	between := map[string]string{"spaceDelimited": " ", "pipeDelimited": "|"}[style]
	return []string{field(name, strings.ReplaceAll(parameter{style: "simple"}.text(v), ",", cmp.Or(between, ",")))}
}

// security adds what the first way to sign in sends. What's in it is a
// placeholder, as in a cleaned recording.
func (d *description) security(op *operation, n *node) {
	list := n.get("security")
	if list == nil {
		list = d.root.get("security")
	}
	if list == nil {
		return
	}
	for _, one := range list.items {
		if len(one.keys) == 0 {
			continue
		}
		for _, k := range one.keys {
			s, err := d.resolve(d.root.get("components").get("securitySchemes").get(k))
			if err != nil {
				continue
			}
			switch kind := s.str("type"); {
			case kind == "apiKey" && s.str("in") == "header":
				op.headers = append(op.headers, header{s.str("name"), placeholder})
			case kind == "apiKey" && s.str("in") == "query":
				op.query = url.QueryEscape(s.str("name")) + "=" + placeholder
			case kind == "http" && strings.EqualFold(s.str("scheme"), "basic"):
				op.headers = append(op.headers, header{"Authorization", "Basic " + placeholder})
			case kind == "http" || kind == "oauth2" || kind == "openIdConnect":
				op.headers = append(op.headers, header{"Authorization", "Bearer " + placeholder})
			}
		}
		return
	}
}

// bodies are an operation's in one content type: its examples, and made ones
// for each way to write it. With examples, only those that have a name in
// them that no example has.
func (d *description) bodies(kind string, media *node) ([]body, error) {
	var out []body
	schema := media.get("schema")
	add := func(label string, v *node, cut bool) error {
		kind := concrete(kind, v)
		b, err := d.encode(kind, media, v)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(out, func(o body) bool { return o.kind == kind && bytes.Equal(o.bytes, b) }) {
			return nil
		}
		out = append(out, body{kind, b, strings.TrimSpace(kind + " " + label), cut})
		return nil
	}
	names := map[string]bool{}
	examples, labels := d.examples(media)
	for i, v := range examples {
		if text, ok := v.scalar.(string); ok && isJSONType(kind) && !d.isText(schema) {
			// Written as JSON in text, as many do
			if tree, err := jsonTree(strings.NewReader(text)); err == nil {
				v = tree
			}
		}
		if err := add(labels[i], v, false); err != nil {
			return nil, err
		}
		nested(v, "", names)
	}
	if schema == nil && len(out) > 0 {
		return out, nil
	}
	ways := d.alternatives(schema)
	var failed error
	for i := range max(1, ways) {
		pick, label := -1, ""
		if ways > 1 {
			pick, label = i, fmt.Sprintf("form %d", i+1)
		}
		v, cut, err := d.sample(schema, "", pick)
		if err != nil {
			failed = err
			continue
		}
		mine := map[string]bool{}
		nested(v, "", mine)
		isNew := false
		for name := range mine {
			isNew = isNew || !names[name]
		}
		if len(examples) > 0 && !isNew {
			continue
		}
		if err := add(label, v, cut); err != nil {
			return nil, err
		}
	}
	if len(out) == 0 {
		return nil, failed
	}
	return out, nil
}

// isText says whether a schema is for text, so that JSON in it is just that.
func (d *description) isText(schema *node) bool {
	sh := newShape()
	return (&sampler{d: d}).gather(schema, sh, 0) == nil && sh.kind() == "string"
}

// nested collects the names in a value, with those they're under.
func nested(v *node, under string, into map[string]bool) {
	for _, k := range v.keys {
		into[under+"."+k] = true
		nested(v.fields[k], under+"."+k, into)
	}
	for _, i := range v.items {
		nested(i, under, into)
	}
}

// concrete is a content type a client can send, for one such as image/*.
func concrete(kind string, v *node) string {
	main, sub, _ := strings.Cut(kind, "/")
	if !strings.HasPrefix(sub, "*") {
		return kind
	}
	switch main {
	case "text":
		return "text/plain"
	case "image":
		return "image/png"
	case "*", "application":
		if v.file {
			return "application/octet-stream"
		}
		return "application/json"
	}
	return main + "/octet-stream"
}

func mediaType(kind string) string {
	if t, _, err := mime.ParseMediaType(kind); err == nil {
		return t
	}
	t, _, _ := strings.Cut(strings.ToLower(kind), ";")
	return strings.TrimSpace(t)
}

func isJSONType(kind string) bool {
	t := mediaType(kind)
	return strings.HasSuffix(t, "/json") || strings.HasSuffix(t, "+json")
}

func (d *description) encode(kind string, media, v *node) ([]byte, error) {
	t := mediaType(kind)
	_, isText := v.scalar.(string)
	switch {
	case isJSONType(kind):
		return []byte(v.json()), nil
	case t == "application/x-www-form-urlencoded" && v.kind == isObject:
		var out []string
		for _, k := range v.keys {
			style, explode := "form", true
			enc := media.get("encoding").get(k)
			if s := enc.str("style"); s != "" {
				style = s
			}
			if e, ok := enc.flag("explode"); ok {
				explode = e
			}
			if v.fields[k].kind == isObject && style == "form" {
				style = "content"
			}
			out = append(out, pairs(k, v.fields[k], style, explode)...)
		}
		return []byte(strings.Join(out, "&")), nil
	case t == "multipart/form-data" && v.kind == isObject:
		return multipartBody(media, v), nil
	case v.file || isText:
		return []byte(v.text()), nil
	case t == "application/x-www-form-urlencoded" || strings.HasPrefix(t, "multipart/"):
		return nil, fmt.Errorf("its %s body can't be made from its schema", shorten(t))
	case strings.HasSuffix(t, "/xml") || strings.HasSuffix(t, "+xml"):
		schema := media.get("schema")
		root := schema.get("xml").str("name")
		if to, err := d.resolve(schema); err == nil && root == "" {
			ref := schema.str("$ref")
			root = cmp.Or(to.get("xml").str("name"), ref[strings.LastIndex(ref, "/")+1:], "root")
		}
		var b bytes.Buffer
		b.WriteString(xml.Header)
		writeXML(&b, root, v)
		return b.Bytes(), nil
	}
	return []byte(plain(v)), nil
}

func multipartBody(media, v *node) []byte {
	var b bytes.Buffer
	quote := strings.NewReplacer(`"`, "%22", "\r", "%0D", "\n", "%0A")
	part := func(name string, v *node, kind string) {
		fmt.Fprintf(&b, "--%s\r\nContent-Disposition: form-data; name=\"%s\"", boundary, quote.Replace(name))
		if v.file {
			b.WriteString("; filename=\"file.bin\"")
			kind = cmp.Or(kind, "application/octet-stream")
		} else if v.kind != isScalar {
			kind = cmp.Or(kind, "application/json")
		}
		if kind != "" {
			b.WriteString("\r\nContent-Type: " + kind)
		}
		b.WriteString("\r\n\r\n" + plain(v) + "\r\n")
	}
	for _, k := range v.keys {
		// image/png, image/jpeg: any of them
		kind, _, _ := strings.Cut(media.get("encoding").get(k).str("contentType"), ",")
		if strings.ContainsAny(kind, "*\r\n") {
			kind = ""
		}
		field := v.fields[k]
		if field.kind != isArray {
			part(k, field, kind)
			continue
		}
		for _, item := range field.items {
			part(k, item, kind)
		}
	}
	b.WriteString("--" + boundary + "--\r\n")
	return b.Bytes()
}

var elementName = regexp.MustCompile(`^[A-Za-z_][\w.-]*$`)

// writeXML writes a value with its members' names as elements. Names that
// only the schema's xml has aren't used.
func writeXML(b *bytes.Buffer, name string, v *node) {
	if !elementName.MatchString(name) {
		name = "item"
	}
	b.WriteString("<" + name + ">")
	for _, k := range v.keys {
		field := v.fields[k]
		if field.kind != isArray {
			writeXML(b, k, field)
			continue
		}
		for _, i := range field.items {
			writeXML(b, k, i)
		}
	}
	for _, i := range v.items {
		writeXML(b, "item", i)
	}
	if v.kind == isScalar {
		xml.EscapeText(b, []byte(v.text()))
	}
	b.WriteString("</" + name + ">")
}

var templated = regexp.MustCompile(`\{([^{}/]*)\}`)

// send puts an operation's request together, and adds it. label says what of
// it differs from the operation's first.
func (rd *reader) send(op *operation, values []*node, which int, label string) {
	inPath := map[string]string{}
	var query []string
	headers := []header{{"Accept", "*/*"}}
	agent := userAgent
	for i, p := range op.params {
		v := values[i]
		switch p.in {
		case "path":
			inPath[p.name] = url.PathEscape(p.text(v))
		case "query":
			query = append(query, pairs(p.name, v, p.style, p.explode)...)
		case "querystring":
			if v.kind != isObject {
				query = append(query, plain(v))
				continue
			}
			for _, k := range v.keys {
				query = append(query, pairs(k, v.fields[k], "form", true)...)
			}
		case "header":
			if strings.EqualFold(p.name, "User-Agent") {
				agent = p.text(v)
				continue
			}
			headers = append(headers, header{p.name, p.text(v)})
		}
	}
	// AWS has /path#Action and /?Action=...
	path, _, _ := strings.Cut(op.path, "#")
	path, own, _ := strings.Cut(path, "?")
	path = templated.ReplaceAllStringFunc(path, func(m string) string {
		if v, ok := inPath[m[1:len(m)-1]]; ok && v != "" {
			return v
		}
		return pathPlaceholder
	})
	for _, q := range []string{own, op.query} {
		if q != "" {
			query = append(query, q)
		}
	}
	target := op.base + path
	if len(query) > 0 {
		target += "?" + strings.Join(query, "&")
	}
	headers = append(append(headers, header{"User-Agent", agent}), op.headers...)
	if rd.from != "" {
		from := rd.mapped(rd.from)
		_, site, _ := strings.Cut(from, "://")
		host := cmp.Or(rd.maps[op.host], op.host)
		if site != host || op.method != "GET" && op.method != "HEAD" {
			headers = append(headers, header{"Origin", from})
		}
		headers = append(headers, header{"Referer", from + "/"})
	}
	partial := op.partial
	var content []byte
	if len(op.bodies) > 0 {
		b := op.bodies[which]
		content, partial = b.bytes, partial || b.partial
		kind := b.kind
		if mediaType(kind) == "multipart/form-data" && bytes.HasPrefix(content, []byte("--"+boundary)) {
			kind = "multipart/form-data; boundary=" + boundary
		}
		if len(content) > 0 {
			headers = append(headers, header{"Content-Type", kind})
		}
	}
	name := op.name()
	if label != "" {
		name += " (" + label + ")"
	}
	before := len(rd.out.Requests)
	if why := rd.add(Request{Name: shorten(name), Method: op.method, Target: target}, op.host, headers, content); why != "" {
		rd.unread(name, errors.New(why))
	}
	if partial && len(rd.out.Requests) > before {
		rd.out.Partial++
	}
}
