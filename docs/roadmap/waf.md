# Web application firewall

**Status:** built · **Engine:** Coraza and the OWASP Core Rule Set, in the
load balancer's Caddy · **Depends on:** [load balancer](load-balancer.md)

Every request to an app already passes through Docktrine's load balancer.
The firewall there inspects those requests before they reach the app: it
blocks common attacks (SQL injection, path traversal, remote code execution
probes), applies virtual patches for known CVEs, and keeps a log of what it
caught. Docktrine also scans the images apps run, shows which environments
are vulnerable, and can hold their deploys.

How to use it: [Web application firewall](../firewall.md).

## Why

- **Apps are exposed as soon as they get a hostname.** Most are not
  written with hostile traffic in mind, and one unpatched framework is
  enough to lose a server.
- **Patching takes time.** Between a CVE's announcement and a new release
  of every affected app, a rule at the edge can block the exploit for all
  of them at once.
- **You can't fix what you can't see.** Before this, nothing showed who
  was probing your apps or what they tried.
- **It belongs on the load balancer.** It already terminates TLS, knows
  every route, app and environment, and is where blocking costs least.

Not covered: DDoS protection (a single gateway can't absorb a volumetric
attack), bot management and paid reputation feeds, and TCP and UDP routes.

## Decisions

### Engine: Coraza as a library

[Coraza](https://coraza.io/) runs ModSecurity-style rules, including the
Core Rule Set, in pure Go. It runs inside Docktrine's own Caddy handler
(`docktrine_waf`) with the rule set embedded in the binary, rather than
through Coraza's Caddy module, so the handler controls events, body limits
and patches, and routes with the same settings share one compiled WAF.

### Rules as config

Each route's mode, paranoia level, exclusions and patches are rendered into
the config Docktrine already pushes to Caddy, so the firewall gets the load
balancer's preview, history, rollback and audit log for free. New installs
start in detect, so nothing breaks until you've seen what block would
refuse; installs from before the firewall start off.

### Body limit

Inspecting text costs CPU in proportion to what the rules read (about 3 us
a byte and 170 us a field; [measurements](../../lb/bench/README.md#the-firewall)),
so how much of a body is inspected is a setting. Past it, uploads pass on
and other bodies are refused in block mode, since an attacker can pad an
exploit past the limit. Docktrine suggests a limit from the gateway's CPUs
first and memory second (`lb.SuggestBodyLimit`), but never applies it.

### Events in the database

The handler keeps recent matches in a ring in memory; Docktrine polls it
from the admin API every 10 seconds, with a cursor per gateway, and stores
one indexed row per event (`waf_events`), kept 14 days or 100,000 rows by
default. 100,000 rows are about 40 MB of SQLite.

### Virtual patches: signed sets between releases

Patches live in `lb/patches` and are bundled in the gateway's image. Between
releases, a merged change publishes a signed set as a `patches-<date>`
GitHub release; Docktrine fetches the newest, checks its ed25519 signature
against keys in its binary, and pushes it in the config, where it replaces
the image's set. A patch new to an install only logs for 3 days before it
follows the routes' modes. Flow and keys: [releasing](../releasing.md#virtual-patch-sets).

### Writing patches: Claude Code, not an embedded agent

Docktrine never runs a model. It lists candidate CVEs from open data (CISA
KEV, EPSS, OSV, with exploit requests from nuclei-templates and Emerging
Threats Open), deterministically, and gives tools to test a patch on the
gateway and add it. Claude Code on an admin's machine does the writing,
through the CLI or MCP. The patch stays local to that install (`LP-` IDs)
and logs only for 72 hours first. A local patch that ran cleanly can be
promoted to the official set by a maintainer, with its evidence
([lb/patches](../../lb/patches/README.md)).

### Image scanning on the gateway

A virtual patch only stops exploits with a recognisable shape, so Docktrine
also scans every image in its registry with Trivy: an SBOM once per pushed
image (2 to 6 s of one CPU), then a daily match of the stored SBOMs against
the updated database (under a second each). It runs on the gateway until a
compute queue exists; the cost is disk (2 GB for Trivy's database, 1.5 GB
more with Java images).

### What a deploy hold refuses

An environment can be held from deploying while it runs critical or
exploited findings that have a fix, checked on the node after the pull.
Criticals with no fix aren't held, since only accepting the risk would get
past them; and a virtual patch doesn't lift a hold, since it may only be
logging.

## Future improvements

Not part of this milestone, and not scheduled.

- **Rate limiting and blocking client addresses**, on the firewall or the
  load balancer's own settings.
- **Ranking patch candidates by this install's own findings**, so CVEs in
  images it runs come first.
- **Capping inspections in flight** at the gateway's CPUs, so large text
  bodies can't starve it.
