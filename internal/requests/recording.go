package requests

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

// entry is what's read of a recording's entry. Its response, the cookies, the
// parsed query and what the browser adds of its own are never looked at.
type entry struct {
	Request struct {
		Method      string   `json:"method"`
		URL         string   `json:"url"`
		HTTPVersion string   `json:"httpVersion"`
		Headers     []header `json:"headers"`
		PostData    *struct {
			MimeType string  `json:"mimeType"`
			Text     string  `json:"text"`
			Encoding string  `json:"encoding"`
			Params   []param `json:"params"`
		} `json:"postData"`
		BodySize float64 `json:"bodySize"`
	} `json:"request"`
}

type param struct {
	Name        string `json:"name"`
	Value       string `json:"value"`
	FileName    string `json:"fileName"`
	ContentType string `json:"contentType"`
}

// readLog reads a recording, from the value of its "log".
func (rd *reader) readLog(dec *json.Decoder) error {
	rd.out.Kind = KindRecording
	if err := open(dec, '{'); err != nil {
		return ErrUnknown
	}
	found := false
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return fmt.Errorf("reading the recording: %w", err)
		}
		if key != "entries" {
			if err := dec.Decode(new(skipped)); err != nil {
				return fmt.Errorf("reading the recording: %w", err)
			}
			continue
		}
		found = true
		if err := open(dec, '['); err != nil {
			return fmt.Errorf("reading the recording's entries: %w", err)
		}
		for i := 1; dec.More(); i++ {
			if i > maxEntries {
				return fmt.Errorf("over %d requests", maxEntries)
			}
			var e entry
			if err := dec.Decode(&e); err != nil {
				return fmt.Errorf("entry %d of the recording: %w", i, err)
			}
			rd.addEntry(e)
		}
		if err := open(dec, ']'); err != nil {
			return fmt.Errorf("reading the recording's entries: %w", err)
		}
	}
	// A file cut short, such as by a full disk
	if err := open(dec, '}'); err != nil {
		return fmt.Errorf("reading the recording: %w", err)
	}
	if !found {
		return ErrUnknown
	}
	return nil
}

func (rd *reader) addEntry(e entry) {
	r := e.Request
	host, target, ok := splitURL(r.URL)
	if !ok {
		rd.out.NotHTTP++
		return
	}
	q := Request{Method: r.Method, Target: target, Protocol: protocol(r.HTTPVersion)}
	length, contentType := -1, ""
	for _, h := range r.Headers {
		switch strings.ToLower(h.Name) {
		case ":authority":
			if q.Protocol == "" {
				q.Protocol = "HTTP/2.0"
			}
		case "content-length":
			if n, err := strconv.Atoi(strings.TrimSpace(h.Value)); err == nil {
				length = n
			}
		case "content-type":
			contentType = h.Value
		}
	}
	var body []byte
	missing := length > 0 || length < 0 && r.BodySize > 0
	if p := r.PostData; p != nil {
		if contentType == "" && p.MimeType != "" && (p.Text != "" || len(p.Params) > 0) {
			contentType = p.MimeType
			r.Headers = append(r.Headers, header{"Content-Type", contentType})
		}
		switch {
		case p.Text != "":
			body, q.Inexact = savedBody(p.Text, p.Encoding, length)
		case len(p.Params) > 0:
			body, q.Inexact, missing = formBody(p.Params, contentType), true, true
		}
	}
	if len(body) == 0 && missing {
		// Playwright saves no body that has a file or isn't text. Without it,
		// rules on the body find nothing, or that it's missing
		if m, ok := rd.maps[host]; ok {
			host = m
		}
		if rd.ours(host) {
			rd.out.Unread = append(rd.out.Unread, Unread{rd.name(q), WhyNoBody})
		} else {
			rd.out.Elsewhere[host]++
		}
		return
	}
	if why := rd.add(q, host, r.Headers, body); why != "" {
		rd.out.Unread = append(rd.out.Unread, Unread{rd.name(q), why})
	}
}

