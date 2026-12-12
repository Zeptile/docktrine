package commands

import (
	"fmt"
	"os"
	"strings"

	"github.com/Zeptile/docktrine/internal/version"
	"github.com/spf13/cobra"
)

var (
	apiURL string
	// The server's address, without /api
	baseURL string
	apiKey  string
	rootCmd = &cobra.Command{
		Use:   "docktrine",
		Short: "Docktrine CLI - Deploy and manage apps on your Docker nodes",
		Long: `Deploy apps to your Docker nodes through a Docktrine server.

Point it at your server once:
  export DOCKTRINE_API_URL=https://docktrine.example.com
  export DOCKTRINE_API_KEY=...        # from the Account page

Then, in a repo:
  docktrine init                      # writes docktrine.yaml from what it finds
  docktrine deploy dev                # builds, pushes and deploys`,
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       version.String(),
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Name() == "help" {
				return nil
			}

			if !cmd.Flags().Changed("api-url") {
				if envURL := os.Getenv("DOCKTRINE_API_URL"); envURL != "" {
					apiURL = envURL
				}
			}

			if !cmd.Flags().Changed("api-key") {
				if envKey := os.Getenv("DOCKTRINE_API_KEY"); envKey != "" {
					apiKey = envKey
				}
			}

			baseURL = strings.TrimRight(apiURL, "/")
			if baseURL != "" {
				apiURL = baseURL + "/api"
			}

			// Both work with whatever is set: they're how a CLI that's out
			// of step with its server gets back in step
			if (noKeyNeeded[cmd.Name()] || cmd.Name() == "init") && cmd.Parent() != nil && !cmd.Parent().HasParent() {
				return nil
			}

			// lb talks to the local admin socket on the gateway, with no
			// login
			if cmd.Parent() != nil && cmd.Parent().Name() == "lb" {
				return nil
			}

			if baseURL == "" {
				return fmt.Errorf("DOCKTRINE_API_URL environment variable or --api-url flag must be set")
			}

			if apiKey == "" {
				return fmt.Errorf("DOCKTRINE_API_KEY environment variable or --api-key flag must be set")
			}

			return nil
		},
	}
	noKeyNeeded = map[string]bool{"version": true, "update": true}
)

func Execute() error {
	removeOldBinary()
	return rootCmd.Execute()
}

func init() {
	rootCmd.PersistentFlags().StringVar(&apiURL, "api-url", "", "Docktrine API URL (overrides DOCKTRINE_API_URL env var)")
	rootCmd.PersistentFlags().StringVar(&apiKey, "api-key", "", "API Key for authentication (overrides DOCKTRINE_API_KEY env var)")
}
