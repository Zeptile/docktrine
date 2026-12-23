package deploy

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
)

// An app's firewall comes from docktrine.yaml's http.firewall: each deploy
// writes it on the environment's HTTP route (nil: the load balancer's
// default), so it changes with the config like the rest of the route. See
// docs/manifest.md, "The firewall".

// logFirewallChange writes to a deploy's log what the deploy changes in
// the firewall of its HTTP route (after; existing are the environment's
// routes before it), and, when it turns block on, what block mode would
// have refused in the last days.
func (d *Deployer) logFirewallChange(ctx context.Context, log *deployLog, existing []lb.Route, after *lb.Route) {
	s, err := d.db.GetLBSettings()
	if err != nil {
		return
	}
	now := lb.EffectiveFirewall(*after, s.Firewall)
	var before *lb.Route
	for i := range existing {
		if existing[i].Kind == lb.KindHTTP {
			before = &existing[i]
		}
	}
	from := "docktrine.yaml"
	if after.Firewall.IsZero() {
		from = "the load balancer's default"
	}
	if before == nil {
		if now.Mode != lb.FirewallOff {
			log.Printf("Firewall: %s (%s)", DescribeFirewall(now), from)
		}
	} else {
		was := lb.EffectiveFirewall(*before, s.Firewall)
		if sameFirewall(was, now) {
			return
		}
		log.Printf("Firewall: %s (%s); it was %s", DescribeFirewall(now), from, DescribeFirewall(was))
		if now.Mode == lb.FirewallBlock && was.Mode != lb.FirewallBlock {
			if bp, err := d.blockPreview(before.ID, time.Now()); err == nil {
				log.Printf("Firewall: in the last %d days, block mode would have refused %s", BlockPreviewDays, describeBlockPreview(bp))
			}
		}
	}
	if now.Mode != lb.FirewallOff && d.lb != nil && d.lb.NoWAF(ctx) {
		log.Printf("Firewall: %s", FirewallUnused)
	}
}

// logRateLimitChange writes to a deploy's log what the deploy changes in
// the rate limits of its HTTP route (docktrine.yaml's http.rate_limits).
func (d *Deployer) logRateLimitChange(ctx context.Context, log *deployLog, existing []lb.Route, after *lb.Route) {
	var was []lb.RateLimit
	for i := range existing {
		if existing[i].Kind == lb.KindHTTP {
			was = existing[i].Options.RateLimits
		}
	}
	from, to := lb.DescribeRateLimits(was), lb.DescribeRateLimits(after.Options.RateLimits)
	if from == to {
		return
	}
	log.Printf("Rate limits: %s; before: %s", to, from)
	if w := d.rateLimitsUnused(ctx, after); w != "" {
		log.Printf("Rate limits: %s", w)
	}
}

// DescribeFirewall is an effective firewall in words: "block, paranoia 2,
// 2 exclusions".
func DescribeFirewall(f lb.Firewall) string {
	if f.Mode == lb.FirewallOff || f.Mode == "" {
		return "off"
	}
	parts := []string{f.Mode, "paranoia " + strconv.Itoa(f.Paranoia)}
	if f.BodyLimit != 0 && f.BodyLimit != lb.DefaultFirewallBodyLimit {
		parts = append(parts, fmt.Sprintf("body limit %d bytes", f.BodyLimit))
	}
	switch n := len(f.Exclusions); n {
	case 0:
	case 1:
		parts = append(parts, "1 exclusion")
	default:
		parts = append(parts, strconv.Itoa(n)+" exclusions")
	}
	return strings.Join(parts, ", ")
}

func sameFirewall(a, b lb.Firewall) bool {
	if a.Mode == lb.FirewallOff && b.Mode == lb.FirewallOff {
		return true
	}
	if a.Mode != b.Mode || a.Paranoia != b.Paranoia || a.BodyLimit != b.BodyLimit || !slices.Equal(a.Exclusions, b.Exclusions) {
		return false
	}
	x, y := a.OverLimit, b.OverLimit
	if x == nil || y == nil {
		return x == y
	}
	return x.Uploads == y.Uploads && x.Others == y.Others && slices.Equal(x.UploadTypes, y.UploadTypes)
}

func describeBlockPreview(bp *BlockPreview) string {
	if bp.Requests == 0 {
		return "no requests"
	}
	out := fmt.Sprintf("%d requests", bp.Requests)
	if bp.Requests == 1 {
		out = "1 request"
	}
	var rules []string
	for i, r := range bp.Rules {
		if i == 5 {
			rules = append(rules, "…")
			break
		}
		rules = append(rules, fmt.Sprintf("rule %s: %d", r.Key, r.Requests))
	}
	if len(rules) > 0 {
		out += " (" + strings.Join(rules, ", ") + ")"
	}
	return out + "; see the Firewall page's events"
}

// EnvironmentFirewall is the firewall of an environment's HTTP route, as
// its page shows it.
type EnvironmentFirewall struct {
	RouteID int64 `json:"route_id"`
	// What the route runs: its own settings over the default's
	Firewall lb.Firewall `json:"firewall"`
	// docktrine.yaml, or default when it sets nothing
	From string `json:"from" enums:"docktrine.yaml,default"`
	// The gateway's image has no firewall, so it doesn't run
	Unused bool `json:"unused,omitempty"`
	// docktrine.yaml's http.rate_limits, which run with the firewall off too
	RateLimits []lb.RateLimit `json:"rate_limits,omitempty"`
	// The gateway's image has no rate limits, so they don't run
	RateLimitsUnused bool `json:"rate_limits_unused,omitempty"`
}

// EnvironmentFirewall is the firewall of env's route on the load
// balancer, nil when it has none (no hostnames, or they go through NPM).
func (d *Deployer) EnvironmentFirewall(ctx context.Context, env *database.Environment) (*EnvironmentFirewall, error) {
	r, err := d.EnvironmentRoute(env)
	if err != nil || r == nil {
		return nil, err
	}
	s, err := d.db.GetLBSettings()
	if err != nil {
		return nil, err
	}
	out := &EnvironmentFirewall{RouteID: r.ID, Firewall: lb.EffectiveFirewall(*r, s.Firewall), From: "default"}
	if !r.Firewall.IsZero() {
		out.From = "docktrine.yaml"
	}
	out.RateLimits = r.Options.RateLimits
	out.RateLimitsUnused = d.rateLimitsUnused(ctx, r) != ""
	out.Unused = out.Firewall.Mode != lb.FirewallOff && d.lb != nil && d.lb.NoWAF(ctx)
	return out, nil
}
