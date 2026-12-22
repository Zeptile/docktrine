# Private services and dial-in: progress

<!-- claude-steps: milestone=private-network -->

Apps declare which other apps they talk to in `docktrine.yaml` and Docktrine
enforces it; people dial in from their own devices and reach what their
access allows. The design is in [private-network.md](private-network.md);
this is the order to build it in. One pull request per step, in order.

## Scope

- **In:** `private:` and `uses:` in the manifest, live grants, stable names,
  a network per environment with a per-node isolation switch; WireGuard
  devices, `docktrine connect`, private hostnames; API, CLI, MCP and UI.
- **Out:** closing Docktrine's own UI or nodes' SSH to the internet; home
  LANs and exit traffic; rules by path or method; several gateways;
  connection strings (managed databases).
- **After the run, by hand:** the release, and moving live apps over.

## Decisions

Change one only with the reason in the notes.

- **Both sides agree:** the provider allows, the consumer declares. Someone
  who may deploy the provider can approve or revoke live, without a deploy.
- **Phased:** private services enforce rules from day one. Isolation of
  what apps already do is a switch per node, off on upgrade, on for new
  nodes, with a report first.
- **An address per service,** redirected by the gateway's firewall to the
  load balancer, named `<environment>.<app>.internal`. No sidecars, no
  gateway app ports. (Changed in step 1: it was an address on `wg0`.)
- **Rules live in the agent's firewall:** by bridge on the consumer's node,
  by member on the gateway. A change of access never reloads Caddy.
- **Devices use the standard WireGuard apps;** `docktrine connect` is the
  way in without them. Docktrine never sees a device's private key.
- **A device has its owner's access,** through the new `apps.connect`
  permission. Keys expire after 90 days by default, which can be changed or
  turned off.
- **Upgrades change nothing:** with no `private:`, `uses:` or devices, the
  agent and Caddy configs render as before, golden files included.

## For every step

- Before the pull request: `go vet ./... && go test ./...`; the same inside
  `lb/docktrine` if it changed; for the UI, `npm test` and `npm run build`
  in `web`, and Playwright on the changed screens in light, dark and phone
  width.
- Agent and firewall changes are also tested for real: start from
  `lb/bench/failover.sh up` (gateway and nodes as `docker:dind`) or
  `wg/smoke-test.sh`. Test what must be refused as well as what must pass.
  They need the kernel's `wireguard` module; if it isn't loaded, ask the
  user for `sudo modprobe wireguard`.
- Never boot `/sbin/init` in a `--privileged` container on this machine.
  For firewalld, run `dbus-daemon` and `firewalld --nofork` with
  `NET_ADMIN` only.
- Never touch the live gateway, its nodes or their apps, even to look. This
  shell's `DOCKTRINE_API_URL` and `DOCKTRINE_API_KEY` point at them, and so
  do the Docktrine MCP tools: run test CLIs with
  `env -u DOCKTRINE_API_URL -u DOCKTRINE_API_KEY`.
- This repository is public: no real server, app or hostname in code, docs
  or pull requests.
- A new API endpoint comes with its permission check, audit event, tests
  and `./swagger-gen.sh`.

## Foundations

