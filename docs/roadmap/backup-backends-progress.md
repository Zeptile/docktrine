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

- **Also in this milestone, apart from backups:** the header's spacing
  (step 5), and access control for what the last milestones added (steps 6
  and 7).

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
  weights, on UDP, and TCP with `balance: random_two` (see step 1; allowed
  since the leftovers below).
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

- [x] **1. The policy in the gateway's image.** Nothing uses it yet.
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
  - **Notes:**
    - In `lb/docktrine/tiers.go`. The config, the same for both, under
      `selection_policy` (HTTP) or `selection` (TCP): `{"policy":
      "docktrine_tiers", "main": 2, "inner": {"policy": "round_robin"}}`.
      `main` under 1, a missing `inner` or an unknown one doesn't load.
      `main` above the number of upstreams means all of them.
    - **`random_choose` on TCP is worse than the trap above:** it can also
      panic, which ends the whole gateway, even with every backend up (it
      needs one with an open connection). The TCP module refuses it, so a
      config with it doesn't load: step 2 must refuse it first.
    - **Not fixed, and not about backups:** `l4Balancing` in
      `internal/lb/policy.go` renders that same policy today for TCP and UDP
      routes with `balance: random_two`. Two backends in the real image were
      enough to crash it. It needs a fix of its own.
    - `round_robin` can return none too, when many requests move its counter
      at once. HTTP asks `first` before believing "none"; TCP takes a lock,
      since caddy-l4's counter is also a data race.
    - TCP can't tell full from down, so `max_connections` would send
      visitors to the backups. Docktrine doesn't render it; keep it so.
    - The version check is a test, `TestVersionsMatchDockerfile`, for Caddy
      and caddy-l4. It reads `../Dockerfile`, so copy all of `lb/` to run the
      tests elsewhere.
    - Tested with `-race` against real backends inside Caddy, and in the
      built image: 20 of 20 requests went to the right tier with all up, one
      down, both down and both back, for HTTP and TCP.

- [x] **2. Backups in routes, up to the API.** Saved, checked, rendered, and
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
  - **Notes:**
    - **Knowing the image:** `GET /docktrine/state` now says `"tiers": true`.
      v0.3.1 answers it without the field, which is the old image to test
      with. `detectTraffic` became `detectImage` and sets `Settings.Tiers`.
    - `withTiers` in `policy.go` runs first in `Render`, on a copy: main
      backends first, or no backups at all without `Tiers`. Such a route gets
      empty `Retries`, to keep the passive checks and retries on.
    - Use `Route.Balancing()`, not `Options.Balancing()`, which doesn't know
      about backups. Also refused: one address as both main and backup.
    - The answer to a save has both messages in `warning`, joined by "; ".
      `LiveState.NoBackups` is true only when the gateway answered; the
      route's state then has `backups_unused`, and each backup is `unknown`
      with `takes_traffic: false`.
    - Everything else finds backends by address, or by position in the saved
      list, so nothing more had to change for the order.
    - **For step 3:** with a current image, `takesTraffic` still says that a
      healthy backup takes traffic, and `BackendState` has no `backup`.
    - **For step 4:** until then, saving a route in `RouteForm` or
      `BalancingSection` drops `backup`, so the backup becomes a main backend.
      `docs/routes.md` says so: remove that sentence. `BalancingSection` also
      still says that backups aren't available.
    - **Going back:** the installer restores the older database, so only the
      saved config mattered. With `DOCKTRINE_ALLOW_DOWNGRADE` and no restore,
      an older release uses backups as main backends; `docs/operations.md`
      warns about it.
    - **Tested** in `lb/test-render.sh`, on this image and on v0.3.1's: both
      main backends killed one by one and started again, for HTTP and TCP,
      with and without `health`. No request failed on this image, and the
      backup never answered on v0.3.1's. A main backend took up to 30 s to
      come back, until the failures counted against it expired.
    - `lb/test-gateway.sh` (in CI) goes v0.3.1, this image, v0.3.1, this
      image, with the installer's own `LB_FORGET`, and checks that v0.3.1
      can't start without it. `DOCKTRINE_LB_TEST_ONLY=backups` runs only
      that. The installer itself wasn't run from end to end.
    - Idle, Caddy's `random_choose` always takes the first backend: send
      requests at once to see `random_two` share.

