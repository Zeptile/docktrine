package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Zeptile/docktrine/internal/exclusions"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/requests"
	"github.com/spf13/cobra"
)

// docktrine waf check: what the firewall would do with requests, before a
// release (POST /firewall/check). The gateway judges; what's here is reading
// the files, taking the secrets out, and the docktrine.yaml on this machine.

// Exit codes: CI must not take a check that couldn't run for a pass.
const (
	checkRefused  = 1
	checkCantTell = 2
)

// Refused requests printed; --json has them all.
const checkShown = 20

var wafCheckFlags struct {
	requests, maps  []string
	deployed, write bool
	save, from      string
}

func wafCheckCmd() *cobra.Command {
	cantTell := func(err error) error {
		if err == nil {
			return nil
		}
		var e *exitError
		if errors.As(err, &e) {
			return err
		}
		return &exitError{checkCantTell, err}
	}
	cmd := &cobra.Command{Use: "check <env|route> --requests FILE", Short: "What the firewall would refuse of these requests, before a release",
		Args: func(cmd *cobra.Command, args []string) error { return cantTell(cobra.ExactArgs(1)(cmd, args)) },
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			failCode = checkCantTell
			return cantTell(rootCmd.PersistentPreRunE(cmd, args))
		},
		RunE: func(cmd *cobra.Command, args []string) error { return cantTell(runWAFCheck(cmd, args)) },
		Long: `Runs requests through a firewall built for the check on the load balancer, with
the rules and patches that really run, and says which it would refuse in block
mode. Nothing is applied and nothing reaches the app.

--requests takes a browser's recording (HAR: the network tab, saved, or
Playwright's recordHar), a list of requests (JSON) or an API description
(OpenAPI 3, JSON or YAML). Secrets are taken out before anything leaves this
machine, as far as their names and shapes tell.

Of an API description, every operation is checked with its examples or made-up
values: that finds methods, content types and names the firewall refuses, not
what people write. --from is the site that calls the API, as some rules look at
that. References to other files aren't followed.

The settings are the local docktrine.yaml's, on the load balancer's default:
what the next deploy would run. --deployed checks what runs now, as it always
does for a route that isn't an app's.

Exit code: 0 when every request passes, 1 when one is refused, 2 when it
couldn't tell, such as a load balancer that's away or a request that couldn't
be read.

  docktrine waf check prod --requests checkout.har
  docktrine waf check prod --requests checkout.har --write
  docktrine waf check prod --requests local.har --map localhost:5173=shop.example.com
  docktrine waf check prod --requests openapi.yaml --from https://shop.example.com
  docktrine waf check prod --requests checkout.har --save tests/firewall.json`}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return cantTell(err) })
	f := cmd.Flags()
	f.String("app", "", "App name (default: from "+manifest.FileName+")")
	f.String("branch", "", "Branch of a preview environment (default: current git branch)")
	f.StringArrayVar(&wafCheckFlags.requests, "requests", nil, "A recording (.har), a list of requests (.json) or an API description (OpenAPI 3); repeatable")
	f.StringArrayVar(&wafCheckFlags.maps, "map", nil, "Where a recording was made or a description's server is, and the hostname it stands for: localhost:5173=shop.example.com; repeatable")
	f.StringVar(&wafCheckFlags.from, "from", "", "The site that calls an API description's operations: https://shop.example.com")
	f.BoolVar(&wafCheckFlags.deployed, "deployed", false, "Check the settings that run now, not the local "+manifest.FileName+"'s")
	f.StringVar(&wafCheckFlags.save, "save", "", "Write the requests, without their secrets, to a new file to keep and check again")
	f.BoolVar(&wafCheckFlags.write, "write", false, "Add the exclusions the refused requests need to "+manifest.FileName)
	return cmd
}

