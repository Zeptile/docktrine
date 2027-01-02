// Package manifest defines the docktrine.yaml format and the resolved
// deployment Spec that the CLI sends to the API.
package manifest

import (
	"fmt"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const FileName = "docktrine.yaml"

// PreviewEnvironment is the environment key that opts an app into
// per-branch preview deployments.
const PreviewEnvironment = "preview"

type Manifest struct {
	App          string                 `yaml:"app"`
	Build        *Build                 `yaml:"build,omitempty"`
	Image        string                 `yaml:"image,omitempty"`
	Compose      string                 `yaml:"compose,omitempty"`
	Expose       *Expose                `yaml:"expose,omitempty"`
	Environments map[string]Environment `yaml:"environments"`
}

type Build struct {
	Dockerfile string            `yaml:"dockerfile,omitempty"`
	Context    string            `yaml:"context,omitempty"`
	Platform   string            `yaml:"platform,omitempty"`
	Args       map[string]string `yaml:"args,omitempty"`
}

// Expose names the compose service (and its port) that hostnames route to.
type Expose struct {
	Service string `yaml:"service" json:"service"`
	Port    int    `yaml:"port" json:"port"`
}

type Environment struct {
	Node string `yaml:"node,omitempty"`
	// Pinned nodes, one replica each; node: n1 is nodes: [n1]
	Nodes []string `yaml:"nodes,omitempty"`
	// How many replicas, on as many nodes; the length of nodes, or 1
	Replicas  int            `yaml:"replicas,omitempty"`
	Placement *Placement     `yaml:"placement,omitempty"`
	Health    *HealthOptions `yaml:"health,omitempty"`
	Drain     string         `yaml:"drain,omitempty"`
	Hostnames []string       `yaml:"hostnames,omitempty"`
	Port      int            `yaml:"port,omitempty"`
	Publish   []string       `yaml:"publish,omitempty"`
	HTTP      *HTTPOptions   `yaml:"http,omitempty"`
	Routes    []RouteSpec    `yaml:"routes,omitempty"`
	// Ports other apps reach over the private network
	Private []PrivateService `yaml:"private,omitempty"`
	// The environments whose private services this one connects to, as
	// app/environment
	Uses        []string          `yaml:"uses,omitempty"`
	Databases   []DatabaseLink    `yaml:"databases,omitempty"`
	Env         map[string]string `yaml:"env,omitempty"`
	Secrets     []string          `yaml:"secrets,omitempty"`
	Volumes     []string          `yaml:"volumes,omitempty"`
	Command     []string          `yaml:"command,omitempty"`
	Healthcheck string            `yaml:"healthcheck,omitempty"`
	TTL         string            `yaml:"ttl,omitempty"`
	Backup      *Backup           `yaml:"backup,omitempty"`
	// What its containers may do (security.go)
	Security *Security `yaml:"security,omitempty"`
	// The most memory and CPU they may use (resources.go)
	Resources *Resources `yaml:"resources,omitempty"`
	// The node's own ports they connect to, as 9100/tcp (hostports.go)
	HostPorts []string `yaml:"host_ports,omitempty"`
}

// GitSource is a compose stack read from a Git repository at deploy time,
// with every file next to the compose file, for stacks that aren't ours.
type GitSource struct {
	// An https:// clone URL
	Repo string `json:"repo"`
	// A branch, tag or commit; the remote's default branch when empty
	Ref string `json:"ref,omitempty"`
	// The compose file, relative to the repository root; found when empty
	Path string `json:"path,omitempty"`
	// The commit a deployment ran, recorded once it is fetched, so
	// redeploying or rolling back to it runs exactly that again
	Commit string `json:"commit,omitempty"`
}

// Label names the source in deployment lists, e.g.
// git:github.com/getsentry/self-hosted#1a2b3c4
func (g *GitSource) Label() string {
	repo := strings.TrimSuffix(strings.TrimPrefix(g.Repo, "https://"), ".git")
	version := g.Ref
	if g.Commit != "" {
		version = g.Commit
		if len(version) > 7 {
			version = version[:7]
		}
	}
	if version == "" {
		return "git:" + repo
	}
	return "git:" + repo + "#" + version
}

var refPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)

