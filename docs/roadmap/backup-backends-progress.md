# Backup backends: progress

<!-- claude-steps: milestone=backup-backends -->

Spread traffic over a route's main backends, and use its backups only when
every main one is down. Left out of the
[polish milestone](load-balancer-polish-progress.md), step 3; the design is
under "Policies" in [load-balancer.md](load-balancer.md#policies). One pull
request per step, in order. Each step is done by one session, which ticks
its box in its own pull request and leaves short handoff notes under it.

## Scope

- **In:** custom HTTP and TCP routes, through the API, CLI, MCP and the
  Routes page.
- **Out:**
  - Apps' routes and `docktrine.yaml`: their replicas are equal, and the
    keeper already replaces lost ones.
  - UDP: a dead UDP backend can't be told from a quiet one, so a backup
    would never take over.
  - More than two levels, and "use the backups when fewer than N are up".

## Decisions

Change one only with the reason in the notes.

- **A flag on the backend:** `{"address": "host:port", "backup": true}`. At
  least one backend must be a main one.
- **Down, not busy.** Backups take over when every main backend is out, by
  its checks. When the main ones are only at `max_requests`, visitors get
  the same answer as today: backups aren't extra capacity.
- **Back by itself.** New requests return to a main backend once it's healthy
  again. Open connections stay where they are.
- **Refused at first, each with a clear message:** backups with
  `balance: first` (it already is failover by order), with `sticky`, with
  weights, on UDP, and TCP with `balance: random_two` (see step 1).
- **A backup turns on passive checks and retries,** like the other balancing
  options. Without `health`, the answer to a save says that failover waits
  for failed requests.
- **Upgrades change nothing:** a route without backups renders exactly as
  before, golden files included.

## For every step

- Before the pull request: `go vet ./... && go test ./...`, the module's
  tests (`go test -mod=mod -race ./...` in `lb/docktrine`) and, when `web/`
  changes, `npm test` and `npm run build`.
- Pin new GitHub Actions and images as the others are. The Security workflow
  has to pass.
- Docs change in the step that changes the behaviour.

## Steps

- [ ] **1. The policy in the gateway's image.** Nothing uses it yet.
  - Two modules in `lb/docktrine`, both named `docktrine_tiers`:
    `http.reverse_proxy.selection_policies.docktrine_tiers` and
    `layer4.proxy.selection_policies.docktrine_tiers`. Each takes how many
    upstreams are main (they come first) and the inner policy, loaded once
    per tier so the two keep their own counters.
  - Ask the inner policy for one of the main upstreams; if it returns none,
    ask for one of the backups. The built-in policies skip unavailable
    upstreams themselves. That matters for TCP, where caddy-l4 doesn't
    export whether one is available.
  - **HTTP:** "none" can also mean that they're all at `max_requests`. Go to
    the backups only if no main one is `Healthy()`.
  - **Trap:** caddy-l4 v0.1.3's `random_choose` can return none while a
    backend is available, when the ones before it are down. That would send
    visitors to the backups by mistake, hence the refusal above.
  - `lb/docktrine` now depends on caddy-l4: the same version as
    `CADDY_L4_VERSION` in `lb/Dockerfile`, with a check that they match.
  - Tests: all main up, one down, all down, one back, all full (HTTP), no
    backend left, and many requests at once under `-race`. Add both modules
    to the list in `lb/smoke-test.sh`.
  - Start: `lb/docktrine/module.go`, `lb/Dockerfile`, `lb/smoke-test.sh`.

- [ ] **2. Backups in routes, up to the API.** Saved, checked, rendered, and
  safe with older images.
  - `Backend.Backup` in `internal/lb/model.go`, the refusals above in
    `validatePolicy`, and `Balancing()` true for a route with a backup.
  - Render main backends first, whatever order they were saved in, and keep
    the saved order everywhere else. Check what reads backends by position,
    health and traffic included.
  - **An image without the module:** a config that names it doesn't load, and
    then no route can change. Detect it before rendering, as
    `detectTraffic` does. Until the image is updated, render the route with
    its main backends only and say so in the answer and in the route's
    state. Never mix the backups in with the main ones.
  - **Going back to an older release:** `LB_FORGET` in
    `scripts/install-server.sh` also has to remove a saved config that names
    `docktrine_tiers`. Test a downgrade and an upgrade for real.
  - The API takes `backup` in `POST` and `PUT /api/routes`, with a dry run.
    Backups pass the same address checks and `network.route` permission as
    other backends. Older clients that send back a route without the field
    would drop it: say so in the docs.
  - Tests: golden files, each refusal, an old image, and in
    `lb/test-render.sh` a real failover and return for HTTP and TCP.
  - Start: `internal/lb/model.go`, `policy.go`, `render.go`,
    `internal/lb/gateway/traffic.go`, `cmd/api/handlers/routes.go`.

- [ ] **3. Route state, CLI and MCP.** See which backend is a backup, and
  when the backups are in use.
  - `GET /api/routes/state`: `backup` on each backend, `takes_traffic` right
    for both tiers, and whether the route is running on its backups.
  - The dashboard's "Needs attention" says "running on its backups" once for
    the route, instead of one item per failed main backend. A backup that's
    down while the main ones work is worth showing, but isn't urgent.
  - CLI: `docktrine routes add --backup host:port`, repeatable, and the
    backups marked in `routes` and `routes status`. MCP: `set_route` takes
    `backup`, and its description says when to use it instead of
    `balance: first`.
  - Update `docs/routes.md`, `docs/dashboard.md` and `docs/cli.md`.
  - Start: `internal/deploy/routestate.go`,
    `cmd/api/handlers/dashboardlb.go`, `cmd/cli/commands/routes.go`,
    `cmd/api/mcp/tools.go`.

- [ ] **4. Backups on the Routes page, and the whole thing for real.**
  - Mark a backend as a backup in the add and edit form and in the Load
    balancing section. Choices that don't go together explain why before
    saving. Editing anything else on the route keeps its backups.
  - The route's view and the diagrams show backups dashed and named
    "backup", apart from the standbys of `balance: first`, and say clearly
    when they're in use. The same facts are there as text.
  - Drive it with Playwright in both themes, at 375, 768, 1280 and 1920 px:
    no console errors, no sideways scroll.
  - Then on real containers with `lb/bench/failover.sh`, adding a custom
    route with two main backends and one backup: under load, stop one main,
    then both, then bring them back. Write down how long each switch took
    and how many requests failed. Run `down` when finished.
  - In `load-balancer.md`, change "not built" to what was built.
  - Start: `web/src/lib/components/routes/` (`RouteForm`,
    `BalancingSection`, `RouteView`, `diagram.ts`), `web/src/lib/api.ts`.
