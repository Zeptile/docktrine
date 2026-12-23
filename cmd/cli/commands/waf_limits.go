package commands

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/spf13/cobra"
)

// docktrine waf limits, limit and proxies: a route's rate limits (PUT
// /routes/{id}/rate-limits) and the proxies in front of the gateway, whose
// visitors they count apart (PATCH /lb/settings, trusted_proxies).

var wafLimit struct {
	signIn   bool
	methods  []string
	requests int
	per      time.Duration
	mode     string
	none     bool
}

func wafLimitCmds() []*cobra.Command {
	limits := &cobra.Command{Use: "limits [route]", Short: "The rate limits of a route, or of every route", Args: cobra.MaximumNArgs(1), RunE: wafLimitsCmd}

	limit := &cobra.Command{Use: "limit <route> [/path]", Short: "Limit how many requests a visitor makes to a route or a path; --remove takes the limit away", Args: cobra.RangeArgs(1, 2), RunE: wafLimitCmd,
		Long: `Limits how many requests one visitor makes to a route (an ID or name),
everywhere or only under a path prefix. More get a 429, or with --mode
detect are only logged. It works with the route's firewall off.

--sign-in is for sign-in pages: POST to /login (or the path given), 10 a
minute, block, unless other flags say otherwise.

A limit with the same path, methods and time replaces the one there; others
stay. --remove takes away the limit on the path (with --method and --per
when it has several). Apps' routes take theirs from docktrine.yaml's
http.rate_limits. A load balancer config change: --dry-run first, docktrine
lb history to undo.

  docktrine waf limit nas.example.com --sign-in --dry-run
  docktrine waf limit nas.example.com /api/auth/login --sign-in
  docktrine waf limit nas.example.com /api --requests 300 --per 1m --mode detect
  docktrine waf limit nas.example.com /api --remove`}
	f := limit.Flags()
	f.BoolVar(&wafLimit.signIn, "sign-in", false, "The preset for sign-in pages: POST /login, 10 a minute, block")
	f.StringSliceVar(&wafLimit.methods, "method", nil, "Only these methods, repeatable (every method if left out)")
	f.IntVar(&wafLimit.requests, "requests", 0, "Most requests from one visitor in --per, 1 to 1000000")
	f.DurationVar(&wafLimit.per, "per", 0, "The time they're counted over, 1s to 24h")
	f.StringVar(&wafLimit.mode, "mode", "", "off, detect (only log) or block")
	f.BoolVar(&wafRemove, "remove", false, "Remove the limit instead")
	f.BoolVar(&wafDryRun, "dry-run", false, "Only say what would change")

	proxies := &cobra.Command{Use: "proxies [address...]", Short: "The proxies in front of the gateway, whose word on who the visitor is counts",
		Long: `With a CDN or another proxy in front of the gateway, every request comes
from the proxy: its visitors share one rate limit, and one address in the
events. List the proxy's own addresses and CIDRs (all of them: the list is
replaced), and the gateway takes the visitor's from X-Forwarded-For.
Anyone at a listed address can claim to be any visitor.

  docktrine waf proxies                                # the list now
  docktrine waf proxies 203.0.113.0/24 2001:db8::/32 --dry-run
  docktrine waf proxies --none                         # trust no one`,
		RunE: wafProxiesCmd}
	proxies.Flags().BoolVar(&wafLimit.none, "none", false, "Empty the list: no proxy is trusted")
	proxies.Flags().BoolVar(&wafDryRun, "dry-run", false, "Only say what would change")
	return []*cobra.Command{limits, limit, proxies}
}

