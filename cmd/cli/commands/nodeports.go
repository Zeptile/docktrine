package commands

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/Zeptile/docktrine/internal/nodeports"
	"github.com/spf13/cobra"
)

// hostPortsCommand is `docktrine nodes host-ports`: who connects to the
// node's own ports.
func hostPortsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "host-ports <name>",
		Short: "Report which apps connect to a node's own ports",
		Long: `Samples a node's connections for a few seconds and lists which app opened
which of the node's own ports: what listens on the node itself, such as an
exporter or a database outside Docker. Nothing is blocked. The host_ports:
lines say what each app would declare; docktrine.yaml doesn't take them yet.

Only connections in use meanwhile count, so sample longer, or again when a
nightly job runs.

  docktrine nodes host-ports n1
  docktrine nodes host-ports n1 --seconds 60`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			seconds, _ := cmd.Flags().GetInt("seconds")
			fmt.Fprintf(os.Stderr, "Sampling %s's connections for %d s...\n", args[0], seconds)
			var r nodeports.Report
			if err := apiJSON("GET", fmt.Sprintf("/nodes/%s/host-ports?seconds=%d", url.PathEscape(args[0]), seconds), nil, &r); err != nil {
				return err
			}
			printNodePorts(os.Stdout, &r)
			return nil
		},
	}
	cmd.Flags().Int("seconds", 10, "How long to sample the node's connections, 1 to 60")
	return cmd
}

func printNodePorts(w io.Writer, r *nodeports.Report) {
	for _, warning := range r.Warnings {
		fmt.Fprintf(w, "Warning: %s\n", warning)
	}
	switch {
	case r.Seconds == 0:
		fmt.Fprintf(w, "%s: who connects to its own ports isn't known.\n", r.Node)
	case len(r.Connections) == 0:
		fmt.Fprintf(w, "%s: no container connected to the node's own ports in %d s.\n", r.Node, r.Seconds)
	default:
		fmt.Fprintf(w, "%s: connections to the node's own ports, in %d s:\n", r.Node, r.Seconds)
		for _, c := range r.Connections {
			who, note := strings.Join(c.Containers, ", "), ""
			switch {
			case c.Environment != nil:
				who = c.Environment.String()
			case c.Own:
				note = "; Docktrine's own"
			case c.Client != "":
				who, note = c.Client, "; no running container has this address"
			default:
				note = "; not an app's container"
			}
			if c.PublishedBy != "" {
				note += "; published by " + c.PublishedBy + " on the same network: connect to it by name instead"
			}
			fmt.Fprintf(w, "  %s -> %d/%s, at %s%s\n", who, c.Port, c.Protocol, strings.Join(c.Addresses, ", "), note)
		}
	}
	if len(r.Manifest) > 0 {
		fmt.Fprintln(w, "\nWhat would declare them in each environment's docktrine.yaml, once it takes host_ports:")
		for _, l := range r.Manifest {
			fmt.Fprintf(w, "\n  # %s\n  %s", l.Environment, l.YAML)
		}
	}
	if len(r.HostNetwork) > 0 {
		fmt.Fprintf(w, "\nOn the host's network, so they reach every port and aren't listed above: %s\n", strings.Join(r.HostNetwork, ", "))
	}
}
