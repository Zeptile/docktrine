# Load balancer polish: progress

<!-- claude-steps: milestone=lb-polish -->

Follow-ups to [milestone 1](load-balancer.md), one pull request per step, in
order. Each step is done by one session, which ticks its box in its own pull
request and leaves short handoff notes under it for the next one: what
changed, decisions it made, traps it hit.

## For every step

- **Keep the look.** Reuse `web/src/app.css` (iron, brass, `riveted`,
  `section-title`, `terminal`), `components/ui`, lucide icons and the
  dashboard's chart components. No new UI or chart library without a reason
  written in the notes. Light and dark themes, phones (375 px) to wide
  screens, keyboard and screen readers.
- **Test the experience, not only the state.** Drive UI work in a real
  browser with Playwright, against a local API with enough made-up data to
  be realistic (for Routes: none, 5 and 200 routes, and long names). Look at
  the screenshots, in both themes and at 375, 768, 1280 and 1920 px. No
  console errors, no sideways page scroll.
- **`docktrine.yaml` stays the source of truth for apps.** A change made in
  the UI applies now; the next deploy goes back to what the file says, as
  `docktrine scale` does today. The UI says so.
- **Upgrades change no behaviour** for installs that use none of the new
  features.
- Before the pull request: `go vet ./... && go test ./...`,
  `npm run build` in `web/`, and the docs the step touches. API changes also
  get their CLI and MCP counterparts where one already exists, and their
  permission and audit entries.
- A security review is being fixed on another branch. Don't fix its findings
  here; keep changes in `cmd/api` small so the two merge easily.

## Steps

- [x] **1. A cleaner, sticky header.** The bar has eight text links plus
  search, docs, theme, account and sign out. Make it calm without hiding
  anything that's used often.
  - Pages become icons from `$lib/nav`, in group order with a thin gap
    between groups. The current page shows its icon and label on the brass
    fill; the others show their label in a tooltip, at once on hover and on
    keyboard focus, and always have an accessible name.
  - On the right, only search (⌘K) and the avatar. The avatar opens a menu:
    name and role, Account, Docs, theme (system, light, dark) and Sign out.
    Escape and clicking outside close it, arrow keys move in it, and focus
    returns to the avatar.
  - Drop the width measuring and the More menu if icons make them
    unnecessary. There has to be room for the pages the roadmap adds
    (Databases, Storage, Sites, Jobs): try it with 12 items at 768 px.
  - Phones keep their full-screen menu, matched to the new look.
  - The header and its brass trim stick to the top on every page. Check what
    that can cover: docs headings reached by a link, anything else that's
    sticky, focus scrolled under the bar, dashboard dragging, the shell
    page's height, drawers, dialogs and Go to.
  - Start: `web/src/lib/components/Header.svelte`, `web/src/lib/nav.ts`,
    `web/src/App.svelte`.

  Notes:
  - `Header.svelte` is rewritten: no width measuring, no More menu. With more
    than 8 pages, the name beside the logo is hidden from 768 to 1023 px and
    the icons sit closer; 12 pages then leave about 59 px spare at 768 px.
  - **Anything else that sticks** goes below the bar: use `var(--header)`
    (68 px, in `app.css`) for its `top`. `scroll-padding-top` on `html` keeps
    link targets and focus clear of the bar, so headings need no
    `scroll-margin-top`. The bar is `z-30`; keep page content below that.
  - Another page now opens at its top (`onHashChange` in `App.svelte`), since
    the bar can be used from far down. Tabs, drawers and headings in the same
    page don't scroll. A new kind of sub-address (step 4's `#/routes/<id>`)
    counts as another page unless its field is left out in `screen()`.
    Visited history entries are marked in `history.state`: pass
    `history.state` to `replaceState`, not `null`.
  - Docs and Account aren't in the bar, so the avatar gets a ring there.
  - Fixed on the way: People and Launch scrolled sideways at 375 px, and the
    shell page was 32 px taller than a 1280 x 800 window.
  - Not done: Back to a guide still starts at its top, as before. The
    screenshots in `docs/assets/screenshots` show the old header.
  - Testing: run the API with `CONFIG_PATH`, `PORT` and
    `DOCKTRINE_LOCAL_NODE=false`. With no nodes, `/api/containers` answers
    404, which shows up as a console error; it isn't a UI bug.

