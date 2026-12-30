// Package exclusions works out the firewall exclusions that would let
// requests pass, and writes them into a docktrine.yaml. It doesn't judge
// whether they should: that's for waf suggest and waf check, which both use
// it, and then for a person. The user's side is
// "False positives" in docs/firewall.md.
package exclusions

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/Zeptile/docktrine/internal/lb"
)

// MaxApart is how many exclusions of a rule may share their path's first
// segment, and how many first segments it may have. Past that, the first are
// joined, and the second is a rule that matches all over the route.
const MaxApart = 5

// Refused is a rule that refused a request, or would have in block mode.
type Refused struct {
	Rule int
	// The rule's own message, not what it matched
	Message string
	// Decoded and without the query, as in the gateway's events
	Path string
}

// Exclusion is a rule to turn off under a path, or why there's none to offer.
type Exclusion struct {
	Rule    int
	Message string
	// A prefix; empty when Why says what's in the way
	Path string
	Why  string
	// The refused paths it's for, sorted
	For []string
	// Other paths seen on the route that it would cover, sorted. Those that
	// only have another ID in them aren't listed
	Also []string
	// Paths were joined, being more than MaxApart: it covers all that's under
	// Path, seen or not
	Joined bool
	// How many of the refused requests it's for
	Requests int
}

// LB is the exclusion as the load balancer takes it.
func (e Exclusion) LB() lb.FirewallExclusion {
	return lb.FirewallExclusion{Rule: e.Rule, Path: e.Path}
}

// Why there's no exclusion to offer.
const (
	WhyRoute      = "only / covers it, which is the whole route"
	WhyEverywhere = "the rule matches all over the route"
	WhyCharacters = "the path has characters an exclusion can't have"
	WhyDots       = "the path has //, . or .. in it, which not every server reads the same"
	WhyLong       = "the path is too long"
)

// Fold gives each path the prefix that stands for it: the path itself, or
// what's before its first ID. Short IDs (8f3a) are only recognised next to
// others, so paths that belong together have to be given together.
func Fold(paths []string) map[string]string {
	siblings := map[string]map[string]bool{}
	each := func(p string, f func(parent, segment string) bool) {
		for at := 1; at <= len(p); {
			segment, _, more := strings.Cut(p[at:], "/")
			if f(p[:at], segment) || !more {
				return
			}
			at += len(segment) + 1
		}
	}
	for _, p := range paths {
		each(p, func(parent, segment string) bool {
			if isID(segment) {
				return true
			}
			if maybeID(segment) {
				if siblings[parent] == nil {
					siblings[parent] = map[string]bool{}
				}
				siblings[parent][segment] = true
			}
			return false
		})
	}
	// ab12 looks like a name, but not between 8f3a and 77b0
	like := func(parent, segment string) bool {
		near := siblings[parent]
		if len(near) < 2 {
			return false
		}
		if near[segment] {
			return true
		}
		digits, _, _, other := classes(segment)
		if digits == 0 || other || versionPattern.MatchString(segment) {
			return false
		}
		for s := range near {
			if len(s) == len(segment) {
				return true
			}
		}
		return false
	}
	out := make(map[string]string, len(paths))
	for _, p := range paths {
		out[p] = p
		each(p, func(parent, segment string) bool {
			if isID(segment) || like(parent, segment) {
				out[p] = parent
				return true
			}
			// /cart;jsessionid=...: what follows is the visitor's
			if name, _, ok := strings.Cut(segment, ";"); ok {
				out[p] = parent + name
				return true
			}
			return false
		})
	}
	return out
}

// Find gives the narrowest exclusions that cover the refused requests of one
// route, by rule and path. seen are other paths of the route, for what an
// exclusion would cover besides.
func Find(refused []Refused, seen []string) []Exclusion {
	paths := slices.Clone(seen)
	rules := map[int][]Refused{}
	for _, r := range refused {
		paths = append(paths, r.Path)
		rules[r.Rule] = append(rules[r.Rule], r)
	}
	folded := Fold(paths)
	slices.Sort(paths)
	paths = slices.Compact(paths)
	var out []Exclusion
	for _, rule := range slices.Sorted(maps.Keys(rules)) {
		out = append(out, findRule(rules[rule], paths, folded)...)
	}
	return out
}

func findRule(refused []Refused, seen []string, folded map[string]string) []Exclusion {
	// What can't be offered is set apart first, or it would be hidden in
	// what's joined
	var good []string
	why := map[string]string{}
	for _, r := range refused {
		p := folded[r.Path]
		if w := whyNot(p); w != "" {
			why[p] = w
		} else {
			good = append(good, p)
		}
	}
	slices.Sort(good)
	prefixes := uncovered(good)
	first := map[string][]string{}
	for _, p := range prefixes {
		s, _, _ := strings.Cut(p[1:], "/")
		first[s] = append(first[s], p)
	}
	everywhere := len(first) > MaxApart
	joined := map[string]bool{}
	prefixes = nil
	if !everywhere {
		for _, s := range slices.Sorted(maps.Keys(first)) {
			prefixes = append(prefixes, join(first[s], joined)...)
		}
	}

	byPath := map[string]*Exclusion{}
	for _, r := range refused {
		p := folded[r.Path]
		e := Exclusion{Rule: r.Rule, Why: why[p]}
		if e.Why == "" {
			i := slices.IndexFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(p, prefix) })
			if i >= 0 {
				e.Path = prefixes[i]
				e.Joined = joined[e.Path]
			} else {
				e.Why = WhyEverywhere
			}
		}
		key := e.Path + "\n" + e.Why
		if byPath[key] == nil {
			byPath[key] = &e
		}
		x := byPath[key]
		x.Message = cmp.Or(x.Message, r.Message)
		x.For = append(x.For, r.Path)
		x.Requests++
	}
	var out []Exclusion
	for _, e := range byPath {
		slices.Sort(e.For)
		e.For = slices.Compact(e.For)
		if e.Path != "" {
			e.Also = also(*e, seen, folded)
		}
		out = append(out, *e)
	}
	slices.SortFunc(out, func(a, b Exclusion) int {
		// Those to offer first
		return cmp.Or(cmp.Compare(a.Why, b.Why), cmp.Compare(a.Path, b.Path))
	})
	return out
}

