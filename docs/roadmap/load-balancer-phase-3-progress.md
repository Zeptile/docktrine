<!-- claude-steps: milestone=lb phase=3-tcp-udp -->
# Load balancer: phase 3 progress (TCP and UDP routes)

Phase 3 of the [load balancer](load-balancer.md#phases): routes for raw TCP
and UDP by port, TLS termination or passthrough (by SNI) for TCP, apps'
published ports as routes, and route rules in `docktrine.yaml`. Databases,
game servers, DNS, Git over SSH and anything else that isn't HTTP can then
go through the gateway instead of a port published on a node.

The model already has room for it (`kind` tcp and udp, `listen_port`, `tls`
passthrough: [Data model](load-balancer.md#data-model)), and caddy-l4 is in
the image since phase 1, but the design for it is only a few lines. Step 1
writes it, with a build order.

One pull request per step, in order. Each step is done by one session, which
ticks its box in its own pull request and leaves short handoff notes under it
for the next session: what changed, decisions it made, and traps it hit.

Branches: steps merge into `phase/3-tcp-udp`, which merges into
`milestone/lb`, which merges into `main`. `claude-steps` creates the step
branches and merges each step's pull request once CI passes; the phase's
pull request into the milestone is the user's to merge.

Rules for every step:

- Read the design sections a step links to, not the whole document. If a
  step finds the design wrong or incomplete, it updates the design in the
  same pull request and says so in its notes.
- **Nothing changes for HTTP routes, or for an install with no TCP or UDP
  routes.** No new port opens on the gateway until a route asks for it.
- Every step ships its surfaces for an assistant too (MCP tools with
  `dry_run`, and the playbook text the skill embeds), with the same
  permissions as a person.
- Local testing only: the gateway and nodes as systemd containers or
  `docker:dind` (the recipes in memory and in phase 2's notes), never
  prd1-tor. The laptop is arm64 with no QEMU.

Out of this phase: replicas, health checks and failover for TCP and UDP
backends (phase 4), and phase 2's leftovers (the gateway's key rotation and
re-pushing node configs), which are WireGuard work.

- [ ] **1. Design and build order.** Expand the TCP and UDP parts of
  [load-balancer.md](load-balancer.md) the way phase 1's and phase 2's
  sections are written, and add a "Building phase 3" order. If it differs
  from the steps below, change this checklist in the same pull request.
  Docs only. Decide and write down:
  - **Listen ports:** which a route may take (reserved: 22, 80, 443,
    Docktrine's port, the WireGuard port, the admin and Docker ports), one
    route per port and protocol, and what happens when something else on
    the gateway already holds the port.
  - **The firewall:** who opens and closes a route's port in ufw or
    firewalld. Docktrine's container can't; the gateway's privileged agent
    from phase 2 (`docktrine-wg`) or the load balancer's own container
    might. Rules removed with the route, and never touching rules
    Docktrine didn't add.
  - **TCP and TLS:** plain TCP; termination with a certificate Caddy gets
    (HTTP-01 on 80 still works for the hostname) or an uploaded one;
    passthrough by SNI. Can a passthrough route share 443 with HTTP routes
    and NPM's fall-through, and in what order are they matched?
  - **UDP:** session idle timeouts, and what caddy-l4 can't do.
  - **Visitors' addresses:** the PROXY protocol per route, off by default
    ([Visitors' addresses](load-balancer.md#visitors-addresses)).
  - **Backends:** WireGuard member addresses and anything else the deny
    list allows; the same refusals as HTTP routes.
  - **Apps:** how `docktrine.yaml` asks for a TCP or UDP route (the
    environment's published ports, a `routes:` section, or both), how
    those become generated routes to the node's WireGuard address, what
    happens to a port still published on the node, and conflicts between
    apps asking for the same port. Settle the open question on HTTP route
    options in `docktrine.yaml` (path, max body, headers) in the same
    schema.
  - **Rendering:** the caddy-l4 config for each kind, how a change to one
    route avoids dropping other routes' open connections, and config
    history and revert as for HTTP.
  - **Surfaces:** API, CLI, MCP tools and the Routes screen (kind, listen
    port, TLS mode), `routes test` for TCP and UDP, permissions, alerts
    (port taken, firewall rule failed, certificate for a TCP route).
  - **Testing:** a TCP echo, a UDP echo, Postgres behind TLS termination,
    and a TLS service passed through by SNI, all from a client outside the
    gateway's Docker.

- [ ] **2. Model, validation and rendering.** Validation for TCP and UDP
  routes (reserved and duplicate ports, TLS modes per kind, backends
  through the deny list), precedence with HTTP routes on 443, and the
  caddy-l4 rendering with golden files. Load the rendered config into the
  real `docktrine-lb` image in a test. Nothing creates such a route yet.

- [ ] **3. Listeners and the firewall.** Routes' ports opened and closed on
  the gateway as the design says, with the reconcile loop putting back a
  rule that went missing. A port something else holds raises an alert
  instead of breaking the config. `docktrine lb status` lists the open
  ports.

- [ ] **4. Custom TCP and UDP routes.** API, CLI, MCP (with `dry_run`) and
  the Routes screen: create, change, delete, enable, and test a TCP or UDP
  route. Tested for real with a TCP and a UDP echo behind the gateway, on
  a node over WireGuard and on a plain address. Drive the UI with
  Playwright.

- [ ] **5. TLS for TCP, and the PROXY protocol.** Termination with an
  automatic or uploaded certificate, passthrough by SNI (on 443 next to
  HTTP routes and the NPM fall-through, if the design allows it, and on
  other ports), certificate checks and alerts for TCP hostnames, and the
  PROXY protocol per route. Tested with Postgres behind termination and a
  TLS service passed through.

- [ ] **6. Apps' TCP and UDP routes.** `docktrine.yaml` as designed:
  deploys write their TCP and UDP routes (generated, to the node's
  WireGuard address), destroys remove them, port conflicts between apps
  fail the deploy with a clear error, and the HTTP route options agreed in
  step 1. Manifest docs and `docktrine init` updated. Deploy a compose app
  with a database port and a UDP service, and reach both from outside.

- [ ] **7. Installs, docs and the prd1-tor survey.** Upgrades change
  nothing until a TCP or UDP route exists. User docs in `docs/routes.md`
  and the manifest docs, the skill's playbooks (expose a database, a port
  that won't open). A short benchmark: TCP throughput and connection setup
  through the gateway against a port published directly. A runbook for
  moving any raw ports prd1-tor's apps publish today onto the gateway,
  rehearsed locally, written so the survey is read-only. Don't touch
  prd1-tor.
