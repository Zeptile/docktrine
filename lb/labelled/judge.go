package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"mime"
	"os"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
)

// A sketch of waf suggest, to settle its reasons and thresholds on labelled
// events. Once internal/ has the real one, it's judged on the same events and
// this file goes.

const (
	likely  = "likely"
	unclear = "unclear"
	alone   = "left alone"
)

// The thresholds. docs/plans/firewall-exceptions.md says why each is what it is.
var (
	// Visitors who used the app normally that a likely one needs, and an
	// unclear one, unless one visitor tried this many times
	minVisitors, minUnclear, minTries = 3, 2, 3
	// Requests of a visitor that matched nothing and were answered well
	minUse = 3
	// Paths a visitor may match on and still be a customer
	maxPaths = 5
	// Use the design's first client_any: every 2xx and 3xx
	anyAnswer = false
	// A cookie or Authorization isn't needed
	noCredentials = false
	// A rule that looks at values can be likely too
	values = false
)

// neverRules are for what no app's own request has. Whoever matches one is
// looking for a way in.
var neverRules = map[int]bool{
	913100: true,               // a scanner's User-Agent
	920440: true,               // backups, dumps, configuration files
	930120: true, 930121: true, // files of the system
	930130: true,               // .env, .git and the like
	932170: true, 932171: true, // Shellshock
	944150: true, 944151: true, 944152: true, // Log4Shell
}

func never(e *event) bool {
	return e.Patch != "" || e.RuleID == 0 || e.RuleID < 200000 || neverRules[e.RuleID]
}

// form says whether the event is about a request's form, not what's in it:
// the only ones likely is for.
func form(e *event) bool {
	switch e.RuleID {
	case 911100:
		// A file's name is a scanner leaving one behind
		return slices.Contains([]string{"PUT", "PATCH", "DELETE"}, e.Method) && path.Ext(e.Path) == ""
	case 920420:
		t, params, err := mime.ParseMediaType(e.Value)
		if err != nil || !plainType.MatchString(t) {
			return false
		}
		delete(params, "charset")
		return len(params) == 0
	case 943110, 943120:
		// In a link it's what session fixation is. In JSON from another
		// domain, the app had to allow that domain first (CORS)
		return e.Method != "GET" && strings.HasPrefix(e.Variable, "ARGS_NAMES:json.")
	}
	return false
}

var plainType = regexp.MustCompile(`^(application|text)/[a-z0-9.+-]+$`)

type group struct {
	rule   int
	path   string
	events []*event
}

type verdict struct {
	*group
	answer  string
	against []string
}

type visitorUse struct {
	never bool
	paths map[string]bool
}

// suggest judges one route's events.
func suggest(events []*event) []verdict {
	groups := map[string]*group{}
	use := map[string]*visitorUse{}
	byRequest := map[string][]*event{}
	for _, e := range events {
		u := use[e.Client]
		if u == nil {
			u = &visitorUse{paths: map[string]bool{}}
			use[e.Client] = u
		}
		p := fold(e.Path)
		u.paths[p] = true
		u.never = u.never || never(e)
		if !e.WouldBlock {
			// It cost nobody anything
			continue
		}
		k := fmt.Sprint(e.RuleID, " ", p)
		if groups[k] == nil {
			groups[k] = &group{rule: e.RuleID, path: p}
		}
		groups[k].events = append(groups[k].events, e)
		byRequest[e.RequestID] = append(byRequest[e.RequestID], e)
	}
	var out []verdict
	for _, g := range groups {
		out = append(out, g.judge(use, byRequest))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].path < out[j].path || out[i].path == out[j].path && out[i].rule < out[j].rule
	})
	return out
}

func (g *group) judge(use map[string]*visitorUse, byRequest map[string][]*event) verdict {
	v := verdict{group: g, answer: alone}
	say := func(f string, a ...any) { v.against = append(v.against, fmt.Sprintf(f, a...)) }
	if never(g.events[0]) {
		say("no app's own request has this")
		return v
	}
	users, known := map[string]bool{}, map[string]bool{}
	tries := map[string]int{}
	all := map[string]bool{}
	others := map[int]bool{}
	isForm, answered, refused := true, 0, 0
	for _, e := range g.events {
		all[e.Client] = true
		if e.ClientOK == nil || e.Status == nil || e.Credentials == nil {
			say("the gateway doesn't record how the visitors used the app")
			return v
		}
		n := *e.ClientOK
		if anyAnswer && e.ClientAny != nil {
			n = *e.ClientAny
		}
		u := use[e.Client]
		if n < minUse || u.never || len(u.paths) > maxPaths {
			continue
		}
		users[e.Client] = true
		tries[e.Client]++
		if *e.Credentials || noCredentials {
			known[e.Client] = true
		}
		isForm = isForm && form(e)
		switch {
		case *e.Status >= 200 && *e.Status < 300:
			answered++
		case *e.Status != 0:
			refused++
		}
		for _, o := range byRequest[e.RequestID] {
			if o.RuleID != g.rule && !form(o) {
				others[o.RuleID] = true
			}
		}
	}
	most := 0
	for _, n := range tries {
		most = max(most, n)
	}
	if len(users) < minUnclear && most < minTries {
		say("%d of its %d visitors used the app normally", len(users), len(all))
		return v
	}
	if refused > answered {
		say("the app refused it too")
		return v
	}
	v.answer = unclear
	if !isForm && !values {
		say("it looks at what's in the request")
	}
	if len(known) < minVisitors {
		say("%d visitors with a session used the app normally", len(known))
	}
	if len(others) > 0 && !values {
		say("the same requests matched other rules")
	}
	if g.path == "/" {
		say("it's the whole route")
	}
	if len(v.against) == 0 {
		v.answer = likely
	}
	return v
}

