package commands

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/Zeptile/docktrine/internal/links"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/spf13/cobra"
)

// linksView and linkChange are the API's (cmd/api/handlers).
type linksView struct {
	Links     []links.Link     `json:"links"`
	Decisions []links.Decision `json:"decisions"`
}

type linkChange struct {
	Decision *links.Decision `json:"decision"`
	Links    []links.Link    `json:"links"`
	Pushed   []string        `json:"pushed"`
	Warnings []string        `json:"warnings"`
}

var (
	linksJSON bool
	linksAll  bool
	linksYes  bool
)

func init() {
	linksCmd := &cobra.Command{
		Use:   "links [environment]",
		Short: "Which apps may connect to which private services",
		Long: `A link is a consumer's uses: entry in docktrine.yaml. It is allowed when the
provider's private: allows it or someone granted it live, pending until
then, and revoked while a live revocation covers it: that wins over both.

Granting and revoking need apps.deploy on the provider, take no deploy and
apply within seconds; a revocation also cuts open connections. Run them
in the provider's repo (or with --app), naming its environment and the
consumer: app/environment, app/preview for every preview, or app/* for all
of an app's environments.

  docktrine links                          # this app's links, both ways
  docktrine links prod                     # one environment's
  docktrine links approve prod shop/prod   # let shop/prod connect to this app's prod
  docktrine links revoke prod shop/*       # refuse every environment of shop
  docktrine links lift prod shop/*         # back to what the files say`,
		Args: cobra.MaximumNArgs(1),
		RunE: listLinks,
	}
	linksCmd.Flags().BoolVar(&linksAll, "all", false, "Every app's links, even inside a repo")
	linksCmd.PersistentFlags().BoolVar(&linksJSON, "json", false, "Print the raw JSON")
	linksCmd.PersistentFlags().String("app", "", "App name (default: from "+manifest.FileName+")")

	approve := &cobra.Command{Use: "approve <environment> <consumer>", Args: cobra.ExactArgs(2),
		Short: "Let a consumer connect to an environment's private services",
		Long: `A live grant: the consumer may connect to every port of the environment,
whatever its docktrine.yaml allows, once it declares it in uses:. It
replaces a grant or revocation of the same consumer; a broader revocation
still wins.`,
		RunE: func(cmd *cobra.Command, args []string) error { return decideLink(cmd, args, "approve") }}
	revoke := &cobra.Command{Use: "revoke <environment> <consumer>", Args: cobra.ExactArgs(2),
		Short: "Refuse a consumer an environment's private services, and cut its connections",
		Long: `A live revocation: the consumer may no longer connect, whatever the
environment's docktrine.yaml allows or was granted, until it's lifted. Its
open connections are cut.`,
		RunE: func(cmd *cobra.Command, args []string) error { return decideLink(cmd, args, "revoke") }}
	revoke.Flags().BoolVarP(&linksYes, "yes", "y", false, "Don't ask")
	lift := &cobra.Command{Use: "lift <environment> <consumer>", Args: cobra.ExactArgs(2),
		Short: "Lift a revocation, or take back a grant",
		Long: `Forgets the live grant or revocation of exactly this consumer (as it was
given: app/env, app/preview or app/*), leaving the link to what both
docktrine.yaml files say.`,
		RunE: func(cmd *cobra.Command, args []string) error { return decideLink(cmd, args, "lift") }}
	linksCmd.AddCommand(approve, revoke, lift)
	rootCmd.AddCommand(linksCmd)
}

func listLinks(cmd *cobra.Command, args []string) error {
	q := url.Values{}
	if !linksAll || len(args) > 0 {
		app, _ := cmd.Flags().GetString("app")
		if app == "" {
			if m, err := manifest.Load(manifestFile); err == nil {
				app = m.App
			} else if len(args) > 0 {
				return fmt.Errorf("pass --app or run inside a repo with %s: %w", manifest.FileName, err)
			}
		}
		if app != "" {
			q.Set("app", app)
		}
		if len(args) > 0 {
			q.Set("env", args[0])
		}
	}
	var view linksView
	if err := apiJSON("GET", "/links?"+q.Encode(), nil, &view); err != nil {
		return err
	}
	if linksJSON {
		return printJSON(view)
	}
	if len(view.Links) == 0 && len(view.Decisions) == 0 {
		fmt.Println("No links.")
		return nil
	}
	if err := printLinks(os.Stdout, view.Links); err != nil {
		return err
	}
	// Grants and revocations no link uses (yet)
	unused := []links.Decision{}
	for _, d := range view.Decisions {
		used := false
		for _, l := range view.Links {
			used = used || l.Decision != nil && l.Decision.Consumer == d.Consumer && l.Decision.Provider == d.Provider
		}
		if !used {
			unused = append(unused, d)
		}
	}
	if len(unused) > 0 {
		fmt.Println()
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "UNUSED\tPROVIDER\tDECISION")
		for _, d := range unused {
			fmt.Fprintf(w, "%s\t%s\t%s\n", d.Consumer, d.Provider, decisionText(&d))
		}
		return w.Flush()
	}
	return nil
}

