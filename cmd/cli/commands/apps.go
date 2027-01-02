package commands

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/spf13/cobra"
)

type appSummary struct {
	Environment       database.Environment `json:"environment"`
	LatestDeployment  *database.Deployment `json:"latest_deployment"`
	CurrentDeployment *database.Deployment `json:"current_deployment"`
}

func init() {
	rootCmd.PersistentFlags().StringVar(&manifestFile, "file", manifest.FileName, "Path to the app manifest")

	deployCmd := &cobra.Command{
		Use:   "deploy <environment>",
		Short: "Build, push and deploy an environment from " + manifest.FileName,
		Long: `Builds the image (when the manifest has a build section), pushes it to
Docktrine's built-in registry (or DOCKTRINE_REGISTRY, if the server sets
one), and deploys it to the environment's node. Docker is logged in to the
built-in registry the first time.

Use "preview" as the environment to deploy the current branch as a preview,
if the manifest defines one.`,
		Args: cobra.ExactArgs(1),
		RunE: runDeploy,
	}
	deployCmd.Flags().String("tag", "", "Image tag (default: git commit, with -dirty for uncommitted changes)")
	deployCmd.Flags().String("branch", "", "Branch for preview deployments (default: current git branch)")
	deployCmd.Flags().Bool("no-build", false, "Skip building and pushing; deploy an already pushed tag")
	deployCmd.Flags().Bool("detach", false, "Don't wait for the deployment to finish")

	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Show deployed environments",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var apps []appSummary
			if err := apiJSON("GET", "/apps", nil, &apps); err != nil {
				return err
			}

			filter, _ := cmd.Flags().GetString("app")
			all, _ := cmd.Flags().GetBool("all")
			if filter == "" && !all {
				if m, err := manifest.Load(manifestFile); err == nil {
					filter = m.App
				}
			}

			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "APP\tENVIRONMENT\tNODE\tREPLICAS\tSTATUS\tRUNNING\tDEPLOYED")
			for _, a := range apps {
				if filter != "" && a.Environment.App != filter {
					continue
				}
				status, deployed, running := "-", "-", "-"
				if a.LatestDeployment != nil {
					status = a.LatestDeployment.Status
				}
				replicas := replicaCount(&a.Environment)
				if a.Environment.Quarantine != "" {
					status = "quarantine"
				}
				if a.Environment.Quarantined() {
					replicas = "-"
				}
				if a.CurrentDeployment != nil {
					running = fmt.Sprintf("#%d %s", a.CurrentDeployment.ID, a.CurrentDeployment.Image)
					deployed = ago(a.CurrentDeployment.CreatedAt)
				}
				name := a.Environment.Name
				if a.Environment.ExpiresAt != nil {
					name += fmt.Sprintf(" (expires in %s)", time.Until(*a.Environment.ExpiresAt).Round(time.Minute))
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
					a.Environment.App, name, a.Environment.Server, replicas, status, running, deployed)
				// Each replica of a replicated environment on a line of its own
				if len(a.Environment.ReplicaList) > 1 || a.Environment.Replicated() {
					for _, r := range a.Environment.ReplicaList {
						version := "-"
						if r.DeploymentID != nil {
							version = fmt.Sprintf("#%d", *r.DeploymentID)
						}
						state, health := replicaState(&r)
						if a.Environment.Quarantined() {
							// What was last seen of it is from before
							state, health = "quarantine", "-"
						}
						fmt.Fprintf(w, "\t  replica %d\t%s\t%s\t%s\t%s\t%s\n",
							r.Ordinal, r.Server, state, health, version, ago(r.UpdatedAt))
					}
				}
			}
			if err := w.Flush(); err != nil {
				return err
			}
			// Its links to private services, both ways; an older server has none
			q := url.Values{}
			if filter != "" {
				q.Set("app", filter)
			}
			var view linksView
			if apiJSON("GET", "/links?"+q.Encode(), nil, &view) == nil && len(view.Links) > 0 {
				fmt.Println()
				return printLinks(os.Stdout, view.Links)
			}
			return nil
		},
	}
	statusCmd.Flags().String("app", "", "Only show this app (default: from "+manifest.FileName+")")
	statusCmd.Flags().Bool("all", false, "Show every app, even inside a repo")

	historyCmd := &cobra.Command{
		Use:   "history <environment>",
		Short: "Show the deployment history of an environment",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, env, err := targetEnvironment(cmd, args[0])
			if err != nil {
				return err
			}
			var detail struct {
				Environment database.Environment  `json:"environment"`
				Deployments []database.Deployment `json:"deployments"`
				Hostnames   []string              `json:"hostnames"`
				Containers  []struct {
					Name   string `json:"name"`
					State  string `json:"state"`
					Status string `json:"status"`
				} `json:"containers"`
				ContainersError string `json:"containers_error"`
			}
			if err := apiJSON("GET", envPath(app, env), nil, &detail); err != nil {
				return err
			}

			fmt.Printf("%s/%s on %s\n", app, env, detail.Environment.Server)
			if len(detail.Hostnames) > 0 {
				fmt.Printf("Hostnames: %s\n", strings.Join(detail.Hostnames, ", "))
			}
			if detail.ContainersError != "" {
				fmt.Printf("Containers: unavailable (%s)\n", detail.ContainersError)
			}
			for _, c := range detail.Containers {
				fmt.Printf("Container: %s  %s (%s)\n", c.Name, c.State, c.Status)
			}
			fmt.Println()

			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tSTATUS\tIMAGE\tBY\tWHEN\tMESSAGE")
			for _, d := range detail.Deployments {
				marker := ""
				if detail.Environment.CurrentDeploymentID != nil && *detail.Environment.CurrentDeploymentID == d.ID {
					marker = " *"
				}
				fmt.Fprintf(w, "#%d%s\t%s\t%s\t%s\t%s\t%s\n",
					d.ID, marker, d.Status, d.Image, d.CreatedBy, ago(d.CreatedAt), d.Message)
			}
			return w.Flush()
		},
	}
	addAppFlags(historyCmd)

	logsCmd := &cobra.Command{
		Use:   "logs <environment>",
		Short: "Show the logs of an environment",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, env, err := targetEnvironment(cmd, args[0])
			if err != nil {
				return err
			}
			return printLogs(cmd, envPath(app, env))
		},
	}
	addAppFlags(logsCmd)
	addLogFlags(logsCmd)

	rollbackCmd := &cobra.Command{
		Use:   "rollback <environment>",
		Short: "Redeploy the previous successful deployment",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, env, err := targetEnvironment(cmd, args[0])
			if err != nil {
				return err
			}
			to, _ := cmd.Flags().GetInt64("to")

			var dep database.Deployment
			if err := apiJSON("POST", envPath(app, env)+"/rollback", map[string]int64{"deployment_id": to}, &dep); err != nil {
				return err
			}
			fmt.Printf("Rolling back %s/%s to %s (deployment #%d)\n", app, env, dep.Image, dep.ID)
			return followDeployment(dep.ID)
		},
	}
	addAppFlags(rollbackCmd)
	rollbackCmd.Flags().Int64("to", 0, "Deployment ID to roll back to (default: the previous successful one)")

	scaleCmd := &cobra.Command{
		Use:   "scale <environment> <replicas>",
		Short: "Run an environment as several replicas, one per node",
		Long: `Redeploys the environment's current deployment with this many
replicas, one per node, replaced one at a time behind the gateway's health
checks. --nodes pins replicas to nodes; the others go to the least loaded
nodes on the WireGuard network (matching placement.labels). Scaling down
drains and stops the highest replicas. --dry-run only shows where they'd go.
A replica whose node is lost gets a substitute on another node.

The environment must keep no data (no volumes, no backup) and, with
hostnames, have a healthcheck path; set replicas: in docktrine.yaml to keep
it on the next deploy.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, env, err := targetEnvironment(cmd, args[0])
			if err != nil {
				return err
			}
			n, err := strconv.Atoi(args[1])
			if err != nil || n < 1 {
				return fmt.Errorf("replicas: %q isn't a number from 1", args[1])
			}
			body := map[string]any{"replicas": n}
			if nodes, _ := cmd.Flags().GetStringSlice("nodes"); cmd.Flags().Changed("nodes") {
				body["nodes"] = nodes
			}
			dryRun, _ := cmd.Flags().GetBool("dry-run")
			path := envPath(app, env) + "/scale"
			if dryRun {
				path += "?dry_run=true"
			}
			var res struct {
				Schedule struct {
					Replicas []struct {
						Ordinal int    `json:"ordinal"`
						Server  string `json:"server"`
						Pinned  bool   `json:"pinned"`
						Extra   bool   `json:"extra"`
						New     bool   `json:"new"`
					} `json:"replicas"`
					Remove []struct {
						Ordinal int    `json:"ordinal"`
						Server  string `json:"server"`
					} `json:"remove"`
					Lost []struct {
						Ordinal int    `json:"ordinal"`
						Server  string `json:"server"`
					} `json:"lost"`
					Waiting []struct {
						Ordinal int    `json:"ordinal"`
						Server  string `json:"server"`
					} `json:"waiting"`
				} `json:"schedule"`
				Deployment *database.Deployment `json:"deployment"`
			}
			if err := apiJSON("POST", path, body, &res); err != nil {
				return err
			}
			for _, r := range res.Schedule.Replicas {
				note := "keeps running"
				if r.New {
					note = "starts"
				}
				if r.Pinned {
					note += " (pinned)"
				}
				if r.Extra {
					note += " (extra, on an intermittent node)"
				}
				fmt.Printf("  replica %d on %s: %s\n", r.Ordinal, r.Server, note)
			}
			for _, r := range res.Schedule.Remove {
				fmt.Printf("  replica %d on %s: drains and stops\n", r.Ordinal, r.Server)
			}
			for _, r := range res.Schedule.Lost {
				fmt.Printf("  replica %d on %s: its node is away; removed once it's back\n", r.Ordinal, r.Server)
			}
			for _, r := range res.Schedule.Waiting {
				fmt.Printf("  replica %d on %s: its node is away; updated once it's back\n", r.Ordinal, r.Server)
			}
			if dryRun || res.Deployment == nil {
				fmt.Println("Dry run: nothing changed.")
				return nil
			}
			fmt.Printf("Scaling %s/%s to %d (deployment #%d)\n", app, env, n, res.Deployment.ID)
			return followDeployment(res.Deployment.ID)
		},
	}
	addAppFlags(scaleCmd)
	scaleCmd.Flags().StringSlice("nodes", nil, "Pin replicas to these nodes (comma separated); the rest are scheduled")
	scaleCmd.Flags().Bool("dry-run", false, "Only show where the replicas would go")

	restartCmd := &cobra.Command{
		Use:   "restart <environment>",
		Short: "Restart an environment's containers, without redeploying",
		Long:  "Restarts every container of the environment as it is. Each is out of the\ningress for a few seconds, until its health check passes again.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, env, err := targetEnvironment(cmd, args[0])
			if err != nil {
				return err
			}
			var detail struct {
				Environment database.Environment `json:"environment"`
				Containers  []struct {
					Name string `json:"name"`
				} `json:"containers"`
				ContainersError string `json:"containers_error"`
			}
			if err := apiJSON("GET", envPath(app, env), nil, &detail); err != nil {
				return err
			}
			if detail.ContainersError != "" {
				return fmt.Errorf("can't reach %s: %s", detail.Environment.Server, detail.ContainersError)
			}
			if len(detail.Containers) == 0 {
				return fmt.Errorf("%s/%s has no containers; deploy it first", app, env)
			}
			for _, c := range detail.Containers {
				fmt.Printf("Restarting %s\n", c.Name)
				path := "/containers/restart/" + url.PathEscape(c.Name) + "?server=" + url.QueryEscape(detail.Environment.Server)
				if err := apiJSON("POST", path, nil, nil); err != nil {
					return fmt.Errorf("%s: %w", c.Name, err)
				}
			}
			return nil
		},
	}
	addAppFlags(restartCmd)

	destroyCmd := &cobra.Command{
		Use:   "destroy <environment>",
		Short: "Remove an environment's containers and hostnames",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, env, err := targetEnvironment(cmd, args[0])
			if err != nil {
				return err
			}
			purge, _ := cmd.Flags().GetBool("purge")
			yes, _ := cmd.Flags().GetBool("yes")

			what := "containers and hostnames"
			if purge {
				what += " AND VOLUMES (data will be lost)"
			}
			if !yes && !confirm(fmt.Sprintf("Destroy %s/%s: remove its %s?", app, env, what)) {
				return fmt.Errorf("aborted")
			}

			var result struct {
				Message string   `json:"message"`
				Server  string   `json:"server"`
				Removed []string `json:"removed_volumes"`
				Kept    []string `json:"kept_volumes"`
				Command string   `json:"remove_kept_command"`
			}
			quarantined, _ := cmd.Flags().GetBool("quarantined")
			if err := apiJSON("DELETE", fmt.Sprintf("%s?purge=%t&quarantined=%t", envPath(app, env), purge, quarantined), nil, &result); err != nil {
				return err
			}
			if len(result.Kept) == 0 {
				fmt.Println(result.Message)
				if len(result.Removed) > 0 {
					fmt.Printf("Deleted volumes: %s\n", strings.Join(result.Removed, ", "))
				}
				return nil
			}
			// Older servers put it all in the message; this one says it plainly
			fmt.Printf("%s/%s destroyed.\n", app, env)
			if len(result.Removed) > 0 {
				fmt.Printf("Deleted volumes: %s\n", strings.Join(result.Removed, ", "))
			}
			fmt.Printf("\nKept, because %s/%s took them over from an import (purging never deletes those):\n", app, env)
			for _, v := range result.Kept {
				fmt.Printf("  %s\n", v)
			}
			server := result.Server
			if server == "" {
				server = "the environment's node"
			}
			fmt.Printf("\nTo delete them for good, run on %s:\n  %s\n", server, result.Command)
			return nil
		},
	}
	addAppFlags(destroyCmd)
	destroyCmd.Flags().Bool("purge", false, "Also delete the environment's volumes")
	destroyCmd.Flags().Bool("quarantined", false, "Also when it's in quarantine, with what was kept to look at")
	destroyCmd.Flags().BoolP("yes", "y", false, "Don't ask for confirmation")

	rootCmd.AddCommand(initCmd(), deployCmd, statusCmd, historyCmd, logsCmd, rollbackCmd, scaleCmd, restartCmd, destroyCmd)
}

func runDeploy(cmd *cobra.Command, args []string) error {
	m, err := manifest.Load(manifestFile)
	if err != nil {
		return err
	}
	// Paths in the manifest (build context, compose file) are relative to it.
	if dir := filepath.Dir(manifestFile); dir != "." {
		if err := os.Chdir(dir); err != nil {
			return err
		}
	}

	envName := args[0]
	branch, _ := cmd.Flags().GetString("branch")
	if envName == manifest.PreviewEnvironment && branch == "" {
		if branch, err = gitOutput("rev-parse", "--abbrev-ref", "HEAD"); err != nil {
			return fmt.Errorf("pass --branch: %w", err)
		}
	}

	env, ok := m.Environments[envName]
	if !ok {
		return fmt.Errorf("environment %q is not defined in %s (it has: %s)", envName, manifest.FileName, strings.Join(m.EnvironmentNames(), ", "))
	}
	noBuild, _ := cmd.Flags().GetBool("no-build")
	tag, _ := cmd.Flags().GetString("tag")

	image := m.Image
	var compose []byte
	if m.Build != nil || m.Compose != "" {
		cfg, err := getRegistryConfig()
		if err != nil {
			return err
		}
		platform := ""
		if m.Build != nil && m.Build.Platform != "" {
			platform = m.Build.Platform
		} else if !noBuild {
			platform = nodePlatform(env.Node)
		}

		if m.Compose != "" {
			if compose, err = buildComposeServices(m, cfg, tag, platform, !noBuild); err != nil {
				return err
			}
		} else {
			if cfg.Registry == "" {
				return fmt.Errorf("the Docktrine server has nowhere to push images: its built-in registry is off and DOCKTRINE_REGISTRY isn't set")
			}
			if tag == "" {
				if tag, err = gitTag(); err != nil {
					return err
				}
			}
			image = fmt.Sprintf("%s/%s:%s", cfg.Registry, m.App, tag)
			if !noBuild {
				if cfg.Builtin {
					if err := ensureDockerLogin(cfg.Registry); err != nil {
						return err
					}
				}
				job := buildJob{Context: m.Build.Context, File: m.Build.Dockerfile, Platform: platform, Image: image, Args: m.Build.Args}
				if job.Context == "" {
					job.Context = "."
				}
				if job.File == "" {
					job.File = "Dockerfile"
				}
				if err := buildAndPush(job, cfg, emulationHint(platform)); err != nil {
					return err
				}
			}
		}
	}

	spec, err := m.Resolve(envName, branch, image)
	if err != nil {
		return err
	}
	if compose != nil {
		spec.Compose = string(compose)
	}

	var dep database.Deployment
	if err := apiJSON("POST", "/deployments", spec, &dep); err != nil {
		return err
	}
	fmt.Printf("Deployment #%d of %s/%s started\n", dep.ID, spec.App, spec.Environment)
	if spec.Security != nil && (dep.Spec == nil || dep.Spec.Security == nil) {
		fmt.Fprintln(os.Stderr, "Warning: this server is older than security profiles and ignores security:. Update Docktrine to have it applied.")
	}
	if spec.Resources != nil && (dep.Spec == nil || dep.Spec.Resources == nil) {
		fmt.Fprintln(os.Stderr, "Warning: this server is older than resources: and ignores it. Update Docktrine to have it applied.")
	}
	if len(spec.HostPorts) > 0 && (dep.Spec == nil || len(dep.Spec.HostPorts) == 0) {
		fmt.Fprintln(os.Stderr, "Warning: this server is older than host_ports: and ignores it. Update Docktrine to have it applied.")
	}

	if detach, _ := cmd.Flags().GetBool("detach"); detach {
		return nil
	}
	if err := followDeployment(dep.ID); err != nil {
		return err
	}
	for _, host := range spec.Hostnames {
		fmt.Printf("  https://%s\n", host)
	}
	return nil
}

// replicaCount is running/wanted, or "1" for an environment that never
// had more.
func replicaCount(e *database.Environment) string {
	if e.Replicas <= 1 && len(e.ReplicaList) <= 1 {
		return "1"
	}
	running, extra := 0, 0
	for _, r := range e.ReplicaList {
		if r.State != database.ReplicaRunning || r.LostAt != nil || r.NodeStatus == wgnet.StatusAsleep {
			continue
		}
		if r.Extra {
			extra++
		} else {
			running++
		}
	}
	out := fmt.Sprintf("%d/%d", running, e.Replicas)
	if extra > 0 {
		out += fmt.Sprintf(" +%d", extra)
	}
	return out
}

// replicaState is a replica's state and health as status shows them: a
// node that's lost or asleep says more than what last ran there.
func replicaState(r *database.Replica) (string, string) {
	state, health := r.State, r.Health
	switch {
	case r.State == database.ReplicaLost:
		state, health = "replaced", "-"
	case r.LostAt != nil:
		state, health = "node lost", "-"
	case r.NodeStatus == wgnet.StatusAsleep:
		state, health = "asleep", "-"
	}
	if r.Extra {
		state += " (extra)"
	}
	return state, health
}

func gitTag() (string, error) {
	sha, err := gitOutput("rev-parse", "--short=12", "HEAD")
	if err != nil {
		return "", fmt.Errorf("can't derive an image tag from git, pass --tag: %w", err)
	}
	if dirty, _ := gitOutput("status", "--porcelain"); dirty != "" {
		sha += "-dirty-" + time.Now().UTC().Format("20060102150405")
	}
	return sha, nil
}

func addLogFlags(cmd *cobra.Command) {
	cmd.Flags().BoolP("follow", "f", false, "Keep streaming new log lines")
	cmd.Flags().Int("tail", 200, "Number of lines to show from the end of the logs")
	cmd.Flags().String("since", "", "Only lines from this time on: 2026-12-18T10:00:00Z, \"2026-12-18 10:00\" (local) or a duration ago, like 1h or 7d")
	cmd.Flags().String("until", "", "Only lines before this time, as --since")
}

// printLogs prints the logs of what is at path, as addLogFlags' flags say.
// printLogs streams the logs at path, with more parameters for its query.
func printLogs(cmd *cobra.Command, path string, more ...string) error {
	follow, _ := cmd.Flags().GetBool("follow")
	tail, _ := cmd.Flags().GetInt("tail")

	path = fmt.Sprintf("%s%s/logs?tail=%d&follow=%t", apiURL, path, tail, follow)
	for _, m := range more {
		path += "&" + m
	}
	for _, name := range []string{"since", "until"} {
		v, _ := cmd.Flags().GetString(name)
		if v == "" {
			continue
		}
		t, err := parseTimeFlag(name, v)
		if err != nil {
			return err
		}
		path += "&" + name + "=" + url.QueryEscape(t.UTC().Format(time.RFC3339))
	}
	resp, err := makeRequest("GET", path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := handleError(resp); err != nil {
		return err
	}
	_, err = io.Copy(os.Stdout, resp.Body)
	return err
}

// followDeployment prints new deployment log lines until it finishes, and
// fails if the deployment failed, so scripts and CI can rely on the exit code.
func followDeployment(id int64) error {
	printed := 0
	for {
		var dep database.Deployment
		if err := apiJSON("GET", fmt.Sprintf("/deployments/%d", id), nil, &dep); err != nil {
			return err
		}
		if len(dep.Log) > printed {
			fmt.Print(dep.Log[printed:])
			printed = len(dep.Log)
		}

		switch dep.Status {
		case database.DeploymentSucceeded:
			if dep.Message != "" {
				fmt.Printf("Note: %s\n", dep.Message)
			}
			return nil
		case database.DeploymentFailed:
			// A long reason, such as a deploy hold's, was just printed
			if strings.Contains(dep.Message, "\n") && strings.Contains(dep.Log, dep.Message) {
				return fmt.Errorf("deployment #%d failed (above)", id)
			}
			return fmt.Errorf("deployment #%d failed: %s", id, dep.Message)
		}
		time.Sleep(time.Second)
	}
}

func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}
