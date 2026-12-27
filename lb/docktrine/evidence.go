package docktrine

import (
	"net/http"
	"time"

	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

// Evidence is what tells a customer from a scanner, on the events of rules
// and bodies over the limit. Those of rate limits and bans have none, nor
// those of a patch test. Design: "Evidence" in
// docs/plans/firewall-exceptions.md.
type Evidence struct {
	// How the request was answered once the firewall let it through; 0 when
	// it was refused
	Status int `json:"status"`
	// The visitor's requests on this route in the last hour, before this
	// one, that matched nothing and got a 2xx or 304; at most 1000
	ClientOK int `json:"client_ok"`
	// It carried a cookie or Authorization: never which
	Credentials bool `json:"credentials"`
}

// How long, how many visitors of a route, and up to how much a visitor's
// answered requests are counted
const (
	answeredFor = time.Hour
	maxAnswered = 1 << 17
	answeredCap = 1000
)

// theAnswered counts them, per route and visitor: counters of limitstore.go,
// so they're bounded (18 MiB), the longest unused go first, and a config
// load doesn't reset them.
var theAnswered = newLimitStore(maxAnswered)

func (w *WAF) answeredKey(client string) limitKey {
	return limitKey{w.answered, visitorOf(client)}
}

// serve hands on a request the firewall lets through. Its events wait for
// the answer's status; one that matched nothing counts for its visitor when
// it's answered well.
func (w *WAF) serve(rw http.ResponseWriter, r *http.Request, next caddyhttp.Handler, client string, events []Event) error {
	if w.sink != nil {
		// A test: its requests are nobody's
		w.sink.add(events)
		return next.ServeHTTP(rw, r)
	}
	if len(events) == 0 {
		return serveNoting(rw, r, next, func(status int) {
			if status >= 200 && status < 300 || status == http.StatusNotModified {
				theAnswered.count(w.answeredKey(client), answeredCap, answeredFor)
			}
		})
	}
	ev := w.evidence(r, client)
	return serveNoting(rw, r, next, func(status int) {
		ev.Status = status
		w.addWith(ev, events)
	})
}

// logRefused logs the events of a request that never reached the app.
func (w *WAF) logRefused(r *http.Request, client string, events []Event) {
	if w.sink != nil {
		w.sink.add(events)
		return
	}
	w.addWith(w.evidence(r, client), events)
}

// evidence is what's known of a request before it's answered.
func (w *WAF) evidence(r *http.Request, client string) *Evidence {
	return &Evidence{
		ClientOK:    theAnswered.seen(w.answeredKey(client)),
		Credentials: r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "",
	}
}

// addWith logs a request's events, which share its evidence: it doesn't
// change any more.
func (w *WAF) addWith(ev *Evidence, events []Event) {
	for i := range events {
		events[i].Evidence = ev
	}
	w.events().add(events)
}
