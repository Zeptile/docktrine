package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/cmd/api/distribution"
	"github.com/Zeptile/docktrine/cmd/api/handlers"
	"github.com/Zeptile/docktrine/cmd/api/mcp"
	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/docs"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/docker"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/lb/gateway"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/npmmove"
	"github.com/Zeptile/docktrine/internal/registry"
	"github.com/Zeptile/docktrine/internal/secrets"
	"github.com/Zeptile/docktrine/internal/selfupdate"
	"github.com/Zeptile/docktrine/internal/version"
	"github.com/Zeptile/docktrine/internal/wgnet/hub"
	"github.com/Zeptile/docktrine/internal/wgnet/userspace"
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/swagger"
	_ "github.com/mattn/go-sqlite3"
)

// @title Docktrine API
// @version 1.0
// @description Docker management API
// @host localhost:3000
// @BasePath /
func main() {
	if len(os.Args) > 1 && (os.Args[1] == "version" || os.Args[1] == "--version") {
		fmt.Println(version.String())
		return
	}
	// ssh's ProxyCommand for nodes on the WireGuard network: joins stdin
	// and stdout to a connection through Docktrine's userspace stack.
	// Before the database: the server holds it, this only needs the socket
	if len(os.Args) > 1 && os.Args[1] == "net-dial" {
		netDial(os.Args[2:])
		return
	}

	// What install.sh --migrate-npm runs in a container of its own
	if len(os.Args) > 1 && os.Args[1] == "migrate-npm" {
		os.Exit(npmmove.Main(os.Args[2:]))
	}

	logger.Init()
	logger.Info("Docktrine " + version.String())
	docs.SwaggerInfo.Version = version.Version

	db, err := database.NewDatabaseConnection()
	if err != nil {
		logger.Fatal(err, "Failed to open the database")
	}
	defer db.Close()

	// Recovery for anyone with a shell on the server, e.g. when every key
	// is lost: docker compose exec docktrine /app/docktrine-api create-key <name>
	// Runs before anything that assumes it is the only server process.
	// For the updater on the host (install.sh --auto): what a restart would
	// cut short, one "busy: " line each; nothing when it's safe
	if len(os.Args) > 1 && os.Args[1] == "busy" {
		busy, err := db.InProgress()
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		for _, b := range busy {
			fmt.Println("busy: " + b)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "invite" {
		if len(os.Args) != 3 {
			fmt.Fprintln(os.Stderr, "usage: docktrine-api invite <username>")
			os.Exit(2)
		}
		inviteAdmin(db, os.Args[2])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "create-key" {
		if len(os.Args) != 3 {
			fmt.Fprintln(os.Stderr, "usage: docktrine-api create-key <name>")
			os.Exit(2)
		}
		key, err := db.CreateAPIKey(os.Args[2], nil)
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "Created API key %q. Store it now, it won't be shown again:\n", key.Name)
		fmt.Println(key.Key)
		return
	}

	if err := db.DeleteExpiredSessions(); err != nil {
		logger.Warn("Failed to delete expired sessions: " + err.Error())
	}
	if err := db.FailStaleDeployments(); err != nil {
		logger.Fatal(err, "Failed to clean up interrupted deployments")
	}
	if err := db.FailStaleBackups(); err != nil {
		logger.Fatal(err, "Failed to clean up interrupted backups")
	}

	// In a container without the Docker socket, as older installers ran
	// it, the "local" node added on first start can never connect. The
	// installer now mounts the socket for the load balancer only, and says
	// so with DOCKTRINE_LOCAL_NODE=false.
	unwanted := os.Getenv("DOCKTRINE_LOCAL_NODE") == "false"
	if removed, err := db.RemoveUnusableLocalServer(database.LocalDockerSocket, unwanted); err != nil {
		logger.Warn("Failed to check the local node: " + err.Error())
	} else if removed && unwanted {
		logger.Info("Removed the \"local\" node: DOCKTRINE_LOCAL_NODE is false")
	} else if removed {
		logger.Info("Removed the \"local\" node: " + database.LocalDockerSocket + " isn't mounted, so it can't be reached")
	}

	if err := docker.SetupSSH(database.DataPath()); err != nil {
		logger.Fatal(err, "Failed to set up SSH")
	}
	if u := handlers.PublicURL(); u != "" && !handlers.ValidPublicURL(u) {
		logger.Warn("DOCKTRINE_URL is not a plain http(s) URL like https://docktrine.example.com; ignoring it")
	}
	if err := db.DeleteOldNodeJoins(); err != nil {
		logger.Warn("Failed to delete old node joins: " + err.Error())
	}

	box, err := secrets.LoadBox(database.DataPath())
	if err != nil {
		logger.Fatal(err, "Failed to load secret key")
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "3000"
	}

	deployCfg := deploy.ConfigFromEnv()
	// The built-in registry, at Docktrine's own address
	var builtin *registry.Builtin
	registryURL := handlers.PublicURL()
	if os.Getenv("DOCKTRINE_BUILTIN_REGISTRY") != "false" {
		signer, err := registry.LoadSigner(database.DataPath())
		if err != nil {
			logger.Fatal(err, "Failed to load the registry's signing key")
		}
		store, err := registry.Open(db, filepath.Join(database.DataPath(), "registry"), signer)
		if err != nil {
			logger.Fatal(err, "Failed to open the registry")
		}
		hosts := registry.HostsFromURL(handlers.PublicURL(), port)
		// A host of its own, such as one Cloudflare doesn't proxy
		if h := strings.TrimSpace(os.Getenv("DOCKTRINE_REGISTRY_HOST")); h != "" {
			hosts.Public = strings.ToLower(h)
			registryURL = "https://" + hosts.Public
		}
		builtin = registry.NewBuiltin(store, hosts)
		deployCfg.Builtin = builtin
		startRegistryJanitor(context.Background(), store)
	}

	deployer := deploy.New(db, box, deployCfg)
	deployer.StartJanitor(context.Background(), 10*time.Minute)
	deployer.StartUpdateChecks(context.Background(), deploy.UpdateIntervalFromEnv())

	// The load balancer on the gateway: idle until the router setting is
	// lb. Its local admin socket is the way back in when a config locks
	// everyone out (docktrine lb status, on the gateway).
	// A new install starts with the router its installer chose
	if s, ok := lbSettingsFromEnv(); ok {
		if seeded, err := db.SeedLBSettings(s); err != nil {
			logger.Warn("Load balancer: settings: " + err.Error())
		} else if seeded {
			logger.Info("Load balancer: router " + s.Router + " (DOCKTRINE_ROUTER)")
		}
	}
	lbGateway := gateway.New(db, gateway.OptionsFromEnv(), nil, nil)
	// Certificate keys and the DNS token are stored encrypted
	lbGateway.SetDecrypt(box.Decrypt)
	lbGateway.SetStickyKey(box.Fingerprint("lb sticky cookies"))
	deployer.SetLoadBalancer(lbGateway)
	// Replicated environments' routes take their backends from the
	// replica rows, and the gateway's checks go back into them
	lbGateway.SetRoutes(deployer.PrepareRoutes)
	lbGateway.SetDraining(deployer.DrainingBackends)
	lbGateway.SetUpstreamsHook(deployer.RecordUpstreams)
	// Docktrine's own routes, before the first reconcile renders them
	if err := db.ReplaceLBSystemRoutes(systemRoutes(registryURL, builtin != nil)); err != nil {
		logger.Warn("Load balancer: system routes: " + err.Error())
	}
	go func() {
		if err := lbGateway.ServeLocal(context.Background(), gateway.LocalSocketPath()); err != nil {
			logger.Warn("Load balancer: local admin socket: " + err.Error())
		}
	}()

	// The WireGuard network's hub: docktrine-wg on the gateway. Does
	// nothing, not even a Docker call, until the network is turned on.
	wgHub := hub.New(db, hub.OptionsFromEnv(), nil)
	wgHub.SetEncrypt(box.Encrypt)
	// Nodes on the network get their private address as their ingress
	wgHub.SetIngress(deployer)
	deployer.SetNodeFirewall(wgHub)
	go wgHub.Run(context.Background())
	// The same agent opens tcp and udp routes' ports on the gateway; it
	// runs for them alone when the network is off
	lbGateway.SetFirewall(wgHub)
	go lbGateway.Run(context.Background())
	go lbGateway.RunTraffic(context.Background())
	// Replaces the replicas of nodes that are lost, and puts them back in
	// order when the nodes return
	deployer.StartKeeper(context.Background(), deploy.KeeperOptionsFromEnv())

	// Docktrine's own member (.2): userspace WireGuard in this process, no
	// privileges. ssh reaches nodes on the network through it with
	// net-dial; others are untouched. Nothing runs while the network is off.
	netSocket := userspace.SocketPath(database.DataPath())
	proxyCommand, err := netDialCommand(netSocket)
	if err != nil {
		logger.Fatal(err, "Failed to find Docktrine's own binary")
	}
	wgSelf := userspace.New(db, box.Decrypt, userspace.Options{
		Joined: wgHub.Push,
		SetHosts: func(hosts []string) error {
			return docker.SetNetworkHosts(hosts, proxyCommand)
		},
	})
	wgHub.SetOnChange(wgSelf.Push)
	wgHub.SetSelf(wgSelf)
	go wgSelf.Run(context.Background())
	go wgSelf.LogServe(context.Background(), netSocket)
	// A new install starts with the network its installer asked for
	// (--wireguard-endpoint), once: an upgrade has no such setting, and
	// turning the network off later sticks
	if n, ok, err := hub.SeedFromEnv(); err != nil {
		logger.Warn("WireGuard: ignoring DOCKTRINE_NETWORK_ENDPOINT: " + err.Error())
	} else if ok {
		go wgHub.Seed(context.Background(), n, time.Minute)
	}

	// Bodies stream in, so registry uploads of any size go straight to
	// disk; LimitBody keeps everything else to what it always was
	app := fiber.New(fiber.Config{StreamRequestBody: true, BodyLimit: middleware.BodyLimit})
	app.Use(middleware.LimitBody(middleware.BodyLimit))

	// Every response says which version answered, so the CLI can tell when
	// it's out of step
	app.Use(middleware.Version())

	// Unauthenticated liveness check for container health checks, ahead of
	// the request logger so it doesn't log every probe
	app.Get("/healthz", func(c *fiber.Ctx) error {
		if err := db.Ping(); err != nil {
			return c.Status(503).SendString("database unavailable")
		}
		return c.SendString("ok")
	})

	app.Use(middleware.RequestLogger())

	// The registry's API, for docker push and pull: /v2/...
	if builtin != nil {
		distribution.New(db, builtin.Store(), registryURL).Mount(app)
	}

	// Serve static files from the web/dist directory for the UI
	app.Static("/", "./web/dist")

	handler := handlers.NewHandler(db, deployer, box)
	handler.SetRegistry(builtin)
	handler.SetLoadBalancer(lbGateway)
	handler.SetNetwork(wgHub)
	handler.SetSelfUpdate(selfupdate.New(database.DataPath(), version.Version))
	handler.StartShellJanitor(context.Background())
	handler.StartAuditRetention(context.Background())
	handler.StartSampler(context.Background())

	// Every change, sign-in and refusal under /api goes to the audit log
	app.Use("/api", middleware.Auditor(db))

	// Signing in, and accepting an invite, happen before there's a session
	auth := app.Group("/api/auth")
	auth.Get("/status", handler.AuthStatus)
	auth.Post("/login", handler.Login)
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

	api := app.Group("/api", func(c *fiber.Ctx) error {
		if strings.HasPrefix(c.Path(), "/api/swagger") {
			return c.Next()
		}
		return middleware.Auth(db)(c)
	})

	// Permissions are checked per route, on what the route touches: an
	// environment, a container (through its app labels) or a server. See
	// internal/access for the model.
	act := middleware.Act
	need := middleware.Need
	onEnv := func(p access.Permission) fiber.Handler { return middleware.NeedOn(p, handler.EnvResource) }
	onAppPath := func(p access.Permission) fiber.Handler { return middleware.NeedOn(p, handler.AppPathResource) }
	onServer := func(p access.Permission) fiber.Handler { return middleware.NeedOn(p, handler.ServerResource) }
	onContainer := func(p access.Permission) fiber.Handler { return middleware.NeedOn(p, handler.ContainerResource) }
	onQueryServer := func(p access.Permission) fiber.Handler { return middleware.NeedOn(p, handler.QueryServerResource) }
	manageAccess := need(access.UsersManage)

	logger.Info("Setting up routes...")
	api.Get("/swagger/*", swagger.HandlerDefault)

	api.Get("/me", handler.GetMe)
	api.Patch("/me", act("account.update", ""), handler.UpdateMe)
	api.Put("/me/password", handler.ChangePassword)

	// Reference data for the access pages
	api.Get("/permissions", handler.ListPermissions)
	api.Get("/roles", handler.ListRoles)

	users := api.Group("/users")
	users.Get("/", manageAccess, handler.ListUsers)
	users.Post("/", act("user.invite", ""), manageAccess, handler.CreateUser)
	users.Get("/:id", manageAccess, handler.GetUser)
	users.Patch("/:id", act("user.update", "user"), manageAccess, handler.UpdateUser)
	users.Delete("/:id", act("user.delete", "user"), manageAccess, handler.DeleteUser)
	users.Post("/:id/reset", act("user.reset_password", "user"), manageAccess, handler.ResetUser)
	users.Post("/:id/suspend", act("user.suspend", "user"), manageAccess, handler.SuspendUser)
	users.Post("/:id/reinstate", act("user.reinstate", "user"), manageAccess, handler.ReinstateUser)
	users.Post("/:id/grants", act("grant.add", "user"), manageAccess, handler.AddUserGrant)
	api.Delete("/grants/:id", act("grant.remove", ""), manageAccess, handler.DeleteGrant)

	teams := api.Group("/teams")
	teams.Get("/", manageAccess, handler.ListTeams)
	teams.Post("/", act("team.create", ""), manageAccess, handler.CreateTeam)
	teams.Patch("/:id", act("team.update", "team"), manageAccess, handler.UpdateTeam)
	teams.Delete("/:id", act("team.delete", "team"), manageAccess, handler.DeleteTeam)
	teams.Post("/:id/members", act("team.member_add", "team"), manageAccess, handler.AddTeamMember)
	teams.Delete("/:id/members/:user", act("team.member_remove", "team"), manageAccess, handler.RemoveTeamMember)
	teams.Post("/:id/grants", act("grant.add", "team"), manageAccess, handler.AddTeamGrant)

	roles := api.Group("/roles")
	roles.Post("/", act("role.create", ""), manageAccess, handler.CreateRole)
	roles.Put("/:id", act("role.update", "role"), manageAccess, handler.UpdateRole)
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
	containers.Post("/start/:id", act("container.start", "container"), onContainer(access.ContainersControl), handler.StartContainer)
	containers.Post("/stop/:id", act("container.stop", "container"), onContainer(access.ContainersControl), handler.StopContainer)
	containers.Get("/:id", onContainer(access.ContainersView), handler.GetContainer)
	containers.Post("/restart/:id", act("container.restart", "container"), onContainer(access.ContainersControl), handler.RestartContainer)
	containers.Post("/create", act("container.create", ""), onQueryServer(access.ContainersCreate), handler.CreateContainer)
	// A WebSocket; the socket handler checks the permission again, on the
	// container's app as well as its node
	containers.Get("/:id/shell", onContainer(access.ContainersShell), handler.ShellUpgrade, handler.ContainerShell())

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
		nodes.Get("/:name/shell", onServer(access.ServersShell), handler.ShellUpgrade, handler.NodeShell())
	}

	// One-time commands that turn a machine into a node
	joins := api.Group("/joins")
	joins.Get("/", need(access.ServersManage), handler.ListNodeJoins)
	joins.Get("/defaults", need(access.ServersManage), handler.JoinDefaults)
	joins.Post("/", act("server.join_create", ""), need(access.ServersManage), handler.CreateNodeJoin)
	joins.Get("/:id", need(access.ServersManage), handler.GetNodeJoin)
	joins.Delete("/:id", act("server.join_revoke", "join"), need(access.ServersManage), handler.DeleteNodeJoin)

	api.Get("/config", handler.GetConfig)

	// Updating Docktrine itself, through the installer's updater on the host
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
	keys.Post("/", act("key.create", ""), handler.CreateAPIKey)
	keys.Patch("/:id", act("key.rename", "key"), handler.RenameAPIKey)
	keys.Delete("/:id", act("key.revoke", "key"), handler.RevokeAPIKey)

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
	// their environment; everything else needs routes.manage everywhere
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
	routes.Delete("/:id", act("route.delete", "route"), manageRoutes, handler.DeleteRoute)
	// Each kind of alert is filtered by the permission it needs
	api.Get("/alerts", handler.ListAlerts)
	// The WireGuard network
	network := api.Group("/network")
	network.Get("/", need(access.NetworkView), handler.GetNetwork)
	network.Post("/", act("network.enable", ""), need(access.NetworkManage), handler.EnableNetwork)
	network.Delete("/", act("network.disable", ""), need(access.NetworkManage), handler.DisableNetwork)
	network.Post("/members", act("network.join", ""), need(access.NetworkManage), handler.MoveNodeToNetwork)
	network.Delete("/members/:node", act("network.leave", ""), need(access.NetworkManage), handler.RemoveNodeFromNetwork)
	network.Patch("/members/:node", act("network.set", ""), need(access.NetworkManage), handler.SetNetworkMember)
	network.Post("/members/:node/rotate", act("network.rotate", ""), need(access.NetworkManage), handler.RotateNetworkKey)
	lbAPI := api.Group("/lb")
	lbAPI.Get("/status", manageRoutes, handler.LBStatus)
	lbAPI.Get("/history", manageRoutes, handler.LBHistory)
	lbAPI.Get("/history/:id", manageRoutes, handler.LBVersion)
	lbAPI.Post("/revert/:id", act("lb.revert", "lb"), manageRoutes, handler.LBRevert)
	lbAPI.Post("/resume", act("lb.resume", ""), manageRoutes, handler.LBResume)
	lbAPI.Get("/settings", manageRoutes, handler.GetLBSettings)
	lbAPI.Patch("/settings", act("lb.settings", ""), manageRoutes, handler.UpdateLBSettings)
	lbAPI.Get("/certificates", manageRoutes, handler.ListLBCertificates)
	lbAPI.Post("/certificates", act("lb.certificate.upload", ""), manageRoutes, handler.UploadLBCertificate)
	lbAPI.Delete("/certificates/:id", act("lb.certificate.delete", ""), manageRoutes, handler.DeleteLBCertificate)
	lbAPI.Get("/import", manageRoutes, handler.ImportFromNPM)
	lbAPI.Post("/import", act("lb.import", ""), manageRoutes, handler.ImportFromNPM)

	apps := api.Group("/apps")
	apps.Get("/", handler.ListApps)
	apps.Get("/:app/:env", onEnv(access.AppsView), handler.GetAppEnvironment)
	apps.Delete("/:app/:env", act("env.destroy", "env"), onEnv(access.AppsDestroy), handler.DestroyEnvironment)
	apps.Get("/:app/:env/logs", onEnv(access.AppsView), handler.GetAppLogs)
	apps.Post("/:app/:env/rollback", act("env.rollback", "env"), onEnv(access.AppsDeploy), handler.RollbackEnvironment)
	apps.Post("/:app/:env/scale", act("env.scale", "env"), onEnv(access.AppsDeploy), handler.ScaleEnvironment)
	// Checking reaches registries and forges, so it takes the same
	// permission as the update it leads to
	apps.Post("/:app/:env/update", act("env.update", "env"), onEnv(access.AppsDeploy), handler.UpdateEnvironment)
	apps.Post("/:app/:env/update/check", act("env.update_check", "env"), onEnv(access.AppsDeploy), handler.CheckUpdates)
	apps.Get("/:app/:env/secrets", onAppPath(access.AppsView), handler.ListSecrets)
	apps.Put("/:app/:env/secrets", act("secret.set", "env"), onAppPath(access.SecretsWrite), handler.SetSecrets)
	apps.Delete("/:app/:env/secrets/:key", act("secret.delete", "env"), onAppPath(access.SecretsWrite), handler.DeleteSecret)
	apps.Get("/:app/:env/backups", onEnv(access.AppsView), handler.ListBackups)
	apps.Post("/:app/:env/backups", act("backup.create", "env"), onEnv(access.BackupsManage), handler.CreateBackup)
	apps.Post("/:app/:env/backups/:id/restore", act("backup.restore", "env"), onEnv(access.BackupsManage), handler.RestoreBackup)
	apps.Delete("/:app/:env/backups/:id", act("backup.delete", "env"), onEnv(access.BackupsManage), handler.DeleteBackup)

	api.All("/*", func(c *fiber.Ctx) error {
		return c.Status(404).JSON(fiber.Map{
			"error": "Not found",
		})
	})

	// Catch-all route for SPA (must be last)
	app.Get("/*", func(c *fiber.Ctx) error {
		return c.SendFile("./web/dist/index.html")
	})

	logger.Info("Starting server on :" + port)
	logger.Info("UI available at: http://localhost:" + port)
	logger.Info("API documentation at: http://localhost:" + port + "/api/swagger/")
	if err := app.Listen(":" + port); err != nil {
		logger.Fatal(err, "Server failed to start")
	}
}

// inviteAdmin prints an invite link for an admin, creating the user if
// needed or resetting their password if they exist.
func inviteAdmin(db *database.DB, username string) {
	var token string
	admin := database.NewGrant{Role: access.RoleAdmin, Scope: "*"}
	u, err := db.GetUserByUsername(username)
	if err == nil && u == nil {
		u, token, err = db.CreateUser(username, "", []database.NewGrant{admin}, nil, "command line")
	} else if err == nil {
		// Recovery: whoever has a shell on the server can make anyone admin,
		// and lift their suspension
		if _, err = db.AddGrant(&u.ID, nil, admin, "command line"); errors.Is(err, database.ErrGrantExists) {
			err = nil
		}
		if err == nil {
			_, err = db.ReinstateUser(u.ID)
		}
		if err == nil {
			token, err = db.ResetUserPassword(u.ID)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	db.RecordAudit(&database.AuditEvent{
		Actor: "command line", Via: "system", Action: "user.admin_invite",
		Target: "user:" + u.Username, Outcome: database.AuditOK,
	})
	fmt.Fprintf(os.Stderr, "Open this in the next %d days to choose a password for %s (admin):\n",
		int(database.InviteLifetime.Hours()/24), u.Username)
	base := handlers.PublicURL()
	if base == "" {
		base = "https://<docktrine host>"
	}
	fmt.Println(base + "/#/invite/" + token)
}

// startRegistryJanitor frees the space of abandoned uploads and of blobs
// no image refers to, once a day. Untagged images stay until someone
// cleans up from the Registry page or the CLI.
func startRegistryJanitor(ctx context.Context, store *registry.Store) {
	go func() {
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				result, err := store.GC(registry.GCOptions{})
				if err != nil {
					logger.Error(err, "Failed to clean up the registry")
				} else if result.Blobs > 0 || result.Uploads > 0 {
					logger.Info(fmt.Sprintf("Registry cleanup freed %d bytes (%d blobs, %d abandoned uploads)",
						result.Bytes, result.Blobs, result.Uploads))
				}
			}
		}
	}()
}

// lbSettingsFromEnv are the load balancer settings a new install starts
// with: DOCKTRINE_ROUTER (npm or lb; the installer writes lb when ports 80
// and 443 are free) and DOCKTRINE_LETSENCRYPT_EMAIL for ACME. Only used
// while no settings are saved, so an upgrade changes nothing.
func lbSettingsFromEnv() (lb.Settings, bool) {
	router := strings.TrimSpace(os.Getenv("DOCKTRINE_ROUTER"))
	email := strings.TrimSpace(os.Getenv("DOCKTRINE_LETSENCRYPT_EMAIL"))
	if router == "" && email == "" {
		return lb.Settings{}, false
	}
	s := lb.DefaultSettings()
	if router != "" {
		s.Router = router
	}
	s.ACMEEmail = email
	if err := lb.ValidateSettings(s); err != nil {
		logger.Warn("Ignoring DOCKTRINE_ROUTER and DOCKTRINE_LETSENCRYPT_EMAIL: " + err.Error())
		return lb.Settings{}, false
	}
	return s, true
}

// systemRoutes are the load balancer's routes to Docktrine itself: its UI
// and API at DOCKTRINE_URL's host, and the registry's own host when it has
// one (DOCKTRINE_REGISTRY_HOST).
func systemRoutes(registryURL string, registry bool) []lb.Route {
	host := func(u string) string {
		if !handlers.ValidPublicURL(u) {
			return ""
		}
		parsed, err := url.Parse(u)
		if err != nil {
			return ""
		}
		return parsed.Hostname()
	}
	registryHost := ""
	if registry {
		registryHost = host(registryURL)
	}
	addr, port := deploy.DocktrineListen()
	return lb.SystemRoutes(host(handlers.PublicURL()), registryHost, net.JoinHostPort(addr, strconv.Itoa(port)))
}
