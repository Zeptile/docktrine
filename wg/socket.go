package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// `docktrine-wg socket` is a mode of its own, nothing to do with WireGuard:
// it stands between a node's ingress and Docker's socket. It answers the
// few requests Traefik needs to learn about containers, with what Traefik
// uses of the answers, and refuses the rest. It runs in a container with no
// network, no capabilities and a read-only filesystem, and listens on a Unix
// socket in a volume that only the ingress mounts. Design:
// docs/plans/container-security.md, "The ingress and Docker".

const (
	dockerSocket = "/var/run/docker.sock"
	// In the volume the ingress mounts (internal/deploy/ingresssocket.go)
	filteredSocket = "/run/docktrine-socket/docker.sock"

	// Docker's own answers are read whole before they're cut: a limit, so
	// one can't take the node's memory
	maxAnswer = 64 << 20
)

var (
	// The version is whatever the client agreed on with Docker, or none
	versionPrefix = regexp.MustCompile(`^/v1\.[0-9]{1,3}/`)
	// A container by ID or name. Docker's own rule for names, so no dots
	// first and no slashes
	inspectPath = regexp.MustCompile(`^/containers/[a-zA-Z0-9][a-zA-Z0-9_.-]*/json$`)
)

// socketFilter answers the ingress from the Docker behind upstream.
type socketFilter struct {
	upstream *http.Client
	// How long Docker has for an answer; events have no limit
	timeout time.Duration
}

func newSocketFilter(docker string) *socketFilter {
	return &socketFilter{
		upstream: &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "unix", docker)
			},
			DisableCompression: true,
			MaxIdleConns:       4,
			IdleConnTimeout:    time.Minute,
		}},
		timeout: time.Minute,
	}
}

func (f *socketFilter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	version, path := "", r.URL.Path
	if v := versionPrefix.FindString(path); v != "" {
		version, path = strings.TrimSuffix(v, "/"), path[len(v)-1:]
	}
	// An escaped path is never one Traefik asks for
	plain := r.URL.EscapedPath() == r.URL.Path
	query, err := url.ParseQuery(r.URL.RawQuery)
	get := r.Method == http.MethodGet && plain && err == nil

	switch {
	case path == "/_ping" && plain && len(query) == 0 && err == nil && (get || r.Method == http.MethodHead):
		f.ping(w, r, version)
	case path == "/version" && get && len(query) == 0:
		answer[dockerVersion](f, w, r, version+path)
	case path == "/containers/json" && get && onlyAll(query):
		target := version + path
		if len(query) > 0 {
			target += "?all=1"
		}
		answer[[]listedContainer](f, w, r, target)
	case path == "/events" && get && containerEvents(query):
		f.events(w, r, version+path)
	case inspectPath.MatchString(path) && get && len(query) == 0:
		answer[inspectedContainer](f, w, r, version+path)
	default:
		log.Printf("refused: %s %q", r.Method, r.URL.Path)
		refuse(w, http.StatusForbidden, "not one of the requests the ingress may make")
	}
}

// onlyAll accepts the list's one option: containers that are stopped too.
func onlyAll(q url.Values) bool {
	if len(q) == 0 {
		return true
	}
	all := q["all"]
	return len(q) == 1 && len(all) == 1 && (all[0] == "1" || all[0] == "true")
}

// containerEvents accepts the one filter Traefik sets, in either way Docker
// takes it: {"type":{"container":true}} or {"type":["container"]}.
func containerEvents(q url.Values) bool {
	if len(q) != 1 || len(q["filters"]) != 1 {
		return false
	}
	var filters map[string]json.RawMessage
	if json.Unmarshal([]byte(q["filters"][0]), &filters) != nil || len(filters) != 1 {
		return false
	}
	var set map[string]bool
	if json.Unmarshal(filters["type"], &set) == nil {
		return len(set) == 1 && set["container"]
	}
	var list []string
	return json.Unmarshal(filters["type"], &list) == nil && len(list) == 1 && list[0] == "container"
}

// What the ingress gets of Docker's answers. A field that isn't here is
// left out, whatever Docker adds in later versions.

type dockerVersion struct {
	Version       string `json:"Version"`
	APIVersion    string `json:"ApiVersion"`
	MinAPIVersion string `json:"MinAPIVersion"`
	Os            string `json:"Os"`
	Arch          string `json:"Arch"`
}

type listedContainer struct {
	ID string `json:"Id"`
}

