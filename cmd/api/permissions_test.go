package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/handlers"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/alerts"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/lb/gateway"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/Zeptile/docktrine/internal/managed/postgres"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/npm"
	"github.com/Zeptile/docktrine/internal/registry"
	"github.com/Zeptile/docktrine/internal/secrets"
	"github.com/Zeptile/docktrine/internal/selfupdate"
	"github.com/Zeptile/docktrine/internal/wgnet"
	"github.com/gofiber/fiber/v2"
)

// Who may use every endpoint and MCP tool. A new one without a line here
// fails TestEveryEndpointHasAPermission: decide, then write it down.
//
// Where the permission is checked:
//
//	public      nobody signs in (or a one-time token does)
//	signed-in   anyone with a session or key, for themselves or public facts
//	middleware  in api.go, before the handler
//	handler     in the handler: it depends on the body, or on what's found
//
// What people get: yes; no (403, naming the permission); own (only what
// belongs to the apps they can see: the rest is left out of lists, and 403
// or 404 by name). The viewer and the deployer have their role everywhere,
// scoped is a deployer on app shop only. An admin gets everything.
type endpoint struct {
	route    string
	perm     access.Permission
	where    string
	viewer   string
	deployer string
	scoped   string
	// What the handler checks on top of the middleware
	also string
}

const (
	public   = "public"
	signedIn = "signed-in"
	guard    = "middleware"
	inside   = "handler"
)

