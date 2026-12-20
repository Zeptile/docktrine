package commands

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/lb/patches"
	"github.com/spf13/cobra"
)

// docktrine waf patch: local patches, written by an admin (or Claude Code
// on their machine) and tested on the gateway before they're added.

var (
	patchDetectFor time.Duration
	patchYes       bool
)

func wafPatchCmd() *cobra.Command {
	patch := &cobra.Command{Use: "patch", Short: "Test and add virtual patches of your own, to this install only",
		Long: `Local patches: virtual patches you write (docs/firewall.md, "Writing a patch"),
added to this install only. FILE is a patch directory (patch.json and
rules.conf, as in lb/patches) or one JSON file with the rules in "rules".
Its ID is LP-<4 digits> (` + "`docktrine waf patch list`" + ` gives the next one).`}
	test := &cobra.Command{Use: "test FILE", Short: "Run a patch on the gateway with its tests and the ordinary-traffic corpus; nothing is applied",
		Args: cobra.ExactArgs(1), RunE: wafPatchTestCmd}
	add := &cobra.Command{Use: "add FILE", Short: "Test a patch, show the change, and add it (in detect first)",
		Args: cobra.ExactArgs(1), RunE: wafPatchAddCmd}
	add.Flags().DurationVar(&patchDetectFor, "detect-for", 72*time.Hour, "How long it only logs before following each route's mode (1h to 720h)")
	add.Flags().BoolVarP(&patchYes, "yes", "y", false, "Don't ask before applying")
	add.Flags().BoolVar(&wafDryRun, "dry-run", false, "Only test it and say what would change")
	list := &cobra.Command{Use: "list", Short: "This install's local patches (--json: with their files)", Args: cobra.NoArgs, RunE: wafPatchListCmd}
	on := &cobra.Command{Use: "on ID", Short: "Switch a local patch back on", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return wafPatchChange(args[0], "on") }}
	off := &cobra.Command{Use: "off ID", Short: "Switch a local patch off", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return wafPatchChange(args[0], "off") }}
	remove := &cobra.Command{Use: "remove ID", Short: "Remove a local patch", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return wafPatchChange(args[0], "remove") }}
	for _, c := range []*cobra.Command{on, off, remove} {
		c.Flags().BoolVar(&wafDryRun, "dry-run", false, "Only say what would change")
	}
	hold := &cobra.Command{Use: "hold ID", Short: "Keep an official patch in its staged rollout in detect, until released", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return wafPatchHold(args[0], true) }}
	release := &cobra.Command{Use: "release ID", Short: "Release a held official patch: past its rollout, it follows each route's mode at once", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return wafPatchHold(args[0], false) }}
	patch.AddCommand(test, add, list, on, off, remove, hold, release)
	return patch
}

type patchTestReport struct {
	Patch    string `json:"patch"`
	Passed   bool   `json:"passed"`
	Caught   struct{ Total, OK int }
	Pass     struct{ Total, OK int }
	Corpus   struct{ Total, OK int }
	Failures []struct {
		Kind    string `json:"kind"`
		Name    string `json:"name"`
		Problem string `json:"problem"`
	} `json:"failures"`
	Millis int64 `json:"duration_ms"`
}

type localPatchPlan struct {
	Action      string        `json:"action"`
	Patch       patches.Patch `json:"patch"`
	DetectUntil time.Time     `json:"detect_until"`
	Routes      []struct {
		ID         int64
		Name, Mode string
	} `json:"routes"`
	Test    *patchTestReport `json:"test"`
	DryRun  bool             `json:"dry_run"`
	Loaded  bool             `json:"loaded"`
	Warning string           `json:"warning"`
}

func readPatchArg(path string) (*patches.File, error) {
	f, err := patches.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return f, nil
}

