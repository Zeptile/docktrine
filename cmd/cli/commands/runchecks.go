package commands

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/Zeptile/docktrine/internal/runchecks"
	"github.com/spf13/cobra"
)

// containersCommand is `docktrine nodes containers`.
func containersCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "containers <name>",
		Short: "Check what runs on a node against what was deployed",
		Long: `Lists the running containers there's something to say about:

  looser    it has more than its deployment gave it. This raises an alert too:
            Docktrine checks every 15 minutes
  foreign   Docktrine didn't start it, and it reaches the node: it's
            privileged, or has the Docker socket or the node's files. Accept
            one you know with "docktrine nodes accept"
  unknown   an app deployed before Docktrine recorded what it gives. Its next
            deploy does

  docktrine nodes containers n1`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var r runchecks.Report
			if err := apiJSON("GET", "/nodes/"+url.PathEscape(args[0])+"/container-checks", nil, &r); err != nil {
				return err
			}
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				return printJSON(r)
			}
			printContainerChecks(os.Stdout, &r)
			return nil
		},
	}
	cmd.Flags().Bool("json", false, "Print the raw JSON")
	return cmd
}

// acceptCommand is `docktrine nodes accept`.
func acceptCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "accept <name> <container>",
		Short: "Accept a container that Docktrine didn't start and that reaches the node",
		Long: `It stays in "docktrine nodes containers", with your reason. It holds for the
container's name, its image in any version, and the ways to the node it has
now: with a new one it has to be accepted again.

  docktrine nodes accept n1 portainer --reason "We manage the node with it"
  docktrine nodes accept n1 portainer --revoke`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := "/nodes/" + url.PathEscape(args[0]) + "/container-checks/accept"
			reason, _ := cmd.Flags().GetString("reason")
			revoke, _ := cmd.Flags().GetBool("revoke")
			if revoke == (strings.TrimSpace(reason) != "") {
				return errors.New("say why with --reason, or withdraw it with --revoke")
			}
			if revoke {
				if err := apiJSON("DELETE", path+"/"+url.PathEscape(args[1]), nil, nil); err != nil {
					return err
				}
				fmt.Printf("%s isn't accepted on %s any more.\n", args[1], args[0])
				return nil
			}
			var c runchecks.Container
			if err := apiJSON("POST", path, map[string]string{"container": args[1], "reason": reason}, &c); err != nil {
				return err
			}
			fmt.Printf("Accepted %s on %s: it %s.\n", c.Name, args[0], strings.Join(c.Reaches, ", "))
			return nil
		},
	}
	cmd.Flags().String("reason", "", "Why it may reach the node")
	cmd.Flags().Bool("revoke", false, "Withdraw it")
	return cmd
}

func printContainerChecks(w io.Writer, r *runchecks.Report) {
	if r.Error != "" {
		fmt.Fprintf(w, "%s: its containers can't be read, so nothing is known: %s\n", r.Node, r.Error)
		return
	}
	fmt.Fprintf(w, "%s: %d running\n", r.Node, r.Running)
	if len(r.Containers) == 0 {
		fmt.Fprintln(w, "  All as they were deployed, and none of the others reaches the node.")
	}
	for _, c := range r.Containers {
		status := c.Status
		if c.Accepted != nil {
			status = "accepted"
		}
		fmt.Fprintf(w, "  %-8s %s (%s)", status, c.Name, c.Image)
		if c.App != "" {
			fmt.Fprintf(w, ", %s/%s", c.App, c.Env)
		}
		fmt.Fprintln(w)
		what := c.Reaches
		if c.Status == runchecks.Looser {
			what = c.More
		}
		for _, line := range what {
			fmt.Fprintf(w, "           it %s\n", line)
		}
		if c.Note != "" {
			fmt.Fprintf(w, "           Note: %s\n", c.Note)
		}
		if a := c.Accepted; a != nil {
			fmt.Fprintf(w, "           Accepted by %s on %s: %s\n", a.By, a.At.Local().Format("2006-01-02"), a.Reason)
		} else if c.Fix != "" {
			fmt.Fprintf(w, "           %s\n", c.Fix)
		}
	}
}