// splitURL takes an address apart without judging it: what's odd in it is
// what the firewall may trip on. A user, a password and what's after # aren't
// sent by browsers.
func splitURL(s string) (host, target string, ok bool) {
	scheme, rest, ok := strings.Cut(s, "://")
	if !ok {
		return "", "", false
	}
	port := ""
	switch strings.ToLower(scheme) {
	case "http", "ws":
		port = ":80"
	case "https", "wss":
		port = ":443"
	default:
		return "", "", false
	}
	rest, _, _ = strings.Cut(rest, "#")
	host, target = rest, "/"
	if i := strings.IndexAny(rest, "/?"); i >= 0 {
		host, target = rest[:i], rest[i:]
		if target[0] == '?' {
			target = "/" + target
		}
	}
	host = strings.ToLower(host[strings.LastIndex(host, "@")+1:])
	return strings.TrimSuffix(host, port), target, true
}

func protocol(s string) string {
	switch s = strings.ToLower(s); {
	case s == "h2", s == "h2c", strings.HasPrefix(s, "http/2"):
		return "HTTP/2.0"
	case strings.HasPrefix(s, "h3"), strings.HasPrefix(s, "http/3"):
		return "HTTP/3.0"
	case strings.HasPrefix(s, "http/1"):
		return "HTTP/1.1"
	}
	return ""
}

// savedBody is a body's bytes from the text a recording has. length is what
// its Content-Length says, or -1: the only sign of what the text went through.
func savedBody(text, encoding string, length int) (body []byte, inexact bool) {
	if strings.EqualFold(encoding, "base64") {
		if b, err := base64.StdEncoding.DecodeString(text); err == nil {
			return b, length >= 0 && len(b) != length
		}
	}
	if length < 0 {
		return []byte(text), strings.ContainsRune(text, utf8.RuneError)
	}
	if len(text) == length {
		return []byte(text), false
	}
	// Firefox writes a body that isn't UTF-8 with a character per byte
	if b, ok := latin1(text); ok && len(b) == length {
		return b, false
	}
	// and may put a posted form's own headers in front of it
	if head, rest, ok := strings.Cut(text, "\r\n\r\n"); ok && len(rest) == length &&
		strings.HasPrefix(strings.ToLower(head), "content-") {
		return []byte(rest), false
	}
	// Chrome writes U+FFFD for each byte that isn't; others cut long bodies
	return []byte(text), true
}

func latin1(s string) ([]byte, bool) {
	b := make([]byte, 0, len(s))
	for _, r := range s {
		if r > 0xff {
			return nil, false
		}
		b = append(b, byte(r))
	}
	return b, true
}

// formBody makes a form again from its fields, for recordings with no text.
func formBody(params []param, contentType string) []byte {
	kind, attrs, _ := mime.ParseMediaType(contentType)
	var b bytes.Buffer
	if !strings.HasPrefix(kind, "multipart/") {
		for i, p := range params {
			if i > 0 {
				b.WriteByte('&')
			}
			b.WriteString(url.QueryEscape(p.Name) + "=" + url.QueryEscape(p.Value))
		}
		return b.Bytes()
	}
	w := multipart.NewWriter(&b)
	if w.SetBoundary(attrs["boundary"]) != nil {
		return nil
	}
	quote := strings.NewReplacer(`"`, "%22", "\r", "%0D", "\n", "%0A").Replace
	for _, p := range params {
		h := textproto.MIMEHeader{}
		d := `form-data; name="` + quote(p.Name) + `"`
		if p.FileName != "" {
			d += `; filename="` + quote(p.FileName) + `"`
		}
		h.Set("Content-Disposition", d)
		if p.ContentType != "" {
			h.Set("Content-Type", quote(p.ContentType))
		}
		part, _ := w.CreatePart(h)
		io.WriteString(part, p.Value)
	}
	w.Close()
	return b.Bytes()
}