func printPatchTest(r *patchTestReport) {
	verdict := "PASSED"
	if !r.Passed {
		verdict = "FAILED"
	}
	fmt.Printf("%s %s in %d ms: caught %d/%d, look-alikes passed %d/%d, ordinary traffic passed %d/%d\n",
		r.Patch, verdict, r.Millis, r.Caught.OK, r.Caught.Total, r.Pass.OK, r.Pass.Total, r.Corpus.OK, r.Corpus.Total)
	for _, f := range r.Failures {
		fmt.Printf("  %s %q: %s\n", f.Kind, f.Name, f.Problem)
	}
}

func wafPatchTestCmd(cmd *cobra.Command, args []string) error {
	f, err := readPatchArg(args[0])
	if err != nil {
		return err
	}
	var r patchTestReport
	if err := apiJSON("POST", "/firewall/local-patches/test", map[string]any{"patch": f}, &r); err != nil {
		return err
	}
	if wafJSON {
		if err := printJSON(r); err != nil {
			return err
		}
	} else {
		printPatchTest(&r)
	}
	if !r.Passed {
		os.Exit(1)
	}
	return nil
}

func printLocalPlan(p *localPatchPlan) {
	verb := map[string]string{"add": "Add", "enable": "Switch on", "disable": "Switch off", "remove": "Remove", "none": "No change to"}[p.Action]
	if !p.DryRun {
		verb = map[string]string{"add": "Added", "enable": "Switched on", "disable": "Switched off", "remove": "Removed", "none": "No change to"}[p.Action]
	}
	fmt.Printf("%s %s (%s): %s\n", verb, p.Patch.ID, strings.Join(p.Patch.CVEs, ", "), p.Patch.Title)
	if p.Action == "add" || p.Action == "enable" {
		if time.Now().Before(p.DetectUntil) {
			fmt.Printf("  Logs only until %s, then follows each route's mode.\n", p.DetectUntil.Local().Format("2006-01-02 15:04"))
		}
		fmt.Printf("  Runs on %d route(s):\n", len(p.Routes))
		for _, r := range p.Routes {
			fmt.Printf("    %d %s (%s)\n", r.ID, r.Name, r.Mode)
		}
	}
	if p.Warning != "" {
		fmt.Printf("  Warning: %s\n", p.Warning)
	}
	if !p.DryRun && p.Action != "none" {
		if p.Loaded {
			fmt.Println("  The load balancer runs the change (lb history shows it).")
		} else {
			fmt.Println("  Pending: the load balancer will load it when it can.")
		}
	}
}

func wafPatchAddCmd(cmd *cobra.Command, args []string) error {
	f, err := readPatchArg(args[0])
	if err != nil {
		return err
	}
	body := map[string]any{"patch": f, "detect_for": patchDetectFor.String()}
	// The test, then what would change
	var plan localPatchPlan
	if err := apiJSON("POST", "/firewall/local-patches?dry_run=true", body, &plan); err != nil {
		var r patchTestReport
		if terr := apiJSON("POST", "/firewall/local-patches/test", map[string]any{"patch": f}, &r); terr == nil && !r.Passed {
			printPatchTest(&r)
		}
		return err
	}
	if wafDryRun || wafJSON && !patchYes {
		if wafJSON {
			return printJSON(plan)
		}
		printPatchTest(plan.Test)
		printLocalPlan(&plan)
		return nil
	}
	printPatchTest(plan.Test)
	printLocalPlan(&plan)
	if !patchYes && !confirm("Apply this load balancer change?") {
		return fmt.Errorf("nothing changed")
	}
	if err := apiJSON("POST", "/firewall/local-patches", body, &plan); err != nil {
		return err
	}
	if wafJSON {
		return printJSON(plan)
	}
	printLocalPlan(&plan)
	return nil
}