var endpoints = []endpoint{
	// Before signing in
	{"GET /api/auth/status", "", public, "yes", "yes", "yes", ""},
	{"POST /api/auth/login", "", public, "yes", "yes", "yes", ""},
	{"POST /api/auth/code", "", public, "yes", "yes", "yes", "a pending sign-in's cookie"},
	{"DELETE /api/auth/code", "", public, "yes", "yes", "yes", ""},
	{"POST /api/auth/passkey/options", "", public, "yes", "yes", "yes", ""},
	{"POST /api/auth/passkey", "", public, "yes", "yes", "yes", "the passkey, and the cookie with its challenge"},
	{"POST /api/auth/enrol/totp", "", public, "yes", "yes", "yes", "a pending sign-in's cookie"},
	{"POST /api/auth/enrol/totp/confirm", "", public, "yes", "yes", "yes", "a pending sign-in's cookie"},
	{"POST /api/auth/enrol/passkey", "", public, "yes", "yes", "yes", "a pending sign-in's cookie"},
	{"POST /api/auth/enrol/passkey/confirm", "", public, "yes", "yes", "yes", "a pending sign-in's cookie"},
	{"POST /api/auth/logout", "", public, "yes", "yes", "yes", ""},
	{"GET /api/auth/invite/:token", "", public, "yes", "yes", "yes", "the invite's token"},
	{"POST /api/auth/invite/:token", "", public, "yes", "yes", "yes", "the invite's token"},
	{"GET /join/:token", "", public, "yes", "yes", "yes", "the join's token"},
	{"GET /api/join/:token", "", public, "yes", "yes", "yes", "the join's token"},
	{"POST /api/join/:token", "", public, "yes", "yes", "yes", "the join's token"},
	{"POST /api/join/:token/network", "", public, "yes", "yes", "yes", "the join's token"},
	{"GET /cli.sh", "", public, "yes", "yes", "yes", ""},
	{"GET /cli.ps1", "", public, "yes", "yes", "yes", ""},
	{"GET /cli/:file", "", public, "yes", "yes", "yes", ""},
	{"GET /api/version", "", public, "yes", "yes", "yes", ""},
	{"GET /api/docs/*", "", public, "yes", "yes", "yes", ""},
	{"GET /api/swagger/*", "", public, "yes", "yes", "yes", ""},
	// An API key, then each tool's own endpoint
	{"POST /mcp", "", public, "yes", "yes", "yes", "an API key; see mcpTools"},

	// Oneself, and reference data
	{"GET /api/me", "", signedIn, "yes", "yes", "yes", ""},
	{"PATCH /api/me", "", signedIn, "yes", "yes", "yes", ""},
	{"PUT /api/me/password", "", signedIn, "yes", "yes", "yes", ""},
	{"POST /api/me/confirm", "", signedIn, "yes", "yes", "yes", "a browser session, not a key"},
	{"POST /api/me/totp", "", signedIn, "yes", "yes", "yes", "a browser session, not a key"},
	{"POST /api/me/totp/confirm", "", signedIn, "yes", "yes", "yes", "a browser session, not a key"},
	{"POST /api/me/totp/off", "", signedIn, "yes", "yes", "yes", "a browser session, not a key"},
	{"POST /api/me/recovery-codes", "", signedIn, "yes", "yes", "yes", "a browser session, not a key"},
	{"POST /api/me/passkeys/options", "", signedIn, "yes", "yes", "yes", "a browser session, not a key"},
	{"POST /api/me/passkeys", "", signedIn, "yes", "yes", "yes", "a browser session, not a key"},
	{"POST /api/me/passkeys/confirm", "", signedIn, "yes", "yes", "yes", "a browser session, not a key"},
	{"POST /api/me/passkeys/:id/remove", "", signedIn, "yes", "yes", "yes", "a browser session, not a key"},
	{"GET /api/permissions", "", signedIn, "yes", "yes", "yes", ""},
	{"GET /api/roles", "", signedIn, "yes", "yes", "yes", ""},
	{"GET /api/config", "", signedIn, "yes", "yes", "yes", ""},
	{"GET /api/system/notice", "", signedIn, "yes", "yes", "yes", "whether an update is about to stop Docktrine"},
	{"GET /api/changelog", "", signedIn, "yes", "yes", "yes", "docktrine.update for releases newer than this one"},
	{"GET /api/firewall/patches", "", signedIn, "yes", "yes", "yes", "the virtual patches the gateway runs: public facts"},
	{"GET /api/firewall/patch-set", "", signedIn, "yes", "yes", "yes", "which public patch set runs, and what it changed"},
	// One's own keys; keys.manage for everyone's
	{"GET /api/keys/", "", signedIn, "yes", "yes", "yes", "keys.manage for others' keys"},
	{"POST /api/keys/", "", signedIn, "yes", "yes", "yes", ""},
	{"GET /api/keys/settings", "", signedIn, "yes", "yes", "yes", ""},
	{"PATCH /api/keys/settings", access.KeysManage, guard, "no", "no", "no", ""},
	{"PATCH /api/keys/:id", "", signedIn, "yes", "yes", "yes", "keys.manage for others' keys"},
	{"DELETE /api/keys/:id", "", signedIn, "yes", "yes", "yes", "keys.manage for others' keys"},
	{"GET /api/approvals/:id", "", signedIn, "own", "own", "own", "the key that asked, and its owner's browser session"},
	{"POST /api/approvals/:id/approve", "", signedIn, "yes", "yes", "yes", "the browser session of the key's owner, not a key"},
	{"POST /api/approvals/:id/deny", "", signedIn, "yes", "yes", "yes", "the browser session of the key's owner, not a key"},
	{"GET /api/audit/", "", signedIn, "yes", "yes", "yes", "audit.view for others' events"},
	{"GET /api/audit/export", "", signedIn, "yes", "yes", "yes", "audit.view for others' events"},

	// Administration
	{"GET /api/audit/stats", access.AuditView, guard, "no", "no", "no", ""},
	{"GET /api/audit/verify", access.AuditView, guard, "no", "no", "no", ""},
	{"GET /api/dashboard", access.DashboardView, guard, "no", "no", "no", ""},
	{"GET /api/users/", access.UsersManage, guard, "no", "no", "no", ""},
	{"POST /api/users/", access.UsersManage, guard, "no", "no", "no", ""},
	{"GET /api/users/settings", access.UsersManage, guard, "no", "no", "no", ""},
	{"PATCH /api/users/settings", access.UsersManage, guard, "no", "no", "no", "a browser session, not a key"},
	{"GET /api/users/:id", access.UsersManage, guard, "no", "no", "no", ""},
	{"PATCH /api/users/:id", access.UsersManage, guard, "no", "no", "no", ""},
	{"DELETE /api/users/:id", access.UsersManage, guard, "no", "no", "no", ""},
	{"POST /api/users/:id/reset", access.UsersManage, guard, "no", "no", "no", ""},
	{"POST /api/users/:id/suspend", access.UsersManage, guard, "no", "no", "no", ""},
	{"POST /api/users/:id/reinstate", access.UsersManage, guard, "no", "no", "no", ""},
	{"POST /api/users/:id/grants", access.UsersManage, guard, "no", "no", "no", ""},
	{"DELETE /api/grants/:id", access.UsersManage, guard, "no", "no", "no", ""},
	{"GET /api/teams/", access.UsersManage, guard, "no", "no", "no", ""},
	{"POST /api/teams/", access.UsersManage, guard, "no", "no", "no", ""},
	{"PATCH /api/teams/:id", access.UsersManage, guard, "no", "no", "no", ""},
	{"DELETE /api/teams/:id", access.UsersManage, guard, "no", "no", "no", ""},
	{"POST /api/teams/:id/members", access.UsersManage, guard, "no", "no", "no", ""},
	{"DELETE /api/teams/:id/members/:user", access.UsersManage, guard, "no", "no", "no", ""},
	{"POST /api/teams/:id/grants", access.UsersManage, guard, "no", "no", "no", ""},
	{"POST /api/roles/", access.UsersManage, guard, "no", "no", "no", ""},
	{"PUT /api/roles/:id", access.UsersManage, guard, "no", "no", "no", ""},
	{"DELETE /api/roles/:id", access.UsersManage, guard, "no", "no", "no", ""},
	{"GET /api/system/update", access.DocktrineUpdate, guard, "no", "no", "no", ""},
	{"POST /api/system/update", access.DocktrineUpdate, guard, "no", "no", "no", ""},
	{"POST /api/system/update/check", access.DocktrineUpdate, guard, "no", "no", "no", ""},
	{"POST /api/import/portainer/analyze", access.ImportRun, guard, "no", "no", "no", ""},
	{"POST /api/import/portainer/apply", access.ImportRun, guard, "no", "no", "no", "apps.deploy_host for stacks that need it"},
	{"GET /api/import/runs", access.ImportRun, guard, "no", "no", "no", ""},
	{"GET /api/import/runs/:id", access.ImportRun, guard, "no", "no", "no", ""},

	// Containers
	{"GET /api/containers/", access.ContainersView, inside, "yes", "yes", "own", ""},
	{"GET /api/containers/:id", access.ContainersView, guard, "yes", "yes", "own", ""},
	{"POST /api/containers/start/:id", access.ContainersControl, guard, "no", "yes", "own", ""},
	{"POST /api/containers/stop/:id", access.ContainersControl, guard, "no", "yes", "own", ""},
	{"POST /api/containers/restart/:id", access.ContainersControl, guard, "no", "yes", "own", ""},
	{"POST /api/containers/create", access.ContainersCreate, guard, "no", "yes", "no", "apps.deploy_host with volumes"},
	{"GET /api/containers/:id/shell", access.ContainersShell, guard, "no", "yes", "own", "apps.deploy_host when it reaches the node"},

	// Nodes. A deployer on an app may pick any node to deploy it to, so
	// they're all visible to one
	{"GET /api/nodes/", access.ServersView, inside, "yes", "yes", "yes", ""},
	{"GET /api/nodes/:name", access.ServersView, guard, "yes", "yes", "yes", ""},
	{"GET /api/nodes/:name/health", access.ServersView, guard, "yes", "yes", "yes", ""},
	{"POST /api/nodes/", access.ServersManage, guard, "no", "no", "no", ""},
	{"PUT /api/nodes/:name", access.ServersManage, guard, "no", "no", "no", "everywhere, to change its address"},
	{"DELETE /api/nodes/:name", access.ServersManage, guard, "no", "no", "no", ""},
	{"PUT /api/nodes/:name/labels", access.ServersManage, guard, "no", "no", "no", ""},
	{"POST /api/nodes/:name/ingress", access.ServersManage, guard, "no", "no", "no", ""},
	{"POST /api/nodes/:name/prune", access.ServersManage, guard, "no", "no", "no", ""},
	{"GET /api/nodes/:name/isolation", access.ServersManage, guard, "no", "no", "no", "the report names every app on the node"},
	{"PUT /api/nodes/:name/isolation", access.ServersManage, guard, "no", "no", "no", ""},
	{"GET /api/nodes/:name/host-ports", access.ServersManage, guard, "no", "no", "no", "the report names every app on the node"},
	{"PUT /api/nodes/:name/host-ports", access.ServersManage, guard, "no", "no", "no", ""},
	{"GET /api/nodes/:name/minimum", access.ServersManage, guard, "no", "no", "no", "it names the apps below it"},
	{"GET /api/nodes/:name/checks", access.ServersManage, guard, "no", "no", "no", "it says what's weak there"},
	{"GET /api/nodes/:name/container-checks", access.ServersManage, guard, "no", "no", "no", "it names what runs on the node"},
	{"POST /api/nodes/:name/container-checks/accept", access.ServersManage, guard, "no", "no", "no", ""},
	{"DELETE /api/nodes/:name/container-checks/accept/:container", access.ServersManage, guard, "no", "no", "no", ""},
	{"GET /api/gateway/checks", access.ServersManage, guard, "no", "no", "no", ""},
	{"PUT /api/nodes/:name/minimum", access.ServersManage, guard, "no", "no", "no", "also apps.deploy_host to lower it, which asks to confirm"},
	{"GET /api/joins/", access.ServersManage, guard, "no", "no", "no", ""},
	{"GET /api/joins/defaults", access.ServersManage, guard, "no", "no", "no", ""},
	{"POST /api/joins/", access.ServersManage, guard, "no", "no", "no", ""},
	{"GET /api/joins/:id", access.ServersManage, guard, "no", "no", "no", ""},
	{"DELETE /api/joins/:id", access.ServersManage, guard, "no", "no", "no", ""},

	// The registry: held on any app, then filtered by repository
	{"GET /api/registry/", access.RegistryPull, guard, "yes", "yes", "yes", "only their repositories"},
	{"GET /api/registry/repos", access.RegistryPull, guard, "yes", "yes", "yes", "only their repositories"},
	{"GET /api/registry/tags", access.RegistryPull, guard, "yes", "yes", "yes", "only their repositories"},
	{"DELETE /api/registry/tags", access.RegistryDelete, guard, "no", "no", "no", "on the repository's app"},
	{"POST /api/registry/gc", access.RegistryDelete, guard, "no", "no", "no", ""},

	// Deploying
	{"GET /api/deployments/", access.AppsView, inside, "yes", "yes", "own", ""},
	{"GET /api/deployments/:id", access.AppsView, inside, "yes", "yes", "own", ""},
	{"POST /api/deployments/", access.AppsDeploy, guard, "no", "yes", "yes", "on the app and node; apps.deploy_host for what reaches the node"},
	{"POST /api/stacks/inspect", access.AppsDeploy, guard, "no", "yes", "yes", ""},
	{"GET /api/images/inspect", access.AppsDeploy, guard, "no", "yes", "yes", ""},
	{"POST /api/launch/preflight", access.AppsDeploy, guard, "no", "yes", "yes", "on the node"},
	{"GET /api/catalog", access.AppsDeploy, guard, "no", "yes", "yes", ""},
	{"GET /api/dns/check", access.AppsDeploy, guard, "no", "yes", "yes", ""},

	// Apps
	{"GET /api/apps/", access.AppsView, inside, "yes", "yes", "own", ""},
	{"GET /api/apps/:app/:env", access.AppsView, guard, "yes", "yes", "own", ""},
	{"DELETE /api/apps/:app/:env", access.AppsDestroy, guard, "no", "yes", "own", ""},
	{"GET /api/apps/:app/:env/security", access.AppsView, guard, "yes", "yes", "own", ""},
	{"POST /api/apps/:app/:env/security/try", access.AppsDeploy, guard, "no", "yes", "own", "on every node it runs on"},
	{"GET /api/apps/:app/:env/quarantine", access.AppsView, guard, "yes", "yes", "own", ""},
	{"POST /api/apps/:app/:env/quarantine", access.ContainersControl, guard, "no", "yes", "own", "on every node it runs on"},
	{"POST /api/apps/:app/:env/quarantine/lift", access.ContainersControl, guard, "no", "yes", "own", "also apps.deploy to deploy it again; asks to confirm"},
	{"GET /api/apps/:app/:env/logs", access.AppsView, guard, "yes", "yes", "own", ""},
	{"GET /api/apps/:app/:env/findings", access.AppsView, guard, "yes", "yes", "own", ""},
	{"GET /api/apps/:app/:env/hold", access.AppsView, guard, "yes", "yes", "own", ""},
	{"PUT /api/apps/:app/:env/hold", access.AppsDeploy, guard, "no", "yes", "own", ""},
	{"POST /api/apps/:app/:env/hold/accept", access.AppsDeploy, guard, "no", "yes", "own", "who, why and until when in the audit log"},
	{"DELETE /api/apps/:app/:env/hold/accept/:vuln", access.AppsDeploy, guard, "no", "yes", "own", ""},
	{"POST /api/apps/:app/:env/rollback", access.AppsDeploy, guard, "no", "yes", "own", "apps.deploy_host for what reaches the node"},
	{"POST /api/apps/:app/:env/scale", access.AppsDeploy, guard, "no", "yes", "own", "on every node it goes to"},
	{"POST /api/apps/:app/:env/update", access.AppsDeploy, guard, "no", "yes", "own", "apps.deploy_host for what reaches the node"},
	{"POST /api/apps/:app/:env/update/check", access.AppsDeploy, guard, "no", "yes", "own", ""},
	{"POST /api/apps/:app/:env/links/approve", access.AppsDeploy, guard, "no", "yes", "own", "the provider's; who and what changed in the audit log"},
	{"POST /api/apps/:app/:env/links/revoke", access.AppsDeploy, guard, "no", "yes", "own", "the provider's; who and what changed in the audit log"},
	{"DELETE /api/apps/:app/:env/links", access.AppsDeploy, guard, "no", "yes", "own", "the provider's; who and what changed in the audit log"},
	{"GET /api/links", access.AppsView, inside, "yes", "yes", "own", "links one side of which they see; decisions of providers they see"},
	{"GET /api/apps/:app/:env/secrets", access.AppsView, guard, "yes", "yes", "own", ""},
	{"PUT /api/apps/:app/:env/secrets", access.SecretsWrite, guard, "no", "yes", "own", ""},
	{"DELETE /api/apps/:app/:env/secrets/:key", access.SecretsWrite, guard, "no", "yes", "own", ""},
	{"GET /api/apps/:app/:env/backups", access.AppsView, guard, "yes", "yes", "own", ""},
	{"POST /api/apps/:app/:env/backups", access.BackupsManage, guard, "no", "yes", "own", ""},
	{"PUT /api/apps/:app/:env/backups/places", access.BackupsManage, guard, "no", "yes", "own", ""},
	{"GET /api/storage/destinations", access.StorageView, guard, "no", "no", "no", ""},
	{"POST /api/storage/destinations", access.StorageManage, guard, "no", "no", "no", "servers.manage on the node, for its disk"},
	{"PATCH /api/storage/destinations/:name", access.StorageManage, guard, "no", "no", "no", ""},
	{"POST /api/storage/destinations/:name/check", access.StorageManage, guard, "no", "no", "no", ""},
	{"DELETE /api/storage/destinations/:name", access.StorageManage, guard, "no", "no", "no", ""},
	{"GET /api/storage/backups", access.AppsView, inside, "yes", "yes", "own", "only the environments they can see"},
	{"PUT /api/storage/backups/places", access.StorageManage, guard, "no", "no", "no", ""},
	{"POST /api/apps/:app/:env/backups/:id/restore", access.BackupsManage, guard, "no", "yes", "own", "apps.deploy_host for what reaches the node"},
	{"DELETE /api/apps/:app/:env/backups/:id", access.BackupsManage, guard, "no", "yes", "own", ""},

	// Managed databases. An app grant covers none
	{"GET /api/databases/", access.DatabasesView, inside, "yes", "yes", "own", ""},
	{"GET /api/databases/options", access.DatabasesManage, guard, "no", "yes", "no", "public facts, for who may create one"},
	{"POST /api/databases/preflight", access.DatabasesManage, inside, "no", "yes", "no", "on the node and name in the body"},
	{"POST /api/databases/", access.DatabasesManage, inside, "no", "yes", "no", "on the node and name in the body"},
	{"GET /api/databases/:name", access.DatabasesView, guard, "yes", "yes", "no", ""},
	{"POST /api/databases/:name/start", access.DatabasesManage, guard, "no", "yes", "no", ""},
	{"POST /api/databases/:name/stop", access.DatabasesManage, guard, "no", "yes", "no", ""},
	{"POST /api/databases/:name/restart", access.DatabasesManage, guard, "no", "yes", "no", ""},
	{"POST /api/databases/:name/upgrade/preflight", access.DatabasesManage, guard, "no", "yes", "no", ""},
	{"POST /api/databases/:name/upgrade", access.DatabasesManage, guard, "no", "yes", "no", ""},
	{"POST /api/databases/:name/replicas/preflight", access.DatabasesManage, guard, "no", "yes", "no", "also on the new node"},
	{"POST /api/databases/:name/replicas", access.DatabasesManage, guard, "no", "yes", "no", "also on the new node"},
	{"POST /api/databases/:name/replicas/:number/rebuild", access.DatabasesManage, guard, "no", "yes", "no", ""},
	{"POST /api/databases/:name/replicas/:number/promote/preflight", access.DatabasesManage, guard, "no", "yes", "no", "also on the replica's node"},
	{"POST /api/databases/:name/replicas/:number/promote", access.DatabasesManage, guard, "no", "yes", "no", "also on the replica's node; databases.destroy by force, which asks to confirm"},
	{"DELETE /api/databases/:name/replicas/:number", access.DatabasesManage, guard, "no", "yes", "no", "databases.destroy for what an old primary has left, which asks to confirm"},
	{"GET /api/databases/:name/settings", access.DatabasesView, guard, "yes", "yes", "no", ""},
	{"POST /api/databases/:name/settings/preflight", access.DatabasesManage, guard, "no", "yes", "no", ""},
	{"PATCH /api/databases/:name/settings", access.DatabasesManage, guard, "no", "yes", "no", ""},
	{"GET /api/databases/:name/contents", access.DatabasesView, guard, "yes", "yes", "no", ""},
	{"POST /api/databases/:name/databases", access.DatabasesManage, guard, "no", "yes", "no", ""},
	{"PATCH /api/databases/:name/databases/:inner", access.DatabasesManage, guard, "no", "yes", "no", ""},
	{"DELETE /api/databases/:name/databases/:inner", access.DatabasesDestroy, guard, "no", "yes", "no", "asks to confirm, except for a dry run"},
	{"POST /api/databases/:name/users", access.DatabasesManage, guard, "no", "yes", "no", "the answer has the new password"},
	{"POST /api/databases/:name/users/:login/password", access.DatabasesManage, guard, "no", "yes", "no", "the answer has the new password"},
	{"PATCH /api/databases/:name/users/:login", access.DatabasesManage, guard, "no", "yes", "no", ""},
	{"DELETE /api/databases/:name/users/:login", access.DatabasesManage, guard, "no", "yes", "no", ""},
	{"GET /api/databases/:name/monitoring", access.DatabasesView, guard, "yes", "yes", "no", "queries come without their values"},
	{"PATCH /api/databases/:name/alerts", access.DatabasesManage, guard, "no", "yes", "no", ""},
	{"GET /api/databases/:name/logs", access.DatabasesView, guard, "yes", "yes", "no", ""},
	{"GET /api/databases/:name/console", access.DatabasesConsole, guard, "no", "yes", "no", "asks to confirm; checked again in the socket"},
	{"GET /api/databases/:name/snapshots", access.DatabasesView, guard, "yes", "yes", "no", ""},
	{"POST /api/databases/:name/snapshots", access.DatabasesManage, guard, "no", "yes", "no", ""},
	{"PUT /api/databases/:name/snapshots", access.DatabasesManage, guard, "no", "yes", "no", ""},
	{"PUT /api/databases/:name/snapshots/s3", access.DatabasesManage, guard, "no", "yes", "no", "the answer has a new one's encryption key"},
	{"POST /api/databases/:name/snapshots/s3/confirm", access.DatabasesManage, guard, "no", "yes", "no", ""},
	{"POST /api/databases/:name/snapshots/s3/test", access.DatabasesManage, guard, "no", "yes", "no", ""},
	{"DELETE /api/databases/:name/snapshots/s3", access.DatabasesManage, guard, "no", "yes", "no", ""},
	{"POST /api/databases/:name/restore/preflight", access.DatabasesManage, guard, "no", "yes", "no", "also on the new one's node and name, or databases.destroy in place"},
	{"POST /api/databases/:name/restore", access.DatabasesManage, guard, "no", "yes", "no", "also on the new one's node and name, or databases.destroy in place, which asks to confirm"},
	{"POST /api/databases/:name/restore/confirm", access.DatabasesDestroy, guard, "no", "yes", "no", "asks to confirm"},
	{"POST /api/databases/:name/restore/undo", access.DatabasesDestroy, guard, "no", "yes", "no", "asks to confirm"},
	{"GET /api/databases/:name/import/sources", access.DatabasesManage, guard, "no", "yes", "no", "only apps with containers.shell"},
	{"POST /api/databases/:name/import/preflight", access.DatabasesManage, guard, "no", "yes", "no", "also containers.shell on the app it's from"},
	{"POST /api/databases/:name/import", access.DatabasesManage, guard, "no", "yes", "no", "also containers.shell on the app it's from, which asks to confirm"},
	{"GET /api/databases/:name/links", access.DatabasesView, guard, "yes", "yes", "no", ""},
	{"POST /api/databases/:name/links", access.DatabasesManage, guard, "no", "yes", "no", "also apps.deploy and secrets.write on the app, unless it asked"},
	{"POST /api/databases/:name/links/:app/:env/rotate", access.DatabasesManage, guard, "no", "yes", "no", "also apps.deploy and secrets.write on the app"},
	{"DELETE /api/databases/:name/links/:app/:env", access.DatabasesManage, guard, "no", "yes", "no", "databases.destroy with delete_data, which asks to confirm"},
	{"DELETE /api/databases/:name", access.DatabasesDestroy, guard, "no", "yes", "no", "asks to confirm, except for a dry run"},

	// Routes. Without routes.view, an app's routes come with apps.view on
	// it, so "own" for the viewer and deployer is every app's
	{"GET /api/routes/", access.RoutesView, inside, "own", "own", "own", "apps.view for an app's"},
	{"GET /api/routes/state", access.RoutesView, inside, "own", "own", "own", "apps.view for an app's"},
	{"GET /api/routes/traffic", access.RoutesView, inside, "own", "own", "own", "apps.view for an app's"},
	{"GET /api/routes/:id", access.RoutesView, inside, "own", "own", "own", "apps.view for an app's"},
	{"GET /api/routes/:id/traffic", access.RoutesView, inside, "own", "own", "own", "apps.view for an app's"},
	{"GET /api/firewall/events", access.RoutesView, inside, "own", "own", "own", "apps.view for an app's route's"},
	{"GET /api/firewall/findings", access.AppsView, inside, "own", "own", "own", "each environment's with apps.view on it"},
	{"GET /api/firewall/events/counts", access.RoutesView, inside, "own", "own", "own", "apps.view for an app's route's"},
	{"GET /api/firewall/suggestions", access.RoutesView, inside, "own", "own", "own", "apps.view for an app's route's"},
	{"POST /api/firewall/check", access.AppsDeploy, inside, "no", "own", "own", "routes.manage for a route that isn't an app's"},
	{"POST /api/routes/test", access.RoutesView, inside, "own", "own", "own", "says that a hidden route matches, not which"},
	{"GET /api/routes/:id/balancing", access.AppsView, inside, "yes", "yes", "own", ""},
	{"PATCH /api/routes/:id/balancing", access.AppsDeploy, inside, "no", "yes", "own", ""},
	{"POST /api/routes/", access.RoutesManage, guard, "no", "no", "no", "network.route to the WireGuard network"},
	{"PUT /api/routes/:id", access.RoutesManage, guard, "no", "no", "no", "network.route to the WireGuard network"},
	{"DELETE /api/routes/:id", access.RoutesManage, guard, "no", "no", "no", ""},
	{"PUT /api/routes/:id/firewall", access.RoutesManage, guard, "no", "no", "no", ""},
	{"PUT /api/routes/:id/rate-limits", access.RoutesManage, guard, "no", "no", "no", ""},
	{"POST /api/routes/:id/firewall/exclusions", access.RoutesManage, guard, "no", "no", "no", ""},
	{"DELETE /api/routes/:id/firewall/exclusions", access.RoutesManage, guard, "no", "no", "no", ""},
	{"POST /api/routes/:id/firewall/put-away", access.AppsDeploy, inside, "no", "yes", "own", "or routes.manage, which a route that isn't an app's takes"},
	{"DELETE /api/routes/:id/firewall/put-away", access.AppsDeploy, inside, "no", "yes", "own", "or routes.manage, which a route that isn't an app's takes"},
	{"POST /api/routes/move", access.RoutesManage, guard, "no", "no", "no", "network.route to the WireGuard network"},
	// Each alert by its kind: apps.view, routes.view, network.view, else admins
	{"GET /api/alerts", access.AppsView, inside, "own", "own", "own", "routes.view, network.view, or every permission, by kind"},

	// The load balancer
	{"GET /api/lb/status", access.RoutesView, guard, "no", "no", "no", ""},
	{"GET /api/lb/history", access.RoutesView, guard, "no", "no", "no", ""},
	{"GET /api/lb/settings", access.RoutesView, guard, "no", "no", "no", "the DNS token is never shown"},
	{"GET /api/lb/certificates", access.RoutesView, guard, "no", "no", "no", "keys are never shown"},
	{"GET /api/firewall/bans", access.RoutesView, guard, "no", "no", "no", "the whole gateway's visitors"},
	{"POST /api/firewall/bans", access.RoutesManage, guard, "no", "no", "no", ""},
	{"DELETE /api/firewall/bans", access.RoutesManage, guard, "no", "no", "no", ""},
	{"GET /api/firewall/candidates", access.RoutesView, guard, "no", "no", "no", "open data, but which CVEs are skipped says what an install runs"},
	// The whole config, with basic auth's password hashes
	{"GET /api/lb/history/:id", access.RoutesManage, guard, "no", "no", "no", ""},
	{"POST /api/lb/revert/:id", access.RoutesManage, guard, "no", "no", "no", "network.route for a route to the WireGuard network that's gone or changed"},
	{"POST /api/lb/resume", access.RoutesManage, guard, "no", "no", "no", ""},
	{"PATCH /api/lb/settings", access.RoutesManage, guard, "no", "no", "no", "network.route for NPM's address there"},
	{"PUT /api/firewall/patches/:id/hold", access.RoutesManage, guard, "no", "no", "no", "keeps a patch in detect"},
	{"DELETE /api/firewall/patches/:id/hold", access.RoutesManage, guard, "no", "no", "no", "past its rollout: a config change"},
	{"POST /api/firewall/scan", access.RoutesManage, guard, "no", "no", "no", "runs Trivy on the gateway"},
	{"POST /api/firewall/patch-set/check", access.RoutesManage, guard, "no", "no", "no", "applies a newer signed set: a config change"},
	{"POST /api/lb/certificates", access.RoutesManage, guard, "no", "no", "no", ""},
	{"DELETE /api/lb/certificates/:id", access.RoutesManage, guard, "no", "no", "no", ""},
	{"POST /api/firewall/candidates/skips", access.RoutesManage, guard, "no", "no", "no", ""},
	{"DELETE /api/firewall/candidates/skips/:cve", access.RoutesManage, guard, "no", "no", "no", ""},
	{"GET /api/alerts/channels/", access.AlertsManage, guard, "no", "no", "no", "channels hear of every app"},
	{"POST /api/alerts/channels/", access.AlertsManage, guard, "no", "no", "no", ""},
	{"PATCH /api/alerts/channels/:id", access.AlertsManage, guard, "no", "no", "no", ""},
	{"DELETE /api/alerts/channels/:id", access.AlertsManage, guard, "no", "no", "no", ""},
	{"POST /api/alerts/channels/:id/test", access.AlertsManage, guard, "no", "no", "no", ""},
	{"GET /api/alerts/channels/:id/deliveries", access.AlertsManage, guard, "no", "no", "no", ""},
	{"GET /api/alerts/heartbeat/", access.AlertsManage, guard, "no", "no", "no", ""},
	{"PUT /api/alerts/heartbeat/", access.AlertsManage, guard, "no", "no", "no", ""},
	{"DELETE /api/alerts/heartbeat/", access.AlertsManage, guard, "no", "no", "no", ""},
	{"POST /api/alerts/heartbeat/ping", access.AlertsManage, guard, "no", "no", "no", ""},
	{"GET /api/firewall/local-patches", access.RoutesView, guard, "no", "no", "no", "says what an install runs"},
	{"POST /api/firewall/local-patches/test", access.RoutesManage, guard, "no", "no", "no", "runs on the gateway"},
	{"POST /api/firewall/local-patches", access.RoutesManage, guard, "no", "no", "no", ""},
	{"PATCH /api/firewall/local-patches/:id", access.RoutesManage, guard, "no", "no", "no", ""},
	{"DELETE /api/firewall/local-patches/:id", access.RoutesManage, guard, "no", "no", "no", ""},
	{"GET /api/lb/import", access.RoutesManage, guard, "no", "no", "no", ""},
	{"POST /api/lb/import", access.RoutesManage, guard, "no", "no", "no", "network.route to the WireGuard network"},

	// The WireGuard network. Global-only: a deployer on one app has none
	{"GET /api/network/", access.NetworkView, guard, "no", "yes", "no", ""},
	{"POST /api/network/", access.NetworkManage, guard, "no", "no", "no", ""},
	{"DELETE /api/network/", access.NetworkManage, guard, "no", "no", "no", ""},
	{"POST /api/network/members", access.NetworkManage, guard, "no", "no", "no", ""},
	{"PATCH /api/network/members/:node", access.NetworkManage, guard, "no", "no", "no", ""},
	{"DELETE /api/network/members/:node", access.NetworkManage, guard, "no", "no", "no", ""},
	{"POST /api/network/members/:node/rotate", access.NetworkManage, guard, "no", "no", "no", ""},
	{"PATCH /api/network/", access.NetworkManage, guard, "no", "no", "no", ""},
	// Devices: everyone their own; network.manage everyone's
	{"GET /api/network/devices", "", signedIn, "own", "own", "own", "network.manage for all=true"},
	{"POST /api/network/devices", "", signedIn, "yes", "yes", "yes", "a user's: not an ownerless key"},
	{"POST /api/network/devices/:id/renew", "", signedIn, "own", "own", "own", "network.manage for others'"},
	{"DELETE /api/network/devices/:id", "", signedIn, "own", "own", "own", "network.manage for others'"},
	{"GET /api/network/services", access.AppsConnect, inside, "own", "yes", "own", "the private services of environments they have apps.connect on"},
}

