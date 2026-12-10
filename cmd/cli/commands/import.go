package commands

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/importer"
	"github.com/spf13/cobra"
)

func init() {
	importCmd := &cobra.Command{
		Use:   "import",
		Short: "Take over apps another tool runs",
	}

	portainerCmd := &cobra.Command{
		Use:   "portainer",
		Short: "Import stacks and containers from Portainer",
		Long: `Reads a Portainer CE 2.x instance and shows what would become which
Docktrine environment: each Portainer environment matched to a Docktrine
server, the volumes and directories every stack and container keeps, and
what can't be imported and why. Nothing changes until you pass --apply.

Applying takes the items over without restarting them: their containers
keep running as they are, and Docktrine's next deploy replaces them under
the same compose project, with the same volumes. --redeploy deploys the
named items right away, after backing up their volumes and checking the
backup. Portainer itself is left alone.

The token is an access token from Portainer (My account → Access tokens)
of an administrator. Pass it in PORTAINER_TOKEN rather than --token, which
other users of this machine could see.`,
		Example: `  export PORTAINER_TOKEN=ptr_...
  docktrine import portainer --url https://portainer.example.com:9443
  docktrine import portainer --url https://portainer.example.com:9443 --apply --only shop,blog --rename shop=shop/prod`,
		Args: cobra.NoArgs,
		RunE: runImportPortainer,
	}
	portainerCmd.Flags().String("url", "", "Portainer's address, e.g. https://portainer.example.com:9443")
	portainerCmd.Flags().String("token", "", "Portainer access token (default: $PORTAINER_TOKEN)")
	portainerCmd.Flags().Bool("insecure", false, "Accept Portainer's self-signed TLS certificate")
	portainerCmd.Flags().Bool("apply", false, "Import the ready items (all, or those in --only)")
	portainerCmd.Flags().StringSlice("only", nil, "Import only these stacks and containers, by their Portainer names")
	portainerCmd.Flags().StringSlice("rename", nil, "Name an item's environment, as name=app/env or name=app")
	portainerCmd.Flags().StringSlice("redeploy", nil, "Back up, then redeploy these items with Docktrine right away")
	portainerCmd.Flags().StringSlice("no-hostnames", nil, "Don't route the hostnames found for these items")
	portainerCmd.Flags().Bool("skip-backup", false, "With --redeploy, don't back up first")
	portainerCmd.Flags().BoolP("yes", "y", false, "Don't ask for confirmation")
	portainerCmd.MarkFlagRequired("url")

	importCmd.AddCommand(portainerCmd)
	rootCmd.AddCommand(importCmd)
}

