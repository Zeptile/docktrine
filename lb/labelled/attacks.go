package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// request is one as it goes on the wire, but for the Host and who sends it.
type request struct {
	name    string
	method  string
	target  string
	version string
	headers [][2]string
	body    string
}

func (q request) bytes(host, client string) []byte {
	var b bytes.Buffer
	version := q.version
	if version == "" {
		version = "HTTP/1.1"
	}
	fmt.Fprintf(&b, "%s %s %s\r\nHost: %s\r\nX-Forwarded-For: %s\r\n", q.method, q.target, version, host, client)
	length := false
	for _, h := range q.headers {
		switch strings.ToLower(h[0]) {
		case "host", "x-forwarded-for", "connection":
			continue
		case "content-length", "transfer-encoding":
			length = true
		}
		fmt.Fprintf(&b, "%s: %s\r\n", h[0], h[1])
	}
	if !length && (q.body != "" || q.method == "POST") {
		fmt.Fprintf(&b, "Content-Length: %d\r\n", len(q.body))
	}
	b.WriteString("\r\n" + q.body)
	return b.Bytes()
}

func (q request) with(name, value string) request {
	q.headers = append(append([][2]string{}, q.headers...), [2]string{name, value})
	return q
}

type attack struct {
	rule int
	request
}

// readAttacks are the Core Rule Set's own tests that have to match a rule.
// Its tests of what mustn't match say nothing about who sent it.
func readAttacks(dir string) ([]attack, error) {
	files, err := filepath.Glob(filepath.Join(dir, "REQUEST-*", "*.yaml"))
	if err != nil || len(files) == 0 {
		return nil, fmt.Errorf("no tests in %q (%v)", dir, err)
	}
	sort.Strings(files)
	var out []attack
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var file struct {
			Rule  int `yaml:"rule_id"`
			Tests []struct {
				ID     int `yaml:"test_id"`
				Stages []struct {
					Input struct {
						Method  string            `yaml:"method"`
						URI     string            `yaml:"uri"`
						Version string            `yaml:"version"`
						Headers map[string]string `yaml:"headers"`
						Data    string            `yaml:"data"`
						Encoded string            `yaml:"encoded_request"`
					} `yaml:"input"`
					Output struct {
						Log struct {
							Expect []int `yaml:"expect_ids"`
						} `yaml:"log"`
					} `yaml:"output"`
				} `yaml:"stages"`
			} `yaml:"tests"`
		}
		if err := yaml.Unmarshal(data, &file); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		for i, t := range file.Tests {
			for _, s := range t.Stages {
				in := s.Input
				if len(s.Output.Log.Expect) == 0 || in.Encoded != "" {
					continue
				}
				q := request{name: fmt.Sprintf("%d-%d", file.Rule, max(t.ID, i+1)), method: in.Method, target: in.URI,
					version: in.Version, body: in.Data}
				if q.method == "" {
					q.method = "GET"
				}
				if q.target == "" {
					q.target = "/"
				}
				keys := make([]string, 0, len(in.Headers))
				for k := range in.Headers {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					q.headers = append(q.headers, [2]string{k, in.Headers[k]})
				}
				// As go-ftw does: a body without a type is a form
				if q.body != "" && !has(in.Headers, "Content-Type") {
					q.headers = append(q.headers, [2]string{"Content-Type", "application/x-www-form-urlencoded"})
				}
				out = append(out, attack{file.Rule, q})
			}
		}
	}
	return out, nil
}

func has(h map[string]string, name string) bool {
	for k := range h {
		if strings.EqualFold(k, name) {
			return true
		}
	}
	return false
}

// readScanners reads scanners.txt.
func readScanners(file string) ([]request, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var out []request
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" || line[0] == '#' {
			continue
		}
		f := strings.SplitN(line, " ", 4)
		if len(f) != 2 && len(f) != 4 {
			return nil, fmt.Errorf("%s: %q", file, line)
		}
		q := request{name: f[0] + " " + f[1], method: f[0], target: f[1], headers: [][2]string{
			{"User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36"}, {"Accept", "*/*"}}}
		if len(f) == 4 {
			q.headers = append(q.headers, [2]string{"Content-Type", f[2]})
			q.body = f[3]
		}
		out = append(out, q)
	}
	return out, nil
}

// readCorpus reads the patches' corpus of ordinary requests.
func readCorpus(file string) ([]request, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var corpus struct {
		Requests []struct {
			Name, Method, Target, Body string
			Headers                    map[string]string
		}
	}
	if err := json.Unmarshal(data, &corpus); err != nil {
		return nil, err
	}
	if len(corpus.Requests) == 0 {
		return nil, fmt.Errorf("%s has no requests", file)
	}
	var out []request
	for _, r := range corpus.Requests {
		q := request{name: r.Name, method: r.Method, target: r.Target, body: r.Body}
		if !has(r.Headers, "User-Agent") {
			q.headers = append(q.headers, [2]string{"User-Agent", userAgent})
		}
		if !has(r.Headers, "Accept") {
			q.headers = append(q.headers, [2]string{"Accept", "*/*"})
		}
		for k, v := range r.Headers {
			q.headers = append(q.headers, [2]string{k, v})
		}
		out = append(out, q)
	}
	return out, nil
}

const userAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0 Safari/537.36"

// get is an ordinary page or API call.
func get(target string) request {
	return request{name: target, method: "GET", target: target,
		headers: [][2]string{{"User-Agent", userAgent}, {"Accept", "text/html,application/json,*/*"}}}
}

func post(method, target, contentType, body string) request {
	q := get(target)
	q.method, q.body = method, body
	return q.with("Content-Type", contentType)
}

func query(s string) string { return url.QueryEscape(s) }
