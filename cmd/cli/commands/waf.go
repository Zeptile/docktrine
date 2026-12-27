package commands

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/spf13/cobra"
)

// docktrine waf: the web application firewall on the load balancer's HTTP
// routes. Settings are the routes' (PUT /routes/{id}/firewall) and the
// default's (PATCH /lb/settings); events are GET /firewall/events.

// The API's replies, as the CLI reads them
type wafSettings struct {
	Firewall           lb.Firewall             `json:"firewall"`
	FirewallSuggestion *lb.BodyLimitSuggestion `json:"firewall_suggestion"`
	FirewallEvents     lb.EventRetention       `json:"firewall_events"`
	TrustedProxies     []string                `json:"trusted_proxies"`
}

type wafEvent struct {
	ID        int64     `json:"id"`
	Time      time.Time `json:"time"`
	RouteID   *int64    `json:"route_id"`
	RouteName string    `json:"route_name"`
	App       string    `json:"app"`
	Env       string    `json:"env"`
	Client    string    `json:"client"`
	Method    string    `json:"method"`
	Host      string    `json:"host"`
	Path      string    `json:"path"`
	RuleID    int       `json:"rule_id"`
	Message   string    `json:"message"`
	Variable  string    `json:"variable"`
	Value     string    `json:"value"`
	Action    string    `json:"action"`
	OverLimit string    `json:"over_limit"`
}

type wafEventList struct {
	Events []wafEvent `json:"events"`
	Before *int64     `json:"before"`
}

type wafCounts struct {
	By     string `json:"by"`
	Groups []struct {
		Key       string    `json:"key"`
		Events    int       `json:"events"`
		Blocked   int       `json:"blocked"`
		Requests  int       `json:"requests"`
		First     time.Time `json:"first"`
		Last      time.Time `json:"last"`
		Message   string    `json:"message"`
		RouteName string    `json:"route_name"`
		App       string    `json:"app"`
		Env       string    `json:"env"`
	} `json:"groups"`
}

var (
	wafJSON bool
	// waf patches: look for a newer set first
	wafCheck  bool
	wafRemove bool
	wafDryRun bool
	wafEvents struct {
		route, app, env, client, action string
		since, until, by                string
		rule                            int
		limit                           int
		before                          int64
	}
	wafSet struct {
		mode, uploads, others string
		paranoia              int
		bodyLimit             string
		exclude, include      []string
		patchOff, patchOn     []string
		reset                 bool
		keepDays, keepEvents  int
	}
)

var wafCmd = &cobra.Command{
	Use:     "waf",
	Aliases: []string{"firewall"},
	Short:   "The web application firewall on the load balancer's HTTP routes",
	Long: `The web application firewall (Coraza and the OWASP Core Rule Set) inspects
requests on the load balancer's HTTP routes: off, detect (log what matches)
or block. Routes that don't set a mode follow the default. Reading events
needs to see the route; changing settings needs routes.manage. See
docs/firewall.md.

  docktrine waf                                   # the default and each route's mode
  docktrine waf events                            # the newest events
  docktrine waf events --route shop/prod --since 1h
  docktrine waf events --by rule                  # counted by rule (or route, client)
  docktrine waf set nas.example.com --mode block --dry-run
  docktrine waf suggest prod                      # the exclusions the app needs
  docktrine waf check prod --requests shop.har    # what it would refuse, before a release
  docktrine waf exclude nas.example.com 942100:/search
  docktrine waf exclusions nas.example.com        # the rules it turned off
  docktrine waf limit nas.example.com --sign-in   # 10 tries a minute per visitor on POST /login
  docktrine waf limits                            # every route's rate limits
  docktrine waf bans                              # who's refused for now, and when that is
  docktrine waf set nas.example.com --reset       # follow the default again
  docktrine waf set --mode detect --paranoia 2    # the default`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error { return wafStatus() },
}

