// Package access decides what a signed-in user or API key may do.
//
// Permissions are fine-grained verbs ("apps.deploy", "servers.manage").
// Roles bundle permissions. A grant gives a role to a user or a team on a
// scope: everywhere, one server (and what runs on it), one app, or one
// environment of an app. A user's access is the union of their own grants
// and their teams' grants.
package access

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

type Permission string

const (
	AppsView   Permission = "apps.view"
	AppsDeploy Permission = "apps.deploy"
	// Deploys that reach the node or other apps: privileged containers,
	// host namespaces and paths, the Docker socket, setup commands, other
	// apps' volumes, their own routing labels
	AppsDeployHost Permission = "apps.deploy_host"
	AppsDestroy    Permission = "apps.destroy"
	// From one's own devices on the WireGuard network, open the private
	// services of the environments it's held on
	AppsConnect   Permission = "apps.connect"
	SecretsWrite  Permission = "secrets.write"
	BackupsManage Permission = "backups.manage"

	// Managed databases
	DatabasesView   Permission = "databases.view"
	DatabasesManage Permission = "databases.manage"
	// From one's own devices, with a user of the database
	DatabasesConnect Permission = "databases.connect"
	// psql as the superuser, or being inside its container: every app's data
	DatabasesConsole Permission = "databases.console"
	DatabasesDestroy Permission = "databases.destroy"

	ContainersView    Permission = "containers.view"
	ContainersControl Permission = "containers.control"
	ContainersCreate  Permission = "containers.create"
	ContainersShell   Permission = "containers.shell"

	ServersView   Permission = "servers.view"
	ServersManage Permission = "servers.manage"

	RegistryPull   Permission = "registry.pull"
	RegistryPush   Permission = "registry.push"
	RegistryDelete Permission = "registry.delete"

	// The places that backups of every app go to, and what goes where
	StorageView   Permission = "storage.view"
	StorageManage Permission = "storage.manage"

	UsersManage     Permission = "users.manage"
	KeysManage      Permission = "keys.manage"
	AuditView       Permission = "audit.view"
	ImportRun       Permission = "import.run"
	DashboardView   Permission = "dashboard.view"
	AlertsManage    Permission = "alerts.manage"
	DocktrineUpdate Permission = "docktrine.update"

	// The load balancer, read-only: every route, with its state and
	// traffic, certificates, settings and history. People without it still
	// see the routes of the apps they can view
	RoutesView Permission = "routes.view"
	// Changing it: custom and imported routes, certificates, the migration
	// from NPM, its settings and config history. Not split further: whoever
	// changes routes can already send any hostname anywhere. Includes
	// routes.view (see Expand)
	RoutesManage Permission = "routes.manage"
	// The WireGuard network: seeing its members, and turning it on and
	// moving nodes onto it
	NetworkView   Permission = "network.view"
	NetworkManage Permission = "network.manage"
	// Sending custom and imported routes, or NPM's fall-through, to the
	// WireGuard network, on top of routes.manage
	NetworkRoute Permission = "network.route"
)

// Info describes a permission for people choosing them.
type Info struct {
	ID          Permission `json:"id"`
	Group       string     `json:"group"`
	Label       string     `json:"label"`
	Description string     `json:"description"`
	// Global-only permissions are ignored in grants with a narrower scope
	GlobalOnly bool `json:"global_only"`
	// Applies to: "env" (apps and environments), "container", "server",
	// "app" (images in the built-in registry, by the app they're named for),
	// "database" (managed databases)
	Applies string `json:"applies"`
}

