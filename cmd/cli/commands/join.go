package commands

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// joinServerCmd prints a one-time command that turns a machine into a node.
func joinServerCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "join [name]",
		Short: "Print a command that turns a new machine into a node",
		Long: `Prints a one-time command, valid for an hour. Run it on the new machine:
it installs Docker if needed, creates the user Docktrine signs in as, and adds
the machine here as a node with its ingress running.

Without a name, the node takes the machine's hostname.

While Docktrine's WireGuard network is on, the node joins over it: it dials
out to the gateway and opens no port. --network=false joins it over SSH as
before; --network insists on the network.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			port, _ := cmd.Flags().GetInt("ingress-port")
			address, _ := cmd.Flags().GetString("address")
			body := map[string]any{
				"ingress_port": port,
				"address":      address,
			}
			// Where nodes reach Docktrine: DOCKTRINE_URL on the server if
			// set (it fills that in), else the URL this CLI uses
			if !serverHasPublicURL() {
				body["base_url"] = strings.TrimSuffix(apiURL, "/api")
			}
			if len(args) == 1 {
				body["name"] = args[0]
			}
			if cmd.Flags().Changed("network") {
				network, _ := cmd.Flags().GetBool("network")
				body["network"] = network
			}
			data, _ := json.Marshal(body)
			resp, err := makeRequest("POST", apiURL+"/joins", bytes.NewBuffer(data))
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if err := handleError(resp); err != nil {
				return err
			}
			var join struct {
				Network   bool      `json:"network"`
				Command   string    `json:"command"`
				ExpiresAt time.Time `json:"expires_at"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&join); err != nil {
				return err
			}
			fmt.Println("Run this on the new machine (as root, leave out sudo):")
			fmt.Println()
			fmt.Println("  " + join.Command)
			fmt.Println()
			if join.Network {
				fmt.Println("It joins over the WireGuard network: the machine needs no open port, only UDP out to the gateway.")
			}
			fmt.Printf("It works once, until %s. Follow along with: docktrine nodes list\n",
				join.ExpiresAt.Local().Format("15:04"))
			return nil
		},
	}
	cmd.Flags().Int("ingress-port", 8880, "Port the node's ingress listens on")
	cmd.Flags().String("address", "", "Address the gateway connects to (found automatically if empty)")
	cmd.Flags().Bool("network", false, "Join over the WireGuard network (the default while it's on); --network=false for SSH")
	return cmd
}

func serverHasPublicURL() bool {
	resp, err := makeRequest("GET", apiURL+"/joins/defaults", nil)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return false
	}
	var d struct {
		PublicURL string `json:"public_url"`
	}
	return json.NewDecoder(resp.Body).Decode(&d) == nil && d.PublicURL != ""
}
