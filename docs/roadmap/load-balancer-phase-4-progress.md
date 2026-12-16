<!-- claude-steps: milestone=lb phase=4-replicas-failover -->
# Load balancer: phase 4 progress (replicas and failover)

Phase 4 of the [load balancer](load-balancer.md#phases): environments that
run replicas on more than one node, health checks, retries, weights, load
balancing policies and sticky sessions, draining during deploys, replacing
lost replicas, intermittent nodes, and dynamic upstreams fed by Docktrine.
A node that dies or goes to sleep then takes its replicas out of the pool
instead of taking the app down.

Today an environment has one `server`, and only custom routes have several
backends (round robin with weights, no health checks: see
[Backends](load-balancer.md#backends)). The design is one table and a few
lists ([Replicas and failover](load-balancer.md#replicas-and-failover-phase-4)), and
two of its open questions (multi-node environments in this milestone, and
scheduling) are still open. Step 1 settles them and writes the design, with
a build order.

One pull request per step, in order. Each step is done by one session, which
ticks its box in its own pull request and leaves short handoff notes under it
for the next session: what changed, decisions it made, and traps it hit.

Branches: steps merge into `phase/4-replicas-failover`, which merges into
`milestone/lb`, which merges into `main`. `claude-steps` creates the step
branches and merges each step's pull request once CI passes; the phase's
pull request into the milestone is the user's to merge.

Rules for every step:

- Read the design sections a step links to, not the whole document. If a
  step finds the design wrong or incomplete, it updates the design in the
  same pull request and says so in its notes.
- **Nothing changes for an environment with one replica, or for a route
  with one backend.** Existing environments keep their node, their
  containers and their rendered config (the golden files for today's
  routes don't change), and `docktrine.yaml` files without the new keys
  mean what they meant before.
- Every step ships its surfaces for an assistant too (MCP tools with
  `dry_run`, and the playbook text the skill embeds), with the same
  permissions as a person.
- Local testing only: the gateway and several nodes as systemd containers
  or `docker:dind` (the recipes in memory and in phase 2's and phase 3's
  notes), never prd1-tor. Kill, stop and freeze nodes to test failover. The
  laptop is arm64 with no QEMU.

Out of this phase: several load balancer instances and failover of the
public IP (phase 5), Docktrine HA, replicas of anything with a volume
(milestone 2's replicated databases, or shared storage), and phase 2's
leftovers (the gateway's key rotation and re-pushing node configs).

- [x] **1. Design and build order.** Expand
  [Replicas and failover](load-balancer.md#replicas-and-failover-phase-4) the way
  phase 2's and phase 3's sections are written, and add a "Building phase
  4" order. If it differs from the steps below, change this checklist in
  the same pull request. Docs only. Settle the open questions on
  multi-node environments and scheduling, and decide and write down:
  - **Data model:** replicas as rows of their own (environment, node,
    container or compose project, state), what becomes of the
    environment's `server`, and the migration that turns every existing
    environment into one replica on its node without touching it. The
    API's `server` field keeps working for one-replica environments.
  - **`docktrine.yaml`:** how an environment asks for replicas (a count,
    a list of nodes, labels, or a mix), how that sits next to `node:`, and
    which compose services are replicated in a stack (all, or those named).
    Refuse replicas for anything with a volume, and say why.
  - **Scheduling:** how nodes are picked (spread first, free resources,
    labels, pins), what happens when there aren't enough nodes, and where
    intermittent nodes fit (extra capacity only, never the last replica,
    a lower weight).
  - **Health checks:** active checks (path, interval, thresholds; from the
    manifest's `healthcheck` or a new key) and passive checks, retries
    only for idempotent requests or connections that never got through,
    and what caddy-l4 can do for TCP and UDP backends.
  - **Policies:** load balancing policies, weights, sticky sessions (by
    cookie or client IP) and circuit breaking, per route and per app, with
    defaults.
  - **Dynamic upstreams:** a Caddy module in our build that gets each
    route's backends from Docktrine, or admin API patches of the
    upstreams, so replicas join and leave without a reload. What the
    gateway does with its last list when Docktrine is down, and how this
    meets config history and revert.
  - **Deploys:** rolling across nodes, one replica at a time, drained
    before it stops; the health gate between replicas; what a failed
    replica does to the deploy; rollbacks; previews (one replica).
  - **Losing a node:** how Docktrine tells a dead node from a sleeping
    intermittent one (WireGuard handshakes, the agent, Docker), the grace
    period before replacing replicas, not flapping, and scaling back when
    the node returns.
  - **Surfaces:** API, CLI (`docktrine scale`, replicas in `status`), MCP
    tools, the environment and Routes screens (replicas per node and their
    health), `routes test` against each backend, permissions, alerts
    (replica down, not enough nodes, replacement failed).
  - **Testing:** an HTTP app with three replicas on three nodes; kill one
    node, freeze another, deploy during traffic, and count failed requests
    from a client outside the gateway's Docker.

  Notes (step 1):
  - Docs only: [Replicas and failover](load-balancer.md#replicas-and-failover-phase-4)
    rewritten, [Building phase 4](load-balancer.md#building-phase-4) added,
    the multi-node and scheduling open questions settled. Steps 2-4 above
    reworded to match; the order is unchanged.
  - Read in the pinned sources (`~/go/pkg/mod`, Caddy v2.11.9, caddy-l4
    v0.1.3), not tried in the image: **Caddy runs no active health checks
    for dynamic upstreams** and drops their passive state, so our module
    checks health itself. caddy-l4's checks are a TCP dial (useless for
    UDP, hence `health_port`), and it has no dynamic upstreams, so TCP/UDP
    backend changes stay config loads. Step 4 should confirm both against
    the built image first.
  - **Every config load closes WebSockets on every HTTP route** today (no
    `stream_close_delay`). That's why replica changes go through the
    module's admin endpoints, not admin API patches (which are loads too).
    Not fixed here: it would change every golden file. Added to the open
    questions.
  - Decisions worth knowing: one replica per node; compose stacks
    replicated whole; `replicas > 1` needs a `healthcheck` path (Traefik's
    404 hides a missing replica) and WireGuard on every node; image apps
    don't drain (Traefik's on-node switch already has no gap), compose
    stacks do; a failed replica rolls the whole deploy back; config revert
    never restores backend lists; `environments.server` stays as the
    lowest running ordinal; node ports move onto the replica row.
  - Intermittent weights on dynamic routes are "by sampling" in the module
    (a backend joins a request's candidates with probability w/max).
    Untested idea: step 4 may swap it for a selection policy of our own
    and update the design.
  - Freezing a systemd-container node for tests: `machinectl` has no
    freeze; `systemctl freeze systemd-nspawn@<name>` should do (step 6).

- [x] **2. Model, migration and manifest.** Replica rows, the migration of
  existing environments (checked on a copy of a real database's schema),
  `docktrine.yaml` validation for the new keys (with every refusal),
  node labels, and the API's environment output with its replicas. Nothing deploys a second replica yet; every
  existing test passes unchanged.

  Notes (step 2):
  - **Model:** `internal/database/replicas.go` (table, `ListReplicas`,
    `WithReplicas` in one query). `environments` gained `replicas`
    (default 1), `placement`, `candidates` (both unused yet); `servers`
    gained `labels` (`{}`). The migration is one `INSERT … SELECT … WHERE
    NOT EXISTS` at the end of `migrate()`, every start. Also
    `UNIQUE(environment_id, ordinal)` next to the design's unique server.
  - **Keeping replica 1 in step:** `UpsertEnvironment` creates the row
    (state `pending`) in its transaction, and moves it with the
    environment while it has one replica; `SetCurrentDeployment` sets the
    replica on `environments.server` to `running` with the deployment.
    Step 5 has to replace both when deploys write replica rows themselves.
    A failed first deploy leaves the row `pending`.
  - **Manifest:** `internal/manifest/replicas.go`. Keys: `replicas`,
    `nodes`, `placement`, `health`, `drain`, `http.balance`/`sticky`/
    `retries`. `node` is optional when `nodes` or `replicas > 1` gives
    placement. The Spec carries `nodes` with `node` = `nodes[0]` (design
    updated). Refusals run in `Manifest.Validate`, in `Resolve` for the
    compose file (so the CLI refuses before building), and in
    `Spec.Validate` on the server. Previews: `Resolve` drops `replicas`,
    `nodes`, `placement` (no log line yet: step 5); a preview spec with
    them is refused.
  - **Design changed:** `healthcheck` is required with replicas only when
    the environment has `hostnames` (TCP/UDP-only apps need no path). The
    labels endpoint is `PUT /api/nodes/:name/labels` (`labels`, or
    `set`/`remove`, `?dry_run`), not `/servers/:id`.
  - **Nothing deploys a second replica:** `Deployer.start` refuses
    `Wanted() > 1` with a clear message. Step 5 removes that line.
  - **Surfaces:** `docktrine nodes label NODE [k=v] [k-] [--dry-run]`, a
    LABELS column in `nodes list`, MCP `label_node` (servers.manage, with
    `dry_run`), `list_nodes`/`get_environment` mention labels/replicas.
    The API's environment (`/apps`, `/apps/:app/:env`) has `replicas` and
    `replica_list`. No UI change in this step.
  - **One test changed:** `TestValidate` used `replicas: 2` as its example
    of an unknown key; it's now `replica: 2`.
  - **Tested:** unit tests for every refusal, compose volume kinds, the
    migration on a pre-replica schema (run twice), new/moved/destroyed
    environments, labels. Then a built API on a copy of the local dev
    database (an older release's schema, no `lb_settings`): the n8n
    environment got replica 1 `running` on `local` with deployment 5, its
    container untouched (same ID and start time); a restart added nothing.
    Through the CLI: labels set/removed/refused, a new image app deployed
    (row `pending` → `running`), `nodes: [local, omarchy]` refused by the
    server, a volumes manifest refused, destroy removed the row.
  - **For later steps:** WireGuard-membership refusal and node existence
    for pins belong to the scheduler (step 5). Stacks from Git (`source`)
    can't be checked for volumes until fetched; step 5 should check the
    fetched compose before pulling. Adopted environments with replicas
    (their project name on other nodes) aren't considered yet. The CLI's
    `nodePlatform(env.Node)` gets an empty node when nothing is pinned.
  - **Trap:** `$!` after `cd dir && cmd &` is the subshell's PID, not the
    API's; kill the API by its own PID (`ss -ltnp`) or start it without
    `cd … &&`.

- [x] **3. Health checks, retries and policies.** Rendering for routes with
  several backends: active and passive health checks, retries, load
  balancing policies, weights, sticky sessions and circuit breaking
  (passive checks and `max_requests`), with static upstreams, for HTTP and
  (where caddy-l4 allows) TCP and UDP, with golden files. Custom
  routes get them first, through the API, CLI, MCP and the Routes screen.
  An integration test with the real `docktrine-lb` image stops one of
  three backends and checks that no request fails after the checks catch
  it. Driven with Playwright.

  Notes (step 3):
  - **Model:** `lb.Options` gained `health` (`path`, `port`, `interval`,
    `timeout`, `fall`, `rise`, `status`), `balance`, `sticky`, `retries`
    (`methods`, `duration`), `max_requests`, `close_if_unhealthy`. Types,
    validation and rendering are in `internal/lb/policy.go`;
    `Options.Balancing()` says whether a route asks for any of them.
  - **Opt-in (design updated):** only a route with one of those options
    gets passive checks and retries. A custom route that already has
    several backends and none of them renders as before, so every old
    golden file is byte for byte the same. New golden:
    `testdata/policies.golden.json`.
  - **UDP can't be health checked by caddy-l4 at all (design updated):**
    its active check dials with the upstream's network, so `udp/host` +
    `port` is a UDP dial that always succeeds. Custom UDP routes refuse
    `health` and `retries`; they take `balance` and `sticky: client_ip`.
    Apps' `health_port` (step 5) needs Docktrine or the step 4 module to
    dial it over TCP and drop the replica by a config load.
  - **Sticky cookie secret is one per install (design updated)**, not per
    route: `{docktrine.secret.sticky}` filled from
    `box.Fingerprint("lb sticky cookies")` (`Manager.SetStickyKey`), and
    redacted back before configs are stored. Without the key, Fill fails
    (as for a missing certificate key).
  - **Weights** work only with `round_robin` (Caddy's and caddy-l4's
    other policies ignore them) and not with `sticky: client_ip`: both
    refused. The CLI and the form take `host:port=3`.
  - **Surfaces:** CLI `routes add --health PATH|tcp --health-port
    --balance --sticky --retry-methods --max-requests`, weights in `TO`,
    a `Balancing:` line in plans. MCP `set_route` describes every option.
    Routes screen: a "Health checks and balancing" block per kind, a
    policy line under "Sends to". Docs: a `docs/routes.md` section, an
    assistant playbook, and `docs/cli.md`.
  - **Tested:** unit tests for every refusal; `lb/test-render.sh` (real
    `docktrine-lb` image, built on arm64) loads every policy, then
    `TestAgainstCaddyFailover`: 3 whoami backends behind an HTTP route
    (`health.path /health`) and a TCP route (`health {}`), 4 clients each
    with new connections, app2 killed through Docker's socket, then
    started. HTTP: 1145 requests while the checks caught it, 0 failed;
    1191 after, 0 failed or reached app2. TCP: 1256 / 0 and 1164 / 0.
    app2 back in both pools. The sticky cookie kept 10 requests on one
    backend. CLI against a throwaway API; Playwright on the Routes screen
    (22 checks: table, add, edit, both weight refusals in the form, clear
    checks, TCP dial port, UDP explains, 390 px).
  - **Trap:** a backend that failed passive checks stays out until its
    failures are 30 s (`fail_duration`) old, even after passing `rise`
    active checks: the first run's "app2 is back" check failed for that.
    Step 4's module does its own checks; decide there whether passive
    failures should expire on a passing active check.
  - **For later steps:** generated routes don't take the manifest's
    `http.balance`/`sticky`/`retries` or `health` yet (the manifest
    validates them; `internal/deploy/approutes.go` should map them into
    `lb.Options` in step 5). The Routes screen's health dot per backend
    needs health read back (step 4): Caddy's `/reverse_proxy/upstreams`
    has no active-check state for static upstreams. `routes test` doesn't
    list backends' health yet. Retries can't be turned off (`duration: 0`
    means the 5 s default). The local `docktrine` Docker network belongs
    to the user's n8n container; leave it.

- [x] **4. Dynamic upstreams.** The `docktrine` Caddy module (upstream
  source with its own health checks, draining, admin endpoints, a state
  file): backends change without a config load, and the gateway keeps
  routing with its last list while Docktrine is down. Tested by adding and
  removing backends under load with open WebSockets and TCP connections on
  other routes, and by stopping Docktrine while a backend dies.

  Notes (step 4):
  - **Module:** `lb/docktrine/` (its own Go module, `--with
    …/lb/docktrine=/build/docktrine` in the Dockerfile). `pool.go` (lists,
    health, state file), `check.go` (HTTP GET or TCP dial checks, fall/rise,
    one goroutine per route), `module.go` (upstream source, admin
    endpoints, in-flight counts read from Caddy's own
    `/reverse_proxy/upstreams` handler in process). Smoke test checks both
    modules are compiled in. **No `go.sum`:** `go mod tidy` is off limits
    and xcaddy resolves deps itself; unit tests run with `GOFLAGS=-mod=mod`
    (CI's `lb` job does; `go.sum` is gitignored there). The main module's
    `go test ./...` doesn't see it.
  - **Docktrine side:** `Route.Dynamic` (not stored; render-time) makes an
    HTTP route render `dynamic_upstreams` with passive checks and retries
    but no backends, weights or active checks (`testdata/dynamic.golden.json`;
    every other golden file unchanged). `lb.UpstreamListFor`/`DynamicLists`
    build the lists with Docktrine's hash; `AdminClient.Upstreams`/
    `PutUpstreams`/`DeleteUpstreams`. `gateway/upstreams.go`: every
    `Reconcile` ends with `syncUpstreams` (puts lists whose hash differs,
    deletes stale ones, even when pinned or the config was refused; a 404
    from an old image with nothing to set is fine). `Status.upstreams` and
    `Manager.Upstreams()` carry what the module last reported.
  - **For step 5:** nothing sets `Dynamic` yet. Use `Manager.SetRoutes`
    (runs on the listed routes before render and sync: mark generated
    routes of environments with `replicas > 1` Dynamic and fill backends
    from replica rows) and `Manager.SetDraining` (addresses draining), then
    `Push`. A list change doesn't change the config hash, so no load, no
    version. Copy `Manager.Upstreams()` health into `replicas.health`. Log
    list changes in the deployment log/audit (only the server log has them
    now). The manifest's `http.*`/`health` → `lb.Options` mapping is still
    open (step 3's note).
  - **Design changed:** weights are applied by **repetition**, not
    sampling (sampling + round robin gave ~5:1 for 3:1): smooth WRR order,
    GCD-reduced, capped at 64 entries; sticky routes get `all_backends`.
    No healthy backend → fail open (not draining, then all). New backends
    start healthy and are checked at once. Caddy 2.11.9 *does* keep passive
    state for dynamic hosts (step 1 said it drops it), so step 3's
    30 s `fail_duration` trap applies to dynamic routes too; the module's
    active checks don't reset it. caddy-l4 has no upstream sources
    (confirmed), so TCP/UDP replica changes stay loads.
  - **Tested:** module unit tests (repeat order, fail open, health kept
    across puts, fall/rise, probes, admin PUT/GET/DELETE, state file) with
    `-race`; `gateway` sync test with a fake module (6 cases, loads stay at
    1 while lists change). Real image (arm64, `lb/test-render.sh`,
    `TestAgainstCaddyDynamic`), 4 clients, new connection per request:
    app2 added 1216/0 failed, app3 added 1209/0, app1 draining 1218/0 (none
    reached app1), app1 removed 1215/0, app2 weight 3 → 916:306; config
    hash unchanged, WebSocket and TCP connection on other routes still
    echo. No pushes from then on: app2 killed, 1113 requests while checks
    caught it and 1898 after, 0 failed. Gateway restarted: back in 342 ms
    with the last list from the state file (same hash), 3137 requests
    after, 0 failed, app2 unhealthy (36 of 40 requests sent during the
    restart itself failed, as expected). Step 3's tests, `smoke-test.sh`
    and `test-gateway.sh` pass on the new image.
  - **Traps:** a gateway restart cuts in-flight requests, and clients sit
    in them until their timeout: measure after that, not just after the
    admin socket is back. `-test.run TestAgainstCaddy` matches the new test
    too, and it restarts the lb container before the others run (they
    don't mind). The module's goroutines and state are per process
    (package-level), so they survive config loads but tests in one process
    share them.

- [x] **5. Replicas across nodes.** The scheduler, deploys to several
  nodes, generated HTTP, TCP and UDP routes with every replica's WireGuard
  address, rolling deploys with draining and the health gate, rollbacks,
  `docktrine scale`, and replicas on the environment screen. A
  three-replica app on three systemd-container nodes, deployed during
  traffic with no failed idempotent requests.

  Notes (step 5):
  - **Where:** `internal/deploy/scheduler.go` (`schedule`),
    `internal/deploy/replicas.go` (`runReplicas`, `Scale`, and the gateway
    hooks `PrepareRoutes`, `DrainingBackends`, `RecordUpstreams`, wired in
    `cmd/api/main.go`). An environment with one replica still takes the old
    path in `Deployer.run`. The module's checks gained `host`
    (`lb/docktrine`), so the gateway needs this step's `docktrine-lb`.
  - **Design changed** (all in load-balancer.md): new replicas start first;
    image apps drain too; generated TCP routes have no passive checks; UDP
    replicas leave by a config load; load is counted from replica rows, not
    containers or memory; `POST /api/apps/:app/:env/scale`; `docktrine
    scale ENV N --app APP`; permissions on every replica's node.
  - **Decisions:** a replica on a stale or down node stays where it is, so
    a deploy fails at the pull until step 6 replaces it. A failed rollback
    gate is a warning, and the replica stays `running` for the checks to
    judge. After a Docktrine restart, `draining` and `stopping` rows go
    back to `running`; `pending` and `starting` ones wait for the next
    deploy. `docktrine.yaml` without `replicas:` scales back to one.
  - **Fixed on the way:** Configure in the UI dropped every key its form
    doesn't show (`replicas`, but also `http` and `routes`).
  - **Tested:** gateway from the installer and three nodes joined over
    WireGuard, as `docker:dind`; 4 clients on the laptop, a new connection
    per request. nginx with 3 replicas: rolling deploy 43,719 and 56,871
    requests, rollback 58,980, 3 to 1 32,917, a deploy failing on its
    second replica (all rolled back) 34,395: 0 failed. Compose: deploy
    61,479, failed deploy 29,984: 0 failed. TCP: 2 to 3, deploy and 3 to 2,
    48,517: 0 failed. UDP echo during a deploy: 567 of 567. **1 to 3 over
    HTTPS: 4 of 41,425 failed**, at the one config load (any load does
    that: see the open questions). Limited user, MCP dry run, CLI, restart
    mid-deploy, destroy on every node, Playwright.
  - **Not done, for later steps:** `environments.candidates` is saved but
    not read (step 6's replacements). `placement.intermittent: extra` is
    accepted, but no intermittent node gets a replica yet (step 6).
    Containers, logs, shell and `restart` only reach the environment's
    first node. TCP and UDP replicas' health stays `unknown`; apps have no
    `health_port`; `routes test` doesn't list backends' health. Compose
    stacks pull on each node in turn, and a `setup` command runs on every
    replica's node. List changes are in the server log only.
  - **Traps:** use `docker:dind`, not systemd containers (they took over
    the laptop's screen). The gateway's IP works as the WireGuard endpoint,
    and an uploaded self-signed certificate avoids ACME for `*.test`. New
    replica ordinals must skip rows about to stop (unique per environment).
    `go test` in `lb/docktrine` rewrites its `go.mod`: check it out after.
    The laptop's shell sets `DOCKTRINE_API_URL` to the real server, so
    give a test CLI its own URL and key on every call (one `status` here
    read the app list there by mistake; nothing was changed).

- [x] **6. Lost replicas and intermittent nodes.** Telling a node down from
  asleep, replacing its replicas on healthy nodes after the grace period,
  scaling back when it returns, intermittent nodes as extra capacity, and
  the alerts. Tested by killing a node, freezing an intermittent one, and
  a node that comes back with a new address (roaming).

  Notes (step 6):
  - **Where:** `internal/deploy/keeper.go` (a pass every 30 s:
    `watch` → `judge` → `plan` → `converge`), `keeper_alerts.go`, and
    `place` in `scheduler.go`, shared by deploys and the keeper: it returns
    `lost` (place taken), `waiting` (comes back with its node) and `short`.
    Rows gained `extra`; `lost_at` means the node is lost, state `lost`
    that it was replaced. Nothing runs without a replicated environment.
  - **Decisions** (all in load-balancer.md): `replace_after` is
    `DOCKTRINE_REPLACE_AFTER` (5m, at least 1m, `off`), not a setting in
    the database; deploys substitute a lost replica at once or go on short;
    one replica is never moved (it may keep data); `intermittent: extra`
    works with `replicas: 1` and then refuses what replicas do; pins on
    intermittent nodes are refused; extra replicas never fail a deploy;
    destroy is refused while a replica's node is away; nothing is judged
    while `network-hub` is open. `candidates` now holds every node the
    deployer may use, not only the ones up at the time.
  - **Fixed on the way:** apps with tcp or udp routes stayed stopped after
    their node rebooted (bound before `wg0` was up; phase 3's, one-replica
    apps too): the hub starts them as it did the ingress. A failed deploy
    wiped the environment's saved placement and candidates.
  - **Tested:** unit tests with a fake clock and nodes; then the gateway
    from the installer and four nodes over WireGuard as `docker:dind`
    (`desk` intermittent), 4 clients each for HTTP, TCP and UDP from the
    laptop, a new connection per request. `n2` killed for 9 minutes, with
    the default grace, a deploy while it was lost, and back at a new
    address: HTTP 4 of 460,157 failed (one instant, the UDP route's config
    load), TCP 6 of 635,612 (at the kill), UDP 32 of 91,277 (28 until it
    left the route, 4 at a route change). Lost after 2.5 minutes, replaced
    5 minutes later, tidied up 3.5 minutes after it started again. `n1`
    (pinned, the environments' own node) killed with a 1 minute grace: the
    same, 5 of 280,945 HTTP failed, at config loads. `desk` asleep: HTTP 1
    of 96,939, TCP 4 of 139,487, UDP 0 of 21,427; no alert, asleep or
    waking; back at a new address. Destroy refused while `n1` was lost.
    Playwright on the Replicas panel (up, lost, replaced at 390 px) and the
    dashboard's alerts. Not tried for real: a compose stack being replaced,
    and a replacement failing again and again (unit tests only).
  - **Not done, for later steps:** a node that hangs with a fresh handshake
    isn't replaced, and TCP checks (a dial) don't notice it. Apps have no
    `health_port`. `routes test` doesn't list backends' health. The OpenAPI
    files weren't regenerated (no `swag` here). `docktrine.yaml`'s replica
    keys, `placement.intermittent` included, aren't in `docs/manifest.md`
    (step 7). A UDP route's change is still a config load, which can cut
    requests of every HTTP route.
  - **Traps:** `docker pause` doesn't make a node sleep: WireGuard is in
    the kernel and keeps its handshake, so disconnect its network first.
    The laptop suspending ruins a drill: run it under `systemd-inhibit`,
    detached (`setsid nohup`). `wg.test` has to resolve in the Docktrine
    container too (a compose override with `extra_hosts`). Restarted dind
    nodes need `sshd` started by hand. `socat … fork` drops UDP packets by
    itself: use a small Python echo.

- [x] **7. Installs, docs and failover drills.** Upgrades change nothing for
  one-replica environments. `docs/routes.md`, the manifest docs, `docktrine
  init` and the skill's playbooks. A benchmark of requests per second and
  failed requests through a node failure and a rolling deploy, in
  [docs/lb-benchmark.md](../lb-benchmark.md). A read-only survey of which
  prd1-tor environments could take replicas (stateless, no volumes), and a
  runbook, rehearsed locally, for giving one of them a second replica.

  Notes (step 7):
  - **Docs:** `docs/manifest.md` "Replicas" (keys, what's refused and what
    Docktrine can't see), `docs/routes.md` "Apps with replicas" and the
    playbook, `docs/cli.md` (`nodes label` was missing),
    `docs/lb-benchmark.md` "Replicas", and the runbook
    [replicas-prd1-tor.md](replicas-prd1-tor.md). `docktrine init`'s `prod`
    example has `replicas: 2`, unless the compose file keeps data.
  - **The prd1-tor survey wasn't run:** the project's rules keep every
    session off prd1-tor, even to read. The runbook's phase 0 is the
    survey, with a command that works on any version and an empty table for
    the session with the user. Known without looking: `notes/dev` runs on
    prd1-tor itself, which can't hold a replica (it's the network's hub),
    and has its Postgres in the stack.
  - **Two fixes the rehearsal needed:** `scale --dry-run` passed while apps
    still go to NPM, which the real one refuses; and an environment moved
    from a node off the network to two on it couldn't go back (the
    scheduler now asks for the network only with more than one replica).
  - **Upgrade tested for real** (`milestone/lb` to this branch, installer,
    six environments): same containers, routes and config hash, no load.
  - **Benchmark:** `lb/bench/failover.sh up|run|down` (new, with `bench
    load`): rolling deploy, rollback, a node killed and back. 0 of 421,341,
    0 of 395,950 and (kept alive) 0 of 3,248,738 requests failed.
  - **Found, not built:** a container that stops on a node that's up costs
    a few 502s and 504s from the node's Traefik until the checks catch it;
    `retry_match` on the status could hide them for idempotent requests
    (design updated). An image's own `VOLUME` isn't refused with replicas.
    The replica alerts take 1 to 3 minutes, not one.
  - **Still open from earlier steps:** `health_port` for apps, backends'
    health in `routes test`, labels on the Nodes screen, `logs` from every
    replica, `docs/swagger.*` (no `swag` here), and the 0 to 4 connections
    a config load cuts.
  - **Traps:** nodes are `joining` for some seconds after a join, so a
    replicated deploy right then is refused; `failover.sh up` waits. The
    laptop's clock speed makes light loads look slower than busy ones.