// printLinks writes links as a table, the consumer's name for the provider
// included.
func printLinks(out io.Writer, list []links.Link) error {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "CONSUMER\tPROVIDER\tSTATE\tPORTS\tWHY")
	for _, l := range list {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", l.Consumer, l.Provider, l.State, linkPorts(l), linkWhy(l))
	}
	return w.Flush()
}

func linkPorts(l links.Link) string {
	if len(l.Ports) == 0 {
		return "-"
	}
	parts := []string{}
	for _, p := range l.Ports {
		s := fmt.Sprintf("%d/%s", p.Port, p.Protocol)
		if !p.Allowed && l.State == links.StateAllowed {
			s += " (refused)"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, ", ")
}

func linkWhy(l links.Link) string {
	switch {
	case l.Decision != nil:
		return decisionText(l.Decision)
	case l.State == links.StateAllowed:
		return "allowed in its docktrine.yaml"
	}
	switch l.Reason {
	case links.ReasonNoProvider:
		return "the provider isn't deployed"
	case links.ReasonNoService:
		return "the provider has no private: services"
	case links.ReasonNotAllowed:
		return "not allowed yet: approve it, or add it to the provider's allow:"
	}
	return l.Reason
}

func decisionText(d *links.Decision) string {
	what := "granted"
	if d.Revoked {
		what = "revoked"
	}
	s := what + " live"
	if d.By != "" {
		s += " by " + d.By
	}
	s += ", " + ago(d.At)
	if d.Consumer.Environment == manifest.AnyEnvironment || d.Consumer.Environment == manifest.PreviewEnvironment {
		s += " (as " + d.Consumer.String() + ")"
	}
	return s
}

func decideLink(cmd *cobra.Command, args []string, action string) error {
	app, _ := cmd.Flags().GetString("app")
	if app == "" {
		m, err := manifest.Load(manifestFile)
		if err != nil {
			return fmt.Errorf("pass --app (the provider) or run inside its repo with %s: %w", manifest.FileName, err)
		}
		app = m.App
	}
	env, consumer := args[0], args[1]
	if _, _, err := manifest.ParseAppRef(consumer); err != nil {
		return err
	}
	provider := app + "/" + env
	if action == "revoke" && !linksYes && !confirm(fmt.Sprintf("Refuse %s access to %s, and cut its open connections?", consumer, provider)) {
		return fmt.Errorf("cancelled")
	}
	var out linkChange
	var err error
	if action == "lift" {
		err = apiJSON("DELETE", envPath(app, env)+"/links?consumer="+url.QueryEscape(consumer), nil, &out)
	} else {
		err = apiJSON("POST", envPath(app, env)+"/links/"+action, map[string]string{"consumer": consumer}, &out)
	}
	if err != nil {
		return err
	}
	if linksJSON {
		return printJSON(out)
	}
	switch action {
	case "approve":
		fmt.Printf("Granted %s access to %s.\n", consumer, provider)
	case "revoke":
		fmt.Printf("Revoked %s's access to %s.\n", consumer, provider)
	default:
		fmt.Printf("Lifted %s's live grant or revocation on %s: back to what the files say.\n", consumer, provider)
	}
	if len(out.Pushed) > 0 {
		fmt.Printf("Rules pushed to the gateway and %s.\n", strings.Join(out.Pushed, ", "))
	}
	for _, w := range out.Warnings {
		fmt.Println("Warning: " + w)
	}
	if len(out.Links) > 0 {
		fmt.Println()
		return printLinks(os.Stdout, out.Links)
	}
	return nil
}
