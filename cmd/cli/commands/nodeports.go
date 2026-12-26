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
// node's own ports, and the switch.
func hostPortsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "host-ports <name> [close|open]",
		Short: "Report which apps connect to a node's own ports, or close them to containers",
		Long: `Closed, a node's own ports (what listens on the node itself, such as an
exporter or a database outside Docker) and its cloud's metadata addresses
can't be reached by its containers, but for the ports an app declares with
host_ports: in docktrine.yaml. Nodes that join over the network start with
them closed; others have them open.

Without close or open, it samples the node's connections for a few seconds
and lists which app opened which port, with the host_ports: lines that would
declare them. On a node that has them closed, it lists what was refused too.
Only connections in use meanwhile count, so sample longer, or again when a
nightly job runs.

Closing cuts the connections that containers have open, and restarts nothing.
Docktrine checks that it still reaches the node, and opens them again if not.

  docktrine nodes host-ports n1               # the report
  docktrine nodes host-ports n1 --seconds 60  # sample longer
  docktrine nodes host-ports n1 close`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := "/nodes/" + url.PathEscape(args[0]) + "/host-ports"
			if len(args) == 2 {
				return switchNodePorts(path, args[1])
			}
			seconds, _ := cmd.Flags().GetInt("seconds")
			fmt.Fprintf(os.Stderr, "Sampling %s's connections for %d s...\n", args[0], seconds)
			var r nodeports.Report
			if err := apiJSON("GET", fmt.Sprintf("%s?seconds=%d", path, seconds), nil, &r); err != nil {
				return err
			}
			printNodePorts(os.Stdout, &r)
			return nil
		},
	}
	cmd.Flags().Int("seconds", 10, "How long to sample the node's connections, 1 to 60")
	return cmd
}

func switchNodePorts(path, to string) error {
	if to != "close" && to != "open" {
		return fmt.Errorf("want close or open, not %q", to)
	}
	var res struct {
		Node     string   `json:"node"`
		Closed   bool     `json:"closed"`
		Checked  []string `json:"checked"`
		Warnings []string `json:"warnings"`
	}
	if err := apiJSON("PUT", path, map[string]any{"closed": to == "close"}, &res); err != nil {
		return err
	}
	if res.Closed {
		fmt.Printf("%s: its own ports are closed to containers, but for what apps declare.\n", res.Node)
		if len(res.Checked) > 0 {
			fmt.Printf("  Still answering: %s\n", strings.Join(res.Checked, ", "))
		}
	} else {
		fmt.Printf("%s: its own ports are open to containers.\n", res.Node)
	}
	for _, w := range res.Warnings {
		fmt.Printf("  Warning: %s\n", w)
	}
	return nil
}

func printNodePorts(w io.Writer, r *nodeports.Report) {
	for _, warning := range r.Warnings {
		fmt.Fprintf(w, "Warning: %s\n", warning)
	}
	if r.Closed {
		fmt.Fprintf(w, "%s: its own ports are closed to containers, but for what apps declare.\n", r.Node)
	} else {
		fmt.Fprintf(w, "%s: its own ports are open to containers.\n", r.Node)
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
			switch {
			case c.Metadata:
				note += "; the cloud's metadata, which closing cuts off and no line declares"
			case c.Refused && c.Open != "":
				note += "; refused by the node's own firewall"
			case c.Refused:
				note += "; refused"
			case c.Open != "":
				note += "; stays open: " + map[string]string{nodeports.Declared: "declared", nodeports.Resolver: "the node's DNS",
					nodeports.LoadBalancer: "the load balancer's port", nodeports.OwnNetwork: "on Docktrine's own network"}[c.Open]
			}
			fmt.Fprintf(w, "  %s -> %d/%s, at %s%s\n", who, c.Port, c.Protocol, strings.Join(c.Addresses, ", "), note)
		}
	}
	if len(r.Manifest) > 0 {
		fmt.Fprintln(w, "\nTo declare them, put in each environment's docktrine.yaml and deploy:")
		for _, l := range r.Manifest {
			fmt.Fprintf(w, "\n  # %s\n  %s", l.Environment, l.YAML)
		}
	}
	for _, l := range r.LeftOut {
		if len(l.Containers) > 0 {
			fmt.Fprintf(w, "\nLeft out of closing, as they share the network %s with Docktrine: %s\n", l.Network, strings.Join(l.Containers, ", "))
		}
	}
	if len(r.HostNetwork) > 0 {
		fmt.Fprintf(w, "\nOn the host's network, so they reach every port, closed or not, and aren't listed above: %s\n", strings.Join(r.HostNetwork, ", "))
	}
}