type localPatchList struct {
	Patches []struct {
		ID          string       `json:"id"`
		File        patches.File `json:"file"`
		Enabled     bool         `json:"enabled"`
		Detect      bool         `json:"detect"`
		DetectUntil time.Time    `json:"detect_until"`
		// promoted_at and test: lb/patches/promote reads them from --json
		PromotedAt *time.Time      `json:"promoted_at,omitempty"`
		Test       json.RawMessage `json:"test,omitempty"`
		AddedBy    string          `json:"added_by"`
		AddedAt    time.Time       `json:"added_at"`
	} `json:"patches"`
	NextID    string `json:"next_id"`
	NextRules string `json:"next_rules"`
}

func wafPatchListCmd(cmd *cobra.Command, args []string) error {
	var l localPatchList
	if err := apiJSON("GET", "/firewall/local-patches", nil, &l); err != nil {
		return err
	}
	if wafJSON {
		return printJSON(l)
	}
	if len(l.Patches) == 0 {
		fmt.Println("No local patches.")
	}
	for _, p := range l.Patches {
		state := "on"
		switch {
		case !p.Enabled:
			state = "off"
		case p.Detect:
			state = "detect until " + p.DetectUntil.Local().Format("2006-01-02 15:04")
		}
		fmt.Printf("%s  %-14s %s: %s (added by %s, %s)\n", p.ID, strings.Join(p.File.CVEs, ","), state, p.File.Title, p.AddedBy, p.AddedAt.Local().Format("2006-01-02"))
	}
	fmt.Printf("Next: %s, rules %s\n", l.NextID, l.NextRules)
	return nil
}

func wafPatchChange(id, action string) error {
	path := "/firewall/local-patches/" + url.PathEscape(strings.ToUpper(id))
	if wafDryRun {
		path += "?dry_run=true"
	}
	var plan localPatchPlan
	var err error
	if action == "remove" {
		err = apiJSON("DELETE", path, nil, &plan)
	} else {
		err = apiJSON("PATCH", path, map[string]bool{"enabled": action == "on"}, &plan)
	}
	if err != nil {
		return err
	}
	if wafJSON {
		return printJSON(plan)
	}
	printLocalPlan(&plan)
	return nil
}

// wafPatchHold holds an official patch in detect, or releases it.
func wafPatchHold(id string, hold bool) error {
	method := "PUT"
	if !hold {
		method = "DELETE"
	}
	var res struct {
		Rollout  patchRollout `json:"rollout"`
		Promoted bool         `json:"promoted"`
		Loaded   bool         `json:"loaded"`
	}
	if err := apiJSON(method, "/firewall/patches/"+url.PathEscape(strings.ToUpper(id))+"/hold", nil, &res); err != nil {
		return err
	}
	if wafJSON {
		return printJSON(res)
	}
	r := res.Rollout
	switch {
	case r.Held:
		fmt.Printf("%s is held in detect: it only logs until released (docktrine waf patch release %s)\n", r.ID, r.ID)
	case res.Promoted && !res.Loaded:
		fmt.Printf("%s now follows each route's mode; the load balancer loads it once it answers\n", r.ID)
	case r.PromotedAt != nil:
		fmt.Printf("%s follows each route's mode\n", r.ID)
	default:
		fmt.Printf("%s is released: it only logs until %s, then follows each route's mode\n", r.ID, r.DetectUntil.Local().Format("2006-01-02 15:04"))
	}
	return nil
}

// patchRollout is an official patch's staged rollout.
type patchRollout struct {
	ID          string     `json:"id"`
	DetectUntil time.Time  `json:"detect_until"`
	PromotedAt  *time.Time `json:"promoted_at"`
	Held        bool       `json:"held"`
}

// rolloutLine says where a patch is in its rollout, "" once it's over.
func rolloutLine(r *patchRollout) string {
	switch {
	case r == nil || (r.PromotedAt != nil && !r.Held):
		return ""
	case r.Held:
		return "held in detect: only logs until released"
	default:
		return "new: only logs until " + r.DetectUntil.Local().Format("2006-01-02 15:04") + ", then follows each route's mode"
	}
}
