package docktrine

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

func init() {
	caddy.RegisterModule(Ban{})
}

// Ban refuses the visitors who are banned, first of a route's handlers:
//
//	{"handler": "docktrine_ban", "route": "12"}
//
// Requests that a rate limit or the firewall's rules refuse further down
// count against their visitor (banHit), and enough of them in a while ban
// it: for BanPolicy.First, then twice as long each time, up to Longest.
// Only routes with this handler count, and only those refuse.
//
// The policy and the bans are in theBans, not in the config: Docktrine
// sets them through the admin socket, reads the new ones and gives them
// all back after a restart. Until then nobody is banned.
type Ban struct {
	// The route's ID in Docktrine
	Route string `json:"route"`

	store *banStore
	sink  *events
}

// RuleBan is the rule ID of the event a new ban makes, after the status
// it answers with. No rule set has a rule this low.
const RuleBan = 403

const (
	// maxBans bounds the bans there are at once: past it no address is
	// banned until one ends. Limits and rules still refuse.
	maxBans = 20_000
	// maxBanCounters bounds the visitors whose refused requests are counted
	maxBanCounters = 1 << 14
	// banForget is how long after a ban its next is still a longer one.
	// Docktrine keeps bans as long (lb.BanForget)
	banForget = 7 * 24 * time.Hour
	// maxBanPage bounds one answer
	maxBanPage = 1000
)

// BanPolicy is when a visitor is banned and for how long.
type BanPolicy struct {
	// Docktrine's hash of what it sent, handed back by GET
	Hash    string `json:"hash"`
	Enabled bool   `json:"enabled"`
	// So many refused requests in any Window
	Hits   int            `json:"hits"`
	Window caddy.Duration `json:"window"`
	// The first ban's length, and the most one gets to
	First   caddy.Duration `json:"first"`
	Longest caddy.Duration `json:"longest"`
	// Addresses and CIDRs that are never refused, whatever their ban.
	// Private addresses never are either
	Never []string `json:"never"`

	never []netip.Prefix
}

func (p *BanPolicy) check() error {
	if p.Enabled {
		if p.Hits < 2 {
			return fmt.Errorf("hits must be 2 or more, not %d", p.Hits)
		}
		if p.Window <= 0 || p.First <= 0 || p.Longest < p.First {
			return fmt.Errorf("window and first must be positive, and longest at least first")
		}
	}
	p.never = nil
	for _, s := range p.Never {
		n, err := netip.ParsePrefix(s)
		if err != nil {
			a, aerr := netip.ParseAddr(s)
			if aerr != nil {
				return fmt.Errorf("never: %q isn't an address or a CIDR", s)
			}
			n = netip.PrefixFrom(a, a.BitLen())
		}
		p.never = append(p.never, n.Masked())
	}
	return nil
}

// BanRecord is a visitor's ban, kept for banForget after it ends.
type BanRecord struct {
	// An IPv4 address, or an IPv6 /64
	Address string    `json:"address"`
	Since   time.Time `json:"since"`
	Until   time.Time `json:"until"`
	// How many the visitor had, this one included; 0 for one an admin made
	Count  int    `json:"count"`
	Reason string `json:"reason"`
	// The route whose refusal made it
	Route string `json:"route,omitempty"`
	// What the refused see, and the event has
	RequestID string `json:"request_id"`
	Manual    bool   `json:"manual,omitempty"`
	// Counted up with every change since the gateway started
	Seq uint64 `json:"seq,omitempty"`
}

// banStore has every ban; it belongs to the process, like the limits'
// counters.
type banStore struct {
	started time.Time
	now     func() time.Time
	hits    *limitStore

	mu     sync.RWMutex
	policy BanPolicy
	bans   map[uint64]*BanRecord
	seq    uint64
}

var theBans = newBanStore()

func newBanStore() *banStore {
	return &banStore{started: time.Now().UTC(), now: time.Now, hits: newLimitStore(maxBanCounters), bans: map[uint64]*BanRecord{}}
}

// CaddyModule returns the module's information.
func (Ban) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "http.handlers.docktrine_ban",
		New: func() caddy.Module { return new(Ban) },
	}
}

// Provision finds the bans.
func (b *Ban) Provision(caddy.Context) error {
	if b.Route == "" {
		return fmt.Errorf("docktrine_ban: route is required")
	}
	if b.store == nil {
		b.store = theBans
	}
	if b.sink == nil {
		b.sink = theEvents
	}
	return nil
}

// banVar is where a request carries its route's Ban, for banHit.
const banVar = "docktrine_ban"

// ServeHTTP refuses a banned visitor's request.
func (b *Ban) ServeHTTP(rw http.ResponseWriter, r *http.Request, next caddyhttp.Handler) error {
	rec, left, ok := b.store.banned(clientAddress(r))
	if !ok {
		caddyhttp.SetVar(r.Context(), banVar, b)
		return next.ServeHTTP(rw, r)
	}
	why := "Your address is blocked for a while, after too many refused requests."
	if rec.Manual {
		why = "Your address is blocked for now."
	}
	rw.Header().Set("Retry-After", strconv.FormatInt(int64((left+time.Second-1)/time.Second), 10))
	return refuse(rw, r, http.StatusForbidden, rec.RequestID, why)
}

