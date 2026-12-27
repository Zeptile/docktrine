package docktrine

import (
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Event is a rule a request matched, its body going over the limit, or a
// visitor going over a rate limit.
// A request that matches several rules makes several events, with the
// same request ID. Only what matched is kept, cut short: never a body or
// the other headers.
type Event struct {
	// Numbered from 1 since the gateway started
	Seq       uint64    `json:"seq"`
	Time      time.Time `json:"time"`
	RequestID string    `json:"request_id"`
	Route     string    `json:"route"`
	Client    string    `json:"client"`
	Method    string    `json:"method"`
	Host      string    `json:"host"`
	Path      string    `json:"path"`
	// 0 for a body over the limit, RuleRateLimit for a rate limit, RuleBan
	// for a visitor that just got banned
	RuleID   int    `json:"rule_id"`
	Message  string `json:"message"`
	Severity string `json:"severity,omitempty"`
	// What matched: the variable ("ARGS:id") and the start of its value
	Variable string `json:"variable,omitempty"`
	Value    string `json:"value,omitempty"`
	// The request was refused
	Blocked bool `json:"blocked"`
	// Block mode would have refused it (the same as blocked in block mode)
	WouldBlock bool `json:"would_block"`
	// The virtual patch the rule is part of, and its CVEs
	Patch string `json:"patch,omitempty"`
	CVE   string `json:"cve,omitempty"`
	// The body was over the limit: pass (inspected up to it) or refuse
	OverLimit string `json:"over_limit,omitempty"`
	// Its fields are the event's in JSON; without it they're left out
	*Evidence

	anomaly bool
	// The rule is a local patch's in detect
	patchDetect bool
}

// EventRingSize is how many events the gateway keeps.
const EventRingSize = 10000

// events is a fixed-size ring of the latest events.
type events struct {
	mu      sync.Mutex
	started time.Time
	ring    []Event
	next    uint64 // the next event's seq
}

var theEvents = newEvents(EventRingSize)

func newEvents(size int) *events {
	return &events{started: time.Now().UTC(), ring: make([]Event, size), next: 1}
}

func (ev *events) add(list []Event) {
	ev.mu.Lock()
	defer ev.mu.Unlock()
	for _, e := range list {
		e.Seq = ev.next
		ev.ring[int(ev.next%uint64(len(ev.ring)))] = e
		ev.next++
	}
}

// EventPage is GET /docktrine/waf/events's answer.
type EventPage struct {
	// When the ring started: another time means the gateway restarted and
	// seq started again from 1
	Started time.Time `json:"started"`
	// The newest seq there is (0: none yet)
	Last uint64 `json:"last"`
	// Events after the one asked for that the ring no longer has
	Lost uint64 `json:"lost"`
	// Oldest first; ask again after the last one while there are more
	Events []Event `json:"events"`
	More   bool    `json:"more"`
}

// since returns up to limit events after seq.
func (ev *events) since(after uint64, limit int) EventPage {
	ev.mu.Lock()
	defer ev.mu.Unlock()
	p := EventPage{Started: ev.started, Last: ev.next - 1, Events: []Event{}}
	size := uint64(len(ev.ring))
	oldest := uint64(1)
	if ev.next > size {
		oldest = ev.next - size
	}
	from := after + 1
	if from < oldest {
		p.Lost = oldest - from
		from = oldest
	}
	for seq := from; seq < ev.next; seq++ {
		if len(p.Events) == limit {
			p.More = true
			break
		}
		p.Events = append(p.Events, ev.ring[int(seq%size)])
	}
	return p
}

// maxEventPage bounds one answer.
const maxEventPage = 1000

// wafEvents is GET /docktrine/waf/events?after=<seq>&limit=<n>.
func (a *Admin) wafEvents(w http.ResponseWriter, r *http.Request) error {
	if r.Method != http.MethodGet {
		return apiError(http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
	}
	q := r.URL.Query()
	var after uint64
	if s := q.Get("after"); s != "" {
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return apiError(http.StatusBadRequest, fmt.Errorf("after must be a seq"))
		}
		after = n
	}
	limit := maxEventPage
	if s := q.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxEventPage {
			return apiError(http.StatusBadRequest, fmt.Errorf("limit must be 1 to %d", maxEventPage))
		}
		limit = n
	}
	w.Header().Set("Content-Type", "application/json")
	return writeJSON(w, theEvents.since(after, limit))
}
