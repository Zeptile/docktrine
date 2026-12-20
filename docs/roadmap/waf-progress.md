# Web application firewall: progress

<!-- claude-steps: milestone=waf -->

Milestone 2. The design is in [waf.md](waf.md); this is the order to build
it in. One pull request per step, in order. Each step is done by one
session, which ticks its box in its own pull request and leaves short
handoff notes under it.

## Scope

- **In:** HTTP routes on the load balancer, custom and apps' routes; the
  API, CLI, MCP and UI; virtual patches; scanning images in Docktrine's
  registry.
- **Out:**
  - TCP and UDP routes: nothing to inspect once TLS passes through.
  - Inspecting response bodies: too slow for what it catches.
  - DDoS protection, CAPTCHAs, paid reputation feeds.
  - Rate limiting: a separate decision (open question in the design).

## Decisions

Change one only with the reason in the notes.

- **Our own handler on the Coraza library**, not the coraza-caddy module:
  `http.handlers.docktrine_waf` in `lb/docktrine`, on
  `github.com/corazawaf/coraza/v3` and the Core Rule Set from
  `github.com/corazawaf/coraza-coreruleset`. That gives us Coraza's error
  callback for events, and one compiled WAF per distinct setting shared by
  every route that uses it. If step 1 shows this can't work, fall back to
  coraza-caddy and say why.
- **Events like traffic:** the handler keeps recent events in a fixed-size
  ring in memory, read through the admin API
  (`GET /docktrine/waf/events?after=<seq>`); Docktrine polls it and stores
  them. Nothing is written to disk on the gateway.
- **Three modes per route:** `off`, `detect` (log only), `block`. A global
  default applies to routes that don't set one.
- **Upgrades change nothing:** the global default stays `off` on existing
  installs, and a route with the firewall off renders exactly as before,
  golden files included. New installs default to `detect`.
- **Docktrine's own routes** (UI, API, registry) start `off`: registry
  pushes and API bodies would trip the Core Rule Set. They can be turned on.
- **Paranoia level 1** by default, 1 to 4 per route.
- **The body limit is a setting,** global with a per-route override:
  how much of a request body is inspected, and what happens past it.
  Docktrine suggests a value from the gateway's memory and CPUs (it reads
  them already, as for node usage), using the costs measured in step 1;
  the suggestion is shown next to the setting, never applied by itself.
  Past the limit: bodies of upload types (`multipart/form-data`,
  `application/octet-stream`) are passed on, inspected up to the limit;
  JSON, form and XML bodies are refused with a 413 in block mode, and
  logged in detect. Each case can be changed. The event says which.
- **Every firewall change is a load balancer config change:** preview,
  config history, rollback and audit log, like any route change.
- **Permissions:** `routes.view` to see events, `routes.manage` to change
  settings and exclusions, per route as for routes today.

## For every step

- Before the pull request: `go vet ./... && go test ./...`, the module's
  tests (`go test -mod=mod -race ./...` in `lb/docktrine`) and, when `web/`
  changes, `npm test` and `npm run build`.
- When the gateway's image changes: build it and run `lb/test-gateway.sh`.
- Pin new Go modules, GitHub Actions and images as the others are. The
  Security workflow has to pass.
- Docs change in the step that changes the behaviour. If the step shows
  the design is wrong or incomplete, update [waf.md](waf.md) in the same
  pull request and say so in the notes.

## Steps

### Detect