- [x] **2. Live health and traffic from the load balancer.** The data that
  steps 4 to 6 draw. The design promises traffic, errors and latency per
  route, and a health dot per backend; neither is there yet.
  - **Health:** every enabled route's backends with their state in the
    gateway (healthy, unhealthy, draining, unknown), requests in flight,
    node, replica and whether it takes traffic now. This covers apps'
    replicas and custom routes with several backends. Never show "healthy"
    for something nobody checks: that's "not checked".
  - **Traffic:** requests, errors by class (4xx, 5xx) and latency (p50, p95)
    per route. Caddy's own metrics, read over the admin socket, are the
    first choice. Mind the number of series: only hostnames that have a
    route. Counters go back to zero when Caddy restarts.
  - **TCP and UDP:** whatever caddy-l4 can really tell. If it's nothing, the
    API says "not measured" instead of 0.
  - **History:** kept like the dashboard's samples
    (`internal/database/metrics.go`), 30 days, with the same pruning.
  - **API:** one call for the state of all routes, light enough to poll
    every few seconds, and one for a route's history. A viewer sees only the
    routes they can see today. Document both in `docs/routes.md`.
  - Turning metrics on changes the rendered config: update the golden files,
    check that a load still drops nothing, and compare throughput before and
    after with `lb/bench`. Put the numbers in the notes. If it costs more
    than about 5%, say so and make it a setting.
  - Update the design document where the result differs from it.
  - Start: `internal/lb/render.go`, `internal/lb/gateway/upstreams.go`,
    `internal/lb/gateway/health.go`, `lb/docktrine/module.go`,
    `cmd/api/handlers/routes.go`, `cmd/api/handlers/dashboard.go`.

  Notes:
  - **For steps 4 to 6:** `GET /api/routes/state` (all routes, now) and
    `GET /api/routes/<id>/traffic?hours=` (history). Fields are in
    [routes.md](../routes.md#health-and-traffic). `null` is "not measured":
    show that, with `traffic.why`, never 0. Sending nothing for 5 minutes is
    `requests: 0` with `p95_ms: null`.
  - Backends carry `requests` and `errors_5xx` over the window (line weights
    for step 5). Replicas the gateway sends nothing to have no `address`,
    only `node` and `replica` (`lost`, `node_status: asleep`).
  - **For step 6:** `db.RouteTraffic(database.AllRoutes, since, step)` has all
    HTTP routes together. Add `lb.Traffic`s and then ask for the quantile;
    never average two p95s. The list of busiest routes has no query yet.
  - Caddy's own metrics were not used: they're per hostname, restart at every
    load, and on TLS any Host header makes a series. Our module counts
    instead; the [design](load-balancer.md#health-and-traffic) says how.
  - An app with one replica is `not_checked`: the gateway doesn't check it.
    Its container's health is known elsewhere, and isn't mixed in here.
  - **Trap:** a gateway image without `docktrine_traffic` can't start from a
    saved config that has it, so a rollback left the load balancer down.
    `install.sh` now removes that file first (`forget_lb_config`). Any new
    handler in the rendered config needs the same thought. Tested for real
    with a downgrade and an upgrade on the failover bed; the automatic
    rollback calls the same function but wasn't run.
  - caddy-l4's health is the last check, so it can say unhealthy one check
    before the backend is really out.
  - **Cost:** 166.1 to 167.7 us of CPU a request (+0.9%), same p50, so it's
    not a setting. Config loads fail no more requests than before: 5 of
    10,000 with it, 10 without. That loads drop a few at all isn't new. Full
    load couldn't be measured on a throttled laptop: run
    `lb/bench/bench-traffic.sh IMAGE` again on a quiet one.

- [x] **3. Load balancing settings for apps' routes.** Today only custom
  routes can be changed on the Routes page; an app's balancing comes from
  `docktrine.yaml` alone, and its replicas are scaled on its own page. This
  step is the backend and API; step 4 is the UI.
  - For an app's HTTP route, set `balance`, `sticky`, `retries`, `health`,
    `drain` and `max_requests` without a deploy, with the same validation as
    the manifest and a dry run. Add `max_requests` to the manifest if it
    isn't there, so everything that can be set can also be kept.
  - Nodes and replica count go through the existing scale operation: don't
    make a second way to do it.
  - The next deploy goes back to the file. The API returns what differs from
    the last deployed manifest, and the YAML to paste to keep it.
  - A rollback, a scale, a replaced replica and a Docktrine restart must not
    lose or half-apply a change. Test each.
  - **Backup backends** for custom HTTP and TCP routes: backends that only
    get traffic when no main one is healthy. `balance: first` gives plain
    failover by order; check first whether it, or a small policy in
    `lb/docktrine`, can do "balance over these, else those". If it needs
    more than that, write down what and leave it out.
  - Permission: deploy on the environment for an app's route,
    `routes.manage` for the others. Audited with before and after.
  - CLI and MCP (`routes`, `set_route`) get the same.
  - Start: `internal/lb/policy.go`, `internal/lb/generated.go`,
    `internal/manifest`, `cmd/api/handlers/routes.go`, and "Policies" and
    "Surfaces for replicas" in [load-balancer.md](load-balancer.md).

  Notes:
  - **For step 4:** `GET` and `PATCH /api/routes/<id>/balancing` (an app's
    HTTP route only; custom routes keep `options` in `PUT /routes/<id>`).
    Answer: `settings` and `file` (both complete, defaults filled in),
    `changed`/`keys` (what differs), `yaml` to copy, `notes` (one replica,
    drain, the next deploy), and with a change `action`, `before`, `route`,
    `loaded`. PATCH takes a patch: keys left out stay, `null` puts back the
    file's value, `retries` and `health` are patched key by key;
    `?dry_run=true`. Types `Balancing` and `BalancingPlan` are in `api.ts`.
    Replicas and nodes: the existing `POST /apps/:app/:env/scale`.
  - Kept in `environments.balancing` (only what differs from the current
    deployment's spec) and written **in the same transaction as the route**
    (`db.SetBalancingRoutes`), so a crash never saves one without the other.
    `lbRouter.Routes` puts it on top of the spec (`balancedSpec`) unless the
    routing is a deploy of the file (`routing.file`), so rollbacks, scale
    and the keeper's replacements keep it; replica drain uses it too.
  - **"A deploy of the file" is `POST /deployments`** (`StartFile`: the CLI,
    the UI's launch, MCP `deploy`). It drops the change only once it
    succeeds (`SetDeployedFile`); a failed one leaves it. Rollback, update,
    restore and scale use `StartAs`/`start` and keep it.
  - `max_requests` added to `docktrine.yaml` (`http.max_requests`) and to
    replicated routes' options (the module already applied it).
  - A one-replica environment saves the settings but its route stays as
    before (no balancing options), as phase 4 decided; the answer says so.
  - Permission: `apps.deploy` on the environment for PATCH, `apps.view` for
    GET; audited as `route.balancing` with the route before and after. CLI
    `docktrine routes balance <app/env>`; MCP `set_route_balancing` (a new
    tool, since `set_route` needs `routes.manage`).
  - **Backup backends: not built.** No Caddy or caddy-l4 policy does "these,
    else those"; it needs selection policy modules for both (caddy-l4 as a
    dependency of `lb/docktrine`), and image detection plus
    `forget_lb_config` like `docktrine_traffic`. Written down under
    "Policies" in the design. `balance: first` stays the failover by order.
  - Testing: unit tests with sqlite and a fake load balancer for dry run,
    save, refusal and pending loads, rollback/scale/keeper rewrites, drain,
    a restart and the file's next deploy (`internal/deploy/balancing_test.go`),
    permissions in `cmd/api/handlers/balancing_test.go`, and the CLI against
    a local API with a seeded database (save, refuse, reset, audit, restart).
    Not run on a real gateway: the render path is the replicated route's,
    unchanged, so it wasn't rebuilt into images.
  - Trap: `claim()` refuses while a deployment is pending or running, so
    tests must mark their fixture's deployments finished.

- [x] **4. A Routes page that scales.** One long page holds the routes,
  certificates, ports and history in plain tables, with no search or paging.
  - Split it into tabs with their own addresses: **Routes**,
    **Certificates**, **History** and **Settings** (ports apps may take,
    certificate authority, DNS provider). The load balancer's state stays a
    compact line on top, and grows only when something is wrong.
  - The route list: search over names, hostnames, backends and ports;
    filters for source, kind and state; problems first. Compact rows with
    health, traffic with a sparkline, balancing and certificate. Page it or
    render it as it scrolls, whichever feels better with 200 routes. Keep the
    search, filters and page in the address, so Back works.
  - A route opens its own view (`#/routes/<id>`) with its backends and their
    health, traffic over time, TLS, and its settings. Step 5 puts the
    diagram there.
  - **Load balancing is edited there**, as a clear section instead of a
    corner of a long form: replicas and nodes (apps), backends with weights
    and main or backup (custom routes), balancing policy with a line on what
    each does, sticky sessions, health checks, retries. Show a dry run before
    saving. For apps, say that the next deploy goes back to the file, and
    offer the YAML to copy.
  - When replicas can't be used, say why in the API's words.
  - History has paging too. Split `Routes.svelte` (over 1,000 lines) into
    components under `components/routes/`.
  - Keep what's there working: test a URL, migrate from NPM, revert and
    resume, certificate upload, TCP and UDP routes, and people without
    `routes.manage`.

  Notes:
  - **Layout:** `Routes.svelte` is now the shell (loads, polls, tabs); the
    rest is in `components/routes/`: `RouteList`, `RouteView`,
    `BalancingSection`, `TrafficChart`, `RouteForm` (the add/edit drawer),
    `Certificates`, `History`, `Settings`, `StatusLine`, `TestURL`, and
    `util.ts` (targets, health in a word, problems, certificates).
  - **Addresses:** `App.svelte` parses `#/routes[/<tab>|/<id>][?query]`; only
    the Routes page keeps a `?query`. `query` is left out of `screen()`, so
    filters and pages don't scroll to the top; an `id` does. The list types
    the search with `replaceState` (no history entry per key) and pushes
    filters and pages. History pages are `#/routes/history?page=N`.
  - **For step 5:** `RouteView.svelte` has a `<!-- Step 5's diagram goes
    here -->` before Backends. `Routes.svelte` polls `/routes/state` every
    5 s, skipped while the tab is hidden, and passes the route's state down
    as `live`. The list's top is where the all-routes diagram goes; its
    filtered rows are `shown` in `RouteList`.
  - **New API:** `GET /api/routes/traffic` (`db.TrafficCounts`): every
    visible route's last 24 hours, per hour, for sparklines, without
    reading latency. One call instead of 200 histories. Documented in
    `docs/routes.md`; no CLI or MCP twin, since it only feeds the list.
  - **Paging, not virtual scrolling:** 50 routes a page. It keeps Back,
    Find in page and screen readers simple; 200 rows rendered at once were
    fine too, but pages put "problems first" on one screen. History is
    paged on the client: the server keeps only 100 versions.
  - **Problems** (sorted first, and the "Problems" filter): backends down
    or some not serving, a port not open, a missing or expiring
    certificate, or 5xx at least 5 and 5% over 5 minutes (step 6 can reuse
    `manyErrors` in `util.ts`).
  - **Balancing moved out of the drawer.** The add/edit form no longer has
    health, policy, sticky or max requests; it keeps whatever the route
    has. The route view's Load balancing section edits them, with weights,
    as a dry run then Save. Apps get `ReplicasPanel` (the existing scale)
    and the `/balancing` API with Check → Apply now, the YAML to copy and
    "Back to the file". `ReplicasPanel` now also lists `skipped` nodes and
    why, in the API's words.
  - Row actions (turn off, edit, delete) moved to the route's view; a new
    route opens its view once created.
  - **Traps:** the API refuses weights with any policy but round robin, and
    with sticky by client address; the form warns for the first and shows
    the API's message for both. A route's history starts at its
    `created_at`, so seeded routes need an old one to show traffic.
    Playwright: the drawer's buttons clash by name with the page's (scope to
    `getByRole("dialog")`), and `getByRole` names match substrings ("Pages
    of routes" matches "Routes"; use `exact`).
  - **Testing:** a throwaway seed program (not committed) filled temporary
    databases with 0, 5 and 200 routes (long names, apps with 1 and 3
    replicas, TCP and UDP, a day of traffic) behind three local APIs.
    There's no gateway here, so Playwright put made-up `/routes/state`,
    `/lb/status` (live, then paused) and served certificates on top of
    the real answers. 48 checks pass: no console errors and no sideways
    scroll in both themes at 375, 768, 1280 and 1920 px; search, filters,
    pages and Back; keyboard open; app balancing dry run, apply, YAML and
    reset; custom weights and policy; edit, turn on, delete; add HTTP and
    TCP routes; test a URL and a port; tabs; app ports; a deployer without
    `routes.manage`. Migrate from NPM and certificate upload weren't
    changed (upload moved as is) and weren't driven.

- [x] **5. The traffic diagram.** A live picture of where requests go.
  - **One route** (its view from step 4): visitor → gateway (TLS, port) →
    route (rules, policy) → replicas or backends, grouped by node, → app.
    Health by colour and by icon or text, the share of traffic by line
    weight, standby and backup backends dashed, and draining, lost and
    asleep replicas told apart. When one fails, the picture shows traffic
    going to the others.
  - **All routes** (the top of the Routes tab, can be folded away): the
    gateway, routes and nodes. It has to stay readable with 200 routes:
    group the quiet ones, put the busy and broken ones first, and follow the
    list's search and filters. Picking something highlights its path and
    opens it.
  - Movement along the lines follows measured traffic; with no traffic it
    stands still, and with `prefers-reduced-motion` nothing moves. Routes
    that aren't measured say so.
  - Plain SVG and Svelte with a small layout function that has tests of its
    own. On phones it stacks top to bottom. The same facts are available as
    text to screen readers.
  - Updates keep their place: nothing jumps or flickers between polls.
    Polling stops while the tab is hidden.
  - Test with made-up states for each case above, then for real with
    `lb/bench/failover.sh up`: kill a replica's node under load and watch the
    diagram follow. `down` when finished.

  Notes:
  - **Files**, in `components/routes/`: `diagram.ts` (what each backend is
    doing, shares, which routes to show, coordinates; no drawing),
    `RouteDiagram` (one route), `RoutesDiagram` (all, on top of the list),
    `FlowLines` (the SVG lines and dots) and `SpotIcon`. The lines are SVG;
    the boxes are HTML at the same coordinates, for ellipses, links and focus.
  - **`npm test`** in `web/` is new, and runs in CI: Node's own runner on
    `*.test.ts`, no library. A tested module may only import types from
    `$lib`, since Node doesn't know that path.
  - **Shares** are split among the backends with `takes_traffic`, because the
    5-minute counts still include one that just failed. A backend that comes
    back therefore shows a small share that grows for 5 minutes.
  - **Nothing jumps:** all routes keep their slot between polls (`pick`), so
    one that breaks while drawn turns red where it is; one that wasn't drawn
    takes the quietest one's slot. Changing the filters sorts again. A lost
    replica keeps its place by its number.
  - `/routes/state` failing three times in a row now drops the old answer, so
    health reads "unknown" instead of looking live (`Routes.svelte`).
  - The list's search also finds node names, for "Show only its routes".
  - Backup backends don't exist (step 3), so only standbys are drawn.
  - Below 900 px (one route) or 720 px (all) it stacks top to bottom.
  - **Tested:** 88 browser checks with made-up states against a local API:
    every state, both themes at 375, 768, 1280 and 1920 px, 0, 5 and 200
    routes, hidden tab, reduced motion, keyboard. Then on the failover bed at
    60 requests a second with n2 killed: "failing" and 0% within 5 s, the
    others at 50% each, "lost" after about 2 minutes, healthy again once the
    node was back, and no box moved.
  - **Traps:** right after a node returns, the API can still say `lost` for a
    replica that's healthy and takes traffic; the diagram believes the
    traffic. In Playwright a flat SVG line is never "visible": wait for
    `state: "attached"`.

- [x] **6. Load balancer cards on the dashboard.** In the draggable grid,
  looking like the cards already there.
  - **Traffic:** requests over 24 hours with errors marked, the error rate
    and p95, and the busiest routes.
  - **Load balancer:** live, paused, reverted or safe mode, whether it runs
    what the routes say, backends healthy out of all, routes short of
    replicas, and the next certificate to expire. Each links to its place on
    the Routes page.
  - Failing backends and high error rates also count for the "Needs
    attention" list and the headline, without repeating what the alerts
    already say. A few errors on a quiet route are not a problem: pick a
    minimum and document it.
  - Hidden when the load balancer is off, as the Registry card is. With no
    traffic yet, say that instead of drawing an empty chart.
  - Saved layouts keep their order: new cards go in without moving or
    covering the others. Test with a layout saved before this step, plus
    dragging, resizing and reset.
  - Update `docs/dashboard.md`.
  - Start: `web/src/lib/components/Dashboard.svelte`,
    `web/src/lib/components/dashboard/`, `cmd/api/handlers/dashboard.go`.

  Notes:
  - **Files:** `cmd/api/handlers/dashboardlb.go` (the data and the attention
    rules), `dashboard/TrafficCard.svelte` and `BalancerCard.svelte`. All of
    it comes with `GET /api/dashboard` as `load_balancer`, left out when off,
    so `dashboard.view` is enough to see it.
  - **Attention:** one item per route. Many errors is 5 or more 5xx and 5% in
    5 minutes, as `manyErrors` in `util.ts` (change both together); 50% is
    "failed". Failing backends are left out when `replica-down` or
    `replicas-short` is open for the app, during a deploy, and for extra
    replicas on intermittent nodes. Errors are left out only when the alert
    says no replica is left.
  - The headline used to say "Everything is running." with alerts open. It
    now says how many are open when there's no item to name.
  - "Backends healthy out of all" counts those something checks, with "N more
    not checked" under it.
  - **Layouts:** still `layout.v3`. Cards a saved layout doesn't know go
    below it. Hidden cards now keep their place when others are moved;
    before, Registry went to the bottom. In `DEFAULT`, `y` is only an order,
    while a saved one is in rows: don't mix them.
  - **Tested:** the Go side with a fake gateway (off, unreachable, one
    backend down). The cards in a browser with made-up `/api/dashboard`
    answers on a local API: 80 checks over both themes, 375 to 1920 px, every
    state, links, a layout saved before this step, drag, resize, reload and
    reset. Not run against a real gateway.
  - **Trap:** Back to `#/` shows Apps, not the dashboard (from before this
    step): test with `#/dashboard`.

- [x] **7. `docktrine login`.** No more environment variables in shell files.
  - `docktrine login [url]` asks for an API key without showing it (with a
    link to the Account page), checks it against the server, and saves it in
    the user's config directory, readable only by them. `--key-stdin` for
    scripts; never a key as an argument. `logout` removes it, and `whoami`
    shows the server, the account and where the settings came from.
  - Order: flags, then `DOCKTRINE_API_URL` and `DOCKTRINE_API_KEY`, then the
    saved login. Existing setups and CI keep working as they are.
  - **A saved key only ever goes to the server it was saved for.** With
    another URL from a flag or the environment, it isn't used. Test this.
  - Several servers: logging in to another one keeps the first; a command
    switches between them and lists them.
  - Errors say what to do: not logged in, key refused or revoked, server
    unreachable. They name `docktrine login` instead of the variables.
  - `version`, `update`, `init` and the registry login use it too.
  - Docs: README, `docs/cli.md`, the Account page, `site/`, and the
    Docktrine skill if it's in this repository.
  - Tests run with a temporary `HOME` and both variables unset, so they never
    read or use a real login.
  - Start: `cmd/cli/commands/root.go`, `client.go`, `version.go`, `update.go`.

  Notes:
  - **Files:** `credentials.go` (the login file, which setting wins, the
    errors) and `login.go` (`login`, `logout`, `whoami`, `servers`, `servers
    use`). The file is `docktrine/login.json` in `os.UserConfigDir()`, 0600 in
    a 0700 directory; a file others can read is closed again with a warning.
    With both variables set it's never read.
  - **Where a key goes:** it's matched on scheme, host, port and path. Go
    forwards `X-API-Key` across redirects, so `apiClient` stops a saved key
    from following one to another origin. Keys from flags and variables still
    follow, as before. Make new requests with the key through `makeRequest`.
  - `login` finds the server with `/api/version` before asking for the key,
    and saves the https address when http redirects there. It doesn't use
    `DOCKTRINE_API_KEY`, and refuses `--api-key`.
  - After `logout` no other server is picked, so a deploy can't quietly go
    somewhere else.
  - **For step 8:** the installers now print `docktrine login <server>`, but
    don't offer to run it. The prompt reads the key from stdin and needs it to
    be a terminal, so from `curl | sh` run it with `</dev/tty`. In mintty
    stdin may be a pipe: it then says to use `--key-stdin`. To uninstall,
    `docktrine logout --all` removes the file; the empty directory stays.
  - `golang.org/x/term` is new, at v0.31.0: later ones need a newer `x/sys`.
  - The Docktrine skill isn't in this repository, so it still names the
    variables. Examples that call the API with curl keep
    `$DOCKTRINE_API_KEY`.
  - **Tested:** Go tests with a temporary home, then the built CLI against a
    local API: the hidden prompt and Ctrl-C on a real pseudo-terminal, a
    revoked key, `update`, `init` and the shell installer. The registry login
    ran against a fake `docker`. The Account page was checked in both themes
    at 375 to 1920 px. macOS and Windows were only compiled, and `cli.ps1`
    wasn't run.
  - **Trap:** `docktrine init` writes to the current directory: don't try it
    from the repository.

- [x] **8. One-command install, Git Bash included.** After it, `docktrine`
  works in a new terminal with nothing edited by hand.
  - **macOS and Linux:** when the directory isn't on `PATH`, add it to the
    right file for bash, zsh or fish, once, between markers, and say which
    file changed. `DOCKTRINE_NO_MODIFY_PATH=1` turns that off.
  - **All installers** end by offering `docktrine login` for this server,
    when there's a terminal to ask on (piped into `sh`, that's `/dev/tty`).
    Without one, print the command.
  - **Git Bash:** `curl -fsSL <server>/cli.sh | sh` works there instead of
    sending people to PowerShell. It installs the Windows build to the same
    place as `cli.ps1` and adds the same user `PATH` entry, so PowerShell,
    cmd and Git Bash share one install. Say to open a new window, and print
    the line that makes it work in this one.
  - **The CLI in Git Bash:** a hidden prompt may not work, because mintty
    isn't always a Windows console. Git Bash also rewrites arguments that
    look like paths (`--health /healthz` can arrive as
    `C:/Program Files/Git/healthz`): find every flag and argument this
    touches, and undo it or explain it. Also check colours, Ctrl-C in
    `logs -f`, `update` replacing a running `.exe`, and ARM64 detection.
  - **Uninstalling** is written down: the binary, the `PATH` entry, the saved
    login.
  - There's no Windows machine here: add a CI job on `windows-latest` that
    runs both installers, from Git Bash and from PowerShell, against a local
    server, then uses the CLI from each. On Linux, test bash, zsh, fish and
    plain `sh` in containers, and running the installer twice.
  - The Account page shows the command for PowerShell and Git Bash. Update
    README and `docs/cli.md`.
  - Start: `scripts/install-cli.sh`, `scripts/install-cli.ps1`,
    `cmd/api/handlers/cli.go` and its tests, `.github/workflows/ci.yml`.

  Notes:
  - **Files:** `scripts/install-cli.sh` (PATH, Git Bash, login offer),
    `scripts/install-cli.ps1`, and in `cmd/cli/commands`: `msys.go` (undoes
    Git Bash's rewriting), `mintty_windows.go` and `login.go` (the hidden
    prompt there).
  - **PATH:** one block per startup file, between `# >>> docktrine >>>`
    markers, replaced where it is when the directory changes. It isn't touched
    when its end marker is gone, under `sudo`, or for a shell the script
    doesn't know: it prints the line instead. On Windows the registry value is
    read unexpanded, so entries like `%USERPROFILE%\bin` survive; `cli.ps1`
    used to expand them.
  - **Login offer:** asked only on a terminal, and not when there's already a
    login for the server, `DOCKTRINE_API_KEY` is set, or `DOCKTRINE_NO_LOGIN=1`
    (new, for provisioning over `ssh -t`). The check ignores the variables, so
    a key for another server isn't sent to this one.
  - **Git Bash's rewriting** touches `routes add --health` and `--path`, and
    values in `secrets set`. They're undone with `cygpath -m /`. When the
    original can't be told (`/c/data`, `/bin/sh`, `/a:/b`), the command stops
    and names `MSYS_NO_PATHCONV=1`. IPv6 ranges, URLs and `name:/path` arrive
    intact. A new flag that takes a URL path needs `msysURLPath`.
  - **mintty:** stdin is a pipe with a `msys-...-pty` name there. The prompt
    hides typing with Git Bash's own `stty`. The CLI prints no colours, so
    there was nothing to fix there.
  - **Updating a running `.exe`:** a second update failed while a `logs -f`
    from before the first still ran. The old file now gets another name then,
    and later runs delete it.
  - `.gitattributes` keeps `.sh` files LF: built on Windows, the server would
    hand out a script `sh` can't read.
  - **Tested:** CI's `install-cli` job runs on `ubuntu-latest`,
    `windows-latest` and `windows-11-arm`, against a server built from the
    commit. Linux: bash, zsh, fish, `sh` and Alpine in containers, each twice,
    and the login offer on a pseudo-terminal. Windows: both installers from
    Windows PowerShell, PowerShell 7 and Git Bash, rewritten arguments, updates
    over a running `.exe`, and, with MSYS2's `expect` in a terminal like
    mintty's, the hidden prompt, Ctrl-C and the login offer. The Account page
    was checked in both themes at 375 to 1920 px.
  - **Not tested:** macOS, beyond compiling and a syntax check (the startup
    file it picks, for one), `cli.ps1`'s own login question, which needs a
    real console, and a real mintty window.
  - **Traps:** log lines of a cancelled Actions job can be missing, so a slow
    step looks like a hang at the wrong place: use `timeout-minutes`. On
    ARM64, Git Bash is emulated and some PowerShell cmdlets take 40 seconds to
    load from it; .NET calls don't. That runner's gcc only builds x64, so the
    server there is x64. `expect` drops `APPDATA` and `LOCALAPPDATA`.
