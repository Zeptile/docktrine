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
	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/docs"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/alerts"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/deploy"
	"github.com/Zeptile/docktrine/internal/docker"
	"github.com/Zeptile/docktrine/internal/imagescan"
	"github.com/Zeptile/docktrine/internal/lb"
	"github.com/Zeptile/docktrine/internal/lb/gateway"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/Zeptile/docktrine/internal/managed/postgres"
	"github.com/Zeptile/docktrine/internal/manifest"
	"github.com/Zeptile/docktrine/internal/npmmove"
	"github.com/Zeptile/docktrine/internal/registry"
	"github.com/Zeptile/docktrine/internal/secrets"
	"github.com/Zeptile/docktrine/internal/selfupdate"
	"github.com/Zeptile/docktrine/internal/version"
	"github.com/Zeptile/docktrine/internal/wafcandidates"
	"github.com/Zeptile/docktrine/internal/wgnet/hub"
	"github.com/Zeptile/docktrine/internal/wgnet/userspace"
	"github.com/gofiber/fiber/v2"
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
	// is lost: docker compose exec docktrine /app/docktrine-api create-key <name> --owner <username>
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
	// For someone who lost their phone and their recovery codes
	if len(os.Args) > 1 && os.Args[1] == "reset-2fa" {
		if len(os.Args) != 3 {
			fmt.Fprintln(os.Stderr, "usage: docktrine-api reset-2fa <username>")
			os.Exit(2)
		}
		if err := resetSecondFactor(db, os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "create-key" {
		if code := createKey(db, os.Args[2:], os.Stdout, os.Stderr); code != 0 {
			db.Close()
			os.Exit(code)
		}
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
	deploy.KeepFilesApart(database.DataPath(), database.LocalDockerSocket)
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

	// Sends alerts to the channels
	dashboard := handlers.PublicURL()
	if !handlers.ValidPublicURL(dashboard) {
		dashboard = ""
	}
	deliverer := alerts.New(db, box.Decrypt, alerts.Senders(dashboard), alerts.Options{})
	go deliverer.Run(context.Background())
	// Tells a monitor elsewhere that this server is alive
	heartbeat := alerts.NewHeartbeat(db, box.Encrypt, box.Decrypt)
	go heartbeat.Run(context.Background())

	deployCfg := deploy.ConfigFromEnv()
	// The built-in registry, at Docktrine's own address
	var builtin *registry.Builtin
	var scanner *imagescan.Scanner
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
		// Trivy on the gateway, on every push and daily
		if imagescan.Enabled() {
			scanner = imagescan.New(db, store, imagescan.OptionsFromEnv(), nil)
			store.OnPush = scanner.Notify
			go scanner.Run(context.Background())
			deployCfg.ImageScanning = true
		} else {
			logger.Info("Image scanning: off (DOCKTRINE_IMAGE_SCANNING)")
		}
	}

	deployCfg.AgentImage = hub.OptionsFromEnv().Image
	deployer := deploy.New(db, box, deployCfg)
	deployer.StartJanitor(context.Background(), 10*time.Minute)
	deployer.StartBackups(context.Background())
	deployer.StartUpdateChecks(context.Background(), deploy.UpdateIntervalFromEnv())
	// CVE findings per environment: the images each runs, KEV and EPSS
	// daily, and the alert
	if scanner != nil {
		var feeds *wafcandidates.Feeds
		if !strings.EqualFold(os.Getenv("DOCKTRINE_VULN_FEEDS"), "off") {
			feeds = wafcandidates.Public()
		}
		deployer.StartFindings(context.Background(), feeds)
	}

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
	// Private hostnames: the load balancer's matcher lets in the devices
	// the hub says may connect, and follows within seconds of a change
	lbGateway.SetPrivateAccess(wgHub.PrivateHostAccess)
	wgHub.SetOnHostAccess(func() { lbGateway.Push(gateway.CauseReconcile) })
	go lbGateway.Run(context.Background())
	go lbGateway.RunTraffic(context.Background())
	go lbGateway.RunSuggestions(context.Background())
	// Virtual patch sets published between releases
	lbGateway.SetPatchReleases(gateway.PatchReleasesFromEnv())
	go lbGateway.RunPatchUpdates(context.Background())
	go lbGateway.RunLocalPatchPromotions(context.Background())
	// Replaces the replicas of nodes that are lost, and puts them back in
	// order when the nodes return
	deployer.StartKeeper(context.Background(), deploy.KeeperOptionsFromEnv())

	// Finishes quarantines on nodes that couldn't be reached, or restarted
	deployer.StartQuarantines(context.Background())

	// Goes on with security profiles that were being tried
	deployer.ResumeTrials()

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

	// Managed databases: goes on with what a restart cut short
	databases := managed.New(db, postgres.New())
	databases.Connect(managed.Outside{Firewall: wgHub, LoadBalancer: lbGateway, Encrypt: box.Encrypt, Decrypt: box.Decrypt,
		Tags: deployer.ImageTags, Digest: deployer.ImageDigest, ReleasesEvery: deploy.UpdateIntervalFromEnv(),
		// The spec that runs already, which whoever deployed it was allowed to
		Deploy: func(spec *manifest.Spec, by string) (*database.Deployment, error) {
			return deployer.Start(spec, by, true)
		}})
	deployer.SetDatabases(databases)
	go databases.Run(context.Background())

	// Bodies stream in, so registry uploads of any size go straight to
	// disk; LimitBody keeps everything else to what it always was
	// Nodes pull with a token that lists the repositories it opens, which
	// doesn't fit in the default 4 KiB of headers with many of them
	app := fiber.New(fiber.Config{StreamRequestBody: true, BodyLimit: middleware.BodyLimit, ReadBufferSize: 32 << 10})
	app.Use(middleware.LimitBody(middleware.BodyLimit))

	// Every response says which version answered, so the CLI can tell when
	// it's out of step
	app.Use(middleware.Version())
	index, _ := os.ReadFile("./web/dist/index.html")
	app.Use(middleware.SecurityHeaders(index))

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
	handler.SetScanner(scanner)
	handler.SetLoadBalancer(lbGateway)
	handler.SetNetwork(wgHub)
	handler.SetDatabases(databases)
	handler.SetAlerts(deliverer)
	handler.SetHeartbeatPinger(heartbeat)
	handler.SetSelfUpdate(selfupdate.New(database.DataPath(), version.Version))
	handler.StartUpdateNews(context.Background())
	go handler.RemoveNodeShells()
	handler.StartAuditRetention(context.Background())
	handler.StartWAFCandidates(context.Background())
	handler.StartSampler(context.Background())
	handler.StartWatch(context.Background())
	handler.StartNodeChecks(context.Background())
	handler.StartContainerChecks(context.Background())

	mountAPI(app, db, handler)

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
	if u.SecondFactor {
		fmt.Fprintf(os.Stderr, "They're asked for their second factor too. If they lost it: docktrine-api reset-2fa %s\n", u.Username)
	}
}

// resetSecondFactor makes someone's password enough again and signs them
// out everywhere.
func resetSecondFactor(db *database.DB, username string) error {
	u, err := db.GetUserByUsername(username)
	if err != nil {
		return err
	}
	if u == nil {
		return fmt.Errorf("there is no user %q", username)
	}
	removed, err := db.RemoveSecondFactor(u.ID, "docktrine-api reset-2fa on the server")
	if err != nil {
		return err
	}
	if !removed {
		return fmt.Errorf("%s has no second factor; nothing changed", u.Username)
	}
	if err := db.RecordAudit(&database.AuditEvent{
		Actor: "command line", Via: "system", Action: "user.reset_factors",
		Target: "user:" + u.Username, Outcome: database.AuditOK,
	}); err != nil {
		return fmt.Errorf("the second factor is gone, but the audit log couldn't be written: %w", err)
	}
	next := "signs in with only their password now"
	if required, err := db.SecondFactorRequired(); err == nil && required {
		next = "sets up a new one after their password"
	}
	fmt.Printf("%s %s, and was signed out everywhere. Their API keys still work.\n", u.Username, next)
	return nil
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