func init() {
	wafCmd.PersistentFlags().BoolVar(&wafJSON, "json", false, "Print the raw JSON")

	status := &cobra.Command{Use: "status", Short: "The default, and each HTTP route's mode and events over the last day", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return wafStatus() }}

	events := &cobra.Command{Use: "events [route]", Short: "The firewall's events, newest first, or counted with --by", Args: cobra.MaximumNArgs(1), RunE: wafEventsCmd}
	ef := events.Flags()
	ef.StringVar(&wafEvents.route, "route", "", "Only this route (ID or name; app routes are app/env)")
	ef.StringVar(&wafEvents.app, "app", "", "Only this app's environment (with --env)")
	ef.StringVar(&wafEvents.env, "env", "", "Only this environment (with --app)")
	ef.IntVar(&wafEvents.rule, "rule", -1, "Only this rule ID (0: a body over the limit)")
	ef.StringVar(&wafEvents.client, "client", "", "Only this client address")
	ef.StringVar(&wafEvents.action, "action", "", "Only blocked, would_block (detect mode) or logged")
	ef.StringVar(&wafEvents.since, "since", "", "From this time on: 2026-12-18T10:00:00Z, \"2026-12-18 10:00\" (local) or a duration ago, like 1h or 7d")
	ef.StringVar(&wafEvents.until, "until", "", "Before this time, as --since")
	ef.StringVar(&wafEvents.by, "by", "", "Count them by rule, route or client instead")
	ef.IntVar(&wafEvents.limit, "limit", 50, "At most this many events (or groups), 1 to 1000")
	ef.Int64Var(&wafEvents.before, "before", 0, "Older than this event ID: the next page")

	set := &cobra.Command{Use: "set [route]", Short: "Change a route's firewall, or the default without a route", Args: cobra.MaximumNArgs(1), RunE: wafSetCmd,
		Long: `Changes a route's firewall (an ID or name), or the default for routes that
don't set their own when no route is given. Flags left out stay as they
are. Apps' routes take theirs from docktrine.yaml's http.firewall. Like any route change, it's a load
balancer config change: --dry-run first, and docktrine lb history to undo.`}
	sf := set.Flags()
	sf.StringVar(&wafSet.mode, "mode", "", "off, detect or block; default follows the default (routes only)")
	sf.IntVar(&wafSet.paranoia, "paranoia", 0, "The Core Rule Set's paranoia level, 1 to 4")
	sf.StringVar(&wafSet.bodyLimit, "body-limit", "", "How much of a request body is inspected: bytes, or 16KiB, 1MiB")
	sf.StringVar(&wafSet.uploads, "uploads", "", "Uploads over the body limit: pass (inspected up to it) or refuse")
	sf.StringVar(&wafSet.others, "others", "", "Other bodies (JSON, forms, XML) over the limit: refuse (logged in detect) or pass")
	sf.StringSliceVar(&wafSet.exclude, "exclude", nil, "Turn a rule off for the route: 942100, or 942100:/search under a path; repeatable")
	sf.StringSliceVar(&wafSet.include, "include", nil, "Remove an exclusion, as --exclude; repeatable")
	sf.StringSliceVar(&wafSet.patchOff, "patch-off", nil, "Turn a virtual patch off for the route: VP-0001; repeatable (docktrine waf patches lists them)")
	sf.StringSliceVar(&wafSet.patchOn, "patch-on", nil, "Turn a virtual patch back on, as --patch-off; repeatable")
	sf.BoolVar(&wafSet.reset, "reset", false, "The route follows the default entirely (its exclusions go too)")
	sf.IntVar(&wafSet.keepDays, "keep-days", 0, "Default only: keep events this many days, 1 to 365")
	sf.IntVar(&wafSet.keepEvents, "keep-events", 0, "Default only: keep at most this many events, 1000 to 10000000")
	sf.BoolVar(&wafDryRun, "dry-run", false, "Only say what would change")

	exclusions := &cobra.Command{Use: "exclusions <route>", Short: "The rules a route has turned off", Args: cobra.ExactArgs(1), RunE: wafExclusionsCmd}

	exclude := &cobra.Command{Use: "exclude <route> <rule>[:/path]", Short: "Turn a rule off on a route, or under a path prefix; --remove turns it back on", Args: cobra.ExactArgs(2), RunE: wafExcludeCmd,
		Long: `Quiets a false positive: turns a rule off on the route (an ID or name),
everywhere or only under a path prefix, keeping the rest of its firewall.
Take the rule and path from the event (docktrine waf events). With
--remove, the exclusion goes and the rule inspects those requests again.
A load balancer config change: --dry-run first, docktrine lb history to undo.

  docktrine waf exclude nas.example.com 942100:/search --dry-run
  docktrine waf exclude nas.example.com 942100:/search --remove`}
	exclude.Flags().BoolVar(&wafRemove, "remove", false, "Remove the exclusion instead")
	exclude.Flags().BoolVar(&wafDryRun, "dry-run", false, "Only say what would change")

	patchList := &cobra.Command{Use: "patches", Short: "The virtual patches every route with the firewall on runs", Args: cobra.NoArgs, RunE: wafPatchesCmd,
		Long: "The virtual patches every route with the firewall on runs: the set bundled in the gateway's image, or a newer\n" +
			"signed set Docktrine fetched (it looks every 6 hours). --check looks for a newer one now and applies it."}
	patchList.Flags().BoolVar(&wafCheck, "check", false, "Look for a newer signed set now, and apply it")
	wafCmd.AddCommand(status, events, set, exclusions, exclude, patchList, wafCandidatesCmd(), wafPatchCmd(), wafSuggestCmd(), wafPutAwayCmd(), wafCheckCmd(), wafFindingsCmd(), wafScanCmd(), wafHoldCmd(), wafAcceptCmd())
	wafCmd.AddCommand(wafLimitCmds()...)
	wafCmd.AddCommand(wafBanCmds()...)
	rootCmd.AddCommand(wafCmd)
}