// Every MCP tool and the endpoint it calls, whose line above says who gets
// what. A tool's own permission only decides who's offered it: it's the
// endpoint's, or none when the endpoint answers everyone with what's theirs.
var mcpTools = []struct {
	tool, route, args string
}{
	{"whoami", "GET /api/me", `{}`},
	{"list_keys", "GET /api/keys/", `{}`},
	{"list_nodes", "GET /api/nodes/", `{}`},
	{"node_health", "GET /api/nodes/:name/health", `{"node": "eu-1"}`},
	{"list_containers", "GET /api/containers/", `{}`},
	{"get_container", "GET /api/containers/:id", `{"id": "shop-web"}`},
	{"list_apps", "GET /api/apps/", `{}`},
	{"get_environment", "GET /api/apps/:app/:env", `{"app": "shop", "env": "production"}`},
	{"get_logs", "GET /api/apps/:app/:env/logs", `{"app": "shop", "env": "production"}`},
	{"list_deployments", "GET /api/deployments/", `{}`},
	{"get_deployment", "GET /api/deployments/:id", `{"id": 1}`},
	{"list_secrets", "GET /api/apps/:app/:env/secrets", `{"app": "shop", "env": "production"}`},
	{"list_backups", "GET /api/apps/:app/:env/backups", `{"app": "shop", "env": "production"}`},
	{"list_catalog", "GET /api/catalog", `{}`},
	{"inspect_image", "GET /api/images/inspect", `{"image": "nginx"}`},
	{"registry_overview", "GET /api/registry/", `{}`},
	{"list_images", "GET /api/registry/tags", `{}`},
	{"inspect_stack", "POST /api/stacks/inspect", `{"compose": "services: {}"}`},
	{"preflight", "POST /api/launch/preflight", `{"request": {"server": "eu-1"}}`},
	{"check_dns", "GET /api/dns/check", `{"hostnames": "a.example.com"}`},
	{"deploy", "POST /api/deployments/", `{"spec": {}}`},
	{"update_environment", "POST /api/apps/:app/:env/update", `{"app": "shop", "env": "production"}`},
	{"check_updates", "POST /api/apps/:app/:env/update/check", `{"app": "shop", "env": "production"}`},
	{"rollback", "POST /api/apps/:app/:env/rollback", `{"app": "shop", "env": "production"}`},
	{"scale", "POST /api/apps/:app/:env/scale", `{"app": "shop", "env": "production", "replicas": 2}`},
	{"set_secrets", "PUT /api/apps/:app/:env/secrets", `{"app": "shop", "env": "production", "values": {"A": "b"}}`},
	{"delete_secret", "DELETE /api/apps/:app/:env/secrets/:key", `{"app": "shop", "env": "production", "key": "A"}`},
	{"start_container", "POST /api/containers/start/:id", `{"id": "shop-web"}`},
	{"stop_container", "POST /api/containers/stop/:id", `{"id": "shop-web"}`},
	{"restart_container", "POST /api/containers/restart/:id", `{"id": "shop-web"}`},
	{"create_backup", "POST /api/apps/:app/:env/backups", `{"app": "shop", "env": "production"}`},
	{"backups_overview", "GET /api/storage/backups", `{}`},
	{"set_backup_places", "PUT /api/apps/:app/:env/backups/places", `{"app": "shop", "env": "production", "places": ["own-node"]}`},
	{"list_destinations", "GET /api/storage/destinations", `{}`},
	{"add_destination", "POST /api/storage/destinations", `{"name": "offsite"}`},
	{"update_destination", "PATCH /api/storage/destinations/:name", `{"name": "offsite"}`},
	{"check_destination", "POST /api/storage/destinations/:name/check", `{"name": "offsite"}`},
	{"remove_destination", "DELETE /api/storage/destinations/:name", `{"name": "offsite", "confirm": "offsite"}`},
	{"set_default_backup_places", "PUT /api/storage/backups/places", `{"places": ["own-node"]}`},
	{"restore_backup", "POST /api/apps/:app/:env/backups/:id/restore", `{"app": "shop", "env": "production", "backup_id": 1, "confirm": "shop/production"}`},
	{"delete_backup", "DELETE /api/apps/:app/:env/backups/:id", `{"app": "shop", "env": "production", "backup_id": 1, "confirm": "shop/production"}`},
	{"destroy_environment", "DELETE /api/apps/:app/:env", `{"app": "shop", "env": "production", "confirm": "shop/production"}`},
	{"get_security", "GET /api/apps/:app/:env/security", `{"app": "shop", "env": "production"}`},
	{"try_security", "POST /api/apps/:app/:env/security/try", `{"app": "shop", "env": "production", "security": "strict", "dry_run": true}`},
	{"get_quarantine", "GET /api/apps/:app/:env/quarantine", `{"app": "shop", "env": "production"}`},
	{"quarantine", "POST /api/apps/:app/:env/quarantine", `{"app": "shop", "env": "production", "reason": "odd traffic", "confirm": "shop/production"}`},
	{"lift_quarantine", "POST /api/apps/:app/:env/quarantine/lift", `{"app": "shop", "env": "production", "how": "deploy", "confirm": "shop/production"}`},
	{"list_databases", "GET /api/databases/", `{}`},
	{"get_database", "GET /api/databases/:name", `{"name": "shop-db"}`},
	{"get_database_logs", "GET /api/databases/:name/logs", `{"name": "shop-db"}`},
	{"get_database_monitoring", "GET /api/databases/:name/monitoring", `{"name": "shop-db", "days": 30}`},
	{"set_database_alerts", "PATCH /api/databases/:name/alerts", `{"name": "shop-db", "disk_days": 30}`},
	{"create_database", "POST /api/databases/", `{"name": "shop-db"}`},
	{"create_database", "POST /api/databases/preflight", `{"name": "shop-db", "dry_run": true}`},
	{"start_database", "POST /api/databases/:name/start", `{"name": "shop-db"}`},
	{"stop_database", "POST /api/databases/:name/stop", `{"name": "shop-db"}`},
	{"restart_database", "POST /api/databases/:name/restart", `{"name": "shop-db"}`},
	{"upgrade_database", "POST /api/databases/:name/upgrade", `{"name": "shop-db", "version": "18.7"}`},
	{"upgrade_database", "POST /api/databases/:name/upgrade/preflight", `{"name": "shop-db", "dry_run": true}`},
	{"add_database_replica", "POST /api/databases/:name/replicas", `{"name": "shop-db", "node": "n2"}`},
	{"add_database_replica", "POST /api/databases/:name/replicas/preflight", `{"name": "shop-db", "node": "n2", "dry_run": true}`},
	{"rebuild_database_replica", "POST /api/databases/:name/replicas/:number/rebuild", `{"name": "shop-db", "replica": 2}`},
	{"promote_database_replica", "POST /api/databases/:name/replicas/:number/promote", `{"name": "shop-db", "replica": 2, "force": true, "confirm": "shop-db"}`},
	{"promote_database_replica", "POST /api/databases/:name/replicas/:number/promote/preflight", `{"name": "shop-db", "replica": 2, "force": true, "dry_run": true}`},
	{"remove_database_replica", "DELETE /api/databases/:name/replicas/:number", `{"name": "shop-db", "replica": 2}`},
	{"get_database_settings", "GET /api/databases/:name/settings", `{"name": "shop-db"}`},
	{"set_database_settings", "PATCH /api/databases/:name/settings", `{"name": "shop-db", "settings": {"work_mem": "8MB"}}`},
	{"set_database_settings", "POST /api/databases/:name/settings/preflight", `{"name": "shop-db", "memory_mb": 1024, "dry_run": true}`},
	{"get_database_contents", "GET /api/databases/:name/contents", `{"name": "shop-db"}`},
	{"add_inner_database", "POST /api/databases/:name/databases", `{"name": "shop-db", "inner": "reports"}`},
	{"set_database_extensions", "PATCH /api/databases/:name/databases/:inner", `{"name": "shop-db", "inner": "reports", "add": ["pg_trgm"]}`},
	{"drop_inner_database", "DELETE /api/databases/:name/databases/:inner", `{"name": "shop-db", "inner": "reports", "confirm": "shop-db/reports"}`},
	{"drop_inner_database", "DELETE /api/databases/:name/databases/:inner", `{"name": "shop-db", "inner": "reports", "dry_run": true}`},
	{"add_database_user", "POST /api/databases/:name/users", `{"name": "shop-db", "user": "maria", "inner": "reports"}`},
	{"set_database_user_limit", "PATCH /api/databases/:name/users/:login", `{"name": "shop-db", "user": "maria", "limit": 3}`},
	{"remove_database_user", "DELETE /api/databases/:name/users/:login", `{"name": "shop-db", "user": "maria", "confirm": "maria"}`},
	{"list_database_snapshots", "GET /api/databases/:name/snapshots", `{"name": "shop-db"}`},
	{"take_database_snapshot", "POST /api/databases/:name/snapshots", `{"name": "shop-db", "note": "before the migration"}`},
	{"set_database_snapshots", "PUT /api/databases/:name/snapshots", `{"name": "shop-db", "keep_days": 14, "daily_at": "02:30"}`},
	{"test_database_s3", "POST /api/databases/:name/snapshots/s3/test", `{"name": "shop-db"}`},
	{"restore_database", "POST /api/databases/:name/restore", `{"name": "shop-db", "time": "2026-12-24T09:30:00Z", "into": "shop-db-restored"}`},
	{"restore_database", "POST /api/databases/:name/restore/preflight", `{"name": "shop-db", "snapshot": 3, "in_place": true, "dry_run": true}`},
	{"confirm_database_restore", "POST /api/databases/:name/restore/confirm", `{"name": "shop-db", "confirm": "shop-db"}`},
	{"undo_database_restore", "POST /api/databases/:name/restore/undo", `{"name": "shop-db", "confirm": "shop-db"}`},
	{"list_database_import_sources", "GET /api/databases/:name/import/sources", `{"name": "shop-db"}`},
	{"import_into_database", "POST /api/databases/:name/import", `{"name": "shop-db", "app": "shop", "env": "production"}`},
	{"import_into_database", "POST /api/databases/:name/import/preflight", `{"name": "shop-db", "app": "shop", "env": "production", "service": "db", "dry_run": true}`},
	{"link_database", "POST /api/databases/:name/links", `{"name": "shop-db", "app": "shop", "env": "production"}`},
	{"link_database", "POST /api/databases/:name/links", `{"name": "shop-db", "app": "shop", "env": "production", "replicas_secret": "DATABASE_RO_URL"}`},
	{"rotate_database_password", "POST /api/databases/:name/links/:app/:env/rotate", `{"name": "shop-db", "app": "shop", "env": "production"}`},
	{"unlink_database", "DELETE /api/databases/:name/links/:app/:env", `{"name": "shop-db", "app": "shop", "env": "production", "confirm": "shop/production"}`},
	{"unlink_database", "DELETE /api/databases/:name/links/:app/:env", `{"name": "shop-db", "app": "shop", "env": "production", "delete_data": true, "dry_run": true}`},
	{"destroy_database", "DELETE /api/databases/:name", `{"name": "shop-db", "confirm": "shop-db"}`},
	{"destroy_database", "DELETE /api/databases/:name", `{"name": "shop-db", "delete_data": true, "dry_run": true}`},
	{"list_network", "GET /api/network/", `{}`},
	{"join_network", "POST /api/network/members", `{"node": "eu-1"}`},
	{"set_member", "PATCH /api/network/members/:node", `{"node": "eu-1", "intermittent": true}`},
	{"remove_member", "DELETE /api/network/members/:node", `{"node": "eu-1", "confirm": "eu-1"}`},
	{"rotate_keys", "POST /api/network/members/:node/rotate", `{"node": "eu-1", "confirm": "eu-1"}`},
	{"list_devices", "GET /api/network/devices", `{}`},
	{"add_device", "POST /api/network/devices", `{"name": "laptop", "public_key": "k"}`},
	{"renew_device", "POST /api/network/devices/:id/renew", `{"id": 1}`},
	{"remove_device", "DELETE /api/network/devices/:id", `{"id": 1, "confirm": "1"}`},
	{"list_private_services", "GET /api/network/services", `{}`},
	{"list_routes", "GET /api/routes/", `{}`},
	{"get_route", "GET /api/routes/:id", `{"id": 1}`},
	{"routes_state", "GET /api/routes/state", `{}`},
	{"route_traffic", "GET /api/routes/:id/traffic", `{"id": 1}`},
	{"firewall_events", "GET /api/firewall/events", `{"route": 1, "since": "2026-12-18T10:00:00Z"}`},
	{"firewall_events", "GET /api/firewall/events/counts", `{"by": "rule"}`},
	{"suggest_firewall_exclusions", "GET /api/firewall/suggestions", `{"app": "shop", "env": "production", "all": true}`},
	{"check_firewall", "POST /api/firewall/check", `{"app": "shop", "env": "production", "requests": [{"name": "a", "method": "GET", "target": "/"}]}`},
	{"list_firewall_patches", "GET /api/firewall/patches", `{}`},
	{"list_patch_candidates", "GET /api/firewall/candidates", `{}`},
	{"list_findings", "GET /api/firewall/findings", `{}`},
	{"list_findings", "GET /api/apps/:app/:env/findings", `{"app": "shop", "env": "production", "exploited": true}`},
	{"list_links", "GET /api/links", `{"app": "shop"}`},
	{"approve_link", "POST /api/apps/:app/:env/links/approve", `{"app": "shop", "env": "production", "consumer": "blog/prod"}`},
	{"revoke_link", "POST /api/apps/:app/:env/links/revoke", `{"app": "shop", "env": "production", "consumer": "blog/prod"}`},
	{"lift_link", "DELETE /api/apps/:app/:env/links", `{"app": "shop", "env": "production", "consumer": "blog/prod"}`},
	{"deploy_hold", "GET /api/apps/:app/:env/hold", `{"app": "shop", "env": "production"}`},
	{"set_deploy_hold", "PUT /api/apps/:app/:env/hold", `{"app": "shop", "env": "production", "enabled": true}`},
	{"accept_risk", "POST /api/apps/:app/:env/hold/accept", `{"app": "shop", "env": "production", "vuln_ids": ["CVE-2021-44228"], "reason": "not reachable", "for": "30d"}`},
	{"accept_risk", "DELETE /api/apps/:app/:env/hold/accept/:vuln", `{"app": "shop", "env": "production", "vuln_ids": ["CVE-2021-44228"], "revoke": true}`},
	{"hold_firewall_patch", "PUT /api/firewall/patches/:id/hold", `{"id": "VP-0006"}`},
	{"hold_firewall_patch", "DELETE /api/firewall/patches/:id/hold", `{"id": "VP-0006", "release": true}`},
	{"skip_patch_candidate", "POST /api/firewall/candidates/skips", `{"cve": "CVE-2025-3248", "reason": "no Langflow here"}`},
	{"skip_patch_candidate", "DELETE /api/firewall/candidates/skips/:cve", `{"cve": "CVE-2025-3248", "unskip": true}`},
	{"list_local_patches", "GET /api/firewall/local-patches", `{}`},
	{"test_firewall_patch", "POST /api/firewall/local-patches/test", `{"patch": {"id": "LP-0001"}}`},
	{"add_firewall_patch", "POST /api/firewall/local-patches", `{"patch": {"id": "LP-0001"}}`},
	{"set_local_patch", "PATCH /api/firewall/local-patches/:id", `{"id": "LP-0001", "action": "off"}`},
	{"set_local_patch", "DELETE /api/firewall/local-patches/:id", `{"id": "LP-0001", "action": "remove"}`},
	{"test_route", "POST /api/routes/test", `{"url": "https://shop.example.com"}`},
	{"set_route", "POST /api/routes/", `{"route": {}}`},
	{"set_route", "PUT /api/routes/:id", `{"id": 3, "route": {}}`},
	// Offered to deployers, who may change it; reading needs less
	{"set_route_balancing", "PATCH /api/routes/:id/balancing", `{"id": 1, "settings": {}, "dry_run": true}`},
	{"set_route_firewall", "PUT /api/routes/:id/firewall", `{"id": 3, "firewall": {"mode": "detect"}, "dry_run": true}`},
	{"set_route_rate_limits", "PUT /api/routes/:id/rate-limits", `{"id": 3, "rate_limits": [{"preset": "sign-in"}], "dry_run": true}`},
	{"list_bans", "GET /api/firewall/bans", `{}`},
	{"add_ban", "POST /api/firewall/bans", `{"address": "203.0.113.9", "for": "24h", "reason": "scraper"}`},
	{"lift_ban", "DELETE /api/firewall/bans", `{"address": "203.0.113.9"}`},
	{"add_firewall_exclusion", "POST /api/routes/:id/firewall/exclusions", `{"id": 3, "rule": 942100, "path": "/search", "dry_run": true}`},
	{"remove_firewall_exclusion", "DELETE /api/routes/:id/firewall/exclusions", `{"id": 3, "rule": 942100}`},
	{"put_away_firewall_suggestion", "POST /api/routes/:id/firewall/put-away", `{"id": 1, "rule": 911100, "path": "/x", "reason": "a scanner"}`},
	{"put_away_firewall_suggestion", "DELETE /api/routes/:id/firewall/put-away", `{"id": 1, "rule": 911100, "path": "/x", "undo": true}`},
	{"delete_route", "DELETE /api/routes/:id", `{"id": 3, "confirm": "nas"}`},
	{"move_hostname", "POST /api/routes/move", `{"hostname": "nas.example.com", "to": "lb"}`},
	{"preview_npm_import", "GET /api/lb/import", `{}`},
	{"import_from_npm", "POST /api/lb/import", `{}`},
	{"list_alerts", "GET /api/alerts", `{}`},
	{"list_alert_channels", "GET /api/alerts/channels/", `{}`},
	{"add_alert_channel", "POST /api/alerts/channels/", `{"name": "ops", "format": "json", "url": "https://alerts.example.com/hook"}`},
	{"update_alert_channel", "PATCH /api/alerts/channels/:id", `{"id": 1, "enabled": false}`},
	{"remove_alert_channel", "DELETE /api/alerts/channels/:id", `{"id": 1, "confirm": "1"}`},
	{"test_alert_channel", "POST /api/alerts/channels/:id/test", `{"id": 1}`},
	{"add_alert_channel", "POST /api/alerts/channels/", `{"name": "team", "format": "email", "smtp_host": "smtp.example.com", "from": "docktrine@example.com", "to": "ops@example.com"}`},
	{"get_heartbeat", "GET /api/alerts/heartbeat/", `{}`},
	{"set_heartbeat", "PUT /api/alerts/heartbeat/", `{"action": "set", "url": "https://monitor.example.com/ping"}`},
	{"set_heartbeat", "POST /api/alerts/heartbeat/ping", `{"action": "ping"}`},
	{"set_heartbeat", "DELETE /api/alerts/heartbeat/", `{"action": "off"}`},
	{"list_alert_deliveries", "GET /api/alerts/channels/:id/deliveries", `{"id": 1}`},
	{"list_certificates", "GET /api/lb/certificates", `{}`},
	{"lb_status", "GET /api/lb/status", `{}`},
	{"lb_history", "GET /api/lb/history", `{}`},
	{"lb_revert", "POST /api/lb/revert/:id", `{"version": 1}`},
	{"install_ingress", "POST /api/nodes/:name/ingress", `{"node": "eu-1"}`},
	{"label_node", "PUT /api/nodes/:name/labels", `{"node": "eu-1", "set": {"zone": "east"}}`},
	{"prune_node", "POST /api/nodes/:name/prune", `{"node": "eu-1"}`},
	{"isolation_report", "GET /api/nodes/:name/isolation", `{"node": "eu-1", "seconds": 5}`},
	{"set_isolation", "PUT /api/nodes/:name/isolation", `{"node": "eu-1", "on": true}`},
	{"host_ports_report", "GET /api/nodes/:name/host-ports", `{"node": "eu-1", "seconds": 5}`},
	{"set_host_ports", "PUT /api/nodes/:name/host-ports", `{"node": "eu-1", "closed": true}`},
	{"node_minimum", "GET /api/nodes/:name/minimum", `{"node": "eu-1", "profile": "strict"}`},
	{"node_checks", "GET /api/nodes/:name/checks", `{"node": "eu-1"}`},
	{"container_checks", "GET /api/nodes/:name/container-checks", `{"node": "eu-1"}`},
	{"accept_container", "POST /api/nodes/:name/container-checks/accept", `{"node": "eu-1", "container": "portainer", "reason": "ours"}`},
	{"accept_container", "DELETE /api/nodes/:name/container-checks/accept/:container", `{"node": "eu-1", "container": "portainer", "revoke": true}`},
	{"gateway_checks", "GET /api/gateway/checks", `{}`},
	{"set_node_minimum", "PUT /api/nodes/:name/minimum", `{"node": "eu-1", "minimum": "strict"}`},
}

