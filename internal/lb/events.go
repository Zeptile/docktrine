package lb

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// The firewall's events, read from the docktrine module's ring
// (lb/docktrine/events.go) over the admin socket, and how long Docktrine
// keeps them. Design: "Events" in docs/roadmap/waf.md.

// WAFEvent is a rule a request matched, or its body going over the limit,
// as the module reports it.
type WAFEvent struct {
	// Numbered from 1 since the gateway started
	Seq       uint64    `json:"seq"`
	Time      time.Time `json:"time"`
	RequestID string    `json:"request_id"`
	// The route's ID, as a string
	Route  string `json:"route"`
	Client string `json:"client"`
	Method string `json:"method"`
	Host   string `json:"host"`
	Path   string `json:"path"`
	// 0 for a body over the limit
	RuleID   int    `json:"rule_id"`
	Message  string `json:"message"`
	Severity string `json:"severity,omitempty"`
	Variable string `json:"variable,omitempty"`
	Value    string `json:"value,omitempty"`
	Blocked  bool   `json:"blocked"`
	// Block mode would have refused it
	WouldBlock bool `json:"would_block"`
	// pass or refuse: the body was over the limit
	OverLimit string `json:"over_limit,omitempty"`
}

// What was done about an event.
const (
	// The request was refused
	ActionBlocked = "blocked"
	// Logged, and block mode would have refused it
	ActionWouldBlock = "would_block"
	// Logged: the rule alone wouldn't refuse it
	ActionLogged = "logged"
)

// Action is what was done about the event.
func (e WAFEvent) Action() string {
	switch {
	case e.Blocked:
		return ActionBlocked
	case e.WouldBlock:
		return ActionWouldBlock
	}
	return ActionLogged
}

// WAFEventPage is the module's answer to GET /docktrine/waf/events.
type WAFEventPage struct {
	// When the ring started: another time means the gateway restarted and
	// seq started again from 1
	Started time.Time `json:"started"`
	// The newest seq there is (0: none yet)
	Last uint64 `json:"last"`
	// Events after the one asked for that the ring no longer had
	Lost   uint64     `json:"lost"`
	Events []WAFEvent `json:"events"`
	More   bool       `json:"more"`
}

// WAFEvents reads up to limit events after seq.
func (c *AdminClient) WAFEvents(ctx context.Context, after uint64, limit int) (*WAFEventPage, error) {
	data, err := c.do(ctx, http.MethodGet, fmt.Sprintf("/docktrine/waf/events?after=%d&limit=%d", after, limit), nil)
	if err != nil {
		return nil, err
	}
	var p WAFEventPage
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// EventRetention is how long Docktrine keeps the firewall's events: the
// fewer of the two. Zero values are the defaults.
type EventRetention struct {
	// Days, 1 to 365 (default 14)
	Days int `json:"days,omitempty"`
	// Events, 1,000 to 10,000,000 (default 100,000)
	Events int `json:"events,omitempty"`
}

// The defaults for EventRetention.
const (
	DefaultEventDays = 14
	DefaultEvents    = 100000
)

// WithDefaults fills in the defaults.
func (r EventRetention) WithDefaults() EventRetention {
	if r.Days == 0 {
		r.Days = DefaultEventDays
	}
	if r.Events == 0 {
		r.Events = DefaultEvents
	}
	return r
}

// Validate checks the values given.
func (r EventRetention) Validate() error {
	if r.Days != 0 && (r.Days < 1 || r.Days > 365) {
		return fmt.Errorf("firewall_events.days must be 1 to 365")
	}
	if r.Events != 0 && (r.Events < 1000 || r.Events > 10000000) {
		return fmt.Errorf("firewall_events.events must be 1000 to 10000000")
	}
	return nil
}
