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

- [ ] **3. Health checks, retries and policies.** Rendering for routes with
  several backends: active and passive health checks, retries, load
  balancing policies, weights, sticky sessions and circuit breaking
  (passive checks and `max_requests`), with static upstreams, for HTTP and
  (where caddy-l4 allows) TCP and UDP, with golden files. Custom
  routes get them first, through the API, CLI, MCP and the Routes screen.
  An integration test with the real `docktrine-lb` image stops one of
  three backends and checks that no request fails after the checks catch
  it. Driven with Playwright.

- [ ] **4. Dynamic upstreams.** The `docktrine` Caddy module (upstream
  source with its own health checks, draining, admin endpoints, a state
  file): backends change without a config load, and the gateway keeps
  routing with its last list while Docktrine is down. Tested by adding and
  removing backends under load with open WebSockets and TCP connections on
  other routes, and by stopping Docktrine while a backend dies.

- [ ] **5. Replicas across nodes.** The scheduler, deploys to several
  nodes, generated HTTP, TCP and UDP routes with every replica's WireGuard
  address, rolling deploys with draining and the health gate, rollbacks,
  `docktrine scale`, and replicas on the environment screen. A
  three-replica app on three systemd-container nodes, deployed during
  traffic with no failed idempotent requests.

- [ ] **6. Lost replicas and intermittent nodes.** Telling a node down from
  asleep, replacing its replicas on healthy nodes after the grace period,
  scaling back when it returns, intermittent nodes as extra capacity, and
  the alerts. Tested by killing a node, freezing an intermittent one, and
  a node that comes back with a new address (roaming).

- [ ] **7. Installs, docs and failover drills.** Upgrades change nothing for
  one-replica environments. `docs/routes.md`, the manifest docs, `docktrine
  init` and the skill's playbooks. A benchmark of requests per second and
  failed requests through a node failure and a rolling deploy, in
  [docs/lb-benchmark.md](../lb-benchmark.md). A read-only survey of which
  prd1-tor environments could take replicas (stateless, no volumes), and a
  runbook, rehearsed locally, for giving one of them a second replica.
