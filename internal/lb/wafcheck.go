package lb

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// Checks: what a route's firewall would answer to requests, asked of the
// gateway (POST /docktrine/waf/check, lb/docktrine/wafcheck.go). Design:
// "Checking requests" in docs/plans/firewall-exceptions.md.

// The gateway stops a check after 30 seconds, but only looks between two
// requests, and one can take almost as long.
const wafCheckTimeout = 2 * time.Minute

// WAFCheck is the gateway's request.
type WAFCheck struct {
	Firewall map[string]any `json:"firewall"`
	// []requests.Request, whose package can't be imported here: its tests
	// use this one
	Requests any `json:"requests"`
}

// WAFCheckAnswer is its answer: one result per request, in order.
type WAFCheckAnswer struct {
	Results []WAFCheckResult `json:"results"`
	// Why the requests past some point weren't checked
	Stopped  string `json:"stopped,omitempty"`
	PatchSet string `json:"patch_set"`
	Millis   int64  `json:"duration_ms"`
}

// WAFCheckResult is what one request got. Without Checked, only Error says
// anything.
type WAFCheckResult struct {
	Checked bool `json:"checked"`
	PatchTestResult
}

// CheckSettings are r's firewall settings for a check, as the gateway would
// run them, in block whatever their mode. Nil when it can't have a firewall.
// ranges: the gateway takes exclusions of a range of rules.
func CheckSettings(r Route, def Firewall, ranges bool) map[string]any {
	f := Firewall{}
	if r.Firewall != nil {
		f = *r.Firewall
	}
	f.Mode = FirewallBlock
	r.Firewall = &f
	h := renderWAF(&r, def, ranges)
	delete(h, "handler")
	return h
}

// WAFCheck runs a check: nothing is applied, and no event is kept.
func (c *AdminClient) WAFCheck(ctx context.Context, w WAFCheck) (*WAFCheckAnswer, error) {
	body, err := json.Marshal(w)
	if err != nil {
		return nil, err
	}
	slow := *c.http
	slow.Timeout = wafCheckTimeout
	data, err := (&AdminClient{socket: c.socket, http: &slow}).do(ctx, http.MethodPost, "/docktrine/waf/check", body)
	if err != nil {
		return nil, err
	}
	var a WAFCheckAnswer
	if err := json.Unmarshal(data, &a); err != nil {
		return nil, err
	}
	return &a, nil
}
