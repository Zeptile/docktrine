package commands

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"

	"github.com/spf13/cobra"
)

var (
	listCmd    *cobra.Command
	startCmd   *cobra.Command
	stopCmd    *cobra.Command
	restartCmd *cobra.Command
)

func handleError(resp *http.Response) error {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errorResponse map[string]interface{}
		if err := json.NewDecoder(resp.Body).Decode(&errorResponse); err != nil {
			return fmt.Errorf("HTTP %d: %v", resp.StatusCode, err)
		}
		return fmt.Errorf("%v", errorResponse["error"])
	}
	return nil
}

func makeRequest(method, url string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return nil, err
	}
	
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-API-Key", apiKey)
	req.Header.Set("User-Agent", userAgent())

	if err := checkBeforeWrite(method); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		exit(1)
		return nil, err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if err := checkServerVersion(resp); err != nil {
		// Commands handle errors their own way, some by carrying on:
		// a CLI too old for the server stops here
		resp.Body.Close()
		fmt.Fprintln(os.Stderr, "Error:", err)
		exit(1)
		return nil, err
	}
	return resp, nil
}

func init() {	
	containersCmd := &cobra.Command{
		Use:   "containers",
		Short: "Manage Docker containers",
	}

	listCmd = &cobra.Command{
		Use:   "list",
		Short: "List all containers",
		Run: func(cmd *cobra.Command, args []string) {
			uri := fmt.Sprintf("%s/containers", apiURL)
			if server != "" {
				uri += fmt.Sprintf("?server=%s", url.QueryEscape(server))
			}
			
			resp, err := makeRequest("GET", uri, nil)
			if err != nil {
				fmt.Printf("Error: %v\n", err)
				return
			}
			defer resp.Body.Close()

			if err := handleError(resp); err != nil {
				fmt.Printf("Error: %v\n", err)
				return
			}

			var containers []map[string]interface{}
			if err := json.NewDecoder(resp.Body).Decode(&containers); err != nil {
				fmt.Printf("Error: %v\n", err)
				return
			}

			for _, container := range containers {
				fmt.Printf("ID: %s\nName: %s\nStatus: %s\n", 
					container["id"], 
					container["name"], 
					container["status"])
				
				if ports, ok := container["ports"].([]interface{}); ok && len(ports) > 0 {
					fmt.Println("Ports:")
					for _, p := range ports {
						if port, ok := p.(map[string]interface{}); ok {
							ip := port["IP"]
							if ip == nil || ip == "" {
								ip = "0.0.0.0"
							}
							
							if publicPort, exists := port["PublicPort"]; exists && publicPort != 0 {
								fmt.Printf("  %v:%v → %v/%s\n",
									ip,
									publicPort,
									port["PrivatePort"],
									port["Type"])
							} else {
								fmt.Printf("  %v/%s\n",
									port["PrivatePort"],
									port["Type"])
							}
						}
					}
				}
				fmt.Println()
			}
		},
	}

	startCmd = &cobra.Command{
		Use:   "start [container-id]",
		Short: "Start a container",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			uri := fmt.Sprintf("%s/containers/start/%s", apiURL, args[0])
			if server != "" {
				uri += fmt.Sprintf("?server=%s", url.QueryEscape(server))
			}
			
			resp, err := makeRequest("POST", uri, nil)
			if err != nil {
				fmt.Printf("Error: %v\n", err)
				return
			}
			defer resp.Body.Close()
			
			if err := handleError(resp); err != nil {
				fmt.Printf("Error: %v\n", err)
				return
			}
			
			fmt.Printf("Container %s started\n", args[0])
		},
	}

	stopCmd = &cobra.Command{
		Use:   "stop [container-id]",
		Short: "Stop a container",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			uri := fmt.Sprintf("%s/containers/stop/%s", apiURL, args[0])
			if server != "" {
				uri += fmt.Sprintf("?server=%s", url.QueryEscape(server))
			}
			
			resp, err := makeRequest("POST", uri, nil)
			if err != nil {
				fmt.Printf("Error: %v\n", err)
				return
			}
			defer resp.Body.Close()

			if err := handleError(resp); err != nil {
				fmt.Printf("Error: %v\n", err)
				return
			}

			fmt.Printf("Container %s stopped\n", args[0])
		},
	}

	restartCmd = &cobra.Command{
		Use:   "restart [container-id]",
		Short: "Restart a container",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			uri := fmt.Sprintf("%s/containers/restart/%s", apiURL, args[0])
			params := url.Values{}

			if server != "" {
				params.Add("server", server)
			}

			if pullLatest, _ := cmd.Flags().GetBool("pull-latest"); pullLatest {
				params.Add("pull_latest", "true")
			}

			if len(params) > 0 {
				uri += "?" + params.Encode()
			}
			
			resp, err := makeRequest("POST", uri, nil)
			if err != nil {
				fmt.Printf("Error: %v\n", err)
				return
			}
			defer resp.Body.Close()

			if err := handleError(resp); err != nil {
				fmt.Printf("Error: %v\n", err)
				return
			}

			fmt.Printf("Container %s restarted\n", args[0])
		},
	}

	restartCmd.Flags().Bool("pull-latest", false, "Pull latest image before restart")

	containersCmd.AddCommand(listCmd, startCmd, stopCmd, restartCmd)
	rootCmd.AddCommand(containersCmd)
} 