// wafCheckAnswer is the API's (WAFCheckResult in cmd/api/handlers).
type wafCheckAnswer struct {
	RouteID   int64       `json:"route_id"`
	RouteName string      `json:"route_name"`
	App       string      `json:"app"`
	Env       string      `json:"env"`
	Mode      string      `json:"mode"`
	Firewall  lb.Firewall `json:"firewall"`
	Passed    bool        `json:"passed"`
	Total     int         `json:"total"`
	Refused   int         `json:"refused"`
	Logged    int         `json:"logged"`
	Unchecked int         `json:"unchecked"`
	Stopped   string      `json:"stopped"`
	Requests  []struct {
		Index  int    `json:"index"`
		Name   string `json:"name"`
		Method string `json:"method"`
		Path   string `json:"path"`
		Error  string `json:"error"`
		Status int    `json:"status"`
		Rules  []struct {
			Rule     int    `json:"rule"`
			Message  string `json:"message"`
			Variable string `json:"variable"`
		} `json:"rules"`
	} `json:"requests"`
	LoggedRules []struct {
		Rule     int    `json:"rule"`
		Message  string `json:"message"`
		Requests int    `json:"requests"`
	} `json:"logged_rules"`
	Exclusions []struct {
		Rule    int      `json:"rule"`
		Message string   `json:"message"`
		Path    string   `json:"path"`
		Why     string   `json:"why"`
		Paths   []string `json:"paths"`
		Also    []string `json:"also"`
		Joined  bool     `json:"joined"`
	} `json:"exclusions"`
}

// checkFiles is what was read from the files, all together.
type checkFiles struct {
	Kept      int            `json:"kept"`
	Elsewhere map[string]int `json:"elsewhere"`
	NotHTTP   int            `json:"not_http"`
	Repeats   int            `json:"repeats"`
	Static    int            `json:"static"`
	Unread    []unreadOne    `json:"unread"`
	Secrets   int            `json:"secrets_replaced"`
	Cookies   int            `json:"cookies_dropped"`
	// Requests whose body the browser didn't save as it was
	Inexact int `json:"inexact"`
	// Of an API description: requests without some of their optional values
	Partial      int `json:"partial"`
	requests     []requests.Request
	descriptions int
}

type unreadOne struct {
	Name string `json:"name"`
	Why  string `json:"why"`
}

func readCheckFiles(files []string, o requests.Options) (*checkFiles, error) {
	in := &checkFiles{Elsewhere: map[string]int{}, Unread: []unreadOne{}}
	size := 0
	for _, name := range files {
		f, err := os.Open(name)
		if err != nil {
			return nil, err
		}
		r, err := requests.Read(f, o)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		for h, n := range r.Elsewhere {
			in.Elsewhere[h] += n
		}
		for _, u := range r.Unread {
			in.Unread = append(in.Unread, unreadOne(u))
		}
		in.NotHTTP += r.NotHTTP
		in.Repeats += r.Repeats
		in.Static += r.Static
		in.Secrets += r.Secrets
		in.Cookies += r.Cookies
		in.Partial += r.Partial
		if r.Kind == requests.KindDescription {
			in.descriptions++
		}
		// Read bounds a file; a check is all of them
		for _, q := range r.Requests {
			b, err := json.Marshal(q)
			if err != nil || size+len(b)+1 > requests.MaxBytes || len(in.requests) >= requests.MaxRequests {
				in.Unread = append(in.Unread, unreadOne{q.Name, requests.WhyLimit})
				continue
			}
			size += len(b) + 1
			if q.Inexact {
				in.Inexact++
			}
			in.requests = append(in.requests, q)
		}
	}
	in.Kept = len(in.requests)
	if o.From != "" && in.descriptions == 0 {
		return nil, errors.New("--from is for an API description (OpenAPI 3), and none was given: recordings and lists have their own Referer")
	}
	return in, nil
}

// checkTarget is what a check runs against.
type checkTarget struct {
	// The API's body, without the requests
	body  map[string]any
	name  string
	hosts []string
	// The docktrine.yaml here, or why there's none
	local  *localFile
	noFile error
	app    string
	env    string
}

