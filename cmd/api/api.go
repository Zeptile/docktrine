package main

import (
	"os"
	"strings"

	"github.com/Zeptile/docktrine/cmd/api/handlers"
	"github.com/Zeptile/docktrine/cmd/api/mcp"
	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/version"
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/swagger"
)

// mountAPI adds every route of the API and the MCP server. Who may use each
// is written down in permissions_test.go: a route without a line there
// fails its test.
func mountAPI(app *fiber.App, db *database.DB, handler *handlers.Handler) {
	// Every change, sign-in and refusal under /api goes to the audit log
	app.Use("/api", middleware.Auditor(db))

	// Signing in, and accepting an invite, happen before there's a session
	auth := app.Group("/api/auth")
	auth.Get("/status", handler.AuthStatus)
	auth.Post("/login", handler.Login)
	auth.Post("/code", handler.FinishLogin)
	auth.Delete("/code", handler.CancelLogin)
	auth.Post("/passkey/options", handler.PasskeyOptions)
	auth.Post("/passkey", handler.PasskeyLogin)
	// Where everyone needs a second factor, who has none sets one up here
	auth.Post("/enrol/totp", handler.EnrolStartTOTP)
	auth.Post("/enrol/totp/confirm", handler.EnrolConfirmTOTP)
	auth.Post("/enrol/passkey", handler.EnrolStartPasskey)
	auth.Post("/enrol/passkey/confirm", handler.EnrolConfirmPasskey)
	auth.Post("/logout", handler.Logout)
	auth.Get("/invite/:token", handler.GetInvite)
	auth.Post("/invite/:token", handler.AcceptInvite)

	// A new node's install script authenticates with its join token. The
	// script itself is outside /api: `curl <url>/join/<token> | sudo bash`
	app.Get("/join/:token", handler.JoinScript)
	app.Get("/api/join/:token", handler.JoinInfo)
	app.Post("/api/join/:token", handler.Join)
	app.Post("/api/join/:token/network", handler.JoinOverNetwork)

	// The CLI, built with the server so they always match, and the scripts
	// that install it: `curl -fsSL <url>/cli.sh | sh`, or `irm <url>/cli.ps1
	// | iex` on Windows. The version is in every response's header anyway,
	// so it needs no key either.
	cli := handlers.NewCLIFiles(handlers.CLIDir())
	app.Get("/cli.sh", cli.InstallScript)
	app.Get("/cli.ps1", cli.InstallPowerShell)
	app.Get("/cli/:file", cli.Binary)
	app.Get("/api/version", handlers.GetVersion)
	// The guides the web UI shows, built in; the same as on GitHub
	app.Get("/api/docs/*", handlers.GetGuide)

	// MCP clients (Claude Code, editors) control Docktrine through the same
	// routes as below, authenticated by API key only; see cmd/api/mcp
	if os.Getenv("DOCKTRINE_MCP") != "false" {
		app.All("/mcp", mcp.New(db, app, version.Version).Handler())
	}

	authenticate := middleware.Auth(db)
	api := app.Group("/api", func(c *fiber.Ctx) error {
		if strings.HasPrefix(c.Path(), "/api/swagger") {
			return c.Next()
		}
		return authenticate(c)
	})

	// Permissions are checked per route, on what the route touches: an
	// environment, a container (through its app labels) or a server. See
	// internal/access for the model.
	act := middleware.Act
	need := middleware.Need
	// Sensitive actions, for who proved lately that it's them. Those that
	// depend on the body ask in their handler: deploys with host access,
	// containers with volumes, imports and changed keys
	confirmed := middleware.Confirmed
	browser := handlers.BrowserOnly
	onEnv := func(p access.Permission) fiber.Handler { return middleware.NeedOn(p, handler.EnvResource) }
	onAppPath := func(p access.Permission) fiber.Handler { return middleware.NeedOn(p, handler.AppPathResource) }
	onServer := func(p access.Permission) fiber.Handler { return middleware.NeedOn(p, handler.ServerResource) }
	onContainer := func(p access.Permission) fiber.Handler { return middleware.NeedOn(p, handler.ContainerResource) }
	onQueryServer := func(p access.Permission) fiber.Handler { return middleware.NeedOn(p, handler.QueryServerResource) }
	onDatabase := func(p access.Permission) fiber.Handler { return middleware.NeedOn(p, handler.DatabaseResource) }
	// Changing someone's access changes what their devices may open on
	// the network: the gateway hears of it at once
	manageAccess := func(c *fiber.Ctx) error {
		if err := need(access.UsersManage)(c); err != nil || c.Method() == fiber.MethodGet {
			return err
		}
		if c.Response().StatusCode() < 400 {
			handler.AccessChanged()
		}
		return nil
	}

	logger.Info("Setting up routes...")
	api.Get("/swagger/*", swagger.HandlerDefault)

	api.Get("/me", handler.GetMe)
	api.Patch("/me", act("account.update", ""), handler.UpdateMe)
	api.Put("/me/password", handler.ChangePassword)
	// Proving that it's them, before a sensitive action
	api.Post("/me/confirm", act("auth.confirm", ""), handler.ConfirmMe)
	// How its owner signs in: only from their browser session, not a key
	api.Post("/me/totp", act("account.totp_start", ""), browser, confirmed, handler.StartTOTP)
	api.Post("/me/totp/confirm", act("account.totp_on", ""), handler.ConfirmTOTP)
	api.Post("/me/totp/off", act("account.totp_off", ""), browser, confirmed, handler.DisableTOTP)
	api.Post("/me/recovery-codes", act("account.recovery_codes", ""), browser, confirmed, handler.RenewRecoveryCodes)
	api.Post("/me/passkeys/options", handler.AskConfirmPasskey)
	api.Post("/me/passkeys", act("account.passkey_start", ""), browser, confirmed, handler.StartPasskey)
	api.Post("/me/passkeys/confirm", act("account.passkey_add", ""), handler.ConfirmPasskey)
	api.Post("/me/passkeys/:id/remove", act("account.passkey_remove", ""), browser, confirmed, handler.RemovePasskey)

	// Reference data for the access pages
	api.Get("/permissions", handler.ListPermissions)
	api.Get("/roles", handler.ListRoles)

	users := api.Group("/users")
	users.Get("/", manageAccess, handler.ListUsers)
	users.Post("/", act("user.invite", ""), manageAccess, confirmed, handler.CreateUser)
	// Whether everyone needs a second factor
	users.Get("/settings", manageAccess, handler.GetSignInSettings)
	users.Patch("/settings", act("user.settings", ""), manageAccess, browser, confirmed, handler.UpdateSignInSettings)
	users.Get("/:id", manageAccess, handler.GetUser)
	users.Patch("/:id", act("user.update", "user"), manageAccess, handler.UpdateUser)
	users.Delete("/:id", act("user.delete", "user"), manageAccess, handler.DeleteUser)
	users.Post("/:id/reset", act("user.reset_password", "user"), manageAccess, confirmed, handler.ResetUser)
	users.Post("/:id/suspend", act("user.suspend", "user"), manageAccess, handler.SuspendUser)
	users.Post("/:id/reinstate", act("user.reinstate", "user"), manageAccess, confirmed, handler.ReinstateUser)
	users.Post("/:id/grants", act("grant.add", "user"), manageAccess, confirmed, handler.AddUserGrant)
	api.Delete("/grants/:id", act("grant.remove", ""), manageAccess, handler.DeleteGrant)

	teams := api.Group("/teams")
	teams.Get("/", manageAccess, handler.ListTeams)
	teams.Post("/", act("team.create", ""), manageAccess, handler.CreateTeam)
	teams.Patch("/:id", act("team.update", "team"), manageAccess, handler.UpdateTeam)
	teams.Delete("/:id", act("team.delete", "team"), manageAccess, handler.DeleteTeam)
	teams.Post("/:id/members", act("team.member_add", "team"), manageAccess, confirmed, handler.AddTeamMember)
	teams.Delete("/:id/members/:user", act("team.member_remove", "team"), manageAccess, handler.RemoveTeamMember)
	teams.Post("/:id/grants", act("grant.add", "team"), manageAccess, confirmed, handler.AddTeamGrant)

	roles := api.Group("/roles")
	roles.Post("/", act("role.create", ""), manageAccess, handler.CreateRole)
	roles.Put("/:id", act("role.update", "role"), manageAccess, confirmed, handler.UpdateRole)
	roles.Delete("/:id", act("role.delete", "role"), manageAccess, handler.DeleteRole)

	// Everyone can read their own events; audit.view reads everyone's
	audit := api.Group("/audit")
	audit.Get("/", handler.ListAudit)
	audit.Get("/export", handler.ExportAudit)
	audit.Get("/stats", need(access.AuditView), handler.AuditStats)
	audit.Get("/verify", need(access.AuditView), handler.VerifyAudit)

	// Admins' overview of everything, with usage history
	api.Get("/dashboard", need(access.DashboardView), handler.GetDashboard)

	containers := api.Group("/containers")
	// Filtered to the containers the principal can see
	containers.Get("/", handler.ListContainers)
	containers.Post("/start/:id", act("container.start", "container"), onContainer(access.ContainersControl), handler.NotADatabase, handler.NotQuarantined, handler.StartContainer)
	containers.Post("/stop/:id", act("container.stop", "container"), onContainer(access.ContainersControl), handler.NotADatabase, handler.NotQuarantined, handler.StopContainer)
	containers.Get("/:id", onContainer(access.ContainersView), handler.GetContainer)
	containers.Post("/restart/:id", act("container.restart", "container"), onContainer(access.ContainersControl), handler.NotADatabase, handler.NotQuarantined, handler.RestartContainer)
	containers.Post("/create", act("container.create", ""), onQueryServer(access.ContainersCreate), handler.CreateContainer)
	// A WebSocket; the socket handler checks the permission again, on the
	// container's app as well as its node
	containers.Get("/:id/shell", act("shell.container_open", "container"), onContainer(access.ContainersShell), handler.NotQuarantined, confirmed, handler.ShellUpgrade, handler.ContainerShell())

	// Nodes are the machines that run the apps. /servers is the old name,
	// kept so existing clients and scripts keep working.
	for _, prefix := range []string{"/nodes", "/servers"} {
		nodes := api.Group(prefix)
		nodes.Get("/", handler.ListServers)
		nodes.Get("/:name", handler.ServerVisible, handler.GetServer)
		nodes.Post("/", act("server.create", ""), need(access.ServersManage), handler.CreateServer)
		nodes.Put("/:name", act("server.update", "server"), onServer(access.ServersManage), handler.UpdateServer)
		nodes.Delete("/:name", act("server.delete", "server"), onServer(access.ServersManage), handler.DeleteServer)
		nodes.Get("/:name/health", handler.ServerVisible, handler.ServerHealth)
		nodes.Put("/:name/labels", act("server.labels", "server"), onServer(access.ServersManage), handler.SetServerLabels)
		nodes.Post("/:name/ingress", act("server.ingress_install", "server"), onServer(access.ServersManage), handler.InstallIngress)
		nodes.Post("/:name/prune", act("server.prune", "server"), onServer(access.ServersManage), handler.PruneServer)
		// Isolation: the report names every app on the node, so both need
		// the node's management
		nodes.Get("/:name/isolation", onServer(access.ServersManage), handler.IsolationReport)
		nodes.Put("/:name/isolation", act("server.isolation", "server"), onServer(access.ServersManage), handler.SetIsolation)
		nodes.Get("/:name/host-ports", onServer(access.ServersManage), handler.NodePortsReport)
		nodes.Put("/:name/host-ports", act("server.host_ports", "server"), onServer(access.ServersManage), handler.SetNodePorts)
		// The security profile a deploy needs host access to go below
		nodes.Get("/:name/minimum", onServer(access.ServersManage), handler.GetNodeMinimum)
		nodes.Put("/:name/minimum", act("server.minimum", "server"), onServer(access.ServersManage), handler.SetNodeMinimum)
		// What would let a container that was taken over reach the node
		nodes.Get("/:name/checks", onServer(access.ServersManage), handler.NodeChecks)
		// What runs there against what was deployed
		nodes.Get("/:name/container-checks", onServer(access.ServersManage), handler.ContainerChecks)
		nodes.Post("/:name/container-checks/accept", act("server.container_accept", "server"), onServer(access.ServersManage), handler.AcceptContainer)
		nodes.Delete("/:name/container-checks/accept/:container", act("server.container_unaccept", "server"), onServer(access.ServersManage), handler.UnacceptContainer)
	}
	// The machine Docktrine runs on, a node or not
	api.Get("/gateway/checks", need(access.ServersManage), handler.GatewayChecks)

	// One-time commands that turn a machine into a node
	joins := api.Group("/joins")
	joins.Get("/", need(access.ServersManage), handler.ListNodeJoins)
	joins.Get("/defaults", need(access.ServersManage), handler.JoinDefaults)
	joins.Post("/", act("server.join_create", ""), need(access.ServersManage), handler.CreateNodeJoin)
	joins.Get("/:id", need(access.ServersManage), handler.GetNodeJoin)
	joins.Delete("/:id", act("server.join_revoke", "join"), need(access.ServersManage), handler.DeleteNodeJoin)

	api.Get("/config", handler.GetConfig)

	// Updating Docktrine itself, through the installer's updater on the host
	api.Get("/changelog", handler.GetChangelog)
	api.Get("/system/notice", handler.GetSystemNotice)
	api.Get("/system/update", need(access.DocktrineUpdate), handler.GetSelfUpdate)
	api.Post("/system/update", act("system.update_request", ""), need(access.DocktrineUpdate), handler.RequestSelfUpdate)
	api.Post("/system/update/check", need(access.DocktrineUpdate), handler.CheckSelfUpdate)

	// The built-in registry; lists are filtered to the repositories the
	// caller may pull from, deletes are checked on the repository's app
	reg := api.Group("/registry")
	reg.Get("/", middleware.NeedAnywhere(access.RegistryPull), handler.GetRegistry)
	reg.Get("/repos", middleware.NeedAnywhere(access.RegistryPull), handler.ListRegistryRepos)
	reg.Get("/tags", middleware.NeedAnywhere(access.RegistryPull), handler.ListRegistryTags)
	reg.Delete("/tags", act("registry.tag_delete", ""), middleware.NeedAnywhere(access.RegistryDelete), handler.DeleteRegistryTag)
	reg.Post("/gc", act("registry.gc", ""), need(access.RegistryDelete), handler.RegistryGC)

	// Everyone manages their own keys; keys.manage manages all of them
	keys := api.Group("/keys")
	keys.Get("/", handler.ListAPIKeys)
	keys.Post("/", act("key.create", ""), confirmed, handler.CreateAPIKey)
	// How long new keys last by default
	keys.Get("/settings", handler.GetKeySettings)
	keys.Patch("/settings", act("key.settings", ""), need(access.KeysManage), handler.UpdateKeySettings)
	keys.Patch("/:id", act("key.update", "key"), handler.UpdateAPIKey)
	keys.Delete("/:id", act("key.revoke", "key"), handler.RevokeAPIKey)

	// What a key asked for and its owner approves, in the browser. The key
	// only learns what became of it
	api.Get("/approvals/:id", handler.GetApproval)
	api.Post("/approvals/:id/approve", act("approval.approve", ""), handler.ApproveRequest)
	api.Post("/approvals/:id/deny", act("approval.deny", ""), handler.DenyRequest)

	deployments := api.Group("/deployments")
	deployments.Get("/", handler.ListDeployments)
	// The deploy target comes from the body; the handler checks it
	deployments.Post("/", act("env.deploy", ""), middleware.NeedAnywhere(access.AppsDeploy), handler.CreateDeployment)
	deployments.Get("/:id", handler.GetDeployment)

	// Reading a stack or image for the launch form fetches from URLs the
	// user gives, so it takes the same permission as deploying (anywhere)
	canDeploySomewhere := middleware.NeedAnywhere(access.AppsDeploy)
	api.Post("/stacks/inspect", act("launch.inspect_stack", ""), canDeploySomewhere, handler.InspectStack)
	api.Get("/images/inspect", canDeploySomewhere, handler.InspectImage)
	api.Post("/launch/preflight", act("launch.preflight", ""), canDeploySomewhere, handler.Preflight)
	api.Get("/catalog", canDeploySomewhere, handler.ListCatalog)
	// Whether hostnames resolve to the gateway; a read, so not audited
	api.Get("/dns/check", canDeploySomewhere, handler.CheckDNS)

	// Taking over what Portainer runs: reads every node, creates
	// environments and secrets anywhere, so only a global grant allows it
	imports := api.Group("/import")
	imports.Post("/portainer/analyze", act("import.analyze", ""), need(access.ImportRun), handler.AnalyzePortainer)
	imports.Post("/portainer/apply", act("import.apply", ""), need(access.ImportRun), handler.ApplyImport)
	imports.Get("/runs", need(access.ImportRun), handler.ListImportRuns)
	imports.Get("/runs/:id", need(access.ImportRun), handler.GetImportRun)

	// The load balancer. Generated routes are listed to whoever can view
	// their environment, and the rest to routes.view; changing anything
	// needs routes.manage, and network.route (in the handlers) for what
	// sends visitors to the WireGuard network
	viewRoutes := need(access.RoutesView)
	manageRoutes := need(access.RoutesManage)
	routes := api.Group("/routes")
	routes.Get("/", handler.ListRoutes)
	routes.Post("/test", handler.TestRoute)
	routes.Post("/move", act("route.move", ""), manageRoutes, handler.MoveHostname)
	routes.Get("/state", handler.RoutesState)
	routes.Get("/traffic", handler.RoutesTraffic)
	routes.Get("/:id", handler.GetRoute)
	routes.Get("/:id/traffic", handler.RouteTrafficHistory)
	// An app's route: apps.deploy on its environment, not routes.manage
	routes.Get("/:id/balancing", handler.GetRouteBalancing)
	routes.Patch("/:id/balancing", act("route.balancing", "route"), handler.SetRouteBalancing)
	routes.Post("/", act("route.create", ""), manageRoutes, handler.SaveRoute)
	routes.Put("/:id", act("route.update", "route"), manageRoutes, handler.SaveRoute)
	// Docktrine's own routes too, which SaveRoute refuses
	routes.Put("/:id/firewall", act("route.firewall", "route"), manageRoutes, handler.SetRouteFirewall)
	routes.Put("/:id/rate-limits", act("route.rate_limits", "route"), manageRoutes, handler.SetRouteRateLimits)
	routes.Post("/:id/firewall/exclusions", act("route.firewall.exclude", "route"), manageRoutes, handler.AddFirewallExclusion)
	routes.Delete("/:id/firewall/exclusions", act("route.firewall.include", "route"), manageRoutes, handler.RemoveFirewallExclusion)
	// Of an app's route, apps.deploy on its environment will do
	routes.Post("/:id/firewall/put-away", act("route.firewall.put_away", "route"), handler.PutAwaySuggestion)
	routes.Delete("/:id/firewall/put-away", act("route.firewall.put_away_undo", "route"), handler.UndoPutAwaySuggestion)
	routes.Delete("/:id", act("route.delete", "route"), manageRoutes, handler.DeleteRoute)
	// The firewall's events: those of the routes the caller sees
	firewall := api.Group("/firewall")
	firewall.Get("/events", handler.ListWAFEvents)
	firewall.Get("/events/counts", handler.CountWAFEvents)
	firewall.Get("/suggestions", handler.SuggestExclusions)
	firewall.Post("/check", act("firewall.check", ""), handler.CheckFirewall)
	// Bans are the whole gateway's
	firewall.Get("/bans", viewRoutes, handler.ListBans)
	firewall.Post("/bans", act("firewall.ban.add", ""), manageRoutes, handler.AddBan)
	firewall.Delete("/bans", act("firewall.ban.lift", ""), manageRoutes, handler.LiftBans)
	firewall.Get("/patches", handler.ListWAFPatches)
	// Holding an official patch in its staged rollout
	firewall.Put("/patches/:id/hold", act("firewall.patch.hold", ""), manageRoutes, handler.HoldWAFPatch)
	firewall.Delete("/patches/:id/hold", act("firewall.patch.release", ""), manageRoutes, handler.ReleaseWAFPatch)
	// Patch candidates: global, like the patches; skipping changes what
	// everyone sees
	firewall.Get("/candidates", viewRoutes, handler.ListWAFCandidates)
	// Each environment's CVE findings, those of the environments one sees
	firewall.Get("/findings", handler.ListFindings)
	firewall.Post("/scan", act("firewall.scan", ""), manageRoutes, handler.ScanImages)
	firewall.Post("/candidates/skips", act("firewall.candidate.skip", ""), manageRoutes, handler.SkipWAFCandidate)
	firewall.Delete("/candidates/skips/:cve", act("firewall.candidate.unskip", ""), manageRoutes, handler.UnskipWAFCandidate)
	firewall.Get("/patch-set", handler.GetPatchSet)
	firewall.Post("/patch-set/check", act("lb.patches.check", ""), manageRoutes, handler.CheckPatchSet)
	// Local patches: global, like the set. Testing runs on the gateway
	firewall.Get("/local-patches", viewRoutes, handler.ListLocalPatches)
	firewall.Post("/local-patches/test", act("firewall.patch.test", ""), manageRoutes, handler.TestLocalPatch)
	firewall.Post("/local-patches", act("firewall.patch.add", ""), manageRoutes, handler.AddLocalPatch)
	firewall.Patch("/local-patches/:id", act("firewall.patch.set", ""), manageRoutes, handler.SetLocalPatch)
	firewall.Delete("/local-patches/:id", act("firewall.patch.remove", ""), manageRoutes, handler.RemoveLocalPatch)
	// Each kind of alert is filtered by the permission it needs
	api.Get("/alerts", handler.ListAlerts)
	// Channels hear of every kind of alert, so managing them is one
	// permission for all of them. Changing one is sensitive: an intruder
	// would silence them first
	channels := api.Group("/alerts/channels")
	channels.Get("/", need(access.AlertsManage), handler.ListAlertChannels)
	channels.Post("/", act("alert.channel_add", ""), need(access.AlertsManage), handler.AddAlertChannel)
	channels.Patch("/:id", act("alert.channel_update", "channel"), need(access.AlertsManage), confirmed, handler.UpdateAlertChannel)
	channels.Delete("/:id", act("alert.channel_remove", "channel"), need(access.AlertsManage), confirmed, handler.RemoveAlertChannel)
	channels.Post("/:id/test", act("alert.channel_test", "channel"), need(access.AlertsManage), handler.TestAlertChannel)
	channels.Get("/:id/deliveries", need(access.AlertsManage), handler.ListAlertDeliveries)
	heartbeat := api.Group("/alerts/heartbeat")
	heartbeat.Get("/", need(access.AlertsManage), handler.GetHeartbeat)
	heartbeat.Put("/", act("alert.heartbeat_set", ""), need(access.AlertsManage), handler.SetHeartbeat)
	heartbeat.Delete("/", act("alert.heartbeat_off", ""), need(access.AlertsManage), confirmed, handler.RemoveHeartbeat)
	heartbeat.Post("/ping", act("alert.heartbeat_ping", ""), need(access.AlertsManage), handler.PingHeartbeat)
	// The WireGuard network
	network := api.Group("/network")
	network.Get("/", need(access.NetworkView), handler.GetNetwork)
	network.Post("/", act("network.enable", ""), need(access.NetworkManage), handler.EnableNetwork)
	network.Delete("/", act("network.disable", ""), need(access.NetworkManage), handler.DisableNetwork)
	network.Post("/members", act("network.join", ""), need(access.NetworkManage), handler.MoveNodeToNetwork)
	network.Delete("/members/:node", act("network.leave", ""), need(access.NetworkManage), handler.RemoveNodeFromNetwork)
	network.Patch("/members/:node", act("network.set", ""), need(access.NetworkManage), handler.SetNetworkMember)
	network.Post("/members/:node/rotate", act("network.rotate", ""), need(access.NetworkManage), handler.RotateNetworkKey)
	network.Patch("/", act("network.settings", ""), need(access.NetworkManage), handler.UpdateNetworkSettings)
	// Devices: everyone their own, network.manage everyone's (in the
	// handlers)
	network.Get("/devices", handler.ListNetworkDevices)
	network.Post("/devices", act("network.device.add", ""), handler.AddNetworkDevice)
	network.Post("/devices/:id/renew", act("network.device.renew", ""), handler.RenewNetworkDevice)
	network.Delete("/devices/:id", act("network.device.remove", ""), handler.RemoveNetworkDevice)
	// What the caller's devices may open (apps.connect, in the handler)
	network.Get("/services", handler.ListConnectServices)
	lbAPI := api.Group("/lb")
	lbAPI.Get("/status", viewRoutes, handler.LBStatus)
	lbAPI.Get("/history", viewRoutes, handler.LBHistory)
	// A whole config, basic auth password hashes included
	lbAPI.Get("/history/:id", manageRoutes, handler.LBVersion)
	lbAPI.Post("/revert/:id", act("lb.revert", "lb"), manageRoutes, handler.LBRevert)
	lbAPI.Post("/resume", act("lb.resume", ""), manageRoutes, handler.LBResume)
	lbAPI.Get("/settings", viewRoutes, handler.GetLBSettings)
	lbAPI.Patch("/settings", act("lb.settings", ""), manageRoutes, handler.UpdateLBSettings)
	lbAPI.Get("/certificates", viewRoutes, handler.ListLBCertificates)
	lbAPI.Post("/certificates", act("lb.certificate.upload", ""), manageRoutes, handler.UploadLBCertificate)
	lbAPI.Delete("/certificates/:id", act("lb.certificate.delete", ""), manageRoutes, handler.DeleteLBCertificate)
	lbAPI.Get("/import", manageRoutes, handler.ImportFromNPM)
	lbAPI.Post("/import", act("lb.import", ""), manageRoutes, handler.ImportFromNPM)

	// Links to private services: those one side of which the caller sees
	api.Get("/links", handler.ListLinks)

	apps := api.Group("/apps")
	apps.Get("/", handler.ListApps)
	apps.Get("/:app/:env", onEnv(access.AppsView), handler.GetAppEnvironment)
	apps.Delete("/:app/:env", act("env.destroy", "env"), onEnv(access.AppsDestroy), handler.DestroyEnvironment)
	apps.Get("/:app/:env/logs", onEnv(access.AppsView), handler.GetAppLogs)
	apps.Get("/:app/:env/findings", onEnv(access.AppsView), handler.GetEnvironmentFindings)
	// Deploy holds: accepting a risk takes the same permission as the
	// deploy it lets through; who, why and until when are audited
	apps.Get("/:app/:env/hold", onEnv(access.AppsView), handler.GetDeployHold)
	apps.Put("/:app/:env/hold", act("env.hold", "env"), onEnv(access.AppsDeploy), handler.SetDeployHold)
	apps.Post("/:app/:env/hold/accept", act("env.risk_accept", "env"), onEnv(access.AppsDeploy), handler.AcceptRisk)
	apps.Delete("/:app/:env/hold/accept/:vuln", act("env.risk_revoke", "env"), onEnv(access.AppsDeploy), handler.RevokeRisk)
	// Putting one in quarantine takes what stopping it does; lifting it asks
	// to confirm in its handler, which says what that does
	apps.Get("/:app/:env/quarantine", onEnv(access.AppsView), handler.GetQuarantine)
	apps.Post("/:app/:env/quarantine", act("env.quarantine", "env"), onEnv(access.ContainersControl), handler.PutInQuarantine)
	apps.Post("/:app/:env/quarantine/lift", act("env.quarantine_lift", "env"), onEnv(access.ContainersControl), handler.LiftQuarantine)
	// Its security profile, and trying a stricter one
	apps.Get("/:app/:env/security", onEnv(access.AppsView), handler.GetSecurity)
	apps.Post("/:app/:env/security/try", act("env.security_try", "env"), onEnv(access.AppsDeploy), handler.TrySecurity)
	apps.Post("/:app/:env/rollback", act("env.rollback", "env"), onEnv(access.AppsDeploy), handler.RollbackEnvironment)
	apps.Post("/:app/:env/scale", act("env.scale", "env"), onEnv(access.AppsDeploy), handler.ScaleEnvironment)
	// Checking reaches registries and forges, so it takes the same
	// permission as the update it leads to
	apps.Post("/:app/:env/update", act("env.update", "env"), onEnv(access.AppsDeploy), handler.UpdateEnvironment)
	apps.Post("/:app/:env/update/check", act("env.update_check", "env"), onEnv(access.AppsDeploy), handler.CheckUpdates)
	// Live grants: whoever may deploy the provider (the path's environment)
	apps.Post("/:app/:env/links/approve", act("link.approve", "env"), onEnv(access.AppsDeploy), handler.ApproveLink)
	apps.Post("/:app/:env/links/revoke", act("link.revoke", "env"), onEnv(access.AppsDeploy), handler.RevokeLink)
	apps.Delete("/:app/:env/links", act("link.lift", "env"), onEnv(access.AppsDeploy), handler.LiftLink)
	apps.Get("/:app/:env/secrets", onAppPath(access.AppsView), handler.ListSecrets)
	apps.Put("/:app/:env/secrets", act("secret.set", "env"), onAppPath(access.SecretsWrite), handler.SetSecrets)
	apps.Delete("/:app/:env/secrets/:key", act("secret.delete", "env"), onAppPath(access.SecretsWrite), handler.DeleteSecret)
	apps.Get("/:app/:env/backups", onEnv(access.AppsView), handler.ListBackups)
	apps.Post("/:app/:env/backups", act("backup.create", "env"), onEnv(access.BackupsManage), handler.CreateBackup)
	apps.Put("/:app/:env/backups/places", act("backup.places", "env"), onEnv(access.BackupsManage), handler.SetBackupPlaces)
	apps.Post("/:app/:env/backups/:id/restore", act("backup.restore", "env"), onEnv(access.BackupsManage), handler.RestoreBackup)
	apps.Delete("/:app/:env/backups/:id", act("backup.delete", "env"), onEnv(access.BackupsManage), handler.DeleteBackup)

	// Where backups are kept. A node's disk also takes servers.manage on the
	// node, in the handler, and the apps are those that one can see
	store := api.Group("/storage")
	store.Get("/destinations", need(access.StorageView), handler.ListDestinations)
	store.Post("/destinations", act("storage.destination_add", "destination"), need(access.StorageManage), confirmed, handler.AddDestination)
	store.Patch("/destinations/:name", act("storage.destination_update", "destination"), need(access.StorageManage), confirmed, handler.UpdateDestination)
	store.Post("/destinations/:name/check", act("storage.destination_check", "destination"), need(access.StorageManage), handler.CheckDestination)
	store.Delete("/destinations/:name", act("storage.destination_remove", "destination"), need(access.StorageManage), confirmed, handler.RemoveDestination)
	store.Get("/backups", handler.ListBackupStates)
	store.Put("/backups/places", act("storage.backup_places", ""), need(access.StorageManage), confirmed, handler.SetDefaultBackupPlaces)

	// Managed databases. The new one's node and name come from the body, so
	// the handler checks them. Destroying asks to confirm in its handler:
	// a dry run doesn't
	databases := api.Group("/databases")
	databases.Get("/", handler.ListDatabases)
	databases.Post("/", act("database.create", ""), middleware.NeedAnywhere(access.DatabasesManage), handler.CreateDatabase)
	databases.Get("/options", middleware.NeedAnywhere(access.DatabasesManage), handler.GetDatabaseOptions)
	databases.Post("/preflight", act("database.preflight", ""), middleware.NeedAnywhere(access.DatabasesManage), handler.PreflightDatabase)
	databases.Get("/:name", onDatabase(access.DatabasesView), handler.GetDatabase)
	databases.Post("/:name/start", act("database.start", "database"), onDatabase(access.DatabasesManage), handler.StartDatabase)
	databases.Post("/:name/stop", act("database.stop", "database"), onDatabase(access.DatabasesManage), handler.StopDatabase)
	databases.Post("/:name/restart", act("database.restart", "database"), onDatabase(access.DatabasesManage), handler.RestartDatabase)
	databases.Post("/:name/upgrade/preflight", act("database.upgrade_preflight", "database"), onDatabase(access.DatabasesManage), handler.PreflightDatabaseUpgrade)
	databases.Post("/:name/upgrade", act("database.upgrade", "database"), onDatabase(access.DatabasesManage), handler.UpgradeDatabase)
	// Adding one checks the new node in its handler
	databases.Post("/:name/replicas/preflight", act("database.replica_preflight", "database"), onDatabase(access.DatabasesManage), handler.PreflightDatabaseReplica)
	databases.Post("/:name/replicas", act("database.replica_add", "database"), onDatabase(access.DatabasesManage), handler.AddDatabaseReplica)
	databases.Post("/:name/replicas/:number/rebuild", act("database.replica_rebuild", "database"), onDatabase(access.DatabasesManage), handler.RebuildDatabaseReplica)
	// By force it takes databases.destroy, and asks
	databases.Post("/:name/replicas/:number/promote/preflight", act("database.promote_preflight", "database"), onDatabase(access.DatabasesManage), handler.PreflightDatabasePromotion)
	databases.Post("/:name/replicas/:number/promote", act("database.promote", "database"), onDatabase(access.DatabasesManage), handler.PromoteDatabaseReplica)
	databases.Delete("/:name/replicas/:number", act("database.replica_remove", "database"), onDatabase(access.DatabasesManage), handler.RemoveDatabaseReplica)
	databases.Get("/:name/settings", onDatabase(access.DatabasesView), handler.GetDatabaseSettings)
	databases.Post("/:name/settings/preflight", act("database.settings_preflight", "database"), onDatabase(access.DatabasesManage), handler.PreflightDatabaseSettings)
	databases.Patch("/:name/settings", act("database.settings", "database"), onDatabase(access.DatabasesManage), handler.ChangeDatabaseSettings)
	databases.Get("/:name/contents", onDatabase(access.DatabasesView), handler.GetDatabaseContents)
	databases.Post("/:name/databases", act("database.inner_add", "database"), onDatabase(access.DatabasesManage), handler.AddInnerDatabase)
	databases.Patch("/:name/databases/:inner", act("database.extensions", "database"), onDatabase(access.DatabasesManage), handler.ChangeDatabaseExtensions)
	databases.Delete("/:name/databases/:inner", act("database.inner_drop", "database"), onDatabase(access.DatabasesDestroy), handler.DropInnerDatabase)
	databases.Post("/:name/users", act("database.user_add", "database"), onDatabase(access.DatabasesManage), handler.AddDatabaseUser)
	databases.Post("/:name/users/:login/password", act("database.user_password", "database"), onDatabase(access.DatabasesManage), handler.SetDatabaseUserPassword)
	databases.Patch("/:name/users/:login", act("database.user_limit", "database"), onDatabase(access.DatabasesManage), handler.SetDatabaseUserLimit)
	databases.Delete("/:name/users/:login", act("database.user_remove", "database"), onDatabase(access.DatabasesManage), handler.RemoveDatabaseUser)
	// Reading an app's own takes containers.shell on it, and asks
	databases.Get("/:name/import/sources", onDatabase(access.DatabasesManage), handler.ListDatabaseImportSources)
	databases.Post("/:name/import/preflight", act("database.import_preflight", "database"), onDatabase(access.DatabasesManage), handler.PreflightDatabaseImport)
	databases.Post("/:name/import", act("database.import", "database"), onDatabase(access.DatabasesManage), handler.ImportDatabase)
	databases.Get("/:name/monitoring", onDatabase(access.DatabasesView), handler.GetDatabaseMonitoring)
	databases.Patch("/:name/alerts", act("database.alerts", "database"), onDatabase(access.DatabasesManage), handler.SetDatabaseAlerts)
	databases.Get("/:name/logs", onDatabase(access.DatabasesView), handler.GetDatabaseLogs)
	databases.Get("/:name/snapshots", onDatabase(access.DatabasesView), handler.ListDatabaseSnapshots)
	databases.Post("/:name/snapshots", act("database.snapshot", "database"), onDatabase(access.DatabasesManage), handler.TakeDatabaseSnapshot)
	databases.Put("/:name/snapshots", act("database.snapshot_settings", "database"), onDatabase(access.DatabasesManage), handler.SetDatabaseSnapshots)
	// These test the storage from the node, and the first answers with a key
	databases.Put("/:name/snapshots/s3", act("database.s3_set", "database"), onDatabase(access.DatabasesManage), handler.SetDatabaseS3)
	databases.Post("/:name/snapshots/s3/confirm", act("database.s3_confirm", "database"), onDatabase(access.DatabasesManage), handler.ConfirmDatabaseS3)
	databases.Post("/:name/snapshots/s3/test", act("database.s3_test", "database"), onDatabase(access.DatabasesManage), handler.TestDatabaseS3)
	databases.Delete("/:name/snapshots/s3", act("database.s3_remove", "database"), onDatabase(access.DatabasesManage), handler.RemoveDatabaseS3)
	// In place takes databases.destroy, and asks
	databases.Post("/:name/restore/preflight", act("database.restore_preflight", "database"), onDatabase(access.DatabasesManage), handler.PreflightDatabaseRestore)
	databases.Post("/:name/restore", act("database.restore", "database"), onDatabase(access.DatabasesManage), handler.RestoreDatabase)
	databases.Post("/:name/restore/confirm", act("database.restore_confirm", "database"), onDatabase(access.DatabasesDestroy), handler.ConfirmDatabaseRestore)
	databases.Post("/:name/restore/undo", act("database.restore_undo", "database"), onDatabase(access.DatabasesDestroy), handler.UndoDatabaseRestore)
	databases.Get("/:name/console", act("database.console_open", "database"), onDatabase(access.DatabasesConsole), handler.DatabaseConsoleUpgrade, handler.DatabaseConsole())
	// Those that touch an app's secret or deploy it check that in the
	// handler. Deleting the data takes databases.destroy, and asks
	databases.Get("/:name/links", onDatabase(access.DatabasesView), handler.ListDatabaseLinks)
	databases.Post("/:name/links", act("database.link", "database"), onDatabase(access.DatabasesManage), handler.LinkDatabase)
	databases.Post("/:name/links/:app/:env/rotate", act("database.rotate", "database"), onDatabase(access.DatabasesManage), handler.RotateDatabasePassword)
	databases.Delete("/:name/links/:app/:env", act("database.unlink", "database"), onDatabase(access.DatabasesManage), handler.UnlinkDatabase)
	databases.Delete("/:name", act("database.destroy", "database"), onDatabase(access.DatabasesDestroy), handler.DestroyDatabase)

	api.All("/*", func(c *fiber.Ctx) error {
		return c.Status(404).JSON(fiber.Map{
			"error": "Not found",
		})
	})
}