func (g *GitSource) Validate() error {
	if !strings.HasPrefix(g.Repo, "https://") || strings.ContainsAny(g.Repo, " \t\n") {
		return fmt.Errorf("the repository must be an https:// URL")
	}
	for _, ref := range []string{g.Ref, g.Commit} {
		if ref != "" && (!refPattern.MatchString(ref) || strings.Contains(ref, "..")) {
			return fmt.Errorf("invalid git ref %q", ref)
		}
	}
	if g.Path != "" {
		clean := path.Clean(g.Path)
		if path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") {
			return fmt.Errorf("the compose file must be a path inside the repository")
		}
	}
	return nil
}

// Setup is a command a stack from Git needs run on the node before it
// starts, like Sentry's install.sh, which creates its configuration and
// migrates its database. It runs in the stack's directory on the node, with
// the node's Docker and the environment's compose project name.
type Setup struct {
	Command string `json:"command"`
	// Run it on every deploy, rather than when the commit or the command
	// changes
	Always bool `json:"always,omitempty"`
	// Run it on this deploy whatever changed; cleared once it has run
	Force bool `json:"force,omitempty"`
}

// When a deploy backs up the environment's volumes first.
const (
	// Before a setup command runs, since the migrations it runs can't be
	// undone by rolling back
	BackupBeforeSetup = "setup"
	// Also before a deploy that changes the version: another image or
	// digest, or another commit of a stack from Git
	BackupBeforeUpgrade = "upgrade"
	BackupNever         = "never"
)

// Backup says when deploys back up an environment's volumes, and how many
// backups to keep. Leaving it out backs up before setup commands.
type Backup struct {
	Before string `yaml:"before,omitempty" json:"before,omitempty"`
	// How many backups to keep; the server's default when 0
	Keep int `yaml:"keep,omitempty" json:"keep,omitempty"`
}

func (b *Backup) Validate() error {
	switch b.Before {
	case "", BackupBeforeSetup, BackupBeforeUpgrade, BackupNever:
	default:
		return fmt.Errorf("backup.before must be setup, upgrade or never")
	}
	if b.Keep < 0 || b.Keep > 100 {
		return fmt.Errorf("backup.keep must be between 1 and 100, or 0 for the server's default")
	}
	return nil
}

// BackupBefore is when deploys of s back up first, with the default filled in.
func (s *Spec) BackupBefore() string {
	if s.Backup == nil || s.Backup.Before == "" {
		return BackupBeforeSetup
	}
	return s.Backup.Before
}

// Origins of a Spec. The CLI leaves it empty.
const OriginUI = "ui"