// parseTimeFlag reads RFC 3339, a local "2006-01-02 15:04", or a duration
// ago.
func parseTimeFlag(name, v string) (time.Time, error) {
	if d, err := time.ParseDuration(v); err == nil {
		return time.Now().Add(-d), nil
	}
	if n, err := strconv.Atoi(strings.TrimSuffix(v, "d")); err == nil && strings.HasSuffix(v, "d") && n >= 0 {
		return time.Now().AddDate(0, 0, -n), nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, v, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("--%s %q: give a time like 2026-12-18T10:00:00Z or \"2026-12-18 10:00\", or a duration ago like 1h or 7d", name, v)
}

// parseBytes reads 16384, 16KiB, 16KB (as KiB), 1MiB.
func parseBytes(s string) (int64, error) {
	t := strings.ToLower(strings.TrimSpace(s))
	mult := int64(1)
	for _, u := range []struct {
		suffix string
		mult   int64
	}{{"kib", 1 << 10}, {"mib", 1 << 20}, {"gib", 1 << 30}, {"kb", 1 << 10}, {"mb", 1 << 20}, {"gb", 1 << 30}, {"k", 1 << 10}, {"m", 1 << 20}, {"g", 1 << 30}, {"b", 1}} {
		if strings.HasSuffix(t, u.suffix) {
			t, mult = strings.TrimSpace(strings.TrimSuffix(t, u.suffix)), u.mult
			break
		}
	}
	n, err := strconv.ParseInt(t, 10, 64)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("--body-limit %q: give bytes, or a size like 16KiB or 1MiB", s)
	}
	return n * mult, nil
}

func formatBytes(n int64) string {
	switch {
	case n >= 1<<20 && n%(1<<20) == 0:
		return strconv.FormatInt(n>>20, 10) + " MiB"
	case n >= 1<<10 && n%(1<<10) == 0:
		return strconv.FormatInt(n>>10, 10) + " KiB"
	}
	return strconv.FormatInt(n, 10) + " B"
}

// describeFirewall sums up a firewall as it runs.
func describeFirewall(f lb.Firewall) string {
	if f.Mode == lb.FirewallOff {
		return "off"
	}
	s := fmt.Sprintf("%s, paranoia %d, body limit %s", f.Mode, f.Paranoia, formatBytes(f.BodyLimit))
	if o := f.OverLimit; o != nil {
		s += fmt.Sprintf(" (past it: uploads %s, others %s)", o.Uploads, o.Others)
	}
	return s
}