type inspectedContainer struct {
	ID      string `json:"Id"`
	Name    string `json:"Name"`
	Created string `json:"Created"`
	State   *struct {
		Status  string `json:"Status"`
		Running bool   `json:"Running"`
		Health  *struct {
			Status string `json:"Status"`
		} `json:"Health,omitempty"`
	} `json:"State"`
	Config *struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	HostConfig *struct {
		NetworkMode string `json:"NetworkMode"`
	} `json:"HostConfig"`
	NetworkSettings *struct {
		Ports map[string][]struct {
			HostIP   string `json:"HostIp"`
			HostPort string `json:"HostPort"`
		} `json:"Ports"`
		Networks map[string]*struct {
			IPAddress         string `json:"IPAddress"`
			GlobalIPv6Address string `json:"GlobalIPv6Address"`
			NetworkID         string `json:"NetworkID"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
}

type containerEvent struct {
	Type   string `json:"Type"`
	Action string `json:"Action"`
	Actor  struct {
		ID string `json:"ID"`
	} `json:"Actor"`
	Time     int64 `json:"time"`
	TimeNano int64 `json:"timeNano"`
}

// wanted says whether the ingress acts on the event. The others aren't
// passed on: an exec's has its command in it.
func (e containerEvent) wanted() bool {
	return e.Type == "container" &&
		(e.Action == "start" || e.Action == "die" || strings.HasPrefix(e.Action, "health_status"))
}

// ask sends Docker a request of the filter's own: only the method and the
// target are the client's, never its headers or body.
func (f *socketFilter) ask(ctx context.Context, method, target string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+target, nil)
	if err != nil {
		return nil, err
	}
	return f.upstream.Do(req)
}

// answer passes on a JSON answer, cut to T.
func answer[T any](f *socketFilter, w http.ResponseWriter, r *http.Request, target string) {
	ctx, cancel := context.WithTimeout(r.Context(), f.timeout)
	defer cancel()
	res, err := f.ask(ctx, http.MethodGet, target)
	if err != nil {
		unreachable(w, err)
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		passError(w, res)
		return
	}
	var out T
	if err := json.NewDecoder(io.LimitReader(res.Body, maxAnswer)).Decode(&out); err != nil {
		unreachable(w, fmt.Errorf("reading its answer: %w", err))
		return
	}
	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(out); err != nil {
		unreachable(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(body.Bytes())
}

func (f *socketFilter) ping(w http.ResponseWriter, r *http.Request, version string) {
	ctx, cancel := context.WithTimeout(r.Context(), f.timeout)
	defer cancel()
	res, err := f.ask(ctx, r.Method, version+"/_ping")
	if err != nil {
		unreachable(w, err)
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		passError(w, res)
		return
	}
	// The client agrees on a version with it
	for _, h := range []string{"Api-Version", "Ostype"} {
		if v := res.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		io.WriteString(w, "OK")
	}
}

// events passes each event on as it comes, for as long as both sides stay.
func (f *socketFilter) events(w http.ResponseWriter, r *http.Request, target string) {
	target += "?filters=" + url.QueryEscape(`{"type":{"container":true}}`)
	res, err := f.ask(r.Context(), http.MethodGet, target)
	if err != nil {
		unreachable(w, err)
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		passError(w, res)
		return
	}
	// The client waits for the headers before it lists the containers
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	out := http.NewResponseController(w)
	if err := out.Flush(); err != nil {
		return
	}
	in, enc := json.NewDecoder(res.Body), json.NewEncoder(w)
	for {
		var e containerEvent
		if err := in.Decode(&e); err != nil {
			if r.Context().Err() == nil && !errors.Is(err, io.EOF) {
				log.Printf("Docker's events ended: %v", err)
			}
			return
		}
		if !e.wanted() {
			continue
		}
		if enc.Encode(e) != nil || out.Flush() != nil {
			return
		}
	}
}

func refuse(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"message": message})
}

func unreachable(w http.ResponseWriter, err error) {
	// Not when it's the client that went away
	if !errors.Is(err, context.Canceled) {
		log.Printf("Docker: %v", err)
	}
	refuse(w, http.StatusBadGateway, "Docker didn't answer")
}

// passError passes on Docker's status and message, e.g. for a container
// that's gone or a version it doesn't speak.
func passError(w http.ResponseWriter, res *http.Response) {
	var body struct {
		Message string `json:"message"`
	}
	json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&body)
	if body.Message == "" {
		body.Message = res.Status
	}
	refuse(w, res.StatusCode, body.Message)
}

// serveSocket listens on path until ctx ends.
func serveSocket(ctx context.Context, path, docker string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// One left by a filter that was killed
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSocket != 0 {
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	// Docker's own socket is root's too, and so is the ingress
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return err
	}
	srv := &http.Server{
		Handler:           newSocketFilter(docker),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
		// It would answer OPTIONS * itself
		DisableGeneralOptionsHandler: true,
	}
	stop := context.AfterFunc(ctx, func() { srv.Close() })
	defer stop()
	log.Printf("docktrine-wg %s: a filtered Docker socket at %s", version, path)
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// checkSocket asks the filter at path for the list of containers, as the
// ingress does: the filter is up, and Docker answers behind it.
func checkSocket(path string) error {
	c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		},
	}}
	res, err := c.Get("http://docker/containers/json?all=1")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		var body struct {
			Message string `json:"message"`
		}
		json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&body)
		return fmt.Errorf("status %d: %s", res.StatusCode, body.Message)
	}
	return nil
}

// socketCommand is `docktrine-wg socket [check]`.
func socketCommand(args []string) error {
	path, docker := envOr("DOCKTRINE_SOCKET", filteredSocket), envOr("DOCKTRINE_SOCKET_DOCKER", dockerSocket)
	switch {
	case len(args) == 0:
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		return serveSocket(ctx, path, docker)
	case len(args) == 1 && args[0] == "check":
		return checkSocket(path)
	}
	return errors.New("usage: docktrine-wg socket [check]")
}
