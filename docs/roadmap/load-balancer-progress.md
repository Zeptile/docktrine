# Load balancer: phase 1 progress

The steps of [Building phase 1](load-balancer.md#building-phase-1), one pull
request each, in order. Each step is done by one session, which ticks its box
in its own pull request and leaves short handoff notes under it for the next
session: what changed, decisions it made, and traps it hit.

The design is in [load-balancer.md](load-balancer.md). Read the sections a
step links to, not the whole document. If a step finds the design is wrong
or incomplete, it updates the design in the same pull request and says so in
its notes.

- [ ] **1. The image.** An `lb/` directory with an xcaddy build of Caddy,
  caddy-l4 and the Cloudflare DNS provider, published as
  `ghcr.io/zeptile/docktrine-lb`. Pinned versions, a version that follows
  Docktrine's, a release workflow next to the main image's, and a smoke test:
  admin API on a Unix socket only, one HTTP and one layer-4 route loaded and
  served, and the config resumed after a restart. Design:
  [Engine: Caddy](load-balancer.md#engine-caddy),
  [Where the admin API listens](load-balancer.md#where-the-admin-api-listens),
  [The gateway container](load-balancer.md#the-gateway-container).
- [ ] **2. Model, validation and renderer.** The `lb_*` tables and `alerts`,
  an `internal/lb` package with route validation, precedence, the backend
  deny list, `Render()` tested with golden files, and an admin client over
  the Unix socket. Design: [Data model](load-balancer.md#data-model),
  [Validation and precedence](load-balancer.md#validation-and-precedence),
  [Who can route where](load-balancer.md#who-can-route-where),
  [Rendering](load-balancer.md#rendering),
  [Defaults for every HTTP route](load-balancer.md#defaults-for-every-http-route).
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
