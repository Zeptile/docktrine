package main

import (
	"fmt"
	"net"
	"net/http"
	"time"
)

// ProbeResult is what `docktrine-wg probe` prints.
type ProbeResult struct {
	Status int `json:"status"`
}

// Probe sends GET / to addr (host:port) and reports the status it answers
// with, whatever it is: a node's ingress answers 404 for a hostname it
// doesn't route, which still shows the gateway reaches it. Run on the
// gateway's host network, it takes the load balancer's path to a node.
func Probe(addr string, timeout time.Duration) (*ProbeResult, error) {
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return nil, fmt.Errorf("probe %q: want host:port", addr)
	}
	c := &http.Client{
		Timeout: timeout,
		// The answer itself is what counts, not where it points
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := c.Get("http://" + addr + "/")
	if err != nil {
		return nil, fmt.Errorf("probe %s: %w", addr, err)
	}
	resp.Body.Close()
	return &ProbeResult{Status: resp.StatusCode}, nil
}