- [x] **1. Coraza in the gateway's image.** Nothing renders it yet.
  - The `docktrine_waf` handler in `lb/docktrine`: mode, paranoia level,
    body limit and what to do past it (per content type), exclusions
    (rule ID, optionally a path prefix). One WAF is built per distinct
    setting and shared.
  - The Core Rule Set embedded, at a pinned version. Response body
    inspection off.
  - Events through the error callback into a ring (start with 10,000):
    time, route ID, client address, method, host, path, rule ID, message,
    what matched (the variable and a truncated value), severity, and
    whether it was blocked. Never the full body or any header values
    beyond what matched. Read through `GET /docktrine/waf/events`.
  - Tests: an SQL injection, a path traversal and a remote command probe
    are seen; ordinary requests (forms, JSON, file uploads) are not.
    Detect never changes the response.
  - Measure with `lb/bench`: added latency per request, memory per
    distinct WAF, and memory and CPU per in-flight request at body sizes
    from 16 KiB to 8 MiB, on the gateway image. Write the numbers in
    `lb/README.md`: step 2's suggestion is built from them.
    If they are too high for a small gateway, stop and say so in the notes.
  - Coraza in `lb/Dockerfile`'s version args, with a check that it matches
    `lb/docktrine/go.mod`.
  - **Notes (step 1):**
    - Built: `lb/docktrine/waf.go` (handler), `events.go` (ring and
      `GET /docktrine/waf/events`), tests in `waf_test.go`,
      `lb/bench/bench-waf.sh` (+ `addWAF` in `lb/bench/main.go`: `WAF=detect`
      injects the handler, since rendering doesn't yet). `GET
      /docktrine/state` now says `"waf": true`: step 2 can gate rendering on
      it, as `tiers`. Settings and events are documented in `lb/README.md`.
    - Versions: Coraza v3.8.2, CRS from `github.com/corazawaf/coraza-coreruleset/crs/v4`
      v4.31.0 (the newer module path; the old `/v4` stops at 4.25).
      `CORAZA_VERSION`/`CRS_VERSION` in the Dockerfile are xcaddy `--replace`s,
      checked by `TestVersionsMatchDockerfile`. Image +8 MB.
    - Decisions: the error callback finds the request through the
      transaction's context (`experimental.Options`). One event per matched
      rule, sharing a `request_id`; the anomaly rules (949, 980) aren't
      events, they set `would_block` on the others. A body `over_limit`
      refuses is an event with rule 0 and `over_limit: "refuse"`. `mode` is
      part of the WAF's key, so detect and block routes don't share a WAF.
      `over_limit` is `{uploads, others, upload_types}`; upload types are
      added to CRS's allowed content types and inspected with the RAW body
      processor (CRS otherwise parses them as forms: false positives on any
      binary). A truncated body skips the parse-error rules (200002/3/5).
      `SecRxPreFilter On` (experimental in Coraza, safety-tested by them on
      CRS's attack corpus): halves body inspection CPU.
    - **Costs are high for text bodies** (lb/README.md "What it costs"):
      +0.4 ms CPU a GET is fine, but ~3 us CPU per byte of argument text and
      ~170 us per field. At the 128 KiB default a text body costs ~0.4 s of
      CPU. Not a stop (it's bounded by the body limit), but step 2's
      suggestion must come from CPUs first (e.g. 16-32 KiB on 1-2 CPUs), and
      waf.md now says so. Consider capping inspections in flight at the CPU
      count (an open question in waf.md).
    - For step 2/6: `SecArgumentsLimit 1000` fires rule 200005 on JSON with
      more than 1,000 fields (every JSON body of 16 KiB+ in the bench): a
      false positive for bulk APIs in block mode. Make it part of the
      settings, or treat it like the body limit.
    - Traps: `httptest.NewRequest` (and HTTP/2) has no `Content-Length`
      header, which trips CRS 920180; the handler adds it from
      `r.ContentLength`. Events' `value` is after the rule's transformations
      (e.g. `127.0.0.1 cat/etc/passwd`). Streaming request bodies (gRPC,
      long uploads) are read up to the limit before the backend sees a
      byte: a full-duplex stream would stall until then. Trailers aren't
      inspected. The admin socket needs `--user 0` from a curl container.
      Memory numbers in the image include uncollected garbage; the per-WAF
      figure is from an in-process test with `runtime.GC()`.

- [x] **2. Firewall settings on routes.**
  - Model, migration and validation: `firewall: {mode, paranoia,
    body_limit, over_limit, exclusions}` on a route, and the global
    defaults in the load balancer's settings. Refused on TCP and UDP
    routes, with a clear message.
  - The suggested body limit for the gateway: from its memory, CPUs and
    step 1's numbers, sized so that a burst of in-flight requests at the
    limit stays within a small share of memory. Returned with the settings,
    with the reason in words ("2 GB, 1 CPU: 256 KiB").
  - Rendered into the route's handlers after `docktrine_traffic` and before
    the proxy. Golden files for each mode; unchanged for routes without it.
  - API: read and change it with the route, and the global default.
    `--dry-run` shows the config change.
  - **Notes (step 2):**
    - Built: `internal/lb/firewall.go` (`Firewall`, `ValidateFirewall`,
      `EffectiveFirewall`, `renderWAF`, `SuggestBodyLimit`), `Route.Firewall`
      (column `lb_routes.firewall`, NULL = follow the default) and
      `Settings.Firewall` (`lb_settings.firewall`). API: the route's
      `firewall` in POST/PUT `/routes`, `PUT /routes/{id}/firewall` (only the
      firewall, `?dry_run`, audit `route.firewall`, routes.manage), and
      `firewall` + `?dry_run` on `PATCH /lb/settings`;
      `GET /lb/settings` adds `firewall_suggestion`. Route plans now carry
      `firewall`: what the route runs after the change. Docs in
      `docs/routes.md` ("The firewall"); `docs/firewall.md` is step 5's.
    - Decisions: a route's fields override the default's one by one; `{}`
      or `null` follows it. The default has no exclusions. Upgrades: the
      migration's column default is `{"mode":"off"}`, `DefaultSettings()`
      says detect, so only a new install (no `lb_settings` row) gets detect.
      Docktrine's own routes are off unless they set a mode (in
      `EffectiveFirewall`, not stored); their setting survives the restart
      rewrite (`ReplaceLBSystemRoutes` keeps it by name). SaveRoute still
      refuses system routes, so they go through `/routes/{id}/firewall`.
      Generated routes are refused there: they follow the default until
      step 9 (whose manifest key should write `Route.Firewall` on deploy).
      A PUT of a route without `firewall` keeps the old one (as `enabled`).
      Redirect routes can't turn it on and never render it.
    - Rendering: inside the subroute, after IP refusals, basic auth,
      `request_body` and response headers, just before `encode` and the
      proxy, so refused requests aren't inspected. All values are rendered
      explicitly. Only when `GET /docktrine/state` says `"waf": true`
      (`Settings.WAF`, like `Tiers`); otherwise routes render without it and
      saving one warns `FirewallUnused` (`NoWAF` on the gateway manager).
      Every existing golden file is byte-identical; `TestRenderFirewallOff`
      checks `full` with the default off, an old image, and `{}`.
    - The suggestion differs from the checklist's example: 16 KiB a CPU
      (about 50 ms of CPU for a text body at the limit), lowered by memory
      (64 in flight at 5x within a tenth), a power of two from 8 KiB to
      1 MiB. "2 GiB, 1 CPU: 16 KiB", not 256 KiB: step 1's numbers. Read
      from the gateway's Docker (`Info`, cached 10 min). waf.md says so.
      The default body limit stays the handler's 128 KiB.
    - Tested: unit tests (validation, merge, suggestion, migration from a
      DB without the columns, system routes keeping theirs, SetRouteFirewall,
      the image capability check); `lb/test-render.sh` with the new
      `TestAgainstCaddyFirewall` on the real image: SQLi logged in detect,
      403 in block, nothing on off and system routes, exclusion of 942100
      holds while other rules still fire, JSON over 1 KiB → 413 and an
      upload passed. A throwaway API on 3999 for each endpoint and the
      audit log. The `lb/docktrine` module tests were not run again this
      step (the module is unchanged).
    - For step 3: events carry `route` as the route ID string. Step 4/5: the
      UI and CLI can show `firewall_suggestion.reason` as it is, and use the
      plan's `firewall`. Step 6: `SecArgumentsLimit` (rule 200005 on big
      JSON) is still not a setting. Trap: `lb_settings` rows made by
      `SetLBDNSToken`'s bare insert get the column default (off).
      A new audit action needs its wording in `web/src/lib/audit.ts`, or the
      web job's `audit.test.ts` fails (it did for `route.firewall`).

- [x] **3. Storing events.**
  - Docktrine polls each gateway's events, stores them in a `waf_events`
    table, and keeps 14 days or 100,000 rows, whichever is less (both
    settings). A restarted gateway (sequence going back) is handled.
  - API: list events with filters (route, environment, rule, client,
    action, time) and counts grouped by rule, route or client.
  - The event links to the route and to the environment's logs at that
    time.
  - **Notes (step 3):**
    - Built: `waf_events` + `waf_event_cursors` (`internal/database/waf_events.go`),
      `pollEvents` in `RunTraffic`'s 10 s loop when the state says `waf`,
      pruned every minute. API: `GET /firewall/events` (pages with `before`)
      and `/firewall/events/counts?by=`; retention is `firewall_events:
      {days, events}` on `/lb/settings`. Docs in `docs/routes.md`.
    - Decisions: `action` is `blocked`, `would_block` or `logged`. Rows keep
      `route_id` and its `environment_id` at storage time, no foreign key;
      visibility is `visibleRoutes`'s, so deleted routes' events need
      routes.view. Restart = new `started`: re-read from seq 0, deduped by
      `UNIQUE(gateway, started, seq)`. Counts add distinct `requests`.
    - Links are API paths; `GET /apps/:app/:env/logs` now takes
      `since`/`until`. Step 4 maps them to pages; step 5 can add
      `--since/--until` to `docktrine logs`. 100,000 rows ≈ 40 MB.
    - Tested: unit tests, and `TestWAFEventsAgainstDocker` in
      `lb/test-gateway.sh`. Trap: new installs default to detect, so test
      routes are inspected unless set off.

- [x] **4. The Firewall page.** <!-- step: parallel -->
  - One entry in `web/src/lib/nav.ts`, under Traffic.
  - The global default, each HTTP route's mode, and the event log with the
    filters and groupings from step 3. A route's page shows its own
    events and its setting.
  - Turning it on shows the config change first, as other route changes do.
  - Drive it with Playwright: turn a route to detect, send an attack with
    curl, see the event appear.
  - **Notes (step 4):**
    - Built: `#/firewall` (nav entry under Traffic, `ShieldHalf`; visible with routes.view everywhere or apps.view) in `web/src/lib/components/Firewall.svelte`, pieces in `components/firewall/`: `FirewallForm` (default or one route; Check = dry run, then Apply), `EventLog` (list or counts by rule/route/client, filters), `RouteFirewall` (section on a route's page), `util.ts` (+ tests).
    - `firewall/util.ts` `effective()` mirrors `lb.EffectiveFirewall` (system routes off unless they set a mode). Change one, change the other.
    - The default's "config change" preview is client-side: `PATCH /lb/settings?dry_run` returns only settings, so the form diffs each route's effective firewall under the old and new default. Clearing a field on the default sends `paranoia: 0`, `body_limit: 0` and `over_limit: {uploads: "", others: ""}`: the PATCH merges into the stored default, so leaving a key out would keep the old value.
    - Generated (apps') routes show "from deploys" and no Change button (API refuses them until step 9).
    - Page filters live in the hash (`#/firewall?route=&rule=&client=&action=&window=1h|24h|7d|&by=rule|route|client`); 24h is the default window and isn't written.
    - Event links: `/api/routes/N` → `#/routes/N`; logs → `#/apps/a/e/logs?since=&until=`. App.svelte now keeps the query on environment pages; LogsPanel takes `since`/`until` (no follow, tail 1000). That logs view was only unit-tested (the test routes were custom, with no environment).
    - Testing trap: the API can't run natively with the gateway: the admin socket is `/run/docktrine-lb/admin.sock`. Run a static API build (`go build -tags netgo,osusergo -ldflags '-linkmode external -extldflags -static'`) in busybox with `--network host`, `-v docktrine-lb-admin:/run/docktrine-lb`, the Docker socket, and `DOCKTRINE_LB_NETWORK=<bridge>` so the gateway doesn't take host :80/:443; curl the gateway's container IP. Root-owned files under `dist/` then break `go ./...`: remove them with a container.
    - Port 3999 was taken by a leftover API from another session (cwd /tmp/claude-1001/waf3, deleted). I used 3994 and Vite on 5179, and left it running.
    - Auth: the header is `X-API-Key`, not Bearer. `create-key` prints log lines before the key on stdout.

- [x] **5. CLI, MCP and docs.** <!-- step: parallel -->
  - `docktrine waf` (status, events, set), and `--firewall` on
    `routes add` and `routes set`.
  - MCP tools to read events and change a route's mode, with the same
    permissions.
  - `docs/firewall.md` (what it does, modes, reading events, false
    positives), linked from `docs/routes.md` and in `site/site.js`'s nav.
    Update `docs/cli.md` and `docs/mcp.md`.
  - **Notes (step 5):**
    - Built: `docktrine waf` (status, events, set) in `cmd/cli/commands/waf.go`; `--firewall` on `routes add` and a new `routes set <id|name>` (firewall only for now). MCP `firewall_events` (with `by` for counts) and `set_route_firewall`; `get_logs` (MCP) and `docktrine logs` now take `since`/`until`. Docs: `docs/firewall.md`, linked from routes.md, cli.md, mcp.md, `site/site.js`, `web/src/lib/docs.ts` and `guides.go` (embed).
    - `routes set` didn't exist before; it's a stub for settings changes, only `--firewall` (mode only, keeps the rest of the route's firewall). `waf set <route>` reads the route's firewall and merges flags, since `PUT /routes/{id}/firewall` replaces it whole. `--mode default` / `--firewall default` clears the mode; `--reset` sends null.
    - MCP `set_route_firewall` takes the whole firewall object (the API replaces it): the description tells the model to send exclusions back. A new MCP tool needs a line in `cmd/api/permissions_test.go`'s `mcpTools` or `TestMCPToolsMatchTheirEndpoints` fails.
    - `--since/--until` accept RFC 3339, local "2006-01-02 15:04", Go durations and `Nd` days (`parseTimeFlag`).
    - Left for others: routes.md's firewall section still says "For now it's set through the API" and "read them through the API": left alone to avoid colliding with step 4; whoever merges last should point it at the Firewall page / `docktrine waf`.
    - Traps: `go test -mod=mod` in lb/docktrine rewrites its go.mod (revert it). Port 3999 was taken by the parallel session; used 3997. Events were seeded into the DB for the CLI test (gateway → DB was step 3's `TestWAFEventsAgainstDocker`).

### Block

- [x] **6. Block mode.**
  - A blocked request gets a 403 with a short page (or JSON for
    `Accept: application/json`) that shows a request ID, matching the event.
  - Before switching a route to block: how many of its requests in the
    last 7 days would have been blocked, by rule, so you see what breaks.
  - Tests through the real gateway image: blocked, logged, and other
    routes unaffected.
  - **Notes (step 6):**
    - Gateway: `refuse()` in `lb/docktrine/waf.go` writes the 403/413 itself (no more `caddyhttp.Error`, so no Caddy error routes involved): HTML page, or JSON when Accept mentions json and not text/html; `X-Request-Id` header = Coraza's `tx.ID()` = the events' `request_id`.
    - Preview: `RoutePlan.block_preview` (`deploy.BlockPreview`), filled in `firewallPlan` when a change turns a route's *effective* mode to block from something else, for SetRouteFirewall and SaveRoute alike. It counts stored `would_block` events of the last 7 days (`BlockPreviewDays`): total distinct requests, and by rule (a request is in each rule it matched). It can't see time spent `off`.
    - Shown in the UI's Check (FirewallForm, `data-testid="block-preview"`, links to `#/firewall?route=N&action=would_block&window=7d`), in `routes`/`waf set --dry-run` (printRoutePlan) and described in MCP `set_route_firewall`.
    - Not done: the global default switching to block has no preview (its preview is client-side; it could call `/firewall/events/counts?by=route&action=would_block` per route). `docs/docs.go` (swagger) wasn't regenerated: no `swag` here, and earlier WAF steps didn't either.
    - Test: `TestWAFBlockAgainstDocker` (in `lb/test-gateway.sh`'s first phase) runs block, detect and off routes side by side on the real image. It restarts the gateway when done: the ring outlives each test's database, and `TestWAFEventsAgainstDocker` (cursor 0) failed on its leftover events.
    - Traps: a native API on 3993 with Vite 5178 was enough for the UI (dry runs don't need the gateway); seed `waf_events` with sqlite3. Port 3999 was taken by another session's API.

- [x] **7. Exclusions from an event.** <!-- step: parallel -->
  - From an event: allow this rule on this route, or on this path prefix.
    Shown as a config change before it applies, in the config history and
    audit log, and revertible.
  - Listed and removable on the route's page, the CLI and MCP.
  - **Notes (step 7):**
    - Built: `POST`/`DELETE /api/routes/{id}/firewall/exclusions` (`{rule, path}`, `?dry_run`) on `deploy.ExcludeFirewallRule`, which merges into the route's firewall and goes through `SetRouteFirewall` (same plan, config history, revert). Audit actions `route.firewall.exclude` / `route.firewall.include` with `rule`/`path` in the detail (labels in `web/src/lib/audit.ts`).
    - Why endpoints rather than client-side PUT: no lost update of the rest of the firewall, a clear audit action, and simple MCP tools. Adding an existing exclusion is `action: none`; removing a missing one is a 400 (exact rule+path match).
    - MCP: `add_firewall_exclusion`, `remove_firewall_exclusion` (listed via `get_route`). CLI: `docktrine waf exclude <route> <rule>[:/path] [--remove] [--dry-run]`, `docktrine waf exclusions <route>`; `waf set --exclude/--include` still works.
    - UI: `firewall/ExclusionForm.svelte` (Check → Apply drawer). EventLog shows "Allow this rule…" when `manage` and the event's route is `settable` (not apps' routes, not rule 0); the prefix defaults to the event's path without its query (`exclusionPath`). RouteFirewall lists "Rules turned off" with Remove.
    - Not done: apps' (generated) routes can't have exclusions (they follow the default); step 9 (routes in docktrine.yaml) is where they'd get them. No "exclude" from the `--by rule` grouped view.
    - `TestWAFBlockAgainstDocker` now also turns off the rules that blocked a request under /search on the real image: 200 under /search, 403 elsewhere. A rule exclusion alone doesn't unblock a CRS attack: the other rules' anomaly score still blocks, so exclude every rule of that request.
    - Traps: `lb/test-gateway.sh` uses fixed `lb-gw-*` names, so two sessions running it collide (network exists / containers removed by the other's cleanup). I ran a copy with `p=lb-s7` and `docktrine-lb:s7-*` tags. Port 3999 was taken; API on 3994. The worktree's Playwright browsers matched `~/prod/trip-advisor/node_modules/playwright` (1.65), not a fresh install.

- [x] **8. Alerts and the dashboard.** <!-- step: parallel -->
  - Alerts for a spike of blocks on a route, and for one client hitting
    many routes. Both resolve by themselves.
  - The dashboard's attention list and traffic panel show blocks.
  - **Notes (step 8):**
    - Alerts: `gateway.wafAlerts` (internal/lb/gateway/waf_alerts.go) runs every minute in RunTraffic, next to pruneEvents, from the stored events only (no gateway call), so it works and resolves even while the gateway is down. Kinds `waf-blocks` (subject = route name) and `waf-client` (subject = client address) are in `gateway.AlertKinds`: resolved when the LB is off, and `/api/alerts` shows them only with routes.view everywhere (not per route; a later step could filter waf-blocks by route).
    - Thresholds: window 10 min; spike = ≥20 blocked requests and ≥5× the route's average window over the previous 24h; an open spike holds until half that (no flapping). Client = events of any action on ≥5 distinct routes (events with no route don't count). Counts are distinct requests (gateway+request_id), not events.
    - Dashboard: open waf alerts become "Needs attention" items (kinds `blocks`, `waf-client`, links to `#/firewall?...&window=1h`), and the dashboard's Alerts section filters out `waf-*` kinds so they aren't shown twice. Traffic: `blocked`/`blocked_total` per hour and `busiest[].blocked`; blocked requests are drawn inside each hour's bar (traffic is counted before the WAF handler, so they're part of requests, as 4xx).
    - New DB helpers: `WAFBlockedSteps`, `WAFClientsOnRoutes` (internal/database/waf_events.go).
    - Real test: `TestWAFBlockAgainstDocker` now also sends 20 more attacks and checks the waf-blocks alert opens and resolves.
    - Trap: `lb/test-gateway.sh` uses fixed `lb-gw-*` names; a parallel session's run deleted `lb-gw-net` mid-run (exit 125). Rerun when nobody else is running it.
    - Trap: `./api invite <user>` (not invite-admin; an unknown arg just starts the server on :3000). For a throwaway API with the LB on, set `DOCKTRINE_LB_DOCKER_HOST=unix:///nonexistent.sock` so it never touches the real `docktrine-lb` container; the dashboard still shows LB panels (Status says live).
    - Trap: `go test -mod=mod` in lb/docktrine rewrites its go.mod (+155 lines): `git checkout` it after.
    - Not done: the swagger docs (docs/docs.go) weren't regenerated (no `swag` here, as in earlier steps).

- [x] **9. Apps' routes in `docktrine.yaml`.** <!-- step: parallel -->
  - A `firewall:` key per hostname (mode, paranoia, exclusions), applied on
    deploy, and shown on the environment's page. Document it in
    `docs/manifest.md`.
  - **Notes (step 9):**
    - Built: `http.firewall` in docktrine.yaml (`manifest.FirewallOptions`: mode, paranoia, body_limit as a size, over_limit, exclusions; `.LB()` converts and runs `lb.ValidateFirewall`). The deploy's lbRouter writes it on the generated route's `Route.Firewall` (nil when unset: follows the default); a hostname moved from NPM brings it along (`move.go`, `currentHTTPOptions` now returns it too). Docs: `docs/manifest.md` "The firewall".
    - Decision: under `http:`, not a key on each hostname. All an environment's hostnames share one generated route (`app/env`), so "per hostname" would have meant splitting routes; the doc tells users to use another environment for different settings. waf.md said nothing about the manifest, so it wasn't changed.
    - Deploy log: `Firewall: <now> (docktrine.yaml|the load balancer's default); it was <before>` only when the effective firewall changes; turning block on also logs the 7-day block preview (`logFirewallChange` in `internal/deploy/appfirewall.go`).
    - Environment page: `GET /apps/:app/:env` now has `firewall: {route_id, firewall (effective), from: docktrine.yaml|default, unused}`; shown under Hostnames (`data-testid="env-firewall"`) with an Events link to `#/firewall?route=N`.
    - Apps' routes are still refused by `PUT /routes/{id}/firewall`, now with a message pointing at http.firewall. For step 7 (exclusions from an event): on a generated route an exclusion can't be saved through the API, since the next deploy rewrites it; the UI should show the YAML to add to docktrine.yaml instead (or step 7 must decide another store).
    - Not done: `docktrine init`'s template doesn't mention firewall; swagger (`docs/docs.go`) not regenerated, as in earlier steps.
    - Testing trap: a native API with `router=lb` needs the setting written with sqlite3 (`INSERT INTO lb_settings (id, router, firewall) VALUES (1,'lb','{"mode":"detect"}')` on a fresh DB: PATCH refuses without /run/docktrine-lb); deploys then succeed with routes pending, enough to test the route and page. The login page needs the key typed into the form (localStorage alone didn't sign in). Playwright lives in ~/prod/trip-advisor/node_modules. Port 3999 was taken again; used 3989.

### Known CVEs

- [x] **10. Virtual patches.**
  - A patch set format, in `lb/patches/`: each patch has an ID, its CVE,
    affected software and versions, its rules, its sources (advisory,
    request templates or rules it was drawn from, with their licences) and
    tests: requests that must be caught, and look-alikes that must pass.
  - A harness, `lb/patches/test`, that runs every patch against the
    `docktrine_waf` handler: its own tests, plus a shared corpus of
    ordinary traffic (forms, JSON APIs, uploads, common frameworks' assets)
    that no patch may catch. CI runs it.
  - Bundled in the gateway's image with a first set of well-known,
    exploited CVEs whose requests have a clear shape (for example Next.js
    CVE-2025-29927's `x-middleware-subrequest` header). Each one checked
    against its advisory, not written from memory.
  - On for every route not `off`, following its mode. Each can be turned
    off per route. Events name the patch and CVE.
  - **Notes (step 10):**
    - Format: `lb/patches/VP-NNNN/{patch.json,rules.conf}` (README there). Rule IDs are 3000000+100N..+99 per patch, checked on load. First set: VP-0001 Next.js CVE-2025-29927, VP-0002 Log4Shell, VP-0003 Spring4Shell, VP-0004 Apache httpd CVE-2021-41773/42013, VP-0005 PHP-CGI CVE-2024-4577; checked against the advisories and nuclei templates (MIT). KEV status wasn't confirmed (NVD pages didn't render for the fetcher), so no patch claims it.
    - Handler: reads the patches from disk (`/usr/share/docktrine-lb/patches`, `DOCKTRINE_LB_PATCHES` overrides) once, at the first WAF Provision; a bad patch fails provisioning. They go before the CRS include; `patches_off` is part of the WAF key. Events get `patch` and `cve`, and the message is prefixed `Virtual patch VP-N (CVE): `. Docktrine doesn't store `patch`/`cve` as columns yet: the message carries them (a later step could add columns/filters).
    - Harness: `lb/docktrine/patches_test.go` (block, detect, turned off, corpus `lb/patches/corpus/ordinary.json`), so CI runs it with the module; `lb/patches/test` is a wrapper using `-modfile` on a copy, so it doesn't rewrite go.mod. Requests are parsed with `http.ReadRequest`, so a target Go refuses (CVE-2021-42013's `%%32%65`: 400 before any handler) can't be a test.
    - Docktrine: `lb.Firewall.PatchesOff` (routes only, validated against `lb/patches` embedded in the root module: `patches.List/Known`), manifest `http.firewall.patches_off`, `GET /api/firewall/patches` (signed in), CLI `waf patches` and `waf set --patch-off/--patch-on`, MCP `list_firewall_patches`, checkboxes in the route's firewall form.
    - Decision: bundled in the image as the checklist says; waf.md said "fetched and signed": updated it, signed updates stay for step 11 (they'd push patches in the config instead of reading the image's files).
    - Found: CRS 4.31's 920450 (restricted headers) already refuses `x-middleware-subrequest`, so a route with VP-0001 off still gets 403 in block (see TestAgainstCaddyFirewall).
    - Trap: `lb/.dockerignore` keeps the harness, corpus, README and the Go files out of the image; a new file type in lb/patches needs a line there.
    - Trap: any change to lb/Dockerfile runs the Security workflow's image scan on the PR. milestone/waf lacked main's `apk upgrade` fix (b761289, busybox CVE-2026-124747), so it was cherry-picked here. Scanning locally can't confirm the fix: Alpine's aarch64 index still has busybox r9 (x86_64 has r13), so trust CI's amd64 scan.

- [x] **11. Patch updates without a release.** <!-- step: parallel -->
  - Merging a change to `lb/patches/` publishes a new set: a workflow
    builds it, runs the harness, signs it and attaches it to a
    `patches-<date>` GitHub release. The signing key is a repository
    secret; only that workflow can use it.
  - Docktrine fetches the newest set, checks its signature against a key
    in the binary, and applies it as a config change. Offline installs
    keep the bundled set.
  - The Firewall page shows the set's version and what changed. A bad set
    is refused, never half-applied.
  - Document the flow in `docs/releasing.md`.
  - **Notes (step 11):**
    - **Signed sets:** `lb/patches/set.go` (format 1: `{format, version, patches:[{...Patch, rules}]}`; versions `YYYY-MM-DD[.N]`; ed25519 over the exact bytes of `patches.json`, `.sig` = base64), `keys.go` (trusted public keys), `cmd/patchset` (build/sign/verify/next-version/keygen). `.github/workflows/patches.yml` publishes `patches-<version>` releases with `--latest=false` (install.sh/self-update follow releases/latest).
    - **Setup still needed (user):** the `patches` environment (main only) with secret `PATCHES_SIGNING_KEY`. The private key for the public key in `keys.go` is in this directory, `patches-signing-key.txt` (mode 600, base64 seed): `gh secret set PATCHES_SIGNING_KEY --env patches < patches-signing-key.txt`, then delete the file. Until then the workflow's publish job fails at "Sign it".
    - **Gateway:** new Caddy app `docktrine_patches` (`lb/docktrine/patchset.go`) replaces the bundled set for every WAF in that config; the WAF key includes the set's hash; `inspection.set` replaced the global `loadedPatches` for event attribution. `/docktrine/state` now says `patch_sets: true` and `patch_set: <version|bundled>`. Patch rules are now limited to SecRule/SecAction/SecMarker (both in the handler and in `Set.Validate`).
    - **Docktrine:** `lb_patch_sets` table (newest `applied` row = current; `refused` rows block retrying that version). `gateway.Manager.UpdatePatches` (patchsets.go): fetch newest via GitHub releases API → verify → `Apply(ctx, "patches:<v>")`; an `AdminError` marks it refused and re-pushes. Rendered (`lb.Settings.PatchSet`) only when the image reports `patch_sets` and some route renders a WAF, so firewall-off goldens are unchanged. Loop: 2 min after start, then every 6 h; `DOCKTRINE_PATCH_UPDATES=off`, `DOCKTRINE_PATCH_RELEASES=<url>`.
    - **API/UI/CLI:** `GET /firewall/patch-set`, `POST /firewall/patch-set/check` (routes.manage, audit `lb.patches.check`; the background apply audits `lb.patches.apply` as system). Firewall page section `PatchSet.svelte`; `docktrine waf patches [--check]`. MCP: only list_firewall_patches' description changed; no MCP tool for the set or check.
    - **Not done / for later:** installs get a new patch straight in the route's mode (waf.md's "detect first, block after a few days" promotion isn't built: step 14's). If Apply fails with an unreachable gateway the set stays `applied`; if the gateway later refuses it, nothing marks it refused (instance shows refused). A tampered DB row is ignored (bundled used, warning logged) but `GET /firewall/patch-set` still shows its version.
    - **Trap:** GitHub's releases.atom (self-update notices) lists only the 10 newest releases, patch sets included: >10 sets after a Docktrine release would hide it (noted in docs/releasing.md).
    - **Trap:** the shell has `DOCKTRINE_API_URL`/`DOCKTRINE_API_KEY` set to the real server; they override a CLI login file. Run the test CLI with `env -u DOCKTRINE_API_URL -u DOCKTRINE_API_KEY`.
    - **Testing:** a native API can't reach a gateway (fixed admin socket path), so the UI was tested with rows written to `lb_patch_sets` (signed with the real key) and Check now showing "unsupported"; the real apply/refuse path is `TestPatchSetAgainstDocker` in lb/test-gateway.sh.

- [x] **12. Patch candidates.** <!-- step: parallel --> Deterministic: no model anywhere in
  Docktrine or its CI.
  - Docktrine builds a list of candidate CVEs, daily, from open sources:
    - [CISA KEV](https://www.cisa.gov/known-exploited-vulnerabilities-catalog)
      (exploited in the wild; JSON feed),
    - [EPSS](https://www.first.org/epss/) scores (how likely exploitation
      is soon),
    - [OSV](https://osv.dev/) / the GitHub Advisory Database for affected
      packages and versions.
  - Keeps the CVEs reachable over HTTP in software people self-host (web
    frameworks, CMSs, catalog apps, admin panels), not covered by a patch
    yet, and not already skipped. CVEs found in this install's images
    (step 16) come first once scanning exists.
  - For each, links the request shape from open rule sources:
    [nuclei-templates](https://github.com/projectdiscovery/nuclei-templates)
    (MIT: the exploit request for thousands of CVEs) and
    [Emerging Threats Open](https://rules.emergingthreats.net/) HTTP rules
    (check each rule's licence: only the BSD-licensed range is usable).
  - Read through the API, `docktrine waf candidates [--json]` and an MCP
    tool: the advisory, versions, scores, the templates and rules found,
    and their licences. Tests with recorded feeds, no network. Offline
    installs show none.
  - **Notes (step 12):**
    - PR #124. New `internal/wafcandidates` (Build, Rank, Visible), tables `waf_candidates` (one row, list as JSON) and `waf_candidate_skips`; `GET /api/firewall/candidates` (routes.view, `?cve=&limit=`), skips POST/DELETE (routes.manage, audited `firewall.candidate.skip/unskip`); CLI `waf candidates [CVE]`, `skip --reason`, `unskip`; MCP `list_patch_candidates` (default limit 20), `skip_patch_candidate`.
    - Feeds: KEV JSON, EPSS daily CSV.gz (epss.empiricalsecurity.com), nuclei `cves.json` (one line per template), ET `emerging.rules.tar.gz` (suricata-7.0.3), OSV `/v1/vulns/<CVE>`, then its GHSA aliases for packages (CVE records only carry NVD CPE ranges). KEV, EPSS and nuclei are required; ET and OSV are optional.
    - Selection: in KEV, or EPSS >= 0.9 (`MinEPSS`), AND a nuclei `http/` template or an ET rule with `flow:...to_server` (`to_client` rules are client exploits). Vendor/product deny lists live in candidates.go. Covered and skipped are filtered at read time, not build time. Real run on 2026-12-19: about 510 candidates, first build 14 s; OSV answers are reused for 7 days (`OSVAt`), so rebuilds take 2 s.
    - ET licence: LICENSE says 2000000–2799999 is BSD, but 2100000–2103999 is renumbered Snort GPL, so it's excluded (`etBSD`).
    - Scheduler: `StartWAFCandidates` first runs 30 s after start, then checks hourly. Rebuilds every 24 h, or 3 h after a failure. `DOCKTRINE_WAF_CANDIDATES=off` disables it.
    - Step 11 merged: "covered" in `ListWAFCandidates` now uses `patches.Current()` (the fetched set) when there is one, else the bundled list.
    - For step 16: put image-scan hits first in `wafcandidates.Rank` (it's KEV first, then EPSS).
    - Test fixtures are trimmed real feeds; ET rules in the fixture tar are lines grepped from emerging-all.rules plus 2 synthetic ones (a GPL sid, a tcp rule).
    - No UI in this step (the checklist asks for API/CLI/MCP only). A Firewall-page tab could come later.
    - Trap: every new audit action (act("...")) needs wording and a category in web/src/lib/audit.ts, or the web job's audit.test.ts fails; firewall.candidate.skip/unskip got a new "Firewall" category.

- [x] **13. Writing patches with Claude Code.** The agent is Claude Code
  on an admin's machine, using the CLI or MCP; Docktrine only gives it
  tools, and checks what it hands back.
  - `docktrine waf patch test FILE` and an MCP tool: run a patch against
    the `docktrine_waf` handler with its own tests and the ordinary-traffic
    corpus, through the gateway's admin API (nothing is applied), and
    return the results.
  - Local patches: `docktrine waf patch add FILE` and an MCP tool add a
    patch to this install only. It must pass the test first, is shown as a
    config change before it applies, starts in detect for a set time, and
    is in the config history and audit log. Listed, switched off and
    removed like other settings; needs `routes.manage`.
  - A playbook in the Docktrine skill and in `docs/firewall.md`: take the
    top candidate, read its sources, write the rule and tests, test until
    clean, then add locally. Skip a CVE (with the reason, through
    the same tools) when no precise rule is possible.
  - Try the playbook with Claude Code on three known CVEs, through MCP,
    and put what happened in the notes.
  - **Notes (step 13):**
    - Local patches are `LP-NNNN`, rules 4000000+100N (`patches.RuleRange`); the file format is `patches.File` (patch.json + `rules`, or a VP-style dir), checked by `File.Check` (what TestPatchFormat checked). Table `waf_local_patches`; logic in `internal/lb/gateway/localpatches.go`; API `/api/firewall/local-patches` (+`/test`), CLI `waf patch test|add|list|on|off|remove`, MCP `list_local_patches`, `test_firewall_patch`, `add_firewall_patch`, `set_local_patch`. No UI.
    - Gateway: `POST /docktrine/waf/patch-test` builds a throwaway block-mode WAF (CRS + only that patch, own event sink, one test at a time) and returns raw results; Docktrine judges them (`judgePatchTest`) with the corpus embedded from `lb/patches/corpus`. State says `local_patches: true`. `docktrine_patches` takes `local: [{..., detect}]`, with no version/patches meaning "on top of the image's set".
    - Detect per patch: the handler appends `SecRuleUpdateActionById <range> "pass"` after a detect patch's rules; its events get `would_block`. Rendering follows `promoted_at` (not the clock), and `PromoteLocalPatches` (every 5 min) sets it once `detect_until` passes and pushes a config of its own (cause `patch:LP-N`, audit `firewall.patch.promote`). Step 14's staged rollout of official patches can reuse the `detect` flag.
    - Trial (sonnet, `claude -p` through MCP on a scratch install in Docker, ~5 min each): CVE-2022-26134 → LP-0001 after 3 test runs (a regex `{0,2000}` Coraza refuses; a test with its own Host header, now honoured); CVE-2023-22527 → LP-0002 first run (chained `.vm` + `.KEY_velocity.struts2` body rule); CVE-2024-23897 → LP-0003 first run (POST `/cli` body with NUL then `@`). All 25 corpus requests passed; a real OGNL request through the gateway logged LP-0001 as would_block.
    - For step 12: the candidate's nuclei link for CVE-2024-23897 was a 404: the template moved to `javascript/cves/`, so it isn't an `http/` template any more. The cves.json paths may be stale; worth a check.
    - The Docktrine skill isn't in this repo (`~/.claude/skills/docktrine/SKILL.md` on the admin's machine); its "Writing a virtual patch" section was added there by hand.
    - Not run: `go test -race` on `lb/docktrine` (declined in this session); the module's targeted tests, `lb/patches/test` and the full `lb/test-gateway.sh` passed.
    - Trap: a native API can't reach the gateway; run the static API binary in busybox on the gateway's network with `docktrine-lb-admin` mounted at `/run/docktrine-lb`, and mount the real CA bundle (`readlink -f /etc/ssl/certs/ca-certificates.crt`): Arch's `/etc/ssl/certs` is symlinks. A failed candidates build waits 3 h before retrying.
    - Trap: `swag init` (the image job) can't resolve `json.RawMessage` in an API type and fails the build while `go test` passes: tag such fields `swaggertype:"object"`. Check with `swag init -g cmd/api/main.go -o $(mktemp -d)` (swag v1.16.6).

- [x] **14. The official set: maintainer tooling.** <!-- step: parallel --> Lives in the repo
  only: no CLI command, MCP tool or API in Docktrine for it. Installs just
  receive signed sets (step 11).
  - `lb/patches/README.md`: the maintainer's playbook for Claude Code in
    the repo, from a candidate (or a local patch that proved itself on the
    maintainer's own install) to a patch in `lb/patches/` with its tests
    and sources.
  - `lb/patches/promote`: takes a local patch's file (as `docktrine waf
    patch list --json` shows it) and its record from the maintainer's
    install: days in detect, requests seen, matches, false positives
    cleared. Refuses a patch with less than a set time in detect (start at
    7 days) or any open false positive, and writes the evidence into the
    patch's metadata for the pull request.
  - Staged rollout of each new official patch: installs receive it in
    detect, and it switches to block by itself after a set time (start at
    3 days) unless the install's admin holds it. The set can also withdraw
    a patch, which removes it everywhere on the next fetch.
  - CI: the harness on every change to `lb/patches/`, and the publish
    workflow from step 11 on merge.
  - **Notes (step 14):**
    - Staged rollout: table `waf_patch_rollouts` (internal/database/patch_rollouts.go), logic in `internal/lb/gateway/rollouts.go`. Rows are started in `updatePatches` for `Changes.Added` only (patches the install didn't have); image patches and changed patches are never staged. Detect `PatchRollout` = 72h; `PromotePatches` runs in the same 5-min loop as local promotions (cause `patch:VP-N`, audit `firewall.patch.promote`). A refused set deletes its rollouts.
    - Gateway: `docktrine_patches` takes `detect: ["VP-0006"]` (the set's or image's patches kept logging only; unknown IDs ignored, image patches copied not mutated); state says `staged_patches: true`. An older image gets no list, so new patches block at once (documented).
    - Hold: `PUT/DELETE /api/firewall/patches/:id/hold` (routes.manage, audit `firewall.patch.hold/release`), CLI `waf patch hold|release`, MCP `hold_firewall_patch`. Only during the rollout; after, patches_off. Release past due promotes at once (config change). `GET /firewall/patches` now returns `rollout` per patch (held_by stripped: the endpoint is open to any signed-in user). No UI for it yet.
    - Maintainer: `lb/patches/promote LIST RECORD [LP-N]` → `go run ./cmd/patchset promote`. Docktrine doesn't count requests or false positives per patch, so `record.json` is written by hand (install, requests, matches, false_positives[{event,note,cleared}]); days in detect come from the list (added_at → promoted_at or now). Writes `VP-<next>/` with rules renumbered and `evidence` in patch.json (`patches.File.Evidence`; Build ignores it, so it's not in the set and old installs still parse sets).
    - Withdrawal: `lb/patches/withdrawn.json` (embedded; checked by `patches.Build`; IDs skipped by promote's next ID; `patches.Known` accepts them for patches_off). Not in the set on purpose: `Verify` uses DisallowUnknownFields, so a new set field would break every older install's fetch.
    - CI: patches.yml now runs the harness + `go test ./lb/patches/ ./cmd/patchset/` + a set build on PRs touching lb/patches or cmd/patchset; publish is push-to-main only.
    - Trap: `TestPatchSetAgainstDocker` now expects VP-0099 to log (200, would_block) first and 403 only after `PromotePatches`; any later test pushing a new set to a real image must account for staging.
    - Not done: a live API/CLI run of `waf patch hold` (covered by unit + real-image tests only).

- [x] **15. Image scanning.** <!-- step: parallel -->
  - Scan images in Docktrine's registry with Trivy (pinned, run as a
    container on the gateway) on push and daily, with its database
    updated daily. Findings stored per image digest.
  - Measure time, CPU and disk on a small gateway; write them in the notes.
  - **Notes (step 15):**
    - New `internal/imagescan` (Scanner, dockerRunner) + `internal/database/image_scans.go` (tables `image_scans` per digest with gzipped CycloneDX SBOM and severity counts, `image_findings` rows, `image_scanner` one row for Trivy's DB state). `registry.Store.WriteOCILayout` and `Store.OnPush` hook; wired in cmd/api/main.go only when the built-in registry is on. No API/CLI/MCP/UI yet: step 16 reads `db.GetImageScan` / `db.ListImageFindings` and joins `image_findings.vuln_id` to KEV/EPSS.
    - How it runs: container `docktrine-trivy` (pinned `aquasec/trivy:0.77.0@sha256:6c905f…`, same as security.yml) on the gateway's Docker (`DOCKTRINE_LB_DOCKER_HOST`), 1 CPU, CPU shares 256, cache volume `docktrine-trivy-cache` at /cache. The image goes in by CopyToContainer as an OCI layout, so no registry login and no network for scans; outputs are read back with CopyFromContainer (not logs).
    - Decision: SBOM once per push (`trivy image --format cyclonedx --input`), then `trivy sbom` for vulns. Daily: `--download-db-only`; when metadata.json's UpdatedAt changes, every stored SBOM is re-matched (no image read). Checked identical findings to a direct image scan (409 + 66 on a Debian image).
    - Targets = non-index manifests with a real platform (attestations `unknown/*` and indexes skipped), each digest once across repos. Failures retry after 3 h (DB and per-image). Scans pruned when the digest leaves every repo. `DOCKTRINE_IMAGE_SCANNING=off`, `DOCKTRINE_TRIVY_IMAGE`.
    - Measured (arm64 laptop, Trivy at --cpus 1; the SBOM step also run under --memory 512m, fine): DB update 9–10 s, ~4 s CPU, 150 MB download → 1.9 GB on disk. SBOM: 87 MB image 1.9 s; postgres:17 (1.4 GB) 4.2 s wall / 2.6 s CPU; nginx-proxy-manager (1.56 GB) 5.6 s CPU. Match from SBOM: 0.5–1.2 s wall, 0.8 s CPU for NPM's 11,126 findings (61 MB JSON report). Trivy image 261 MB. SQLite: 5 images, 12,160 finding rows, 5.6 MB total; SBOMs 17–106 KB gzipped.
    - Trap: Trivy fetches its Java DB (1.5 GB, ~30 s) by itself the first time an image has JARs (SBOM step doesn't skip it; the match step does). The page cache of the 2 GB DB write shows as ~2.2 GB memory.peak in the cgroup; it's reclaimable, not Trivy's heap. No memory limit is set on the container.
    - Trap: `docker save` of a partly pulled multi-platform image gives an index with missing blobs; use `--platform`. Real-Docker test: `DOCKTRINE_TRIVY_TEST=1 go test -run TestDockerTrivy ./internal/imagescan` (synthetic Alpine 3.11 layer, finds CVE-2021-36159).
    - Not run: `go test -race` in lb/docktrine and lb/test-gateway.sh (module and gateway image unchanged); no web/ changes.

- [x] **16. CVE findings per environment.**
  - Each environment's running images, their findings by severity, the
    fixed version when there is one, and whether a virtual patch covers it.
    On the environment's page, the Firewall page, the CLI and MCP.
  - Findings marked "exploited in the wild" from the CISA KEV feed, with
    their EPSS score, and sorted by them. Docktrine fetches both daily;
    offline installs go without.
  - An alert for a critical or exploited finding with a fix available.
    Resolves when a deploy no longer has it.
  - **Notes (step 16):**
    - Which images run: `environment_images` (internal/database/env_findings.go), written by `Deployer.RecordImages` (internal/deploy/findings.go) from the containers (same `runningImages` as update checks), in a 5-min loop for envs whose current deployment isn't recorded yet (so backfill is free). Digest = a RepoDigest/image ID found in `registry_manifests`; an index is resolved to its child by the node's os/arch[/variant] (`ScanDigest`). A deployment with no images stores one row with image '' so it isn't re-read. Loop only runs when scanning is on (`scanning` in cmd/api/main.go).
    - KEV + EPSS: `wafcandidates.Feeds.FetchExploitation` (reuses the candidates' parsers), stored whole in `vuln_intel` (WITHOUT ROWID) + `vuln_feeds` state; daily, 3 h retry, `DOCKTRINE_VULN_FEEDS=off`. Measured: 1,861 KEV + 430,779 EPSS in 3 s fetch+write, 18.7 MB of SQLite. Not shared with the candidates' list (that one can be off and fails on nuclei).
    - Findings are grouped per (CVE, package, version) across images, sorted KEV → EPSS → severity (`database.CompareFindings`). Patch coverage (`coveringPatches` in handlers/findings.go) is the running set + local patches, same as candidates. API `GET /apps/:app/:env/findings` (apps.view) and `GET /firewall/findings` (each env filtered by apps.view; default filter = alerting). CLI `waf findings [app env]`, MCP `list_findings`, UI tab `#/apps/<a>/<e>/vulnerabilities` + "Vulnerable images" on the Firewall page.
    - Alert `image-cve` (subject `<app>/<env>`, kind in deploy, shown by apps.view in ListAlerts): fixed_version set AND (CRITICAL or KEV); critical when any is exploited, else warning; previews skipped. Not in `deploy.AlertKinds` on purpose (that list suppresses route attention items). Step 17 (deploy holds) can reuse `EnvFinding.Alerting()`.
    - Tested live (API on 3998: step 15's leftover API still held 3999): compose app with whoami v1.10.1 + alpine 3.11 with log4j-core 2.14.1 → Log4Shell first, Exploited + ransomware, patched by VP-0002; alert critical; redeploys → warning → resolved one tick later. Playwright on both pages.
    - Trap: the first alert pass can run before a just-pushed image's scan finishes; it corrects on the next 5-min tick. Trap: buildkit once failed a push with "upload not found" after trying a cross-repo mount from a repo of an older test registry on the same port; a retry worked (registry, pre-existing).

- [x] **17. Deploy holds.**
  - Per environment, off by default: refuse deploys of images with critical
    findings, unless the risk is accepted (who, why, until when: audit
    logged, expires).
  - The refusal says which CVEs and how to accept or fix them, in the UI,
    CLI and MCP.
  - **Notes (step 17):**
    - Tables `deploy_holds` (one row per env) and `risk_acceptances` (per env + CVE, expires_at, revoked_*; accepting again revokes the active one) in internal/database/deploy_holds.go. `EnvironmentFindings` now shares `queryFindings` with `ImagesFindings` (findings of a set of digests, same grouping).
    - Check: `Deployer.checkHold` (internal/deploy/holds.go), after the pull and before any container change, in `deployImage` and `deployCompose` (images from `compose config`). Only when `target.holdEnv` is set: the main deploy path and `runReplicas`' new replicas; keeper replacements and the rollback of a failed rolling deploy aren't held. Refusal = `*HoldError`, a multi-line deployment message (CVEs, fix, `waf accept` command); CLI prints it once ("failed (above)").
    - Decision: held = `EnvFinding.Alerting()` (critical or KEV, with a fix) minus active acceptances. Unfixed criticals aren't held, and a covering virtual patch doesn't lift a hold (it may be in detect). Written in waf.md.
    - Waits up to 5 min for the scan of a just-pushed image (`Config.ImageScanning`, set in main.go); images not in the registry, failed scans and timeouts pass with a log line.
    - API: `GET/PUT /apps/:a/:e/hold`, `POST .../hold/accept` (vuln_ids, reason, until or for, ≤ 1 year), `DELETE .../hold/accept/:vuln`; apps.view to read, apps.deploy to change. Audit actions `env.hold`, `env.risk_accept`, `env.risk_revoke` (marked sensitive in web/src/lib/audit.ts). Findings view gains `hold` and per-finding `accepted`. CLI `waf hold`, `waf accept [--revoke]`; MCP `deploy_hold`, `set_deploy_hold`, `accept_risk`. UI: HoldPanel on the Vulnerabilities tab; the failed-deploy banner links there.
    - Trap: the hold can only be set on an existing environment (first deploy goes through). A `docktrine.yaml` key for it would be a follow-up.
    - Tested live (API on 3997, Vite 5177: step 15/16's leftovers still hold 3998/3999/5178): alpine 3.11 (CVE-2022-37434 critical, fix r4) held, image and compose (named service, waited for the scan of a fresh push), accepted → deploys, revoked → held, rollback held; MCP and Playwright on the tab.

### Done

- [x] **18. Wrap-up.**
  - Run the whole thing against the real gateway image: detect, block,
    an exclusion, a patch written with Claude Code through MCP and added,
    promoted to the official set and received by a second install, a scan
    and
    a held deploy.
  - Mark the milestone shipped in `docs/roadmap.md`, `waf.md`, the README
    and the roadmap graphic (`docs/assets/graphics.py`).
  - New screenshots for `docs/firewall.md`.
  - **Notes (step 18):**
    - How it ran: the real images (`docktrine` built from the Dockerfile, `docktrine-lb` from lb/), Docktrine in a container as the installer's compose runs it, `DOCKTRINE_LB_NETWORK=<bridge>` so the gateway doesn't take ports 80/443, requests sent to the gateway's IP with `--tls none` routes. Install A, then install B on the same Docker after removing A's `docktrine-lb` container and volumes (fixed names: two installs can't share one Docker). Sets from a busybox mirror of GitHub's releases JSON (`DOCKTRINE_PATCH_RELEASES`), signed with a throwaway key added to keys.go only for that image build (reverted). MCP called as JSON-RPC over `/mcp` with curl.
    - Bug fixed: `waf patch list --json` (promote's documented input) dropped `test` and `promoted_at`, so `lb/patches/promote` always said "no passed test". Test in cmd/cli/commands/waf_patch_test.go.
    - Faked for time: LP-0001's `added_at`/`detect_until` backdated in A's SQLite (8 days) so promotion and `promote`'s 7-day check could run; VP-0006 wasn't committed.
    - Playbook result: CVE-2023-32315 (Openfire) skipped: Go's HTTP server answers 400 to `%u002e`, and VP-0004 already blocks every `%2e` dot segment. `waf patch test` builds a WAF with CRS + the patch only, so it can't tell a patch is redundant with the running set: a later check could. CVE-2023-27350 (PaperCut, `ARGS:service` SetupCompleted) passed first time.
    - Traps: a removed local patch's ID is given again (`next_id` went back to LP-0001). `DOCKTRINE_REGISTRY_HOST` makes the registry's token realm https, so a plain-http test install must leave it empty (pre-existing). The images loop and promotions tick every 5 min: findings show a deploy's images only after that.
    - Screenshots: Playwright signed in as a real user (no API-key banner), 1280×860 at 2×: `firewall`, `firewall-events`, `vulnerabilities` in docs/assets/screenshots.
