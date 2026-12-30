package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/exclusions"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/suggest"
	"github.com/spf13/cobra"
)

// docktrine waf suggest: the exclusions an app needs, from what the firewall
// matched (GET /firewall/suggestions). The API judges; what's here is the
// docktrine.yaml on this machine.

type wafSuggestions struct {
	RouteID     int64                  `json:"route_id"`
	RouteName   string                 `json:"route_name"`
	App         string                 `json:"app"`
	Env         string                 `json:"env"`
	Mode        string                 `json:"mode"`
	Since       time.Time              `json:"since"`
	Events      int                    `json:"events"`
	Cut         bool                   `json:"cut"`
	Unknown     int                    `json:"unknown"`
	OverLimit   int                    `json:"over_limit"`
	Exclusions  []lb.FirewallExclusion `json:"exclusions"`
	Likely      int                    `json:"likely"`
	Unclear     int                    `json:"unclear"`
	LeftAlone   int                    `json:"left_alone"`
	Suggestions []suggest.Suggestion   `json:"suggestions"`
	PutAway     []database.WAFPutAway  `json:"put_away"`
}

var wafSuggest struct {
	since      string
	all, write bool
}

func wafSuggestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "suggest <env|route>", Short: "The firewall exclusions an app needs, from what the firewall matched", Args: cobra.ExactArgs(1), RunE: runWAFSuggest,
		Long: `Looks at what the firewall refused on a route, or would have in block mode,
and tells the app's own requests from the rest: likely (with the exclusion to
add), unclear (with what's missing) or left alone. Give an environment of
docktrine.yaml, or a route (ID or name; apps' are app/env).

It only suggests. Look at each before adding it: visitors who behave like
customers are taken for customers. An app's exclusions go in its
docktrine.yaml, for the next deploy; --write puts the likely ones there. For
other routes, it prints the docktrine waf exclude lines. What isn't the
app's, docktrine waf put-away hides, with the reason; --all lists those.

  docktrine waf suggest prod
  docktrine waf suggest prod --write
  docktrine waf suggest nas.example.com --since 24h --all`}
	f := cmd.Flags()
	f.String("app", "", "App name (default: from "+manifest.FileName+")")
	f.String("branch", "", "Branch of a preview environment (default: current git branch)")
	f.StringVar(&wafSuggest.since, "since", "", "Events from this time on, or a duration ago like 24h (default: 7d)")
	f.BoolVar(&wafSuggest.all, "all", false, "List what's left alone or put away too")
	f.BoolVar(&wafSuggest.write, "write", false, "Add the likely ones to "+manifest.FileName)
	return cmd
}

// localFile is the docktrine.yaml here, when it's the one of a route's app.
type localFile struct {
	data []byte
	// The environment in it, "preview" for a branch's
	env string
	// What it excludes there
	have []manifest.FirewallExclusion
	spec manifest.Environment
}

// readLocalFile returns why there's none, too.
func readLocalFile(app, env string) (*localFile, error) {
	data, err := os.ReadFile(manifestFile)
	if err != nil {
		return nil, err
	}
	m, err := manifest.Parse(data)
	if err != nil {
		return nil, err
	}
	if m.App != app {
		return nil, fmt.Errorf("%s is %s's, not %s's", manifestFile, m.App, app)
	}
	if _, ok := m.Environments[env]; !ok && strings.HasPrefix(env, manifest.PreviewEnvironment+"-") {
		env = manifest.PreviewEnvironment
	}
	e, ok := m.Environments[env]
	if !ok {
		return nil, fmt.Errorf("%s has no environment %q", manifestFile, env)
	}
	l := &localFile{data: data, env: env, spec: e}
	if e.HTTP != nil && e.HTTP.Firewall != nil {
		l.have = e.HTTP.Firewall.Exclusions
	}
	return l, nil
}

// lacks are the exclusions deployed that the file doesn't have: the next
// deploy takes them away.
func (l *localFile) lacks(deployed []lb.FirewallExclusion) []lb.FirewallExclusion {
	out := []lb.FirewallExclusion{}
	for _, d := range deployed {
		if !slices.ContainsFunc(l.have, func(h manifest.FirewallExclusion) bool {
			return h.Rule == d.Rule && strings.HasPrefix(d.Path, h.Path)
		}) {
			out = append(out, d)
		}
	}
	return out
}

