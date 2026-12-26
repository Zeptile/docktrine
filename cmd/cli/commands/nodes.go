package commands

import (
	"cmp"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

// serverOpsCommands are the `nodes` subcommands that operate on a node.
func serverOpsCommands() []*cobra.Command {
	ingressCmd := &cobra.Command{
		Use:   "ingress <name>",
		Short: "Install or update the node ingress (Traefik) on a node",
		Long: `Runs Traefik on the node, listening on --port, and docktrine-socket, the
filter it reaches Docker through. Point the gateway at it
(directly, or through an SSH tunnel), then record where the gateway reaches it:

  docktrine nodes update <name> --ingress-host <host> --ingress-port <port>`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			port, _ := cmd.Flags().GetInt("port")
			bind, _ := cmd.Flags().GetString("bind")
			var result struct {
				Message string `json:"message"`
			}
			if err := apiJSON("POST", "/servers/"+args[0]+"/ingress", map[string]any{"port": port, "bind": bind}, &result); err != nil {
				return err
			}
			fmt.Println(result.Message)
			return nil
		},
	}
	ingressCmd.Flags().Int("port", 8880, "Port the ingress listens on, on the node")
	ingressCmd.Flags().String("bind", "", "Address to bind the port to (e.g. 127.0.0.1 for tunnel-only access)")

	healthCmd := &cobra.Command{
		Use:   "health <name>",
		Short: "Check that a node is reachable and show its Docker status",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var health map[string]any
			if err := apiJSON("GET", "/servers/"+args[0]+"/health", nil, &health); err != nil {
				return err
			}
			if health["reachable"] != true {
				return fmt.Errorf("%s is unreachable: %v", args[0], health["error"])
			}
			fmt.Printf("%s: Docker %v on %v\n", args[0], health["server_version"], health["os"])
			fmt.Printf("  CPUs: %v, memory: %.1f GiB\n", health["cpus"], health["memory_bytes"].(float64)/(1<<30))
			fmt.Printf("  Containers: %v running / %v total, images: %v\n",
				health["containers_running"], health["containers"], health["images"])
			fmt.Printf("  Ingress: %v\n", health["ingress"])
			if note := ingressSocketNote(args[0], health); note != "" {
				fmt.Println("  " + note)
			}
			return nil
		},
	}

	pruneCmd := &cobra.Command{
		Use:   "prune <name>",
		Short: "Remove unused images from a node",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			all, _ := cmd.Flags().GetBool("all")
			var result struct {
				ImagesDeleted  int    `json:"images_deleted"`
				SpaceReclaimed uint64 `json:"space_reclaimed"`
			}
			if err := apiJSON("POST", fmt.Sprintf("/servers/%s/prune?all=%t", args[0], all), nil, &result); err != nil {
				return err
			}
			fmt.Printf("Removed %d image(s), reclaimed %.1f MiB\n", result.ImagesDeleted, float64(result.SpaceReclaimed)/(1<<20))
			return nil
		},
	}
	pruneCmd.Flags().Bool("all", false, "Remove every image not used by a container, not just dangling ones")

	labelCmd := &cobra.Command{
		Use:   "label <name> [key=value ...] [key- ...]",
		Short: "Show or change a node's labels, which place replicas",
		Long: `Labels place replicas: an environment's placement.labels in docktrine.yaml
only schedules replicas onto nodes that have every one of them.

  docktrine nodes label n2                  # show n2's labels
  docktrine nodes label n2 zone=east ssd=yes  # add or change
  docktrine nodes label n2 ssd-             # remove`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				var node ServerResponse
				if err := apiJSON("GET", "/servers/"+url.PathEscape(args[0]), nil, &node); err != nil {
					return err
				}
				fmt.Println(formatLabels(node.Labels))
				return nil
			}
			dryRun, _ := cmd.Flags().GetBool("dry-run")
			set, remove, err := parseLabelArgs(args[1:])
			if err != nil {
				return err
			}
			var result struct {
				Labels map[string]string `json:"labels"`
				Before map[string]string `json:"before"`
			}
			path := "/servers/" + url.PathEscape(args[0]) + "/labels"
			if dryRun {
				path += "?dry_run=true"
			}
			if err := apiJSON("PUT", path, map[string]any{"set": set, "remove": remove}, &result); err != nil {
				return err
			}
			verb := "now has"
			if dryRun {
				verb = "would have"
			}
			fmt.Printf("%s %s: %s (was %s)\n", args[0], verb, formatLabels(result.Labels), formatLabels(result.Before))
			return nil
		},
	}
	labelCmd.Flags().Bool("dry-run", false, "Only say what the labels would be")

	return []*cobra.Command{ingressCmd, healthCmd, pruneCmd, labelCmd, isolationCommand(), hostPortsCommand(), minimumCommand(), checksCommand(), containersCommand(), acceptCommand()}
}