// ownFirewall sums up what a route sets itself; the rest follows the
// default.
func ownFirewall(f *lb.Firewall) string {
	if f.IsZero() {
		return "follows the default"
	}
	var parts []string
	if f.Mode != "" {
		parts = append(parts, f.Mode)
	}
	if f.Paranoia != 0 {
		parts = append(parts, "paranoia "+strconv.Itoa(f.Paranoia))
	}
	if f.BodyLimit != 0 {
		parts = append(parts, "body limit "+formatBytes(f.BodyLimit))
	}
	if o := f.OverLimit; o != nil {
		if o.Uploads != "" {
			parts = append(parts, "uploads past it "+o.Uploads)
		}
		if o.Others != "" {
			parts = append(parts, "others past it "+o.Others)
		}
	}
	if len(f.Exclusions) > 0 {
		var excl []string
		for _, e := range f.Exclusions {
			excl = append(excl, exclusionString(e))
		}
		parts = append(parts, "excluding "+strings.Join(excl, ", "))
	}
	if len(f.PatchesOff) > 0 {
		parts = append(parts, "virtual patches off: "+strings.Join(f.PatchesOff, ", "))
	}
	if f.Mode == "" {
		parts = append(parts, "the rest from the default")
	}
	return strings.Join(parts, ", ")
}

func exclusionString(e lb.FirewallExclusion) string {
	if e.Path == "" {
		return strconv.Itoa(e.Rule)
	}
	return strconv.Itoa(e.Rule) + ":" + e.Path
}

func parseExclusion(s string) (lb.FirewallExclusion, error) {
	rule, path, _ := strings.Cut(s, ":")
	n, err := strconv.Atoi(rule)
	if err != nil || n < 1 {
		return lb.FirewallExclusion{}, fmt.Errorf("%q: give a rule ID, or rule:/path", s)
	}
	return lb.FirewallExclusion{Rule: n, Path: path}, nil
}