- [x] **3. Route state, CLI and MCP.** See which backend is a backup, and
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
  - **Notes:**
    - **The API:** each backend has `backup` (left out when false), and each
      route `on_backups`: `true`, `false` (also without backups, or when
      everything is down), or `null` when unknown. `tiersTraffic` in
      `routestate.go` corrects `takesTraffic` for the two tiers.
    - **TCP with backups and no `health` is never known:** caddy-l4 doesn't
      export which backends failed connections took out. `takes_traffic` is
      `null` for all of them, main ones included, and the dashboard can't
      warn. Knowing would take a change in `L4Tiers`, so a newer image.
    - **TCP can lag on the way back:** `on_backups` went `false` 2 s after the
      main backends returned, but the backup answered for 22 s more, until
      the refused connections counted against them expired (30 s). HTTP has no
      such gap: its health includes failed requests.
    - **Dashboard:** two new kinds of item, `on-backups` (a warning; failed
      when half the requests or more get a 5xx) and `backup-backend` (a
      warning, listed after everything else). `Dashboard.svelte` words both
      in the headline. With an old image and every main backend down, the
      item says why the backups aren't used.
    - **CLI:** `--backup` refuses a weight itself; the server refuses the
      rest. `run` in the CLI's tests left `[]` as a value in list flags
      between runs: fixed.
    - **For step 4:** `BackendState` and `RouteState` in `web/src/lib/api.ts`
      don't have `backup`, `on_backups` and `backups_unused` yet. Until then
      `diagram.ts` calls an idle backup "standby, healthy", and `health` in
      `routes/util.ts` counts backups with the others ("2/3 healthy").
    - **Tested** on a gateway installed with `install-server.sh` in
      `docker:dind`, with images built from this branch: HTTP, TCP and TCP
      without `health`, each with two main backends and a backup, through
      every mix of up and down. The CLI, the API, MCP and the dashboard (in
      Chromium) agreed with who answered, apart from the lag above.

