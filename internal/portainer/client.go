// Package portainer reads what a Portainer CE 2.x instance manages: its
// environments (endpoints), compose stacks with their files and variables,
// and through its Docker proxy the containers, volumes and images on each.
//
// The client only ever sends GET requests: reading Portainer for an import
// never changes Portainer, or anything it manages.
package portainer

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client reads a Portainer instance's API with an access token.
type Client struct {
	base  *url.URL
	token string
	http  *http.Client
}

// New makes a client for the Portainer at rawURL, such as
// https://portainer.example.com:9443. insecure skips checking its TLS
// certificate, for the self-signed one Portainer makes by default.
func New(rawURL, token string, insecure bool) (*Client, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("the Portainer URL must be an http:// or https:// address, like https://portainer.example.com:9443")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("the Portainer URL must be a plain address, without credentials or a query")
	}
	u.Path = strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), "/api")
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, fmt.Errorf("an access token is needed: create one in Portainer under My account → Access tokens")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if insecure {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	return &Client{
		base:  u,
		token: token,
		http: &http.Client{
			Timeout:   60 * time.Second,
			Transport: transport,
			// A redirect would carry the token elsewhere
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// Host is the address of the Portainer, for logs.
func (c *Client) Host() string { return c.base.Host }

// URL is the Portainer's address.
func (c *Client) URL() string { return c.base.String() }

// APIError is an error answer from Portainer.
type APIError struct {
	Status  int
	Path    string
	Message string
}

func (e *APIError) Error() string {
	switch e.Status {
	case http.StatusUnauthorized:
		return "Portainer refused the access token (401): check it, and that it belongs to an administrator"
	case http.StatusForbidden:
		return fmt.Sprintf("Portainer refused %s (403): the token's user must be an administrator", e.Path)
	}
	if e.Message != "" {
		return fmt.Sprintf("Portainer answered %d to %s: %s", e.Status, e.Path, e.Message)
	}
	return fmt.Sprintf("Portainer answered %d to %s", e.Status, e.Path)
}

// get is the only request the client makes.
func (c *Client) get(ctx context.Context, path string, query url.Values, out any) (http.Header, error) {
	u := *c.base
	u.Path = c.base.Path + path
	u.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-API-Key", c.token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		var tlsErr *tls.CertificateVerificationError
		if errors.As(err, &tlsErr) || strings.Contains(err.Error(), "x509:") {
			return nil, fmt.Errorf("Portainer's TLS certificate isn't trusted (%v); if it is Portainer's own self-signed one, allow that", err)
		}
		return nil, fmt.Errorf("reaching Portainer: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var msg struct {
			Message string `json:"message"`
			Details string `json:"details"`
		}
		json.Unmarshal(body, &msg)
		text := msg.Message
		if msg.Details != "" && msg.Details != msg.Message {
			text = strings.TrimSpace(text + ": " + msg.Details)
		}
		return nil, &APIError{Status: resp.StatusCode, Path: path, Message: text}
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return nil, fmt.Errorf("reading Portainer's answer to %s: %w", path, err)
		}
	}
	return resp.Header, nil
}

// Status is what /api/status says about the instance.
type Status struct {
	Version    string `json:"Version"`
	InstanceID string `json:"InstanceID"`
}

func (c *Client) Status(ctx context.Context) (*Status, error) {
	var s Status
	if _, err := c.get(ctx, "/api/status", nil, &s); err != nil {
		var apiErr *APIError
		// Newer releases also answer here
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
			if _, err := c.get(ctx, "/api/system/status", nil, &s); err == nil {
				return &s, nil
			}
		}
		return nil, err
	}
	return &s, nil
}

// Endpoint types, as Portainer numbers them.
const (
	EndpointDocker          = 1
	EndpointAgent           = 2
	EndpointAzure           = 3
	EndpointEdgeAgent       = 4
	EndpointKubernetesLocal = 5
	EndpointKubernetesAgent = 6
	EndpointEdgeKubernetes  = 7
)

