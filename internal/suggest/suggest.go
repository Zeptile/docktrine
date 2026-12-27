// Package suggest finds, in the firewall's events of a route, the exclusions
// its app needs: what customers ran into, told from what attackers did. It
// only ever suggests; a person adds an exclusion. What users are told
// of it: "How it decides" in docs/firewall.md.
package suggest

import (
	"cmp"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/exclusions"
	"github.com/Zeptile/docktrine/internal/lb"
)

// The three answers.
const (
	// The app's own requests: the exclusion is offered
	Likely = "likely"
	// Customers ran into it, but something is missing
	Unclear = "unclear"
	// Nothing says it's the app's
	LeftAlone = "left_alone"
)

// maxListed is how many paths, variables and the like a suggestion lists.
const maxListed = 20

// Suggestion is a rule that refused requests under a path, or would have in
// block mode, and what's thought of it.
type Suggestion struct {
	Rule int `json:"rule"`
	// The rule's own message, not what it matched
	Message string `json:"message"`
	// The path it's about: the exclusion's when it's likely, else what the
	// requests share without their IDs. Empty when they're all over the route
	Path   string `json:"path"`
	Answer string `json:"answer" enums:"likely,unclear,left_alone"`
	// Only when it's likely
	Exclusion *lb.FirewallExclusion `json:"exclusion"`
	// What speaks for it being the app's own, and what against
	For     []string `json:"for"`
	Against []string `json:"against"`

	// Everybody's requests, and how many visitors made them
	Requests int `json:"requests"`
	Visitors int `json:"visitors"`
	// Of those the visitors who used the app normally before, and of these
	// the ones with a session (a cookie or Authorization)
	Customers int `json:"customers"`
	Sessions  int `json:"sessions"`
	// Requests an older gateway image sent no evidence for: nobody knows
	// whether they were customers'
	Unknown int `json:"unknown"`

	// These are the customers' alone, when there are any
	Methods []string `json:"methods"`
	// What matched: where in the request, never the value
	Variables []string `json:"variables"`
	// The paths requested, at most 20, and how many there are
	Paths     []string `json:"paths"`
	PathCount int      `json:"path_count"`
	// Likely ones: other paths the route has seen that the exclusion covers
	Also      []string `json:"also"`
	AlsoCount int      `json:"also_count"`
	// Likely ones: several paths were joined, so it covers everything under
	// Path, seen or not
	Joined bool `json:"joined"`
	// What it covers: the paths requested, without their IDs. For telling
	// whether one that was put away covers more now
	Places []string `json:"-"`

	First time.Time `json:"first"`
	Last  time.Time `json:"last"`
}

// group is the refused requests of a rule under a path.
type group struct {
	rule   int
	path   string
	events []event
	// Those of customers
	customers []event
	against   []string
}

type groupKey struct {
	rule int
	path string
}

// visitor is what one did on the route, all its events together.
type visitor struct {
	never bool
	paths []string
	// It matches on more paths than a customer would
	wide bool
}

// Visitor is who an address counts as, as for rate limits and the gateway's
// evidence: itself in IPv4, its /64 in IPv6.
func Visitor(client string) string {
	a, err := netip.ParseAddr(client)
	if err != nil {
		return ""
	}
	if a = a.Unmap(); a.Is4() {
		return a.String()
	}
	p, _ := a.WithZone("").Prefix(64)
	return p.String()
}

type requestKey struct{ gateway, id string }

// event is one with whose it is, worked out once.
type event struct {
	*database.WAFEvent
	visitor string
}

func (e event) request() requestKey { return requestKey{e.Gateway, e.RequestID} }

func known(e *database.WAFEvent) bool {
	return e.Status != nil && e.ClientOK != nil && e.Credentials != nil
}