// also is what e covers that no refused request asked for.
func also(e Exclusion, seen []string, folded map[string]string) []string {
	asked := map[string]bool{}
	for _, p := range e.For {
		asked[folded[p]] = true
	}
	var out []string
	for _, p := range seen {
		if strings.HasPrefix(p, e.Path) && !asked[folded[p]] {
			out = append(out, p)
		}
	}
	return out
}

// See sets Also to what e covers of the paths seen on a route. For paths that
// shouldn't have a say in the exclusions, such as a scanner's: Find takes
// those it's given for the app's.
func (e *Exclusion) See(seen []string) {
	folded := Fold(seen)
	// Folded by themselves: next to a scanner's paths, a name in theirs could
	// pass for an ID
	asked := map[string]bool{}
	for p, prefix := range Fold(e.For) {
		asked[p], asked[prefix] = true, true
	}
	e.Also = nil
	for _, p := range slices.Compact(slices.Sorted(slices.Values(seen))) {
		if strings.HasPrefix(p, e.Path) && !asked[p] && !asked[folded[p]] {
			e.Also = append(e.Also, p)
		}
	}
}

// uncovered leaves out the paths that start with another. They're sorted.
func uncovered(paths []string) []string {
	var out []string
	for _, p := range paths {
		if len(out) == 0 || !strings.HasPrefix(p, out[len(out)-1]) {
			out = append(out, p)
		}
	}
	return out
}

// join replaces paths that share a directory by it, the deepest and fullest
// first, until at most MaxApart are left. They share their first segment.
func join(paths []string, joined map[string]bool) []string {
	depth := 0
	for _, p := range paths {
		depth = max(depth, strings.Count(p, "/"))
	}
	// Down to /api/, which has two. Joining only changes what's less deep, so
	// one count per depth is enough
	for ; depth > 1 && len(paths) > MaxApart; depth-- {
		under := map[string]int{}
		for _, p := range paths {
			if d := directory(p, depth); d != "" {
				under[d]++
			}
		}
		dirs := slices.SortedFunc(maps.Keys(under), func(a, b string) int {
			return cmp.Or(cmp.Compare(under[b], under[a]), cmp.Compare(a, b))
		})
		left := len(paths)
		into := map[string]bool{}
		for _, d := range dirs {
			if left <= MaxApart || under[d] < 2 {
				break
			}
			into[d], joined[d] = true, true
			left -= under[d] - 1
		}
		for i, p := range paths {
			if d := directory(p, depth); into[d] {
				paths[i] = d
			}
		}
		slices.Sort(paths)
		paths = slices.Compact(paths)
	}
	return paths
}

// directory is p up to its nth slash, or nothing if it has fewer.
func directory(p string, n int) string {
	for i := range len(p) {
		if p[i] == '/' {
			if n--; n == 0 {
				return p[:i+1]
			}
		}
	}
	return ""
}

// whyNot says why a path can't be an exclusion's, or nothing.
func whyNot(p string) string {
	switch {
	case strings.Trim(p, "/") == "":
		return WhyRoute
	case strings.HasSuffix(p, "…"):
		// The gateway cuts long paths, and ends them with this
		return WhyLong
	}
	if segments := strings.Split(p, "/"); strings.Contains(p, "//") || slices.Contains(segments, ".") || slices.Contains(segments, "..") {
		return WhyDots
	}
	for _, c := range p {
		// Letters of any language, and what a URL's path may have; not %,
		// since the path is decoded
		if !unicode.IsLetter(c) && !unicode.IsDigit(c) && !unicode.IsMark(c) && !strings.ContainsRune("/-._~!$&()*+,;=:@", c) {
			return WhyCharacters
		}
	}
	if err := lb.ValidateFirewall(&lb.Firewall{Exclusions: []lb.FirewallExclusion{{Rule: 1, Path: p}}}, false); err != nil {
		return WhyCharacters
	}
	return ""
}

// Same says whether p, a path Fold gave, is where known was. A path that ends
// before an ID (/orders/) stands for those with a short ID that had no others
// beside it to be recognised by (/orders/8f3a).
func Same(known, p string) bool {
	if p == known {
		return true
	}
	rest, ok := strings.CutPrefix(p, known)
	if !ok || !strings.HasSuffix(known, "/") {
		return false
	}
	id, _, _ := strings.Cut(rest, "/")
	return maybeID(id)
}
