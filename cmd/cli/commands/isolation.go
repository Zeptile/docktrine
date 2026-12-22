package commands

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/Zeptile/docktrine/internal/isolation"
	"github.com/Zeptile/docktrine/internal/links"
	"github.com/spf13/cobra"
)

// isolationCommand is `docktrine nodes isolation`: the report, and the
// switch.
func isolationCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "isolation <name> [on|off]",
		Short: "Report who talks to whom on a node, or turn its isolation on or off",
		Long: `With isolation on, a node's apps leave the network they all share, with no
restart, and reach other apps only by declared links (private: and uses: in
docktrine.yaml); its containers may no longer open apps' old private routes.
New nodes start with it on; nodes from before it have it off.

Without on or off, it samples the node's connections for a few seconds and
lists the apps that talk outside declared links, with the lines that would
declare them, and the environments to deploy again first.

  docktrine nodes isolation n1               # the report
  docktrine nodes isolation n1 --seconds 30  # sample longer
  docktrine nodes isolation n1 on`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := "/nodes/" + url.PathEscape(args[0]) + "/isolation"
			if len(args) == 1 {
				seconds, _ := cmd.Flags().GetInt("seconds")
				fmt.Fprintf(os.Stderr, "Sampling %s's connections for %d s...\n", args[0], seconds)
				var r isolation.Report
				if err := apiJSON("GET", fmt.Sprintf("%s?seconds=%d", path, seconds), nil, &r); err != nil {
					return err
				}
				printIsolationReport(os.Stdout, &r)
				return nil
			}
			if args[1] != "on" && args[1] != "off" {
				return fmt.Errorf("want on or off, not %q", args[1])
			}
			var res struct {
				Node     string      `json:"node"`
				Isolated bool        `json:"isolated"`
				Moved    []string    `json:"moved"`
				Redeploy []links.Ref `json:"redeploy"`
				Pushed   []string    `json:"pushed"`
				Warnings []string    `json:"warnings"`
			}
			if err := apiJSON("PUT", path, map[string]any{"on": args[1] == "on"}, &res); err != nil {
				return err
			}
			verb := "left the shared network"
			if !res.Isolated {
				verb = "are back on the shared network"
			}
			fmt.Printf("%s: isolation is %s.\n", res.Node, args[1])
			if len(res.Moved) > 0 {
				fmt.Printf("  %d container(s) %s: %s\n", len(res.Moved), verb, strings.Join(res.Moved, ", "))
			}
			if len(res.Redeploy) > 0 {
				fmt.Printf("  Deploy again, to have a network of their own: %s\n", refs(res.Redeploy))
			}
			for _, w := range res.Warnings {
				fmt.Printf("  Warning: %s\n", w)
			}
			return nil
		},
	}
	cmd.Flags().Int("seconds", 10, "How long to sample the node's connections, 1 to 60")
	return cmd
}

func refs(rs []links.Ref) string {
	s := make([]string, len(rs))
	for i, r := range rs {
		s[i] = r.String()
	}
	return strings.Join(s, ", ")
}

func printIsolationReport(w io.Writer, r *isolation.Report) {
	state := "off"
	if r.Isolated {
		state = "on"
	}
	fmt.Fprintf(w, "%s: isolation is %s.\n", r.Node, state)
	for _, warning := range r.Warnings {
		fmt.Fprintf(w, "Warning: %s\n", warning)
	}
	if r.Seconds > 0 {
		if len(r.Talks) == 0 {
			fmt.Fprintf(w, "\nNo app talked to another outside declared links in %d s.\n", r.Seconds)
		} else {
			fmt.Fprintf(w, "\nOutside declared links, in %d s:\n", r.Seconds)
			for _, t := range r.Talks {
				via := "over the shared network"
				if t.Via == "route" {
					via = "through the private route " + t.Route
				}
				provider := t.Provider.String()
				if t.Service != "" {
					provider += " (" + t.Service + ")"
				}
				link := ""
				switch t.Link {
				case links.StateAllowed:
					link = "; the link is allowed: connect by " + t.Provider.Environment + "." + t.Provider.App + ".internal"
				case "":
				default:
					link = "; the link is " + t.Link
				}
				fmt.Fprintf(w, "  %s -> %s %s/%d, %s%s\n", t.Consumer, provider, t.Protocol, t.Port, via, link)
			}
			fmt.Fprintln(w, "\nTo declare them, add to each environment's docktrine.yaml:")
			for _, l := range r.Manifest {
				fmt.Fprintf(w, "\n  # %s\n", l.Environment)
				for _, line := range strings.Split(strings.TrimRight(l.YAML, "\n"), "\n") {
					fmt.Fprintf(w, "  %s\n", line)
				}
			}
		}
	}
	if len(r.Redeploy) > 0 {
		fmt.Fprintf(w, "\nDeploy again before turning isolation on (no network of their own): %s\n", refs(r.Redeploy))
	}
	if len(r.Shared) > 0 {
		fmt.Fprintf(w, "\nStill on the shared network: %s\n", strings.Join(r.Shared, ", "))
	}
}
