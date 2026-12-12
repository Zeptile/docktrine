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
- [ ] **3. Instance management.** Deploying `docktrine-lb` on the gateway,
  the reconcile loop, config history, revert and pause, safe mode, the local
  admin socket for the CLI, `docktrine lb status`, and integration tests
  against the real image with Pebble. Design:
  [Configuration](load-balancer.md#configuration-push-with-a-reconcile-loop),
  [Config history and rollback](load-balancer.md#config-history-and-rollback),
  [Emergency access](load-balancer.md#emergency-access),
  [Testing](load-balancer.md#testing).
- [ ] **4. Generated and system routes.** Deploys write routes when the
  router setting is `lb`, with the pending behaviour. A `Router` interface
  with NPM and LB implementations replaces the direct NPM calls in
  `internal/deploy`. Traefik switches to trusted forwarded headers. Design:
  [Deploys and the load balancer](load-balancer.md#deploys-and-the-load-balancer),
  [Visitors' addresses](load-balancer.md#visitors-addresses).
- [ ] **5. Side by side.** The SNI fall-through to NPM, hostnames with no
  route, and the migration switch per hostname. Design:
  [Side by side with NPM](load-balancer.md#side-by-side-with-npm),
  [Hostnames with no route](load-balancer.md#hostnames-with-no-route).
- [ ] **6. Custom routes and import.** The `routes.manage` and
  `network.route` permissions, API, CLI, MCP tools with `dry_run`, the
  skill's migration and 502 playbooks, then the Routes and Migrate screens in
  the UI. Design: [Importing from NPM](load-balancer.md#importing-from-npm),
  [Surfaces](load-balancer.md#surfaces),
  [MCP server and Claude skill](load-balancer.md#mcp-server-and-claude-skill).
- [ ] **7. Certificates and alerts.** Default certificate, DNS-01 with the
  token as a secret, the staging CA, expiry warnings, the alerts table and
  dashboard panel. Design: [Certificates](load-balancer.md#certificates),
  [Alerts](load-balancer.md#alerts).
- [ ] **8. Installer and benchmark.** Fresh installs without NPM, upgrades
  that change nothing until the migration starts, firewall rules, and the
  benchmark against NPM with its results in the docs. Design:
  [Installs and upgrades](load-balancer.md#installs-and-upgrades),
  [Performance targets](load-balancer.md#performance-targets).
- [ ] **9. Migration runbook for prd1-tor.** Write the step-by-step runbook
  for moving the real gateway over: the test app's hostname first, then the
  rest one at a time, with checks and a way back for each. Docs only: **don't
  touch prd1-tor**. The migration itself runs later, in a normal session
  with the user there.