type fakeGateway struct{ running []byte }

func (g *fakeGateway) Load(_ context.Context, config []byte) error { g.running = config; return nil }
func (g *fakeGateway) Config(context.Context) ([]byte, error) {
	if g.running == nil {
		return []byte("null"), nil
	}
	return g.running, nil
}
func (g *fakeGateway) Ensure(context.Context) (bool, error) { return false, nil }
func (g *fakeGateway) Stop(context.Context) (bool, error)   { return true, nil }
func (g *fakeGateway) Kept() string                         { return "" }
func (g *fakeGateway) Inspect(context.Context) (string, string, error) {
	return "docktrine-lb:test", "running", nil
}

// server is the real API on a test database, with a key for each kind of
// person, a Docker node with a container of each app, NPM behind a load
// balancer, and the WireGuard network on (10.88.0.0/24).
type server struct {
	lb   *gateway.Manager
	t    *testing.T
	app  *fiber.App
	db   *database.DB
	keys map[string]string
	// What the API's background work is called on
	handler *handlers.Handler
	npm     []map[string]any
	// The route that answered the last request to /api
	last string
}

const (
	shopRoute = 1
	blogRoute = 2
	nasRoute  = 3
)

func newServer(t *testing.T) *server {
	t.Helper()
	t.Setenv("CONFIG_PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	logger.Init()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := database.NewDatabaseConnection()
	must(err)
	t.Cleanup(func() { db.Close() })
	s := &server{t: t, db: db, keys: map[string]string{}}

	docker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		for _, app := range []string{"shop", "blog"} {
			if strings.HasSuffix(r.URL.Path, "/containers/"+app+"-web/json") {
				json.NewEncoder(w).Encode(map[string]any{"Id": app + "-web", "Config": map[string]any{
					"Labels": map[string]string{deploy.LabelApp: app, deploy.LabelEnv: "production"}}})
				return
			}
		}
		if strings.HasSuffix(r.URL.Path, "/containers/docktrine-db.shop-db.1/json") {
			json.NewEncoder(w).Encode(map[string]any{"Id": "db1", "Config": map[string]any{
				"Labels": map[string]string{deploy.LabelRole: managed.Role, managed.LabelDatabase: "shop-db"}}})
			return
		}
		if strings.HasSuffix(r.URL.Path, "/containers/json") {
			w.Write([]byte("[]"))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(docker.Close)
	npmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tokens" {
			json.NewEncoder(w).Encode(map[string]any{"token": "t", "expires": "2099-01-01T00:00:00Z"})
			return
		}
		json.NewEncoder(w).Encode(s.npm)
	}))
	t.Cleanup(npmServer.Close)

	must(db.CreateServer(&database.Server{Name: "eu-1", IsDefault: true,
		Host: "tcp://" + strings.TrimPrefix(docker.URL, "http://"), IngressHost: "10.88.0.16", IngressPort: 8880}))
	must(db.CreateNetwork(&wgnet.Network{CIDR: "10.88.0.0/24", Endpoint: "wg.example.com", ListenPort: 51820, Enabled: true}, []byte("key")))
	settings := lb.DefaultSettings()
	settings.Router, settings.NPMHTTP, settings.NPMHTTPS = lb.RouterLB, "127.0.0.1:8080", "127.0.0.1:8443"
	must(db.SaveLBSettings(settings))
	for _, app := range []string{"shop", "blog"} {
		spec := &manifest.Spec{App: app, Environment: "production", Node: "eu-1", Image: "nginx"}
		env, err := db.UpsertEnvironment(spec)
		must(err)
		_, err = db.CreateDeployment(env, spec, "test")
		must(err)
		_, err = db.ReplaceLBEnvironmentRoutes(env.ID, []lb.Route{*lb.GeneratedRoute(app, "production", env.ID, []string{app + ".example.com"}, "10.88.0.16:8880")})
		must(err)
	}
	_, err = db.CreateManagedDatabase(&database.ManagedDatabase{Name: "shop-db", Engine: managed.PostgreSQL, Version: "18",
		Image: "postgres", MemoryMB: 512, Stanza: "s"}, "eu-1", "docktrine-db.shop-db.1", database.OperationParams{}, "test")
	must(err)
	nas := &lb.Route{Name: "nas", Kind: lb.KindHTTP, Hostnames: []string{"nas.example.com"}, TLS: lb.TLSAuto,
		Backends: []lb.Backend{{Address: "192.0.2.20:5000"}}, Source: lb.SourceCustom, Enabled: true}
	must(db.SaveLBRoute(nas))
	if nas.ID != nasRoute {
		t.Fatalf("the custom route is %d, want %d", nas.ID, nasRoute)
	}

	_, err = db.CreateRole("routes", "", []access.Permission{access.RoutesManage})
	must(err)
	// As releases before routes.view saved it
	_, err = db.Exec(`DELETE FROM role_permissions WHERE permission = ?`, string(access.RoutesView))
	must(err)
	_, err = db.CreateRole("looker", "", []access.Permission{access.RoutesView})
	must(err)
	for _, who := range []struct{ name, role, scope string }{
		{"viewer", access.RoleViewer, "*"}, {"deployer", access.RoleDeployer, "*"},
		{"scoped", access.RoleDeployer, "app:shop"}, {"admin", access.RoleAdmin, "*"},
		{"routes", "routes", "*"}, {"looker", "looker", "*"},
		// A global-only permission does nothing here
		{"narrow", "routes", "app:shop"},
		{"database", access.RoleDeployer, "db:shop-db"}, {"otherdb", access.RoleDeployer, "db:other-db"},
		{"env", access.RoleDeployer, "env:shop/production"}, {"node", access.RoleDeployer, "node:eu-1"},
	} {
		u, _, err := db.CreateUser(who.name, "", []database.NewGrant{{Role: who.role, Scope: who.scope}}, nil, "test")
		must(err)
		// Approvals have their own tests
		unattended := true
		k, err := db.CreateLimitedAPIKey(who.name, &u.ID, database.KeyLimits{Unattended: &unattended})
		must(err)
		s.keys[who.name] = k.Key
	}

	box, err := secrets.LoadBox(database.DataPath())
	must(err)
	d := deploy.New(db, box, deploy.Config{NPM: npm.New(npmServer.URL, "a@b.c", "x"),
		Builtin: registry.NewBuiltin(nil, registry.Hosts{Public: "docktrine.example.com", Port: "3000"})})
	// Before the database closes and its directory goes
	t.Cleanup(func() {
		done := make(chan struct{})
		go func() { d.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Error("a deployment is still running")
		}
	})
	fake := &fakeGateway{}
	m := gateway.New(db, gateway.OptionsFromEnv(), fake, fake)
	m.SetDecrypt(box.Decrypt)
	d.SetLoadBalancer(m)
	h := handlers.NewHandler(db, d, box)
	h.SetLoadBalancer(m)
	s.lb = m
	h.SetDatabases(managed.New(db, postgres.New()))
	h.SetAlerts(alerts.New(db, box.Decrypt, alerts.Senders(""), alerts.Options{}))
	h.SetHeartbeatPinger(alerts.NewHeartbeat(db, box.Encrypt, box.Decrypt))
	h.SetSelfUpdate(selfupdate.New(t.TempDir(), "dev"))

	s.handler = h
	s.app = fiber.New()
	s.app.Use("/api", func(c *fiber.Ctx) error {
		err := c.Next()
		s.last = c.Method() + " " + c.Route().Path
		return err
	})
	mountAPI(s.app, db, h)
	return s
}