func resolveCheck(cmd *cobra.Command, ref string) (*checkTarget, error) {
	q, err := suggestTarget(cmd, ref)
	if err != nil {
		return nil, err
	}
	t := &checkTarget{app: q.Get("app"), env: q.Get("env"), name: q.Get("app") + "/" + q.Get("env")}
	// An app's local file has it all, also before its first deploy
	var route *routeView
	if t.app == "" || wafCheckFlags.deployed {
		var routes []routeView
		if err := apiJSON("GET", "/routes", nil, &routes); err != nil {
			return nil, err
		}
		i := slices.IndexFunc(routes, func(r routeView) bool {
			if t.app != "" {
				return r.App == t.app && r.Env == t.env && r.Kind == lb.KindHTTP
			}
			return strconv.FormatInt(r.ID, 10) == q.Get("route")
		})
		if i < 0 {
			return nil, fmt.Errorf("%s has no HTTP route on the load balancer, so no firewall runs now", t.name)
		}
		route = &routes[i]
		t.app, t.env, t.name = route.App, route.Env, route.Name
	}
	if t.app != "" {
		t.local, t.noFile = readLocalFile(t.app, t.env)
	}
	if wafCheckFlags.write && t.local == nil {
		if t.app == "" {
			return nil, fmt.Errorf("--write: %s isn't an app's route, so it has no %s", t.name, manifest.FileName)
		}
		return nil, fmt.Errorf("--write: %w", t.noFile)
	}
	if wafCheckFlags.deployed || t.app == "" {
		t.body, t.hosts = map[string]any{"route": route.ID}, route.Hostnames
		return t, nil
	}
	if t.local == nil {
		return nil, fmt.Errorf("%w (--deployed checks the settings that run now)", t.noFile)
	}
	fw := &manifest.FirewallOptions{}
	if h := t.local.spec.HTTP; h != nil && h.Firewall != nil {
		fw = h.Firewall
	}
	t.body = map[string]any{"app": t.app, "env": t.env, "firewall": fw}
	slug := strings.TrimPrefix(t.env, manifest.PreviewEnvironment+"-")
	for _, h := range t.local.spec.Hostnames {
		t.hosts = append(t.hosts, strings.ReplaceAll(h, "{branch}", slug))
	}
	if len(t.hosts) == 0 {
		return nil, fmt.Errorf("%s has no hostnames in %s, so no firewall", t.local.env, manifestFile)
	}
	return t, nil
}

func runWAFCheck(cmd *cobra.Command, args []string) error {
	o := requests.Options{}
	for _, s := range wafCheckFlags.maps {
		m, err := requests.ParseMapping(s)
		if err != nil {
			return fmt.Errorf("--map: %w", err)
		}
		o.Map = append(o.Map, m)
	}
	if wafCheckFlags.from != "" {
		from, err := requests.ParseOrigin(wafCheckFlags.from)
		if err != nil {
			return fmt.Errorf("--from: %w", err)
		}
		o.From = from
	}
	switch {
	case len(wafCheckFlags.requests) == 0:
		return errors.New("--requests: give a recording (.har), a list of requests (.json) or an API description (OpenAPI 3)")
	case wafCheckFlags.write && wafJSON:
		return errors.New("--write and --json don't go together")
	}
	t, err := resolveCheck(cmd, args[0])
	if err != nil {
		return err
	}
	o.Hosts = t.hosts
	in, err := readCheckFiles(wafCheckFlags.requests, o)
	if err != nil {
		return err
	}
	if in.Kept == 0 {
		if wafJSON {
			if err := printJSON(map[string]any{"passed": false, "files": in}); err != nil {
				return err
			}
		} else {
			printCheckFiles(in)
		}
		return fmt.Errorf("nothing to check: no request to %s could be read", strings.Join(t.hosts, ", "))
	}
	if wafCheckFlags.save != "" {
		if err := saveRequests(wafCheckFlags.save, in); err != nil {
			return err
		}
	}

	t.body["requests"] = in.requests
	var raw json.RawMessage
	if err := apiJSON("POST", "/firewall/check", t.body, &raw); err != nil {
		return fmt.Errorf("not checked: %w", err)
	}
	var a wafCheckAnswer
	if err := json.Unmarshal(raw, &a); err != nil {
		return err
	}
	if a.Total != in.Kept {
		return fmt.Errorf("not checked: the server answered for %d requests of %d", a.Total, in.Kept)
	}
	passed := a.Passed && a.Refused == 0 && a.Unchecked == 0 && len(in.Unread) == 0
	if wafJSON {
		out := map[string]any{}
		if err := json.Unmarshal(raw, &out); err != nil {
			return err
		}
		out["passed"], out["files"] = passed, in
		if err := printJSON(out); err != nil {
			return err
		}
	} else {
		printCheck(&a, in)
		printCheckFiles(in)
		if err := offerChecked(&a, t); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	switch {
	case a.Refused > 0:
		return &exitError{checkRefused, fmt.Errorf("%s of %d refused", plural(a.Refused, "request"), a.Total)}
	case !passed:
		return fmt.Errorf("%s couldn't be checked, so this isn't a pass", plural(a.Unchecked+len(in.Unread), "request"))
	}
	return nil
}

// saveRequests writes the cleaned list, never over a file: it may be the
// recording, or a list someone wrote. Its folder is made when it isn't there.
func saveRequests(name string, in *checkFiles) error {
	// tests/firewall.json, in a repository without a tests/ yet
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return fmt.Errorf("--save: %w", err)
	}
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("--save: %s exists already: remove it first, or give another name", name)
	}
	if err != nil {
		return fmt.Errorf("--save: %w", err)
	}
	err = errors.Join(requests.Write(f, in.requests), f.Close())
	if err != nil {
		return fmt.Errorf("--save: %w", err)
	}
	fmt.Fprintf(os.Stderr, "Saved %s to %s. Look through it before you commit it: names can't tell every secret.\n", plural(in.Kept, "request"), name)
	if n := len(in.Unread); n > 0 {
		fmt.Fprintf(os.Stderr, "It doesn't have the %s that couldn't be read.\n", plural(n, "request"))
	}
	if in.Inexact > 0 {
		fmt.Fprintf(os.Stderr, "%s in it had a body the browser changed; the file doesn't say which.\n", plural(in.Inexact, "request"))
	}
	return nil
}