// Judge judges the events of one route, in any order. have are the
// exclusions it has: what they cover isn't looked at again. The likely come
// first, then the unclear, then those left alone, each those most customers
// ran into first.
func Judge(events []database.WAFEvent, have []lb.FirewallExclusion) []Suggestion {
	visitors := map[string]*visitor{}
	var refused []event
	byRequest := map[requestKey][]event{}
	seen := map[string]bool{}
	addresses := map[string]string{}
	for i := range events {
		e := event{WAFEvent: &events[i]}
		if excluded(have, e.RuleID, e.Path) {
			continue
		}
		seen[e.Path] = true
		who, ok := addresses[e.Client]
		if !ok {
			who = Visitor(e.Client)
			addresses[e.Client] = who
		}
		e.visitor = who
		v := visitors[who]
		if v == nil {
			v = &visitor{}
			visitors[who] = v
		}
		v.paths = append(v.paths, e.Path)
		v.never = v.never || never(e.RuleID) != ""
		if e.Action != lb.ActionLogged {
			refused = append(refused, e)
			byRequest[e.request()] = append(byRequest[e.request()], e)
		}
	}
	for _, v := range visitors {
		slices.Sort(v.paths)
		v.paths = slices.Compact(v.paths)
		// Each one's own, or a scanner's paths could turn a customer's into IDs
		v.wide = len(v.paths) > maxPaths && len(prefixes(v.paths)) > maxPaths
	}
	ordinary := func(e event) bool {
		v := visitors[e.visitor]
		return !v.never && !v.wide
	}
	customer := func(e event) bool { return known(e.WAFEvent) && *e.ClientOK >= minUse && ordinary(e) }

	// Paths are folded by the customers' alone, for the same reason; what the
	// others requested then joins those or stays apart
	var theirs []string
	for _, e := range refused {
		if customer(e) {
			theirs = append(theirs, e.Path)
		}
	}
	all := slices.Sorted(maps.Keys(seen))
	folded, others := exclusions.Fold(theirs), exclusions.Fold(all)
	groups := map[groupKey]*group{}
	keyOf := func(e event) groupKey {
		p, ok := folded[e.Path]
		if !ok {
			p = others[e.Path]
		}
		return groupKey{e.RuleID, p}
	}
	for _, e := range refused {
		k := keyOf(e)
		g := groups[k]
		if g == nil {
			g = &group{rule: k.rule, path: k.path}
			groups[k] = g
		}
		g.events = append(g.events, e)
		if customer(e) {
			g.customers = append(g.customers, e)
		}
	}

	answers := map[groupKey]string{}
	for k, g := range groups {
		answers[k] = g.judge(ordinary)
	}
	offers := settle(groups, answers, byRequest, keyOf, theirs)

	var out []Suggestion
	used := map[groupKey]bool{}
	for _, x := range offers {
		// Several groups can share an exclusion: /profile and /profile/photo
		var gs []*group
		for _, k := range sortedKeys(groups) {
			if answers[k] == Likely && !used[k] && k.rule == x.Rule && strings.HasPrefix(k.path, x.Path) {
				used[k] = true
				gs = append(gs, groups[k])
			}
		}
		x.See(all)
		s := describe(Likely, x.Path, gs)
		b := x.LB()
		s.Exclusion, s.Joined = &b, x.Joined
		s.Also, s.AlsoCount = capped(x.Also)
		out = append(out, s)
	}
	for _, k := range sortedKeys(groups) {
		if !used[k] {
			out = append(out, describe(answers[k], k.path, []*group{groups[k]}))
		}
	}
	order := []string{Likely, Unclear, LeftAlone}
	slices.SortStableFunc(out, func(a, b Suggestion) int {
		return cmp.Or(cmp.Compare(slices.Index(order, a.Answer), slices.Index(order, b.Answer)),
			cmp.Compare(b.Customers, a.Customers), cmp.Compare(b.Requests, a.Requests),
			cmp.Compare(a.Rule, b.Rule), cmp.Compare(a.Path, b.Path))
	})
	return out
}

func excluded(have []lb.FirewallExclusion, rule int, path string) bool {
	return slices.ContainsFunc(have, func(x lb.FirewallExclusion) bool {
		return x.Rule == rule && strings.HasPrefix(path, x.Path)
	})
}

