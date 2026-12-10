package commands

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

type registryConfig struct {
	// Where `docktrine deploy` pushes: the external registry, or the
	// built-in one's host
	Registry string `json:"registry"`
	Builtin  bool   `json:"registry_builtin"`
	// The built-in registry's host, even when an external one is set
	BuiltinHost string `json:"builtin_registry"`
}

func getRegistryConfig() (*registryConfig, error) {
	var cfg registryConfig
	if err := apiJSON("GET", "/config", nil, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// builtinHost is the built-in registry's host, or an error saying it's off.
func builtinHost() (string, error) {
	cfg, err := getRegistryConfig()
	if err != nil {
		return "", err
	}
	if cfg.BuiltinHost == "" {
		return "", fmt.Errorf("the Docktrine server's built-in registry is turned off (DOCKTRINE_BUILTIN_REGISTRY=false)")
	}
	return cfg.BuiltinHost, nil
}

type registryRepo struct {
	Name     string     `json:"name"`
	Tags     int        `json:"tags"`
	Size     int64      `json:"size"`
	PushedAt *time.Time `json:"pushed_at"`
	PushedBy string     `json:"pushed_by"`
}

type registryTag struct {
	Repo      string    `json:"repo"`
	Tag       string    `json:"tag"`
	Digest    string    `json:"digest"`
	Image     string    `json:"image"`
	Size      int64     `json:"size"`
	Platforms []string  `json:"platforms"`
	PushedAt  time.Time `json:"pushed_at"`
	PushedBy  string    `json:"pushed_by"`
	UsedBy    []string  `json:"used_by"`
}

func init() {
	registryCmd := &cobra.Command{
		Use:   "registry",
		Short: "Push to and manage Docktrine's built-in image registry",
		Long: `Docktrine has its own image registry at its address, behind the same
certificate: images are named <docktrine host>/<name>:<tag>. This command
logs Docker in to it with your API key if it isn't already, so docker push
and pull work as with any registry. "docktrine deploy" pushes there by itself.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var info struct {
				Host     string `json:"host"`
				External string `json:"external"`
				Usage    *struct {
					Bytes  int64 `json:"bytes"`
					Unused int64 `json:"unused"`
				} `json:"usage"`
				Repositories int `json:"repositories"`
				Tags         int `json:"tags"`
			}
			if err := apiJSON("GET", "/registry", nil, &info); err != nil {
				return err
			}
			if info.Host == "" {
				return fmt.Errorf("the Docktrine server's built-in registry is turned off")
			}
			fmt.Printf("Registry: %s\n", info.Host)
			if info.Usage != nil {
				fmt.Printf("Images:   %d tags in %d repositories, %s stored", info.Tags, info.Repositories, humanBytes(info.Usage.Bytes))
				if info.Usage.Unused > 0 {
					fmt.Printf(" (%s unused; free it on the Registry page)", humanBytes(info.Usage.Unused))
				}
				fmt.Println()
			}
			if info.External != "" {
				fmt.Printf("Note: deploys push to %s (DOCKTRINE_REGISTRY), not here.\n", info.External)
			}
			if info.External == "" {
				if err := ensureDockerLogin(info.Host); err != nil {
					return err
				}
			}
			fmt.Printf("\nTo push an image:\n  docker tag myimage %s/myimage:1.0\n  docker push %s/myimage:1.0\n", info.Host, info.Host)
			return nil
		},
	}

	lsCmd := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List repositories in the built-in registry",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var repos []registryRepo
			if err := apiJSON("GET", "/registry/repos", nil, &repos); err != nil {
				return err
			}
			if len(repos) == 0 {
				fmt.Println("No images yet. Push one with `docktrine deploy`, or see `docktrine registry`.")
				return nil
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "REPOSITORY\tTAGS\tSIZE\tLAST PUSH")
			for _, r := range repos {
				last := "-"
				if r.PushedAt != nil {
					last = ago(*r.PushedAt) + " by " + r.PushedBy
				}
				fmt.Fprintf(w, "%s\t%d\t%s\t%s\n", r.Name, r.Tags, humanBytes(r.Size), last)
			}
			return w.Flush()
		},
	}

	tagsCmd := &cobra.Command{
		Use:   "tags <repository>",
		Short: "List the tags of a repository",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var tags []registryTag
			if err := apiJSON("GET", "/registry/tags?repo="+url.QueryEscape(args[0]), nil, &tags); err != nil {
				return err
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "TAG\tDIGEST\tSIZE\tPLATFORMS\tPUSHED\tUSED BY")
			for _, t := range tags {
				used := strings.Join(t.UsedBy, ", ")
				if used == "" {
					used = "-"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s by %s\t%s\n", t.Tag, shortDigest(t.Digest), humanBytes(t.Size),
					strings.Join(t.Platforms, ", "), ago(t.PushedAt), t.PushedBy, used)
			}
			return w.Flush()
		},
	}

	rmCmd := &cobra.Command{
		Use:   "rm <repository>:<tag>",
		Short: "Delete a tag from the built-in registry",
		Long: `Deletes the tag. The space its image takes is freed by
"docktrine registry gc" once no other tag refers to it.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			repo, tag, ok := strings.Cut(args[0], ":")
			if !ok || repo == "" || tag == "" {
				return fmt.Errorf("name the tag as <repository>:<tag>, like shop:1.0")
			}
			var tags []registryTag
			if err := apiJSON("GET", "/registry/tags?repo="+url.QueryEscape(repo), nil, &tags); err != nil {
				return err
			}
			prompt := fmt.Sprintf("Delete %s:%s?", repo, tag)
			for _, t := range tags {
				if t.Tag == tag && len(t.UsedBy) > 0 {
					prompt = fmt.Sprintf("%s:%s is running in %s. Delete it anyway? Those environments keep running, but can't be redeployed from it.",
						repo, tag, strings.Join(t.UsedBy, ", "))
				}
			}
			if yes, _ := cmd.Flags().GetBool("yes"); !yes && !confirm(prompt) {
				return fmt.Errorf("aborted")
			}
			var result struct {
				Message string `json:"message"`
			}
			q := url.Values{"repo": {repo}, "tag": {tag}}
			if err := apiJSON("DELETE", "/registry/tags?"+q.Encode(), nil, &result); err != nil {
				return err
			}
			fmt.Println(result.Message + ". Free its space with `docktrine registry gc`.")
			return nil
		},
	}
	rmCmd.Flags().BoolP("yes", "y", false, "Don't ask for confirmation")

	registryCmd.AddCommand(lsCmd, tagsCmd, rmCmd)
	rootCmd.AddCommand(registryCmd)
}

// dockerLogin logs Docker in to host with an API key.
func dockerLogin(host, key string) error {
	username := "docktrine"
	var me struct {
		User *struct {
			Username string `json:"username"`
		} `json:"user"`
	}
	if apiJSON("GET", "/me", nil, &me) == nil && me.User != nil {
		username = me.User.Username
	}
	cmd := exec.Command("docker", "login", host, "--username", username, "--password-stdin")
	cmd.Stdin = strings.NewReader(key)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker login %s failed: %w", host, err)
	}
	return nil
}

// dockerLoggedIn reports whether Docker has credentials for host.
func dockerLoggedIn(host string) bool {
	dir := os.Getenv("DOCKER_CONFIG")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		dir = filepath.Join(home, ".docker")
	}
	data, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		return false
	}
	var cfg struct {
		Auths       map[string]json.RawMessage `json:"auths"`
		CredHelpers map[string]string          `json:"credHelpers"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return false
	}
	_, auth := cfg.Auths[host]
	_, helper := cfg.CredHelpers[host]
	return auth || helper
}

// ensureDockerLogin logs Docker in to the built-in registry the first time
// it's needed.
func ensureDockerLogin(host string) error {
	if dockerLoggedIn(host) {
		return nil
	}
	fmt.Printf("Logging Docker in to the Docktrine registry at %s\n", host)
	return dockerLogin(host, apiKey)
}

func shortDigest(d string) string {
	_, hex, _ := strings.Cut(d, ":")
	if len(hex) > 12 {
		return hex[:12]
	}
	return hex
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