func (s *server) do(who, method, path, body string) (int, string) {
	s.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if who != "" {
		req.Header.Set("X-API-Key", s.keys[who])
	}
	res, err := s.app.Test(req, -1)
	if err != nil {
		s.t.Fatalf("%s %s as %s: %v", method, path, who, err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(data)
}

// tool calls an MCP tool, and returns its text and whether it's an error.
func (s *server) tool(who, name, args string) (string, bool) {
	s.t.Helper()
	code, body := s.do(who, "POST", "/mcp", `{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "`+name+`", "arguments": `+args+`}}`)
	var out struct {
		Result struct {
			Content []struct{ Text string }
			IsError bool
		}
		Error *struct{ Message string }
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || code != 200 || out.Error != nil || len(out.Result.Content) == 0 {
		s.t.Fatalf("%s as %s: %d %s", name, who, code, body)
	}
	return out.Result.Content[0].Text, out.Result.IsError
}

// refused fails unless the last audit entry is a refusal of who, naming
// the permission.
func (s *server) refused(who string, perm access.Permission) {
	s.t.Helper()
	events, err := s.db.ListAudit(database.AuditFilter{Limit: 1})
	if err != nil || len(events) == 0 {
		s.t.Fatalf("audit: %v, %v", events, err)
	}
	e := events[0]
	if e.Actor != who || e.Outcome != database.AuditDenied || e.Detail["missing_permission"] != string(perm) {
		s.t.Errorf("last audit entry: %s %s %s %v, want %s denied for lack of %s", e.Actor, e.Action, e.Outcome, e.Detail, who, perm)
	}
}

// stubChecked replaces the handlers of endpoints whose permission is
// checked before them: the test is about who gets there, and some of them
// would go on to do it.
func (s *server) stubChecked() {
	stub := map[string]bool{}
	for _, e := range endpoints {
		stub[e.route] = e.where == guard
	}
	for _, stack := range s.app.Stack() {
		for _, r := range stack {
			route := r.Method + " " + strings.Replace(r.Path, "/api/servers/", "/api/nodes/", 1)
			if stub[route] && len(r.Handlers) > 1 {
				r.Handlers[len(r.Handlers)-1] = func(c *fiber.Ctx) error { return c.SendStatus(204) }
			}
		}
	}
}

func TestEveryEndpointHasAPermission(t *testing.T) {
	s := newServer(t)
	listed := map[string]bool{}
	for _, e := range endpoints {
		if listed[e.route] {
			t.Errorf("%s is listed twice", e.route)
		}
		listed[e.route] = true
		if (e.perm == "") != (e.where == public || e.where == signedIn) || e.perm != "" && !access.Known(e.perm) {
			t.Errorf("%s: permission %q, checked in %q", e.route, e.perm, e.where)
		}
	}
	mounted := map[string]bool{}
	for _, r := range s.app.GetRoutes(true) {
		switch r.Method {
		case "GET", "POST", "PUT", "PATCH", "DELETE":
		default:
			continue
		}
		// What's left gets a 404, and MCP only answers POST
		if r.Path == "/api/*" || r.Path == "/mcp" && r.Method != "POST" {
			continue
		}
		// The old name of the same endpoints
		route := r.Method + " " + strings.Replace(r.Path, "/api/servers/", "/api/nodes/", 1)
		mounted[route] = true
		if !listed[route] {
			t.Errorf("%s has no line in endpoints: decide who may use it and where that's checked", route)
		}
	}
	for route := range listed {
		if !mounted[route] {
			t.Errorf("%s is listed but doesn't exist", route)
		}
	}
}

func TestWhoMayUseEachEndpoint(t *testing.T) {
	s := newServer(t)
	s.stubChecked()
	path := func(route, app string, id int) string {
		return strings.NewReplacer("/databases/:name", "/databases/shop-db", ":app", app, ":env", "production", ":name", "eu-1", ":node", "eu-1",
			":key", "A", ":user", "1", ":token", "nope", ":file", "nope", "*", "nope",
			"/containers/:id", "/containers/"+app+"-web", "/start/:id", "/start/"+app+"-web",
			"/stop/:id", "/stop/"+app+"-web", "/restart/:id", "/restart/"+app+"-web",
			":id", fmt.Sprint(id)).Replace(strings.SplitN(route, " ", 2)[1])
	}
	for _, e := range endpoints {
		method := strings.SplitN(e.route, " ", 2)[0]
		body := ""
		if method != "GET" && method != "DELETE" {
			body = "{}"
		}
		code, text := s.do("", method, path(e.route, "shop", 1), body)
		if e.where != public && code != 401 {
			t.Errorf("%s without a key: %d %s, want 401", e.route, code, text)
		}
		if e.where == public {
			continue
		}
		for _, who := range []struct{ name, gets string }{
			{"viewer", e.viewer}, {"deployer", e.deployer}, {"scoped", e.scoped}, {"admin", "yes"},
		} {
			code, text := s.do(who.name, method, path(e.route, "shop", shopRoute), body)
			switch who.gets {
			case "yes", "own":
				if code == 401 || code == 403 {
					t.Errorf("%s as %s: %d %s, want it allowed", e.route, who.name, code, text)
				}
			case "no":
				if code != 403 || !strings.Contains(text, `"permission":"`+string(e.perm)+`"`) {
					t.Errorf("%s as %s: %d %s, want 403 for %s", e.route, who.name, code, text, e.perm)
				} else {
					s.refused(who.name, e.perm)
				}
			default:
				t.Errorf("%s: %s gets %q", e.route, who.name, who.gets)
			}
			// Someone else's: the other app, or for a viewer and a deployer
			// everywhere, a route that isn't an app's
			if who.gets != "own" || !strings.Contains(e.route, ":") {
				continue
			}
			other := blogRoute
			if who.name != "scoped" {
				other = nasRoute
			}
			if code, text := s.do(who.name, method, path(e.route, "blog", other), body); code != 403 && code != 404 {
				t.Errorf("%s as %s, on someone else's: %d %s, want 403 or 404", e.route, who.name, code, text)
			}
		}
	}
}

func TestMCPToolsMatchTheirEndpoints(t *testing.T) {
	s := newServer(t)
	s.stubChecked()
	byRoute := map[string]endpoint{}
	for _, e := range endpoints {
		byRoute[e.route] = e
	}
	offered := func(who string) []string {
		_, body := s.do(who, "POST", "/mcp", `{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}`)
		var out struct {
			Result struct{ Tools []struct{ Name string } }
		}
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatal(err)
		}
		names := []string{}
		for _, tool := range out.Result.Tools {
			names = append(names, tool.Name)
		}
		return names
	}
	tools := map[string][]string{}
	for _, who := range []string{"viewer", "deployer", "scoped", "admin"} {
		tools[who] = offered(who)
	}
	listed := map[string]bool{}
	for _, m := range mcpTools {
		listed[m.tool] = true
		e, ok := byRoute[m.route]
		if !ok {
			t.Errorf("%s: no endpoint %s", m.tool, m.route)
			continue
		}
		for who, gets := range map[string]string{"viewer": e.viewer, "deployer": e.deployer, "scoped": e.scoped, "admin": "yes"} {
			if has := slices.Contains(tools[who], m.tool); has != (gets != "no") {
				t.Errorf("%s offered to %s: %v, but %s gives them %q", m.tool, who, has, m.route, gets)
			}
			s.last = ""
			text, failed := s.tool(who, m.tool, m.args)
			if gets == "no" {
				if !failed || !strings.Contains(text, string(e.perm)) || s.last != "" {
					t.Errorf("%s as %s: %q (reached %q), want it refused for %s", m.tool, who, text, s.last, e.perm)
				}
			} else if s.last != m.route {
				t.Errorf("%s as %s went to %q, want %s (%s)", m.tool, who, s.last, m.route, text)
			} else if strings.Contains(text, "(HTTP 403)") {
				t.Errorf("%s as %s: %s", m.tool, who, text)
			}
		}
	}
	for _, name := range tools["admin"] {
		if !listed[name] {
			t.Errorf("tool %s has no line in mcpTools", name)
		}
	}
	if len(listed) != len(tools["admin"]) {
		t.Errorf("%d tools listed, %d exist", len(listed), len(tools["admin"]))
	}
}

// Every way to make a route to the WireGuard network live needs
// network.route on top of routes.manage.
func TestNetworkRouteCannotBeGoneAround(t *testing.T) {
	s := newServer(t)
	denied := func(what, method, path, body string) {
		t.Helper()
		code, text := s.do("routes", method, path, body)
		if code != 403 || !strings.Contains(text, `"permission":"network.route"`) || !strings.Contains(text, "WireGuard network") {
			t.Errorf("%s: %d %s, want 403 for network.route", what, code, text)
			return
		}
		s.refused("routes", access.NetworkRoute)
	}
	allowed := func(who, what, method, path, body string) string {
		t.Helper()
		code, text := s.do(who, method, path, body)
		if code != 200 {
			t.Errorf("%s as %s: %d %s", what, who, code, text)
		}
		return text
	}
	route := func(address string) string {
		return `{"name": "db", "hostnames": ["db.example.com"], "backends": [` + address + `]}`
	}

	// Saving, with and without a name that resolves to nothing before it
	denied("save", "POST", "/api/routes", route(`{"address": "10.88.0.16:80"}`))
	denied("save, dry run", "POST", "/api/routes?dry_run=true", route(`{"address": "10.88.0.16:80"}`))
	denied("save behind a dead name", "POST", "/api/routes", route(`{"address": "nothing.invalid:80"}, {"address": "10.88.0.16:80"}`))
	denied("replace", "PUT", "/api/routes/3", route(`{"address": "192.0.2.1:80"}, {"address": "10.88.0.16:80", "backup": true}`))
	allowed("routes", "save elsewhere", "PUT", "/api/routes/3", `{"name": "nas", "hostnames": ["nas.example.com"], "backends": [{"address": "192.0.2.21:80"}]}`)

	// The import leaves those hosts out, and says so
	s.npm = []map[string]any{
		{"id": 1, "domain_names": []string{"inner.example.com"}, "forward_scheme": "http", "forward_host": "10.88.0.16", "forward_port": 9000, "enabled": true, "certificate_id": 0},
		{"id": 2, "domain_names": []string{"wiki.example.com"}, "forward_scheme": "http", "forward_host": "192.0.2.30", "forward_port": 80, "enabled": true, "certificate_id": 0},
	}
	for _, c := range []struct{ method, path string }{{"GET", "/api/lb/import"}, {"POST", "/api/lb/import"}} {
		text := allowed("routes", "import", c.method, c.path, "")
		var plan deploy.ImportPlan
		if err := json.Unmarshal([]byte(text), &plan); err != nil || plan.Created != 1 || plan.Hosts[0].Status != deploy.ImportFlagged ||
			!strings.Contains(strings.Join(plan.Hosts[0].Flags, " "), "network.route") {
			t.Fatalf("%s import: %s", c.method, text)
		}
	}
	events, _ := s.db.ListAudit(database.AuditFilter{Limit: 1})
	if d := events[0].Detail; d["missing_permission"] != "network.route" || fmt.Sprint(d["refused"]) != "[inner.example.com]" {
		t.Errorf("the import's audit detail: %v", d)
	}
	if text, failed := s.tool("routes", "import_from_npm", `{}`); failed || !strings.Contains(text, "network.route") {
		t.Errorf("import through MCP: %s", text)
	}

	// One imported by an admin, or before this was checked: not turned on
	allowed("admin", "import", "POST", "/api/lb/import", "")
	denied("move", "POST", "/api/routes/move", `{"hostname": "inner.example.com", "to": "lb"}`)
	denied("move, dry run", "POST", "/api/routes/move", `{"hostname": "inner.example.com", "to": "lb", "dry_run": true}`)
	if text, failed := s.tool("routes", "move_hostname", `{"hostname": "inner.example.com", "to": "lb"}`); !failed || !strings.Contains(text, "network.route") {
		t.Errorf("move through MCP: %s", text)
	}
	s.refused("routes", access.NetworkRoute)
	allowed("routes", "move elsewhere", "POST", "/api/routes/move", `{"hostname": "wiki.example.com", "to": "lb"}`)
	// An app's hostnames reach its node there without it
	allowed("routes", "move an app's", "POST", "/api/routes/move", `{"hostname": "shop.example.com", "to": "lb"}`)

	// Reverting: to a version that only has what the routes have now, then
	// to one with a route that was deleted since
	latest := func() int64 {
		t.Helper()
		var versions []database.LBConfigVersion
		if err := json.Unmarshal([]byte(allowed("admin", "history", "GET", "/api/lb/history", "")), &versions); err != nil || len(versions) == 0 {
			t.Fatalf("history: %v %v", versions, err)
		}
		return versions[0].ID
	}
	before := latest()
	allowed("admin", "move", "POST", "/api/routes/move", `{"hostname": "inner.example.com", "to": "lb"}`)
	with := latest()
	if with == before {
		t.Fatal("the move loaded no config")
	}
	allowed("routes", "revert to what's live", "POST", fmt.Sprintf("/api/lb/revert/%d", with), "")
	allowed("routes", "resume", "POST", "/api/lb/resume", "")
	allowed("routes", "revert to less", "POST", fmt.Sprintf("/api/lb/revert/%d", before), "")
	allowed("routes", "resume", "POST", "/api/lb/resume", "")
	// Taking it off needs nothing more
	allowed("routes", "move back", "POST", "/api/routes/move", `{"hostname": "inner.example.com", "to": "npm"}`)
	revert := fmt.Sprintf("/api/lb/revert/%d", with)
	denied("revert", "POST", revert, "")
	if text, failed := s.tool("routes", "lb_revert", fmt.Sprintf(`{"version": %d}`, with)); !failed || !strings.Contains(text, "network.route") {
		t.Errorf("revert through MCP: %s", text)
	}
	allowed("admin", "revert", "POST", revert, "")
	allowed("admin", "resume", "POST", "/api/lb/resume", "")

	// NPM's address gets every hostname with no route
	denied("NPM's address", "PATCH", "/api/lb/settings", `{"npm_http": "10.88.0.16:80", "npm_https": "10.88.0.16:443"}`)
	allowed("routes", "other settings", "PATCH", "/api/lb/settings", `{"npm_http": "127.0.0.1:8081"}`)
	allowed("admin", "NPM's address", "PATCH", "/api/lb/settings", `{"npm_http": "10.88.0.16:80", "npm_https": "10.88.0.16:443"}`)
	allowed("routes", "settings next to it", "PATCH", "/api/lb/settings", `{"app_ports": "5432"}`)
}

func TestRoutesViewIsReadOnly(t *testing.T) {
	s := newServer(t)
	names := func(who string) []string {
		t.Helper()
		_, text := s.do(who, "GET", "/api/routes", "")
		var routes []handlers.RouteView
		if err := json.Unmarshal([]byte(text), &routes); err != nil {
			t.Fatalf("%s: %s", who, text)
		}
		out := []string{}
		for _, r := range routes {
			out = append(out, r.Hostnames...)
		}
		slices.Sort(out)
		return out
	}
	every := []string{"blog.example.com", "nas.example.com", "shop.example.com"}
	for who, want := range map[string][]string{
		"viewer": {"blog.example.com", "shop.example.com"}, "deployer": {"blog.example.com", "shop.example.com"},
		"scoped": {"shop.example.com"}, "narrow": {}, "admin": every, "looker": every,
		// A role saved with routes.manage alone
		"routes": every,
	} {
		if got := names(who); !slices.Equal(got, want) {
			t.Errorf("%s sees %v, want %v", who, got, want)
		}
	}
	for _, e := range endpoints {
		if e.where != guard || e.perm != access.RoutesView && e.perm != access.RoutesManage {
			continue
		}
		method, path, _ := strings.Cut(strings.ReplaceAll(e.route, ":id", "3"), " ")
		code, text := s.do("looker", method, path, "{}")
		if e.perm == access.RoutesView && code != 200 {
			t.Errorf("%s with routes.view: %d %s", e.route, code, text)
		}
		if e.perm == access.RoutesManage && (code != 403 || !strings.Contains(text, "routes.manage")) {
			t.Errorf("%s with routes.view only: %d %s, want 403", e.route, code, text)
		}
	}
	// routes.manage came with everything routes.view now covers
	for _, path := range []string{"/api/lb/status", "/api/lb/history", "/api/lb/settings", "/api/lb/certificates", "/api/routes/3"} {
		if code, text := s.do("routes", "GET", path, ""); code != 200 {
			t.Errorf("%s with routes.manage: %d %s", path, code, text)
		}
	}
	if _, text := s.do("looker", "GET", "/api/lb/status", ""); !strings.Contains(text, `"network":"10.88.0.0/24"`) {
		t.Errorf("the status doesn't say what the network is: %s", text)
	}
	roles, _ := s.db.ListRoles()
	for _, r := range roles {
		if r.Name == "routes" && !slices.Contains(r.Permissions, access.RoutesView) {
			t.Errorf("the role with routes.manage shows %v", r.Permissions)
		}
	}
}

func TestAlertsByKind(t *testing.T) {
	s := newServer(t)
	for kind, subject := range map[string]string{
		gateway.AlertInstance: "gateway", "network-hub": "gateway", "replicas-short": "shop/production", "something-new": "x",
	} {
		if err := s.db.OpenAlert(kind, subject, database.AlertWarning, "test"); err != nil {
			t.Fatal(err)
		}
	}
	for who, want := range map[string][]string{
		"viewer":   {"replicas-short"},
		"deployer": {"network-hub", "replicas-short"},
		"scoped":   {"replicas-short"},
		"narrow":   {},
		"looker":   {gateway.AlertInstance},
		"routes":   {gateway.AlertInstance},
		"admin":    {gateway.AlertInstance, "network-hub", "replicas-short", "something-new"},
	} {
		_, text := s.do(who, "GET", "/api/alerts", "")
		var alerts []database.Alert
		if err := json.Unmarshal([]byte(text), &alerts); err != nil {
			t.Fatalf("%s: %s", who, text)
		}
		got := []string{}
		for _, a := range alerts {
			got = append(got, a.Kind)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s sees %v, want %v", who, got, want)
		}
	}
}

// The web UI keeps its own list of global-only permissions, so that its
// checks don't wait for the catalog.
func TestWebKnowsThePermissions(t *testing.T) {
	read := func(path string) string {
		data, err := os.ReadFile("../../web/src/lib/" + path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	quoted := func(text, from, to string) []string {
		_, rest, ok := strings.Cut(text, from)
		list, _, ok2 := strings.Cut(rest, to)
		if !ok || !ok2 {
			t.Fatalf("no %q … %q", from, to)
		}
		out := []string{}
		for i, part := range strings.Split(list, `"`) {
			if i%2 == 1 {
				out = append(out, part)
			}
		}
		slices.Sort(out)
		return out
	}
	var all, global []string
	for _, p := range access.Catalog {
		all = append(all, string(p.ID))
		if p.GlobalOnly {
			global = append(global, string(p.ID))
		}
	}
	slices.Sort(all)
	slices.Sort(global)
	if got := quoted(read("access.ts"), "globalOnly = new Set<Permission>([", "]"); !slices.Equal(got, global) {
		t.Errorf("globalOnly in access.ts: %v\nwant %v", got, global)
	}
	if got := quoted(read("api.ts"), "export type Permission =", ";"); !slices.Equal(got, all) {
		t.Errorf("Permission in api.ts: %v\nwant %v", got, all)
	}

	// Permissions that come with another
	want := []string{}
	for _, p := range access.Catalog {
		with := access.Expand([]access.Permission{p.ID})
		if len(with) == 1 {
			continue
		}
		for _, q := range with {
			want = append(want, string(q))
		}
	}
	slices.Sort(want)
	if got := quoted(read("access.ts"), "export const implied", ";"); !slices.Equal(got, want) {
		t.Errorf("implied in access.ts: %v\nwant %v", got, want)
	}
}

// Deploying takes registry.pull on the app each image of the built-in
// registry belongs to: nodes pull with a credential of Docktrine's.
func TestDeployNeedsToPullTheImage(t *testing.T) {
	s := newServer(t)
	const host = "docktrine.example.com/"
	image := func(app, ref string) string {
		return `{"app": "` + app + `", "environment": "production", "node": "eu-1", "port": 80, "image": "` + ref + `"}`
	}
	compose := func(ref string) string {
		return `{"app": "shop", "environment": "production", "node": "eu-1", "compose": "services:\n  web:\n    image: ` + ref + `\n"}`
	}
	for _, tc := range []struct{ who, method, path, body string }{
		{"scoped", "POST", "/api/deployments", image("shop", host+"blog:1")},
		{"scoped", "POST", "/api/deployments", image("shop", "localhost:3000/blog/web:1")},
		{"scoped", "POST", "/api/deployments", compose(host + "blog:1")},
		{"env", "POST", "/api/deployments", image("shop", host+"blog:1")},
		// Nothing on the node runs it
		{"node", "POST", "/api/deployments", image("shop", host+"shop:1")},
		{"scoped", "GET", "/api/images/inspect?image=" + host + "blog:1", ""},
		{"node", "POST", "/api/containers/create?server=eu-1", `{"name": "x", "image": "` + host + `blog:1"}`},
	} {
		code, body := s.do(tc.who, tc.method, tc.path, tc.body)
		if code != 403 || !strings.Contains(body, `"permission":"registry.pull"`) {
			t.Errorf("%s %s %s %s = %d %s, want 403 for registry.pull", tc.who, tc.method, tc.path, tc.body, code, body)
			continue
		}
		if tc.method != "GET" {
			s.refused(tc.who, access.RegistryPull)
		}
	}

	// A rollback to a deployment someone else made
	env, err := s.db.GetEnvironment("shop", "production")
	if err != nil {
		t.Fatal(err)
	}
	dep, err := s.db.CreateDeployment(env, &manifest.Spec{App: "shop", Environment: "production", Node: "eu-1", Port: 80, Image: host + "blog:1", Security: &manifest.Security{Profile: "default"}}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	s.db.SetDeploymentStatus(dep.ID, database.DeploymentSucceeded, "")
	if code, body := s.do("scoped", "POST", "/api/apps/shop/production/rollback", fmt.Sprintf(`{"deployment_id": %d}`, dep.ID)); code != 403 {
		t.Errorf("rollback to another app's image = %d %s", code, body)
	}
	// Once it runs on the node, whoever holds the node may redeploy it
	if err := s.db.SetCurrentDeployment(env.ID, dep.ID); err != nil {
		t.Fatal(err)
	}
	if code, body := s.do("node", "POST", "/api/apps/shop/production/rollback", fmt.Sprintf(`{"deployment_id": %d}`, dep.ID)); code == 403 {
		t.Errorf("redeploying what the node runs = %d %s", code, body)
	}
}

// Everyone keeps deploying what they could: their own app's images, and
// public ones.
func TestDeployOwnImages(t *testing.T) {
	for _, tc := range []struct{ who, ref string }{
		{"scoped", "docktrine.example.com/shop:1"}, {"env", "docktrine.example.com/shop/web:1"},
		{"deployer", "docktrine.example.com/blog:1"}, {"scoped", "nginx:1"}, {"node", "ghcr.io/x/y:1"},
	} {
		s := newServer(t)
		// The fixture's deployment never ran; it would count as in progress
		s.db.Exec(`UPDATE deployments SET status = ?`, database.DeploymentSucceeded)
		body := `{"app": "shop", "environment": "production", "node": "eu-1", "port": 80, "image": "` + tc.ref + `"}`
		if code, out := s.do(tc.who, "POST", "/api/deployments", body); code != 202 {
			t.Errorf("%s deploying %s = %d %s", tc.who, tc.ref, code, out)
		}
	}
}
