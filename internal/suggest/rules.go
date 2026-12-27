package suggest

import (
	"mime"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb"
)

// The thresholds and the rules, settled on lb/labelled's traffic. Why each is
// what it is: "Suggestions" in docs/plans/firewall-exceptions.md. Changing
// one can make an attack likely, so TestBar has to pass with it.
const (
	// Requests of a visitor that matched nothing and were answered well,
	// before one that matched, for it to be a customer's
	minUse = 3
	// Paths a customer may match on
	maxPaths = 5
	// Customers with a session that a likely one needs
	minSessions = 3
	// Customers that an unclear one needs, or tries of a single one
	minCustomers = 2
	minTries     = 3
)

// neverRules are for what no app's own request has. Whoever matches one is
// looking for a way in.
var neverRules = map[int]string{
	913100: "a scanner's User-Agent",
	920440: "a backup, a dump or a configuration file",
	930120: "a file of the system",
	930121: "a file of the system",
	930130: "a file that's never public, like .env or .git",
	932170: "Shellshock",
	932171: "Shellshock",
	944150: "Log4Shell",
	944151: "Log4Shell",
	944152: "Log4Shell",
}

// The Core Rule Set's IDs, and those of the parsers it relies on. Virtual
// patches are above, limits and bans below.
const (
	firstRule = 200000
	lastRule  = 999999
)

// never says why a rule is never suggested, or nothing.
func never(rule int) string {
	switch {
	case rule == 0:
		return "a body over the limit: that's body_limit, not a rule"
	case rule == lb.RuleRateLimit:
		return "a rate limit, which has its own settings"
	case rule == lb.RuleBan:
		return "a ban, which has its own settings"
	case rule > lastRule:
		return "a virtual patch: patches_off turns one off, when the app isn't the software it's for"
	case rule < firstRule:
		return "not one of the Core Rule Set's rules"
	case neverRules[rule] != "":
		return "no app's own request has this: " + neverRules[rule]
	}
	return ""
}

var plainType = regexp.MustCompile(`^(application|text)/[a-z0-9.+-]+$`)

// formRules are the rules form may say yes to.
var formRules = []int{911100, 920420, 943110, 943120}

// form says whether an event is about its request's form, not about what's in
// it. Only those can be likely: no evidence tells an attack in a value from a
// customer's text.
func form(e *database.WAFEvent) bool {
	if !slices.Contains(formRules, e.RuleID) {
		return false
	}
	switch e.RuleID {
	case 911100: // the method
		// With a file's name, it's a scanner leaving one behind
		return slices.Contains([]string{"PUT", "PATCH", "DELETE"}, e.Method) && path.Ext(e.Path) == ""
	case 920420: // the content type
		t, params, err := mime.ParseMediaType(e.Value)
		if err != nil || !plainType.MatchString(t) {
			return false
		}
		delete(params, "charset")
		return len(params) == 0
	case 943110, 943120: // a parameter named like a session
		// In a link it's how session fixation is done. JSON from another
		// domain needs the app's permission first (CORS)
		return e.Method != "GET" && strings.HasPrefix(e.Variable, "ARGS_NAMES:json.")
	}
	return false
}
