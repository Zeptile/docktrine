package commands

import (
	"fmt"
	"net/url"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

// serverOpsCommands are the `nodes` subcommands that operate on a node.
func serverOpsCommands() []*cobra.Command {
	ingressCmd := &cobra.Command{
		Use:   "ingress <name>",
		Short: "Install or update the node ingress (Traefik) on a node",
		Long: `Runs Traefik on the node, listening on --port. Point the gateway at it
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

	return []*cobra.Command{ingressCmd, healthCmd, pruneCmd}
}

type ServerResponse struct {
	Name        string `json:"name"`
	Host        string `json:"host"`
	Description string `json:"description"`
	IsDefault   bool   `json:"is_default"`
	IngressHost string `json:"ingress_host"`
	IngressPort int    `json:"ingress_port"`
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
			fmt.Fprintln(w, "NAME\tHOST\tINGRESS\tDESCRIPTION")
			for _, n := range nodes {
				name := n.Name
				if n.IsDefault {
					name += " (default)"
				}
				ingress := "-"
				if n.IngressHost != "" {
					ingress = fmt.Sprintf("%s:%d", n.IngressHost, n.IngressPort)
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", name, n.Host, ingress, n.Description)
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
