package commands

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

var (
	networkJSON         bool
	networkYes          bool
	networkIntermittent bool
	networkEnable       struct {
		endpoint, cidr string
		port           int
	}
)

var networkCmd = &cobra.Command{
	Use:   "network",
	Short: "The private WireGuard network",
	Long: `Docktrine's private WireGuard network: the gateway is its hub, and nodes
dial out to it, so they need no open port and can change IP or sit behind
NAT. Seeing it needs network.view; turning it on and off, network.manage.

  docktrine network                                  # status
  docktrine network enable --endpoint wg.example.com # turn it on
  docktrine network join web-1                       # move a node onto it
  docktrine network leave web-1                      # and back to its old address
  docktrine network set laptop --intermittent        # asleep, not down, when it's away
  docktrine network rotate web-1                     # a new key for the node
  docktrine network disable                          # off, once no node is on it`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error { return networkStatus() },
}

func init() {
	networkCmd.PersistentFlags().BoolVar(&networkJSON, "json", false, "Print the raw JSON")

	status := &cobra.Command{Use: "status", Short: "Show the network, its members and the gateway's agent", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return networkStatus() }}

	enable := &cobra.Command{Use: "enable", Short: "Turn the network on, with the gateway as its hub", Args: cobra.NoArgs,
		RunE: enableNetwork}
	enable.Flags().StringVar(&networkEnable.endpoint, "endpoint", "", "The gateway's public DNS name, e.g. wg.example.com (required)")
	enable.Flags().StringVar(&networkEnable.cidr, "cidr", "", "The network's private range (default 10.88.0.0/16)")
	enable.Flags().IntVar(&networkEnable.port, "port", 0, "The gateway's UDP port (default 51820)")

	disable := &cobra.Command{Use: "disable", Short: "Turn the network off; only once no node is on it", Args: cobra.NoArgs,
		RunE: disableNetwork}
	disable.Flags().BoolVarP(&networkYes, "yes", "y", false, "Don't ask")

	join := &cobra.Command{Use: "join <node>", Short: "Move a node Docktrine reaches over SSH onto the network", Args: cobra.ExactArgs(1),
		Long: `Starts docktrine-wg on the node over its current connection, gives it an
address, checks SSH and Docker over the tunnel, then points the node at its
private address. Its ingress follows: it listens on the private address too
(an SSH tunnel to it keeps working), the gateway checks it answers there,
and its apps' routes go through the network. If any check fails, everything
is undone. Its public SSH stays as it is; "docktrine network leave" moves
it back.`,
		RunE: joinNetwork}

	leave := &cobra.Command{Use: "leave <node>", Short: "Move a node back to the address it had before it joined", Args: cobra.ExactArgs(1),
		Long: `Checks SSH at the node's old address, puts its ingress and its apps' routes
back where they were, switches back to it, then removes the node's peer from the gateway and docktrine-wg from the node. A node that
joined over the network has no old address: remove it with "docktrine nodes remove".`,
		RunE: leaveNetwork}
	leave.Flags().BoolVarP(&networkYes, "yes", "y", false, "Don't ask")

	set := &cobra.Command{Use: "set <node>", Short: "Change a node's settings on the network", Args: cobra.ExactArgs(1),
		Long: `--intermittent marks a node that sleeps or shuts down (a laptop, a desktop
at home): while it's away it shows as asleep instead of stale or down, and
raises no alerts. --intermittent=false clears it. Nothing on the network
changes.`,
		RunE: setNetworkMember}
	set.Flags().BoolVar(&networkIntermittent, "intermittent", false, "Asleep, not down, while it's away")

	rotate := &cobra.Command{Use: "rotate <node>", Short: "Give a node a new WireGuard key", Args: cobra.ExactArgs(1),
		Long: `The node makes a new key and switches to it, and the gateway swaps its peer
to it: same address, same routes. With no handshake on the new key within
two minutes both go back to the old one, so the node stays reachable. A node
that's asleep, stale or down can't be reached: its rotation waits and runs
after its next handshake. To shut out a key that may be stolen at once,
remove the node instead.`,
		RunE: rotateNetworkKey}
	rotate.Flags().BoolVarP(&networkYes, "yes", "y", false, "Don't ask")

	networkCmd.AddCommand(status, enable, disable, join, leave, set, rotate)
	rootCmd.AddCommand(networkCmd)
}