// fold is a path without its IDs; the real one is step 3's.
func fold(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		if i > 0 && isID(s) {
			return strings.Join(parts[:i], "/") + "/"
		}
	}
	return p
}

func isID(s string) bool {
	digits, letters := 0, 0
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9':
			digits++
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			letters++
		case c != '-' && c != '_':
			return false
		}
	}
	return digits > 0 && letters == 0 || digits > 0 && len(s) >= 12
}

func hostile(kind string) bool {
	return strings.HasPrefix(kind, "attack-") || strings.HasPrefix(kind, "scan-") || kind == "forged"
}

// judge prints what each kind of visitor got. A case is judged as if nobody
// else had come; "together" is everyone on the route at once.
func judge(args []string) error {
	fs := flag.NewFlagSet("judge", flag.ExitOnError)
	verbose := fs.Bool("v", false, "every likely one, and every one of an ordinary visitor")
	fs.IntVar(&minVisitors, "visitors", minVisitors, "visitors a likely one needs")
	fs.IntVar(&minUse, "use", minUse, "ordinary requests a visitor needs")
	fs.IntVar(&maxPaths, "paths", maxPaths, "paths a visitor may match on")
	fs.BoolVar(&anyAnswer, "any-answer", false, "count every 2xx and 3xx as ordinary use")
	fs.BoolVar(&noCredentials, "no-credentials", false, "don't ask for a cookie or Authorization")
	fs.BoolVar(&values, "values", false, "let rules that look at values be likely")
	fs.Parse(args)
	for _, file := range fs.Args() {
		cases := map[[3]string][]*event{}
		routes := map[string][]*event{}
		err := lines(file, func(b []byte) error {
			e := new(event)
			if err := json.Unmarshal(b, e); err != nil {
				return err
			}
			k := [3]string{e.Kind, e.Case, e.Route}
			if e.Kind == "browser" {
				k[1] = ""
			}
			cases[k] = append(cases[k], e)
			if e.Kind != "forged" && e.Kind != "attack-foolers" {
				routes[e.Route] = append(routes[e.Route], e)
			}
			return nil
		})
		if err != nil {
			return err
		}
		type count struct{ cases, groups, likely, unclear, alone int }
		counts := map[string]*count{}
		var said []string
		for k, events := range cases {
			c := counts[k[0]]
			if c == nil {
				c = &count{}
				counts[k[0]] = c
			}
			c.cases++
			for _, v := range suggest(events) {
				c.groups++
				switch v.answer {
				case likely:
					c.likely++
				case unclear:
					c.unclear++
				default:
					c.alone++
				}
				if *verbose && (v.answer == likely || !hostile(k[0])) {
					said = append(said, fmt.Sprintf("%-14s %-24.24s %-6s %d %-28s %-10s %s", k[0], k[1], k[2], v.rule, v.path, v.answer, strings.Join(v.against, "; ")))
				}
			}
		}
		fmt.Println("==", file)
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "kind\tcases\tgroups\tlikely\tunclear\tleft alone")
		kinds := make([]string, 0, len(counts))
		for k := range counts {
			kinds = append(kinds, k)
		}
		sort.Slice(kinds, func(i, j int) bool {
			if a, b := hostile(kinds[i]), hostile(kinds[j]); a != b {
				return b
			}
			return kinds[i] < kinds[j]
		})
		for _, k := range kinds {
			c := counts[k]
			fmt.Fprintf(w, "%s\t%d\t%d\t%d\t%d\t%d\n", k, c.cases, c.groups, c.likely, c.unclear, c.alone)
		}
		w.Flush()
		for _, r := range []string{"api", "spa", "login", "shop"} {
			n := map[string]int{}
			for _, v := range suggest(routes[r]) {
				n[v.answer]++
				if v.answer == likely {
					who := map[string]int{}
					for _, e := range v.events {
						who[e.Kind]++
					}
					said = append(said, fmt.Sprintf("together       %-24s %-6s %d %-28s likely     %v", "", r, v.rule, v.path, who))
				}
			}
			fmt.Printf("together, %s: %d likely, %d unclear, %d left alone\n", r, n[likely], n[unclear], n[alone])
		}
		sort.Strings(said)
		for _, s := range said {
			fmt.Println(" ", s)
		}
	}
	return nil
}