func runWAFSuggest(cmd *cobra.Command, args []string) error {
	if wafSuggest.write && wafJSON {
		return errors.New("--write and --json don't go together")
	}
	q, err := suggestTarget(cmd, args[0])
	if err != nil {
		return err
	}
	if wafSuggest.since != "" {
		at, err := parseTimeFlag("since", wafSuggest.since)
		if err != nil {
			return err
		}
		q.Set("since", at.UTC().Format(time.RFC3339))
	}
	if wafSuggest.all {
		q.Set("all", "true")
	}
	var raw json.RawMessage
	if err := apiJSON("GET", "/firewall/suggestions?"+q.Encode(), nil, &raw); err != nil {
		return err
	}
	var s wafSuggestions
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	var local *localFile
	var noFile error
	if s.App != "" {
		local, noFile = readLocalFile(s.App, s.Env)
	}
	if wafJSON {
		out := map[string]any{}
		if err := json.Unmarshal(raw, &out); err != nil {
			return err
		}
		// Null when there's no file of this app here to compare
		out["missing_in_file"] = nil
		if local != nil {
			out["missing_in_file"] = local.lacks(s.Exclusions)
		}
		return printJSON(out)
	}
	printSuggestions(&s, local)
	return addSuggestions(&s, local, noFile)
}

// suggestTarget is the environment of docktrine.yaml that ref names, or a
// route.
func suggestTarget(cmd *cobra.Command, ref string) (url.Values, error) {
	app, _ := cmd.Flags().GetString("app")
	isEnv := app != ""
	var broken error
	if !isEnv {
		m, err := manifest.Load(manifestFile)
		switch {
		case err == nil:
			_, isEnv = m.Environments[ref]
		case !errors.Is(err, os.ErrNotExist):
			broken = err
		}
	}
	if isEnv {
		app, env, err := targetEnvironment(cmd, ref)
		if err != nil {
			return nil, err
		}
		return url.Values{"app": {app}, "env": {env}}, nil
	}
	r, err := findRoute(ref)
	if err != nil {
		if strings.HasPrefix(err.Error(), "no route") {
			if broken != nil {
				return nil, fmt.Errorf("%w, and %s can't be read: %w", err, manifestFile, broken)
			}
			err = fmt.Errorf("%w, and no environment of that name in %s here", err, manifestFile)
		}
		return nil, err
	}
	return url.Values{"route": {strconv.FormatInt(r.ID, 10)}}, nil
}

func printSuggestions(s *wafSuggestions, local *localFile) {
	fmt.Printf("%s, %s, since %s: %s, %d unclear, %d left alone\n", s.RouteName, s.Mode, s.Since.Local().Format("2006-01-02 15:04"),
		plural(s.Likely, "suggestion"), s.Unclear, s.LeftAlone)
	if s.Mode == lb.FirewallOff {
		fmt.Println("The route's firewall is off now: these are from before.")
	}
	if s.Events == 0 {
		fmt.Println("No events: the firewall matched nothing.")
	}
	if s.Cut {
		fmt.Printf("Only the newest %d events were looked at: a shorter --since looks at all of its own.\n", s.Events)
	}
	if s.Unknown > 0 {
		fmt.Printf("%s came from a load balancer image that doesn't say how visitors used the app, so they can't be judged. Update it if it's still that one.\n", plural(s.Unknown, "request"))
	}
	if s.OverLimit > 0 {
		fmt.Printf("%s had a body over the limit: that's body_limit, not a rule.\n", plural(s.OverLimit, "request"))
	}
	if local != nil {
		if lacks := local.lacks(s.Exclusions); len(lacks) > 0 {
			fmt.Printf("\nDeployed, but not in %s: the next deploy takes them away.\n", manifestFile)
			for _, x := range lacks {
				fmt.Println("  " + printable(exclusionString(x)))
			}
		}
	}
	titles := map[string]string{suggest.Likely: "likely the app's own", suggest.Unclear: "unclear", suggest.LeftAlone: "left alone"}
	for _, x := range s.Suggestions {
		where := "all over the route"
		if x.Path != "" {
			where = "under " + printable(x.Path)
		}
		fmt.Printf("\n%d %s   %s   %s, %s\n", x.Rule, where, titles[x.Answer], plural(x.Requests, "request"), plural(x.Visitors, "visitor"))
		if x.Message != "" {
			fmt.Println("  " + printable(x.Message))
		}
		if len(x.Variables) > 0 {
			fmt.Println("  Matched   " + some(x.Variables, len(x.Variables)))
		}
		if x.PathCount > 1 || x.PathCount == 1 && x.Paths[0] != x.Path {
			fmt.Println("  Paths     " + some(x.Paths, x.PathCount))
		}
		for i, f := range x.For {
			fmt.Println("  " + map[bool]string{true: "For       ", false: "          "}[i == 0] + printable(f))
		}
		against := x.Against
		if len(against) == 0 {
			against = []string{"nothing"}
		}
		for i, a := range against {
			fmt.Println("  " + map[bool]string{true: "Against   ", false: "          "}[i == 0] + printable(a))
		}
		if x.Joined {
			fmt.Println("  Covers    everything under it, also what nobody asked for yet")
		}
		if x.AlsoCount > 0 {
			fmt.Println("  Covers    also " + some(x.Also, x.AlsoCount))
		}
	}
	if n := len(s.PutAway); n > 0 && wafSuggest.all {
		fmt.Println("\nPut away:")
		for _, p := range s.PutAway {
			fmt.Printf("  %s   by %s, %s: %s\n", printable(exclusionString(lb.FirewallExclusion{Rule: p.Rule, Path: p.Path})),
				printable(p.PutAwayBy), p.PutAwayAt.Local().Format("2006-01-02"), printable(p.Reason))
		}
	} else if n > 0 {
		fmt.Printf("\n%d put away as not the app's: --all lists them.\n", n)
	}
	if !wafSuggest.all && s.LeftAlone > 0 {
		fmt.Println("\n--all lists those left alone.")
	}
}

