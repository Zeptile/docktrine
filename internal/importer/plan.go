// Package importer turns what Portainer manages into Docktrine
// environments, without losing data.
//
// An import has two steps. Analyze reads Portainer (read-only) and builds a
// plan: which stacks and containers become which environments on which
// Docktrine servers, the volumes and directories they keep, and what can't
// be imported and why. Apply then takes over the items picked from the
// plan. By default it only records them: the containers keep running as
// they are, untouched, and Docktrine's next deploy replaces them under the
// same compose project and with the same volumes. Asking for a redeploy
// takes and checks a backup first.
//
// Nothing in this package removes, recreates, prunes or renames a volume,
// and nothing changes Portainer.
package importer

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/portainer"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/volume"
)

const From = "portainer"

// Item statuses.
const (
	StatusReady    = "ready"
	StatusRefused  = "refused"
	StatusImported = "imported"
)

// Modes of taking over an item.
const (
	// Record it; the containers keep running untouched
	ModeAdopt = "adopt"
	// Record it, back it up, then deploy it with Docktrine
	ModeRedeploy = "redeploy"
)

// Plan is what an import would do.
type Plan struct {
	ID        string          `json:"id"`
	CreatedAt time.Time       `json:"created_at"`
	ExpiresAt time.Time       `json:"expires_at"`
	Source    Source          `json:"source"`
	Endpoints []EndpointMatch `json:"endpoints"`
	Items     []*Item         `json:"items"`
	// Things Docktrine doesn't import, for people to carry over by hand
	Notes []string `json:"notes"`

	inv *portainer.Inventory
}

type Source struct {
	URL        string `json:"url"`
	Version    string `json:"version"`
	InstanceID string `json:"instance_id"`
}

// EndpointMatch says which Docktrine server a Portainer environment is.
type EndpointMatch struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	EngineID string `json:"engine_id,omitempty"`
	Hostname string `json:"hostname,omitempty"`
	// The Docktrine server, when one matches
	Server    string `json:"server,omitempty"`
	MatchedBy string `json:"matched_by,omitempty"`
	// Why its stacks and containers can't be imported, if they can't
	Problem string   `json:"problem,omitempty"`
	Notes   []string `json:"notes,omitempty"`
}

// Item is one stack or standalone container and what it becomes.
type Item struct {
	Key      string `json:"key"`
	Kind     string `json:"kind"` // "stack" or "container"
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
	Server   string `json:"server,omitempty"`
	Status   string `json:"status"`
	// Why it can't be imported
	Reasons []string `json:"reasons,omitempty"`
	// The environment it is already, or becomes
	ImportedAs  string `json:"imported_as,omitempty"`
	App         string `json:"app"`
	Environment string `json:"environment"`
	// The compose project, or container name, it keeps
	Project string `json:"project"`

	Spec *manifest.Spec `json:"spec,omitempty"`
	// Variables that become secrets; their values never leave the server
	SecretKeys []string          `json:"secret_keys"`
	secrets    map[string]string `json:"-"`

	Containers []ContainerRef `json:"containers"`
	Volumes    []VolumeRef    `json:"volumes"`
	Binds      []BindRef      `json:"binds"`
	// Hostnames found in its labels and variables, whether taken over or not
	Hostnames []HostnameRef `json:"hostnames"`
	// How Docktrine's copy of the compose file differs from Portainer's
	Changes  []string `json:"changes"`
	Warnings []string `json:"warnings"`
}

type ContainerRef struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Service string `json:"service,omitempty"`
	Image   string `json:"image"`
	State   string `json:"state"`
}

// VolumeRef is a volume an item keeps, exactly as it is.
type VolumeRef struct {
	Name       string   `json:"name"`
	Driver     string   `json:"driver"`
	CreatedAt  string   `json:"created_at,omitempty"`
	Mountpoint string   `json:"mountpoint,omitempty"`
	Anonymous  bool     `json:"anonymous,omitempty"`
	Containers []string `json:"containers"`
	Targets    []string `json:"targets"`
}