// Endpoint is one of Portainer's environments.
type Endpoint struct {
	ID     int    `json:"Id"`
	Name   string `json:"Name"`
	Type   int    `json:"Type"`
	URL    string `json:"URL"`
	Status int    `json:"Status"`
}

// TypeName names an endpoint's type for people.
func (e Endpoint) TypeName() string {
	switch e.Type {
	case EndpointDocker:
		return "Docker"
	case EndpointAgent:
		return "Docker (agent)"
	case EndpointAzure:
		return "Azure Container Instances"
	case EndpointEdgeAgent:
		return "Docker (Edge agent)"
	case EndpointKubernetesLocal, EndpointKubernetesAgent, EndpointEdgeKubernetes:
		return "Kubernetes"
	}
	return "type " + strconv.Itoa(e.Type)
}

// IsDocker says whether the endpoint is a Docker engine Portainer proxies.
func (e Endpoint) IsDocker() bool {
	return e.Type == EndpointDocker || e.Type == EndpointAgent || e.Type == EndpointEdgeAgent
}

func (c *Client) Endpoints(ctx context.Context) ([]Endpoint, error) {
	all := []Endpoint{}
	// Pages, for releases that page; the others answer everything at once
	for start := 0; ; {
		page := []Endpoint{}
		q := url.Values{"start": {strconv.Itoa(start)}, "limit": {"100"}}
		header, err := c.get(ctx, "/api/endpoints", q, &page)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		total, err := strconv.Atoi(header.Get("X-Total-Count"))
		if err != nil || len(page) == 0 || len(all) >= total {
			return all, nil
		}
		start = len(all)
	}
}

// Stack types, as Portainer numbers them.
const (
	StackSwarm      = 1
	StackCompose    = 2
	StackKubernetes = 3
)

// Stack statuses.
const (
	StackActive   = 1
	StackInactive = 2
)

type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type GitConfig struct {
	URL            string `json:"URL"`
	ReferenceName  string `json:"ReferenceName"`
	ConfigFilePath string `json:"ConfigFilePath"`
}

// Stack is a stack Portainer deployed.
type Stack struct {
	ID              int        `json:"Id"`
	Name            string     `json:"Name"`
	Type            int        `json:"Type"`
	EndpointID      int        `json:"EndpointId"`
	EntryPoint      string     `json:"EntryPoint"`
	Env             []EnvVar   `json:"Env"`
	Status          int        `json:"Status"`
	ProjectPath     string     `json:"ProjectPath"`
	AdditionalFiles []string   `json:"AdditionalFiles"`
	GitConfig       *GitConfig `json:"GitConfig"`
}

func (c *Client) Stacks(ctx context.Context) ([]Stack, error) {
	stacks := []Stack{}
	_, err := c.get(ctx, "/api/stacks", nil, &stacks)
	return stacks, err
}

// StackFile is the compose file of a stack, as Portainer keeps it.
func (c *Client) StackFile(ctx context.Context, id int) (string, error) {
	var file struct {
		StackFileContent string `json:"StackFileContent"`
	}
	_, err := c.get(ctx, "/api/stacks/"+strconv.Itoa(id)+"/file", nil, &file)
	return file.StackFileContent, err
}

// Docker reads the Docker API of an endpoint through Portainer's proxy,
// e.g. path "/containers/json".
func (c *Client) Docker(ctx context.Context, endpoint int, path string, query url.Values, out any) error {
	_, err := c.get(ctx, "/api/endpoints/"+strconv.Itoa(endpoint)+"/docker"+path, query, out)
	return err
}

type Registry struct {
	ID   int    `json:"Id"`
	Name string `json:"Name"`
	URL  string `json:"URL"`
}

func (c *Client) Registries(ctx context.Context) ([]Registry, error) {
	list := []Registry{}
	_, err := c.get(ctx, "/api/registries", nil, &list)
	return list, err
}

// Count reads a list at path and returns how long it is, for users and
// teams, which Docktrine doesn't import.
func (c *Client) Count(ctx context.Context, path string) (int, error) {
	var list []json.RawMessage
	_, err := c.get(ctx, path, nil, &list)
	return len(list), err
}