// banHit counts a refused request against its visitor, on a route with
// bans.
func banHit(r *http.Request, client string) {
	b, ok := caddyhttp.GetVar(r.Context(), banVar).(*Ban)
	if !ok {
		return
	}
	rec, p := b.store.hit(client, b.Route)
	if rec == nil {
		return
	}
	length := shortDuration(rec.Until.Sub(rec.Since))
	b.sink.add([]Event{{
		Time: rec.Since, RequestID: rec.RequestID, Route: b.Route, Client: client,
		Method: truncate(r.Method, maxMethod), Host: truncate(r.Host, maxHost), Path: truncate(r.URL.Path, maxPath),
		RuleID: RuleBan, Message: "Banned for " + length + ": " + rec.Reason, Severity: "warning",
		Variable: "requests", Value: fmt.Sprintf("%d refused in %s, ban %d", p.Hits, shortDuration(time.Duration(p.Window)), rec.Count),
		Blocked: true, WouldBlock: true,
	}})
}

// exempt reports whether an address is never refused: the policy's, and
// every one that isn't on the internet.
func (p *BanPolicy) exempt(client string) bool {
	a, err := netip.ParseAddr(client)
	if err != nil {
		// Not one visitor's
		return true
	}
	a = a.Unmap().WithZone("")
	if !a.IsGlobalUnicast() || a.IsPrivate() || sharedSpace.Contains(a) {
		return true
	}
	return slices.ContainsFunc(p.never, func(n netip.Prefix) bool { return n.Contains(a) })
}

// sharedSpace is the carriers' own (RFC 6598), private like RFC 1918's.
var sharedSpace = netip.MustParsePrefix("100.64.0.0/10")

// banned is the ban a visitor is under, and how long it has left.
func (s *banStore) banned(client string) (BanRecord, time.Duration, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.policy.Enabled || len(s.bans) == 0 {
		return BanRecord{}, 0, false
	}
	rec := s.bans[visitorOf(client)]
	if rec == nil {
		return BanRecord{}, 0, false
	}
	left := rec.Until.Sub(s.now())
	// Only now: nearly nobody is banned
	if left <= 0 || s.policy.exempt(client) {
		return BanRecord{}, 0, false
	}
	return *rec, left, true
}

