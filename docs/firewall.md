# Web application firewall

The load balancer can inspect requests on HTTP routes before they reach
your apps, with [Coraza](https://coraza.io/) and the
[OWASP Core Rule Set](https://coreruleset.org/) built into the gateway's
image. It catches the common attacks on web apps (SQL injection, cross-site
scripting, path traversal, remote code and file inclusion, scanners) in the
URL, headers and body of a request. Responses aren't inspected. On top of
the rule set, [virtual patches](#virtual-patches) catch the exploits of
known CVEs.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/firewall-dark.png">
  <img src="assets/screenshots/firewall-light.png" alt="The Firewall page: what it blocked in the last day, the default mode, the trusted proxies, and each route with its mode, settings, rate limits and events of the last day">
</picture>

It runs on HTTP [routes](routes.md): apps', custom and imported ones. TCP
and UDP routes have nothing to inspect (TLS goes through to the backend), and
neither do redirects.

## Modes

Each route runs in one of three modes:

| Mode | What happens |
| --- | --- |
| `off` | Nothing is inspected; the route runs as it did before the firewall. |
| `detect` | Requests are inspected and what matches is logged, but every request goes through. Start here. |
| `block` | Requests the rules refuse get a `403`; bodies past the body limit that aren't uploads get a `413`. |

A route that doesn't set a mode follows the **default**. New installs start
with the default in `detect`; installs from before the firewall keep it
`off`, so upgrading changes nothing until you turn it on. Docktrine's own
routes (its UI, API and registry) are `off` whatever the default says. You
can turn them on like any other route, with nothing to exclude: see
[Docktrine's own routes](#docktrines-own-routes).

Apps' routes follow the default unless their `docktrine.yaml` sets
`http.firewall`, which each deploy applies: see
[The firewall](manifest.md#the-firewall).

```sh
docktrine waf                                    # the default, and each route's mode
docktrine waf set --mode detect                  # the default, for routes that don't set one
docktrine waf set nas.example.com --mode block --dry-run
docktrine routes set nas.example.com --firewall block   # the same, mode only
docktrine routes add --host nas.example.com --backend 192.168.1.20:5000 --firewall detect
docktrine waf set nas.example.com --reset        # follow the default again
```

Every change is a load balancer config change, like any route change:
`--dry-run` shows the route before and after, it's in the
[config history](routes.md#history-revert-and-resume) (`docktrine lb history`,
and `lb revert` to go back), and in the audit log.

**Moving to block.** Leave a route in `detect` for a few days of ordinary
traffic, and add the [exclusions the app needs](#false-positives) until what's
left is attacks. Events marked `would_block` are the requests `block` would
refuse. Then set it to `block`: the check before the change (the Firewall
page's **Check**, `--dry-run`, or the plan's `block_preview` in the API)
says how many of the route's requests in the last 7 days block mode would
have refused, and which rules they matched. It only knows what the
firewall saw: nothing while the route was `off`.

**What a blocked client sees.** A `403` (or `413` for a body over the
limit) with a short page that gives the request's ID, or JSON
(`{"error", "status", "request_id"}`) for a client that sends
`Accept: application/json`. The ID is also in the `X-Request-Id` header,
and is the `request_id` of the request's events: someone who reports a
block can give it to you, and `docktrine waf events` or the Firewall page
finds what matched.

## Settings

Besides the mode, each route can set, or take from the default:

- **Paranoia** (`--paranoia`, 1 to 4, default 1): the Core Rule Set's level.
  Higher levels add rules that catch more, and trip on more ordinary
  traffic. Stay at 1 unless you have time to tune.
- **Body limit** (`--body-limit`, default 128 KiB): how much of a request
  body is inspected. Inspecting text costs CPU (about 3 microseconds a
  byte), so `docktrine waf` suggests a limit from the gateway's CPUs and
  memory; it's never applied by itself.
- **Past the limit**: uploads (`multipart/form-data`,
  `application/octet-stream`) pass on, inspected up to the limit
  (`--uploads pass`); other bodies (JSON, forms, XML) are refused with 413
  in block mode and logged in detect (`--others refuse`), since an attacker
  could pad an exploit past the limit. Either can be changed.
- **Exclusions** (`waf exclude`, routes only): a rule turned off for the
  route, or only under a path prefix. See [False positives](#false-positives).

- **Virtual patches off** (`--patch-off VP-0001`, `--patch-on` to undo;
  routes only): see below.

`docktrine waf set` changes only the flags you give. The API takes the
same settings as JSON, on a route (`PUT /api/routes/{id}/firewall`, `null`
to follow the default) or as the default (`PATCH /api/lb/settings` with
`{"firewall": {...}}`, no exclusions there), each with `?dry_run=true`:

```json
"firewall": {"mode": "detect", "paranoia": 1, "body_limit": 16384,
  "over_limit": {"uploads": "pass", "others": "refuse"},
  "exclusions": [{"rule": 942100, "path": "/search"}]}
```

Docktrine's own routes (its UI, API and registry) stay `off` until you set
theirs. Apps' routes take their firewall from `docktrine.yaml` instead
([The firewall](manifest.md#the-firewall)). A gateway on an older image
runs routes without the firewall, and saving one says so.

## Virtual patches

Virtual patches are targeted rules for known, exploited CVEs whose requests
have a clear shape: a header that skips a framework's auth middleware, a
parameter that reaches a class loader. They come in the gateway's image
(`docktrine waf patches` lists them, with the advisory and the versions
that fix each one), and run on every route whose firewall isn't off,
before the Core Rule Set, following its mode: logged in detect, refused
with 403 in block. Their events name the patch and its CVE:
`Virtual patch VP-0001 (CVE-2025-29927): ...`.

A patch buys time; it doesn't fix the app. Update the affected software.

A patch is only on for the software it names, but it runs on every route:
if one catches an app's legitimate requests (and the app isn't the
affected software), turn it off on that route with
`docktrine waf set <route> --patch-off VP-0001`, the route's firewall form,
or `patches_off` in [docktrine.yaml](manifest.md#the-firewall).

| Patch | CVE | Software |
|---|---|---|
| VP-0001 | CVE-2025-29927 | Next.js middleware authorization bypass (`x-middleware-subrequest`) |
| VP-0002 | CVE-2021-44228 | Log4Shell: Log4j JNDI lookups (`${jndi:...}`) |
| VP-0003 | CVE-2022-22965 | Spring4Shell: Spring Framework data binding (`class.module.classLoader`) |
| VP-0004 | CVE-2021-41773, CVE-2021-42013 | Apache httpd 2.4.49/2.4.50 path traversal (`.%2e/`) |
| VP-0005 | CVE-2024-4577 | PHP-CGI on Windows argument injection (`?%ADd ...`) |

These are the patches the image was built with. New ones are published
between releases: when a change to the patches is merged, a signed set is
attached to a `patches-<date>` release on GitHub. Docktrine looks for the
newest set every 6 hours, checks its signature against the key in its
binary, and pushes it to the gateway as a load balancer config change
(cause `patches:<date>` in `docktrine lb history`, and in the audit log).
The **Virtual patches** tab of the Firewall page shows the set the
gateway gets, the patches it added, changed or removed, and when Docktrine
last looked; **Check now**, or `docktrine waf patches --check`, looks right
away. A set whose signature doesn't match is never used, and one the
gateway refuses is dropped whole: the gateway keeps the set it ran. Without
access to GitHub (or with `DOCKTRINE_PATCH_UPDATES=off`), the image's set
stays until the next release. A set needs the gateway's image from the same
release or newer.

### Staged rollout

A patch that a fetched set brings, and that this install didn't have, only
logs for its first 3 days, whatever the routes' modes: its events are
`would_block`, and `docktrine waf patches` says until when. Then Docktrine
lets it follow each route's mode by itself, as a load balancer config
change (cause `patch:VP-0006`, audit `firewall.patch.promote`). Patches the
image came with, and changes to a patch the install already runs, aren't
staged.

If its events show it catching your apps' ordinary requests, hold it while
you look (needs `routes.manage`, audited):

```bash
docktrine waf patch hold VP-0006      # keeps it logging only
docktrine waf patch release VP-0006   # lets it go on; past its 3 days, at once
```

The MCP tool is `hold_firewall_patch`. A patch can only be held during its
rollout; after, turn it off on a route with `--patch-off`. A gateway image
older than this Docktrine can't keep a patch in detect: it runs new
patches as the routes say straight away.

A patch can also be withdrawn from the set (it caught too much, or a
better one replaced it): the next set doesn't have it, so every install
drops it on its next fetch. Routes may still name it in `patches_off`.

How patches are written, promoted and tested:
[lb/patches](../lb/patches/README.md); how they're published:
[releasing](releasing.md#virtual-patch-sets).

## Patch candidates

`docktrine waf candidates` lists the CVEs a virtual patch could be written
for. Docktrine builds the list once a day from open data, with no model
involved: the same feeds give the same list.

- **Which CVEs:** exploited in the wild ([CISA KEV](https://www.cisa.gov/known-exploited-vulnerabilities-catalog)),
  or with an [EPSS](https://www.first.org/epss/) score of 0.9 or more
  (likely to be exploited within 30 days), and reachable over HTTP: a
  [nuclei](https://github.com/projectdiscovery/nuclei-templates) HTTP
  template or an [Emerging Threats Open](https://rules.emergingthreats.net/)
  rule on requests names the CVE. Network appliances, operating systems
  and desktop software are left out: they don't sit behind the gateway.
- **Left out:** CVEs a published or [local](#local-patches) patch covers, and those skipped
  (`docktrine waf candidates skip CVE-... --reason "..."`, `unskip` to undo;
  needs `routes.manage`).
- **Ranked:** exploited first, then by EPSS.
- **For each:** the advisories, affected packages and versions (from
  [OSV](https://osv.dev/), which carries GitHub's advisories), the scores,
  the nuclei templates (MIT) and Emerging Threats rules found, with their
  licences. Only Emerging Threats' own BSD-licensed rules (sids 2000000 to
  2799999, less the 2100000 range of renumbered GPL rules) are listed.

```
docktrine waf candidates                 # the top 20; --limit 0 for all
docktrine waf candidates CVE-2025-3248   # everything about one
```

Writing a patch from a candidate is done with Claude Code on your machine,
through the CLI or the MCP tools: [the playbook](#writing-a-patch-with-claude-code). An install that can't reach the feeds shows none,
with the reason; `DOCKTRINE_WAF_CANDIDATES=off` stops fetching them.

## Local patches

A local patch is a virtual patch you add to this install only: for a CVE
in software you run that no published patch covers yet. Its ID is
`LP-` and four digits (`LP-0001`), and its rules are numbered 4000000 +
100 × N to + 99 (LP-0001: 4000100 to 4000199). It's written like the
published ones ([lb/patches](../lb/patches/README.md#a-patch)): patch.json's
fields (what it patches, its sources, its tests both ways) and its rules,
as a directory (`patch.json`, `rules.conf`) or one JSON file with the rules
in `"rules"`.

```
docktrine waf patch list                 # local patches, and the next free ID
docktrine waf patch test LP-0001.json    # run it on the gateway; nothing is applied
docktrine waf patch add LP-0001.json     # test, show the change, ask, apply
docktrine waf patch off LP-0001          # on, off, remove: config changes too
```

The Firewall page lists them in its **Local patches** tab, with whether each
still only logs and what it caught in the last 7 days. Search them, or show
only those that caught something. Open one for its rules, sources and test,
or to turn it off or remove it.

- **Tested before it's added.** `test` runs the patch on the gateway,
  against the firewall handler in block mode with the Core Rule Set, in a
  WAF built for the test and thrown away: its `tests.caught` must be
  refused with 403 and an event naming the patch, its `tests.pass` and the
  corpus of ordinary traffic (browsers, forms, JSON APIs, uploads,
  frameworks' assets) let through. Its events never reach the event log.
  `add` refuses a patch whose test fails.
- **A config change.** Adding, switching off and removing one shows what
  changes first (the test, and the routes that will run it), then goes
  into the load balancer's config history (cause `patch:LP-0001`, so
  `docktrine lb revert` undoes it) and the audit log. Every route with the
  firewall on runs it, unless it's in the route's `patches_off`.
- **Detect first.** A new patch only logs for 72 hours (`--detect-for`,
  1h to 720h), whatever the routes' modes: its events show as "would
  block". Then Docktrine switches it to follow each route's mode, as a
  config change of its own (audited as `firewall.patch.promote`).
- **Who:** listing needs `routes.view`; testing, adding and changing need
  `routes.manage`. A local patch's CVE no longer shows among the candidates.
- **Needs** the gateway's image from this release or newer.

## Writing a patch with Claude Code

Docktrine doesn't run an agent: Claude Code on your machine writes the
patch, through the CLI or the MCP tools, and Docktrine checks what it hands
back. The playbook (it's in the Docktrine skill too):

1. **Pick a CVE.** `docktrine waf candidates` (MCP `list_patch_candidates`)
   lists them, exploited first. Take the top one that matches software you
   run, and read everything about it: `docktrine waf candidates CVE-...`.
2. **Read its sources**, not memory: the advisory (affected and fixed
   versions, the vulnerable parameter or path), the nuclei template (the
   exploit request, MIT) and any BSD-licensed Emerging Threats rule. List
   each in `sources`, with what was taken from it.
3. **Decide whether a precise rule is possible.** It runs on every route,
   so it must match the exploit's shape (a parameter name, a path with a
   traversal, a header no browser sends), not a word. If the exploit looks
   like an ordinary request (a valid login, a plain upload, an auth flaw
   with no special input), skip the CVE with the reason:
   `docktrine waf candidates skip CVE-... --reason "..."` (MCP
   `skip_patch_candidate`).
4. **Write the rule and the tests.** The next ID and rule range are in
   `docktrine waf patch list` (MCP `list_local_patches`). Each rule
   `phase:1` (URI, headers) or `phase:2` (body),
   `deny,status:403,log,msg:'...',tag:'virtual-patch'`, with
   transformations (`t:urlDecodeUni,t:lowercase`) for the encodings the
   exploit can use. Regular expressions are Go's (RE2): no lookarounds or
   backreferences, and no repeat count over 1000 (`{0,2000}` is refused). `tests.caught`: the template's requests and their
   variants (other encodings, cases, methods). `tests.pass`: ordinary
   requests that share a word or a parameter with the exploit.
5. **Test until clean.** `docktrine waf patch test FILE` (MCP
   `test_firewall_patch`). A failure names the request and why: not caught,
   caught but not refused, or a look-alike or ordinary request caught (with
   the rule and what matched). Fix the rule, never the test, unless the
   test was wrong.
6. **Add it.** `docktrine waf patch add FILE` (MCP `add_firewall_patch`
   with `dry_run` first): it's tested again, the change is shown, and once
   you agree it runs in detect. Watch its events (`docktrine waf events
   --rule 4000100`) before it starts refusing.

## Reading events

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/firewall-events-dark.png">
  <img src="assets/screenshots/firewall-events-light.png" alt="Events on the Firewall page: a ban, visitors over a rate limit, and requests the Core Rule Set and a virtual patch blocked or would block, each with its rule, request, client and route">
</picture>

Docktrine reads what the firewall matched from the gateway every 10 seconds
and keeps it for 14 days or 100,000 events, whichever is fewer
(`docktrine waf set --keep-days 30 --keep-events 500000`). Each event has
the time, the route, the client's address, the request's method, host and
path, the rule and its message, what matched (the variable, like
`ARGS:id`, and the start of its value), and the action:

- `blocked`: the request was refused.
- `would_block`: the route is in `detect`, and `block` would have refused it.
- `logged`: a rule matched, but not enough to refuse the request (the Core
  Rule Set adds up a score; one low-severity match isn't enough).

Three more fields help tell a customer from a scanner. They're in the
event's details, `--json`, the API and the MCP tool:

- `status`: how the request was answered, `0` when the firewall refused it.
- `client_ok`: how many ordinary requests this visitor made on the route in
  the hour before: ones that matched no rule and got a 2xx or 304. At most
  1000. The gateway counts in memory, so it starts again when it restarts.
- `credentials`: whether the request had a cookie or an `Authorization`
  header. Anyone can send one.

They're `null` when they aren't known: for rate limits and bans, and for
events from before the gateway had them. An event shows up once its request is
answered, so one the app takes a minute over is a minute late.

Rule `0` is a body past the limit, with what happened to it (`pass` or
`refuse`), rule `429` a
[rate limit](#rate-limits), and rule `403` a visitor who just got
[banned](#bans). Nothing else of a request (what's in its headers and
cookies, the body) is kept.

```sh
docktrine waf events                             # the newest 50
docktrine waf events nas.example.com --since 1h
docktrine waf events --action would_block --client 203.0.113.7
docktrine waf events --app shop --env production
docktrine waf events --by rule --since 24h       # counted by rule, route or client
docktrine waf events --before 1234               # the next page
```

For an app's route, the list ends with the `docktrine logs` command that
shows the environment's logs around the newest event (`logs` takes
`--since` and `--until`). You see the events of the routes you can see:
`routes.view` for every route, or access to an app's environment for its
route. Changing settings needs `routes.manage`.

From an assistant, the [MCP](mcp.md) tools are `firewall_events` (with `by`
for counts) and `set_route_firewall`.

## Alerts

Every minute, Docktrine looks at the last 10 minutes of events and raises:

- `waf-blocks`, one per route, when a route blocked at least 20 requests,
  and 5 times what it usually blocks in 10 minutes (its average over the
  day before). The message says which rule and which client blocked most.
  It stays open until the blocks fall under half of that.
- `waf-client`, one per address, when one client's events (blocked,
  `would_block` or logged) name 5 routes or more: someone scanning.

Both resolve by themselves once the 10 minutes are quiet. They are on the
dashboard under "Needs attention", with a link to their events, in
`docktrine alerts` and MCP's `list_alerts`, for whoever has `routes.view`
everywhere. The dashboard's traffic panel shows the requests blocked in
the last 24 hours, by hour and on the busiest routes.

## Vulnerable images

A virtual patch blocks some exploits at the edge; the fix is an updated
image. The **Vulnerabilities** tab of each environment, and **Vulnerable
images** on the Firewall page, show what the [image scans](server.md#scanning-images)
found in the images environments run:

- each image with its scan. Docktrine reads which images an environment runs
  from its containers a few minutes after a deploy, and finds each in the
  built-in registry by digest and the node's platform. Images pulled from
  elsewhere (Docker Hub...) aren't scanned, and say so.
- each vulnerable package once, with its severity, the fixed version when
  there is one, and the virtual patch that covers it.
- **Exploited**: in CISA's [Known Exploited Vulnerabilities](https://www.cisa.gov/known-exploited-vulnerabilities-catalog)
  catalog (and whether ransomware uses it), and its
  [EPSS](https://www.first.org/epss/) score, the probability of an
  exploit in the next 30 days. Exploited ones come first, then by EPSS,
  then by severity. Docktrine fetches both once a day (about 2 MB; 20 MB
  in its database). An install that can't reach them shows findings
  without them; `DOCKTRINE_VULN_FEEDS=off` stops trying.

An environment that runs a critical or exploited vulnerability with a fix
raises the `image-cve` alert: a warning, or critical when one is
exploited. It resolves once a deploy no longer runs it. Previews raise
none. Whoever sees the environment sees its findings and its alert
(`apps.view`).

```sh
docktrine waf findings                        # every environment, and what to fix now
docktrine waf findings shop production        # one environment's images and findings
docktrine waf findings shop production --exploited --json
```

MCP's `list_findings` is the same.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/vulnerabilities-dark.png">
  <img src="assets/screenshots/vulnerabilities-light.png" alt="An environment's Vulnerabilities tab: its deploy hold on, the critical and exploited CVEs it would refuse with their fixes and a link to accept each risk, and the scanned images' findings">
</picture>

### Deploy holds

An environment can refuse to deploy what the alert is about. With its
**deploy hold** on (off by default), a deploy, rollback or update whose
images have a critical or exploited vulnerability with a fix fails once
the images are pulled, before any container changes: what ran keeps
running. The failed deployment says which CVEs, in which services, their
fixed versions, and how to go on:

- **fix it**: deploy images updated to the fixed versions;
- or **accept the risk** of each CVE in that environment, with a reason and
  an end (a year at most). The hold lets it through until then, and the
  deploy's log names who accepted it and why. Accepting, withdrawing, and
  turning the hold on or off are in the audit log, with the reason and the
  date.

A virtual patch that covers a CVE doesn't lift the hold by itself: say so
in the reason. Images that aren't in Docktrine's registry aren't scanned,
so they pass, as do images whose scan failed; the deploy's log says so. A
deploy waits up to 5 minutes for the scan of an image pushed just before
it. Replacing a lost replica and rolling back a failed rolling deploy
aren't held. The hold is set on an environment that exists: turn it on
after its first deploy.

Turn it on and accept risks on the environment's **Vulnerabilities** tab,
or:

```sh
docktrine waf hold shop production on
docktrine waf accept shop production CVE-2022-37434 --reason "inflate not reachable; fix in 2.3" --for 14d
docktrine waf hold shop production --history   # accepted risks, also expired and withdrawn ones
docktrine waf accept shop production CVE-2022-37434 --revoke
```

Seeing the hold takes `apps.view`; changing it or accepting a risk takes
`apps.deploy` on the environment, as the deploy it lets through. MCP:
`deploy_hold`, `set_deploy_hold`, `accept_risk`.

## False positives

The Core Rule Set is generic, so some ordinary requests match: a search box
that takes SQL-looking text, a CMS that posts HTML, an API that uses `DELETE`
or has a field named `sessionId`. The fix is an exclusion: that one rule off,
under that one path. Two commands find the ones an app needs:

| | [`docktrine waf check`](#checking-before-a-release) | [`docktrine waf suggest`](#finding-them) |
| --- | --- | --- |
| Looks at | requests you give it: a recording, a list, an API description | what the firewall matched on the live route |
| When | before a release, on a laptop or in CI | after a deploy, in `detect` or `block` |
| Knows the requests are fine | yes: you said so | no: it weighs the evidence |
| Gives | pass or fail, and the exclusions that would make it pass | exclusions to add, with the reasons |

For a new app, use both:

1. Record yourself using the app, and run `waf check`. Add what it finds, and
   keep the requests for [CI](#in-ci).
2. Deploy in `detect`, and give it a few days of visitors.
3. Run `waf suggest`: add the likely ones, and look at the unclear ones.
4. Deploy in `block`. An [alert](#the-alert) says if it still refuses what
   looks like the app's own requests.

**Nothing is excluded without you.** If enough traffic could turn a rule off,
an attacker would send that traffic. And neither command finds everything: a
request that nobody made and no file has stays unknown.

### Checking before a release

`docktrine waf check` runs requests through the firewall before any visitor
sends them. Save a recording while you click through the app (the network tab
of your browser's developer tools, **Save all as HAR**), or have Playwright
make one (`recordHar`):

```console
$ docktrine waf check prod --requests checkout.har
shop/prod, the settings of docktrine.yaml: 2 requests, 1 refused, 0 not checked

Refused (403)   POST /api/bookings
  943110 Possible Session Fixation Attack: SessionID Parameter Name with Off-Domain Referer
    Matched   ARGS_NAMES:json.sessionId

Look at each, add them under prod in docktrine.yaml (--write does), then deploy:

    http:
      firewall:
        exclusions:
          # Possible Session Fixation Attack: SessionID Parameter Name with Off-Domain Referer
          - { rule: 943110, path: /api/bookings }
1 request of 2 refused
```

`--write` puts the lines in `docktrine.yaml` ([how](#allowing-them)). Then
check again: a rule can hide another. Only add those of requests that are
really the app's.

The gateway judges, with the rules, virtual patches and version it really
runs, in a firewall built for the check and thrown away. Nothing is applied,
nothing reaches the app and no event is kept.

- **Settings:** those of the local `docktrine.yaml` on the load balancer's
  default, so what the next deploy would run, also before the first one.
  `--deployed` checks what runs now, which is what a route that isn't an app's
  always gets. It judges as `block` even when the route is in `detect` or `off`.
- **Requests:** a recording (`.har`), a list (`.json`) like the tests of a
  [virtual patch](#virtual-patches), or an [API description](#an-api-description).
  `--requests` can be repeated. Only those to the environment's hostnames are
  checked. For a recording made locally, say what stands for what:
  `--map localhost:5173=shop.example.com`.
- **Exit code:** 0 when every request passes, 1 when one is refused, 2 when it
  couldn't tell: the load balancer is away, busy for over a minute or on an
  image from before checks, it ran out of time, or a request couldn't be read.
- **Not checked:** rate limits, bans, `allow` and `deny`, `max_body`, and the app
  itself.
- **No exclusion is offered** for a body over the limit or a virtual patch: the
  answer says which setting is theirs.
- **Limits:** 1000 requests and 8 MB, 30 seconds. What's past them is reported
  as not checked. In a recording, repeats and more images or scripts of the same
  kind are sent once.

It needs `apps.deploy` on the environment, or `routes.manage` for a route that
isn't an app's. The API is `POST /api/firewall/check`, the MCP tool
`check_firewall`. If Docktrine's own route has the firewall in `block`, that
route's `body_limit` applies to the check too: a recording larger than it gets
a 413.

#### Secrets in a recording

A recording has the session of whoever made it. Before anything leaves your
machine, the CLI:

- drops `Cookie`, and replaces `Authorization` and headers that look like keys;
- replaces the values of fields named like a secret (`password`, `token`,
  `apiKey`, `sessionId`...) in addresses, forms, uploads, JSON, XML and GraphQL;
- replaces tokens known by their shape, such as JWTs and private keys, anywhere;
- never sends responses.

It says how many it took out; a rule that only those values would have matched
isn't found. The server keeps no requests: the audit log has their number.
Names can't tell every secret, so look through a file saved with `--save`
before you commit it.

What can't be read isn't sent, and makes the exit code a 2. Uploads and binary
bodies depend on the browser: Firefox saves them exactly, Chrome changes some
bytes (they're checked, and marked), and Playwright leaves them out, so use
Firefox for those.

#### An API description

An app with an OpenAPI 3 file, JSON or YAML, needs no recording:

```sh
docktrine waf check prod --requests openapi.yaml --from https://shop.example.com
```

Every operation gets a request with the examples in the file, or made-up values
of the right type. That finds the methods, content types and names the firewall
refuses. It doesn't find what trips on what people write: record that.

- **`--from`** is the site that calls the API. Browsers send it as `Origin` and
  `Referer`, and some rules look at those. Leave it out for an API that only
  programs call.
- **More than one request** is made for an operation with several content types,
  examples or ways to write its body (`oneOf`, `anyOf`; deeper in a body, the
  first is taken).
- **IDs in a path** are made up even when the file has an example that doesn't
  look like one, so that an exclusion covers `/classes/` and not just
  `/classes/yoga`. The example is checked too.
- **Where:** the first of the file's `servers` that is one of the environment's
  hostnames. One without a host is at the first hostname. For another, such as
  `http://localhost:3000`, use `--map localhost:3000=api.example.com`.
- **References** are followed inside the file only. An operation that needs
  another file, or whose schema can't end, is listed as not checked, and the
  exit code is 2: bundle the files into one first.
- **Large ones:** an API with over 1000 operations doesn't fit in one check, so
  it never passes whole. A body with over 500 values is made without some of
  its optional ones, and the check says so.

Swagger 2 isn't read: convert it to OpenAPI 3 first.

#### In CI

Keep the requests in the repository, and check them before each deploy. An API
description that's there already can be given as it is. `--save` writes a
recording as a list, without the secrets it found:

```sh
docktrine waf check prod --requests checkout.har --save tests/firewall.json
```

With GitHub Actions, and an [API key](access.md#approving-what-a-key-does)
that may deploy the app:

```yaml
name: Firewall
on: pull_request
jobs:
  check:
    runs-on: ubuntu-latest
    env:
      DOCKTRINE_API_URL: https://docktrine.example.com
      DOCKTRINE_API_KEY: ${{ secrets.DOCKTRINE_API_KEY }}
    steps:
      - uses: actions/checkout@v4
      - run: curl -fsSL "$DOCKTRINE_API_URL/cli.sh" | sh
      - run: docktrine waf check prod --requests tests/firewall.json
```

Any exit code but 0 fails the job, so a gateway that's away isn't taken for a
pass. To go on when it couldn't tell, accept a 2 and nothing else:

```sh
docktrine waf check prod --requests tests/firewall.json || [ $? -eq 2 ]
```

### Finding them

`docktrine waf suggest` looks at what the firewall refused over the last 7
days (in `detect`, what it would have) and tells the app's own requests from
the rest:

```console
$ docktrine waf suggest prod
shop/prod, block, since 2026-12-20 09:00: 1 suggestion, 0 unclear, 14 left alone

943110 under /api/bookings   likely the app's own   15 requests, 4 visitors
  Possible Session Fixation Attack: SessionID Parameter Name with Off-Domain Referer
  Matched   ARGS_NAMES:json.sessionId
  For       4 visitors used the app normally before, 4 with a session
            the rule looks at the request's form, not at what's in it
  Against   nothing
...
```

It ends with the lines to add, as `check` does, and `--write` adds those of the
likely ones. It also says which exclusions are deployed but missing in your
file, since the next deploy would take them away.

In the web UI, they're on the Firewall page under **Suggestions**, for every
route you can see, and on an environment's **Firewall** tab. The number on the
tab is how many are likely.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/firewall-suggestions-dark.png">
  <img src="assets/screenshots/firewall-suggestions-light.png" alt="The Firewall page's Suggestions: rules that are likely the apps' own requests, unclear ones, and one put away as not ours, each with its path, route, requests and visitors">
</picture>

Open one for its reasons, what it matched and its events. For an app, copy the
lines into its `docktrine.yaml`, then deploy; the environment's tab has those of
all likely ones together. An app launched from the web UI has no
`docktrine.yaml`, and needs [one](manifest.md) for this. For another route,
**Allow this rule** opens filled in: check it, then apply.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/firewall-suggestion-dark.png">
  <img src="assets/screenshots/firewall-suggestion-light.png" alt="A likely suggestion opened: 15 requests of 4 visitors who used the app before, why it's likely, what it matched, and the lines for docktrine.yaml">
</picture>

Who can see a route's events can see its suggestions. The MCP tool is
`suggest_firewall_exclusions`.

#### How it decides

Events are grouped by rule and path, and each group gets an answer with its
reasons. A **customer** here is a visitor who made at least 3 ordinary requests
before the refused one, and doesn't try many paths or anything that only
scanners send.

- **likely**: the app's own. At least 3 customers with a session ran into it,
  the app didn't turn most of them down, and no rule that isn't likely too
  matched the same requests. Only rules about a request's form can be likely: its method (911100),
  its content type (920420), or a JSON field named like a session (943110,
  943120).
- **unclear**: 2 customers ran into it, or one who tried 3 times, but something
  is missing. Rules that look at what's in a request (SQL, HTML, commands)
  always end here, since a customer's search and an attack look alike. Look at
  its events, and add the exclusion by hand if the requests are yours, or
  record them for `waf check`.
- **left alone**: nothing says it's the app's. `--all` lists them.

Never suggested, whoever ran into it: what no app's own request has (a scanner's
User-Agent, backups, `.env`, system files such as `/etc/passwd`, Shellshock,
Log4Shell), virtual patches, rate limits, bans, bodies over the limit, and a
rule for the whole route. If a customer's text does name a system file, `waf
check` offers that exclusion, as it knows the request is fine.

The path is the narrowest that covers the requests: it stops before an ID
(`/api/bookings/8f3a` and `/api/bookings/77b0` make `/api/bookings/`), and other
paths are only joined when there are more than 5 side by side.

**It can be wrong.** Everything it weighs comes from the visitor's side, so
several visitors who take care to behave like customers are taken for
customers. What they can gain is small: a method, a content type or a name let
through under one path, once you add it. Every rule that looks for an attack
stays on there. In [tests](../lb/labelled/README.md#results) with the Core Rule
Set's own attacks, no attacker working alone was ever `likely`.

Judging needs the [evidence](#reading-events) a current load balancer image
sends. Requests from an older one are counted apart and never `likely`: after an
update, suggestions follow once visitors come back.

#### Not ours

When a suggestion isn't your app's, put it away. That hides it for everyone,
with your name and reason:

```sh
docktrine waf put-away prod 911100:/api/import --reason "a scanner"
docktrine waf suggest prod --all                    # lists what was put away, too
docktrine waf put-away prod 911100:/api/import --undo
```

In the web UI it's **Not ours…** in an open suggestion. What was put away is
listed under the others, with **Undo**. The MCP tool is
`put_away_firewall_suggestion`.

The firewall doesn't change: it keeps refusing those requests. The suggestion
comes back by itself only if it covers a new path; another ID in the same path
isn't one. Putting one away takes `apps.deploy` on the app's environment, or
`routes.manage`.

#### The alert

In `block`, a likely suggestion means visitors are being refused now, so it
opens a `waf-suggestion` [alert](alerts.md), one per route, with the rules and
paths and never what matched. It resolves when nothing likely is left: the
exclusion is deployed, the suggestion is put away, or its events are over 7
days old. Whoever sees the route's events sees it. On the dashboard, it links
to the route's suggestions.

- It's looked for every 10 minutes, and within a minute after a deploy or
  putting one away.
- **It doesn't catch everything.** A search box that `block` refuses is never
  `likely`, so it opens none. Look at the unclear ones before you turn on
  `block`.
- With 100,000 events, a look takes about 3 seconds and up to 100 MB of
  memory on a laptop. Routes without new events, or that no visitor with a
  session was refused on, take milliseconds.

### Allowing them

**An app's route** takes its exclusions from its `docktrine.yaml`
(`http.firewall.exclusions`, see [The firewall](manifest.md#the-firewall)),
applied on the next deploy. `waf check` and `waf suggest` print the lines, and
with `--write` they put them there:

- Only lines are added: comments, order and quoting stay as they are. Each gets
  a comment with the rule's message, never what matched.
- Where it can't be sure to change nothing else (YAML anchors, a one-line
  `{ }`), it prints the lines instead and says why.
- Only the environment you named changes. It names the file's others that don't
  have the exclusion.

**Any other route:** on the Firewall page, or the route's page, an event has
**Allow this rule**: choose a path prefix (the event's path, which you can
shorten) or the whole route, check what changes, then apply it. From the CLI
(`waf suggest` prints these lines, too):

```sh
docktrine waf exclude cms.example.com 942100:/search --dry-run
docktrine waf exclude cms.example.com 942100:/search
docktrine waf exclusions cms.example.com                  # the rules it turned off
docktrine waf exclude cms.example.com 942100:/search --remove   # put it back
```

The route's page lists its exclusions, by rule or by path; the × beside one
puts the rule back. Like any route change, each one is a load balancer config
change: in its history (`docktrine lb history`), the audit log, and undone by
removing it or reverting the config.

Keep exclusions narrow: each one is a hole an attacker can use on that path. A
rule without a path (`942100`) is off for the whole route; a path is a prefix,
so `/search` covers `/search/files` and `/searches` too.

To look for yourself, count a route's events by rule:

```sh
docktrine waf events cms.example.com --by rule --since 7d
docktrine waf events cms.example.com --rule 942100
```

Other ways out:

- A path that takes large uploads in an unusual type: give it more body
  limit, or `--others pass` on that route.
- Something only machines call (webhooks, a registry): leave that route off.
- A route that's still noisy at paranoia 2 or more: go back to 1.

### Docktrine's own routes

The Core Rule Set refuses `PUT`, `PATCH` and `DELETE`, and takes a compose
file for an attack. Docktrine knows what its own API takes, so on its own
routes these are built in, whatever you exclude yourself:

- Every method is let through (rule 911100). Docktrine refuses the ones it
  doesn't have.
- The rules that look for attacks in a request's content (921000 to 921999
  and 930000 to 944999) are off where it takes files, commands, secrets or
  URLs by design, such as deployments, apps, databases, routes, `/mcp` and
  the registry. All of that needs a session or an API key.
- An image manifest's content type, and the CLI's downloads.

Everything else is inspected in full, signing in first of all. The rest of
the rule set, virtual patches and rate limits run everywhere, and so do bans
when you turn them on for Docktrine's own hostnames. The exclusions listed on
the route are only yours. Ones you added for Docktrine's API before v0.5.1
aren't needed anymore, and do no harm. An older gateway image only gets the
methods, the content type and the downloads, until it's updated.

## Rate limits

A route can limit how many requests one visitor makes, on all of it or only
under a path: a sign-in page, say, against password guessing. The gateway
counts them before anything that costs more (basic auth, the firewall, your
app).

**A sign-in page** has a preset: `POST` to `/login`, 10 a minute, `block`.
Opening the page isn't counted, only sending the form. Give the path the
app's form sends to when it isn't `/login` (your browser's network tab shows
it), and change any of the rest.

| Where | How |
| --- | --- |
| Firewall page | **Limits** on a route, then **Limit a sign-in page** or **Add a limit**. **Check** shows the result before **Apply**. |
| Route form | The same rows, under **Rate limits**. |
| `docktrine.yaml` | [`http.rate_limits`](manifest.md#rate-limits), the only way for an app's route: each deploy writes them. |
| CLI | `docktrine waf limit`, below. |
| MCP | `set_route_rate_limits`, or `rate_limits` in `set_route`'s `options`. |
| API | `PUT /api/routes/{id}/rate-limits`, or `rate_limits` in the route's `options`. |

```sh
docktrine waf limit nas.example.com --sign-in --dry-run
docktrine waf limit nas.example.com /api/auth/login --sign-in
docktrine waf limit nas.example.com /api --requests 300 --per 1m --mode detect
docktrine waf limit nas.example.com /api --remove
docktrine waf limits                      # every route's
```

In JSON, `{"preset": "sign-in"}` is the preset, and each limit has:

```json
{"rate_limits": [{"path": "/login", "methods": ["POST"], "requests": 10, "per": "1m", "mode": "block"}]}
```

- `path` is a prefix (`/login` is `/login` and `/login/...`, in any case);
  none is every path. `methods`: none is every method.
- `requests` (1 to 1,000,000) in any `per` (`1s` to `24h`), per visitor.
- `mode`: `off`, `detect` (only logged) or `block`. It's the limit's own:
  limits work where the firewall is off.
- A route takes up to 20, and every one that matches a request counts it.

**Who a visitor is:** an IPv4 address, or an IPv6 /64, which is what one
subscriber gets. People behind the same office or mobile network share an
address, so start in `detect` and leave room.

**What a limited visitor sees:** a `429` with `Retry-After`, in seconds, and
the same page or JSON as a blocked request. Refused requests don't count, so
someone who waits gets through. The count is an estimate over the last
`per`: over time it holds visitors to the limit, but two bursts in a row can
pass up to twice as many.

**Events** are in the firewall's log as rule `429`. A visitor who stays over
a limit makes one every 10 seconds, saying how many requests it stands for,
so a flood doesn't push the other events out. A request ID shown to a
visitor is the one of their last event.

Counts are kept in the gateway's memory: they go on through config changes
and start again when it restarts. There's room for 131,072 (one per visitor
and limit, 18 MiB); past that, the ones unused the longest go first. A
gateway on an older image runs routes without their limits, and saving one
says so.

## Bans

A visitor who keeps being refused can be banned: refused everywhere on the
gateway for a while, before anything else looks at the request. It's off
until you turn it on.

With the defaults, 20 requests refused by rate limits or firewall rules in
10 minutes ban a visitor (an IPv4 address, or an IPv6 /64) for 10 minutes.
Each ban is twice as long as the last, up to a day, until a visitor goes a
week without one.

```sh
docktrine waf ban-settings --on --allow 203.0.113.9 --dry-run
docktrine waf ban-settings --hits 50 --window 5m --longest 72h
docktrine waf bans                               # who's banned, and the settings
docktrine waf bans 9460ff86a688678f              # by the request ID they were shown
docktrine waf ban 203.0.113.50 --for 48h --reason "scraper"
docktrine waf unban 203.0.113.50                 # or --all
docktrine waf ban-settings --off
```

Or the **Bans** tab of the Firewall page. In the API, `GET`, `POST` and
`DELETE /api/firewall/bans`, and `bans` in `PATCH /api/lb/settings`; in MCP,
`list_bans`, `add_ban` and `lift_ban`. Seeing them needs `routes.view`
everywhere, changing them `routes.manage`.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/firewall-bans-dark.png">
  <img src="assets/screenshots/firewall-bans-light.png" alt="The Bans tab: when visitors are banned, and who is now, for how much longer and why, each with a Lift button">
</picture>

**Before turning it on:**

- Behind a CDN or another proxy, [list it](#behind-a-cdn-or-another-proxy)
  first. Otherwise every visitor has its address, and one bad visitor gets
  all of them banned.
- Put your own address, your office's and your monitor's on the allowlist.
  People behind one office or mobile network share an address and a ban.
- Quiet the firewall's [false positives](#false-positives): their blocks
  count.

**What counts:** requests a limit or a rule refused. Not what was only
logged (`detect`), nor bodies over the inspection limit. Someone who guesses
passwords slowly enough to stay under a limit is never refused, so never
banned: give the sign-in page a second, longer limit, such as 100 in 24
hours.

**Who's never refused:** the allowlist, private addresses, the WireGuard
network and trusted proxies. The allowlist wins over a ban made by hand too.

**Where it applies:** every HTTP route, apart from private hostnames and
Docktrine's own (its UI and registry), so a wrong ban doesn't lock you out.
`--own-hostnames` adds Docktrine's. If you then ban yourself, `docktrine lb
unban <address>` lifts it from a root shell on the gateway, and `docktrine lb
safe-mode` runs without bans. TCP and UDP routes have none, and a connection
that's already open (a WebSocket) isn't cut.

**What a banned visitor sees:** a `403` with `Retry-After` and a request ID,
the one in the list and in the ban's event.

A lifted ban is forgotten: the next is a first one. Bans are kept in
Docktrine's database, and the gateway gets them back within seconds of a
restart; if Docktrine is down at that moment, nobody is banned until it's
back. At most 20,000 addresses are banned at once. A gateway on an older
image bans nobody, and the list says so.

## Behind a CDN or another proxy

Behind a proxy, every request comes from the proxy's address: its visitors
would share one rate limit. List the proxy's addresses, and the gateway
takes the visitor's from `X-Forwarded-For`:

```sh
docktrine waf proxies 203.0.113.0/24 --dry-run   # the whole list, not one more
docktrine waf proxies 203.0.113.0/24
docktrine waf proxies                            # the list now
```

Or **Trusted proxies** on the Firewall page, or `trusted_proxies` in
`PATCH /api/lb/settings`.

The answer is the same everywhere: rate limits, the firewall's events,
routes' allowed and denied addresses, and what the backends get
(`X-Forwarded-For`, `X-Real-IP`). No one is trusted by default;
`docktrine waf proxies --none` goes back to that.

- The header counts only on connections from a listed address, and is read
  from the right, up to the first address that isn't listed: what a visitor
  put in it themselves is ignored.
- List only the proxy's own addresses. Anyone in the list can claim to be
  any visitor, so networks wider than /8 (IPv6: /16) are refused.
- Private hostnames still go by the connection's address, whatever the
  header says.
- If the proxy got banned before you listed it, listing it lets it through at
  once.

## When the firewall gets in the way

A route in `block` refusing what it shouldn't is fixed like any route change:
`docktrine waf set <route> --mode detect`, or `docktrine lb revert` to the
config before. If you can't reach Docktrine's UI, see
[When the load balancer locks you out](routes.md#when-the-load-balancer-locks-you-out).

A gateway on an image from before the firewall runs every route without it,
and saving a firewall setting says so; update the gateway to get it.
