package lb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Temporary bans (docs/roadmap/security.md): the docktrine_ban handler on
// HTTP routes. The gateway decides and refuses; Docktrine sets the policy,
// stores the bans and gives them back after a restart
// (gateway.Manager.SyncBans).

// BanHandler is the docktrine module's bans.
const BanHandler = "docktrine_ban"

// RuleBan is the rule ID of the event a new ban makes.
const RuleBan = 403

// BanForget is how long after a ban the visitor's next one is still
// longer, as the gateway has it.
const BanForget = 7 * 24 * time.Hour

// Bounds of the bans' settings.
const (
	minBanHits   = 2
	maxBanHits   = 10_000
	minBanTime   = time.Minute
	maxBanWindow = 24 * time.Hour
	maxBanLength = 30 * 24 * time.Hour
	maxBanAllow  = 500
	// MaxManualBan is the longest an admin's ban can be
	MaxManualBan = 365 * 24 * time.Hour
)

// BanSettings are when a visitor (an IPv4 address, or an IPv6 /64) is
// banned, and for how long: Hits requests refused by rate limits or the
// firewall's rules in any Window. The first ban is First long, each next
// one twice the last, up to Longest.
type BanSettings struct {
	Enabled bool     `json:"enabled"`
	Hits    int      `json:"hits" example:"20"`
	Window  Duration `json:"window" swaggertype:"string" example:"10m0s"`
	First   Duration `json:"first" swaggertype:"string" example:"10m0s"`
	Longest Duration `json:"longest" swaggertype:"string" example:"24h0m0s"`
	// Addresses and CIDRs that are never refused. Private addresses, the
	// WireGuard network's and trusted proxies never are either
	Allow []string `json:"allow"`
	// Docktrine's own hostnames too (its UI and registry). Off, so a wrong
	// ban doesn't lock an admin out
	OwnHostnames bool `json:"own_hostnames"`
}

// WithDefaults fills in what isn't set.
func (b BanSettings) WithDefaults() BanSettings {
	if b.Hits == 0 {
		b.Hits = 20
	}
	if b.Window == 0 {
		b.Window = Duration(10 * time.Minute)
	}
	if b.First == 0 {
		b.First = Duration(10 * time.Minute)
	}
	if b.Longest == 0 {
		b.Longest = Duration(24 * time.Hour)
	}
	if b.Allow == nil {
		b.Allow = []string{}
	}
	return b
}

// Validate checks the settings.
func (b BanSettings) Validate() error {
	if b.Hits < minBanHits || b.Hits > maxBanHits {
		return fmt.Errorf("bans: hits must be %d to %d, not %d", minBanHits, maxBanHits, b.Hits)
	}
	if w := time.Duration(b.Window); w < minBanTime || w > maxBanWindow {
		return fmt.Errorf("bans: window must be 1m to 24h, not %s", w)
	}
	first, longest := time.Duration(b.First), time.Duration(b.Longest)
	if first < minBanTime || first > maxBanLength {
		return fmt.Errorf("bans: first must be 1m to 720h (30 days), not %s", first)
	}
	if longest < first || longest > maxBanLength {
		return fmt.Errorf("bans: longest must be first (%s) to 720h (30 days), not %s", first, longest)
	}
	_, err := ParseBanAllow(b.Allow)
	return err
}

// ParseBanAllow checks an allowlist of addresses and CIDRs, and returns it
// as CIDRs, sorted, each once.
func ParseBanAllow(list []string) ([]string, error) {
	return parseNetworks("bans: allow", list, maxBanAllow, nil)
}