// hit counts a refused request, and returns the ban it leads to, if it
// does.
func (s *banStore) hit(client, route string) (*BanRecord, BanPolicy) {
	s.mu.RLock()
	p := s.policy
	s.mu.RUnlock()
	if !p.Enabled || p.exempt(client) {
		return nil, p
	}
	k := limitKey{visitor: visitorOf(client)}
	if s.hits.take(k, p.Hits-1, time.Duration(p.Window)).ok {
		return nil, p
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UTC().Truncate(time.Millisecond)
	count := 1
	if old := s.bans[k.visitor]; old != nil {
		if now.Before(old.Until) {
			// Banned while this request was on its way
			return nil, p
		}
		if now.Sub(old.Until) < banForget {
			count = old.Count + 1
		}
	} else if len(s.bans) >= maxBans && !s.dropEnded(now) {
		return nil, p
	}
	length := time.Duration(p.First)
	for i := 1; i < count && length < time.Duration(p.Longest); i++ {
		length *= 2
	}
	length = min(length, time.Duration(p.Longest))
	rec := &BanRecord{
		Address: banAddress(client), Since: now, Until: now.Add(length), Count: count,
		Reason: fmt.Sprintf("%d refused requests in %s", p.Hits, shortDuration(time.Duration(p.Window))),
		Route:  route, RequestID: requestID(newID()),
	}
	s.put(k.visitor, rec)
	// Its next ban, or one after this is lifted, takes as many again
	s.hits.reset(k)
	out := *rec
	return &out, p
}

// put stores a record as the latest change. Callers hold mu.
func (s *banStore) put(visitor uint64, rec *BanRecord) {
	s.seq++
	rec.Seq = s.seq
	s.bans[visitor] = rec
}

// dropEnded makes room: the bans that are forgotten go, or else a tenth of
// those that ended, the earliest first. Callers hold mu.
func (s *banStore) dropEnded(now time.Time) bool {
	s.forget(now)
	if len(s.bans) < maxBans {
		return true
	}
	var ended []uint64
	for v, b := range s.bans {
		if !now.Before(b.Until) {
			ended = append(ended, v)
		}
	}
	slices.SortFunc(ended, func(a, b uint64) int { return s.bans[a].Until.Compare(s.bans[b].Until) })
	for _, v := range ended[:min(len(ended), maxBans/10)] {
		delete(s.bans, v)
	}
	return len(ended) > 0
}

func (s *banStore) forget(now time.Time) {
	for v, b := range s.bans {
		if now.Sub(b.Until) >= banForget {
			delete(s.bans, v)
		}
	}
}

// banAddress is the visitor an address counts as, in words: itself, or its
// IPv6 /64.
func banAddress(client string) string {
	a, err := netip.ParseAddr(client)
	if err != nil {
		return client
	}
	if a = a.Unmap().WithZone(""); a.Is4() {
		return a.String()
	}
	return netip.PrefixFrom(a, 64).Masked().String()
}

// parseBanAddress reads an address, or a /32 or /64 as banAddress writes it.
func parseBanAddress(s string) (string, error) {
	if p, err := netip.ParsePrefix(s); err == nil && (p.Addr().Is4() && p.Bits() == 32 || p.Addr().Is6() && !p.Addr().Is4In6() && p.Bits() == 64) {
		return p.Addr().String(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return "", fmt.Errorf("%q isn't an IPv4 address or an IPv6 /64", s)
	}
	return a.String(), nil
}

// BanUpdate is what PUT /docktrine/bans takes: the policy, when there is
// one, and bans to add to those there are. A visitor whose ban here is
// newer keeps it.
type BanUpdate struct {
	Policy *BanPolicy  `json:"policy,omitempty"`
	Bans   []BanRecord `json:"bans,omitempty"`
}

func (s *banStore) update(u BanUpdate) error {
	if u.Policy != nil {
		if err := u.Policy.check(); err != nil {
			return err
		}
	}
	visitors := make([]uint64, len(u.Bans))
	for i := range u.Bans {
		a, err := parseBanAddress(u.Bans[i].Address)
		if err != nil {
			return err
		}
		u.Bans[i].Address, visitors[i] = banAddress(a), visitorOf(a)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if u.Policy != nil {
		s.policy = *u.Policy
	}
	for i := range u.Bans {
		if old := s.bans[visitors[i]]; old != nil && old.Since.After(u.Bans[i].Since) {
			continue
		}
		rec := u.Bans[i]
		s.put(visitors[i], &rec)
	}
	return nil
}

// lift forgets a visitor's ban, and what was counted against it.
func (s *banStore) lift(address string) error {
	a, err := parseBanAddress(address)
	if err != nil {
		return err
	}
	v := visitorOf(a)
	s.mu.Lock()
	delete(s.bans, v)
	s.mu.Unlock()
	s.hits.reset(limitKey{visitor: v})
	return nil
}

// BanPage is GET /docktrine/bans's answer.
type BanPage struct {
	// When the gateway started: another time means it lost its bans, and
	// seq started again from 1
	Started time.Time `json:"started"`
	// The policy's hash, empty while there's none
	Policy string `json:"policy"`
	// The bans changed after the seq asked for, in order; ask again after
	// the last one while there are more
	Bans []BanRecord `json:"bans"`
	More bool        `json:"more"`
}

func (s *banStore) since(after uint64, limit int) BanPage {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := BanPage{Started: s.started, Policy: s.policy.Hash, Bans: []BanRecord{}}
	if after >= s.seq {
		return p
	}
	s.forget(s.now())
	for _, b := range s.bans {
		if b.Seq > after {
			p.Bans = append(p.Bans, *b)
		}
	}
	slices.SortFunc(p.Bans, func(a, b BanRecord) int {
		if a.Seq < b.Seq {
			return -1
		}
		return 1
	})
	if len(p.Bans) > limit {
		p.Bans, p.More = p.Bans[:limit], true
	}
	return p
}

// bans are the admin endpoints:
//
//	GET    /docktrine/bans?after=<seq>      the bans changed since (a BanPage)
//	PUT    /docktrine/bans                  sets the policy and adds bans (a BanUpdate)
//	DELETE /docktrine/bans?address=<a>      lifts one
func (a *Admin) bans(w http.ResponseWriter, r *http.Request) error {
	switch r.Method {
	case http.MethodGet:
		var after uint64
		if s := r.URL.Query().Get("after"); s != "" {
			n, err := strconv.ParseUint(s, 10, 64)
			if err != nil {
				return apiError(http.StatusBadRequest, fmt.Errorf("after must be a seq"))
			}
			after = n
		}
		w.Header().Set("Content-Type", "application/json")
		return writeJSON(w, theBans.since(after, maxBanPage))
	case http.MethodPut:
		var u BanUpdate
		dec := json.NewDecoder(io.LimitReader(r.Body, 32<<20))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&u); err != nil {
			return apiError(http.StatusBadRequest, fmt.Errorf("decoding the bans: %w", err))
		}
		if err := theBans.update(u); err != nil {
			return apiError(http.StatusBadRequest, err)
		}
	case http.MethodDelete:
		if err := theBans.lift(r.URL.Query().Get("address")); err != nil {
			return apiError(http.StatusBadRequest, err)
		}
	default:
		return apiError(http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// Interface guards
var (
	_ caddy.Provisioner           = (*Ban)(nil)
	_ caddyhttp.MiddlewareHandler = (*Ban)(nil)
)
