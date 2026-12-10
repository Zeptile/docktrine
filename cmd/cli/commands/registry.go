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
certificate: images are named <docktrine host>/<name>:<tag>. Log Docker in
once with "docktrine registry login", then docker push and pull work as
with any registry. "docktrine deploy" pushes there by itself.`,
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
					fmt.Printf(" (%s unused; free it with `docktrine registry gc`)", humanBytes(info.Usage.Unused))
				}
				fmt.Println()
			}
			if info.External != "" {
				fmt.Printf("Note: deploys push to %s (DOCKTRINE_REGISTRY), not here.\n", info.External)
			}
			fmt.Printf("\nTo push an image:\n  docktrine registry login\n  docker tag myimage %s/myimage:1.0\n  docker push %s/myimage:1.0\n", info.Host, info.Host)
			return nil
		},
	}

	loginCmd := &cobra.Command{
		Use:   "login",
		Short: "Log Docker in to the built-in registry",
		Long: `Runs docker login against the built-in registry with your API key, so
docker push, docker pull and docker buildx work with it. With --new-key, a
separate key just for Docker is made, which you can revoke on its own.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			host, err := builtinHost()
			if err != nil {
				return err
			}
			key := apiKey
			if newKey, _ := cmd.Flags().GetBool("new-key"); newKey {
				machine, _ := os.Hostname()
				name := fmt.Sprintf("docker on %s %s", machine, time.Now().Format("2006-01-02 15:04"))
				var created struct {
					Key string `json:"key"`
				}
				if err := apiJSON("POST", "/keys", map[string]string{"name": name}, &created); err != nil {
					return err
				}
				key = created.Key
				fmt.Printf("Created the API key %q for Docker.\n", name)
			}
			if err := dockerLogin(host, key); err != nil {
				return err
			}
			fmt.Printf("\nDocker can now push to and pull from %s:\n  docker tag myimage %s/myimage:1.0\n  docker push %s/myimage:1.0\n", host, host, host)
			return nil
		},
	}
	loginCmd.Flags().Bool("new-key", false, "Make a separate API key for Docker instead of using this one")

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

	gcCmd := &cobra.Command{
		Use:   "gc",
		Short: "Free space images no longer use",
		Long: `Removes layers no image refers to, abandoned uploads, and images no tag
points to (such as what a tag pointed to before it was pushed again).
Images an environment runs by digest, and anything pushed in the last hour,
are kept.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			keep, _ := cmd.Flags().GetBool("keep-untagged")
			var result struct {
				Manifests int   `json:"manifests"`
				Blobs     int   `json:"blobs"`
				Uploads   int   `json:"uploads"`
				Bytes     int64 `json:"bytes"`
			}
			if err := apiJSON("POST", fmt.Sprintf("/registry/gc?keep_untagged=%t", keep), nil, &result); err != nil {
				return err
			}
			if result.Bytes == 0 && result.Manifests == 0 {
				fmt.Println("Nothing to free. What was pushed in the last hour is kept until it's older.")
				return nil
			}
			fmt.Printf("Freed %s: %d untagged images, %d layers, %d abandoned uploads.\n",
				humanBytes(result.Bytes), result.Manifests, result.Blobs, result.Uploads)
			return nil
		},
	}
	gcCmd.Flags().Bool("keep-untagged", false, "Keep images no tag points to")

	copyCmd := &cobra.Command{
		Use:   "copy <image> [<name>[:<tag>]]",
		Short: "Copy an image from another registry into the built-in one",
		Long: `Pulls an image with Docker, from any registry Docker can reach (including
an old one over plain HTTP that Docker trusts), and pushes it to the
built-in registry. The name defaults to the image's own name and tag, so
registry.lan:5000/shop:1.4 becomes <docktrine host>/shop:1.4.

This copies the platform Docker pulls. For images built for several
platforms, use: docker buildx imagetools create -t <docktrine host>/<name>:<tag> <image>`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			host, err := builtinHost()
			if err != nil {
				return err
			}
			source := args[0]
			name := ""
			if len(args) == 2 {
				name = args[1]
			} else {
				name = defaultCopyName(source)
			}
			if !strings.Contains(name, ":") {
				name += ":latest"
			}
			if err := ensureDockerLogin(host); err != nil {
				return err
			}
			target := host + "/" + name
			for _, step := range [][]string{{"pull", source}, {"tag", source, target}, {"push", target}} {
				if err := docker(step...); err != nil {
					return err
				}
			}
			fmt.Printf("Copied %s to %s\n", source, target)
			return nil
		},
	}

	registryCmd.AddCommand(loginCmd, lsCmd, tagsCmd, rmCmd, gcCmd, copyCmd)
	rootCmd.AddCommand(registryCmd)
}

// defaultCopyName is an image's path and tag without its registry host:
// registry.lan:5000/team/shop:1.4 is team/shop:1.4.
func defaultCopyName(image string) string {
	name := image
	if i := strings.Index(name, "@"); i >= 0 {
		name = name[:i]
	}
	if first, rest, ok := strings.Cut(name, "/"); ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		name = rest
	}
	return strings.ToLower(name)
}

func docker(args ...string) error {
	fmt.Printf("$ docker %s\n", strings.Join(args, " "))
	cmd := exec.Command("docker", args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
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