// Catalog lists every permission, in display order: each group together, and
// the groups that only count everywhere last.
var Catalog = []Info{
	{AppsView, "Apps", "View apps", "See environments, deploy history, logs, secret names and backups", false, "env"},
	{AppsDeploy, "Apps", "Deploy", "Deploy, launch, roll back and update environments", false, "env"},
	{AppsDeployHost, "Apps", "Deploy with host access", "Also deploy what reaches the node itself or other apps: privileged containers, host paths and namespaces, the Docker socket, setup commands, other apps' volumes. As powerful as a root shell on the node", false, "env"},
	{AppsConnect, "Apps", "Connect", "From your own devices on the WireGuard network, open the private services of these environments", false, "env"},
	{AppsDestroy, "Apps", "Destroy environments", "Remove an environment, its containers and its routes", false, "env"},
	{SecretsWrite, "Apps", "Change secrets", "Set and delete secret values (nobody can read them back)", false, "env"},
	{BackupsManage, "Apps", "Manage backups", "Take, restore and delete volume backups", false, "env"},

	{DatabasesView, "Databases", "View databases", "See managed databases, how they are and what was done to them", false, "database"},
	{DatabasesManage, "Databases", "Manage databases", "Create, start and stop managed databases, link apps to them, and change their users, extensions and settings", false, "database"},
	{DatabasesConnect, "Databases", "Connect to databases", "From your own devices on the WireGuard network, reach managed databases. Signing in takes a user and password too", false, "database"},
	{DatabasesConsole, "Databases", "Database console", "Open psql in a managed database as its superuser, with every app's data. With the container shell permission, a shell in its container too", false, "database"},
	{DatabasesDestroy, "Databases", "Destroy databases", "Remove a managed database, and delete its data", false, "database"},

	{ContainersView, "Containers", "View containers", "See containers and their details", false, "container"},
	{ContainersControl, "Containers", "Start and stop", "Start, stop and restart containers", false, "container"},
	{ContainersCreate, "Containers", "Create containers", "Run arbitrary containers on a node", false, "server"},
	{ContainersShell, "Containers", "Container shell", "Open a shell inside a container", false, "container"},

	{ServersView, "Nodes", "View nodes", "See nodes and their health", false, "server"},
	{ServersManage, "Nodes", "Manage nodes", "Edit and remove nodes, install ingress, prune images", false, "server"},

	{RegistryPull, "Registry", "Pull images", "See images in the built-in registry and pull them", false, "app"},
	{RegistryPush, "Registry", "Push images", "Push images to the built-in registry", false, "app"},
	{RegistryDelete, "Registry", "Delete images", "Delete tags from the built-in registry; granted everywhere, also free unused space", false, "app"},

	// Global-only from here on
	{RoutesView, "Load balancer", "View every route", "See every route and where it goes, the certificates, and the load balancer's status, settings and history. Without it, people see the routes of their own apps", true, ""},
	{RoutesManage, "Load balancer", "Manage routes", "Add, change and delete custom routes to any address the gateway reaches, upload certificates, import from NPM, move hostnames between NPM and the load balancer, change its settings and revert its config. Includes viewing every route", true, ""},
	{NetworkRoute, "Load balancer", "Route to the private network", "Send a route's traffic to machines on the WireGuard network, which aren't public", true, ""},

	{NetworkView, "Network", "View the network", "See the private WireGuard network: its members, their addresses, status, last handshake and endpoint", true, ""},
	{NetworkManage, "Network", "Manage the network", "Turn the private WireGuard network on and off, move nodes onto it and off it, rotate keys", true, ""},

	{StorageView, "Storage", "View destinations", "See the places that backups are kept in besides the apps' own nodes: their addresses and buckets, whether they work and what goes there. Without it, people see the names of those that their own apps use", true, ""},
	{StorageManage, "Storage", "Manage destinations", "Add, change and remove places for backups, and choose where every app's backups go. A node's disk also takes managing that node", true, ""},

	{UsersManage, "Administration", "Manage access", "Invite, suspend and remove users; manage teams, roles and grants", true, ""},
	{KeysManage, "Administration", "Manage all API keys", "See, renew, limit and revoke every user's API keys, and set how long new ones last", true, ""},
	{AuditView, "Administration", "Read the audit log", "Search and export the access audit log", true, ""},
	{DashboardView, "Administration", "See the dashboard", "See every node, deploy, backup and sign-in at a glance, with usage history", true, ""},
	{AlertsManage, "Administration", "Manage alert channels", "Choose where alerts are sent, such as a webhook, Discord, Slack or email, and set the heartbeat. A channel can be told about every app, route and node", true, ""},
	{DocktrineUpdate, "Administration", "Update Docktrine", "See whether a new Docktrine release is out and install it now", true, ""},
	{ImportRun, "Administration", "Import from other tools", "Read another tool such as Portainer and take over what it runs, on any node", true, ""},
}

var catalogByID = func() map[Permission]Info {
	m := map[Permission]Info{}
	for _, p := range Catalog {
		m[p.ID] = p
	}
	return m
}()

func Known(p Permission) bool {
	_, ok := catalogByID[p]
	return ok
}

func GlobalOnly(p Permission) bool {
	return catalogByID[p].GlobalOnly
}

// implied are the permissions that come with another. routes.view was split
// from routes.manage, and roles saved before that only have the latter.
var implied = map[Permission][]Permission{
	RoutesManage:  {RoutesView},
	StorageManage: {StorageView},
}

// Expand adds the permissions that come with the ones given, so a role
// saved before one was split keeps everything it allowed.
func Expand(perms []Permission) []Permission {
	out := slices.Clone(perms)
	for _, p := range perms {
		for _, q := range implied[p] {
			if !slices.Contains(out, q) {
				out = append(out, q)
			}
		}
	}
	return out
}