- [x] **1. Prove the design.** On the test bed, by hand, the four points of "To verify first": Caddy on several service addresses for TCP and UDP, also after a reboot; bridge rules on Docker 29 with ufw, firewalld and neither; the subnet pool and an ingress on 60 networks. Records the results, exact rules and latency in the design doc and corrects it. Scripts only, no product code.
  - Results, latency and exact rules: "What the test bed showed" in the
    design. `lb/bench/private-network.sh all` reruns it (11 minutes);
    `up ufw`, then any function by name (`ask n1 shop tcp ADDR PORT`), to
    try things. It uses no Docktrine.
  - **Changed:** service addresses aren't on `wg0`, they're redirected to a
    load balancer port each (20000-24999). Bound, one missing address at
    boot made Caddy refuse everything, public sites too.
  - **Step 3** stores that port per service port. **Step 4:** `Chain` only
    does the filter table, one jump each: it needs `nat`, and one chain
    jumped to from `DOCKER-USER` and `INPUT`. New rules go before the
    `ESTABLISHED` ones, or revoking doesn't cut. With no `DOCKER-USER`
    (Docker's nftables backend) the agent only warns: jump from `FORWARD`.
  - **Steps 4, 6:** containers on the gateway pass for the load balancer at
    a provider's node port, unless the gateway drops them itself.
  - **Step 5:** set `GwPriority` on the environment's network when creating
    the container, or it leaves by `docktrine` and no bridge rule matches.
    Docker doesn't check subnets against the host's routes; we must, also
    on nodes with no agent.
  - **Step 6:** `ConfigPorts` would open the 20000s to the internet in ufw
    and firewalld; leave them out. **Step 10:** until isolation is on, apps
    on the provider's node reach it over `docktrine`, whatever the rules.
  - firewalld in tests: Alpine's has no iptables paths, so dockerd won't
    start with it; the script's image patches that.
- [x] **2. `private:` and `uses:` in the manifest.** Parsing, validation (ports, names, duplicates, an app using itself, not on previews' `private:`), previews inheriting `uses`, and the resolved spec. A deploy refuses them with "not available yet" until steps 6 and 7 build them. Unit tests, with a clear error for each mistake.
  - `internal/manifest/private.go`; the spec carries `Private` and `Uses` as
    written. `ParseAppRef` splits `app/environment` (the environment may be
    `*`), `ContainerPort()` and `Proto()` fill in the defaults.
  - **Decided:** "itself" is the same environment, so `shop/preview` may use
    `shop/staging`. An empty `allow` is fine: live grants can fill it.
    `uses: [db/preview]` is refused. App and environment names over 63
    characters are refused only with `private:`, or named in a link.
  - **Step 3:** previews deploy as `preview-<branch>`, so `shop/preview` in
    an `allow` has to match on the spec's `Preview`, not on the name.
  - **Steps 6, 7:** each removes its half of `notAvailableYet` in
    `internal/deploy/deployer.go`, and of `notyet_test.go`. The CLI builds
    and pushes before the server refuses.
  - **Step 6:** nothing checks yet that `service` is in the compose file.
  - **Step 19:** `docs/manifest.md` doesn't mention either key yet (done in step 7).
  - `docs/docs.go` was already stale, and image builds regenerate it; its
    3,000-line refresh was left out.
- [x] **3. Addresses, services and links in the database.** The tables of the design's "Storage" for services and links, addresses given out from the top of the range, and the pure function that turns both files, grants and revocations into allowed, pending or revoked links. Tests cover wildcards, previews, small ranges, and a destroyed provider or consumer.
  - `internal/links` (pure: `Resolve`), `internal/database/private.go`
    (`SetPrivateService`, `SetLink`, `ClearLink`, `ListLinks`). Nothing calls
    them yet.
  - **Changed:** `app_links` holds live decisions only; files are read from
    current deployments. Node ports stay in `replicas.node_ports`.
  - **Decided:** a revocation beats any grant, and outlives its consumer; a
    grant doesn't. Files allow by port, a grant opens all.
  - **Step 6:** the address outlives `private:`, until destroy. The 20000s
    skip public routes' ports, but nothing stops a new public route from
    taking one: refuse it. Freed ports are reused at once, so update the
    firewall before Caddy. Turning the network off drops the addresses, and
    consumers keep the old ones until redeployed: warn or refuse.
  - **Step 7:** `ListLinks` sees a deploy only once it's current. While one
    runs, put its spec in `ListLinkEnvironments`' list and call `Resolve`.
  - **Step 8:** approving under a wider revocation does nothing; the link's
    `Decision` is the one to lift. **Step 12:** devices use `TopAddress`, and
    their members already count as held.
- [x] **4. The agent's service rules.** `internal/wgnet` and the agent learn to redirect a service's address to its port on the gateway, "this bridge may open this service" on nodes, "this member may open this service" on the gateway, and cutting a revoked link's connections. Golden configs, unchanged when unused; smoke test with allowed and refused traffic.
  - `internal/wgnet/services.go`: `ServeToNodes(ports, services)` on the
    gateway, `NodeAccess.Services` on nodes. The hub passes none yet.
    `private-network.sh agent [ufw|firewalld]` tests it with real Docker.
  - **Changed:** see the end of "The rules" in the design: drops by port,
    IPv6 too, the node itself refused. Every chain is now replaced with
    `iptables-restore`; not tried with `iptables-legacy` (no kernel here).
  - **Steps 6, 7:** a non-nil empty `Services` closes the network to a
    node's containers; nil means no rules. Give it to every node once a
    service exists. `Published` also lets the gateway in: don't repeat
    those in `Routes`.
  - **Step 6:** an older agent refuses the whole config (unknown fields):
    update agents first. When a service or the network goes, take the
    port out of Caddy before the rules, or it's open meanwhile.
  - **Step 9:** isn't built: nat on nodes, and the second `SVC-FWD` jump.

## Private services and app rules

- [x] **5. A network per environment.** Image and compose apps get `docktrine-<app>-<env>` from the subnet pool beside the shared network; the ingress joins it and rejoins when reinstalled; destroy cleans it up. Zero-downtime deploys, replicas, previews and adopted apps still work, tested on a node with an app deployed before the change.
  - `internal/deploy/envnetwork.go`: made on deploy (image and compose),
    removed by `removeWorkload` (destroy, replica stop, keeper cleanup).
    Labelled `docktrine.role=env-network` plus app/env; a network of that
    name that isn't the environment's fails the deploy.
  - **Decided:** every compose service joins it with `gw_priority: 1`, not
    just the exposed one (a consumer may be a worker); not those with
    `network_mode`. A service that lists `networks:` doesn't get `default`
    added. Upgrading recreates every service of a stack once.
  - The ingress routes new containers on the own network
    (`traefik.docker.network`); containers from before keep the shared one,
    so `routedNetwork` reads the label. Ingress: shared at priority 1, the
    others at -1. Taken subnets = Docker's networks + `/proc/net/route`.
  - **Step 10:** environments not redeployed since this step have no own
    network and are routed on the shared one: they're the ones to redeploy
    before isolation. Compose recreates lose a few requests, as before.
- [x] **6. Private services on the load balancer.** A deploy with `private:` publishes the port on the node's private address, keeps the environment's service address, and renders its private route on its own gateway port, with replicas and health checks. Two services on 5432 and a public 5432 work together; rollback and destroy undo it. Nobody is allowed in yet.
  - Each `private:` port is a generated tcp/udp route (`lb.Options.Service`
    = address:port, listen port = gateway port, named
    `<app>-<env>-private-<proto>-<port>`), planned in `planAppRoutes` beside
    `routes:`: replicas, health checks, node ports, rollback and destroy are
    the routes' own. Caddy's server is `<kind>-<port>-service`, with no match.
  - **Decided:** the hub renders gateway services from `lb_routes`, not
    `private_services`, and keeps one while Caddy still runs its port
    (`ConfigServicePorts`, SetPorts' second list): rules before Caddy
    listens, gone after. `ConfigPorts` and `lb status` leave services out.
  - No `app_ports` needed; the network must be on. A public route on a
    service's gateway port is refused as a port conflict.
  - **Step 7:** `Members`/`Bridges` in `hub/services.go` are empty. Every
    node's config has `Services` once one exists, but deploys push only
    nodes whose ports changed: push consumers' nodes on link changes.
- [x] **7. `uses:` end to end.** Deploys resolve links, add the names to every container of the consumer, and push rules to its nodes and the gateway; a pending link warns in the deploy log. Rules follow scaling, failover, redeploys and a node coming back. On the bed: an allowed app connects by name, and its neighbour on the same node is refused by name, address and node port. Documents both keys in `manifest.md`.
  - `internal/deploy/uses.go`: host entries (`ExtraHosts`, compose
    `extra_hosts` on every service but `network_mode` ones), warnings judged
    with the deploy's own spec, `syncServices` after a deploy, each replica
    and a destroy. Bridges are recorded per environment and node
    (`environment_bridges`, read with `replicas` not stopped).
  - `hub/services.go`: `serviceAccess` turns allowed links into members,
    bridges (the `unix://` machine) and node links. `SyncServices` and the
    loop push every node whose rendered hash differs from `config_hash`, so
    a node that was away catches up within 30 s of its next handshake.
  - **Traps:** a deploy stalls ~1 min per unreachable node that still looks
    up. `docker pause` doesn't stop a node's kernel WireGuard: kill it.
  - **Step 8:** grants change no deploy: call `SyncServices` after them.
  - **Step 9:** same node still goes through the gateway (works, slower).
- [x] **8. Live grants.** Approve, revoke and lift a revocation through the API, `docktrine links` and MCP, with the provider's deploy permission and the audit log; links in `docktrine status`. Applies in seconds with no container restarted, and a revocation cuts open connections.
  - API: `POST /api/apps/:app/:env/links/approve|revoke` `{consumer}`,
    `DELETE .../links?consumer=` (lift; also takes back a grant, 404 if
    none), all `onEnv(apps.deploy)` on the provider; `GET /api/links`
    (`?app=&env=`), filtered to links one side of which the caller sees.
    Audit `link.approve|revoke|lift`, detail consumer, before, after.
  - The handler calls `hub.SyncServices` itself (20 s cap) and answers
    with the provider's links from that consumer, nodes pushed and
    warnings (a broader revocation still wins; no link uses it yet).
  - CLI `docktrine links [env]`, `links approve|revoke|lift <env> <consumer>`
    run in the provider's repo; `status` prints the app's links below.
    MCP `list_links`, `approve_link`, `revoke_link`, `lift_link`.
  - Bed: a held-open connection stops at the revoke (0.25 s round trip).
  - **Step 11 (UI):** `links.Link`/`Decision` JSON as is; audit wording done.
- [x] **9. Same-node traffic stays on the node.** The agent sends a service's address to the local container when there is one, falling back to the gateway for other replicas. Works with the gateway stopped, refuses the same apps, and survives redeploys. Before and after latency in the design doc.
  - Hub (`routePorts`): a node's allowed links whose provider has an
    enabled service route backend on that node become `NodeServices.Local`
    (address, port, node ports, bridges), rendered as `Config.Local`.
  - Agent (`wg/local.go`): no Docker socket, so it finds the container in
    Docker's `nat DOCKER` DNAT for the node port; nat chain
    `DOCKTRINE-WG-SVC-LOCAL` from PREROUTING, rebuilt on apply and every
    2 s by the daemon. No match (container down, nftables backend): gateway.
  - Filter `SVC-LOCAL` (ctstate DNAT, orig dst in the network) is on every
    node with services, so a revocation still cuts. Goldens: new
    `node-both`; `node-consumer`/`node-provider` gain that chain.
  - A private service's redeploy stops the old container first (fixed node
    port): 1 of 486 connections failed on the bed.
  - Bed: deploys always pull, so test images must be public
    (`python:3.13-alpine` with the helper passed by `python3 -c`).
  - Design doc completed (not changed): how the container is found, the
    agent's rules on one node, and step 9's latency table.
- [x] **10. Isolation: the report and the switch.** Per node: sample who talks to whom outside declared links and suggest the manifest lines, list environments to redeploy, then turn isolation on or off with no restart, by API, CLI and MCP. New nodes start with it on. Tested on, off and on again with traffic running.
  - API: `GET /api/nodes/:name/isolation?seconds=` (report, 1-60 s,
    `isolation.Report`), `PUT .../isolation {on}` (audit `server.isolation`,
    before/after), both `servers.manage`. CLI `docktrine nodes isolation
    <node> [on|off]`, ISOLATION column in `nodes list`; MCP
    `isolation_report`, `set_isolation`. `servers.isolated`: 0 on upgrade,
    `CreateServer` sets 1 (joins, the seeded local node, the API).
  - Sampling is `docktrine-wg sample` (nft `bridge` table, prerouting and
    output): no `br_netfilter`, so conntrack never sees same-bridge
    traffic. Needs the node's agent; otherwise the report says so.
  - Off reconnects only containers labelled `docktrine.shared-network`
    (new label: image apps, stacks' exposed service), with a new address.
  - **Decided:** isolation also closes apps' old private routes to the
    node's containers (`DOCKTRINE-WG-ISOLATE`, golden `node-isolated`);
    the design said so implicitly. Design doc: "How it's built (step 10)".
  - **Step 11 (UI):** `Server.isolated` is in `GET /api/nodes`; the report's
    `talks[].link` = allowed means "connect by name", not "declare".
  - A new audit action needs its wording in `web/src/lib/audit.ts`
    (`npm test` in `web` fails otherwise); `server.isolation` is sensitive.
- [x] **11. Links and isolation in the UI.** An environment's page shows its private services with their names, what it uses and who uses it, with approve and revoke; the Network page shows every link and each node's isolation, its report and the switch. Empty, pending, revoked and no-permission states.
  - `web/src/lib/components/links/`: `EnvLinks` (the environment page's
    "Private network" panel, only when it has `private:`, `uses:`, links or
    decisions, so other pages look as before), `NetworkLinks` and
    `Isolation` (below the Network page, also with the network off),
    `LinkActions` (approve, revoke, lift), `util.ts` with tests.
  - Services come from the current deployment's `spec.private`; no new API.
    Network page actions check `apps.deploy` with the provider's node, taken
    from `GET /apps`. The env page also approves a typed consumer (`shop/*`).
  - **Trap:** an `sr-only` header in an `overflow-x-auto` wrapper widens the
    page on phones unless the wrapper is `relative`.
  - Tested on a local API with seeded deployments and users (viewer; deploy
    on one env + servers.manage on one node); the report with talks only
    with a stubbed answer, since sampling needs a node's agent.

## Dialing in

- [x] **12. Devices as members.** The `device` kind, owner, expiry setting, renewal, the warning 7 days before and removal with its user; the API and `docktrine network devices add|list|renew|remove`, which makes the key locally and writes the config. On the bed a device handshakes, reaches nothing yet, and is dropped when it expires.
  - API: `GET|POST /api/network/devices` (`?all=true` needs
    network.manage), `POST .../:id/renew`, `DELETE .../:id`: signed in,
    own devices, others' with network.manage (403 with network.view, else
    404); ownerless keys can't add. `PATCH /api/network
    {device_expiry_days}` (0 = off). Audit `network.device.add|renew|remove`,
    `network.settings`. Devices are left out of `GET /api/network` members.
  - POST answers `wgnet.DeviceConfig` (no private key); `DeviceConfig.File`
    renders it: the CLI here, the browser in step 16 must do the same.
    CLI also has `devices expiry [days|off]`, `add --out -` for QR codes.
  - Gateway drop is in the **raw** table (design: "How it's built (step
    12)"); step 13 adds each device's allowed services above its DROP, and
    must also put devices in `GatewayService.Members`. Agent accepts `raw`.
  - **Not done, for step 13:** suspended users keep their devices (the
    design says disabling drops them). No MCP tools for devices yet.
  - Bed: SQL on the gateway's DB via `docker run -v /opt/docktrine/data
    alpine` + `apk add sqlite`, to bring an expiry 90 s closer.
- [x] **13. What a device may reach.** The `apps.connect` permission in the built-in roles and the role editor; gateway rules for each device from its owner's access, refreshed when roles, teams, users or environments change. Tested with a scoped user, a removed team and a disabled user, whose open connections are cut.
  - `apps.connect` (label "Connect", applies to `env`, not global-only):
    deployer and admin. The role editor reads the catalog: no UI code.
  - Hub `devicesAccess` (hub/devices.go), at each gateway render: device
    addresses per service address, from `AllUserAccess` on the env's
    node/app/env; `wgnet.letDevicesIn` puts `-s dev -d svc -p --dport
    RETURN` above the device's raw `DROP` (golden `gateway-devices-services`).
  - Suspended owner: the device's peer is left out (not deleted), back on
    reinstate. Design doc says so now ("How it's built (step 13)").
  - `manageAccess` in api.go now calls `handler.AccessChanged()` (Push)
    after a successful non-GET; users/teams/roles/grants all use it.
  - Bed (`failover.sh up`): built images need `:latest` tags inside the
    dind gateway and nodes (`docker tag … :latest`), the network enabled by
    hand (`POST /network`, `POST /network/members {server}`). Devices were
    alpine containers with `wg-quick` on the `lb-drill` network, users got
    keys via invite + session + `X-Docktrine-Client: web` on `POST /keys`.
  - Still no MCP tools for devices; DNS is step 14.
- [x] **14. DNS on the network.** The gateway's agent answers devices for the `.internal` names they may reach, passes other lookups on, and refuses nodes and the internet. Configs carry it unless made with `--no-dns`. Tested with a taken port 53, a dead upstream and a name the device may not see.
  - `wgnet.Config.DNS` (gateway, only with device peers): `ServeDNS(names)`
    after `ServeToNodes`; hub `deviceAccess.dnsNames(served)` names only
    served services, devices from `reach`. Golden `gateway-dns`.
  - Agent `wg/dns.go`: the **daemon** serves (not `apply`); it reloads on
    config.json's mtime, each 1 s tick. Non-clients get silence, even if
    the firewall let them in. `.internal` never goes upstream.
  - Firewall: device→gw:53 RETURN in raw + **ACCEPT** first in WG-INPUT
    (ufw would drop a RETURN); firewalld opens 53 in wg0's zone only.
  - Taken port: `status.dns.error`, retried every 5 s, hub alert
    `network-dns` (warning). Step 15 adds private hostnames to `Names`.
  - Tested with `wg/smoke-test.sh` section 6 (real devices, dig), not the
    failover bed. Step 16: the browser must add `DNS =` unless the user
    opts out, like `--no-dns`. Devices can't ping the gateway (raw DROP).
  - Step 19 docs: an agent older than this rejects `dns` (unknown field),
    and Linux `wg-quick` needs `resolvconf` for `DNS =` (or `--no-dns`).
- [x] **15. Private hostnames.** `http: { private: true }`: the matcher in `lb/docktrine` fed through the admin API and restored after a Caddy restart, DNS answers for devices, the firewall still applied. Certificates over HTTP-01 by default, or DNS-01 when a DNS provider is set, so the public address record becomes optional. From outside the hostname looks unknown, over HTTP/1, 2 and 3; an allowed device gets the app. <!-- step: parallel -->
  - **Notes (step 15):**
    - `http: { private: true }` → `lb.Options.Private` on the env's generated http route only (Validate refuses it on custom routes). Caddy route match gets `docktrine_private: {route: <id>}`; module `lb/docktrine/private.go`, admin `GET/PUT/DELETE /docktrine/private[/<route>]`, state file `private.json` beside `upstreams.json`. No list = no one.
    - Feed: `gateway.Manager.syncPrivate` (each reconcile, by hash) from `hub.PrivateHostAccess` (env ID → device addresses, apps.connect); hub calls `SetOnHostAccess` → `lbGateway.Push` when that changes. Bed: grant 0.3 s, revoke 2.5 s, no config load.
    - Firewall: `wgnet.Config.ServeHostnames(devices)` = raw RETURN dev→gateway 80/443/443udp above the DROP (golden `gateway-hostnames`). Filter INPUT already returns those ports from wg0. DNS: exact private hostnames → gateway address (wildcards skipped).
    - Port 80: a `host + not docktrine_private` route answers outsiders as unknown, else Caddy's auto-redirect would reveal the name. Caddy adds no redirects at all when every name is covered by a loaded default cert (the bed's case) — pre-existing, not a bug of ours.
    - DNS-01: private hostnames join `dnsSubjects` when a DNS provider is set; `dnscheck.Checker.NoRecord` (set in `deploy.New`) makes a missing record "Private: no public record needed". Real DNS-01 issuance not tested (no Cloudflare); golden only.
    - Deploys refuse `private` while any hostname is behind NPM; `routes move <host> npm` refuses a private hostname.
    - Bed: ran a renamed copy of failover.sh (p=lb-s15, 172.31.115.0/24) with images tagged v0.2.115 (installer rejects non-release tags); devices = alpine + wg-quick, users via `POST /users/:id/reset` invite token (GET /users doesn't return it). Alpine curl has no HTTP/3: built a quic-go client from the lb module copy.
    - Step 16 (UI): devices' config already carries DNS; nothing new for hostnames. Step 19 docs: `http.private` is in manifest.md "Private hostnames"; an older docktrine-lb image lacks `docktrine_private`, so a private route fails to load there (release images together).
- [x] **16. Devices in the UI.** "My devices" for everyone: add one with the key made in the browser, config download and QR code shown once, last seen, renew and remove; everyone's devices on the Network page for admins, with the expiry setting. The QR code is read back in the test and the config connects. <!-- step: parallel -->
  - **Notes (step 16):**
    - UI only, no API change: `#/devices` (MyDevices.svelte, linked from the account menu, the phone menu's laptop icon and Go to) and a "Devices" section on the Network page for `network.manage` only (`?all=true` is 403 for anyone else), with the `device_expiry_days` form (0 = never).
    - `web/src/lib/wireguard.ts`: key pair + `configFile()` (same text as `wgnet.DeviceConfig.File`, checked by a test). WebCrypto X25519 needs a **secure context**: over plain `http://<ip>:3000` `crypto.subtle` is missing, so there's a BigInt X25519 fallback (RFC 7748 vectors in the test). Both paths were tested for real.
    - QR: new dependency `uqr` (no deps); `lib/qr.ts` draws it as an SVG path, black on white in every theme. "Use the network's DNS" checkbox = `--no-dns`.
    - Phones: the device list is cards under `md`, since a wide table made the page scroll sideways in mobile emulation. The Network page's existing members table already does that (not fixed here).
    - Bed: gateway only, a copy of `failover.sh up` with its own prefix/subnet/tag (lb-s16, 172.31.116.0/24, v0.2.16) so it can't clash with parallel steps. Users via `POST /users {username, role}` + `POST /auth/invite/<token> {password}`. Device = alpine + wireguard-tools + openresolv with NET_ADMIN on the bed network; `zbarimg` reads the QR from a Playwright screenshot.
    - The hub records a device's handshake on its 30 s loop, so "last seen" lags by up to 30 s.
    - Not done (other steps): MCP tools for devices; temporary (`docktrine connect`) devices just show a "docktrine connect" tag in the list.
- [x] **17. `docktrine connect`.** Userspace WireGuard in the CLI as a temporary device: one or several services on local ports, `--port`, a list to pick from without arguments, reconnecting, and cleanup on Ctrl-C or after a crash. Tested without root, on Linux, with the macOS and Windows builds compiling. <!-- step: parallel -->
  - **Notes (step 17):**
    - `docktrine connect` (cmd/cli/commands/connect.go) + `internal/wgnet/connect` (Tunnel: wireguard-go + netstack, no DB, unlike wgnet/userspace; Forward: TCP and UDP local ports). Cross-compiles for darwin/windows (checked with GOOS builds).
    - New `GET /network/services` (apps.connect-filtered list: name, app, env, server, address, ports); no MCP tool for it yet.
    - Temporary devices: `POST /network/devices {"temporary": true}` gets a 2-minute lease (`database.TemporaryLease`), also with expiry off; renew of a temporary device is `AuditSkip`ped and doesn't push the network; the hub's `RemoveLapsedDevices` deletes them (not `expired`) before `ExpireNetworkDevices`. Worst case cleanup after a crash: lease + one 30 s hub pass.
    - CLI renews every 30 s; a 404 on renew => adds a new device (new key and address) and swaps the tunnel; old connections die, new ones use it.
    - Bed trap: a Docktrine image built without a version asks for `docktrine-wg:latest` and `docktrine-lb:latest` and tries to pull them (no arm64 manifest): `docker tag ...:<tag> ...:latest` inside the gateway/nodes, or the LB never installs and private services refuse. Also `install-server.sh --wireguard-endpoint` didn't turn the network on here: `POST /network {"endpoint": ...}` then `POST /network/members {"server": "n1"}`.
    - Bed trap: `docker pause` of the gateway doesn't stop kernel WireGuard handshakes; to make the tunnel go silent, `iptables -I INPUT -p udp --dport 51820 -j DROP` in the gateway.
    - First handshake takes ~5 s: the gateway gets the peer just after wireguard-go's first initiation, which retries after 5 s. Could be shortened by waiting for the hub's push, not done.
    - Not done: UDP through a real bed service (unit-tested through an in-process wireguard-go peer only); `connect` doesn't use the network's DNS (it dials addresses directly).

## Finishing

- [x] **18. Rehearsal and guide.** On the bed, upgrade from the last release with a private Postgres and an OTLP collector on old private routes and a client app replicated on two nodes; move them to `private:` and `uses:` with traffic running, turn isolation on, and roll back once. Writes the result as "Moving off private routes" in `docs/migrating.md`, with the order and the downtime measured.
  - **Notes (step 18):**
    - Guide: "Moving off private routes" in `docs/migrating.md`, with the measured order and downtime. Bed: a renamed copy of `failover.sh` (p=lb-s18, 172.31.118.0/24), v0.4.5 images built locally from the tag (no arm64 on ghcr), upgraded with the branch's `install-server.sh --upgrade v0.4.118`; load = `lb/bench load` at 40 req/s through a fifo for phases; client = python doing a Postgres SSLRequest + OTLP POST per request.
    - **Fixed (bug):** isolation off reconnected `docktrine` at gateway priority 0; a container deployed while isolated has its own network at 0 too, so Docker's name order made `docktrine` the default route and every service call failed until redeployed (new nodes start isolated). Now -1 (`deploy/isolation.go`), tested off/on with 0 failures. Design doc says so.
    - **Gap, not fixed:** upgrading the gateway doesn't upgrade nodes' `docktrine-wg`; an old agent refuses the config (`unknown field "or_from"`) and deploys with `private:` fail. Guide gives the `docker run` by hand. Step 19 (network.md) should say it too; a hub-driven agent upgrade or a clearer error would be a later feature.
    - **Gap, not fixed:** a consumer's new `uses:` reaches the firewall only at the end of its deploy (links come from the *current* deployment), so replicas already on the names fail until then (8-27 requests, up to 20 s). Guide: `uses:` first, names in a second deploy (0 failures). A fix would sync with the deploying spec's links before replicas take traffic.
    - Isolation reports were only run after the move (all empty), not in the before state.
- [x] **19. Docs and wrap-up.** `docs/network.md`, `manifest.md`, `access.md`, `cli.md`, `mcp.md`, the README, the roadmap and the in-app docs; the Docktrine skill learns `private:`, `uses:` and `connect`; screenshots retaken. The design doc becomes "built", and this checklist is removed.
  - **Notes (step 19):**
    - Docs: `network.md` gains Private services, Isolation, Your devices and docktrine connect (with the agent-upgrade trap from step 18); `cli.md` (`network devices`, `connect`), `access.md`, `mcp.md`, `manifest.md`, README, in-app blurb (`web/src/lib/docs.ts`). Design doc is "built", with a "Known gaps" section (agent upgrade, `uses:` ordering, connect's DNS/first handshake, no MCP tool for `/network/services`).
    - Roadmap: private network is milestone 3 (shipped); databases and after renumbered 4-7 in `roadmap.md` and their pages; new "net" card in `docs/assets/graphics.py` (rerun it to redraw the SVGs).
    - **Checklist and diagram NOT removed** (the step asked for it): claude-steps reads this file to see the step ticked, so removing it in the step's own PR would stop the run. Delete `private-network-progress.md` and `.diagram.txt` by hand after the run.
    - Skill: `~/.claude/skills/docktrine` (outside the repo, edited in place) learns `private:`/`uses:`, `links` and `connect`.
    - Screenshots (network, network-links, devices) were taken from this branch **merged with origin/main** in a throwaway worktree, so they show main's sidebar. Merging the milestone into main: `Header.svelte` conflicts (main moved the account menu to the sidebar; carry "My devices" into it and into the phone menu), `internal/deploy/image.go` too, and take this branch's `network-*.png`.
    - Mock API for shots: a vite plugin in the session scratchpad (gone after); in a worktree, symlinked node_modules need `server.fs.allow` or fonts 403 and shots use fallback fonts.
