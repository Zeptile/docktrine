// Package npm is a small client for the Nginx Proxy Manager REST API.
package npm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

type Client struct {
	baseURL  string
	email    string
	password string
	// CertificateID, when set, attaches an existing (e.g. wildcard) certificate
	// to new hosts. Otherwise LetsEncryptEmail requests a new one per host.
	CertificateID    int64
	LetsEncryptEmail string

	http    *http.Client
	mu      sync.Mutex
	token   string
	expires time.Time
}

type ProxyHost struct {
	ID            int64    `json:"id"`
	DomainNames   []string `json:"domain_names"`
	ForwardScheme string   `json:"forward_scheme"`
	ForwardHost   string   `json:"forward_host"`
	ForwardPort   int      `json:"forward_port"`

	// What the load balancer's import reads. NPM sends booleans as true
	// and false, or 1 and 0 in older versions.
	Enabled        Bool   `json:"enabled"`
	CertificateID  any    `json:"certificate_id"`
	SSLForced      Bool   `json:"ssl_forced"`
	HSTSEnabled    Bool   `json:"hsts_enabled"`
	HTTP2Support   Bool   `json:"http2_support"`
	Websockets     Bool   `json:"allow_websocket_upgrade"`
	BlockExploits  Bool   `json:"block_exploits"`
	CachingEnabled Bool   `json:"caching_enabled"`
	AccessListID   int64  `json:"access_list_id"`
	AdvancedConfig string `json:"advanced_config"`
	Locations      []any  `json:"locations"`
}

// HasCertificate reports whether NPM serves the host over HTTPS.
func (h ProxyHost) HasCertificate() bool {
	switch v := h.CertificateID.(type) {
	case float64:
		return v != 0
	case string:
		return v != "" && v != "0"
	}
	return false
}

// Bool reads true, false, 1 or 0.
type Bool bool

func (b *Bool) UnmarshalJSON(data []byte) error {
	switch strings.TrimSpace(string(data)) {
	case "true", "1":
		*b = true
	case "false", "0", "null":
		*b = false
	default:
		return fmt.Errorf("not a boolean: %s", data)
	}
	return nil
}

func New(baseURL, email, password string) *Client {
	return &Client{
		baseURL:  strings.TrimRight(baseURL, "/"),
		email:    email,
		password: password,
		http:     &http.Client{Timeout: 2 * time.Minute},
	}
}