// Spec is one environment of a manifest, fully resolved and ready to deploy.
type Spec struct {
	App         string `json:"app"`
	Environment string `json:"environment"`
	// The first pinned node
	Node string `json:"node"`
	// Every pinned node, Node first; empty with a single node:
	Nodes []string `json:"nodes,omitempty"`
	// Replicas wanted; 0 means one per pinned node, or 1
	Replicas  int            `json:"replicas,omitempty"`
	Placement *Placement     `json:"placement,omitempty"`
	Health    *HealthOptions `json:"health,omitempty"`
	// How long a replica drains before it stops, e.g. 10s
	Drain     string     `json:"drain,omitempty"`
	Image     string     `json:"image,omitempty"`
	Compose   string     `json:"compose,omitempty"`
	Source    *GitSource `json:"source,omitempty"`
	Setup     *Setup     `json:"setup,omitempty"`
	Expose    *Expose    `json:"expose,omitempty"`
	Hostnames []string   `json:"hostnames,omitempty"`
	Port      int        `json:"port,omitempty"`
	// Ports published on the node itself, as [address:]hostPort:containerPort[/udp];
	// for compose apps, on the exposed service
	Publish []string `json:"publish,omitempty"`
	// Options of the hostnames' route on the load balancer
	HTTP *HTTPOptions `json:"http,omitempty"`
	// TCP and UDP ports on the load balancer
	Routes []RouteSpec `json:"routes,omitempty"`
	// Ports other apps reach over the private network
	Private []PrivateService `json:"private,omitempty"`
	// The environments whose private services this one connects to, as
	// app/environment
	Uses []string `json:"uses,omitempty"`
	// The managed databases it's linked to
	Databases   []DatabaseLink    `json:"databases,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Secrets     []string          `json:"secrets,omitempty"`
	Volumes     []string          `json:"volumes,omitempty"`
	Command     []string          `json:"command,omitempty"`
	Healthcheck string            `json:"healthcheck,omitempty"`
	Preview     bool              `json:"preview,omitempty"`
	Branch      string            `json:"branch,omitempty"`
	TTL         string            `json:"ttl,omitempty"`
	Backup      *Backup           `json:"backup,omitempty"`
	// What its containers may do. Left out, a deploy keeps the environment's;
	// a deployment has the one it ran with
	Security *Security `json:"security,omitempty"`
	// The most memory and CPU its containers may use; no limit when left out
	Resources *Resources `json:"resources,omitempty"`
	// The node's own ports its containers connect to, as 9100/tcp. Needs
	// apps.deploy_host
	HostPorts []string `json:"host_ports,omitempty"`
	// "ui" for apps launched from the web UI, which docktrine.yaml doesn't describe
	Origin string `json:"origin,omitempty"`
}

var namePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

var hostnamePattern = regexp.MustCompile(`^(\*\.)?[A-Za-z0-9_]([A-Za-z0-9_-]*[A-Za-z0-9_])?(\.[A-Za-z0-9_]([A-Za-z0-9_-]*[A-Za-z0-9_])?)*$`)

func Load(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

func Parse(data []byte) (*Manifest, error) {
	var m Manifest
	decoder := yaml.NewDecoder(strings.NewReader(string(data)))
	decoder.KnownFields(true)
	if err := decoder.Decode(&m); err != nil {
		return nil, fmt.Errorf("invalid %s: %w", FileName, err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

func (m *Manifest) Validate() error {
	if !namePattern.MatchString(m.App) {
		return fmt.Errorf("app: %q must be lowercase letters, digits and dashes", m.App)
	}

	sources := 0
	for _, set := range []bool{m.Build != nil, m.Image != "", m.Compose != ""} {
		if set {
			sources++
		}
	}
	if sources != 1 {
		return fmt.Errorf("exactly one of build, image or compose must be set")
	}
	if m.Compose != "" && m.Expose == nil {
		for _, env := range m.Environments {
			if len(env.Hostnames) > 0 {
				return fmt.Errorf("compose apps with hostnames need expose.service and expose.port")
			}
		}
	}

	if len(m.Environments) == 0 {
		return fmt.Errorf("at least one environment is required")
	}
	for name, env := range m.Environments {
		if !namePattern.MatchString(name) {
			return fmt.Errorf("environments.%s: name must be lowercase letters, digits and dashes", name)
		}
		keys := env.replicaKeys()
		if name == PreviewEnvironment {
			// Previews run one replica, on node
			keys = ReplicaKeys{Node: env.Node, Health: env.Health, Drain: env.Drain}
		}
		if env.Node == "" && len(keys.Nodes) == 0 && keys.Wanted() <= 1 {
			return fmt.Errorf("environments.%s.node is required", name)
		}
		if err := keys.validate(false); err != nil {
			return fmt.Errorf("environments.%s.%w", name, err)
		}
		if err := (replicated{keys: keys, volumes: env.Volumes, backup: env.Backup != nil,
			publish: len(env.Publish) > 0, hostnames: len(env.Hostnames) > 0,
			healthcheck: env.Healthcheck}).refuse(); err != nil {
			return fmt.Errorf("environments.%s.%w", name, err)
		}
		if len(env.Hostnames) > 0 && env.Port == 0 && m.Compose == "" {
			return fmt.Errorf("environments.%s.port is required when hostnames are set", name)
		}
		if len(env.Publish) > 0 {
			if name == PreviewEnvironment {
				return fmt.Errorf("environments.%s.publish isn't available for previews, since every branch would need the same port", name)
			}
			if m.Compose != "" && (m.Expose == nil || m.Expose.Service == "") {
				return fmt.Errorf("environments.%s.publish needs expose.service in compose apps", name)
			}
			if _, err := ParsePublish(env.Publish); err != nil {
				return fmt.Errorf("environments.%s.publish: %w", name, err)
			}
		}
		if env.HTTP != nil {
			if len(env.Hostnames) == 0 {
				return fmt.Errorf("environments.%s.http needs hostnames", name)
			}
			if err := env.HTTP.Validate(); err != nil {
				return fmt.Errorf("environments.%s.%w", name, err)
			}
		}
		if len(env.Routes) > 0 {
			if name == PreviewEnvironment {
				return fmt.Errorf("environments.%s.routes isn't available for previews, since every branch would need the same port", name)
			}
			service, port := "", env.Port
			if m.Expose != nil {
				service = m.Expose.Service
				if m.Compose != "" {
					port = m.Expose.Port
				}
			}
			if err := validateRoutes(env.Routes, m.Compose != "", service, port); err != nil {
				return fmt.Errorf("environments.%s.%w", name, err)
			}
		}
		if len(env.Private) > 0 {
			if name == PreviewEnvironment {
				return fmt.Errorf("environments.%s.private isn't available for previews; they can use other apps' private services with uses", name)
			}
			service := ""
			if m.Expose != nil {
				service = m.Expose.Service
			}
			if err := validatePrivate(m.App, name, env.Private, m.Compose != "", service); err != nil {
				return fmt.Errorf("environments.%s.%w", name, err)
			}
		}
		if err := validateUses(m.App, name, env.Uses); err != nil {
			return fmt.Errorf("environments.%s.%w", name, err)
		}
		if err := validateDatabases(env.Databases, env.Env, name == PreviewEnvironment); err != nil {
			return fmt.Errorf("environments.%s.%w", name, err)
		}
		if env.Backup != nil {
			if err := env.Backup.Validate(); err != nil {
				return fmt.Errorf("environments.%s.%w", name, err)
			}
		}
		if err := validateSecurity(env.Security, m.Compose != "", env.Volumes); err != nil {
			return fmt.Errorf("environments.%s.%w", name, err)
		}
		if err := validateResources(env.Resources, m.Compose != ""); err != nil {
			return fmt.Errorf("environments.%s.%w", name, err)
		}
		if err := validateHostPorts(env.HostPorts); err != nil {
			return fmt.Errorf("environments.%s.%w", name, err)
		}
		if env.TTL != "" {
			if name != PreviewEnvironment {
				return fmt.Errorf("environments.%s.ttl is only valid for the preview environment", name)
			}
			if _, err := time.ParseDuration(env.TTL); err != nil {
				return fmt.Errorf("environments.%s.ttl: %w", name, err)
			}
		}
		for _, host := range env.Hostnames {
			if name != PreviewEnvironment && strings.Contains(host, "{branch}") {
				return fmt.Errorf("environments.%s: {branch} is only valid in the preview environment", name)
			}
		}
	}
	return nil
}

func (e Environment) replicaKeys() ReplicaKeys {
	return ReplicaKeys{Node: e.Node, Nodes: e.Nodes, Replicas: e.Replicas,
		Placement: e.Placement, Health: e.Health, Drain: e.Drain}
}

// ReplicaKeys are the spec's keys about replicas.
func (s *Spec) ReplicaKeys() ReplicaKeys {
	return ReplicaKeys{Node: s.Node, Nodes: s.Nodes, Replicas: s.Replicas,
		Placement: s.Placement, Health: s.Health, Drain: s.Drain}
}

// EnvironmentNames returns the regular (non-preview) environments, sorted.
func (m *Manifest) EnvironmentNames() []string {
	names := []string{}
	for name := range m.Environments {
		if name != PreviewEnvironment {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// Resolve turns one environment into a Spec. For previews, branch selects
// the preview instance and fills the {branch} placeholder in hostnames.
// image is the full image reference to run (ignored for compose apps).
func (m *Manifest) Resolve(envName, branch, image string) (*Spec, error) {
	env, ok := m.Environments[envName]
	if !ok {
		return nil, fmt.Errorf("environment %q is not defined in %s", envName, FileName)
	}

	spec := &Spec{
		App:         m.App,
		Environment: envName,
		Node:        env.Node,
		Nodes:       env.Nodes,
		Replicas:    env.Replicas,
		Placement:   env.Placement,
		Health:      env.Health,
		Drain:       env.Drain,
		Expose:      m.Expose,
		Hostnames:   env.Hostnames,
		Port:        env.Port,
		Publish:     env.Publish,
		HTTP:        env.HTTP,
		Routes:      env.Routes,
		Private:     env.Private,
		Uses:        env.Uses,
		Databases:   env.Databases,
		Env:         env.Env,
		Secrets:     env.Secrets,
		Volumes:     env.Volumes,
		Command:     env.Command,
		Healthcheck: env.Healthcheck,
		Backup:      env.Backup,
		Security:    env.Security,
		Resources:   env.Resources,
		HostPorts:   env.HostPorts,
	}

	if m.Compose != "" {
		data, err := os.ReadFile(m.Compose)
		if err != nil {
			return nil, fmt.Errorf("reading compose file: %w", err)
		}
		spec.Compose = string(data)
		if !spec.Preview && envName != PreviewEnvironment {
			if err := (replicated{keys: env.replicaKeys(), compose: spec.Compose}).refuse(); err != nil {
				return nil, fmt.Errorf("environments.%s.%w", envName, err)
			}
		}
		if m.Expose != nil {
			spec.Port = m.Expose.Port
		}
	} else {
		spec.Image = image
	}
	if len(spec.Nodes) > 0 {
		spec.Node = spec.Nodes[0]
	}

	if envName == PreviewEnvironment {
		slug := Slugify(branch)
		if slug == "" {
			return nil, fmt.Errorf("a branch name is required for preview deployments")
		}
		spec.Environment = "preview-" + slug
		spec.Preview = true
		// One replica, on node
		spec.Nodes, spec.Replicas, spec.Placement = nil, 0, nil
		spec.Branch = branch
		spec.TTL = env.TTL
		spec.Hostnames = nil
		for _, host := range env.Hostnames {
			spec.Hostnames = append(spec.Hostnames, strings.ReplaceAll(host, "{branch}", slug))
		}
	}

	return spec, nil
}

var slugPattern = regexp.MustCompile(`[^a-z0-9]+`)

// Slugify makes a branch name safe for container names and DNS labels.
func Slugify(s string) string {
	slug := strings.Trim(slugPattern.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(slug) > 40 {
		slug = strings.TrimRight(slug[:40], "-")
	}
	return slug
}

// Validate checks a Spec received over the API.
func (s *Spec) Validate() error {
	if !namePattern.MatchString(s.App) {
		return fmt.Errorf("invalid app name %q", s.App)
	}
	if !namePattern.MatchString(s.Environment) {
		return fmt.Errorf("invalid environment name %q", s.Environment)
	}
	// A preview gets the secrets of the preview environment, so no other
	// environment can pass for one
	if s.Preview && !strings.HasPrefix(s.Environment, PreviewEnvironment+"-") {
		return fmt.Errorf("a preview's environment is named preview-<branch>, not %q", s.Environment)
	}
	for _, host := range s.Hostnames {
		// It's written into a routing rule
		if len(host) > 253 || !hostnamePattern.MatchString(host) {
			return fmt.Errorf("invalid hostname %q", host)
		}
	}
	sources := 0
	for _, set := range []bool{s.Image != "", s.Compose != "", s.Source != nil} {
		if set {
			sources++
		}
	}
	if sources != 1 {
		return fmt.Errorf("spec needs exactly one of an image, a compose file or a git source")
	}
	if s.Source != nil {
		if err := s.Source.Validate(); err != nil {
			return err
		}
	}
	if s.Setup != nil {
		if s.Source == nil {
			return fmt.Errorf("a setup command needs a stack from a git repository")
		}
		if strings.TrimSpace(s.Setup.Command) == "" || len(s.Setup.Command) > 4096 {
			return fmt.Errorf("the setup command must be between 1 and 4096 characters")
		}
	}
	if s.Backup != nil {
		if err := s.Backup.Validate(); err != nil {
			return err
		}
	}
	keys := s.ReplicaKeys()
	if s.Preview && (len(s.Nodes) > 0 || s.Replicas > 1) {
		return fmt.Errorf("previews run one replica, on node")
	}
	if err := keys.validate(true); err != nil {
		return err
	}
	if err := (replicated{keys: keys, volumes: s.Volumes, compose: s.Compose, backup: s.Backup != nil,
		publish: len(s.Publish) > 0, hostnames: len(s.Hostnames) > 0,
		healthcheck: s.Healthcheck}).refuse(); err != nil {
		return err
	}
	if s.Port < 0 || s.Port > 65535 {
		return fmt.Errorf("invalid port %d", s.Port)
	}
	if len(s.Hostnames) > 0 && s.Port == 0 {
		return fmt.Errorf("a port is required when hostnames are set")
	}
	if len(s.Publish) > 0 {
		if s.Preview {
			return fmt.Errorf("previews can't publish ports")
		}
		if s.Image == "" && (s.Expose == nil || s.Expose.Service == "") {
			return fmt.Errorf("publishing ports of a compose app needs expose.service")
		}
		if _, err := ParsePublish(s.Publish); err != nil {
			return fmt.Errorf("publish: %w", err)
		}
	}
	if s.HTTP != nil {
		if len(s.Hostnames) == 0 {
			return fmt.Errorf("http options need hostnames")
		}
		if err := s.HTTP.Validate(); err != nil {
			return err
		}
	}
	if len(s.Routes) > 0 {
		if s.Preview {
			return fmt.Errorf("previews can't have tcp or udp routes")
		}
		service := ""
		if s.Expose != nil {
			service = s.Expose.Service
		}
		if err := validateRoutes(s.Routes, s.Image == "", service, s.Port); err != nil {
			return err
		}
	}
	if len(s.Private) > 0 {
		if s.Preview {
			return fmt.Errorf("previews can't have private services")
		}
		service := ""
		if s.Expose != nil {
			service = s.Expose.Service
		}
		if err := validatePrivate(s.App, s.Environment, s.Private, s.Image == "", service); err != nil {
			return err
		}
	}
	if err := validateUses(s.App, s.Environment, s.Uses); err != nil {
		return err
	}
	if err := validateDatabases(s.Databases, s.Env, s.Preview); err != nil {
		return err
	}
	if err := validateSecurity(s.Security, s.Image == "", s.Volumes); err != nil {
		return err
	}
	if err := validateResources(s.Resources, s.Image == ""); err != nil {
		return err
	}
	if err := validateHostPorts(s.HostPorts); err != nil {
		return err
	}
	if s.TTL != "" {
		if _, err := time.ParseDuration(s.TTL); err != nil {
			return fmt.Errorf("invalid ttl: %w", err)
		}
	}
	return nil
}

// TemplateOptions is what `docktrine init` found out about the repo and
// the server.
type TemplateOptions struct {
	App string
	// Compose is the compose file, if the repo has one; Service the
	// service hostnames route to
	Compose, Service string
	// Port is the container port hostnames route to; PortGuessed says
	// nothing in the repo named it
	Port        int
	PortGuessed bool
	Node        string
	// Secrets are variables the compose file uses without a default
	Secrets []string
	// KeepsData says the compose file has volumes, so it can't run replicas
	KeepsData bool
	// Domain hostnames go under, e.g. dev.example.com
	Domain string
}

// Template is the starting docktrine.yaml written by `docktrine init`.
func Template(o TemplateOptions) string {
	portNote := ""
	if o.PortGuessed {
		portNote = "   # a guess: the port your app listens on"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "app: %s\n", o.App)
	if o.Compose != "" {
		fmt.Fprintf(&b, "compose: %s     # services with build: are built and pushed by deploy\n", o.Compose)
		fmt.Fprintf(&b, "expose:\n  service: %s     # the service hostnames route to\n  port: %d%s\n", o.Service, o.Port, portNote)
	} else {
		b.WriteString("build: {}         # builds ./Dockerfile for the node's platform\n")
	}
	fmt.Fprintf(&b, `
environments:
  dev:
    node: %s
    hostnames: [%s.%s]
`, o.Node, o.App, o.Domain)
	if o.Compose == "" {
		fmt.Fprintf(&b, "    port: %d%s\n", o.Port, portNote)
	}
	b.WriteString("    # env:\n    #   LOG_LEVEL: debug\n")
	if len(o.Secrets) > 0 {
		fmt.Fprintf(&b, "    secrets: [%s]   # set with: docktrine secrets set dev %s=...\n", strings.Join(o.Secrets, ", "), o.Secrets[0])
	} else {
		b.WriteString("    # secrets: [DATABASE_URL]   # docktrine secrets set dev DATABASE_URL=...\n")
	}
	if o.Compose == "" {
		b.WriteString("    # healthcheck: /healthz\n    # volumes: [data:/app/data]\n")
	}
	b.WriteString("    # security: strict           # no capabilities, read-only; new environments get default\n")
	if o.Compose != "" {
		fmt.Fprintf(&b, "    # resources: { services: { %s: { memory: 512MB, cpus: 1 } } }   # the most it may use\n", o.Service)
	} else {
		b.WriteString("    # resources: { memory: 512MB, cpus: 1 }   # the most it may use\n")
	}
	b.WriteString("    # http: { max_body: 100MB }   # the hostnames' route on Docktrine's load balancer\n")
	b.WriteString("    # routes:                     # tcp and udp ports on the gateway (ports an admin allows)\n")
	if o.Compose != "" {
		b.WriteString("    #   - { port: 5432, service: db }\n")
	} else {
		fmt.Fprintf(&b, "    #   - { port: 5432, target: %d }\n", o.Port)
	}
	b.WriteString("    #   - { port: 27015, protocol: udp, target: 27015 }\n")
	fmt.Fprintf(&b, `
  # More environments deploy the same way: docktrine deploy prod
  # prod:
  #   node: %s
  #   hostnames: [%s.example.com]
`, o.Node, o.App)
	if o.Compose == "" {
		fmt.Fprintf(&b, "  #   port: %d\n", o.Port)
	}
	if !o.KeepsData {
		b.WriteString("  #   replicas: 2              # one per node; only without volumes, and with a healthcheck\n")
		b.WriteString("  #   healthcheck: /healthz\n")
	}
	fmt.Fprintf(&b, `
  # A temporary environment per git branch: docktrine deploy preview
  # preview:
  #   node: %s
  #   hostnames: ["{branch}.%s.%s"]
`, o.Node, o.App, o.Domain)
	if o.Compose == "" {
		fmt.Fprintf(&b, "  #   port: %d\n", o.Port)
	}
	b.WriteString("  #   ttl: 72h\n")
	return b.String()
}