type networkView struct {
	Enabled bool `json:"enabled"`
	Network *struct {
		CIDR       string `json:"cidr"`
		ListenPort int    `json:"listen_port"`
		Endpoint   string `json:"endpoint"`
		MTU        int    `json:"mtu"`
		Keepalive  int    `json:"keepalive"`
	} `json:"network"`
	Members []struct {
		Kind            string     `json:"kind"`
		Server          string     `json:"server"`
		Address         string     `json:"address"`
		Status          string     `json:"status"`
		Intermittent    bool       `json:"intermittent"`
		LastHandshakeAt *time.Time `json:"last_handshake_at"`
		Endpoint        string     `json:"endpoint"`
		RxBytes         int64      `json:"rx_bytes"`
		TxBytes         int64      `json:"tx_bytes"`
		Rotation        string     `json:"rotation"`
		RotationError   string     `json:"rotation_error"`
	} `json:"members"`
	Hub *struct {
		Container  string   `json:"container"`
		Image      string   `json:"image"`
		State      string   `json:"state"`
		Mode       string   `json:"mode"`
		ListenPort int      `json:"listen_port"`
		InSync     bool     `json:"in_sync"`
		Warnings   []string `json:"warnings"`
		Error      string   `json:"error"`
	} `json:"hub"`
	Firewall []string `json:"firewall"`
}

func networkStatus() error {
	var raw json.RawMessage
	if err := apiJSON("GET", "/network", nil, &raw); err != nil {
		return err
	}
	if networkJSON {
		fmt.Println(string(raw))
		return nil
	}
	var v networkView
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	if !v.Enabled || v.Network == nil {
		fmt.Println("The network is off. Turn it on with: docktrine network enable --endpoint <the gateway's public name>")
		return nil
	}
	n := v.Network
	fmt.Printf("Network:   %s, gateway at %s:%d/udp (MTU %d, keepalive %ds)\n", n.CIDR, n.Endpoint, n.ListenPort, n.MTU, n.Keepalive)
	if h := v.Hub; h != nil {
		state := h.State
		if h.Mode != "" {
			state += ", " + h.Mode
		}
		if h.State == "running" {
			if h.InSync {
				state += ", config applied"
			} else {
				state += ", config NOT applied yet"
			}
		}
		fmt.Printf("Hub:       %s (%s), %s\n", h.Container, h.Image, state)
		for _, w := range h.Warnings {
			fmt.Println("Warning:   " + w)
		}
		if h.Error != "" {
			fmt.Println("Error:     " + h.Error)
		}
	}
	fmt.Println()
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "MEMBER\tADDRESS\tSTATUS\tLAST HANDSHAKE\tENDPOINT\tRX / TX")
	for _, m := range v.Members {
		name := m.Kind
		if m.Server != "" {
			name = m.Server
		}
		handshake, traffic := "-", "-"
		if m.LastHandshakeAt != nil {
			handshake = time.Since(*m.LastHandshakeAt).Round(time.Second).String() + " ago"
		}
		if m.Kind != "gateway" {
			traffic = humanBytes(m.RxBytes) + " / " + humanBytes(m.TxBytes)
		} else {
			handshake = "(the hub)"
		}
		endpoint := m.Endpoint
		if endpoint == "" {
			endpoint = "-"
		}
		status := m.Status
		if m.Intermittent {
			status += " (intermittent)"
		}
		if m.Rotation != "" {
			status += " (key rotation " + m.Rotation + ")"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", name, m.Address, status, handshake, endpoint, traffic)
	}
	w.Flush()
	for _, m := range v.Members {
		if m.RotationError != "" {
			fmt.Printf("\n%s's last key rotation failed: %s\n", m.Server, m.RotationError)
		}
	}
	if len(v.Firewall) > 0 {
		fmt.Printf("\nThe gateway's firewall must let %d/udp in: %s\n", n.ListenPort, strings.Join(v.Firewall, "  or  "))
	}
	return nil
}