// Built-in roles. Their permissions live in code so new permissions reach
// them on upgrade; they can't be edited or deleted.
const (
	RoleViewer   = "viewer"
	RoleDeployer = "deployer"
	RoleAdmin    = "admin"
)

// Neither the viewer nor the deployer has routes.view: both see their apps'
// routes without it, and the rest (custom routes' internal addresses, who
// may connect, the settings) is nothing an upgrade should start showing to
// everyone who already has these roles. A custom role can give it.
var viewerPerms = []Permission{AppsView, DatabasesView, ContainersView, ServersView, RegistryPull}

var deployerPerms = append(append([]Permission{}, viewerPerms...),
	AppsDeploy, AppsConnect, AppsDestroy, SecretsWrite, BackupsManage,
	DatabasesManage, DatabasesConnect, DatabasesConsole, DatabasesDestroy,
	ContainersControl, ContainersCreate, ContainersShell, RegistryPush, NetworkView)

// BuiltinPermissions returns a built-in role's permissions, or nil.
func BuiltinPermissions(role string) []Permission {
	switch role {
	case RoleViewer:
		return viewerPerms
	case RoleDeployer:
		return deployerPerms
	case RoleAdmin:
		all := make([]Permission, len(Catalog))
		for i, p := range Catalog {
			all[i] = p.ID
		}
		return all
	}
	return nil
}

var Builtins = []struct{ Name, Description string }{
	{RoleViewer, "Sees apps, logs, databases, containers, nodes and images"},
	{RoleDeployer, "Also deploys, rolls back, sets secrets, manages backups and databases, opens container shells and pushes images"},
	{RoleAdmin, "Everything, including nodes, deleting images, access and the audit log"},
}

// Resource is what an action touches. Empty fields are unknown or not
// applicable: a server has only Server; an environment has App, Env and
// usually Server; a container belonging to an environment has all three;
// an image in the built-in registry has only App; a managed database has
// Database, and Server where an instance of it runs.
type Resource struct {
	Server   string
	App      string
	Env      string
	Database string
}

// Scope is where a grant applies.
type Scope struct {
	// "global", "server", "app", "env" or "db"
	Kind     string `json:"kind"`
	Server   string `json:"server,omitempty"`
	App      string `json:"app,omitempty"`
	Env      string `json:"env,omitempty"`
	Database string `json:"database,omitempty"`
}

var Global = Scope{Kind: "global"}

var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// ParseScope reads "*", "node:<name>" (or the older "server:<name>"), "app:<name>", "env:<app>/<env>" or "db:<name>".
func ParseScope(s string) (Scope, error) {
	s = strings.TrimSpace(s)
	if s == "*" || s == "" || s == "global" {
		return Global, nil
	}
	kind, rest, ok := strings.Cut(s, ":")
	if !ok {
		return Scope{}, fmt.Errorf("unknown scope %q", s)
	}
	bad := func() (Scope, error) {
		return Scope{}, fmt.Errorf("scope %q: names use letters, digits, dots, dashes and underscores", s)
	}
	switch kind {
	case "node", "server": // server: is the old name
		if !namePattern.MatchString(rest) {
			return bad()
		}
		return Scope{Kind: "server", Server: rest}, nil
	case "app":
		if !namePattern.MatchString(rest) {
			return bad()
		}
		return Scope{Kind: "app", App: rest}, nil
	case "env":
		app, env, ok := strings.Cut(rest, "/")
		if !ok || !namePattern.MatchString(app) || !namePattern.MatchString(env) {
			return Scope{}, fmt.Errorf("scope %q: use env:<app>/<environment>", s)
		}
		return Scope{Kind: "env", App: app, Env: env}, nil
	case "db":
		if !namePattern.MatchString(rest) {
			return bad()
		}
		return Scope{Kind: "db", Database: rest}, nil
	}
	return Scope{}, fmt.Errorf("unknown scope kind %q (use *, node:, app:, env: or db:)", kind)
}

func (s Scope) String() string {
	switch s.Kind {
	case "server":
		return "server:" + s.Server
	case "app":
		return "app:" + s.App
	case "env":
		return "env:" + s.App + "/" + s.Env
	case "db":
		return "db:" + s.Database
	}
	return "*"
}

func (s Scope) IsGlobal() bool { return s.Kind == "global" || s.Kind == "" }

// Covers reports whether the scope includes the resource. A server scope
// covers the server and everything on it; app and env scopes cover only
// that app's environments and their containers, whatever server they run on;
// a db scope covers only that managed database, wherever it runs.
func (s Scope) Covers(r Resource) bool {
	switch s.Kind {
	case "global", "":
		return true
	case "server":
		return r.Server != "" && r.Server == s.Server
	case "app":
		return r.App != "" && r.App == s.App
	case "env":
		return r.App != "" && r.App == s.App && r.Env == s.Env
	case "db":
		return r.Database != "" && r.Database == s.Database
	}
	return false
}