// prefixes are the paths without their IDs.
func prefixes(paths []string) map[string]bool {
	out := map[string]bool{}
	for _, p := range exclusions.Fold(paths) {
		out[p] = true
	}
	return out
}

func sortedKeys(groups map[groupKey]*group) []groupKey {
	return slices.SortedFunc(maps.Keys(groups), func(a, b groupKey) int {
		return cmp.Or(cmp.Compare(a.rule, b.rule), cmp.Compare(a.path, b.path))
	})
}

// judge is a group's answer by itself: a likely one can still turn out to
// need another exclusion, or to have none to offer.
func (g *group) judge(ordinary func(event) bool) string {
	say := func(f string, a ...any) { g.against = append(g.against, fmt.Sprintf(f, a...)) }
	if why := never(g.rule); why != "" {
		say("%s", why)
		return LeftAlone
	}
	if !enough(g.customers) {
		// The same measure for those nobody knows about, or an older gateway
		// would hide everything
		var unknown []event
		for _, e := range g.events {
			if !known(e.WAFEvent) && ordinary(e) {
				unknown = append(unknown, e)
			}
		}
		if enough(unknown) {
			say("the load balancer's image was too old to say how its visitors used the app")
			return Unclear
		}
		if len(g.customers) == 0 {
			say("nobody who asked for it used the app normally before")
		} else {
			// Several would have been enough
			say("only 1 visitor who used the app normally before, and fewer than %d tries", minTries)
		}
		return LeftAlone
	}
	sessions := map[string]bool{}
	isForm := true
	for _, e := range g.customers {
		if *e.Credentials {
			sessions[e.visitor] = true
		}
		isForm = isForm && form(e.WAFEvent)
	}
	if answered, not := g.answered(); not > answered {
		say("the app refused %d of %s it got", not, plural(answered+not, "request"))
		return LeftAlone
	}
	if !isForm {
		say("the rule looks at what's in the request, where an attack and a customer's text look alike")
	}
	if len(sessions) < minSessions {
		say("%s had a session, of the %d it takes", plural(len(sessions), "customer"), minSessions)
	}
	if len(g.against) > 0 {
		return Unclear
	}
	return Likely
}

// answered counts how the app answered customers' requests that reached it.
func (g *group) answered() (well, not int) {
	for _, e := range g.customers {
		switch {
		case *e.Status >= 200 && *e.Status < 300:
			well++
		case *e.Status != 0:
			not++
		}
	}
	return well, not
}

// enough: several visitors, or one who kept trying.
func enough(events []event) bool {
	by := visitorsOf(events)
	for _, requests := range by {
		if len(requests) >= minTries {
			return true
		}
	}
	return len(by) >= minCustomers
}

func visitorsOf(events []event) map[string]map[requestKey]bool {
	by := map[string]map[requestKey]bool{}
	for _, e := range events {
		v := e.visitor
		if by[v] == nil {
			by[v] = map[requestKey]bool{}
		}
		by[v][e.request()] = true
	}
	return by
}

// settle takes from the likely ones those whose requests matched something
// that isn't likely, or that have no exclusion to offer, until all that's left
// would let its requests pass. It returns their exclusions.
func settle(groups map[groupKey]*group, answers map[groupKey]string, byRequest map[requestKey][]event,
	keyOf func(event) groupKey, customers []string) []exclusions.Exclusion {
	for {
		changed := false
		drop := func(k groupKey, why string) {
			answers[k], changed = Unclear, true
			groups[k].against = append(groups[k].against, why)
		}
		var refused []exclusions.Refused
		for _, k := range sortedKeys(groups) {
			if answers[k] != Likely {
				continue
			}
			g := groups[k]
			other := map[int]bool{}
			for _, e := range g.customers {
				for _, o := range byRequest[e.request()] {
					if o.RuleID != k.rule && answers[keyOf(o)] != Likely {
						other[o.RuleID] = true
					}
				}
			}
			if len(other) > 0 {
				var ids []string
				for _, id := range slices.Sorted(maps.Keys(other)) {
					ids = append(ids, ruleName(id))
				}
				drop(k, "the same requests also matched "+strings.Join(ids, ", ")+", so this alone wouldn't let them pass")
				continue
			}
			for _, e := range g.customers {
				refused = append(refused, exclusions.Refused{Rule: e.RuleID, Message: e.Message, Path: e.Path})
			}
		}
		found := exclusions.Find(refused, customers)
		var offers []exclusions.Exclusion
		for _, x := range found {
			if x.Why == "" {
				offers = append(offers, x)
				continue
			}
			for _, p := range x.For {
				if k := keyOf(event{WAFEvent: &database.WAFEvent{RuleID: x.Rule, Path: p}}); answers[k] == Likely {
					drop(k, x.Why+": docktrine.yaml or waf exclude can still do it by hand")
				}
			}
		}
		if !changed {
			return offers
		}
	}
}