func printCheck(a *wafCheckAnswer, in *checkFiles) {
	from := "the settings of " + manifestFile
	if wafCheckFlags.deployed || a.App == "" {
		from = "the settings that run now"
	}
	fmt.Printf("%s, %s: %s, %d refused, %d not checked\n", printable(a.RouteName), from, plural(a.Total, "request"), a.Refused, a.Unchecked)
	switch a.Mode {
	case lb.FirewallOff:
		fmt.Println("The firewall is off there: this is what block would do.")
	case lb.FirewallDetect:
		fmt.Println("The firewall is in detect there, which only logs: this is what block would do.")
	}
	for i, q := range a.Requests {
		if i == checkShown {
			fmt.Printf("\nand %d more: --json has them all.\n", len(a.Requests)-checkShown)
			break
		}
		what := printable(q.Method + " " + q.Path)
		name := ""
		if q.Name != "" && printable(q.Name) != what {
			name = "   " + printable(q.Name)
		}
		if q.Error != "" {
			fmt.Printf("\nNot checked   %s%s\n  %s\n", what, name, printable(q.Error))
			continue
		}
		fmt.Printf("\nRefused (%d)   %s%s\n", q.Status, what, name)
		if q.Index < len(in.requests) && in.requests[q.Index].Inexact {
			fmt.Println("  The browser didn't save its body as it was, so the real one may get another answer")
		}
		for _, r := range q.Rules {
			fmt.Printf("  %d %s\n", r.Rule, printable(r.Message))
			if r.Variable != "" {
				fmt.Println("    Matched   " + printable(r.Variable))
			}
		}
	}
	if a.Logged > 0 {
		rules := make([]string, len(a.LoggedRules))
		for i, r := range a.LoggedRules {
			rules[i] = strconv.Itoa(r.Rule)
		}
		fmt.Printf("\n%s matched rules that only log: %s.\n", plural(a.Logged, "request"), some(rules, len(rules)))
	}
}