- [x] **4. Backups on the Routes page, and the whole thing for real.**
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
  - **Notes:**
    - **Forms:** the route form has a second field, **Backup backends**;
      Load balancing has a box per backend. `backupProblem` in
      `routes/util.ts` copies the rules of `validateBackups` (Go): change
      both. With a problem, Check is disabled and the reason is shown. If the
      form's two fields are untouched, the saved order is sent back as it was.
    - **Diagrams:** backups are a group of their own, last, with dashed boxes
      and dotted lines; `groups` now keys by node and tier, so one node can
      have two. `Spot.takes` can be `null` (TCP without `health`): drawn solid,
      not "gets nothing". The diagram of all routes says "backup for N" on a
      node.
    - **`health` in `util.ts`** counts main backends only: "on its backups"
      and "2/2 healthy, backup down" are warnings, so they're "with problems"
      in the list. Also, for any route: with only passive checks, one failed
      backend of two reads "1/2 failing", not a red "0/2 healthy".
    - **Drill:** `lb/bench/failover.sh backups`, new, and `bench load -by
      HEADER` says who answered when. Results in
      [lb-benchmark.md](../lb-benchmark.md#backups): 0.3 s to the backup, 2 to
      3 s back, no HTTP request failed, 8 TCP connections per run did.
    - **Trap:** a custom route can't reach a container's published port at a
      node's WireGuard address: the node's firewall lets in only its ingress
      and SSH. The drill uses the nodes' own addresses. Other examples in
      `docs/routes.md` still use `10.88.0.x` as backends; worth a look.
    - **Seen, not fixed:** on a route a few minutes old, the line of the
      Traffic chart runs past "Now" and out of its box (`TrafficChart`).
    - **Tested** in Chromium against that gateway, in both themes at 375,
      768, 1280 and 1920 px, stopping and starting the real backends through
      six states, HTTP and TCP. The old image's message and backends on named
      nodes were tested with made-up answers of `/routes/state`.

- [x] **5. Even spacing in the header.** The icons look scattered, and they
  move when the page changes.
  - Measured at 1280 px as an admin: 2 px between icons in a group, 14 px
    between groups. Four of the six groups have one page, so the gaps read
    as 14, 2, 14, 2, 14, 14, 14: uneven, not grouped. At 768 px the logo is
    12 px from the first page.
  - The current page's label makes it 121 px wide instead of 36, so every
    icon after it jumps by up to 85 px on each change of page. Keep the
    icons where they are, or show why that can't be done.
  - Use one regular gap. If groups still need marking, use a thin divider,
    and not around groups of one. Keep the name of the current page visible
    somewhere in the bar or the page's own title.
  - Line up the logo and the avatar with the page's content, and give search
    and the avatar the same rhythm as the icons.
  - Keep what the header does now: tooltips, accessible names, keyboard use,
    the account menu, the phone menu, and room for 12 pages at 768 px.
  - Compare before and after with Playwright, as an admin, a deployer and a
    viewer (they see fewer pages), in both themes, at 375, 768, 1024, 1280
    and 1920 px.
  - Start: `web/src/lib/components/Header.svelte`, `web/src/lib/nav.ts`.
  - **Notes:**
    - Only `Header.svelte` changed. Every icon is 36 px with 4 px between
      them, at every width, and the current one is the same size in brass.
      None of them moves with the page any more.
    - **The current page's name** is after the last icon, where its width
      moves nothing. It couldn't be left to the pages' titles: the
      dashboard's and Apps' are sentences ("Everything is running."). The
      current icon now has a tooltip too.
    - **No dividers:** only Compute and Infrastructure have more than one
      page, so there would be one line in the whole bar. The groups are still
      there for screen readers (`role="group"`), and as headings in the phone
      menu.
    - The logo is 24 px from the first page at every width, and moved 1.5 px
      left because its drawing has that much empty space. The avatar is 36 px
      (was 32), 4 px from search, and ends where the content does.
    - **Room at 768 px:** with more than 8 pages the name "Docktrine" is
      hidden there, as before. 12 pages fit without shrinking the icons; a
      13th would not fit with the page's name.
    - **For step 6:** showing Routes to more people only adds an icon, with
      nothing to change here.
    - **Tested** in Chromium on the real API, before and after, as an admin,
      a deployer and a viewer, in both themes at the five widths: positions
      on every page, tooltips, keyboard, account menu and phone menu. 12 pages
      were tried with four made-up ones in a throwaway build. The test API had
      no Docker and no registry, so those requests gave 404s, before and
      after alike.
    - **Trap:** `go test -mod=mod` in `lb/docktrine` rewrites its `go.mod`.
      Don't commit that.

- [x] **6. Permissions that cover the new features.** Review every endpoint,
  MCP tool and page added since the load balancer began, then close the gaps.
  - First write the table: each route in `cmd/api/main.go` and each tool in
    `cmd/api/mcp/tools.go`, with its permission, where that's checked
    (middleware or handler), and what a viewer, a deployer, someone scoped to
    one app and an admin get. Keep it as a test, so that a new endpoint
    without a decision fails.
  - Known gaps, from reading the code:
    - `network.route` is only checked in `SaveRoute`. `ImportFromNPM` saves
      routes (off) without it and `MoveHostname` turns them on, so the two
      together get around it. `LBRevert` can bring such a route back too. Fix
      this one first.
    - `routes.manage` is one switch for reading and changing routes,
      certificates, settings, history and the NPM import. Split it: at least
      a read-only `routes.view`, and decide on certificates and settings.
    - The API already gives people the routes of the apps they can see, but
      the Routes page is only in the menu with `routes.manage`. Show them
      theirs, read-only.
    - `ListAlerts` shows any kind of alert it doesn't know to everyone. Hide
      unknown kinds unless the person is an admin.
    - The web UI never checks `network.route`: the route form should say so
      before saving, not after.
  - **Upgrades take nothing away:** a custom role that has `routes.manage`
    keeps everything it allowed. Decide whether the built-in viewer and
    deployer get the new view permissions, and write down why.
  - `globalOnly` in `web/src/lib/access.ts` is a copy of the Go catalog, kept
    by hand. Read it from the API or test that they match.
  - Tests: each role against each gap, through the API and MCP. Refusals name
    the missing permission and are in the audit log.
  - `docs/access.md` leaves out `routes.manage`, `network.view`,
    `network.manage` and `network.route`, and its "last six are
    administrative" is out of date. Update `docs/mcp.md` too.
  - Start: `internal/access/access.go`, `cmd/api/main.go`,
    `cmd/api/handlers/routes.go`, `certificates.go`,
    `internal/deploy/npmimport.go`, `cmd/api/mcp/tools.go`.
  - **Notes:**
    - **The table** is `cmd/api/permissions_test.go`: every endpoint and MCP
      tool, its permission, where it's checked, and what a viewer, a deployer
      and a deployer on one app get. An endpoint or tool without a line fails,
      and each line is tried with real keys. The API's routes moved from
      `main.go` to `mountAPI` in `cmd/api/api.go`, so step 7's test on
      `act(...)` should read that file.
    - **`network.route`** is now checked in the import (those hosts are
      flagged and left out, the rest imported), the move to the load balancer
      and the revert, and for NPM's address in the settings. The check looks
      at every backend, also after a name that doesn't resolve.
    - **Revert:** `lb.BroughtBack` compares whole routes of the old config and
      the current ones, apart from their IDs. An app's old route to a node on
      the network counts too, if the app moved or was destroyed since: it
      can't be told from a custom one there.
    - **`routes.view`** covers the status, history, settings and
      certificates. One version's whole config stays with `routes.manage`: it
      has basic auth's password hashes. Certificates and settings weren't
      split off: whoever changes routes can already send any hostname
      anywhere.
    - **The built-in viewer and deployer don't get it.** They already see
      their apps' routes, and an upgrade shouldn't start showing everyone
      internal addresses and who may connect.
    - **Upgrades:** `access.Expand` adds `routes.view` to a role with
      `routes.manage`, when it's read and when it's saved. For step 7:
      unticking it in the role form does nothing while `routes.manage` is on,
      which the form doesn't say, and it isn't a "new permission" for such a
      role.
    - **Alerts** of a kind nobody decided about need every permission,
      everywhere (`Set.Admin`).
    - **The web UI:** everyone who can see an app has the Routes page in the
      menu. `GET /lb/status` has `network`, the CIDR, so the form can refuse an
      address there while it's typed; a name is only refused by Check.
      `globalOnly` stays by hand, with `TestWebKnowsThePermissions`.
    - **Not changed:** `dashboard.view` still shows every route's problems
      without `routes.view`: it's meant to show everything.
    - **Tested** on the drill's gateway and nodes (`lb/bench/failover.sh up`)
      with this branch's image: six people through the API, MCP, real
      reverts in Caddy, the audit log, and the pages in Chromium, in both
      themes at 375, 768, 1280 and 1920 px. The NPM import and move ran
      against a made-up NPM, in the Go tests only.

- [x] **7. The Access page, reviewed and polished.** After step 6, so that it
  shows the final permissions.
  - Use every tab first as an admin with real data (several people, teams and
    custom roles, a long audit log), and list what's confusing before
    changing anything.
  - **Roles:** the table of every permission against every role grows with
    both. Keep it readable: the header row and permission names stay in view,
    groups are in a sensible order (Load balancer and Network are apart from
    Administration but also global-only), and it works at 375 px.
  - **Custom roles and new permissions:** built-in roles get a new permission
    on upgrade, custom ones don't. Say which permissions are new since a role
    was last saved, without granting them.
  - **What can this person do?** A person's panel has "What this adds up to",
    folded away, with scopes in code. Make it easier to find and read, say
    which grant or team each permission comes from, and show what a grant
    would add before it's saved.
  - **Grants:** picking a scope that makes part of a role useless already
    warns. Do the same for the new permissions, and make the Everywhere
    choice stand out for powerful roles.
  - **Audit log:** `web/src/lib/audit.ts` has no wording or filter for
    `route.*`, `lb.*`, `network.*`, `registry.*`, `import.*`, `system.*`,
    `env.scale`, `server.labels` or `server.join_*`, so they show as raw
    names. Add both, with a test that every `act(...)` in `cmd/api/main.go`
    has one. Mark network and load balancer changes as sensitive.
  - Empty, loading and error states, keyboard use and screen reader names.
    Playwright in both themes, at 375, 768, 1280 and 1920 px: no console
    errors, no sideways scroll.
  - Update `docs/access.md`.
  - Start: `web/src/lib/components/Access.svelte`,
    `web/src/lib/components/access/`.
  - **Notes:**
    - **First look, as an admin** with 12 people, 4 teams, 6 custom roles and
      900 audit events: the roles table lost its header and names when
      scrolled and was unusable at 375 px; "What this adds up to" was folded
      away; the grant form opened with a yellow warning for the default
      (deployer on an app); half the audit log was raw names, and dry runs
      read as changes; at 375 px the Audit log tab was cut off and people's
      access hidden; a failed load had no way to try again, and a link to a
      person, team or role that's gone showed nothing.
    - **Roles:** the table scrolls in its own box (as high as the screen),
      so the header row and the permission names stick in both directions.
      Descriptions can be turned off, and are off below 1024 px. The catalog
      in `internal/access` is reordered: Load balancer, Network, then
      Administration, the three global-only groups last, each saying so.
    - **New permissions:** `roles.known_permissions`, set on every save; the
      API's role has `new_permissions`. For roles saved by an older release
      it's worked out once from the last `role.create`/`role.update` in the
      audit log (else `created_at`) against the releases' dates, in
      `releasedAfterRoles` (`internal/database/access.go`). A newer
      permission needs no line there. `routes.view` counts as new for every
      older role, unless it has `routes.manage`.
    - **The role form** shows `routes.view` ticked and locked while
      `routes.manage` is on, and that `network.route` does nothing without
      `routes.manage`. `implied` and `needs` in `web/src/lib/access.ts` are
      by hand; `TestWebKnowsThePermissions` checks `implied` against
      `access.Expand`.
    - **A person's panel:** "What they can do" is a section of its own, with
      a link to it next to the grants, from `effective()` in `access.ts`:
      permissions that come from the same grants are listed together, each
      grant with its scope and team. One a wider grant covers is left out
      (an app covers its environments; a node and an app don't cover each
      other).
    - **The grant form** shows what the grant adds to what's held, what's
      already held there and what does nothing there, before saving, on a
      person, a team (as a member holds it) and in the invite (teams
      included). Everywhere has an icon, says "Grant everywhere", and lists
      what a role can do beyond one app (`isPowerful` in `access.ts`).
    - **Audit log:** wording for every action, and filters for every kind, in
      groups. `web/src/lib/audit.test.ts` reads `cmd/api/*.go`,
      `handlers/` and `middleware/` for `act("…")`, `Audit(c, "…")`,
      `AuditAction`, `record(` and `Action: "…"`, and fails on an action
      without both. Route, load balancer and network changes are sensitive,
      dry runs aren't. `detailText` says what changed between `before` and
      `after` ("router: npm → lb").
    - `ui/Segments.svelte` is a radio group with arrow keys, used by the
      grant form and the audit log's outcome.
    - **Tested** on a seeded database upgraded from this branch's base, in
      Chromium, as an admin, in both themes at 375, 768, 1280 and 1920 px
      (438 checks): no console errors, no sideways scroll, sticky header and
      names at the table's far corner, the previews, keyboard on the radios,
      each kind of the audit filter, a failed load and Try again, and a real
      save that cleared "new" and a real grant that showed up as held. The
      seeder isn't committed.
    - **Seen, not fixed (from step 3):** `svelte-check` fails on
      `Dashboard.svelte`: `actionIcon` and `actionLabel` have no
      `on-backups` or `backup-backend`, so those dashboard items get a button
      with no icon and no label.

## Before the release: leftovers

Fixed on the milestone's branch, before it went to `main`:

- **`balance: random_two` on TCP and UDP no longer crashes the gateway.**
  `lb/docktrine/choose.go` adds `docktrine_random_choose`: it shuffles the
  upstreams and gives caddy-l4's own `least_conn` (which skips the ones that
  aren't available) two at a time, until one answers. `l4Balancing` renders
  it when the image has `docktrine_tiers` (the same release), and
  `least_conn` for older images. caddy-l4's `random_choose` isn't rendered
  anymore, and TCP backups with `random_two` aren't refused anymore.
  `TestRandomChooseDown` panics on caddy-l4's policy and passes on ours.
- **Dashboard:** the on-backups and backup-backend items get "Open the
  route". `actionIcon` and `actionLabel` are typed by kind, so a new kind
  without them fails `svelte-check`, which now has no errors.
- **Traffic chart:** points sit in the middle of their step, so on a route
  minutes old the first and the last overhung the chart (337 px past its
  box, measured). They're kept inside it, and "Now" is when the answer came.
- **`docs/routes.md`:** examples use LAN addresses, with a word on why not
  a node's `10.88.0.x`.