func wafStatus() error {
	var s wafSettings
	if err := apiJSON("GET", "/lb/settings", nil, &s); err != nil {
		return err
	}
	var routes []routeView
	if err := apiJSON("GET", "/routes", nil, &routes); err != nil {
		return err
	}
	var counts wafCounts
	since := time.Now().Add(-24 * time.Hour).UTC().Format(time.RFC3339)
	if err := apiJSON("GET", "/firewall/events/counts?by=route&limit=1000&since="+url.QueryEscape(since), nil, &counts); err != nil {
		return err
	}
	if wafJSON {
		return printJSON(map[string]any{"settings": s, "routes": routes, "counts_24h": counts.Groups})
	}
	def := lb.EffectiveFirewall(lb.Route{Kind: lb.KindHTTP}, s.Firewall)
	fmt.Printf("Default: %s\n", describeFirewall(def))
	if sg := s.FirewallSuggestion; sg != nil {
		fmt.Printf("Suggested body limit for the gateway: %s\n", sg.Reason)
	}
	fmt.Printf("Events kept: %d days or %d events, whichever is fewer\n", s.FirewallEvents.Days, s.FirewallEvents.Events)
	if len(s.TrustedProxies) > 0 {
		fmt.Printf("Trusted proxies: %s\n", strings.Join(s.TrustedProxies, ", "))
	}
	fmt.Println()

	byRoute := map[string][2]int{}
	for _, g := range counts.Groups {
		byRoute[g.Key] = [2]int{g.Events, g.Blocked}
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tNAME\tSOURCE\tMODE\tPARANOIA\tBODY LIMIT\tEXCLUSIONS\tLIMITS\tEVENTS 24H\tBLOCKED")
	for _, r := range routes {
		if r.Kind != lb.KindHTTP {
			continue
		}
		f := lb.EffectiveFirewall(r.Route, s.Firewall)
		mode := f.Mode
		if r.Firewall == nil || r.Firewall.Mode == "" {
			mode += " (default)"
		}
		if r.Options.Redirect != nil {
			mode = "off (redirect)"
		}
		var excl []string
		for _, e := range f.Exclusions {
			excl = append(excl, exclusionString(e))
		}
		ex := strings.Join(excl, ",")
		if ex == "" {
			ex = "-"
		}
		c := byRoute[strconv.FormatInt(r.ID, 10)]
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%d\t%s\t%s\t%d\t%d\t%d\n", r.ID, r.Name, r.Source, mode, f.Paranoia, formatBytes(f.BodyLimit), ex, len(r.Options.RateLimits), c[0], c[1])
	}
	return w.Flush()
}

func wafEventsCmd(cmd *cobra.Command, args []string) error {
	q := url.Values{}
	ref := wafEvents.route
	if len(args) == 1 {
		if ref != "" {
			return fmt.Errorf("give the route once: as an argument or --route")
		}
		ref = args[0]
	}
	if ref != "" {
		r, err := findRoute(ref)
		if err != nil {
			return err
		}
		q.Set("route", strconv.FormatInt(r.ID, 10))
	}
	if (wafEvents.app == "") != (wafEvents.env == "") {
		return fmt.Errorf("--app and --env go together")
	}
	if wafEvents.app != "" {
		q.Set("app", wafEvents.app)
		q.Set("env", wafEvents.env)
	}
	if wafEvents.rule >= 0 {
		q.Set("rule", strconv.Itoa(wafEvents.rule))
	}
	if wafEvents.client != "" {
		q.Set("client", wafEvents.client)
	}
	if wafEvents.action != "" {
		q.Set("action", wafEvents.action)
	}
	for _, t := range []struct{ name, v string }{{"since", wafEvents.since}, {"until", wafEvents.until}} {
		if t.v == "" {
			continue
		}
		at, err := parseTimeFlag(t.name, t.v)
		if err != nil {
			return err
		}
		q.Set(t.name, at.UTC().Format(time.RFC3339))
	}
	q.Set("limit", strconv.Itoa(wafEvents.limit))
	if wafEvents.by != "" {
		if wafEvents.before != 0 {
			return fmt.Errorf("--before pages events, not --by counts")
		}
		q.Set("by", wafEvents.by)
		var raw json.RawMessage
		if err := apiJSON("GET", "/firewall/events/counts?"+q.Encode(), nil, &raw); err != nil {
			return err
		}
		if wafJSON {
			return printJSON(raw)
		}
		var c wafCounts
		if err := json.Unmarshal(raw, &c); err != nil {
			return err
		}
		return printWAFCounts(c)
	}
	if wafEvents.before != 0 {
		q.Set("before", strconv.FormatInt(wafEvents.before, 10))
	}
	// --json prints the API's reply as it is, links included
	var raw json.RawMessage
	if err := apiJSON("GET", "/firewall/events?"+q.Encode(), nil, &raw); err != nil {
		return err
	}
	if wafJSON {
		return printJSON(raw)
	}
	var list wafEventList
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	if len(list.Events) == 0 {
		fmt.Println("No events.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tTIME\tROUTE\tCLIENT\tACTION\tRULE\tREQUEST\tMATCHED")
	for _, e := range list.Events {
		route := e.RouteName
		if route == "" && e.RouteID != nil {
			route = strconv.FormatInt(*e.RouteID, 10)
		}
		if route == "" {
			route = "-"
		}
		matched := e.Message
		if e.RuleID == 0 {
			matched = "body over the limit: " + e.OverLimit
		}
		if e.Variable != "" {
			matched += " [" + e.Variable + "=" + truncate(e.Value, 40) + "]"
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%d\t%s\t%s\n", e.ID, e.Time.Local().Format(time.DateTime), route, e.Client,
			e.Action, e.RuleID, truncate(e.Method+" "+e.Host+e.Path, 60), truncate(matched, 90))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if list.Before != nil {
		fmt.Printf("\nOlder: add --before %d\n", *list.Before)
	}
	if e := list.Events[0]; e.App != "" && e.Env != "" {
		around := func(d time.Duration) string { return e.Time.Add(d).UTC().Format(time.RFC3339) }
		fmt.Printf("Logs around the newest: docktrine logs %s --app %s --since %s --until %s\n", e.Env, e.App, around(-time.Minute), around(time.Minute))
	}
	return nil
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func printWAFCounts(c wafCounts) error {
	if len(c.Groups) == 0 {
		fmt.Println("No events.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	key := map[string]string{"rule": "RULE", "route": "ROUTE", "client": "CLIENT"}[c.By]
	fmt.Fprintf(w, "%s\tEVENTS\tBLOCKED\tREQUESTS\tFIRST\tLAST\t%s\n", key, map[bool]string{true: "MESSAGE", false: ""}[c.By == "rule"])
	for _, g := range c.Groups {
		k := g.Key
		switch {
		case c.By == "route" && g.RouteName != "":
			k = g.Key + " " + g.RouteName
		case c.By == "route" && k == "":
			k = "-"
		}
		fmt.Fprintf(w, "%s\t%d\t%d\t%d\t%s\t%s\t%s\n", k, g.Events, g.Blocked, g.Requests,
			g.First.Local().Format(time.DateTime), g.Last.Local().Format(time.DateTime), truncate(g.Message, 80))
	}
	return w.Flush()
}

func wafSetCmd(cmd *cobra.Command, args []string) error {
	f := cmd.Flags()
	if len(args) == 0 {
		return wafSetDefault(cmd)
	}
	if f.Changed("keep-days") || f.Changed("keep-events") {
		return fmt.Errorf("--keep-days and --keep-events are the default's: leave out the route")
	}
	r, err := findRoute(args[0])
	if err != nil {
		return err
	}
	var fw *lb.Firewall
	if wafSet.reset {
		for _, name := range []string{"mode", "paranoia", "body-limit", "uploads", "others", "exclude", "include", "patch-off", "patch-on"} {
			if f.Changed(name) {
				return fmt.Errorf("--reset goes alone")
			}
		}
	} else {
		fw = &lb.Firewall{}
		if r.Firewall != nil {
			c := *r.Firewall
			c.Exclusions = append([]lb.FirewallExclusion(nil), c.Exclusions...)
			c.PatchesOff = append([]string(nil), c.PatchesOff...)
			if c.OverLimit != nil {
				o := *c.OverLimit
				c.OverLimit = &o
			}
			fw = &c
		}
		if f.Changed("mode") {
			fw.Mode = wafSet.mode
			if wafSet.mode == "default" {
				fw.Mode = ""
			}
		}
		if err := applyFirewallFlags(cmd, fw); err != nil {
			return err
		}
		for _, s := range wafSet.exclude {
			e, err := parseExclusion(s)
			if err != nil {
				return fmt.Errorf("--exclude %w", err)
			}
			fw.Exclusions = append(fw.Exclusions, e)
		}
		for _, s := range wafSet.include {
			e, err := parseExclusion(s)
			if err != nil {
				return fmt.Errorf("--include %w", err)
			}
			kept := fw.Exclusions[:0]
			found := false
			for _, x := range fw.Exclusions {
				if x == e {
					found = true
					continue
				}
				kept = append(kept, x)
			}
			if !found {
				return fmt.Errorf("--include %s: the route has no such exclusion", s)
			}
			fw.Exclusions = kept
		}
		for _, id := range wafSet.patchOff {
			fw.PatchesOff = append(fw.PatchesOff, strings.ToUpper(id))
		}
		for _, id := range wafSet.patchOn {
			id = strings.ToUpper(id)
			if !slices.Contains(fw.PatchesOff, id) {
				return fmt.Errorf("--patch-on %s: the route doesn't turn it off", id)
			}
			fw.PatchesOff = slices.DeleteFunc(fw.PatchesOff, func(x string) bool { return x == id })
		}
		if fw.IsZero() {
			fw = nil
		}
	}
	return putRouteFirewall(r.ID, fw)
}

// applyFirewallFlags puts --paranoia, --body-limit, --uploads and --others
// on f.
func applyFirewallFlags(cmd *cobra.Command, fw *lb.Firewall) error {
	f := cmd.Flags()
	if f.Changed("paranoia") {
		fw.Paranoia = wafSet.paranoia
	}
	if f.Changed("body-limit") {
		n, err := parseBytes(wafSet.bodyLimit)
		if err != nil {
			return err
		}
		fw.BodyLimit = n
	}
	if f.Changed("uploads") || f.Changed("others") {
		if fw.OverLimit == nil {
			fw.OverLimit = &lb.OverLimit{}
		}
		if f.Changed("uploads") {
			fw.OverLimit.Uploads = wafSet.uploads
		}
		if f.Changed("others") {
			fw.OverLimit.Others = wafSet.others
		}
	}
	return nil
}

// putRouteFirewall sends a route's firewall (nil: follow the default) and
// prints the plan.
func putRouteFirewall(id int64, fw *lb.Firewall) error {
	path := "/routes/" + strconv.FormatInt(id, 10) + "/firewall"
	if wafDryRun || routesDryRun {
		path += "?dry_run=true"
	}
	var plan routePlan
	if err := apiJSON("PUT", path, fw, &plan); err != nil {
		return err
	}
	if wafJSON {
		routesJSON = true
	}
	return printRoutePlan(&plan)
}

func wafSetDefault(cmd *cobra.Command) error {
	f := cmd.Flags()
	if wafSet.reset || len(wafSet.exclude) > 0 || len(wafSet.include) > 0 {
		return fmt.Errorf("--reset, --exclude and --include are a route's: name the route")
	}
	if wafSet.mode == "default" {
		return fmt.Errorf("--mode default is for a route; the default is off, detect or block")
	}
	fw := map[string]any{}
	if f.Changed("mode") {
		fw["mode"] = wafSet.mode
	}
	var partial lb.Firewall
	if err := applyFirewallFlags(cmd, &partial); err != nil {
		return err
	}
	if partial.Paranoia != 0 || f.Changed("paranoia") {
		fw["paranoia"] = partial.Paranoia
	}
	if partial.BodyLimit != 0 {
		fw["body_limit"] = partial.BodyLimit
	}
	if partial.OverLimit != nil {
		over := map[string]any{}
		if partial.OverLimit.Uploads != "" {
			over["uploads"] = partial.OverLimit.Uploads
		}
		if partial.OverLimit.Others != "" {
			over["others"] = partial.OverLimit.Others
		}
		fw["over_limit"] = over
	}
	body := map[string]any{}
	if len(fw) > 0 {
		body["firewall"] = fw
	}
	keep := map[string]any{}
	if f.Changed("keep-days") {
		keep["days"] = wafSet.keepDays
	}
	if f.Changed("keep-events") {
		keep["events"] = wafSet.keepEvents
	}
	if len(keep) > 0 {
		body["firewall_events"] = keep
	}
	if len(body) == 0 {
		return fmt.Errorf("nothing to change: give --mode, --paranoia, --body-limit, --uploads, --others, --keep-days or --keep-events")
	}
	var before, after wafSettings
	if err := apiJSON("GET", "/lb/settings", nil, &before); err != nil {
		return err
	}
	path := "/lb/settings"
	if wafDryRun {
		path += "?dry_run=true"
	}
	if err := apiJSON("PATCH", path, body, &after); err != nil {
		return err
	}
	if wafJSON {
		return printJSON(after)
	}
	verb := "Changed"
	if wafDryRun {
		verb = "Would change"
	}
	b := describeFirewall(lb.EffectiveFirewall(lb.Route{Kind: lb.KindHTTP}, before.Firewall))
	a := describeFirewall(lb.EffectiveFirewall(lb.Route{Kind: lb.KindHTTP}, after.Firewall))
	if b == a && before.FirewallEvents == after.FirewallEvents {
		fmt.Println("Nothing to change.")
		return nil
	}
	fmt.Printf("%s the firewall's default:\n  before: %s\n  after:  %s\n", verb, b, a)
	if before.FirewallEvents != after.FirewallEvents {
		fmt.Printf("  events kept: %d days or %d events (was %d days or %d)\n", after.FirewallEvents.Days, after.FirewallEvents.Events,
			before.FirewallEvents.Days, before.FirewallEvents.Events)
	}
	fmt.Println("Routes that set their own keep it; docktrine waf shows each one's.")
	return nil
}

func wafExclusionsCmd(cmd *cobra.Command, args []string) error {
	r, err := findRoute(args[0])
	if err != nil {
		return err
	}
	var excl []lb.FirewallExclusion
	if r.Firewall != nil {
		excl = r.Firewall.Exclusions
	}
	if wafJSON {
		if excl == nil {
			excl = []lb.FirewallExclusion{}
		}
		return json.NewEncoder(os.Stdout).Encode(excl)
	}
	if len(excl) == 0 {
		fmt.Printf("%s turns no rules off.\n", r.Name)
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "RULE\tWHERE")
	for _, e := range excl {
		where := "the whole route"
		if e.Path != "" {
			where = "under " + e.Path
		}
		fmt.Fprintf(w, "%d\t%s\n", e.Rule, where)
	}
	return w.Flush()
}

func wafExcludeCmd(cmd *cobra.Command, args []string) error {
	e, err := parseExclusion(args[1])
	if err != nil {
		return err
	}
	r, err := findRoute(args[0])
	if err != nil {
		return err
	}
	method := "POST"
	if wafRemove {
		method = "DELETE"
	}
	path := "/routes/" + strconv.FormatInt(r.ID, 10) + "/firewall/exclusions"
	if wafDryRun {
		path += "?dry_run=true"
	}
	var plan routePlan
	if err := apiJSON(method, path, e, &plan); err != nil {
		return err
	}
	if wafJSON {
		routesJSON = true
	}
	return printRoutePlan(&plan)
}

// wafPatchSet is GET /firewall/patch-set, as the CLI shows it.
type wafPatchSet struct {
	Version string `json:"version"`
	Current *struct {
		Previous  string    `json:"previous"`
		FetchedAt time.Time `json:"fetched_at"`
		Changes   struct {
			Added   []string `json:"added"`
			Removed []string `json:"removed"`
			Changed []string `json:"changed"`
		} `json:"changes"`
	} `json:"current"`
	Running   string `json:"running"`
	Updates   bool   `json:"updates"`
	LastCheck *struct {
		Result string `json:"result"`
		Newest string `json:"newest"`
		Error  string `json:"error"`
	} `json:"last_check"`
}

// wafPatchesCmd lists the virtual patches the gateway runs, under the set
// they're from.
func wafPatchesCmd(cmd *cobra.Command, args []string) error {
	var set wafPatchSet
	if wafCheck {
		if err := apiJSON("POST", "/firewall/patch-set/check", nil, &set); err != nil {
			return err
		}
	} else if err := apiJSON("GET", "/firewall/patch-set", nil, &set); err != nil {
		return err
	}
	var list []struct {
		ID       string        `json:"id"`
		CVEs     []string      `json:"cves"`
		Title    string        `json:"title"`
		Software string        `json:"software"`
		Fixed    []string      `json:"fixed"`
		Advisory string        `json:"advisory"`
		Rollout  *patchRollout `json:"rollout"`
	}
	if err := apiJSON("GET", "/firewall/patches", nil, &list); err != nil {
		return err
	}
	if wafJSON {
		return printJSON(list)
	}
	printPatchSet(&set, wafCheck)
	for _, p := range list {
		fmt.Printf("%s  %s  %s\n", p.ID, strings.Join(p.CVEs, ", "), p.Title)
		if len(p.Fixed) > 0 {
			fmt.Printf("         fixed in %s\n", strings.Join(p.Fixed, ", "))
		}
		fmt.Printf("         %s\n", p.Advisory)
		if l := rolloutLine(p.Rollout); l != "" {
			fmt.Printf("         %s\n", l)
		}
	}
	return nil
}

func printPatchSet(set *wafPatchSet, checked bool) {
	if c := set.Current; c != nil {
		fmt.Printf("Set %s, fetched %s (replaced %s)\n", set.Version, c.FetchedAt.Local().Format("2006-01-02 15:04"), c.Previous)
		for _, x := range []struct {
			what string
			ids  []string
		}{{"Added", c.Changes.Added}, {"Changed", c.Changes.Changed}, {"Removed", c.Changes.Removed}} {
			if len(x.ids) > 0 {
				fmt.Printf("  %s: %s\n", x.what, strings.Join(x.ids, ", "))
			}
		}
	} else {
		fmt.Println("Set bundled with the gateway's image")
	}
	if set.Running != "" && set.Running != set.Version {
		fmt.Printf("The gateway still runs %s\n", set.Running)
	}
	if !set.Updates {
		fmt.Println("Docktrine doesn't look for newer sets (DOCKTRINE_PATCH_UPDATES is off)")
	} else if checked && set.LastCheck != nil {
		line := "Checked: " + set.LastCheck.Result
		if set.LastCheck.Newest != "" {
			line += " (newest published: " + set.LastCheck.Newest + ")"
		}
		if set.LastCheck.Error != "" {
			line += ": " + set.LastCheck.Error
		}
		fmt.Println(line)
	}
	fmt.Println()
}
