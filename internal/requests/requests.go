// Package requests reads the requests docktrine waf check gives to a
// gateway, from a browser's recording (HAR), a list or an API description
// (OpenAPI 3), and takes out the secrets in them, on the machine the file is
// on. What users are told: "Checking before a release" in
// docs/firewall.md.
package requests

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/http/httpguts"
)

// Request is a request as the gateway's check takes it (CheckRequest in
// lb/docktrine/wafcheck.go), and as lists have them.
type Request struct {
	Name   string `json:"name"`
	Method string `json:"method"`
	// Raw, encodings and all
	Target  string            `json:"target"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
	// A body that isn't text, instead of Body
	BodyBase64 []byte `json:"body_base64,omitempty"`
	// HTTP/1.1, HTTP/2.0, HTTP/3.0, or empty when the file doesn't say
	Protocol string `json:"protocol,omitempty"`
	// The browser saved the body with bytes missing or replaced, as Chrome
	// does with files: what it gets may differ from the real one
	Inexact bool `json:"-"`
}

// Options say which requests to keep.
type Options struct {
	// The environment's hostnames; *.example.com is any one name under it
	Hosts []string
	// Where a recording was made, and whose requests those are
	Map []Mapping
	// The site that calls an API description's operations, as ParseOrigin
	// gives it, or empty
	From string
}

// Mapping takes a host of a recording, with its port, for one of Hosts.
type Mapping struct{ From, To string }

// ParseMapping reads "localhost:5173=shop.example.com".
func ParseMapping(s string) (Mapping, error) {
	from, to, ok := strings.Cut(s, "=")
	from, to = plainHost(from), plainHost(to)
	if !ok || from == "" || to == "" {
		return Mapping{}, fmt.Errorf("%q isn't like localhost:5173=shop.example.com", s)
	}
	return Mapping{from, to}, nil
}

func plainHost(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(strings.TrimPrefix(s, "http://"), "https://")
	s = strings.TrimSuffix(s, "/")
	if !validHost(s) {
		return ""
	}
	return s
}

func validHost(s string) bool {
	return s != "" && httpguts.ValidHostHeader(s) && !strings.ContainsAny(s, "/?#@=, ")
}

// What a file is.
const (
	KindRecording   = "recording"
	KindList        = "list"
	KindDescription = "description"
)

// Result is what was read, and all that was left out or changed.
type Result struct {
	Kind string
	// In the file's order
	Requests []Request
	// Requests to other hosts, by host, port included
	Elsewhere map[string]int
	// Entries that never go to a server: data:, blob:, extensions
	NotHTTP int
	// Of a recording: exactly like one before, and static files past the
	// first of a directory and extension
	Repeats, Static int
	// Requests that should be checked and can't be: a check with one of
	// these mustn't say that all passed
	Unread []Unread
	// Values replaced by a placeholder, and Cookie headers dropped
	Secrets, Cookies int
	// Of a description: requests without some of their optional values,
	// which were too many for one
	Partial int
}

// Unread is a request that can't be checked, and why.
type Unread struct{ Name, Why string }

// Why a request couldn't be read.
const (
	WhyNoBody     = "the recording doesn't have its body"
	WhyCompressed = "its body is compressed, so secrets in it can't be found"
	WhyForm       = "its form can't be read, so secrets in it can't be found"
	WhyMalformed  = "it isn't a valid request"
	WhyLimit      = "past the most one check takes: 1000 requests and 8 MB"
)

// Bounds. The gateway takes 1000 requests in 8 MiB of JSON, and the route's
// settings are in there too. A recording is mostly responses.
const (
	MaxRequests = 1000
	MaxBytes    = 8<<20 - 256<<10
	maxFile     = 256 << 20
	maxEntries  = 50000
	maxName     = 100
)

var (
	// ErrUnknown is a file that's none of the kinds.
	ErrUnknown = errors.New("neither a recording (HAR), a list of requests nor an API description (OpenAPI 3)")
	errTooBig  = fmt.Errorf("over %d MB", maxFile>>20)
)

// Read reads a recording, a list or an API description; its content says
// which it is.
func Read(r io.Reader, o Options) (*Result, error) { return readUpTo(maxFile, r, o) }

func readUpTo(limit int64, r io.Reader, o Options) (*Result, error) {
	rd, err := newReader(o)
	if err != nil {
		return nil, err
	}
	in := bufio.NewReader(&bounded{r, limit})
	if bom, _ := in.Peek(3); bytes.Equal(bom, []byte("\xef\xbb\xbf")) {
		in.Discard(3)
	}
	start, _ := in.Peek(512)
	if start = bytes.TrimLeft(start, " \t\r\n"); len(start) > 0 && start[0] != '{' && start[0] != '[' {
		if err := rd.readYAML(in); err != nil {
			return nil, err
		}
		return rd.out, nil
	}
	rd.kept = &kept{}
	err = rd.read(json.NewDecoder(io.TeeReader(in, rd.kept)))
	if errors.Is(err, errDescription) {
		err = rd.readJSON(in)
	}
	if err != nil {
		return nil, err
	}
	return rd.out, nil
}

// bounded fails past n bytes, where io.LimitReader would look like the end.
type bounded struct {
	r io.Reader
	n int64
}

func (b *bounded) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if b.n -= int64(n); b.n < 0 {
		return 0, errTooBig
	}
	return n, err
}

type reader struct {
	hosts map[string]bool
	maps  map[string]string
	// The first of Hosts that's a name, for lists without a Host
	host string
	out  *Result
	seen map[string]bool
	size int
	// The start of a JSON file, until it's known what it is
	kept *kept
	from string
}

func newReader(o Options) (*reader, error) {
	rd := &reader{hosts: map[string]bool{}, maps: map[string]string{}, seen: map[string]bool{}, from: o.From,
		out: &Result{Elsewhere: map[string]int{}}}
	for _, h := range o.Hosts {
		h = strings.ToLower(h)
		rd.hosts[h] = true
		if rd.host == "" && !strings.HasPrefix(h, "*.") {
			rd.host = h
		}
	}
	if len(rd.hosts) == 0 {
		return nil, errors.New("no hostnames to check requests for")
	}
	for _, m := range o.Map {
		if !rd.ours(m.To) {
			return nil, fmt.Errorf("%s isn't one of the hostnames: %s", m.To, strings.Join(o.Hosts, ", "))
		}
		if to, ok := rd.maps[m.From]; ok && to != m.To {
			return nil, fmt.Errorf("%s is mapped to both %s and %s", m.From, to, m.To)
		}
		rd.maps[m.From] = m.To
	}
	return rd, nil
}

// ours says whether a host, with or without a port, is the environment's.
func (rd *reader) ours(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(host, ".")
	_, parent, _ := strings.Cut(host, ".")
	return rd.hosts[host] || rd.hosts["*."+parent]
}

// read goes through the file without keeping it: a recording's responses can
// be hundreds of megabytes.
func (rd *reader) read(dec *json.Decoder) error {
	tok, err := dec.Token()
	switch {
	case errors.Is(err, errTooBig):
		return err
	case err != nil:
		return ErrUnknown
	case tok == json.Delim('['):
		rd.kept.drop()
		return rd.readList(dec)
	case tok != json.Delim('{'):
		return ErrUnknown
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return err
		}
		switch key {
		case "openapi", "swagger":
			return errDescription
		case "log":
			rd.kept.drop()
			return rd.readLog(dec)
		case "requests":
			rd.kept.drop()
			if err := open(dec, '['); err != nil {
				return ErrUnknown
			}
			return rd.readList(dec)
		}
		if err := dec.Decode(new(skipped)); err != nil {
			return fmt.Errorf("reading it: %w", err)
		}
	}
	return ErrUnknown
}

// skipped takes any value and keeps nothing.
type skipped struct{}

func (*skipped) UnmarshalJSON([]byte) error { return nil }

func open(dec *json.Decoder, d json.Delim) error {
	tok, err := dec.Token()
	if err == nil && tok != d {
		err = fmt.Errorf("%v where %v should be", tok, d)
	}
	return err
}

// readList reads a list's requests, after its [. What's wrong in one is an
// error: a person wrote it, and can put it right.
func (rd *reader) readList(dec *json.Decoder) error {
	rd.out.Kind = KindList
	dec.DisallowUnknownFields()
	for i := 1; dec.More(); i++ {
		if i > maxEntries {
			return fmt.Errorf("over %d requests", maxEntries)
		}
		var q Request
		if err := dec.Decode(&q); err != nil {
			return fmt.Errorf("request %d: %w", i, err)
		}
		bad := func(why string) error {
			return fmt.Errorf("request %d (%s): %s", i, shorten(cmp.Or(q.Name, "no name")), why)
		}
		if q.Method == "" || q.Target == "" {
			return bad("needs a method and a target")
		}
		if len(q.BodyBase64) > 0 && q.Body != "" {
			return bad("body or body_base64, not both")
		}
		if q.Protocol != "" && !slices.Contains([]string{"HTTP/1.1", "HTTP/2.0", "HTTP/3.0"}, q.Protocol) {
			return bad("protocol must be HTTP/1.1, HTTP/2.0 or HTTP/3.0")
		}
		body, host := []byte(q.Body), rd.host
		if len(q.BodyBase64) > 0 {
			body = q.BodyBase64
		}
		var headers []header
		for _, k := range slices.Sorted(maps.Keys(q.Headers)) {
			if strings.EqualFold(k, "Host") {
				host = strings.ToLower(q.Headers[k])
				continue
			}
			headers = append(headers, header{k, q.Headers[k]})
		}
		if host == "" {
			return bad("needs a Host header, since the hostnames are only wildcards")
		}
		if why := rd.add(q, host, headers, body); why != "" {
			return bad(why)
		}
	}
	if _, err := dec.Token(); err != nil {
		return fmt.Errorf("reading the list: %w", err)
	}
	return nil
}

type header struct{ Name, Value string }

// Of one connection, not of the request: HTTP/2 has none, though Firefox
// writes one down
var hopByHop = []string{"connection", "keep-alive", "proxy-connection", "transfer-encoding", "upgrade"}

// add cleans a request and keeps it, if it's one to keep. It returns why when
// it's malformed. q has its name, method, target and protocol.
func (rd *reader) add(q Request, host string, headers []header, body []byte) (why string) {
	if to, ok := rd.maps[host]; ok {
		host = to
	}
	if !rd.ours(host) {
		rd.out.Elsewhere[host]++
		return ""
	}
	c := &cleaner{}
	fail := func(why string) string {
		rd.out.Unread = append(rd.out.Unread, Unread{rd.name(q), why})
		return ""
	}
	target := escapeTarget(q.Target)
	if !httpguts.ValidHeaderFieldName(q.Method) || !validHost(host) ||
		!strings.HasPrefix(target, "/") && !(target == "*" && q.Method == "OPTIONS") {
		return WhyMalformed
	}
	q.Target = c.target(target)
	if q.Name == "" {
		q.Name = rd.name(q)
	}
	if len(body) > MaxBytes {
		return fail(WhyLimit)
	}

	kept := map[string]string{"Host": host}
	spelled := map[string]string{"host": "Host"}
	contentType, cookies := "", 0
	for _, h := range headers {
		low := strings.ToLower(h.Name)
		switch {
		case strings.HasPrefix(h.Name, ":") || low == "host":
			continue
		case low == "cookie" || low == "cookie2" || low == "set-cookie":
			cookies = 1
			continue
		case low == "content-length" && len(body) > 0:
			// The gateway counts it itself, and cleaning changes it
			continue
		case q.Protocol != "" && q.Protocol != "HTTP/1.1" && slices.Contains(hopByHop, low):
			continue
		case !httpguts.ValidHeaderFieldName(h.Name) || !httpguts.ValidHeaderFieldValue(h.Value):
			return WhyMalformed
		case low == "content-type":
			contentType = h.Value
		case low == "content-encoding" && len(body) > 0 && !strings.EqualFold(strings.TrimSpace(h.Value), "identity"):
			return fail(WhyCompressed)
		}
		v := c.header(low, rd.mapped(h.Value))
		if name, ok := spelled[low]; ok {
			kept[name] += ", " + v
			continue
		}
		spelled[low], kept[h.Name] = h.Name, v
	}
	q.Headers = kept
	body, ok := c.body(body, contentType)
	if !ok {
		return fail(WhyForm)
	}
	q.Body, q.BodyBase64 = "", nil
	if utf8.Valid(body) {
		q.Body = string(body)
	} else {
		q.BodyBase64 = body
	}

	if rd.out.Kind == KindRecording {
		// Maps are written in order, so equal requests are equal here
		same := q
		same.Name = ""
		key, _ := json.Marshal(same)
		if rd.seen[string(key)] {
			rd.out.Repeats++
			return ""
		}
		rd.seen[string(key)] = true
		if kind := staticKind(q); kind != "" {
			if rd.seen[kind] {
				rd.out.Static++
				return ""
			}
			rd.seen[kind] = true
		}
	}
	size, err := json.Marshal(q)
	if err != nil || rd.size+len(size)+1 > MaxBytes || len(rd.out.Requests) >= MaxRequests {
		return fail(WhyLimit)
	}
	rd.size += len(size) + 1
	rd.out.Requests = append(rd.out.Requests, q)
	rd.out.Secrets += c.replaced
	rd.out.Cookies += cookies
	return ""
}

// name is what to call a request that has no name of its own. The path only,
// cleaned: names are printed and stored.
func (rd *reader) name(q Request) string {
	if q.Name != "" {
		return shorten(q.Name)
	}
	path, _, _ := strings.Cut(new(cleaner).target(escapeTarget(q.Target)), "?")
	if !httpguts.ValidHeaderFieldName(q.Method) {
		return shorten(path)
	}
	return shorten(q.Method + " " + path)
}

func shorten(s string) string {
	if len(s) <= maxName {
		return s
	}
	return strings.ToValidUTF8(s[:maxName], "") + "…"
}

// mapped changes a header that is an address, such as Origin and Referer,
// from a mapped host to the one it stands for. Those are on HTTPS.
func (rd *reader) mapped(v string) string {
	_, rest, ok := strings.Cut(v, "://")
	if !ok || len(rd.maps) == 0 || !webAddress.MatchString(v) {
		return v
	}
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	if to, ok := rd.maps[strings.ToLower(rest[:end])]; ok {
		return "https://" + to + rest[end:]
	}
	return v
}

var webAddress = regexp.MustCompile(`(?i)^https?://`)

// escapeTarget encodes what a browser never sends as it is, for recordings
// that show addresses the way people read them.
func escapeTarget(s string) string {
	var b strings.Builder
	for i := range len(s) {
		if c := s[i]; c <= ' ' || c >= 0x7f {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

var (
	plainTarget = regexp.MustCompile(`^(/[A-Za-z0-9_-][A-Za-z0-9._-]*)+(\?[A-Za-z0-9._=&-]*)?$`)
	staticFile  = regexp.MustCompile(`(?i)^(.*/)[^/]*(\.(?:js|mjs|css|map|png|jpe?g|gif|webp|avif|svg|ico|woff2?|ttf|otf|eot|mp4|webm|mp3))$`)
)

// staticKind is the same for files the rules can't tell apart: in one
// directory, with one extension and nothing odd in the address.
func staticKind(q Request) string {
	path, _, _ := strings.Cut(q.Target, "?")
	m := staticFile.FindStringSubmatch(path)
	if q.Method != "GET" || q.Body != "" || q.BodyBase64 != nil || m == nil ||
		!plainTarget.MatchString(q.Target) || strings.Contains(q.Target, "..") {
		return ""
	}
	return strings.Join([]string{"static", q.Headers["Host"], m[1], strings.ToLower(m[2])}, " ")
}

// Write writes requests as a list that Read takes.
func Write(w io.Writer, qs []Request) error {
	if qs == nil {
		qs = []Request{}
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(map[string]any{"requests": qs})
}