func enableNetwork(cmd *cobra.Command, args []string) error {
	if networkEnable.endpoint == "" {
		return fmt.Errorf("--endpoint is required: a public DNS name that points at the gateway, e.g. wg.example.com")
	}
	body := map[string]any{"endpoint": networkEnable.endpoint}
	if networkEnable.cidr != "" {
		body["cidr"] = networkEnable.cidr
	}
	if networkEnable.port != 0 {
		body["listen_port"] = networkEnable.port
	}
	var res struct {
		Network struct {
			CIDR       string `json:"cidr"`
			Endpoint   string `json:"endpoint"`
			ListenPort int    `json:"listen_port"`
		} `json:"network"`
		Warnings []string `json:"warnings"`
		Firewall []string `json:"firewall"`
	}
	if err := apiJSON("POST", "/network", body, &res); err != nil {
		return err
	}
	fmt.Printf("The network is on: %s, with the gateway as its hub (%s:%d/udp).\n",
		res.Network.CIDR, res.Network.Endpoint, res.Network.ListenPort)
	for _, w := range res.Warnings {
		fmt.Println("Warning: " + w)
	}
	fmt.Printf("\nOpen %d/udp on the gateway's firewall (Docktrine's container can't), and on your cloud provider's if it has one:\n", res.Network.ListenPort)
	for _, c := range res.Firewall {
		fmt.Println("  " + c)
	}
	return nil
}

func disableNetwork(cmd *cobra.Command, args []string) error {
	if !networkYes && !confirm("Turn the WireGuard network off? The gateway's wg0 and its firewall chains are removed") {
		return fmt.Errorf("cancelled")
	}
	if err := apiJSON("DELETE", "/network", nil, nil); err != nil {
		return err
	}
	fmt.Println("The network is off.")
	return nil
}

type movedNode struct {
	Name string `json:"name"`
	Host string `json:"host"`
}

func joinNetwork(cmd *cobra.Command, args []string) error {
	fmt.Printf("Moving %s onto the network (this takes up to a minute or two)...\n", args[0])
	var s movedNode
	if err := apiJSON("POST", "/network/members", map[string]any{"server": args[0]}, &s); err != nil {
		return err
	}
	fmt.Printf("%s is on the network: Docktrine reaches it at %s.\n", s.Name, s.Host)
	fmt.Printf("Its public SSH still works; to go back: docktrine network leave %s\n", s.Name)
	return nil
}

func leaveNetwork(cmd *cobra.Command, args []string) error {
	if !networkYes && !confirm(fmt.Sprintf("Move %s off the WireGuard network, back to its old address?", args[0])) {
		return fmt.Errorf("cancelled")
	}
	var s movedNode
	if err := apiJSON("DELETE", "/network/members/"+url.PathEscape(args[0])+"?confirm="+url.QueryEscape(args[0]), nil, &s); err != nil {
		return err
	}
	fmt.Printf("%s left the network: Docktrine reaches it at %s again.\n", s.Name, s.Host)
	return nil
}

func setNetworkMember(cmd *cobra.Command, args []string) error {
	if !cmd.Flags().Changed("intermittent") {
		return fmt.Errorf("nothing to change: give --intermittent or --intermittent=false")
	}
	var m struct {
		Server       string `json:"server"`
		Status       string `json:"status"`
		Intermittent bool   `json:"intermittent"`
	}
	if err := apiJSON("PATCH", "/network/members/"+url.PathEscape(args[0]), map[string]any{"intermittent": networkIntermittent}, &m); err != nil {
		return err
	}
	if m.Intermittent {
		fmt.Printf("%s is intermittent: asleep, not down, while it's away (now %s).\n", m.Server, m.Status)
	} else {
		fmt.Printf("%s isn't intermittent any more: stale, then down, when it goes quiet (now %s).\n", m.Server, m.Status)
	}
	return nil
}

func rotateNetworkKey(cmd *cobra.Command, args []string) error {
	node := args[0]
	if !networkYes && !confirm(fmt.Sprintf("Give %s a new WireGuard key?", node)) {
		return fmt.Errorf("cancelled")
	}
	fmt.Printf("Rotating %s's key (this takes up to two minutes when the node is up)...\n", node)
	var m struct {
		Status   string `json:"status"`
		Rotation string `json:"rotation"`
	}
	if err := apiJSON("POST", "/network/members/"+url.PathEscape(node)+"/rotate?confirm="+url.QueryEscape(node), nil, &m); err != nil {
		return err
	}
	if m.Rotation == "pending" {
		fmt.Printf("%s is %s, so its agent can't be reached: the rotation runs after its next handshake.\n", node, m.Status)
		fmt.Println("docktrine network shows when it's done.")
		return nil
	}
	fmt.Printf("%s has a new key, and the gateway shook hands with it. Its old key no longer works.\n", node)
	return nil
}
