package commands

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	"github.com/spf13/cobra"
)

type ServerResponse struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Host        string    `json:"host"`
	Description string    `json:"description"`
	IsDefault   bool      `json:"is_default"`
	IngressHost string    `json:"ingress_host"`
	IngressPort int       `json:"ingress_port"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

var cachedServers []ServerResponse
var (
	listServersCmd   *cobra.Command
	addServerCmd     *cobra.Command
	removeServerCmd  *cobra.Command
)

func fetchServers() error {
	resp, err := makeRequest("GET", fmt.Sprintf("%s/servers", apiURL), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if err := handleError(resp); err != nil {
		return err
	}

	if err := json.NewDecoder(resp.Body).Decode(&cachedServers); err != nil {
		return err
	}

	return nil
}

func init() {
	serversCmd := &cobra.Command{
		Use:     "nodes",
		Aliases: []string{"servers", "node"},
		Short:   "Manage nodes, the compute machines your apps run on",
	}

	listServersCmd = &cobra.Command{
		Use:   "list",
		Short: "List all nodes",
		Run: func(cmd *cobra.Command, args []string) {
			resp, err := makeRequest("GET", fmt.Sprintf("%s/servers", apiURL), nil)
			if err != nil {
				fmt.Printf("Error: %v\n", err)
				return
			}
			defer resp.Body.Close()

			if err := handleError(resp); err != nil {
				fmt.Printf("Error: %v\n", err)
				return
			}

			var servers []ServerResponse
			if err := json.NewDecoder(resp.Body).Decode(&servers); err != nil {
				fmt.Printf("Error: %v\n", err)
				return
			}

			for _, server := range servers {
				fmt.Printf("Name: %s\nHost: %s\nDefault: %v\n", 
					server.Name, 
					server.Host, 
					server.IsDefault)
				if server.Description != "" {
					fmt.Printf("Description: %s\n", server.Description)
				}
				if server.IngressHost != "" {
					fmt.Printf("Ingress: %s:%d\n", server.IngressHost, server.IngressPort)
				}
				fmt.Println()
			}
		},
	}

	addServerCmd = &cobra.Command{
		Use:   "add",
		Short: "Add a new node",
		Run: func(cmd *cobra.Command, args []string) {
			name, _ := cmd.Flags().GetString("name")
			host, _ := cmd.Flags().GetString("host")
			desc, _ := cmd.Flags().GetString("description")
			isDefault, _ := cmd.Flags().GetBool("default")
			ingressHost, _ := cmd.Flags().GetString("ingress-host")
			ingressPort, _ := cmd.Flags().GetInt("ingress-port")

			serverData := map[string]interface{}{
				"name":         name,
				"host":         host,
				"description":  desc,
				"is_default":   isDefault,
				"ingress_host": ingressHost,
				"ingress_port": ingressPort,
			}

			jsonData, err := json.Marshal(serverData)
			if err != nil {
				fmt.Printf("Error: %v\n", err)
				return
			}

			resp, err := makeRequest("POST", fmt.Sprintf("%s/servers", apiURL), 
				bytes.NewBuffer(jsonData))
			if err != nil {
				fmt.Printf("Error: %v\n", err)
				return
			}
			defer resp.Body.Close()

			if err := handleError(resp); err != nil {
				fmt.Printf("Error: %v\n", err)
				return
			}

			fmt.Printf("Node %s added successfully\n", name)
		},
	}

	removeServerCmd = &cobra.Command{
		Use:   "remove [name]",
		Short: "Remove a node",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			name := args[0]
			
			resp, err := makeRequest("DELETE", fmt.Sprintf("%s/servers/%s", apiURL, name), nil)
			if err != nil {
				fmt.Printf("Error: %v\n", err)
				return
			}
			defer resp.Body.Close()

			if err := handleError(resp); err != nil {
				fmt.Printf("Error: %v\n", err)
				return
			}

			if err := fetchServers(); err != nil {
				fmt.Printf("Warning: Failed to refresh node cache: %v\n", err)
			}

			fmt.Printf("Node '%s' removed successfully\n", name)
		},
	}

	addServerCmd.Flags().String("name", "", "Node name")
	addServerCmd.Flags().String("host", "", "Node host (e.g., unix:///var/run/docker.sock)")
	addServerCmd.Flags().String("description", "", "Node description")
	addServerCmd.Flags().Bool("default", false, "Set as default node")
	addServerCmd.Flags().String("ingress-host", "", "Host the gateway forwards this node's traffic to")
	addServerCmd.Flags().Int("ingress-port", 0, "Port the gateway forwards this node's traffic to")

	serversCmd.AddCommand(listServersCmd, addServerCmd, removeServerCmd, joinServerCmd())
	serversCmd.AddCommand(serverOpsCommands()...)
	rootCmd.AddCommand(serversCmd)
} 