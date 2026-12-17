package commands

import (
	"bufio"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/spf13/cobra"
)

func initCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "init [app-name]",
		Short: "Create a " + manifest.FileName + " from what's in this repo and on your server",
		Long: `Writes a starting ` + manifest.FileName + `. It looks at the repo for a compose file
or Dockerfile and the port the app listens on, and, when you're logged
in, asks the server for its nodes and the domain your apps use.

When the app is one imported from Portainer, it takes that over instead:
it writes the stack as it runs to ` + takeoverCompose + `, building each
image from this repo where it finds how (a build section in the repo's
compose file, or a directory with a Dockerfile named after the service or
image), moves likely secrets out of the file into Docktrine's secrets, and
keeps the node, hostnames, volumes and ports. --from app/env names the
environment when the app name here differs.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := os.Stat(manifestFile); err == nil {
				return fmt.Errorf("%s already exists", manifestFile)
			}
			o := manifest.TemplateOptions{Node: "my-node", Domain: "example.com"}
			if len(args) > 0 {
				o.App = manifest.Slugify(args[0])
			} else if wd, err := os.Getwd(); err == nil {
				o.App = manifest.Slugify(filepath.Base(wd))
			}

			if baseURL != "" && apiKey != "" {
				from, _ := cmd.Flags().GetString("from")
				adopted, err := findAdopted(o.App, from)
				if err != nil {
					return err
				}
				if adopted != nil {
					yes, _ := cmd.Flags().GetBool("yes")
					return runTakeover(adopted, yes)
				}
			} else if from, _ := cmd.Flags().GetString("from"); from != "" {
				return fmt.Errorf("--from asks your server: run \"docktrine login\" first")
			}

			var found []string
			if err := detectSource(&o, &found); err != nil {
				return err
			}
			if baseURL != "" && apiKey != "" {
				askServer(&o, &found)
			} else {
				found = append(found, "you're not logged in (\"docktrine login\"), so the node and domain are placeholders")
			}

			if err := os.WriteFile(manifestFile, []byte(manifest.Template(o)), 0644); err != nil {
				return err
			}
			fmt.Printf("Created %s for app %q:\n", manifestFile, o.App)
			for _, f := range found {
				fmt.Printf("  - %s\n", f)
			}
			fmt.Println("\nCheck it over, then run: docktrine deploy dev")
			return nil
		},
	}
	cmd.Flags().String("from", "", "Take over this environment (app/env) instead of the one matching the app name")
	cmd.Flags().BoolP("yes", "y", false, "Store secrets moved out of an imported stack without asking")
	return cmd
}

// detectSource works out how the repo builds and which port it serves.
func detectSource(o *manifest.TemplateOptions, found *[]string) error {
	for _, candidate := range []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"} {
		data, err := os.ReadFile(candidate)
		if err != nil {
			continue
		}
		services, err := manifest.ParseCompose(data, ".")
		if err != nil {
			return err
		}
		if len(services) == 0 {
			return fmt.Errorf("%s has no services", candidate)
		}
		o.Compose = candidate
		s := pickExposed(services)
		o.Service = s.Name
		o.Port, o.PortGuessed = servicePort(s)
		o.KeepsData = manifest.ReplicatedCompose(string(data)) != nil
		built := 0
		for _, svc := range services {
			if svc.Build != nil {
				built++
			}
		}
		*found = append(*found, fmt.Sprintf("compose app from %s; hostnames route to %s on port %d%s", candidate, s.Name, o.Port, guessed(o.PortGuessed)))
		if built > 0 {
			*found = append(*found, fmt.Sprintf("deploy builds and pushes the %d service(s) with a build section", built))
		}
		if o.Secrets = manifest.ComposeVariables(string(data)); len(o.Secrets) > 0 {
			*found = append(*found, fmt.Sprintf("%s uses %s, listed as secrets", candidate, strings.Join(o.Secrets, ", ")))
		}
		return nil
	}

	if _, err := os.Stat("Dockerfile"); err != nil {
		*found = append(*found, "no Dockerfile or compose file here yet: deploy builds ./Dockerfile")
		o.Port, o.PortGuessed = 8080, true
		return nil
	}
	o.Port, o.PortGuessed = 8080, true
	if p := dockerfileExpose("Dockerfile"); p > 0 {
		o.Port, o.PortGuessed = p, false
	}
	*found = append(*found, fmt.Sprintf("builds ./Dockerfile; serves port %d%s", o.Port, guessed(o.PortGuessed)))
	return nil
}

func guessed(g bool) string {
	if g {
		return " (a guess, nothing in the repo says)"
	}
	return ""
}

// pickExposed chooses the service people visit: one with a front-end name,
// else the first that has ports, else the first.
func pickExposed(services []manifest.ComposeService) manifest.ComposeService {
	for _, name := range []string{"web", "frontend", "app", "nginx", "proxy", "caddy", "server", "ui"} {
		for _, s := range services {
			if s.Name == name {
				return s
			}
		}
	}
	for _, s := range services {
		if len(s.Ports) > 0 {
			return s
		}
	}
	return services[0]
}

func servicePort(s manifest.ComposeService) (int, bool) {
	if len(s.Ports) > 0 {
		return s.Ports[0], false
	}
	if s.Build != nil {
		file := s.Build.Dockerfile
		if !filepath.IsAbs(file) {
			file = filepath.Join(s.Build.Context, file)
		}
		if p := dockerfileExpose(file); p > 0 {
			return p, false
		}
		if base := dockerfileFinalBase(file); base != "" {
			s.Image = base
		}
	}
	for _, web := range []string{"nginx", "httpd", "caddy", "traefik", "apache"} {
		if strings.Contains(s.Image, web) {
			return 80, false
		}
	}
	return 8080, true
}

var exposeRe = regexp.MustCompile(`(?i)^\s*EXPOSE\s+(\d+)`)
var fromRe = regexp.MustCompile(`(?i)^\s*FROM\s+(?:--\S+\s+)*(\S+)`)

func dockerfileExpose(path string) int {
	port := 0
	scanLines(path, func(line string) {
		if m := exposeRe.FindStringSubmatch(line); m != nil && port == 0 {
			port, _ = strconv.Atoi(m[1])
		}
	})
	return port
}

func dockerfileFinalBase(path string) string {
	base := ""
	scanLines(path, func(line string) {
		if m := fromRe.FindStringSubmatch(line); m != nil {
			base = m[1]
		}
	})
	return base
}

func scanLines(path string, fn func(string)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fn(sc.Text())
	}
}

// askServer fills in the node and domain from the server: the default
// node (or the only one), and the domain most existing apps use.
func askServer(o *manifest.TemplateOptions, found *[]string) {
	if nodes, err := fetchNodes(); err != nil {
		*found = append(*found, "couldn't list nodes ("+err.Error()+"), so the node is a placeholder")
	} else if len(nodes) > 0 {
		pick := nodes[0]
		for _, n := range nodes {
			if n.IsDefault {
				pick = n
			}
		}
		o.Node = pick.Name
		note := fmt.Sprintf("runs on node %s", pick.Name)
		if len(nodes) > 1 {
			names := []string{}
			for _, n := range nodes {
				names = append(names, n.Name)
			}
			note += " (others: " + strings.Join(names, ", ") + ")"
		}
		*found = append(*found, note)
	}

	if domain := commonDomain(); domain != "" {
		o.Domain = domain
		*found = append(*found, fmt.Sprintf("hostname %s.%s, the domain your other apps use", o.App, domain))
	} else if u, err := url.Parse(baseURL); err == nil {
		if _, parent, ok := strings.Cut(u.Hostname(), "."); ok && strings.Contains(parent, ".") {
			o.Domain = parent
			*found = append(*found, fmt.Sprintf("hostname %s.%s, next to your Docktrine server", o.App, parent))
		}
	}
}

// commonDomain is the parent domain most existing environments' hostnames
// share: with app.dev.example.com and blog.dev.example.com, dev.example.com.
func commonDomain() string {
	var apps []struct {
		Environment struct {
			IsPreview bool `json:"is_preview"`
		} `json:"environment"`
		LatestDeployment *struct {
			Spec *struct {
				Hostnames []string `json:"hostnames"`
			} `json:"spec"`
		} `json:"latest_deployment"`
	}
	if apiJSON("GET", "/apps", nil, &apps) != nil {
		return ""
	}
	counts := map[string]int{}
	for _, a := range apps {
		if a.Environment.IsPreview || a.LatestDeployment == nil || a.LatestDeployment.Spec == nil {
			continue
		}
		for _, h := range a.LatestDeployment.Spec.Hostnames {
			if _, parent, ok := strings.Cut(h, "."); ok && strings.Contains(parent, ".") && !strings.Contains(parent, "{") {
				counts[parent]++
			}
		}
	}
	var domains []string
	for d := range counts {
		domains = append(domains, d)
	}
	sort.Slice(domains, func(i, j int) bool {
		if counts[domains[i]] != counts[domains[j]] {
			return counts[domains[i]] > counts[domains[j]]
		}
		return domains[i] < domains[j]
	})
	if len(domains) == 0 {
		return ""
	}
	return domains[0]
}
