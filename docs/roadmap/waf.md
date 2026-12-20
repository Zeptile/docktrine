# Milestone 2: Web application firewall

**Status:** built · **Depends on:** [load balancer](load-balancer.md)

Every request to an app already passes through Docktrine's load balancer.
A web application firewall there inspects those requests before they reach
the app: it blocks common attacks (SQL injection, path traversal, remote
code execution probes), applies patches for known CVEs in the software
your apps run, and keeps a log of what it caught that you can browse and
act on.

## Why

- **Apps are exposed as soon as they get a hostname.** Most are not
  written with hostile traffic in mind, and one unpatched framework is
  enough to lose a server.
- **Patching takes time.** Between a CVE's announcement and a new release
  of every affected app, a rule at the edge can block the exploit for all
  of them at once.
- **You can't fix what you can't see.** Today nothing shows who is probing
  your apps or what they try.
- **It belongs on the load balancer.** It already terminates TLS, knows
  every route, app and environment, and is where blocking costs least.

## Goals

- **On for every HTTP route, with one switch.** Per route: off, detect
  (log only) or block. New installs start in detect, so nothing breaks
  until you have seen what it would block.
- **Known attacks.** The [OWASP Core Rule Set](https://coreruleset.org/),
  with a paranoia level per route.
- **Known CVEs.** Virtual patches: targeted rules for exploits seen in the
  wild, such as a header that skips a framework's auth middleware, or a
  payload for a specific deserialisation bug. They ship with Docktrine
  releases and update without one.
- **An event log.** Every match with its time, route, environment, client
  address, rule, the part of the request that matched and what was done.
  Filter, group by rule or client, and follow a request to the app's logs.
- **Fixing false positives in place.** From an event: allow this rule on
  this route, or on this path. Every exclusion is a config change, shown
  before it applies, in the config history and audit log, and revertible.
- **Alerts** for a spike of blocks, or a client hitting many routes.
- **The same model as everything else:** UI, CLI (`docktrine waf ...`),
  API and MCP, with permissions per route.

## Not goals, at first

- DDoS protection. A single gateway can't absorb a volumetric attack; that
  takes an upstream provider.
- Bot management, CAPTCHAs, or reputation feeds that need a paid service.
- Inspecting TCP and UDP routes. The firewall covers HTTP, where TLS ends on
  the load balancer.

## How it fits

| Piece | Comes from |
| --- | --- |
| Request inspection | A WAF module in the load balancer's Caddy build |
| Routes, apps, environments | Load balancer routes (milestone 1) |
| Config history, rollback, emergency access | The load balancer's config pipeline |
| Event storage and alerts | Docktrine's database and existing alerts |
| Which apps a CVE affects | The image metadata Docktrine's registry already holds |
| Permissions, audit, MCP | The same roles and audit log as apps |

## Design sketch

- **Engine.** [Coraza](https://coraza.io/) as a library, in Docktrine's
  own Caddy handler (`docktrine_waf`, in the load balancer's module): it
  runs ModSecurity-style rules, including the Core Rule Set, embedded in
  the binary.
- **Body limit.** How much of a request body is inspected is a setting,
  with a value suggested from the gateway's memory and CPUs. Past it,
  uploads pass on and other bodies (JSON, forms) are refused in block
  mode, since an attacker can pad an exploit past the limit. Inspecting
  costs CPU in proportion to the text it reads (about 3 us a byte and
  170 us a field; [lb/README.md](../../lb/README.md#what-it-costs)), so
  the suggestion is bounded by the CPUs first: at 128 KiB a request of
  text can cost 0.4 s. Docktrine suggests 16 KiB a CPU (about 50 ms of
  each CPU for a body of text at the limit), lowered when 64 requests in
  flight at five times the limit wouldn't fit in a tenth of the memory,
  as a power of two from 8 KiB to 1 MiB (`lb.SuggestBodyLimit`). The
  default stays the handler's 128 KiB: the suggestion is only shown.
- **Rules as config.** Docktrine renders each route's mode, paranoia level,
  exclusions and patch set into the config it already pushes to Caddy, so
  the WAF gets the same preview, history and rollback.
- **Events.** The handler keeps recent matches in memory, and Docktrine
  polls them from the admin API every 10 seconds and stores them, with a
  cursor per gateway (the ring's start time tells a restart). They are kept
  for a set time, or a set number, and shown on a
  **Firewall** page under Traffic, and on each route.
- **Virtual patches.** A patch set in `lb/patches` (format and harness in
  its README), bundled in the gateway's image: the handler reads it from
  disk, runs it before the Core Rule Set on every route not off, following
  the route's mode, and a route can turn a patch off (`patches_off`). Each
  patch names its CVEs, affected software and versions, and its sources
  (advisory, request templates, with licences); events name the patch and
  CVE. Between releases, a merged change publishes a signed set (a
  `patches-<date>` GitHub release); Docktrine fetches the newest, checks
  its ed25519 signature against keys in its binary, and pushes it in the
  config (the `docktrine_patches` app), where it replaces the image's set.
  Flow and key handling in [releasing.md](../releasing.md#virtual-patch-sets).
- **Writing patches.** Docktrine never runs an agent itself. It lists
  candidate CVEs from open data (CISA's Known Exploited Vulnerabilities,
  EPSS scores, OSV), with their exploit requests from open sources
  (nuclei-templates, Emerging Threats Open), and gives tools to test a
  patch and add it. Claude Code on an admin's machine does the writing,
  through the CLI or MCP, and the patch stays local to that install.
  A local patch is `LP-N` (rules 4000000+100N to +99), tested on the
  gateway first (`POST /docktrine/waf/patch-test`: a throwaway WAF in block
  mode with only that patch and the Core Rule Set, its own tests and the
  corpus, events kept out of the ring), and pushed in `docktrine_patches`'
  `local` list, on top of the fetched or bundled set. It runs in detect for
  a set time (72 h by default) whatever the route's mode: the handler
  appends `SecRuleUpdateActionById <range> "pass"` after its rules, and its
  events say would-block. Docktrine pushes the config that ends it.
  The list is built daily and stored whole; patches and skips are taken
  out when it is read. A CVE is a candidate when it is in KEV or has an
  EPSS of 0.9 or more (about 150 more, mostly web apps), and a nuclei
  HTTP template or an Emerging Threats rule on requests (`to_server`)
  names it: rules on responses are client exploits (browsers, readers).
  Appliance, OS and desktop vendors and products are left out by a fixed
  list. Emerging Threats' LICENSE puts sids 2000000 to 2799999 under BSD,
  but 2100000 to 2103999 are Snort's GPL rules renumbered, so those are
  left out too. About 510 candidates on 2026-12-19, built in 15 s (OSV
  answers are reused for a week, so later builds take 2 s).
- **The official set** is the maintainers' job, with tooling in the repo,
  not in Docktrine. A patch that has run cleanly in detect on a
  maintainer's install is promoted with its evidence, reviewed, signed and
  published. Installs receive each new patch in detect, and it moves to
  block by itself after a few days unless held.

### Guarding against known CVEs

A WAF can stop many exploits, but not all of them: some look like normal
requests, and some don't come over HTTP. So the guard has two halves:

1. **Block the exploit at the edge** with a virtual patch, when the
   exploit has a recognisable shape. This buys time.
2. **Know which apps are vulnerable**, by scanning images in Docktrine's
   registry (an SBOM and a CVE database, as Trivy or Grype do) and
   showing affected environments, with the fixed version when there is
   one. An app with a critical CVE gets an alert, and can be held from
   deploying until it is patched or the risk is accepted. Step 17 settled
   what a hold refuses: the alert's findings (critical or exploited, with
   a fix), checked on the node after the pull. Criticals with no fix
   aren't held, since only accepting would get past them; and a virtual
   patch doesn't lift a hold by itself, since it may run in detect.

## Phases

1. Coraza in the load balancer, the Core Rule Set, detect mode, the event
   log page.
2. Block mode, per-route settings, exclusions from an event, alerts.
3. Virtual patches with signed updates; candidates from open
   vulnerability data, written with Claude Code through the CLI or MCP.
4. Image scanning, CVE findings per environment (with exploited-in-the-wild
   flags), deploy holds.

## Open questions

- How much latency and memory does the Core Rule Set add per request on a
  small gateway? Answered in step 1: +0.4 ms a GET and about 30 MiB, but
  text bodies cost about 3 us of CPU a byte
  ([lb/README.md](../../lb/README.md#what-it-costs)). Should inspections
  in flight be capped at the gateway's CPUs?
- Where do events live once there are many: the database, or rolling files
  with an index? Answered in step 3: the database (`waf_events`), capped at
  14 days or 100,000 rows by default (both settings), pruned every minute.
  One indexed row per event; 100,000 is about 40 MB of SQLite, counted
  by rule in 40 ms.
- How long should a patch run in detect before promotion, and before
  installs switch it to block? The checklist starts at 7 and 3 days.
- Should rate limiting and blocking a client address come with this
  milestone, or with the load balancer's own settings?
- Should image scanning run on the gateway, or as a job on the compute
  queue once it exists? On the gateway, for now (step 15): Trivy builds an
  SBOM once per pushed image (2 to 6 s of one CPU, under 512 MB) and the
  daily rescan only matches stored SBOMs (under a second each). The cost
  is disk: 2 GB for Trivy's database, 1.5 GB more with Java images.