func (c *Client) authToken() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.token != "" && time.Now().Before(c.expires.Add(-5*time.Minute)) {
		return c.token, nil
	}

	body, _ := json.Marshal(map[string]string{"identity": c.email, "secret": c.password})
	resp, err := c.http.Post(c.baseURL+"/api/tokens", "application/json", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("npm login: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("npm login: %s", readError(resp))
	}

	var result struct {
		Token   string    `json:"token"`
		Expires time.Time `json:"expires"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("npm login: %w", err)
	}
	c.token, c.expires = result.Token, result.Expires
	return c.token, nil
}

func (c *Client) do(method, path string, in, out any) error {
	token, err := c.authToken()
	if err != nil {
		return err
	}

	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}

	req, err := http.NewRequest(method, c.baseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("npm %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		return fmt.Errorf("npm %s %s: %s", method, path, readError(resp))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func readError(resp *http.Response) string {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var parsed struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &parsed) == nil && parsed.Error.Message != "" {
		return fmt.Sprintf("%d %s", resp.StatusCode, parsed.Error.Message)
	}
	return fmt.Sprintf("%d %s", resp.StatusCode, strings.TrimSpace(string(data)))
}

func (c *Client) ListProxyHosts() ([]ProxyHost, error) {
	var hosts []ProxyHost
	err := c.do("GET", "/api/nginx/proxy-hosts", nil, &hosts)
	return hosts, err
}

// FindProxyHost returns the host serving domain, if any.
func (c *Client) FindProxyHost(domain string) (*ProxyHost, error) {
	hosts, err := c.ListProxyHosts()
	if err != nil {
		return nil, err
	}
	for _, h := range hosts {
		for _, d := range h.DomainNames {
			if strings.EqualFold(d, domain) {
				return &h, nil
			}
		}
	}
	return nil, nil
}

func (c *Client) CreateProxyHost(domain, forwardHost string, forwardPort int) (int64, error) {
	payload := map[string]any{
		"domain_names":            []string{domain},
		"forward_scheme":          "http",
		"forward_host":            forwardHost,
		"forward_port":            forwardPort,
		"access_list_id":          0,
		"certificate_id":          0,
		"ssl_forced":              false,
		"caching_enabled":         false,
		"block_exploits":          true,
		"allow_websocket_upgrade": true,
		"http2_support":           false,
		"hsts_enabled":            false,
		"hsts_subdomains":         false,
		"advanced_config":         "",
		"locations":               []any{},
		"meta":                    map[string]any{},
	}

	if c.CertificateID != 0 {
		payload["certificate_id"] = c.CertificateID
	} else if c.LetsEncryptEmail != "" {
		payload["certificate_id"] = "new"
		payload["meta"] = map[string]any{
			"letsencrypt_email": c.LetsEncryptEmail,
			"letsencrypt_agree": true,
			"dns_challenge":     false,
		}
	}
	if payload["certificate_id"] != 0 {
		payload["ssl_forced"] = true
		payload["http2_support"] = true
	}

	var created ProxyHost
	if err := c.do("POST", "/api/nginx/proxy-hosts", payload, &created); err != nil {
		return 0, err
	}
	return created.ID, nil
}

// UpdateForward points an existing host at a new upstream.
func (c *Client) UpdateForward(id int64, forwardHost string, forwardPort int) error {
	return c.do("PUT", fmt.Sprintf("/api/nginx/proxy-hosts/%d", id), map[string]any{
		"forward_scheme": "http",
		"forward_host":   forwardHost,
		"forward_port":   forwardPort,
	}, nil)
}

// EnableProxyHost turns a host on or off; one that is already is fine.
func (c *Client) EnableProxyHost(id int64, on bool) error {
	what := "disable"
	if on {
		what = "enable"
	}
	err := c.do("POST", fmt.Sprintf("/api/nginx/proxy-hosts/%d/%s", id, what), nil, nil)
	if err != nil && strings.Contains(err.Error(), "already "+what+"d") {
		return nil
	}
	return err
}

func (c *Client) DeleteProxyHost(id int64) error {
	err := c.do("DELETE", fmt.Sprintf("/api/nginx/proxy-hosts/%d", id), nil, nil)
	if err != nil && strings.Contains(err.Error(), "404") {
		return nil
	}
	return err
}

// The rest is what the migration to the load balancer (install.sh
// --migrate-npm) reads, besides the proxy hosts.

// AccessList is one of NPM's access lists. Only whether it has rules by
// address matters here; its logins are never read.
type AccessList struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Clients []struct {
		Address   string `json:"address"`
		Directive string `json:"directive"`
	} `json:"clients"`
}

func (c *Client) ListAccessLists() ([]AccessList, error) {
	var lists []AccessList
	err := c.do("GET", "/api/nginx/access-lists?expand=clients", nil, &lists)
	return lists, err
}

// Certificate is one NPM has: provider is letsencrypt, or other when it
// was uploaded.
type Certificate struct {
	ID       int64  `json:"id"`
	Provider string `json:"provider"`
}

func (c *Client) ListCertificates() ([]Certificate, error) {
	var certs []Certificate
	err := c.do("GET", "/api/nginx/certificates", nil, &certs)
	return certs, err
}

// OtherHost is a redirection host or a 404 host.
type OtherHost struct {
	ID          int64    `json:"id"`
	DomainNames []string `json:"domain_names"`
	Enabled     Bool     `json:"enabled"`
	// Redirection hosts only
	ForwardDomain  string `json:"forward_domain_name"`
	AdvancedConfig string `json:"advanced_config"`
}

func (c *Client) ListRedirectionHosts() ([]OtherHost, error) {
	var hosts []OtherHost
	err := c.do("GET", "/api/nginx/redirection-hosts", nil, &hosts)
	return hosts, err
}

func (c *Client) ListDeadHosts() ([]OtherHost, error) {
	var hosts []OtherHost
	err := c.do("GET", "/api/nginx/dead-hosts", nil, &hosts)
	return hosts, err
}

// Stream is a TCP or UDP port NPM forwards.
type Stream struct {
	ID           int64 `json:"id"`
	IncomingPort int   `json:"incoming_port"`
	Enabled      Bool  `json:"enabled"`
}

func (c *Client) ListStreams() ([]Stream, error) {
	var streams []Stream
	err := c.do("GET", "/api/nginx/streams", nil, &streams)
	return streams, err
}

// Visibility is "all" when the client's user sees every host, and "user"
// when NPM only shows it the ones it made.
func (c *Client) Visibility() (string, error) {
	var me struct {
		Permissions struct {
			Visibility string `json:"visibility"`
		} `json:"permissions"`
	}
	err := c.do("GET", "/api/users/me?expand=permissions", nil, &me)
	return me.Permissions.Visibility, err
}