func wafLimitsCmd(cmd *cobra.Command, args []string) error {
	var routes []routeView
	if len(args) == 1 {
		r, err := findRoute(args[0])
		if err != nil {
			return err
		}
		if wafJSON {
			return printJSON(append([]lb.RateLimit{}, r.Options.RateLimits...))
		}
		routes = []routeView{*r}
	} else if err := apiJSON("GET", "/routes", nil, &routes); err != nil {
		return err
	}
	routes = slices.DeleteFunc(routes, func(r routeView) bool { return len(r.Options.RateLimits) == 0 })
	if wafJSON {
		out := map[string][]lb.RateLimit{}
		for _, r := range routes {
			out[strconv.FormatInt(r.ID, 10)] = r.Options.RateLimits
		}
		return printJSON(out)
	}
	if len(routes) == 0 {
		fmt.Println("No rate limits.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tROUTE\tLIMIT PER VISITOR")
	for _, r := range routes {
		for _, l := range r.Options.RateLimits {
			fmt.Fprintf(w, "%d\t%s\t%s\n", r.ID, r.Name, l)
		}
	}
	return w.Flush()
}

func wafLimitCmd(cmd *cobra.Command, args []string) error {
	path := ""
	if len(args) == 2 {
		var err error
		if path, err = msysURLPath("the path", args[1]); err != nil {
			return err
		}
	}
	f := cmd.Flags()
	r, err := findRoute(args[0])
	if err != nil {
		return err
	}
	l := lb.RateLimit{Path: path, Methods: wafLimit.methods, Requests: wafLimit.requests, Per: lb.Duration(wafLimit.per), Mode: wafLimit.mode}
	limits := r.Options.RateLimits
	if wafRemove {
		if wafLimit.signIn || f.Changed("requests") || f.Changed("mode") {
			return fmt.Errorf("--remove goes with the path, --method and --per only")
		}
		limits, err = removeLimit(limits, l)
	} else {
		if wafLimit.signIn {
			l.Preset = lb.PresetSignIn
		} else if !f.Changed("requests") || !f.Changed("per") || !f.Changed("mode") {
			return fmt.Errorf("give --requests, --per and --mode, or --sign-in")
		}
		limits, err = addLimit(limits, l)
	}
	if err != nil {
		return err
	}
	apiPath := "/routes/" + strconv.FormatInt(r.ID, 10) + "/rate-limits"
	if wafDryRun {
		apiPath += "?dry_run=true"
	}
	var plan routePlan
	if err := apiJSON("PUT", apiPath, map[string]any{"rate_limits": append([]lb.RateLimit{}, limits...)}, &plan); err != nil {
		return err
	}
	if wafJSON {
		routesJSON = true
	}
	return printRoutePlan(&plan)
}

// addLimit puts l in limits, in the place of the one with its path,
// methods and time.
func addLimit(limits []lb.RateLimit, l lb.RateLimit) ([]lb.RateLimit, error) {
	one, err := lb.ValidateRateLimits([]lb.RateLimit{l})
	if err != nil {
		return nil, err
	}
	l = one[0]
	out := slices.Clone(limits)
	same := func(x lb.RateLimit) bool {
		return strings.EqualFold(x.Path, l.Path) && slices.Equal(x.Methods, l.Methods) && x.Per == l.Per
	}
	i := slices.IndexFunc(out, same)
	if i < 0 {
		return append(out, l), nil
	}
	out = slices.DeleteFunc(out, same)
	return slices.Insert(out, i, l), nil
}

// removeLimit takes away the one limit on l's path, and with its methods
// and time where they're given.
func removeLimit(limits []lb.RateLimit, l lb.RateLimit) ([]lb.RateLimit, error) {
	// Only to write the path and methods as saved limits have them
	one, err := lb.ValidateRateLimits([]lb.RateLimit{{Path: l.Path, Methods: l.Methods, Requests: 1, Per: lb.Duration(time.Second), Mode: lb.FirewallOff}})
	if err != nil {
		return nil, err
	}
	match := func(x lb.RateLimit) bool {
		return strings.EqualFold(x.Path, one[0].Path) &&
			(len(l.Methods) == 0 || slices.Equal(x.Methods, one[0].Methods)) && (l.Per == 0 || x.Per == l.Per)
	}
	var found []lb.RateLimit
	for _, x := range limits {
		if match(x) {
			found = append(found, x)
		}
	}
	where := one[0].Path
	if where == "" {
		where = "every path"
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("the route has no such limit on %s; it has: %s", where, lb.DescribeRateLimits(limits))
	case 1:
		return slices.DeleteFunc(slices.Clone(limits), match), nil
	}
	return nil, fmt.Errorf("%s has %d limits (%s): add --method or --per to name one", where, len(found), lb.DescribeRateLimits(found))
}

func wafProxiesCmd(cmd *cobra.Command, args []string) error {
	if wafLimit.none && len(args) > 0 {
		return fmt.Errorf("--none goes without addresses")
	}
	var s struct {
		TrustedProxies []string `json:"trusted_proxies"`
	}
	change := wafLimit.none || len(args) > 0
	if change {
		path := "/lb/settings"
		if wafDryRun {
			path += "?dry_run=true"
		}
		if err := apiJSON("PATCH", path, map[string]any{"trusted_proxies": append([]string{}, args...)}, &s); err != nil {
			return err
		}
	} else if err := apiJSON("GET", "/lb/settings", nil, &s); err != nil {
		return err
	}
	if wafJSON {
		return json.NewEncoder(os.Stdout).Encode(append([]string{}, s.TrustedProxies...))
	}
	if change && wafDryRun {
		fmt.Print("Would be: ")
	}
	if len(s.TrustedProxies) == 0 {
		fmt.Println("No proxy is trusted: a visitor is whoever connects to the gateway.")
		return nil
	}
	fmt.Printf("Visitors are taken from X-Forwarded-For on connections from: %s\n", strings.Join(s.TrustedProxies, ", "))
	return nil
}
