package commands

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// docktrine waf put-away: a suggestion that isn't the app's
// (POST and DELETE /routes/{id}/firewall/put-away).

var wafPutAway struct {
	reason, since string
	undo          bool
}

func wafPutAwayCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "put-away <env|route> <rule>:</path>", Short: "Hide a firewall suggestion that isn't the app's; --undo shows it again", Args: cobra.ExactArgs(2), RunE: runWAFPutAway,
		Long: `Says that one of docktrine waf suggest's isn't the app's own request, and why.
It's hidden for everyone, and its alert resolves; the firewall doesn't change.
It comes back when that's undone, or by itself once it covers a new path. Give
the environment or route as for waf suggest, and the rule and path it shows.
docktrine waf suggest --all lists what was put away.

  docktrine waf put-away prod 911100:/api/import --reason "a scanner"
  docktrine waf put-away prod 911100:/api/import --undo`}
	f := cmd.Flags()
	f.String("app", "", "App name (default: from docktrine.yaml)")
	f.String("branch", "", "Branch of a preview environment (default: current git branch)")
	f.StringVar(&wafPutAway.reason, "reason", "", "Why it isn't the app's (required)")
	f.StringVar(&wafPutAway.since, "since", "", "The --since that waf suggest showed it with, if any")
	f.BoolVar(&wafPutAway.undo, "undo", false, "Show it again")
	return cmd
}

func runWAFPutAway(cmd *cobra.Command, args []string) error {
	x, err := parseExclusion(args[1])
	if err != nil || x.Path == "" {
		return fmt.Errorf("%q: give the suggestion's rule and path, like 911100:/api/import", args[1])
	}
	reason := strings.TrimSpace(wafPutAway.reason)
	if !wafPutAway.undo && reason == "" {
		return errors.New("--reason is required: say why it isn't the app's")
	}
	q, err := suggestTarget(cmd, args[0])
	if err != nil {
		return err
	}
	id := q.Get("route")
	if id == "" {
		// An environment's route
		var s wafSuggestions
		if err := apiJSON("GET", "/firewall/suggestions?"+q.Encode(), nil, &s); err != nil {
			return err
		}
		id = strconv.FormatInt(s.RouteID, 10)
	}
	path := "/routes/" + id + "/firewall/put-away"
	if wafPutAway.undo {
		q := url.Values{"rule": {strconv.Itoa(x.Rule)}, "path": {x.Path}}
		if err := apiJSON("DELETE", path+"?"+q.Encode(), nil, nil); err != nil {
			return err
		}
		fmt.Printf("%s isn't put away any more.\n", printable(args[1]))
		return nil
	}
	body := map[string]any{"rule": x.Rule, "path": x.Path, "reason": reason}
	if wafPutAway.since != "" {
		at, err := parseTimeFlag("since", wafPutAway.since)
		if err != nil {
			return err
		}
		body["since"] = at.UTC().Format(time.RFC3339)
	}
	var out any
	if err := apiJSON("POST", path, body, &out); err != nil {
		return err
	}
	if wafJSON {
		return printJSON(out)
	}
	fmt.Printf("Put %s away. The firewall still refuses it; --undo shows it again.\n", printable(args[1]))
	return nil
}