// parseNetworks checks a list of addresses and CIDRs, and returns it as
// CIDRs, sorted, each once. check may refuse one, written as s.
func parseNetworks(what string, list []string, most int, check func(p netip.Prefix, s string) error) ([]string, error) {
	var out []netip.Prefix
	for _, s := range list {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		p, err := parsePrefix(s)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		if p.Addr().Is4In6() || strings.Contains(s, "%") {
			return nil, fmt.Errorf("%s: write %q as a plain IPv4 or IPv6 network", what, s)
		}
		if check != nil {
			if err := check(p, s); err != nil {
				return nil, fmt.Errorf("%s: %w", what, err)
			}
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	if len(out) > most {
		return nil, fmt.Errorf("%s: at most %d, not %d", what, most, len(out))
	}
	slices.SortFunc(out, func(a, b netip.Prefix) int {
		if c := a.Addr().Compare(b.Addr()); c != 0 {
			return c
		}
		return a.Bits() - b.Bits()
	})
	names := []string{}
	for _, p := range out {
		names = append(names, p.String())
	}
	return names, nil
}

// ParseBanAddress reads who to ban or lift: an IPv4 address, or an IPv6
// address or /64, which becomes its /64.
func ParseBanAddress(s string) (string, error) {
	s = strings.TrimSpace(s)
	p, err := parsePrefix(s)
	if err != nil || strings.Contains(s, "%") {
		return "", fmt.Errorf("%q isn't an IPv4 address, or an IPv6 address or /64", s)
	}
	a := p.Addr()
	switch bits := p.Bits(); {
	case a.Is4() && bits == 32:
		return a.String(), nil
	case a.Is4In6() && bits == 128:
		return a.Unmap().String(), nil
	case a.Is6() && !a.Is4In6() && (bits == 128 || bits == 64):
		return netip.PrefixFrom(a, 64).Masked().String(), nil
	}
	return "", fmt.Errorf("a ban is of one visitor: an IPv4 address or an IPv6 /64, not %s (a route's deny_ips take networks)", s)
}

// sharedSpace is the carriers' own (RFC 6598), as the gateway has it.
var sharedSpace = netip.MustParsePrefix("100.64.0.0/10")

// NeverBanned says why an address (as ParseBanAddress returns it) can't be
// banned, or "" when it can.
func NeverBanned(address string, s Settings) string {
	p, err := parsePrefix(address)
	if err != nil {
		return "it isn't an address"
	}
	a := p.Addr()
	if !a.IsGlobalUnicast() || a.IsPrivate() || sharedSpace.Contains(a) {
		return "it isn't a public address, and those are never refused"
	}
	in := func(list []string) bool {
		return slices.ContainsFunc(list, func(n string) bool {
			q, err := parsePrefix(n)
			return err == nil && q.Bits() <= p.Bits() && q.Contains(a)
		})
	}
	switch {
	case in(s.Bans.Allow):
		return "it's on the allowlist, which wins over bans"
	case in(s.TrustedProxies):
		return "it's a trusted proxy's, and all of its visitors would be refused"
	case s.Network != "" && in([]string{s.Network}):
		return "it's on the WireGuard network"
	}
	return ""
}

// BanPolicy is the settings as the gateway takes them.
type BanPolicy struct {
	Hash    string   `json:"hash"`
	Enabled bool     `json:"enabled"`
	Hits    int      `json:"hits"`
	Window  Duration `json:"window"`
	First   Duration `json:"first"`
	Longest Duration `json:"longest"`
	Never   []string `json:"never"`
}

// MakeBanPolicy is the gateway's policy for the settings.
func MakeBanPolicy(s Settings) BanPolicy {
	b := s.Bans.WithDefaults()
	p := BanPolicy{Enabled: b.Enabled, Hits: b.Hits, Window: b.Window, First: b.First, Longest: b.Longest,
		Never: slices.Concat([]string{}, b.Allow, s.TrustedProxies)}
	if s.Network != "" {
		p.Never = append(p.Never, s.Network)
	}
	data, _ := json.Marshal(p)
	sum := sha256.Sum256(data)
	p.Hash = hex.EncodeToString(sum[:])
	return p
}

// Ban is a visitor's ban, kept for BanForget after it ends.
type Ban struct {
	// An IPv4 address, or an IPv6 /64
	Address string    `json:"address"`
	Since   time.Time `json:"since"`
	Until   time.Time `json:"until"`
	// How many the visitor had in a row, this one included; 0 for one
	// someone made
	Count  int    `json:"count"`
	Reason string `json:"reason"`
	// The ID of the route whose refusal made it
	Route string `json:"route,omitempty"`
	// What refused visitors are shown, and the ban's event has
	RequestID string `json:"request_id"`
	// Someone made it, not the gateway
	Manual bool   `json:"manual,omitempty"`
	Seq    uint64 `json:"seq,omitempty"`
}

// BanPage is the gateway's bans that changed after a seq.
type BanPage struct {
	Started time.Time `json:"started"`
	Policy  string    `json:"policy"`
	Bans    []Ban     `json:"bans"`
	More    bool      `json:"more"`
}

// Bans reads the bans that changed after a seq.
func (c *AdminClient) Bans(ctx context.Context, after uint64) (*BanPage, error) {
	data, err := c.do(ctx, http.MethodGet, "/docktrine/bans?after="+strconv.FormatUint(after, 10), nil)
	if err != nil {
		return nil, err
	}
	var p BanPage
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// PutBans sets the policy, unless it's nil, and adds bans.
func (c *AdminClient) PutBans(ctx context.Context, policy *BanPolicy, bans []Ban) error {
	body, err := json.Marshal(struct {
		Policy *BanPolicy `json:"policy,omitempty"`
		Bans   []Ban      `json:"bans,omitempty"`
	}{policy, bans})
	if err != nil {
		return err
	}
	_, err = c.do(ctx, http.MethodPut, "/docktrine/bans", body)
	return err
}

// LiftBan lifts one.
func (c *AdminClient) LiftBan(ctx context.Context, address string) error {
	_, err := c.do(ctx, http.MethodDelete, "/docktrine/bans?address="+url.QueryEscape(address), nil)
	return err
}

// renderBan is the route's docktrine_ban handler, or nil when its visitors
// can't be banned: bans are off, only devices of the private network reach
// it, or it's Docktrine's own and those are left out.
func renderBan(r *Route, s Settings) obj {
	if !s.CanBan || !s.Bans.Enabled || r.IsPrivateHTTP() || r.Source == SourceSystem && !s.Bans.OwnHostnames {
		return nil
	}
	return obj{"handler": BanHandler, "route": strconv.FormatInt(r.ID, 10)}
}