// ingressSocketNote says what's left to do about how the node's ingress
// reaches Docker, "" when it's fine or an older server doesn't say.
func ingressSocketNote(node string, health map[string]any) string {
	again := "docktrine nodes ingress " + node
	if port, _ := health["ingress_port"].(float64); port != 0 {
		again += fmt.Sprintf(" --port %.0f", port)
	}
	if bind, _ := health["ingress_bind"].(string); bind != "" {
		again += " --bind " + bind
	}
	switch health["ingress_socket"] {
	case "direct":
		return "Update due: the ingress still uses Docker's own socket. Install it again to put a filter in front: " + again
	case "stopped":
		return "docktrine-socket isn't running, so new containers get no routes. Install the ingress again: " + again
	case "unknown":
		return "Couldn't tell how the ingress reaches Docker"
	}
	return ""
}

// parseLabelArgs reads key=value (set) and key- (remove) arguments.
func parseLabelArgs(args []string) (map[string]string, []string, error) {
	set := map[string]string{}
	remove := []string{}
	for _, a := range args {
		if k, v, ok := strings.Cut(a, "="); ok {
			set[k] = v
		} else if k, ok := strings.CutSuffix(a, "-"); ok && k != "" {
			remove = append(remove, k)
		} else {
			return nil, nil, fmt.Errorf("%q: expected key=value to set a label or key- to remove one", a)
		}
	}
	return set, remove, nil
}

// formatLabels prints labels as zone=east,ssd=yes, sorted, or "-".
func formatLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return "-"
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "=" + labels[k]
	}
	return strings.Join(parts, ",")
}

type ServerResponse struct {
	Name        string `json:"name"`
	Host        string `json:"host"`
	Description string `json:"description"`
	IsDefault   bool   `json:"is_default"`
	IngressHost string `json:"ingress_host"`
	IngressPort int    `json:"ingress_port"`

	Labels   map[string]string `json:"labels"`
	Isolated bool              `json:"isolated"`
	// Its own ports are closed to containers
	PortsClosed bool `json:"ports_closed"`
	// The security profile deploys need host access to go below
	MinimumProfile string `json:"minimum_profile"`
}

func fetchNodes() ([]ServerResponse, error) {
	var nodes []ServerResponse
	err := apiJSON("GET", "/servers", nil, &nodes)
	return nodes, err
}

func init() {
	nodesCmd := &cobra.Command{
		Use:   "nodes",
		Short: "Manage nodes, the machines your apps run on",
	}

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List nodes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			nodes, err := fetchNodes()
			if err != nil {
				return err
			}
			if len(nodes) == 0 {
				fmt.Println(`No nodes yet. Add a machine with "docktrine nodes join".`)
				return nil
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "NAME\tHOST\tINGRESS\tISOLATION\tOWN PORTS\tMINIMUM\tLABELS\tDESCRIPTION")
			for _, n := range nodes {
				name := n.Name
				if n.IsDefault {
					name += " (default)"
				}
				ingress := "-"
				if n.IngressHost != "" {
					ingress = fmt.Sprintf("%s:%d", n.IngressHost, n.IngressPort)
				}
				isolated := "off"
				if n.Isolated {
					isolated = "on"
				}
				ports := "open"
				if n.PortsClosed {
					ports = "closed"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", name, n.Host, ingress, isolated, ports, cmp.Or(n.MinimumProfile, "-"), formatLabels(n.Labels), n.Description)
			}
			return w.Flush()
		},
	}

	removeCmd := &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove a node from Docktrine (its containers keep running)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := apiJSON("DELETE", "/servers/"+url.PathEscape(args[0]), nil, nil); err != nil {
				return err
			}
			fmt.Printf("Node %s removed\n", args[0])
			return nil
		},
	}

	nodesCmd.AddCommand(listCmd, joinServerCmd(), removeCmd)
	nodesCmd.AddCommand(serverOpsCommands()...)
	rootCmd.AddCommand(nodesCmd)
}