// Grant is one role on one scope, as it applies to a user.
type Grant struct {
	Scope       Scope        `json:"scope"`
	Role        string       `json:"role"`
	Permissions []Permission `json:"permissions"`
	// Set when the grant comes through a team
	Team string `json:"team,omitempty"`
}

// Set is everything a principal may do.
type Set struct {
	// Everything, everywhere: ownerless API keys
	All    bool    `json:"all"`
	Grants []Grant `json:"grants"`
}

// Everything is the access of ownerless API keys.
func Everything() *Set { return &Set{All: true, Grants: []Grant{}} }

func (g *Grant) has(p Permission) bool {
	if !g.Scope.IsGlobal() && GlobalOnly(p) {
		return false
	}
	// An app is on no database: such a grant doesn't count as having these
	// somewhere either
	if (g.Scope.Kind == "app" || g.Scope.Kind == "env") && catalogByID[p].Applies == "database" {
		return false
	}
	for _, q := range g.Permissions {
		if q == p {
			return true
		}
	}
	return false
}

// Can reports whether the permission is held on the resource.
func (s *Set) Can(p Permission, r Resource) bool {
	if s == nil {
		return false
	}
	if s.All {
		return true
	}
	for i := range s.Grants {
		if s.Grants[i].has(p) && s.Grants[i].Scope.Covers(r) {
			return true
		}
	}
	return false
}

// CanGlobally reports whether the permission is held everywhere.
func (s *Set) CanGlobally(p Permission) bool {
	if s == nil {
		return false
	}
	if s.All {
		return true
	}
	for i := range s.Grants {
		if s.Grants[i].Scope.IsGlobal() && s.Grants[i].has(p) {
			return true
		}
	}
	return false
}

// Admin reports whether every permission is held everywhere.
func (s *Set) Admin() bool {
	for _, info := range Catalog {
		if !s.CanGlobally(info.ID) {
			return false
		}
	}
	return true
}

// CanAnywhere reports whether the permission is held on any scope at all.
func (s *Set) CanAnywhere(p Permission) bool {
	if s == nil {
		return false
	}
	if s.All {
		return true
	}
	for i := range s.Grants {
		if s.Grants[i].has(p) {
			return true
		}
	}
	return false
}

// CanDeployTo reports whether the server may be chosen as a deploy target:
// a global or server grant on it, or any app or environment grant (those
// follow the app to whatever server it runs on).
func (s *Set) CanDeployTo(server string) bool {
	if s == nil {
		return false
	}
	if s.All {
		return true
	}
	for i := range s.Grants {
		g := &s.Grants[i]
		if !g.has(AppsDeploy) {
			continue
		}
		if g.Scope.Kind == "app" || g.Scope.Kind == "env" || g.Scope.Covers(Resource{Server: server}) {
			return true
		}
	}
	return false
}

// Permissions lists the distinct permissions held anywhere, sorted.
func (s *Set) Permissions() []Permission {
	if s == nil {
		return nil
	}
	seen := map[Permission]bool{}
	for _, info := range Catalog {
		if s.CanAnywhere(info.ID) {
			seen[info.ID] = true
		}
	}
	out := make([]Permission, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Summary is a short label for the broadest access held, like the old
// single role: the highest built-in role granted everywhere, else "custom",
// else "none".
func (s *Set) Summary() string {
	if s == nil {
		return "none"
	}
	if s.All {
		return RoleAdmin
	}
	best := ""
	rank := map[string]int{RoleViewer: 1, RoleDeployer: 2, RoleAdmin: 3}
	for _, g := range s.Grants {
		if g.Scope.IsGlobal() && rank[g.Role] > rank[best] {
			best = g.Role
		}
	}
	if best != "" {
		return best
	}
	if len(s.Grants) > 0 {
		return "custom"
	}
	return "none"
}

// reaches is what each kind of scope covers, by what permissions apply to.
var reaches = map[string][]string{
	"server": {"env", "container", "server", "database"},
	"app":    {"env", "container", "app"},
	"env":    {"env", "container"},
	"db":     {"database"},
}

// AppliesAt reports whether a permission does anything in a grant on this
// kind of scope. Containers.create, say, is checked on a server, which an
// app scope never covers. The web UI mirrors it (appliesAt in access.ts).
func AppliesAt(p Permission, kind string) bool {
	if kind == "" || kind == "global" {
		return true
	}
	info, ok := catalogByID[p]
	if !ok || info.GlobalOnly {
		return false
	}
	for _, a := range reaches[kind] {
		if a == info.Applies {
			return true
		}
	}
	return false
}