type BindRef struct {
	Source    string `json:"source"`
	Target    string `json:"target"`
	ReadOnly  bool   `json:"read_only,omitempty"`
	Container string `json:"container"`
}

type HostnameRef struct {
	Host    string `json:"host"`
	Service string `json:"service,omitempty"`
	Port    int    `json:"port,omitempty"`
	From    string `json:"from"`
	// Whether the environment routes it
	Used bool `json:"used"`
}

// ServerInfo is a Docktrine server and the Docker engine behind it.
type ServerInfo struct {
	Name     string
	EngineID string
	Hostname string
	// Why its engine couldn't be read
	Error string
}

// Existing is what Docktrine already has, so an import doesn't do anything
// twice.
type Existing struct {
	Environments []database.Environment
}

// Options are what a person changed about an item in the plan.
type Options struct {
	App         string
	Environment string
	// nil keeps what the plan found
	Hostnames  []string
	SecretKeys []string
}

// itemSource is what an item was built from, so it can be built again with
// a person's changes.
type itemSource struct {
	ep         *portainer.EndpointInventory
	match      *EndpointMatch
	stack      *portainer.StackInventory
	container  *types.ContainerJSON
	containers []types.ContainerJSON
}

var (
	namePattern    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	secretName     = regexp.MustCompile(`(?i)(PASSWORD|PASSWD|PASS$|SECRET|TOKEN|PRIVATE|(^|_)KEY$|API_?KEY|CREDENTIAL|DSN$|SALT)`)
	anonymousName  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	nonNameChars   = regexp.MustCompile(`[^a-z0-9]+`)
	secretKeyRegex = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// DefaultEnvironment is the environment name imports use unless changed.
const DefaultEnvironment = "prod"

// Slug makes a Portainer name into a Docktrine app name.
func Slug(s string) string {
	slug := strings.Trim(nonNameChars.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(slug) > 50 {
		slug = strings.TrimRight(slug[:50], "-")
	}
	if slug == "" {
		slug = "imported"
	}
	return slug
}

// LooksSecret says whether a variable should be kept as a secret: by its
// name, as the launch form decides, or because it is a URL with a password.
func LooksSecret(name, value string) bool {
	if secretName.MatchString(name) {
		return true
	}
	if u, err := url.Parse(value); err == nil && u.User != nil {
		if _, ok := u.User.Password(); ok {
			return true
		}
	}
	return false
}

// itemKey identifies a stack or container of a Portainer instance.
func itemKey(inv *portainer.Inventory, endpoint int, kind, name string) string {
	return fmt.Sprintf("%s/%d/%s/%s", inv.InstanceID, endpoint, kind, name)
}

// Build makes the plan for an inventory: which server each endpoint is,
// and what each stack and container becomes.
func Build(inv *portainer.Inventory, servers []ServerInfo, existing Existing) *Plan {
	p := &Plan{
		CreatedAt: time.Now().UTC(),
		Source:    Source{URL: inv.URL, Version: inv.Version, InstanceID: inv.InstanceID},
		Endpoints: []EndpointMatch{},
		Items:     []*Item{},
		Notes:     []string{},
		inv:       inv,
	}
	for _, ep := range inv.Endpoints {
		match := matchEndpoint(ep, servers)
		p.Endpoints = append(p.Endpoints, match)
		m := &p.Endpoints[len(p.Endpoints)-1]
		p.Items = append(p.Items, endpointItems(inv, ep, m, existing)...)
	}
	p.Notes = notes(inv)
	return p
}

func notes(inv *portainer.Inventory) []string {
	n := []string{}
	for _, r := range inv.Registries {
		n = append(n, fmt.Sprintf("Portainer logs in to the registry %s (%s). Docktrine doesn't read its password: if images come from there, log the nodes in with `docker login %s`, or set it as Docktrine's registry.",
			r.Name, r.URL, r.URL))
	}
	if inv.Users > 1 || inv.Teams > 0 {
		n = append(n, fmt.Sprintf("Portainer has %d %s and %d %s. Docktrine's accounts are its own: invite people under Access and grant them roles.",
			inv.Users, plural(inv.Users, "user", "users"), inv.Teams, plural(inv.Teams, "team", "teams")))
	}
	return n
}

func matchEndpoint(ep *portainer.EndpointInventory, servers []ServerInfo) EndpointMatch {
	m := EndpointMatch{ID: ep.Endpoint.ID, Name: ep.Endpoint.Name, Type: ep.Endpoint.TypeName()}
	if !ep.Endpoint.IsDocker() {
		m.Problem = fmt.Sprintf("It is a %s environment. Docktrine runs Docker engines only.", ep.Endpoint.TypeName())
		return m
	}
	if ep.Info == nil {
		m.Problem = ep.Error
		if ep.Endpoint.Type == portainer.EndpointEdgeAgent {
			m.Problem += ". Edge agents only answer while their tunnel is open: open the environment in Portainer, then analyze again."
		}
		return m
	}
	m.EngineID, m.Hostname = ep.Info.ID, ep.Info.Name
	if ep.Info.Swarm.LocalNodeState == "active" {
		m.Notes = append(m.Notes, "This engine is in a Swarm. Swarm stacks and services aren't imported; compose stacks and plain containers are.")
	}

	if m.EngineID != "" {
		for _, s := range servers {
			if s.EngineID == m.EngineID {
				m.Server, m.MatchedBy = s.Name, "Docker engine ID"
				return m
			}
		}
	}
	// The engine ID is what's sure; the hostname only when one server has it
	// and its engine couldn't be read
	byHost := []ServerInfo{}
	for _, s := range servers {
		if s.EngineID == "" && m.Hostname != "" && strings.EqualFold(s.Hostname, m.Hostname) {
			byHost = append(byHost, s)
		}
	}
	if len(byHost) == 1 {
		m.Server, m.MatchedBy = byHost[0].Name, "hostname"
		m.Notes = append(m.Notes, fmt.Sprintf("Matched to %s by hostname only, since %s's engine couldn't be read: %s", byHost[0].Name, byHost[0].Name, byHost[0].Error))
		return m
	}
	m.Problem = fmt.Sprintf("No Docktrine node is this Docker engine (%s, ID %s). Add the machine under Nodes → Add node first, then analyze again. Leave the Portainer agent running: the import doesn't need it gone.",
		m.Hostname, short(m.EngineID))
	return m
}

func short(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// endpointItems makes the items of one endpoint.
func endpointItems(inv *portainer.Inventory, ep *portainer.EndpointInventory, m *EndpointMatch, existing Existing) []*Item {
	items := []*Item{}
	stackNames := map[string]bool{}
	for i := range ep.Stacks {
		st := &ep.Stacks[i]
		stackNames[st.Stack.Name] = true
		src := &itemSource{ep: ep, match: m, stack: st}
		for _, c := range ep.Containers {
			if c.Config != nil && c.Config.Labels["com.docker.compose.project"] == st.Stack.Name {
				src.containers = append(src.containers, c)
			}
		}
		items = append(items, buildItem(inv, src, existing, Options{}))
	}
	for i := range ep.Containers {
		c := &ep.Containers[i]
		if c.Config == nil {
			continue
		}
		labels := c.Config.Labels
		name := strings.TrimPrefix(c.Name, "/")
		switch {
		case labels["com.docker.compose.project"] != "" && stackNames[labels["com.docker.compose.project"]]:
			continue // part of a stack above
		case ownContainer(c):
			continue // Portainer, its agent, or Docktrine's own
		case labels["com.docker.swarm.service.name"] != "" || labels["com.docker.stack.namespace"] != "":
			continue // a Swarm task, reported with the endpoint
		case labels["docktrine.app"] != "" && !importedEnvironment(existing, labels["docktrine.app"], labels["docktrine.env"]):
			continue // deployed by Docktrine in the first place
		}
		src := &itemSource{ep: ep, match: m, container: c, containers: []types.ContainerJSON{*c}}
		item := buildItem(inv, src, existing, Options{})
		p := labels["com.docker.compose.project"]
		if e := adoptedProject(existing, m, p); e != nil {
			// A container of a stack imported already, which this
			// Portainer didn't start or no longer lists
			item.Status, item.ImportedAs, item.Reasons, item.Spec = StatusImported, e.App+"/"+e.Name, nil, nil
		} else if p != "" && item.Status != StatusImported {
			item.Status = StatusRefused
			item.Reasons = []string{fmt.Sprintf("It belongs to the compose project %s, which Portainer didn't start, so its compose file isn't there to read. Launch it in Docktrine from its compose file instead.", p)}
			item.Spec = nil
		}
		_ = name
		items = append(items, item)
	}
	return items
}

// importedEnvironment says whether app/env is an environment an import made.
func importedEnvironment(existing Existing, app, env string) bool {
	for _, e := range existing.Environments {
		if e.App == app && e.Name == env && e.Adoption != nil {
			return true
		}
	}
	return false
}

// adoptedProject is the environment that adopted a compose project on the
// endpoint's server, if any.
func adoptedProject(existing Existing, m *EndpointMatch, project string) *database.Environment {
	if m == nil || m.Server == "" || project == "" {
		return nil
	}
	for i, e := range existing.Environments {
		if e.Server == m.Server && e.Adoption != nil && e.Adoption.Kind == "compose" && e.Adoption.Project == project {
			return &existing.Environments[i]
		}
	}
	return nil
}

// ownContainer says whether a container is Portainer, its agent, or part
// of Docktrine, which are never imported.
func ownContainer(c *types.ContainerJSON) bool {
	labels := c.Config.Labels
	if labels["docktrine.role"] != "" || labels["io.portainer.server"] != "" || labels["io.portainer.agent"] != "" {
		return true
	}
	image := strings.ToLower(c.Config.Image)
	for _, own := range []string{"portainer/portainer", "portainer/agent", "portainer/portainer-ce", "portainer/portainer-ee", "zeptile/docktrine"} {
		if strings.Contains(image, own) {
			return true
		}
	}
	return strings.TrimPrefix(c.Name, "/") == "docktrine-ingress"
}

// Rebuild makes the plan's item again with a person's changes.
func (p *Plan) Rebuild(key string, existing Existing, opts Options) (*Item, error) {
	for _, ep := range p.inv.Endpoints {
		var m *EndpointMatch
		for i := range p.Endpoints {
			if p.Endpoints[i].ID == ep.Endpoint.ID {
				m = &p.Endpoints[i]
			}
		}
		for _, item := range endpointItems(p.inv, ep, m, existing) {
			if item.Key != key {
				continue
			}
			if item.Status != StatusReady {
				return item, nil
			}
			src := &itemSource{ep: ep, match: m}
			for i := range ep.Stacks {
				if item.Kind == "stack" && ep.Stacks[i].Stack.Name == item.Name {
					src.stack = &ep.Stacks[i]
				}
			}
			for i := range ep.Containers {
				c := &ep.Containers[i]
				if c.Config == nil {
					continue
				}
				if src.stack != nil && c.Config.Labels["com.docker.compose.project"] == item.Name {
					src.containers = append(src.containers, *c)
				}
				if item.Kind == "container" && strings.TrimPrefix(c.Name, "/") == item.Name {
					src.container = c
					src.containers = []types.ContainerJSON{*c}
				}
			}
			return buildItem(p.inv, src, existing, opts), nil
		}
	}
	return nil, fmt.Errorf("%s isn't in the plan", key)
}

// buildItem makes an item from its source, with opts applied.
func buildItem(inv *portainer.Inventory, src *itemSource, existing Existing, opts Options) *Item {
	item := &Item{
		Endpoint:   src.ep.Endpoint.Name,
		Status:     StatusReady,
		SecretKeys: []string{},
		secrets:    map[string]string{},
		Containers: []ContainerRef{},
		Volumes:    []VolumeRef{},
		Binds:      []BindRef{},
		Hostnames:  []HostnameRef{},
		Changes:    []string{},
		Warnings:   []string{},
	}
	if src.stack != nil {
		item.Kind, item.Name = "stack", src.stack.Stack.Name
		item.Project = src.stack.Stack.Name
	} else {
		item.Kind, item.Name = "container", strings.TrimPrefix(src.container.Name, "/")
		item.Project = item.Name
	}
	item.Key = itemKey(inv, src.ep.Endpoint.ID, item.Kind, item.Name)
	item.App, item.Environment = Slug(item.Name), DefaultEnvironment
	if opts.App != "" {
		item.App = opts.App
	}
	if opts.Environment != "" {
		item.Environment = opts.Environment
	}
	if src.match != nil {
		item.Server = src.match.Server
	}
	for _, c := range src.containers {
		ref := ContainerRef{ID: c.ID, Name: strings.TrimPrefix(c.Name, "/"), Image: c.Config.Image}
		ref.Service = c.Config.Labels["com.docker.compose.service"]
		if c.State != nil {
			ref.State = c.State.Status
		}
		item.Containers = append(item.Containers, ref)
	}
	refuse := func(format string, args ...any) {
		item.Status = StatusRefused
		item.Reasons = append(item.Reasons, fmt.Sprintf(format, args...))
	}

	// Already imported: by this import's key, or as the same project on the
	// same server
	for _, e := range existing.Environments {
		a := e.Adoption
		if a == nil {
			continue
		}
		if (a.From == From && a.Key == item.Key) || (e.Server == item.Server && item.Server != "" && a.Project == item.Project) {
			item.Status = StatusImported
			item.ImportedAs = e.App + "/" + e.Name
			item.App, item.Environment = e.App, e.Name
			return item
		}
	}
	for _, c := range src.containers {
		if app := c.Config.Labels["docktrine.app"]; app != "" {
			item.Status = StatusImported
			item.ImportedAs = app + "/" + c.Config.Labels["docktrine.env"]
			return item
		}
	}

	if src.match == nil || src.match.Server == "" {
		problem := "Its Portainer environment isn't a Docktrine node."
		if src.match != nil && src.match.Problem != "" {
			problem = src.match.Problem
		}
		refuse("%s", problem)
	}
	if !namePattern.MatchString(item.App) || !namePattern.MatchString(item.Environment) {
		refuse("App and environment names must be lowercase letters, digits and dashes.")
	}
	for _, e := range existing.Environments {
		if e.App == item.App && e.Name == item.Environment {
			refuse("Docktrine already has an environment %s/%s. Pick another app or environment name.", item.App, item.Environment)
		}
	}

	if src.stack != nil {
		buildStack(src, item, opts, refuse)
	} else {
		buildContainer(src, item, opts, refuse)
	}
	checkSharing(src, item, refuse)

	if item.Status != StatusReady {
		item.Spec = nil
		item.Changes = []string{}
		return item
	}
	if err := item.Spec.Validate(); err != nil {
		refuse("Docktrine can't run what was found: %v", err)
		item.Spec = nil
	}
	return item
}

// splitEnv sorts variables into plain ones and secrets. keys, when set,
// are the secrets a person picked.
func splitEnv(item *Item, vars map[string]string, keys []string) (map[string]string, []string) {
	plain := map[string]string{}
	secretKeys := []string{}
	picked := map[string]bool{}
	for _, k := range keys {
		picked[k] = true
	}
	for k, v := range vars {
		secret := LooksSecret(k, v)
		if keys != nil {
			secret = picked[k]
		}
		if secret && secretKeyRegex.MatchString(k) {
			secretKeys = append(secretKeys, k)
			item.secrets[k] = v
		} else {
			plain[k] = v
		}
	}
	sort.Strings(secretKeys)
	if len(plain) == 0 {
		plain = nil
	}
	item.SecretKeys = secretKeys
	return plain, secretKeys
}

// Secrets are the values of the item's secrets, which the plan never shows.
func (i *Item) Secrets() map[string]string { return i.secrets }

// volumeRefs records the volumes and binds the containers mount, as they
// are. Anonymous volumes are reported by the caller.
func mounts(src *itemSource, item *Item) {
	byName := map[string]*volume.Volume{}
	for _, v := range src.ep.Volumes {
		if v != nil {
			byName[v.Name] = v
		}
	}
	index := map[string]int{}
	for _, c := range src.containers {
		name := strings.TrimPrefix(c.Name, "/")
		for _, m := range c.Mounts {
			switch m.Type {
			case "volume":
				i, ok := index[m.Name]
				if !ok {
					ref := VolumeRef{Name: m.Name, Driver: m.Driver, Anonymous: anonymousName.MatchString(m.Name), Containers: []string{}, Targets: []string{}}
					if v := byName[m.Name]; v != nil {
						ref.CreatedAt, ref.Mountpoint, ref.Driver = v.CreatedAt, v.Mountpoint, v.Driver
					}
					item.Volumes = append(item.Volumes, ref)
					i = len(item.Volumes) - 1
					index[m.Name] = i
				}
				v := &item.Volumes[i]
				if !contains(v.Containers, name) {
					v.Containers = append(v.Containers, name)
				}
				if !contains(v.Targets, m.Destination) {
					v.Targets = append(v.Targets, m.Destination)
				}
			case "bind":
				item.Binds = append(item.Binds, BindRef{Source: m.Source, Target: m.Destination, ReadOnly: !m.RW, Container: name})
			}
		}
	}
}

// checkSharing refuses items whose named volumes other containers use too:
// one environment's backup, restore or purge would reach the other's data.
func checkSharing(src *itemSource, item *Item, refuse func(string, ...any)) {
	mine := map[string]bool{}
	for _, c := range src.containers {
		mine[c.ID] = true
	}
	for _, v := range item.Volumes {
		if v.Anonymous {
			continue
		}
		if deploy.IsDatabaseVolume(v.Name) {
			refuse("The volume %s is a managed database's. Docktrine looks after it there, so it can't be an app's too.", v.Name)
			continue
		}
		others := []string{}
		for _, c := range src.ep.Containers {
			if mine[c.ID] {
				continue
			}
			for _, m := range c.Mounts {
				if m.Type == "volume" && m.Name == v.Name {
					others = append(others, strings.TrimPrefix(c.Name, "/"))
				}
			}
		}
		if len(others) > 0 {
			sort.Strings(others)
			refuse("The volume %s is also used by %s. An environment's backups, restores and purges would reach the other's data, so volumes shared between stacks or containers aren't imported. Give each its own volume first.",
				v.Name, strings.Join(others, ", "))
		}
	}
	// Binds can be shared safely: backups leave them alone
	seen := map[string]bool{}
	for _, b := range item.Binds {
		if seen[b.Source] {
			continue
		}
		seen[b.Source] = true
		for _, c := range src.ep.Containers {
			if mine[c.ID] {
				continue
			}
			for _, m := range c.Mounts {
				if m.Type == "bind" && m.Source == b.Source {
					item.Warnings = append(item.Warnings, fmt.Sprintf("The directory %s is also mounted by %s.", b.Source, strings.TrimPrefix(c.Name, "/")))
				}
			}
		}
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

// envMap reads KEY=value pairs.
func envMap(list []string) map[string]string {
	m := map[string]string{}
	for _, kv := range list {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func cleanHostPath(p string) string {
	return path.Clean(p)
}

func itoa(n int) string { return strconv.Itoa(n) }
