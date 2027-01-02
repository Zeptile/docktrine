package commands

import (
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

Log in to your server once:
  docktrine login https://docktrine.example.com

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

			// lb talks to the local admin socket on the gateway, with no
			// login
			if cmd.Parent() != nil && cmd.Parent().Name() == "lb" {
				return nil
			}
			name := topLevelName(cmd)
			// These change the saved logins, and settle the server
			// themselves
			if managesLogins[name] || completes[name] {
				return nil
			}

			err := resolveConnection(cmd.Flags().Changed("api-url"), cmd.Flags().Changed("api-key"))

			// These work with whatever is set. version and update are how
			// a CLI that's out of step with its server gets back in step
			if noKeyNeeded[name] {
				if baseURL != "" {
					return nil
				}
				return err
			}
			if err != nil {
				return err
			}
			return requireConnection()
		},
	}
	noKeyNeeded   = map[string]bool{"version": true, "update": true, "init": true}
	managesLogins = map[string]bool{"login": true, "logout": true, "servers": true}
	// Cobra's: the shell's script, and what the script runs on Tab. They ask
	// the server nothing
	completes = map[string]bool{"completion": true, cobra.ShellCompRequestCmd: true, cobra.ShellCompNoDescRequestCmd: true}
)

// topLevelName is the command right under docktrine that cmd belongs to.
func topLevelName(cmd *cobra.Command) string {
	for cmd.HasParent() && cmd.Parent().HasParent() {
		cmd = cmd.Parent()
	}
	return cmd.Name()
}

func Execute() error {
	removeOldBinary()
	return rootCmd.Execute()
}

func init() {
	rootCmd.PersistentFlags().StringVar(&apiURL, "api-url", "", "Docktrine server to use, instead of DOCKTRINE_API_URL or the saved login")
	rootCmd.PersistentFlags().StringVar(&apiKey, "api-key", "", "API key to use, instead of DOCKTRINE_API_KEY or the saved login")
}
