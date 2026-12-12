package lb

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// AdminClient talks to Caddy's admin API over its Unix socket. The API has
// no authentication of its own; the socket's mode (0600) is what keeps it
// to root in the docktrine container.
type AdminClient struct {
	socket string
	http   *http.Client
}

// NewAdminClient returns a client for the admin API on socket, usually
// AdminSocket.
func NewAdminClient(socket string) *AdminClient {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &AdminClient{
		socket: socket,
		http: &http.Client{
			// Loading a config can take a while: Caddy stops the old
			// servers gracefully and starts the new ones
			Timeout: 60 * time.Second,
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return dialer.DialContext(ctx, "unix", socket)
				},
				DisableKeepAlives: true,
			},
		},
	}
}

// AdminError is an error Caddy's admin API answered with.
type AdminError struct {
	Status  int
	Message string
}

func (e *AdminError) Error() string {
	return fmt.Sprintf("load balancer refused (%d): %s", e.Status, e.Message)
}

// Load replaces the running config. Caddy checks the whole config first
// and keeps the old one running if it's refused, returning an *AdminError.
func (c *AdminClient) Load(ctx context.Context, config []byte) error {
	_, err := c.do(ctx, http.MethodPost, "/load", config)
	return err
}

// Config returns the running config, "null" when there's none.
func (c *AdminClient) Config(ctx context.Context) ([]byte, error) {
	return c.do(ctx, http.MethodGet, "/config/", nil)
}

// Ping reports whether the admin API answers.
func (c *AdminClient) Ping(ctx context.Context) error {
	_, err := c.Config(ctx)
	return err
}

func (c *AdminClient) do(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	// The host is ignored on the socket
	req, err := http.NewRequestWithContext(ctx, method, "http://docktrine-lb"+path, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("load balancer admin API at %s: %w", c.socket, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(data))
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			msg = e.Error
		}
		return nil, &AdminError{Status: resp.StatusCode, Message: msg}
	}
	return data, nil
}
