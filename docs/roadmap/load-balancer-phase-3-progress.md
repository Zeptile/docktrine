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

- [x] **1. Design and build order.** Expand the TCP and UDP parts of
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

  Notes:
  - **Where it is:** [TCP and UDP routes (phase 3)](load-balancer.md#tcp-and-udp-routes-phase-3)
    (before Replicas and failover) and
    [Building phase 3](load-balancer.md#building-phase-3). Also touched:
    the data model's `options` and `lb_settings.app_ports`, the alerts
    list, links from "Where TLS ends" and "Visitors' addresses", and the
    `docktrine.yaml` options open question, now settled (`http:` takes
    `max_body`, `headers`, `allow`/`deny`; no paths, since the node's
    Traefik routes by Host only).
  - **Spiked against the real image** (built `lb/` locally, caddy-l4
    v0.1.3, configs posted to a TCP admin on a bridge network): TCP and
    UDP echo, passthrough by SNI on 443 with an unmatched SNI falling to
    Caddy's HTTP route, Postgres termination both by `SSLRequest`
    (`postgres` matcher, `postgres_tls`, `tls`, proxy) and by direct TLS (a
    second route matching `tls`), and open TCP and UDP sessions surviving
    loads that add or remove *other* layer4 servers. Removing a route's own
    server: its open TCP connection carried on, its UDP session died.
  - **Decisions:** the firewall is the gateway's `docktrine-wg` agent (runs
    without the network when a TCP or UDP route exists; own iptables chain
    `DOCKTRINE-LB-INPUT` first in INPUT for ufw/none, firewalld's runtime
    ports over D-Bus, never permanent rules); ports opened are those in the
    config Caddy runs, so revert and safe mode stay consistent; a taken
    port is left out of the render with an alert, not a refused config;
    apps' ports need the node on WireGuard (published on its member address
    at a node port from 40000-40999) and a port in admin-set
    `lb_settings.app_ports` (empty by default); TCP routes on 443 only by
    SNI, and a TCP wildcard can't cover an HTTP route's hostname (the
    layer4 wrapper can't hand a matched connection back).
  - **Traps for later steps:**
    - Caddy decodes strictly: an unknown field refuses the whole config.
      The layer4 server's UDP field is `idle_timeout` (default 30s);
      `matching_timeout` is 3s.
    - psql 18 sends ALPN `postgresql` even on the `SSLRequest` path; without
      `alpn: ["postgresql"]` in the connection policy the handshake fails
      (`no application protocol`). Clients by IP send no SNI: set
      `default_sni`, or Caddy says `no certificate available`.
    - Docker containers on this laptop can't reach the host's ports
      (`host-gateway` connections time out): run test backends in
      containers on the same network.
    - Step 6 must push the node's agent config with the route's node ports:
      the node's `DOCKTRINE-WG-INPUT`/`-DOCKER` chains only let the ingress
      port in from `.1`. UDP needs `-p udp` rules there too.
    - Not checked in the spike: HTTP-01 for names only a layer4 route uses
      (step 5, Pebble), and Postgres routes sharing a port by SNI after
      `postgres_tls` (step 5; until then one per port).
    - The checklist's steps match the build order; steps 2, 3 and 6 got a
      few words of detail from the design.

- [x] **2. Model, validation and rendering.** Validation for TCP and UDP
  routes (reserved and duplicate ports, TLS modes per kind, backends
  through the deny list), precedence with HTTP routes on 443, and the
  caddy-l4 rendering with golden files, and `lb_settings.app_ports`. Load
  the rendered config into the real `docktrine-lb` image in a test, with an
  open TCP and UDP session surviving a change to another route. Nothing
  creates such a route yet.

  Notes:
  - **What changed** (all in `internal/lb` unless said): `Validate` takes
    tcp and udp (`validateL4`); new `Options` fields `proxy_protocol`,
    `idle_timeout`, `starttls`, `alpn` (allow/deny reuse `allow_ips` and
    `deny_ips`); `Route.Terminates`/`UsesSNI`; `Reserved.CheckListenPort`
    for reserved ports; `CheckConflicts` for ports, SNI sharing and the 443
    rules against HTTP routes; `render_l4.go` (the `layer4` app and the
    443 wrapper, hooked into `Render`); `Settings.AppPorts`,
    `ParsePorts`, `AppPortAllowed`, the `app_ports` column, and
    `app_ports` in `PATCH /api/lb/settings` (needs `routes.manage`).
    Backends go through the existing `DenyList.Check`, unchanged
    (`host:port` for every kind).
  - **Nothing creates such a route yet:** `deploy.SaveRoute` refuses
    non-HTTP kinds. Step 4 removes that guard and wires
    `Reserved{SSHPort, DocktrinePort, WireGuardPort}` from the deny list
    and `network.listen_port` into saving (`CheckListenPort` isn't called
    anywhere yet).
  - **Tests:** unit tests in `validate_l4_test.go`, `render_l4_test.go`;
    golden files `l4` and `l4-side-by-side` (the other goldens are byte
    for byte the same). `lb/test-render.sh` now also runs
    `TestAgainstCaddyL4`, whose echo servers run in the test's own
    container (alias `tester`): plain TCP, UDP, termination by IP, 443
    passthrough next to HTTP routes, a port shared by SNI (terminated,
    passed through, wildcard, unknown SNI closed), Postgres by
    `SSLRequest` and by direct TLS, deny, PROXY v1 with weighted backends,
    and a reload.
  - **Design changed:** UDP sessions don't survive a load. caddy-l4 closes
    its UDP sockets on every load, so the next packet starts a new session
    from a new gateway port, on every UDP route, whatever changed. Clients
    are still answered (the spike only checked that). The test logs it
    instead of failing, and `load-balancer.md` (UDP, Rendering) says so;
    steps 4 and 7 should tell users on the Routes screen and in the docs.
    TCP connections do survive.
  - **Decisions:** tcp/udp `tls` defaults to `none` in `Validate`;
    `proxy_protocol: off` is stored as empty; SNI routes share a port
    unless a hostname is on both (an exact name under another's wildcard is
    allowed, matched first); disabled routes still hold their port; a
    terminating route alone on a port (not 443) matches any TLS with
    `default_sni`, so clients by IP work; the 443 rules count HTTP routes
    with `tls: none` too (stricter, simpler); deny is a `not remote_ip` in
    the route's match set, so a refused client falls through to no route
    and is closed.
  - **Traps:**
    - caddy-l4's proxy isn't Caddy's: `load_balancing.selection` (not
      `selection_policy`), and the weight goes on each upstream.
    - `UsesSNI`/`Terminates` treat an empty `tls` as none; routes built in
      code before `Validate` have it empty.
    - Step 3's "leave taken ports out" belongs in `renderL4` (skip the
      server, or the 443 wrapper routes, for a taken port).
    - `docs/swagger.*` and `docs/docs.go` weren't regenerated (no `swag`
      here) and `web/src/lib/api.ts` lacks `app_ports` and the new
      options: step 4, with the API and the Routes screen.

