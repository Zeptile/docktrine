package lb

// The firewall on Docktrine's own routes. The Core Rule Set is made for
// websites: it refuses PUT, PATCH and DELETE, and takes a compose file for
// an attack. What Docktrine's API needs is built in here, so whoever turns
// the firewall on for it has nothing to exclude, and neither does a new
// endpoint. It's added when the config is rendered and isn't stored: the
// route's own exclusions stay what its admin chose.

// OwnContentPaths are the path prefixes of the API that take, by design,
// what looks like an attack: compose files and commands, secrets, URLs of
// private addresses, firewall rules. The rules that look for attacks in a
// request's content are off there; the protocol's, scanners', virtual
// patches, rate limits and bans aren't. All of them need a session or a key.
//
// Everything else keeps every rule, signing in first of all. A new endpoint
// has to be on one side: see TestFirewallKnowsEveryEndpoint in cmd/api.
var OwnContentPaths = []string{
	"/api/alerts/",
	"/api/apps/",
	"/api/containers/create",
	"/api/databases",
	"/api/deployments",
	"/api/firewall/",
	"/api/import/",
	"/api/launch/",
	"/api/lb/",
	"/api/nodes",
	"/api/routes",
	"/api/servers",
	"/api/stacks/",
	"/api/storage/",
	"/mcp",
	"/v2/",
}

const (
	// "Method is not allowed by policy": anything but GET, HEAD, POST and
	// OPTIONS. Docktrine answers 404 or 405 to a method it doesn't have
	ruleMethod = 911100
	// "Request content type is not allowed by policy": an image's manifest
	// has one of its own
	ruleContentType = 920420
	// "URL file extension is restricted by policy": /cli.sh, /cli.ps1 and
	// /cli/docktrine.exe
	ruleExtension = 920440
)

// contentRules are the rule set's families that look for attacks in a
// request's content: request splitting, then file inclusion, command, PHP
// and other code injection, XSS, SQL injection, session fixation and Java.
var contentRules = [][2]int{{921000, 921999}, {930000, 944999}}

// ownExclusions are the exclusions of Docktrine's own routes, as the
// handler takes them. A gateway that doesn't take ranges gets the single
// rules.
func ownExclusions(ranges bool) []any {
	excl := []any{
		obj{"rule": ruleMethod},
		obj{"rule": ruleContentType, "path": "/v2/"},
		obj{"rule": ruleExtension, "path": "/cli"},
	}
	if !ranges {
		return excl
	}
	for _, p := range OwnContentPaths {
		for _, r := range contentRules {
			excl = append(excl, obj{"rule": r[0], "to": r[1], "path": p})
		}
	}
	return excl
}