func runImportPortainer(cmd *cobra.Command, args []string) error {
	url, _ := cmd.Flags().GetString("url")
	token, _ := cmd.Flags().GetString("token")
	if token == "" {
		token = os.Getenv("PORTAINER_TOKEN")
	}
	if token == "" {
		return fmt.Errorf("set PORTAINER_TOKEN (or --token) to a Portainer access token")
	}
	insecure, _ := cmd.Flags().GetBool("insecure")
	apply, _ := cmd.Flags().GetBool("apply")
	only, _ := cmd.Flags().GetStringSlice("only")
	renames, _ := cmd.Flags().GetStringSlice("rename")
	redeploy, _ := cmd.Flags().GetStringSlice("redeploy")
	noHosts, _ := cmd.Flags().GetStringSlice("no-hostnames")
	skipBackup, _ := cmd.Flags().GetBool("skip-backup")
	yes, _ := cmd.Flags().GetBool("yes")

	fmt.Fprintf(os.Stderr, "Reading %s...\n", url)
	var plan importer.Plan
	if err := apiJSON("POST", "/import/portainer/analyze", importer.AnalyzeRequest{URL: url, Token: token, Insecure: insecure}, &plan); err != nil {
		return err
	}

	names := map[string]*importer.Item{}
	for _, it := range plan.Items {
		names[it.Name] = it
	}
	for _, list := range [][]string{only, redeploy, noHosts} {
		for _, n := range list {
			if names[n] == nil {
				return fmt.Errorf("%s isn't a stack or container in Portainer", n)
			}
		}
	}
	rename := map[string][2]string{}
	for _, r := range renames {
		name, target, ok := strings.Cut(r, "=")
		if !ok || names[name] == nil {
			return fmt.Errorf("--rename %q: use name=app/env, with a stack or container name from Portainer", r)
		}
		app, env, _ := strings.Cut(target, "/")
		rename[name] = [2]string{app, env}
	}

	// Renames and hostnames change what the plan shows; the server applies
	// them again for real
	printPlan(&plan, rename, noHosts)
	if !apply {
		fmt.Println("\nThis was a dry run: nothing changed. Add --apply to import the ready items.")
		return nil
	}

	sel := []importer.Selection{}
	for _, it := range plan.Items {
		if it.Status != importer.StatusReady || (len(only) > 0 && !contains(only, it.Name)) {
			continue
		}
		s := importer.Selection{Key: it.Key, Mode: importer.ModeAdopt}
		if r, ok := rename[it.Name]; ok {
			s.App, s.Environment = r[0], r[1]
		}
		if contains(redeploy, it.Name) {
			s.Mode = importer.ModeRedeploy
		}
		if contains(noHosts, it.Name) {
			s.Hostnames = []string{}
		}
		sel = append(sel, s)
	}
	for _, n := range only {
		if names[n].Status != importer.StatusReady {
			return fmt.Errorf("%s can't be imported (%s); leave it out of --only", n, names[n].Status)
		}
	}
	if len(sel) == 0 {
		return fmt.Errorf("nothing is ready to import")
	}
	if skipBackup && len(redeploy) > 0 {
		fmt.Println("\nWARNING: --skip-backup redeploys without backing up the volumes first.")
	}
	if !yes && !confirm(fmt.Sprintf("\nImport %d %s?", len(sel), map[bool]string{true: "item", false: "items"}[len(sel) == 1])) {
		return fmt.Errorf("cancelled")
	}

	var run importer.Run
	if err := apiJSON("POST", "/import/portainer/apply", importer.ApplyRequest{PlanID: plan.ID, Items: sel, SkipBackup: skipBackup}, &run); err != nil {
		return err
	}
	printed := map[string]int{}
	for {
		for _, it := range run.Items {
			for _, line := range it.Log[printed[it.Key]:] {
				fmt.Printf("%s: %s\n", it.Name, line)
			}
			printed[it.Key] = len(it.Log)
		}
		if run.Status != importer.RunRunning {
			break
		}
		time.Sleep(2 * time.Second)
		if err := apiJSON("GET", "/import/runs/"+run.ID, nil, &run); err != nil {
			return err
		}
	}

	fmt.Println()
	failed := 0
	for _, it := range run.Items {
		if it.Status == importer.ItemDone {
			fmt.Printf("  ok      %s → %s/%s\n", it.Name, it.App, it.Environment)
		} else {
			failed++
			fmt.Printf("  FAILED  %s: %s\n", it.Name, it.Message)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d items weren't imported", failed, len(run.Items))
	}
	fmt.Println("\nLeave the stacks in Portainer until you're done: deleting one there stops what Docktrine now runs. See the import guide for how to finish.")
	return nil
}

func printPlan(plan *importer.Plan, rename map[string][2]string, noHosts []string) {
	fmt.Printf("Portainer %s at %s\n\n", plan.Source.Version, plan.Source.URL)
	for _, e := range plan.Endpoints {
		if e.Server != "" {
			fmt.Printf("Environment %q (%s) is the server %s, by %s.\n", e.Name, e.Type, e.Server, e.MatchedBy)
		} else {
			fmt.Printf("Environment %q (%s) can't be imported: %s\n", e.Name, e.Type, e.Problem)
		}
		for _, n := range e.Notes {
			fmt.Printf("  %s\n", n)
		}
	}

	groups := map[string][]*importer.Item{}
	for _, it := range plan.Items {
		groups[it.Status] = append(groups[it.Status], it)
	}
	if ready := groups[importer.StatusReady]; len(ready) > 0 {
		fmt.Printf("\nReady to import:\n")
		for _, it := range ready {
			app, env := it.App, it.Environment
			if r, ok := rename[it.Name]; ok {
				app = r[0]
				if r[1] != "" {
					env = r[1]
				}
			}
			fmt.Printf("\n  %s %s → %s/%s on %s\n", it.Kind, it.Name, app, env, it.Server)
			if it.Kind == "stack" {
				fmt.Printf("    keeps the compose project %s\n", it.Project)
			}
			for _, c := range it.Containers {
				fmt.Printf("    container %s (%s), left running\n", c.Name, c.Image)
			}
			for _, v := range it.Volumes {
				if v.Anonymous {
					fmt.Printf("    anonymous volume at %s, kept by compose but not backed up\n", strings.Join(v.Targets, ", "))
				} else {
					fmt.Printf("    volume %s, kept as it is\n", v.Name)
				}
			}
			for _, b := range it.Binds {
				fmt.Printf("    directory %s at %s, kept\n", b.Source, b.Target)
			}
			hosts := []string{}
			for _, h := range it.Hostnames {
				if h.Used && !contains(noHosts, it.Name) {
					hosts = append(hosts, h.Host)
				}
			}
			if len(hosts) > 0 {
				fmt.Printf("    hostnames %s\n", strings.Join(hosts, ", "))
			}
			if len(it.SecretKeys) > 0 {
				fmt.Printf("    secrets %s\n", strings.Join(it.SecretKeys, ", "))
			}
			for _, c := range it.Changes {
				fmt.Printf("    change: %s\n", c)
			}
			for _, w := range it.Warnings {
				fmt.Printf("    note: %s\n", w)
			}
		}
	}
	if done := groups[importer.StatusImported]; len(done) > 0 {
		fmt.Printf("\nAlready imported:\n")
		for _, it := range done {
			fmt.Printf("  %s %s, as %s\n", it.Kind, it.Name, it.ImportedAs)
		}
	}
	if refused := groups[importer.StatusRefused]; len(refused) > 0 {
		sort.Slice(refused, func(i, j int) bool { return refused[i].Name < refused[j].Name })
		fmt.Printf("\nNot imported:\n")
		for _, it := range refused {
			fmt.Printf("  %s %s: %s\n", it.Kind, it.Name, strings.Join(it.Reasons, " "))
		}
	}
	for _, n := range plan.Notes {
		fmt.Printf("\n%s\n", n)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