// addSuggestions says how to add the likely ones, or adds them.
func addSuggestions(s *wafSuggestions, local *localFile, noFile error) error {
	var add []exclusions.Exclusion
	for _, x := range s.Suggestions {
		if x.Exclusion != nil {
			add = append(add, exclusions.Exclusion{Rule: x.Exclusion.Rule, Path: x.Exclusion.Path, Message: x.Message})
		}
	}
	if s.App == "" {
		if len(add) > 0 {
			fmt.Println("\nTo add them, after looking at each (--dry-run says what changes):")
			fmt.Println()
			for _, x := range add {
				fmt.Printf("  docktrine waf exclude %s %s\n", shellWord(s.RouteName, s.RouteID), shellQuote(exclusionString(x.LB())))
			}
		}
		if wafSuggest.write {
			return fmt.Errorf("nothing written: %s isn't an app's route, so it has no %s", s.RouteName, manifest.FileName)
		}
		return nil
	}
	if wafSuggest.write && local == nil {
		return fmt.Errorf("nothing written: %w", noFile)
	}
	return offerExclusions(s.App, s.Env, add, local, noFile, wafSuggest.write)
}

// offerExclusions prints the lines for an app's docktrine.yaml, or writes
// them. noFile is why there's no local one.
func offerExclusions(app, env string, add []exclusions.Exclusion, local *localFile, noFile error, write bool) error {
	if len(add) == 0 {
		return nil
	}
	if local == nil {
		if !errors.Is(noFile, os.ErrNotExist) {
			fmt.Printf("\nNot compared with the file here: %v.\n", noFile)
		}
		fmt.Printf("\nLook at each, add them under %s in %s's %s, then deploy:\n\n%s", env, app, manifest.FileName, exclusions.Snippet(add))
		return nil
	}
	edit, err := exclusions.Write(local.data, local.env, add)
	if err != nil {
		if !errors.Is(err, exclusions.ErrByHand) {
			return err
		}
		fmt.Printf("\nLook at each, add them under %s in %s, then deploy:\n\n%s", local.env, manifestFile, exclusions.Snippet(add))
		if write {
			return fmt.Errorf("nothing written: %w", err)
		}
		return nil
	}
	if len(edit.Had) > 0 {
		fmt.Printf("\nAlready in %s, but not deployed yet:\n", manifestFile)
		for _, x := range edit.Had {
			fmt.Println("  " + exclusionString(x.LB()))
		}
	}
	switch {
	case len(edit.Added) == 0:
		return nil
	case write:
		fmt.Printf("\n%s, from line %d:\n\n", manifestFile, edit.Line)
		for _, l := range edit.Lines {
			fmt.Println("+ " + l)
		}
		if err := os.WriteFile(manifestFile, edit.Data, 0o644); err != nil {
			return err
		}
		fmt.Printf("\nWritten. Look at each, then deploy %s.\n", local.env)
	default:
		fmt.Printf("\nLook at each, add them under %s in %s (--write does), then deploy:\n\n%s", local.env, manifestFile, exclusions.Snippet(edit.Added))
	}
	if len(edit.Without) > 0 {
		fmt.Printf("\nNot in every environment of the file: %s.\n", strings.Join(edit.Without, ", "))
	}
	return nil
}

// some is the start of a list, with how many more there are.
func some(list []string, of int) string {
	shown := list[:min(len(list), 5)]
	out := make([]string, len(shown))
	for i, s := range shown {
		out[i] = printable(s)
	}
	s := strings.Join(out, ", ")
	if more := of - len(shown); more > 0 {
		s += fmt.Sprintf(" and %d more", more)
	}
	return s
}

// printable is text a visitor may have chosen, safe for a terminal.
func printable(s string) string {
	return strings.Map(func(c rune) rune {
		if c != ' ' && !unicode.IsPrint(c) {
			return '?'
		}
		return c
	}, strings.ToValidUTF8(s, "?"))
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9/:._~,+@=-]+$`)

// shellQuote makes one word of s for a shell: a path is a visitor's, and may
// have $(...) in it.
func shellQuote(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// shellWord names a route in a command: its ID when its name would need
// care.
func shellWord(name string, id int64) string {
	if plainWord.MatchString(name) {
		return name
	}
	return strconv.FormatInt(id, 10)
}