// printCheckFiles says what of the files wasn't sent, or was changed.
func printCheckFiles(in *checkFiles) {
	var lines []string
	if n := len(in.Unread); n > 0 {
		lines = append(lines, plural(n, "request")+" couldn't be read, so not checked:")
		for i, u := range in.Unread {
			if i == checkShown {
				lines = append(lines, fmt.Sprintf("  and %d more: --json has them all", n-checkShown))
				break
			}
			lines = append(lines, "  "+printable(u.Name)+": "+u.Why)
		}
	}
	if n := in.Repeats + in.Static; n > 0 {
		lines = append(lines, plural(n, "request")+" left out: repeats, and static files like one that was checked.")
	}
	if len(in.Elsewhere) > 0 {
		hosts := slices.SortedFunc(maps.Keys(in.Elsewhere), func(a, b string) int {
			if d := in.Elsewhere[b] - in.Elsewhere[a]; d != 0 {
				return d
			}
			return strings.Compare(a, b)
		})
		n := 0
		for i, h := range hosts {
			n += in.Elsewhere[h]
			hosts[i] = fmt.Sprintf("%s (%d)", h, in.Elsewhere[h])
		}
		lines = append(lines, fmt.Sprintf("%s to other hosts left out: %s.", plural(n, "request"), some(hosts, len(hosts))))
		if in.Kept == 0 {
			lines = append(lines, "If one of them stands for the app, say which: --map "+strings.TrimSpace(strings.Split(hosts[0], " (")[0])+"=<hostname>")
		}
	}
	if in.Secrets+in.Cookies > 0 {
		var out []string
		if in.Secrets > 0 {
			out = append(out, plural(in.Secrets, "secret"))
		}
		if in.Cookies > 0 {
			out = append(out, plural(in.Cookies, "Cookie header"))
		}
		lines = append(lines, fmt.Sprintf("Taken out before sending: %s. A rule only those would have matched isn't found.", strings.Join(out, " and ")))
	}
	if in.Inexact > 0 {
		lines = append(lines, plural(in.Inexact, "request")+" had a body the browser didn't save as it was: the real one may get another answer.")
	}
	if in.Partial > 0 {
		lines = append(lines, plural(in.Partial, "request")+" made without some optional values: there are too many for one.")
	}
	if in.descriptions > 0 && in.Kept > 0 {
		line := "Values of an API description are examples or made up: what people write in them isn't checked."
		if wafCheckFlags.from == "" {
			line += "\nIf a site on another domain calls it, say which: --from https://shop.example.com. Some rules look at that."
		}
		lines = append(lines, line)
	}
	if len(lines) > 0 {
		fmt.Println("\n" + strings.Join(lines, "\n"))
	}
}

// offerChecked says what would let the refused requests through, or writes it.
func offerChecked(a *wafCheckAnswer, t *checkTarget) error {
	var add []exclusions.Exclusion
	for _, x := range a.Exclusions {
		if x.Why != "" {
			fmt.Printf("\nNo exclusion for %d: %s\n  Paths     %s\n", x.Rule, printable(x.Why), some(x.Paths, len(x.Paths)))
			continue
		}
		if x.Joined {
			fmt.Printf("\n%d under %s covers everything under it, also what isn't in these requests.\n", x.Rule, printable(x.Path))
		}
		if len(x.Also) > 0 {
			fmt.Printf("\n%d under %s covers also %s\n", x.Rule, printable(x.Path), some(x.Also, len(x.Also)))
		}
		add = append(add, exclusions.Exclusion{Rule: x.Rule, Path: x.Path, Message: x.Message})
	}
	if len(add) == 0 {
		if wafCheckFlags.write && a.Refused > 0 {
			return errors.New("nothing written: no exclusion can be offered")
		}
		return nil
	}
	if t.app == "" {
		fmt.Println("\nIf these requests are the app's own, look at each and add them (--dry-run says what changes):")
		fmt.Println()
		for _, x := range add {
			fmt.Printf("  docktrine waf exclude %s %s\n", shellWord(a.RouteName, a.RouteID), shellQuote(exclusionString(x.LB())))
		}
		return nil
	}
	if err := offerExclusions(t.app, t.env, add, t.local, t.noFile, wafCheckFlags.write); err != nil {
		return err
	}
	if wafCheckFlags.write {
		fmt.Println("Check again to see that they're enough: a rule may have hidden another.")
	}
	return nil
}
