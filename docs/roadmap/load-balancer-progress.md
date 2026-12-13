# Load balancer: phase 1 progress

The steps of [Building phase 1](load-balancer.md#building-phase-1), one pull
request each, in order. Each step is done by one session, which ticks its box
in its own pull request and leaves short handoff notes under it for the next
session: what changed, decisions it made, and traps it hit.

The design is in [load-balancer.md](load-balancer.md). Read the sections a
step links to, not the whole document. If a step finds the design is wrong
or incomplete, it updates the design in the same pull request and says so in
its notes.

- [x] **1. The image.** An `lb/` directory with an xcaddy build of Caddy,
  caddy-l4 and the Cloudflare DNS provider, published as
  `ghcr.io/zeptile/docktrine-lb`. Pinned versions, a version that follows
  Docktrine's, a release workflow next to the main image's, and a smoke test:
  admin API on a Unix socket only, one HTTP and one layer-4 route loaded and
  served, and the config resumed after a restart. Design:
  [Engine: Caddy](load-balancer.md#engine-caddy),
  [Where the admin API listens](load-balancer.md#where-the-admin-api-listens),
  [The gateway container](load-balancer.md#the-gateway-container).

  Notes (step 1):
  - **What's there:** `lb/Dockerfile` (Caddy v2.11.9, caddy-l4 v0.1.3,
    caddy-dns/cloudflare v0.2.4, xcaddy v0.4.7, Go 1.27.5, Alpine 3.22, all
    `ARG`s at the top), `lb/smoke-test.sh`, `lb/README.md`. Release and
    Release arm64 workflows are now matrices over `docktrine` and
    `docktrine-lb`, same tags; arm64 skips `docktrine-lb` for tags without
    `lb/`. CI has an `lb` job that builds and runs the smoke test. Neither
    release workflow has run yet (no tags made); the CI job runs on this PR.
  - **Runtime contract for step 3:** `caddy run --resume` with no
    `--config`. Volumes `/data` (`XDG_DATA_HOME=/data`, autosave at
    `/data/config/caddy/autosave.json`) and `/run/docktrine-lb`. Admin
    socket `/run/docktrine-lb/admin.sock`, mode `0600`: the client must run
    as root (the docktrine container does). Any `Host` header works on the
    socket. Caddy runs as root, the simplest way to bind 80/443 with host
    networking.
    `DOCKTRINE_LB_VERSION` env and the `org.opencontainers.image.version`
    label carry Docktrine's version, `software.zeptile.docktrine.caddy-version`
    the Caddy one.
  - **Decision (design updated):** `CADDY_ADMIN` points at the socket, so a
    rendered config with no `admin` block stays off TCP. Step 2's renderer
    should still emit the `admin` block explicitly.
  - **For step 2's renderer:** Caddy answers a host no route matches with an
    empty `200`, not an error. [Hostnames with no
    route](load-balancer.md#hostnames-with-no-route) needs an explicit
    catch-all route. Servers on a port other than 80/443 need
    `automatic_https.disable` or Caddy tries to get certificates for them.
  - **Traps:** the image is pure Go and cross-compiles with no `RUN` in the
    final stage, so `--platform linux/amd64` builds here with no QEMU
    (about 70 s), but the amd64 image can't run here; smoke tests run on
    arm64 locally and amd64 in CI. `curlimages/curl` runs as a non-root user
    and gets "connection refused" on the 0600 socket until `--user 0`.
    caddy-l4 needs Go ≥ 1.26.9.
- [x] **2. Model, validation and renderer.** The `lb_*` tables and `alerts`,
  an `internal/lb` package with route validation, precedence, the backend
  deny list, `Render()` tested with golden files, and an admin client over
  the Unix socket. Design: [Data model](load-balancer.md#data-model),
  [Validation and precedence](load-balancer.md#validation-and-precedence),
  [Who can route where](load-balancer.md#who-can-route-where),
  [Rendering](load-balancer.md#rendering),
  [Defaults for every HTTP route](load-balancer.md#defaults-for-every-http-route).

  Notes (step 2):
  - **What's there:** `internal/lb`: `model.go` (Route, Match, Options,
    Certificate, Settings and their constants), `validate.go` (`Validate`
    normalises paths, methods and headers in place; `ValidateTLS`,
    `ValidateSettings`), `precedence.go` (`Rules` sorts, `Find` is the
    core of "Test a URL", `CheckConflicts`), `deny.go` (`DenyList`),
    `render.go` (`Render`), `admin.go` (`AdminClient`: `Load`, `Config`,
    `Ping`; Caddy's refusals come back as `*AdminError`). Golden files in
    `internal/lb/testdata` (`go test ./internal/lb -run TestRender -update`,
    then review the diff). Tables in `internal/database/lb.go`, with
    `SaveLBRoute` (validates and checks conflicts in one transaction),
    `GetLBRoute`, `ListLBRoutes`, `DeleteLBRoute` (refuses system routes),
    `GetLBSettings`, `SaveLBSettings`.
  - **Real test:** `lb/test-render.sh` builds the image, starts whoami
    backends, and runs `TestAgainstCaddy` as root in a container next to
    docktrine-lb: it loads the rendered configs through `AdminClient` and
    checks redirects, HTTP/2, certificates, precedence, forwarded headers,
    HSTS, compression, basic auth, IP deny, a refused config. Not in CI yet.
    Step 3 can grow it into the Pebble tests.
  - **Decisions (design updated):** one Caddy route per hostname × path
    prefix; servers named `https` (443) and `http` (80, `tls: none` routes);
    `certificate:<id>` pinned by a TLS connection policy and tag; rate
    limits refused (no plugin in the image); `tcp`, `udp` and `passthrough`
    refused until phase 3. Generated, system, and custom/imported routes
    are three owners: a hostname can't cross owners (the `routes move` of
    step 6 will have to change the owner on purpose).
  - **Left for later steps:** the deny list needs the gateway's addresses,
    Docktrine's port and the SSH port from the caller, and isn't run by
    `SaveLBRoute` (step 4 and 6 callers). The catch-all for hostnames with
    no route, `unknown_host` and `nosni_default` aren't rendered: step 5.
    DNS token storage (column `lb_settings.dns_token`, untouched by
    `SaveLBSettings`) and certificate/alert functions: step 7. Instances and
    config versions functions: step 3. No access logs or metrics in the
    config yet.
  - **Traps:** Caddy's Cloudflare module refuses a token that isn't shaped
    like one at load time, so a bad token fails the whole `/load` (step 7:
    check the shape when it's saved). Caddy only answers an ACME challenge
    while one is pending; other `/.well-known/acme-challenge/` requests get
    the HTTPS redirect, which is fine. Caddy doesn't compress responses
    under 512 bytes. Caddy reloads with an eternal grace period: old
    connections (log streams) are never cut on reload. Mount test binaries
    from the repo (`dist/`), not `/tmp`: the sandbox's `/tmp` isn't the one
    the Docker daemon sees.
- [x] **3. Instance management.** Deploying `docktrine-lb` on the gateway,
  the reconcile loop, config history, revert and pause, safe mode, the local
  admin socket for the CLI, `docktrine lb status`, and integration tests
  against the real image with Pebble. Design:
  [Configuration](load-balancer.md#configuration-push-with-a-reconcile-loop),
  [Config history and rollback](load-balancer.md#config-history-and-rollback),
  [Emergency access](load-balancer.md#emergency-access),
  [Testing](load-balancer.md#testing).

  Notes (step 3):
  - **What's there:** `internal/lb/gateway`: `Manager` (`Run` loop every
    minute and on `Push(cause)`, `Reconcile`, `Revert`, `Pause`, `Resume`,
    `SafeMode`, `History`, `Status`), `docker.go` (creates, starts and
    upgrades the `docktrine-lb` container; pulls only when the image is
    missing, so local tags work), `local.go` (the local admin socket at
    `data/lb.sock`, 0600, audited). `lb.Hash` hashes a config by content,
    since Caddy hands configs back re-encoded. DB functions in
    `internal/database/lb_instances.go`. `cmd/api/main.go` starts both;
    `docktrine lb status|history|revert|pause|resume|safe-mode` talk to the
    socket (no API key; default `/opt/docktrine/data/lb.sock`).
  - **Real tests:** `lb/test-gateway.sh` (now in CI's `lb` job) runs
    `TestAgainstDocker`: the real image on Docker, Pebble as the CA, deploy,
    restart, stopped and removed containers, upgrade, a refused config,
    revert, safe mode, resume. Plus an end-to-end run by hand: the real
    server binary in a container with `router = lb`, the CLI through the
    socket (output in the PR).
  - **Decisions (design updated):** the instance starts only when the
    `router` setting is `lb` (there's no command to set it yet; tests write
    it in SQLite). Docktrine reaches the gateway's Docker through the
    mounted socket (`DOCKTRINE_LB_DOCKER_HOST` to change it). Volumes are
    named `docktrine-lb-data` and `docktrine-lb-admin`. Pause, revert and
    safe mode all set `pinned_version`; the mode comes from the pinned
    version's cause. Added `lb resume` and the causes `reconcile`,
    `revert:<id>`, `pause`, `resume`. A refused config isn't retried until
    the render changes; `accepted` stays NULL when the instance didn't
    answer. Test-only env: `DOCKTRINE_LB_IMAGE`, `DOCKTRINE_LB_NETWORK`,
    `DOCKTRINE_LB_ACME_DIRECTORY`, `DOCKTRINE_LB_ACME_ROOTS` (the last two
    are `lb.Settings` fields that aren't stored). Safe mode adds Caddy's
    `internal` issuer after ACME (`Settings.SelfSignedFallback`).
  - **For later steps:** step 4 calls `Manager.Push("deploy:<id>")` after
    writing routes and creates the system routes (safe mode renders only
    those; today it renders none). Step 5 decides what turns the instance on
    (router `lb`, or the migration's start) and how it's turned off: going
    back to `npm` leaves the container running and holding 80/443. Step 6
    exposes status/history/revert over the API and MCP (the `Manager` is
    built in `main.go`; pass it to the handlers). Step 7: `render` passes no
    certificates yet. Step 8: the installer must mount `/var/run/docker.sock`
    and the `docktrine-lb-admin` volume into the docktrine container, and
    mounting the socket keeps the "local" node (see
    `RemoveUnusableLocalServer`), which may need hiding.
  - **Traps:** Caddy's own `GET /config/` is compact JSON, so compare
    hashes of decoded JSON, never bytes. Pebble's HTTPS is signed by
    `pebble.minica.pem`; Caddy must be told to trust it
    (`trusted_roots_pem_files`, a path inside the docktrine-lb container,
    so the test copies it into the data volume), and its issuing root is new
    each start (`https://pebble:15000/roots/0`). A missing roots file is an
    easy way to make Caddy refuse a config. The test binary uses SQLite
    (cgo), so it's linked statically to run in busybox. Host networking
    can't be tested on this laptop (Tailscale holds :443 on one address),
    hence `DOCKTRINE_LB_NETWORK`. The `docktrine` network here belongs to
    an existing container (`n8n-prod-5`); leave it.
- [x] **4. Generated and system routes.** Deploys write routes when the
  router setting is `lb`, with the pending behaviour. A `Router` interface
  with NPM and LB implementations replaces the direct NPM calls in
  `internal/deploy`. Traefik switches to trusted forwarded headers. Design:
  [Deploys and the load balancer](load-balancer.md#deploys-and-the-load-balancer),
  [Visitors' addresses](load-balancer.md#visitors-addresses).

  Notes (step 4):
  - **What's there:** `internal/deploy/router.go`: `Router` (`Routes`,
    `Remove`) and `RouteChange` (`Commit`, `Rollback`), `npmRouter` (the
    old `syncProxyHosts`, unchanged, still after the deploy) and `lbRouter`;
    `Deployer.SetLoadBalancer`, `RoutesPending`, `LBHostnames`.
    `lb.GeneratedRoute` (one route per environment, named `<app>/<env>`,
    to the node's `ingress_host:ingress_port`), `lb.SystemRoutes`. DB:
    `ListLBEnvironmentRoutes`, `ReplaceLBEnvironmentRoutes` (returns the
    old routes, for a rollback), `ReplaceLBSystemRoutes` (at startup in
    `main.go`). `Manager.Apply` (a reconcile that waits and reports whether
    the routes are live) and `Manager.SyncedAt`; the loop retries every
    10 s after a failure. `GET /apps/{app}/{env}` has `routes_pending` and
    lists load balancer hostnames too; the environment page shows "Routes
    pending" under Hostnames.
  - **Real test:** by hand, like step 3: the real server binary as root in
    a container with `router = lb`, the real `docktrine-lb` image with
    Pebble, Traefik installed through the API on the local node, whoami
    deployed through the API. Checked: routes loaded before the container
    started; visitor address through Caddy, forged headers dropped by Caddy
    and by Traefik; system route serving `/healthz`; `docker pause
    docktrine-lb` → deploy succeeds with "Routes pending" and a warning for
    the new hostname, the UI line (Playwright), loaded within the next
    10 s retry; Caddy refusing (Pebble roots file removed) → deploy fails
    before the containers change, routes put back, nothing pending, old
    container serving; destroy removes the route before the containers.
  - **Decisions (design updated):** routes are written before the deploy
    pulls anything, not between "new container healthy" and "old one
    stopped" (that would mean hooking every deploy strategy); a failed
    deploy puts the old routes back. Replacing keeps a route's ID by name
    and its `updated_at` when unchanged, so a redeploy reloads nothing and
    isn't pending, and a rollback restores the exact rows. Missing
    `ingress_host` or a backend on the deny list fails an lb deploy (NPM
    only warned). Traefik trusts loopback, the node's `docktrine` network
    gateway, `DOCKTRINE_PUBLIC_IP`, and `DOCKTRINE_GATEWAY_IPS` or else
    every private range (see Visitors' addresses). Destroys remove routes
    on both NPM and the load balancer, whatever the setting, before the
    containers. Cause `destroy:<app>/<env>`.
  - **For later steps:** step 5: environments still have NPM proxy hosts
    after the router turns to `lb` (deploys don't touch them now); going
    back to `npm` leaves the load balancer routes in place. A hostname
    with no route gets a TLS handshake failure today. Step 6: the API
    hasn't got a routes endpoint yet; `routes_pending` is only on the
    environment detail, not the app list. Manifest options for generated
    routes (`overridden by options in docktrine.yaml`) aren't in the
    manifest yet. Step 8/9: existing nodes keep `forwardedheaders.insecure`
    until their ingress is installed again; set `DOCKTRINE_GATEWAY_IPS` on
    the gateway first if nodes reach it over public addresses.
  - **Traps:** a config Caddy refused isn't retried until the render
    changes, even after the cause is fixed (a restored file, a restart):
    change a route, or step 6/7 may want `lb resume` to force a retry.
    `docker stop docktrine-lb` doesn't simulate an outage (the reconcile
    restarts it at once); `docker pause` does. On this laptop every
    connection to a published port from a container arrives from the
    `docktrine` network's gateway (172.18.0.1, the userland proxy), so to
    test an untrusted client, talk to Traefik's container directly on
    that network. The API key header is `X-API-Key`, not `Authorization`.
- [x] **5. Side by side.** The SNI fall-through to NPM, hostnames with no
  route, and the migration switch per hostname. Design:
  [Side by side with NPM](load-balancer.md#side-by-side-with-npm),
  [Hostnames with no route](load-balancer.md#hostnames-with-no-route).

  Notes (step 5):
  - **What's there:** `lb.Settings.NPMHTTP`/`NPMHTTPS` (columns
    `npm_http`, `npm_https`, also added by `migrate()` for databases made
    before), `SideBySide()`, `Active()`; `ValidateSettings` wants both or
    neither and refuses NPM on the load balancer's own 80/443. `Render`:
    the layer-4 fall-through (`fallThrough`), a catch-all on both servers
    (`unknownHostRoute`), the self-signed `unknown.docktrine.invalid`
    (`selfSigned`, `pki` app, `fallback_sni`/`default_sni`, a `drop`
    policy for no SNI), HTTP/3 forced off while NPM is behind. New goldens
    `side-by-side*`, `reject*`, `nosni-default`; the old ones gained the
    catch-all. Gateway: runs when `Active()`, otherwise `stop()` stops the
    container (`Runtime.Stop`) if an instance row exists; `Status` has
    `router` and `npm`, shown by `docktrine lb status`.
    `internal/deploy/move.go`: `Deployer.MoveHostname(ctx, host, "lb"|"npm")`
    returning a `Move`; `npmRouter` now keeps moved hostnames' generated
    route in step with each deploy (`lbRouter.only`).
    `db.ProxyHostEnvironment(domain)`.
  - **Real test:** `TestSideBySideAgainstDocker` in `lb/test-gateway.sh`
    (so in CI's `lb` job): real image, Pebble, two whoami containers as
    NPM (`npm:8443` with the `nas` test certificate, `npm-http:8080`).
    Checks: everything falls through (TLS with and without SNI, HTTP with
    its Host, ACME challenges), `MoveHostname` to lb gets a Pebble
    certificate and the redirect while other hostnames stay on NPM, back
    to npm falls through again, then without NPM: 404 page with the
    self-signed certificate, no SNI refused, Host mismatch 404, `reject`
    refuses TLS and closes HTTP, and off stops the container. Plus
    `lb/test-render.sh` still passes with the catch-alls.
  - **Decisions (design updated):** turning NPM's addresses on is what
    starts the migration; `router` stays `npm` until the cut-over. Off
    means stopped, not removed. One generated route per environment holds
    only the moved hostnames. `proxy_hosts` rows and NPM's proxy hosts
    stay while NPM is behind (the design said the row is deleted). A
    custom/imported route moves as a whole. Bare IP over HTTPS follows
    `nosni_default`, not `unknown_host` (the design had both).
    `nosni_default=default` serves the self-signed certificate until step
    7 adds the default one. Cause `move:<hostname>`.
  - **For later steps:** step 6: no surface for the switch or the
    settings yet: `docktrine routes move`, the API/MCP and the Migrate
    screen should call `MoveHostname` (it returns `Move.With` and
    `Move.Warning` to show), and something must set `npm_http`/`npm_https`
    and `router` (validate with `ValidateSettings`; `SaveLBSettings`
    doesn't). Import should create imported routes disabled (the switch
    enables them); moving an NPM-only hostname today says "import it from
    NPM first". Step 7: `nosni_default=default` should pick the default
    certificate (`default_sni` needs one of its names). Step 8/9: NPM
    must move to 8080/8443 before `npm_http`/`npm_https` are set, and back
    to 80/443 after they're cleared (the container is stopped on the
    next reconcile, within a minute). Docktrine's own hostname (system
    route) moves to the load balancer the moment it starts. NPM sees
    every visitor as `127.0.0.1` while behind: hostnames with NPM IP
    access lists should move early.
  - **Traps:** caddy-l4's wrapper module is `caddy.listeners.layer4`
    (`"wrapper": "layer4"`), and once `listener_wrappers` is set the
    `tls` wrapper must be listed after it. Caddy's `fallback_sni` also
    answers an empty SNI, hence the `drop` policy. Caddy inserts its auto
    redirects after the last route with a host matcher, so a catch-all at
    the end is safe; its own catch-all redirect lands after ours and is
    never reached. A known SNI with an unknown Host header used to get an
    empty `200`; now it's the 404 page. `traefik/whoami` serves TLS with
    `--cert`/`--key`, handy as a fake NPM.
- [x] **6. Custom routes and import.** The `routes.manage` and
  `network.route` permissions, API, CLI, MCP tools with `dry_run`, the
  skill's migration and 502 playbooks, then the Routes and Migrate screens in
  the UI. Design: [Importing from NPM](load-balancer.md#importing-from-npm),
  [Surfaces](load-balancer.md#surfaces),
  [MCP server and Claude skill](load-balancer.md#mcp-server-and-claude-skill).

  Notes (step 6):
  - **What's there:** `internal/deploy/routes.go` (`SaveRoute`,
    `DeleteRoute`, `TestRoute`, all with dry run; `RoutePlan`) and
    `npmimport.go` (`ImportFromNPM`, `ImportHost` statuses app, import,
    exists, flagged, skipped). `MoveHostname` gained `dryRun` and
    `Move.Certificates`. `npm.ProxyHost` reads the fields the import needs
    (`npm.Bool` takes `true` or `1`). Handlers in
    `cmd/api/handlers/routes.go`, wired in `main.go` (`/api/routes...`,
    `/api/lb/...`, listed in the design's Surfaces). 11 MCP tools in
    `tools.go`. CLI `docktrine routes` (`cmd/cli/commands/routes.go`). UI
    `Routes.svelte` (`#/routes`: status, Test a URL, table, add/edit drawer
    with Check = dry run, history with Changes diff, Revert, Resume) and
    `Migrate.svelte` (`#/routes/migrate`: NPM behind, import, per-hostname
    Move/Back, send deploys to lb). Guide `docs/routes.md` with the two
    playbooks; `docs/mcp.md` and `docs/cli.md` updated.
  - **Real test:** by hand, everything on one Docker network: the real
    server binary as root in a container, the real `docktrine-lb` image it
    deployed, Pebble, two whoami backends and a real NPM 2.12.3 seeded
    through its API (a host with an uploaded certificate, one HTTP-only,
    one with advanced config). CLI: import preview and `--apply`, custom
    route add (dry run, real), refused metadata backend, conflict with an
    imported route, `routes test`, move back to NPM. A deployer's session:
    list empty, create and `lb/status` 403, test says "a route you can't
    see". Playwright: Routes page, Test a URL, Start the migration (the
    container started), Move nas (dialog names the certificate), add a
    route with basic auth (401 without login, 200 with), a refused
    backend's error, Changes diff, Revert, Resume, cut-over, phone width.
    curl through the load balancer: fall-through keeps NPM's certificate,
    moved host gets Pebble's and a 308 on HTTP, back to NPM gets NPM's
    again. MCP over JSON-RPC: tools listed, dry runs, wrong `confirm`
    refused. Audit entries carry before/after without hashes.
  - **Decisions (design updated):** `routes.manage` and `network.route`
    are global-only (a per-hostname scope is left for later);
    `network.route` is in the catalog but nothing checks it until phase 2.
    Generated routes are listed to whoever can view their environment;
    everything else, and all of `/api/lb`, needs `routes.manage`. Import
    flags access lists (NPM doesn't give out passwords) and HTTPS
    upstreams (no backend TLS option), and makes no generated routes:
    app hostnames move through `MoveHostname`. An NPM host without a
    certificate imports as `tls: none`; HSTS and WebSockets follow NPM.
    Imported routes aren't loaded (they're off), so the import makes no
    config version. Basic auth takes `password` on the way in
    (`BasicAuthUser.Password`, hashed and cleared on save; a user sent
    without one keeps its hash); hashes never leave the API. `delete_route`
    passes `confirm` to `DELETE /api/routes/:id?confirm=<name>`. Settings
    changes push cause `settings`. Revert in the UI pins (as the CLI);
    Resume is in the UI and API too.
  - **Not done, for later steps:** the skill isn't on main (it's on the
    local branch `feature/claude-skill`, no PR): the playbooks live in
    `docs/routes.md` for it to embed. No CLI for the settings
    (`PATCH /api/lb/settings`, the Migrate screen); no UI for clearing
    NPM's addresses once it's gone (step 8/9). The app's Domains section
    doesn't link to its routes yet. No traffic or certificate column on
    the Routes page (step 7 adds certificates). The e2e didn't deploy an
    app, so the "app" import status and its Move were tested by unit
    tests only (and step 5's integration test).
  - **Traps:** `.sr-only` cells are absolutely positioned and escape an
    `overflow-x-auto` wrapper, widening the page on phones: give the
    wrapper `relative` (the Containers page has the same problem). NPM
    2.12 won't start without a volume on `/etc/letsencrypt`; its first
    admin is `admin@example.com` / `changeme`; certificate upload is
    `POST /api/nginx/certificates` (`provider: other`) then
    `/certificates/<id>/upload`. Files for containers go under `dist/`,
    not the scratchpad (the Docker daemon can't see it). Caddy answers the
    first request after a move before its certificate is ready with a
    failed handshake; a second later it's fine.
- [x] **7. Certificates and alerts.** Default certificate, DNS-01 with the
  token as a secret, the staging CA, expiry warnings, the alerts table and
  dashboard panel. Design: [Certificates](load-balancer.md#certificates),
  [Alerts](load-balancer.md#alerts).

  Notes (step 7):
  - **What's there:** `internal/lb/certs.go` (`ParseCertificate`,
    `Fill`/`Redact` and the secret placeholders, `ValidateDNSToken`,
    `DefaultName`, `ServedCertificate` with `Expiring`, `Describe`,
    `ServedHostnames`). `Render` writes placeholders for keys and the DNS
    token, skips certificates for hostnames a default covers, and
    automates `Settings.DNSWildcards` (new column `dns_wildcards`, added
    by `migrate()` too). DB: `internal/database/lb_certs.go`
    (certificates with encrypted keys, `OpenAlert`, `ResolveAlerts`,
    `ListAlerts`), `LBDNSToken`/`SetLBDNSToken`, `DNSTokenSet` in
    `GetLBSettings`. Gateway: `SetDecrypt(box.Decrypt)` in `main.go`;
    configs are filled at load and redacted before they're stored;
    `health.go` raises `lb-instance`, `lb-routes-pending`, `cert-expiry`,
    `cert-missing` after each reconcile and checks certificates every 10
    minutes (`CheckCertificates`, `Served`). API: `/api/lb/certificates`
    (GET `?check=true`, POST, DELETE), more fields on `PATCH
    /api/lb/settings`, `/api/alerts`. `deploy.SaveRoute` now runs
    `ValidateTLS`. CLI `docktrine alerts`, `docktrine routes certs
    [add|rm]`. MCP `list_alerts`, `list_certificates`. UI: certificate
    column, Certificates section (upload drawer, CA, default, DNS
    provider/token/wildcards) on Routes; Alerts panel on the dashboard.
    Docs: `docs/routes.md#certificates`, `cli.md`, `mcp.md`.
  - **Real tests:** `TestCertificatesAgainstDocker` in
    `lb/test-gateway.sh` (so in CI's `lb` job): real image and Pebble, an
    uploaded default wildcard serving covered hostnames and no-SNI
    connections, Pebble for the rest, a pinned certificate with 10 days
    left opening `cert-expiry` that resolves when the route goes, a DNS-01
    config with a token Caddy accepts, history without secrets, in sync.
    `lb/test-render.sh` still passes. By hand: the real Docktrine image
    (`docker build`) with its docktrine-lb, Pebble and whoami on one
    network: CLI uploads (mismatched key refused), settings PATCH (bad
    token refused), `routes certs --check`, `alerts`, curl and `openssl
    s_client -noservername` through Caddy, MCP calls, every history
    version over the API checked for keys and the token. Playwright:
    dashboard panel, certificate column and colours, upload drawer (paste
    and file), CA/DNS settings and write-only token, TLS options in the
    route form, phone width.
  - **Decisions (design updated):** secrets as placeholders in rendered
    configs and the history, filled at load. `dns_wildcards` is new: the
    DNS-01 default certificate. Covered hostnames go in
    `skip_certificates`. `default_sni` is the certificate's own name
    (certmagic matches it exactly). Expiry is read by a TLS handshake to
    `DOCKTRINE_LB_TLS_ADDRESS` (default `host.docker.internal:443`); the
    14 days are for uploaded certificates, ACME ones warn at
    min(14 days, life/6). `cert-missing` is an alert kind the design
    didn't list. Removing the DNS provider removes its token. Alerts of the
    load balancer need `routes.manage`; the dashboard panel shows only
    while one is open.
  - **Not done, for later steps:** the Migrate screen doesn't do "staging
    first, then the real one" per hostname (only the global CA switch).
    No notifications (open question). No on-demand TLS. Step 8: the
    gateway's firewall must let the docktrine container reach
    `host-gateway:443` for the certificate check (or set
    `DOCKTRINE_LB_TLS_ADDRESS`); fresh installs could set `acme_email`
    from `DOCKTRINE_LETSENCRYPT_EMAIL` (nothing copies it yet). Step 9:
    upload NPM's custom certificates again before moving their hostnames
    (`routes certs add`), and expect `cert-missing` if a hostname's DNS
    doesn't reach the gateway.
  - **Traps:** certmagic looks `default_sni` up by exact name, so
    `default.example.com` doesn't find `*.example.com`. Pebble issues
    6-day certificates, which a flat 14-day rule flags forever. The
    gateway test binary runs in busybox without the repo, so make test
    certificates in Go (`shortCert`), not from `testdata`. The UI shows
    its toast before `load()` finishes: in Playwright, wait for network
    idle before touching a form the reload resets. On an empty install
    `#/` is Apps; the dashboard is `#/dashboard`. To log in to the UI on a
    fresh test server: `POST /api/users` with the API key, then `POST
    /api/users/1/reset` and `/api/auth/invite/<token>` with a password.
- [x] **8. Installer and benchmark.** Fresh installs without NPM, upgrades
  that change nothing until the migration starts, firewall rules, and the
  benchmark against NPM with its results in the docs. Design:
  [Installs and upgrades](load-balancer.md#installs-and-upgrades),
  [Performance targets](load-balancer.md#performance-targets).

  Notes (step 8):
  - **What's there:** `scripts/install-server.sh`: new installs mount
    `/var/run/docker.sock` and the `docktrine-lb-admin` volume, write
    `DOCKTRINE_ROUTER=lb` when nothing holds 80/443 (`port_holder`: ss, then
    `/proc/net/tcp`, then `docker ps` ports) and open TCP 80/443 + UDP 443
    in ufw or firewalld when one is on, then wait for `docktrine-lb`.
    Options: `--with-npm` (the old NPM flow; `--npm-url`/`--npm-email`
    imply it), `--no-lb`, `--no-firewall`; `--no-npm` is the default now.
    `--letsencrypt-email` is checked and asked for with the load balancer.
    Upgrades leave `docker-compose.yml` alone and print a hint when it has
    no socket mount. Go: `lbSettingsFromEnv` + `SeedLBSettings` (env read
    only while no settings row exists), `DOCKTRINE_LOCAL_NODE=false`
    removes the `local` node even with the socket mounted,
    `Manager.CanRun` makes `PATCH /api/lb/settings` answer 409 when
    turning the load balancer on (or starting the migration) without the
    mounts. Docs: `deploy/README.md#load-balancer`, the example compose
    file, `docs/server.md` (new env), `docs/lb-benchmark.md`. Benchmark:
    `lb/bench/bench.sh` + `lb/bench` (Go: `apply`, `live`, `npm`).
  - **Real tests:** a systemd Ubuntu 24.04 container with Docker 29 and ufw
    on (recipe in memory: privileged, nested `/var/lib/docker` and
    `/var/lib/containerd` volumes), images built from this branch as
    `v0.2.99` and `docker load`ed in. Fresh install: Caddy on host 80/443,
    ufw rules v4+v6, router `lb` and ACME email seeded, no `local` node,
    Docktrine's hostname served through Caddy (308 to HTTPS). Port 80 held
    by a container: router left empty, warning names `docker-proxy`; then
    freed and turned on through the API: `docktrine-lb` starts. Upgrade:
    main's installer and image (`v0.2.98`, `--no-npm`), then `--upgrade
    v0.2.99`: only `DOCKTRINE_IMAGE` changed, router `npm`, no container;
    PATCH router lb → 409 naming the missing mounts; mounts added → starts.
    Benchmark: full run on this laptop, numbers in `docs/lb-benchmark.md`.
  - **Decisions (design updated):** `DOCKTRINE_ROUTER` is a first-start
    seed, not a live setting. Every new install gets the socket, even when
    80/443 are busy, so turning the load balancer on later needs no compose
    edit. Benchmark results: all targets met but two. Handshakes per core
    are ~83% of NPM's because Caddy offers X25519MLKEM768; X25519 only gives
    106%. I kept the post-quantum default (the user may want to decide).
    About 0.15% of requests failed during config loads: they were on idle
    kept-alive connections that Caddy closes as the old config stops.
  - **For step 9:** the runbook's prd1-tor upgrade changes nothing by
    itself: add the two mounts (and `DOCKTRINE_LOCAL_NODE=false`) to its
    compose file first, or the Migrate screen gets the 409. Its firewall
    needs UDP 443 only if HTTP/3 is turned on (`http3` is off by default).
    NPM opens a new backend connection per request, which is worth knowing
    when comparing before and after.
  - **Traps:** Let's Encrypt refuses `example.com` contact emails
    (`invalidContact`), and a refused email blocks every certificate, so
    don't test with one. `dist/lb-bench` was a stale binary from a test
    build; results go to `dist/lb-bench-results`. Runs right after one
    another starve NPM of local ports (974 req/s instead of 3,191), so the
    script waits for TIME_WAIT to clear. Memory must be measured before the
    10,000-route loads, or Caddy keeps those certificates cached (884 MiB).
    oha only publishes `:latest`, so it's pinned by digest. The M1 Max's
    CPUs 0-1 are efficiency cores; the default pinning avoids them.
- [x] **9. Migration runbook for prd1-tor.** Write the step-by-step runbook
  for moving the real gateway over: the test app's hostname first, then the
  rest one at a time, with checks and a way back for each. Docs only: **don't
  touch prd1-tor**. The migration itself runs later, in a normal session
  with the user there.

  Notes (step 9):
  - **What's there:** [lb-migration-prd1-tor.md](lb-migration-prd1-tor.md):
    rules for the session, a read-only survey, then phases 1-8 (upgrade,
    mounts, NPM behind the load balancer, import, `notes` first, the rest
    one at a time, router `lb`, NPM goes), each with commands, a check and
    a way back, plus "Afterwards" (HTTP/3, ingress reinstall, DNS-01
    default) and the rehearsal's real output. Everything runs on the
    gateway against `127.0.0.1:3000`, so it keeps working whatever happens
    to 80/443.
  - **Real test:** every phase rehearsed in a systemd Ubuntu container as
    the gateway (recipe in memory), NPM 2.12.3 on 80/443 from its own
    compose file, Docktrine installed `--with-npm` then stripped of the
    mounts, `notes/dev` on the `local` node, two whoami hosts, Pebble as
    the CA. Phase 3's outage: 3.8 s with the image pulled. Both ways back
    (phase 8's, then the global one from a fully moved state) put NPM's
    certificates back on every hostname, and `docktrine-lb` stayed stopped.
    Phase 1 (upgrade) not repeated: step 8 tested it.
  - **Found (design updated, not fixed):** NPM forwards to containers by
    name; the load balancer is on the host's network, so an imported route
    to `gitea:3000` answers **502** after the move, and neither the import
    preview nor the dry run warns. The runbook checks every destination
    with `getent hosts` in the survey and changes such backends by hand.
    Fix for a later step: flag them in the import, and resolve container
    names on the gateway's Docker to something durable (a container IP
    changes on recreate). Also: for ~5 s after a move, new handshakes to
    that hostname fail until Caddy has the certificate (gymstrack goes
    last, at a quiet hour).
  - **For the migration session:** the user tags a release first (none has
    the load balancer yet). The survey answers what this runbook can't
    know without touching prd1-tor: where NPM's compose file is, whether
    prd1-tor is a node (`DOCKTRINE_LOCAL_NODE`), which destinations are
    container names, which hosts have access lists or uploaded
    certificates. After a global way back, moved hostnames stay marked as
    moved in Docktrine: move them to `npm` before starting again.
  - **Traps:** copy the compose file *before* editing it (the first draft
    didn't, in both places). `https://127.0.0.1/` sends no SNI and is
    refused once NPM is gone; check the 404 page with `--resolve`.
    `PUT /api/nodes/<name>` (not PATCH) sets `ingress_host`; without it a
    deploy only warns and NPM gets no proxy host. A Docktrine with no
    `DOCKTRINE_NPM_CERTIFICATE_ID` asks NPM for a Let's Encrypt
    certificate per host, which fails offline with a 500.