func ruleName(id int) string {
	if id == 0 {
		return "the body limit"
	}
	return fmt.Sprint(id)
}

// describe is what's told of groups that share an answer.
func describe(answer, path string, groups []*group) Suggestion {
	s := Suggestion{Rule: groups[0].rule, Path: path, Answer: answer, For: []string{}, Against: []string{}, Also: []string{}}
	whole := &group{}
	methods, variables, paths := map[string]bool{}, map[string]bool{}, map[string]bool{}
	sessions := map[string]bool{}
	requests, unknown := map[requestKey]bool{}, map[requestKey]bool{}
	for _, g := range groups {
		s.Places = append(s.Places, g.path)
		whole.events = append(whole.events, g.events...)
		whole.customers = append(whole.customers, g.customers...)
		for _, a := range g.against {
			if !slices.Contains(s.Against, a) {
				s.Against = append(s.Against, a)
			}
		}
	}
	of := whole.customers
	if len(of) == 0 {
		of = whole.events
	}
	for _, e := range of {
		methods[e.Method] = true
		paths[e.Path] = true
		if e.Variable != "" {
			variables[e.Variable] = true
		}
	}
	for _, e := range whole.events {
		requests[e.request()] = true
		if !known(e.WAFEvent) {
			unknown[e.request()] = true
		}
		if s.First.IsZero() || e.Time.Before(s.First) {
			s.First = e.Time
		}
		if !e.Time.Before(s.Last) {
			s.Last, s.Message = e.Time, e.Message
		}
	}
	for _, e := range whole.customers {
		if *e.Credentials {
			sessions[e.visitor] = true
		}
	}
	s.Requests, s.Unknown = len(requests), len(unknown)
	s.Visitors, s.Customers, s.Sessions = len(visitorsOf(whole.events)), len(visitorsOf(whole.customers)), len(sessions)
	s.Methods, _ = capped(slices.Sorted(maps.Keys(methods)))
	s.Variables, _ = capped(slices.Sorted(maps.Keys(variables)))
	s.Paths, s.PathCount = capped(slices.Sorted(maps.Keys(paths)))

	if s.Customers > 0 && never(s.Rule) == "" {
		s.For = append(s.For, fmt.Sprintf("%s used the app normally before, %d with a session", plural(s.Customers, "visitor"), s.Sessions))
		if well, not := whole.answered(); well > 0 {
			s.For = append(s.For, fmt.Sprintf("the app answered %d of %s it got", well, plural(well+not, "request")))
		}
	}
	if answer == Likely {
		s.For = append(s.For, "the rule looks at the request's form, not at what's in it")
	}
	return s
}

// capped is a list's start, never null, and how long the list is.
func capped(list []string) ([]string, int) {
	if list == nil {
		list = []string{}
	}
	return list[:min(len(list), maxListed)], len(list)
}

func plural(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return fmt.Sprintf("%d %s", n, what)
}

// Unknown counts the requests an older gateway image sent no evidence for.
func Unknown(events []database.WAFEvent) int {
	requests := map[requestKey]bool{}
	for i := range events {
		// Limits and bans never have any
		if e := &events[i]; !known(e) && e.RuleID != lb.RuleRateLimit && e.RuleID != lb.RuleBan {
			requests[requestKey{e.Gateway, e.RequestID}] = true
		}
	}
	return len(requests)
}
