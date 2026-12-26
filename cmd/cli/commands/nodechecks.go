package commands

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"

	"github.com/Zeptile/docktrine/internal/nodechecks"
	"github.com/spf13/cobra"
)

// checksCommand is `docktrine nodes checks`.
func checksCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "checks [name]",
		Short: "Check a node's security, or that of the machine Docktrine runs on",
		Long: `Looks at what would help a container that was taken over to reach its node:
the versions of Docker and runc, seccomp, AppArmor or SELinux, the kernel, an
update that waits for a reboot, and what Docktrine set up there.

--gateway checks the machine Docktrine runs on, whether it's a node or not,
and also how Docktrine itself is reached and kept.

"unknown" means that it couldn't be told, not that it's fine. The serious ones
("failed") raise an alert too: Docktrine checks every hour.

  docktrine nodes checks n1
  docktrine nodes checks --gateway`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			gateway, _ := cmd.Flags().GetBool("gateway")
			if gateway == (len(args) == 1) {
				return errors.New("name a node, or use --gateway")
			}
			path := "/gateway/checks"
			if !gateway {
				path = "/nodes/" + url.PathEscape(args[0]) + "/checks"
			}
			var r nodechecks.Report
			if err := apiJSON("GET", path, nil, &r); err != nil {
				return err
			}
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				return printJSON(r)
			}
			printNodeChecks(os.Stdout, &r)
			return nil
		},
	}
	cmd.Flags().Bool("gateway", false, "Check the machine Docktrine runs on")
	cmd.Flags().Bool("json", false, "Print the raw JSON")
	return cmd
}

// printNodeChecks prints the worst first.
func printNodeChecks(w io.Writer, r *nodechecks.Report) {
	name := cmp.Or(r.Node, "The gateway")
	if r.Gateway && r.Node != "" {
		name += ", the machine Docktrine runs on"
	}
	fmt.Fprintln(w, name)
	if r.Error != "" {
		fmt.Fprintf(w, "  Its Docker doesn't answer: %s\n", r.Error)
	}
	for _, status := range []string{nodechecks.Failed, nodechecks.Warning, nodechecks.Unknown, nodechecks.OK} {
		for _, c := range r.Checks {
			if c.Status != status {
				continue
			}
			fmt.Fprintf(w, "  %-8s %s\n", c.Status, c.Title)
			if status == nodechecks.OK {
				continue
			}
			for _, more := range []string{c.Detail, c.Fix} {
				if more != "" {
					fmt.Fprintf(w, "           %s\n", more)
				}
			}
		}
	}
	fmt.Fprintf(w, "Known versions of Docker and runc are from %s.\n", r.VersionsDate)
}