- [x] **3. Listeners and the firewall.** Routes' ports opened and closed on
  the gateway as the design says (the `docktrine-wg` agent, also without
  the network; ufw and firewalld), with the reconcile loop putting back a
  rule that went missing. A port something else holds raises an alert
  instead of breaking the config. `docktrine lb status` lists the open
  ports.

  Notes:
  - **What changed:** `internal/wgnet/ports.go` (`Port`, `PortsReport`,
    `Listener`), `Config.Ports` (`omitempty`, so existing configs hash the
    same) and `ChainLBInput`. Agent: `wg/ports.go` (the chain in iptables
    and ip6tables, firewalld over `dbus-send`, `/proc/net` listeners), a
    `ports` command, ports-only configs; `nftables` and `dbus` in the
    image. Hub: `internal/wgnet/hub/ports.go` (`SetPorts`, `Report`, the
    agent with the network off, removing it when nothing needs it, the
    D-Bus recreate; `Runtime.SetDBus`). Load balancer:
    `internal/lb/gateway/ports.go` (open before load, settle after,
    `detectTaken`, the `address already in use` retry, `lb-port-taken` and
    `lb-firewall`, `Status.Ports`); `lb.ConfigPorts`, `PortKey`,
    `PortInUse`, `RoutesOnPort`, `Settings.TakenPorts` (renderL4 skips
    them). `main.go` wires `lbGateway.SetFirewall(wgHub)` and starts the
    load balancer's loop after it. CLI `lb status` prints a ports table;
    the MCP `lb_status` description says so.
  - **Decisions** (also in the design, "Built in step 3" under The
    firewall): ports come from the layer4 servers of the config Caddy
    runs, never from the routes; a taken port is never opened; port
    failures are warnings, not failed applies; an `address already in
    use` refusal leaves the port out for 5 minutes; pinned configs aren't
    filtered; with the network on, Docktrine restarting adopts the
    agent's ports.
  - **Tested for real:** ufw in a systemd Ubuntu gateway with Docktrine, the
    load balancer and the agent from local images (routes written into the
    DB with sqlite3, since nothing creates them until step 4): TCP and UDP
    echoes from the laptop, a rule deleted by hand back in 30 s, a port
    held by `socat` (alert, left out, not opened, other routes up, then
    freed and loaded), deleting routes closes ports and removes the agent,
    the network on together with ports, no gap during a Docktrine restart,
    network off keeping the ports. firewalld: the agent alone, sharing the
    namespace of a Fedora container running firewalld (no systemd): seen
    as firewalld without D-Bus, then ports added in the runtime config
    only, back 22 s after `firewall-cmd --reload`, and a user's permanent
    port left alone through `down`. Not tested for real: Docktrine's own
    recreate of the agent with D-Bus on a firewalld host (unit-tested).
  - **Traps:**
    - **Never boot `/sbin/init` in a `--privileged` container on the
      laptop:** a Fedora systemd gateway took over the screen with a
      console the user couldn't leave. Run firewalld without systemd
      (`dbus-daemon --system --fork; firewalld --nofork`, `NET_ADMIN`
      only) and put the agent in its network namespace.
    - Parallel `docker build`s of Docktrine's image killed `npm ci` (exit
      146): build it alone.
    - In Docktrine's container the local socket is `/app/data/lb.sock`:
      `lb status --socket /app/data/lb.sock` (the default path is the
      installer's).
    - Caddy's real refusal is `loading new config: layer4 app module:
      start: listen tcp :7002: bind: address already in use`.
    - The agent makes a WireGuard key on first start even with the network
      off; harmless.
  - **For later steps:** step 4 should show Port taken and Firewall failed
    on the Routes screen and add `ports`/`firewall` to `web/src/lib/api.ts`'s
    LB status type; `docs/swagger.*` still isn't regenerated (no `swag`
    here). Saving a route should say a cloud provider's firewall is the
    user's (design). Step 6 pushes node configs; nodes don't use `ports`.

- [x] **4. Custom TCP and UDP routes.** API, CLI, MCP (with `dry_run`) and
  the Routes screen: create, change, delete, enable, and test a TCP or UDP
  route. Tested for real with a TCP and a UDP echo behind the gateway, on
  a node over WireGuard and on a plain address. Drive the UI with
  Playwright.

  Notes:
  - **What changed:** `deploy.SaveRoute` takes tcp and udp (guard gone;
    `tls` defaults to `auto` only for HTTP), calls
    `Reserved.CheckListenPort` (`reservedPorts()`: Docktrine's port and
    `network.listen_port`; SSH stays the default 22, as in the deny list),
    and `RoutePlan` gained `open_ports`/`close_ports` (`portChanges`: a port
    shared with another enabled route, and tcp/443, never count) plus the
    "a cloud provider's firewall is yours" warning; deleting says which
    port closes. `lb.FindL4` (find_l4.go) mirrors `renderL4`'s order;
    `deploy.TestPort` and `POST /api/routes/test` take `tcp://host:port`
    and `udp://:port` (+ `sni`; a hostname in the URL is the SNI) and reply
    with a `PortTestResult`; `gateway.Manager.TakenPorts()` feeds it. A new
    tcp/udp route without a name is `tcp-<port>`. CLI: `routes add --tcp/
    --udp PORT --to … [--allow] [--deny] [--idle-timeout]`, `routes
    enable|disable`, `routes test tcp://…` (`--sni`), KIND and PORT
    columns. MCP: `set_route`/`test_route` descriptions and `sni`. UI:
    kind select, gateway port, per-kind fields (HTTP-only fields hidden,
    UDP idle timeout and the "sessions restart on every load" note), the
    port's state under State (port open, Port taken, Firewall failed, …),
    a power button to turn routes on/off, the gateway firewall in the
    status bar, `tcp://`/`udp://` in Test a URL. `api.ts` gained the
    tcp/udp options, `app_ports`, `ports`/`firewall` in LB status.
  - **Decisions:** the UI and CLI only offer plain TCP (`tls: none`) and
    no PROXY protocol yet; the API and MCP already accept every mode
    `Validate` does. Step 5 adds the TLS modes (and SNI hostnames, already
    shown when `tls` isn't none) and `--proxy-protocol` to the form and the
    CLI. `routes test` reads the routes only: `connect=true` (dial the
    backend, the TLS handshake for terminating routes) is left to step 5,
    where the handshake matters.
  - **Tested for real:** two privileged `docker:dind` (gateway from the
    installer with local `v0.2.99` images and `--wireguard-endpoint`; a
    node joined over WireGuard at 10.88.0.16) and a plain `alpine/socat`
    machine. From the laptop: TCP and UDP echoes through the gateway to the
    plain address (7100) and to the node over WireGuard (7200), all four
    answered; `lb status` listed the four ports open (iptables). A TCP
    session to 7200 stayed open while `tcp-7100` was disabled (connection
    refused on 7100) and re-enabled, and a route added and deleted.
    Refused: tcp 3000, 22, udp 51820, a second route on tcp/7200. MCP over
    `/mcp`: `set_route` dry run for udp and `test_route` with `sni`.
    Playwright (19 checks, no console errors): list, form per kind, dry-run
    plan with ports, Port taken for a port `socat` held on the gateway, edit
    (port change opens/closes), test, turn off/on, delete.
  - **Traps:**
    - Go returns `hostnames: null` for tcp/udp routes: the UI crashed in
      the plan (spinner forever) until `targets()` took `?? []`.
    - The node's `DOCKTRINE-WG-INPUT` drops everything but SSH and the
      ingress: the node-backed echo needed hand-added `-s 10.88.0.1 -p
      tcp|udp --dport 7200 -j ACCEPT` rules (step 6 pushes them).
    - dind needs `--dns 1.1.1.1`, or `apk add` fails; the node needs the
      wg image loaded by hand (`docker save | docker exec -i … load`).
    - Routes render the table before `lb status` answers: wait for
      `lb-status` in Playwright before reading port states.
  - **For later steps:** step 5: TLS modes and PROXY protocol in the form
    and CLI, `connect=true`. Step 6: an app's Domains section listing its
    TCP and UDP routes, and `app_ports` in a settings form (only in the API
    and `api.ts` so far). `docs/swagger.*` still not regenerated (no
    `swag` here).

- [x] **5. TLS for TCP, and the PROXY protocol.** Termination with an
  automatic or uploaded certificate, passthrough by SNI (on 443 next to
  HTTP routes and the NPM fall-through, if the design allows it, and on
  other ports), certificate checks and alerts for TCP hostnames, and the
  PROXY protocol per route. Tested with Postgres behind termination and a
  TLS service passed through.

  Notes:
  - **What changed:** rendering was already step 2's, so this step is the
    checks and the surfaces. `lb.CertTargets` (replaces
    `ServedHostnames`): HTTP hostnames on 443, then terminating tcp
    routes' on their own port, skipping taken ports. `CheckCertificates`
    dials each target through `gateway.HandshakeLeaf` (an `SSLRequest`
    and ALPN `postgresql` first for Postgres) at `Manager.PortAddress`
    (`TLSAddress`'s host, the route's port); `ServedCertificate.Port`.
    `Manager.Connect` (gateway/connect.go) backs `connect` on `POST
    /api/routes/test`, `routes test --connect` and MCP `test_route`:
    each backend dialed from Docktrine, then the handshake through the
    gateway (`lb.PortConnect` in `PortTestResult.Connect`). CLI `routes
    add` gained `--proxy-protocol`, `--postgres`, `--alpn` (`--tls
    passthrough|auto|certificate:<id>` with `--host` already worked). The
    Routes form: TCP TLS modes (none, passthrough, automatic, uploaded),
    a Postgres box when TLS ends here, the PROXY protocol select (no v1
    for UDP), notes for HTTP-01 and 443; passthrough routes' certificate
    column says "the backend's"; a Connect box in Test a URL for
    `tcp://`. `set_route`'s MCP text explains the TLS modes and PROXY.
  - **Decisions:** passthrough hostnames aren't certificate-checked (the
    backend's certificate isn't ours to alert on), but `connect` shows it.
    A hostname on an HTTP and a TCP route is checked once, on 443. A
    failed TCP handshake counts as missing (same `cert-missing` grace).
    `connect` skips the handshake while the load balancer is off and says
    so. Postgres routes still take their port alone: sharing by SNI after
    `postgres_tls` needs a `subroute` per SNI; not built, design says so.
    No ALPN field in the form (API/CLI only; Postgres sets its own).
  - **Tested for real:** `lb/test-gateway.sh` has a new last phase,
    `TestTCPTLSAgainstDocker` (`DOCKTRINE_LB_TEST_ONLY=tcp-tls` runs only
    it): a strict Pebble (no `VA_ALWAYS_VALID`, `httpPort` 80) resolving
    names through `pebble-challtestsrv` set to the load balancer's
    address, NPM behind, Postgres 16. psql 18 `sslmode=verify-full` by
    `SSLRequest` and by `sslnegotiation=direct` through the gateway with a
    Pebble certificate got over HTTP-01 for a name only the tcp route has
    (asserted in Caddy's log); passthrough by SNI on 443 next to an HTTP
    route and NPM's fall-through; on 7443 passthrough next to an uploaded
    certificate ending TLS with PROXY v1, unknown SNI closed; PROXY v2 on
    7002 (backend saw the test container's address); the check read
    `db.example.test` on 5432 and `b.example.test` on 7443 and opened
    `cert-expiry` for the expiring upload; `Connect` dialed Postgres and a
    closed port. The whole script passes. CLI, MCP and the form against a
    throwaway API; Playwright, 19 checks, no console errors.
  - **Traps:**
    - Pebble's `-dnsserver` takes `challtestsrv:8053` by name; give
      challtestsrv `-defaultIPv6 ""` or Pebble tries `::1`. The test sets
      the A answer with `/set-default-ipv4` once the load balancer is up.
    - The test container needs `--network-alias tester` for backends.
    - Playwright: sign in through the form (the API key in localStorage
      isn't enough; 401), and fetch with `X-API-Key`. There's a "Check
      now" button, so use `exact: true` for "Check". The cached browser
      is `chromium_headless_shell-1255/chrome-headless-shell-linux-arm64`.
  - **For later steps:** step 6's generated routes can use every TLS mode
    and `proxy_protocol` as is. Step 7: the "expose a database" playbook
    can use `routes test --connect` and `lb status`; `docs/routes.md`
    should say passthrough certificates aren't checked, and one Postgres
    route per port. `docs/swagger.*` still not regenerated (no `swag`).

- [x] **6. Apps' TCP and UDP routes.** `docktrine.yaml` as designed:
  deploys write their TCP and UDP routes (generated, to the node's
  WireGuard address, with the node's firewall pushed), destroys remove them,
  ports limited to `app_ports`, port conflicts between apps
  fail the deploy with a clear error, and the HTTP route options agreed in
  step 1. Manifest docs and `docktrine init` updated. Deploy a compose app
  with a database port and a UDP service, and reach both from outside.

  Notes:
  - **What changed:** `manifest/routes.go` (`HTTPOptions`, `RouteSpec`,
    `ParseSize`, validation; `http:`/`routes:` on `Environment` and
    `Spec`). `deploy/approutes.go`: `planAppRoutes` runs in `run()` before
    the router and refuses before anything changes (load balancer off,
    `app_ports`, node not on WireGuard, reserved port, TLS, deny list,
    conflicts naming `app/env`); node ports from
    `DOCKTRINE_ROUTE_NODE_PORTS` (40000-40999), kept by route name;
    `target.appPorts` are published as `<wg addr>:<node port>:<target>`
    (image: `publish()`; compose: `ports` on each route's service in the
    override). `lbRouter` writes the HTTP route (with `http:` options) plus
    the l4 routes in one replace; `npmRouter` goes through it when an env
    has or had l4 routes. `NodeFirewall`/`pushNodeAccess` after the load
    (rollback and destroy push again). Hub: `NodeConfig` adds
    `routePorts(address)` from the DB, `ApplyNodeAccess`;
    `wgnet.NodeAccess.Routes` renders tcp/udp INPUT and DOCKER-USER rules
    (configs without routes hash the same). `lb.GeneratedL4Route`,
    `GeneratedL4Name`, `DescribeRoutes` shows `tcp/5432`. Moves and
    `RerouteIngress` keep l4 routes (they replaced the whole env before),
    `LBHostnames` is HTTP only. CLI `routes app-ports [ports]`, the init
    template's commented `http:`/`routes:`, MCP `deploy` text,
    `docs/manifest.md` (HTTP options, TCP and UDP routes), a "Ports apps
    may take" form on the Routes screen.
  - **Decisions:** one route per port and protocol per environment; a
    node-port change pushes the node, an unchanged redeploy doesn't; a
    failed push fails the deploy; the gateway's own machine is any
    `unix://` node (published on 127.0.0.1, no push); `http:` needs
    hostnames; udp routes take no `tls`/`hostnames`. Design updated
    ("Built in step 6" under Apps).
  - **Tested for real:** two `docker:dind` (gateway from the installer,
    `--public --wireguard-endpoint <ip>`, local `v0.2.99` images; n1
    joined over WireGuard at 10.88.0.16). A compose app (Postgres `db` on
    5432, `alpine/socat` UDP echo on 27015, `publish: 15432:5432`): refused
    with no app ports, then deployed; from the laptop `psql -h <gw> -p
    5432` answered and the UDP echo replied; the log had the `publish:`
    note and "Letting the gateway in to the routes' ports on 10.88.0.16";
    n1's chains got `-s 10.88.0.1 -p tcp 40000` and `-p udp 40001`; `lb
    status` listed both ports open. An image app asking for 5432 failed
    naming `l4demo/prod's route`; on 27050 it deployed (nginx answered
    through the gateway), its `http:` set `X-Frame-Options: DENY` and a
    3 MB POST got 413 with `max_body: 2MB`. Redeploy kept node ports
    40000/40001 with no push; destroy removed the route, n1's 40002 rule
    and the gateway's 27050. Playwright on the app-ports form (stored
    value, save, a bad port's error, generated routes listed).
  - **Traps:**
    - The CLI's `apiURL` already ends in `/api`: `apiJSON("GET",
      "/lb/settings")`, not `/api/lb/...` (got `Not found`).
    - `ReplaceLBEnvironmentRoutes` only checks new routes against other
      environments' routes, not each other: `checkAppRoutes` and manifest
      validation cover an env's own routes.
    - A refused deploy still creates a deployment: count IDs when reading
      logs through the API.
  - **For step 7:** containers bound to the WireGuard address fail to
    start if Docker starts them before wg0 at boot (`cannot assign
    requested address`); `watchIngresses` only restarts the ingress, so
    route containers need the same (or a doc note). `docs/routes.md`
    should link the manifest's TCP and UDP routes; the destroy prompt
    still says "containers and hostnames". No app Domains section lists
    tcp/udp routes yet (the Routes screen does). `docs/swagger.*` still
    not regenerated (no `swag`).

- [x] **7. Installs, docs and the prd1-tor survey.** Upgrades change
  nothing until a TCP or UDP route exists. User docs in `docs/routes.md`
  and the manifest docs, the skill's playbooks (expose a database, a port
  that won't open). A short benchmark: TCP throughput and connection setup
  through the gateway against a port published directly. A runbook for
  moving any raw ports prd1-tor's apps publish today onto the gateway,
  rehearsed locally, written so the survey is read-only. Don't touch
  prd1-tor.

  Notes:
  - **What changed:** docs and a benchmark, no product code.
    `docs/routes.md`: "TCP and UDP routes" (ports, the gateway's firewall,
    port taken, TLS modes, PROXY, UDP sessions, testing, upgrades),
    "Moving a published port to the gateway", and the playbooks "Expose a
    database" and "A port that won't open" (the skill embeds this file).
    `docs/manifest.md`: the reboot note and the gateway-as-SSH-node limit.
    `docs/lb-benchmark.md`: "TCP routes", from `lb/bench/bench-l4.sh` and
    `bench serve|l4|tcp` (`lb/bench/l4.go`). Runbook:
    `docs/roadmap/l4-ports-prd1-tor.md` (survey, upgrade, path A
    `routes:` on a WireGuard node, path B a custom route to a port
    republished on `127.0.0.1`, checks, ways back, rehearsal).
  - **Installs:** nothing needed changing. Upgrade tested for real in a
    `docker:dind` gateway with the installer: v0.2.98 (`milestone/lb`,
    before phase 3) with a container publishing 5432, then `--upgrade
    v0.2.99`: containers, `iptables-save` and listeners identical, same
    config hash `26c24ddce592` and no new load, no `DOCKTRINE-LB-INPUT`, no
    `docktrine-wg`. Adding a tcp route started the agent; deleting the last
    removed the chain and the agent.
  - **Benchmark** (laptop, lb on the host network, client to the bridge
    address): open-connection round trip +0.1 ms, new connection +0.4 ms
    p50, ~5,300 new connections a second on one proxy core (published port:
    62,000), one connection 6.4-7.3 Gbit/s, 8 connections on 2 cores
    21 Gbit/s; the published port is in-kernel DNAT, so it's far faster.
  - **Design gaps found (written in the design's Apps section, not
    built):** the installer sets `DOCKTRINE_LOCAL_NODE=false`, so apps on
    the gateway's own machine run on an `ssh://` node to itself, which
    `routes:` refuses (not on WireGuard, can't join: it's the hub). The
    runbook's path B works around it. A later step could treat that node
    as local (`isLocalNode` in `deploy/approutes.go`). Route containers
    bound to a WireGuard address still aren't restarted after a node
    reboot (only the ingress is, by `watchIngresses`): documented only.
  - **Traps:**
    - A route enabled while the port is still held stays out for up to a
      minute after the port frees (the loop's `Interval`; a route change
      pushes at once). Rehearsed: 53 s without the port that way, 1.2 s by
      creating the route `--disabled`, republishing, then `routes enable`.
    - The laptop's Tailscale holds :443 on its own address: the bench's
      `l4` drops Caddy's HTTP app so the host-network lb doesn't bind 80/443.
    - `wg/Dockerfile` builds from the repo root: `docker build -f
      wg/Dockerfile .`.
    - `pgrep -f` with a pattern also matches your own shell's command
      line: kill by the exact PID.
  - **For later:** `docs/swagger.*` still not regenerated (no `swag`). The
    route dry-run doesn't say a port is taken right now (it says so once
    saved); the plan could. No app Domains section lists tcp/udp routes
    yet (step 6's note), and the destroy prompt still says "containers and
    hostnames".
