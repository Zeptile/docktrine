# Milestone 1: Load balancer

**Status:** built (phases 1 to 4; more under [Future improvements](#future-improvements)) · **Engine:** Caddy, with our own modules ·
**Replaces:** Nginx Proxy Manager on the gateway

A load balancer built into Docktrine that routes TCP, UDP and HTTP traffic
by rules. It already knows every app, environment, node and hostname, so it
creates, changes and removes routes as apps deploy, with no hand-made proxy
hosts. It is built for performance and for redundant setups: several
instances, health-checked backends, and clones started on demand. A
WireGuard network managed by Docktrine connects the gateway, the nodes and
Docktrine itself, so nodes can sit anywhere, even behind NAT.

## Why

- **One less dependency.** Today the gateway runs Nginx Proxy Manager, and
  Docktrine drives it through its API (`internal/npm`). NPM only does HTTP
  well, keeps its state in its own database, and can drift from what
  Docktrine thinks is deployed.
- **More than HTTP.** Databases (milestone 2), game servers, MQTT, SMTP,
  DNS and anything else on raw TCP or UDP can't go through NPM's proxy
  hosts. Apps publish ports on nodes instead, with no failover.
- **Nodes anywhere.** Each node now needs an SSH tunnel or a reachable
  address for its ingress port. A private network removes that.
- **Redundancy.** The gateway is a single point of failure, and one
  environment runs on one node. A real load balancer is the base for
  running environments on several nodes and several gateways.
- **Groundwork.** Managed databases need stable endpoints that follow the
  primary on failover. Blob storage needs one entry point in front of many
  nodes. Both want a private network between nodes.

## Goals

- Route HTTP and HTTPS by hostname, path, header and method, and TCP and UDP
  by port, with TLS passthrough or termination (SNI for TCP).
- Generate routes from apps: an environment's hostnames, published ports
  and ingress become routes without extra configuration. Custom rules sit
  next to the generated ones.
- Certificates from Let's Encrypt (HTTP-01, and DNS-01 for wildcards), plus
  uploaded certificates, renewed automatically.
- Replicas of an environment across several nodes, with health checks,
  weights, sticky sessions, and draining during deploys.
- Failover: a dead replica, node or load balancer instance is taken out of
  traffic without anyone stepping in, and Docktrine replaces lost
  replicas on healthy nodes.
- A private WireGuard network for the gateway, the nodes and Docktrine,
  with routes able to target addresses on it. Nodes can change IP or sit
  behind NAT, like a desktop at home lending spare compute.
- More than one instance, on the gateway and on nodes, sharing one
  configuration, with clones started on demand.
- Fast: configuration changes apply without dropping connections, and the
  data path adds as little latency as possible.
- Visibility: traffic, errors and latency per route in the dashboard, plus
  access logs.
- Everything above can be driven by an AI assistant through the MCP server
  and the Claude Code skill, with the same permissions and safety checks as
  a person.
- A migration path from NPM: import its proxy hosts, run both side by side,
  move hostnames over one at a time, then remove NPM.

## Non-goals (for now)

- A global, multi-region anycast network or a CDN.
- A full WAF. Basic rate limits and IP allow and deny lists are in scope.
- Replacing the Traefik ingress on each node in the first phases. It stays
  as the router inside each node until the load balancer can reach
  containers directly (phase 4).

## How it fits

| Today | With the load balancer |
| --- | --- |
| NPM proxy host per hostname, created through `internal/npm` | A route per hostname, generated from the environment |
| One ingress port per node behind NPM | The same, or the load balancer routes to containers directly |
| An SSH tunnel or reachable address for each node's ingress | The node's address on the WireGuard network |
| Publish a port on the node for raw TCP | A TCP or UDP route with a stable public port |
| One environment on one node | Replicas on several nodes, with failover |
| DNS check against the gateway | DNS check against the load balancer's addresses |
| One gateway | One or more load balancer instances |

## Decisions

### Engine: Caddy

The data plane is Caddy, built with
[xcaddy](https://github.com/caddyserver/xcaddy) into our own image,
`ghcr.io/zeptile/docktrine-lb`. Why:

- **The whole config is one JSON document** behind an admin API. Docktrine
  renders it from its own database and loads it, and Caddy swaps it in
  without dropping connections.
- **Certificates come built in**: ACME with HTTP-01, TLS-ALPN-01 and DNS-01
  (the provider modules are compiled in), OCSP stapling, renewal, and
  storage that several instances can share.
- **Our own Go modules compile in.** Middleware, layer-4 handlers, load
  balancing policies, upstream sources, health checks and metrics can all
  be written as Caddy modules. That's where Docktrine-specific behaviour
  lives.
- **TCP and UDP** come from [caddy-l4](https://github.com/mholt/caddy-l4),
  which is compiled in from the start, because phase 1 already needs SNI
  routing (see [Side by side with NPM](#side-by-side-with-npm)).
- **It runs from its last config.** With `--resume`, Caddy saves every
  loaded config and starts from it on restart. Traffic keeps flowing when
  Docktrine is down.

**When we'd leave Caddy:** if we hit a real limit, such as reload cost
with many routes that dynamic upstreams can't fix, or work below the Go
network stack (eBPF, kernel bypass, anycast). Then the plan is a custom Go
proxy that keeps [certmagic](https://github.com/caddyserver/certmagic) (the
certificate library inside Caddy). The route model below doesn't depend on
Caddy, so a swap only replaces the renderer and the container.

### Configuration: push, with a reconcile loop

- Docktrine is the source of truth. Routes, certificates and instances live
  in its SQLite database.
- On every change (a deploy, a destroy, a route edit), Docktrine renders the
  full Caddy config and `POST`s it to `/load`. It's idempotent: the same
  database state always renders the same JSON.
- A reconcile loop (every minute, and at startup) renders again, compares a
  hash with what the instance reports (`GET /config/`), and reloads if they
  differ. This repairs drift after an instance restarts or is changed by
  hand.
- Backend changes that happen often (deploys, draining, health) move to a
  dynamic upstream source in phase 4, so they don't need a full reload.
- **Caddy checks before it switches.** `/load` builds the whole new config
  first and keeps the old one running if anything fails. A bad config is
  refused and never half-applied.

### Config history and rollback

Every config Docktrine loads is kept in `lb_config_versions`: the rendered
JSON, its hash, who or what caused it (a deploy, a route edit, an import),
and whether the instance accepted it.

- The **Routes** page shows the history, with a diff between any two
  versions, and **Revert** to load an older one.
- Reverting doesn't edit routes. It pins the instance to that version and
  pauses the reconcile loop, with a banner saying so, until someone fixes
  the routes and unpins it. That way a revert isn't undone a minute later.
- Docktrine keeps the last 100 versions, and always the last one that was
  accepted (and the one it's pinned to).
- **Pause** pins the instance to what it runs now, recorded as a version of
  its own; **safe mode** pins it to the safe config. `lb resume` unpins and
  loads what the routes render. A pinned instance that drifts (restarted
  from an old autosave, changed by hand) gets its pinned version back.
- A config the instance refused isn't retried every minute: the loop waits
  until the routes render something else.
- `docktrine lb history` and `docktrine lb revert <version>` do the same
  from the CLI, and `lb_history` / `lb_revert` from MCP.

### Emergency access

Docktrine's own UI is a route on the load balancer, so a broken config could
lock you out of the tool that fixes it. Three ways back in, none of them
going through the load balancer:

- **Docktrine's direct port.** It still listens on `127.0.0.1:3000` on the
  gateway. `ssh -L 3000:127.0.0.1:3000 gateway` gives the full UI from your
  machine. The docs and the error pages say how.
- **The CLI on the gateway.** `docktrine lb status`, `lb history`,
  `lb revert`, `lb pause`, `lb resume` and `lb safe-mode` work through a
  local admin socket that the server opens in its data directory
  (`data/lb.sock`, mode `0600`), with no login and no load balancer, for
  root on the gateway. The CLI looks for it at
  `/opt/docktrine/data/lb.sock`; `--socket` or `DOCKTRINE_LB_SOCKET` point
  elsewhere. What it changes goes in the audit log.
- **A safe mode.** `docktrine lb safe-mode` loads a minimal config with
  only the system routes (Docktrine and the registry), and a self-signed
  certificate if needed. Apps stay down, but you can get to the UI to
  fix them.

The system routes are rendered first, and a custom or generated route can
never shadow Docktrine's own hostname.

### Deploys and the load balancer

What a deploy does when it can't reach the load balancer:

- **Routes for the environment are saved first**, then pushed. If the push
  fails, the deploy **still succeeds** when the containers are healthy, and
  its log says the routes are pending. The reconcile loop retries every 10
  seconds while something is pending, and the environment shows
  **Routes pending** until they're loaded.
- **Hostnames being added** are the exception: if the first deploy of a new
  hostname can't load its route, the deploy reports it as a warning, since
  the app isn't reachable yet.
- **A route that Caddy refuses** (a bad config, not an unreachable
  instance) fails the deploy before the old container stops, so a deploy
  never leaves traffic broken. The error says which route and why.
- **Destroys** remove routes first, then containers, so nothing routes to a
  container that's gone.

How it's built (step 4): a `Router` interface in `internal/deploy`, with an
NPM implementation (today's proxy hosts, written after the deploy, failures
are warnings) and a load balancer one, picked by the `router` setting at
each deploy. The load balancer's routes are written and loaded **before the
deploy pulls or starts anything**: the route points at the node's ingress,
not at a container, so it doesn't need the new container to exist. If the
deploy then fails, the previous routes are put back. A redeploy with the
same hostnames rewrites nothing (same route ID, same `updated_at`), so it
loads nothing and leaves nothing pending. An environment's routes are
pending when they were updated after the last config the instance ran was
rendered (`Manager.SyncedAt`, kept in memory: everything is pending for a
moment after a restart). A refusal fails the deploy whatever caused it,
even another route or a broken setting.

### Where the admin API listens

Caddy's admin API has no authentication of its own. It listens on a Unix
socket in a volume shared by the `docktrine` and `docktrine-lb` containers
on the gateway (`/run/docktrine-lb/admin.sock`, mode `0600`, so only root
in the `docktrine` container can use it), and is never on TCP. The image
sets `CADDY_ADMIN` to the socket, so a config pushed without an `admin`
block can't fall back to Caddy's default `localhost:2019`, which host
networking would expose to the whole gateway.
Instances on other machines (a [future improvement](#future-improvements)) would be reached over the WireGuard
network, with admin over mTLS, which Caddy supports.

### Who can route where

A route can send traffic to any address the gateway can reach, which could
expose things that should stay private. So:

- **Generated routes** always point at the environment's own ingress, and
  come from deploys. Deployers can only affect their own app's routes.
- **Custom and imported routes** need the `routes.manage` permission, which
  only admins have by default. Phase 1 makes it global-only (step 6): a
  grant per hostname pattern (for example `*.lab.example.com`) needs a new
  kind of scope, and is left for later.
- **Some backends are always refused**, whoever asks: the load balancer's
  own admin socket, Docker sockets and Docker's TCP port (2375/2376),
  Docktrine's local port except for the system route, link-local and
  metadata addresses (`169.254.0.0/16`, `fe80::/10`, `fd00:ec2::254`), and
  the gateway's SSH port. Backends are `host:port` only, which rules out
  every socket. A backend given by name is looked up when the route is
  saved and refused if it points at one of these, but a name can change
  what it points at later, so that check is a guard against mistakes, not
  a boundary.
- **Backends on the WireGuard network** need a separate permission,
  `network.route`, since they reach machines that aren't public.
- Every change to a route is in the audit log, with the before and after.

### Where TLS ends

On the load balancer, for HTTP routes: it holds the certificates, and
forwards plain HTTP to the node's ingress, as NPM does today. Once WireGuard
is in (phase 2), that hop is encrypted by the tunnel. TCP routes can choose
between termination and passthrough (phase 3, see
[TLS for TCP routes](#tls-for-tcp-routes)).

## Design

### Data model

```
lb_routes
  id, name
  kind          http | tcp | udp
  hostnames     JSON list (http, and tcp with SNI)
  listen_port   tcp/udp only
  match         JSON: path prefixes, methods, headers (http)
  backends      JSON list of {address, weight}; address is host:port
  tls           auto | certificate:<id> | none | passthrough
  options       JSON: websockets, max body size, timeouts, headers, redirects,
                basic auth, IP allow/deny, rate limit; for tcp and udp:
                proxy_protocol, idle_timeout, starttls, alpn, allow/deny
  priority      integer; higher wins when two routes match (see precedence)
  source        generated | custom | system | imported
  environment_id   set when generated; ON DELETE CASCADE
  enabled, created_at, updated_at

lb_certificates
  id, name, domains, cert_pem, key_pem (encrypted like secrets),
  expires_at, created_at

lb_instances
  id, name, server_id (NULL = the gateway Docktrine runs on),
  admin_address, status (ok | unreachable | refused | failed), config_hash,
  pinned_version, last_seen_at

lb_config_versions
  id, instance_id, config_json, hash, cause (deploy:<id> | destroy:<app>/<env> |
  route:<id> | move:<hostname> | import | reconcile | revert:<id> | pause |
  resume | safe-mode | settings),
  accepted (NULL when the instance didn't answer), error, created_at

lb_settings
  router (npm | lb), default_certificate_id, acme_email, acme_ca
  (production | staging), dns_provider + token (a secret), dns_wildcards
  (JSON list got by DNS-01), unknown_host (404 | reject), http3,
  nosni_default, npm_http + npm_https (host:port of NPM behind the load
  balancer during the migration; empty once it's gone), app_ports (gateway
  ports apps may take for TCP and UDP routes; phase 3)

alerts
  id, kind, subject, severity, message, first_seen, last_seen, resolved_at
```

- **generated** routes come from an environment's `hostnames:` and are
  rewritten on each deploy, replacing today's `proxy_hosts` rows. They can't
  be edited, only overridden by options in `docktrine.yaml`.
- **custom** routes are made in the UI, CLI, API or MCP, for anything that
  isn't a Docktrine app (a NAS, Home Assistant, another server).
- **system** routes are Docktrine's own: its UI and API (`DOCKTRINE_URL`)
  and the registry (`DOCKTRINE_REGISTRY_HOST`, when it has a host of its
  own). They are created at startup and can't be deleted. They send to
  `DOCKTRINE_LISTEN` (the installer's `127.0.0.1:3000`; `0.0.0.0` becomes
  loopback), else `127.0.0.1` and `PORT`.
- **imported** routes come from NPM and act like custom routes, tagged so
  the migration screen can show them.

### Validation and precedence

Routes are checked when they're saved, not discovered when traffic goes to
the wrong place.

**Conflicts are refused:**

- Two routes with the same hostname, path and match rules are a conflict.
  A deploy that would claim a hostname another environment owns fails before
  any container starts, and names the owner.
- A custom route can't take a hostname a generated route has, or the other
  way around, unless someone moves it on purpose (`docktrine routes move`),
  which is in the audit log.
- Hostnames are checked for shape: lowercase, valid labels, at most one
  wildcard, and only as the leftmost label (`*.dev.example.com`).

**When several routes match a request, the most specific wins:**

1. system routes, always first;
2. an exact hostname before a wildcard;
3. a longer path prefix before a shorter one;
4. more match rules (method, headers) before fewer;
5. then `priority`, for custom routes that need to break a tie.

The renderer sorts routes in this order, so Caddy's first-match rule gives
the same answer. The **Routes** page has a **Test a URL** box that shows
which route a URL would hit, and why. It's also in the CLI and MCP
(`docktrine routes test <url>`, `test_route`).

**Wildcards and previews:**

- A wildcard route (`*.dev.example.com`) catches hostnames no exact route
  has. Previews (`{branch}.notes.dev.example.com`) are generated routes like
  any other, created and removed with the preview.
- A wildcard certificate is used for every hostname under it, when one is
  configured (see [Certificates](#certificates)). Otherwise each hostname
  gets its own.

### Rendering

Each hostname and path prefix of a route becomes one Caddy HTTP route, so
a route that lists both an exact hostname and a wildcard, or a long and a
short prefix, sorts each one where precedence puts it:

```json
{
  "match": [{ "host": ["notes.dev.example.com"] }],
  "handle": [{
    "handler": "reverse_proxy",
    "upstreams": [{ "dial": "10.0.0.12:8000" }],
    "headers": { "request": { "set": { "X-Docktrine-Route": ["42"] } } }
  }],
  "terminal": true
}
```

- Generated routes dial the node's ingress (`ingress_host:ingress_port`),
  as NPM does now. The Traefik router on the node is unchanged, except for
  the forwarded headers below.
- TLS automation gets one policy per certificate mode: ACME for `auto`,
  `load_pem` for uploaded certificates, and a DNS-01 issuer for wildcard
  domains, when a DNS provider is configured.
- The renderer is a pure function, `Render(routes, certs, settings) ->
  []byte`, tested with golden files.
- Two servers: `https` on 443 and `http` on 80. Routes with `tls: none` go
  on `http`; Caddy appends its HTTP-to-HTTPS redirects after them, and
  answers ACME HTTP-01 challenges before any route.
- A route on `certificate:<id>` gets a TLS connection policy that picks
  that certificate by tag, since Caddy otherwise picks any loaded
  certificate that covers the name. Names a loaded certificate (such as the
  default one) covers are left out of ACME by Caddy itself.
- Settings for the options in `lb_routes.options`: IP allow and deny lists
  answer 403, basic auth uses bcrypt hashes, response headers are set
  deferred so they replace the backend's. **Rate limits aren't in the
  docktrine-lb image** (they need the `caddy-ratelimit` plugin), so a route
  with one is refused until the image adds it.

### Visitors' addresses

Apps need the visitor's real IP for logs, rate limits and geo rules. Along
each hop:

- **Load balancer to app:** Caddy sets `X-Forwarded-For`,
  `X-Forwarded-Proto`, `X-Forwarded-Host` and `X-Real-IP`, and drops any
  that a visitor sent, so they can't be faked from outside.
- **The node's Traefik:** today it runs with
  `forwardedheaders.insecure=true`, which trusts those headers from anyone
  who can reach its port. It changes to `forwardedheaders.trustedIPs`:
  loopback; the `docktrine` network's gateway on the node, which is where
  connections through the node's own loopback come from (an SSH tunnel's,
  or a gateway on the same machine, through Docker's userland proxy);
  `DOCKTRINE_PUBLIC_IP`; and `DOCKTRINE_GATEWAY_IPS` (the gateway's
  addresses as nodes see them, its WireGuard address in phase 2), or every
  private range while that isn't set, since joined nodes are reached at
  their LAN or Tailscale address from one Docktrine doesn't know; on the
  WireGuard network, the gateway's address there (`.1`), always. Visitors
  on the internet can't fake their address any more; something already on
  the node (a container reaching the published port) still can. A Traefik
  update is a container swap that Docktrine already knows how to do, and
  existing nodes keep `insecure` until their ingress is installed again.
- **Passed through to NPM** (side by side): a TLS connection passed through
  untouched can't get headers, and NPM can't take the PROXY protocol either,
  since it writes its own nginx `listen` lines with no option for it. So
  while a hostname is still on NPM, its app sees the gateway's address as
  the visitor. That's an accepted limit of the side-by-side period. The
  migration screen marks it, and hostnames whose apps rely on visitor IPs
  (rate limits, allow lists) should move first.
- **TCP and UDP routes** (phase 3) offer the PROXY protocol to backends per
  route, off by default, since the backend must expect it
  ([Visitors' addresses on TCP and UDP](#visitors-addresses-on-tcp-and-udp)).

### Defaults for every HTTP route

These are what NPM does today, or what we've had to work around:

| Setting | Default | Why |
| --- | --- | --- |
| Request body size | unlimited, streamed | The registry pushes gigabyte layers. Nginx's 1 MB cap is why `docs/server.md` has a workaround. A route can set a limit. |
| Request buffering | off | Uploads stream to the backend instead of filling the gateway's disk. |
| WebSockets | on | Shells and live logs use them. Caddy handles the upgrade by itself. |
| Read and write timeouts | none for streams, 60 s to the first byte | Long downloads and log streams shouldn't be cut. Slow backends still fail clearly. |
| Idle connection timeout | 5 minutes | Frees connections that hang. |
| HTTP/2 to visitors | on | |
| gRPC and h2c backends | per route (`h2c` transport) | Off by default, since the backend must speak it. |
| Compression | gzip and zstd for text types | Matches NPM's gzip. |
| HSTS | on for routes on the load balancer, 6 months | Matches NPM's "HSTS" toggle, which most hosts have on. Per route. |
| HTTP to HTTPS | redirect, except ACME challenges | Matches NPM's "force SSL". |

### The gateway container

`docktrine-lb` is deployed and upgraded by Docktrine, like the ingress on a
node, once the `router` setting is `lb` (it takes 80 and 443, so not
before):

- Docktrine reaches the gateway's Docker through the socket mounted into
  its container (`/var/run/docker.sock`, or `DOCKTRINE_LB_DOCKER_HOST`), and
  shares the admin socket through the named volume `docktrine-lb-admin`.
  The data volume is `docktrine-lb-data`. The installer mounts both into the
  `docktrine` container.
- `network_mode: host` on the gateway, for 80 and 443, real client
  addresses, and no extra NAT hop.
- Volumes: `/data` (certificates, ACME accounts, the autosaved config) and
  the admin socket directory.
- The image version is pinned by Docktrine's version. An upgrade is a
  container swap; Caddy resumes from `/data`.
- Docktrine reads each route's health and traffic from its own module over
  the admin socket: see [Health and traffic](#health-and-traffic).

### Health and traffic

Built in the [polish milestone](load-balancer-polish-progress.md), step 2.
The first plan was Caddy's Prometheus metrics. They can't do it:

- They count hostnames, not routes, and two routes can share a hostname by
  path.
- They're kept per config, so each load starts them again at zero.
- On a server with TLS, `per_host` gives every Host header a series of its
  own, route or not. Anyone could fill the gateway's memory.

So `lb/docktrine` has two more parts:

- **`docktrine_traffic`**, a handler around each HTTP route: requests, 4xx,
  5xx, a latency histogram (time to first byte) and requests per backend. One
  fixed-size block per route, kept from one config to the next.
- **`GET /docktrine/state`** on the admin socket: those counters, each static
  backend as its own `reverse_proxy` sees it, the dynamic lists, and
  caddy-l4's metrics (connections, open ones, the last active check; by
  backend address, since the last load).

Docktrine reads it every 10 seconds, and when someone polls (a reading is
shared for 2 seconds). It keeps 5 minutes in memory and adds the rest to
`route_traffic`: a row per route and 5 minutes with its histogram, since
percentiles can't be averaged. Route 0 is all HTTP routes together and has a
row even for quiet steps, which tells "no traffic" from "not measured".

**Only an image that has the handler gets a config with it**: Docktrine asks
for the state first. An older image can't start from such a saved config
either, so `install.sh` removes it when it goes back to an older release
([rolling back](../operations.md#upgrading-and-rolling-back)).

### Side by side with NPM

Only one process can own ports 80 and 443 on the gateway. So the load
balancer takes them, and NPM moves behind it:

1. NPM moves to ports 8080 and 8443 on the gateway, which is one change to
   its port mapping.
2. **On 443**, a caddy-l4 listener reads the SNI of each connection. If the
   load balancer has a route for that hostname, the connection goes to
   Caddy's HTTPS server. Otherwise it passes, still encrypted, to NPM on
   8443, so NPM keeps its own certificates and nothing changes for those
   hostnames.
3. **On 80**, known hostnames are served by Caddy, which handles their
   HTTP-01 challenges and redirects to HTTPS. Unknown hostnames are proxied
   to NPM on 8080, so NPM's challenges keep working.
4. **A migration switch per hostname.** Moving a hostname to the load
   balancer creates its route; Caddy gets a certificate for it within
   seconds, and the next connection goes to Caddy. Moving it back deletes
   the route, and traffic falls through to NPM again.

A global setting chooses where new deploys put their hostnames: `npm`
(the default until we cut over), or `lb`. When every hostname is on the load
balancer, NPM is stopped, and the fall-through is removed.

How it's built (step 5):

- **On and off.** `npm_http` and `npm_https` in `lb_settings` say where
  NPM listens once it's behind (`127.0.0.1:8080` and `127.0.0.1:8443` on
  the gateway); setting them is what starts the migration. The load
  balancer runs when `router` is `lb` **or** NPM is behind it. When
  neither holds, the reconcile loop stops the container (not removed, so
  the volumes and certificates stay), so NPM can have 80 and 443 back. An
  install that never ran it isn't asked anything (it may not have the
  Docker socket).
- **The fall-through** is a caddy-l4 listener wrapper on the `https`
  server, in front of Caddy's TLS: a connection whose SNI is a hostname of
  an enabled HTTPS route goes on to Caddy, and everything else (another
  hostname, no SNI, not TLS at all) is proxied to `npm_https` untouched.
  On 80, the `http` server ends with a catch-all `reverse_proxy` to
  `npm_http`; Caddy inserts its HTTPS redirects for its own hostnames
  before it, and answers only its own ACME challenges, so NPM's reach NPM.
- **The switch** (`Deployer.MoveHostname`, cause `move:<hostname>`) moves
  one hostname to `lb` or back to `npm`. A Docktrine app's hostname is
  found through `proxy_hosts` and added to its environment's generated
  route (one route per environment, holding only the hostnames moved so
  far); an imported or custom route is enabled, and moves as a whole.
  Moving back removes the hostname from the generated route (deleting the
  route with the last one) or disables the route. Docktrine's own
  hostnames (system routes) can't move back. A refusal puts the routes
  back; an unreachable instance leaves the move pending, like a deploy.
- **Deploys while `router` is `npm`** still write NPM's proxy hosts, and
  also rewrite the generated route of the hostnames already moved (a new
  node, a dropped hostname), before the containers change, as `lb`
  deploys do. NPM keeps its proxy hosts for moved hostnames, so moving
  back is instant. Moving back while `router` is `lb` lasts until the
  environment's next deploy.
- **Docktrine's own hostnames move first:** system routes are always
  rendered, so they are on the load balancer as soon as it starts.

**What NPM sees:** connections from the load balancer, not from visitors
(on the gateway, `127.0.0.1`), so NPM's logs and IP access lists lose the
visitor's address while it's behind. caddy-l4 could send the PROXY
protocol, but NPM doesn't accept it without hand-edited nginx config.
Hostnames with IP access lists move to the load balancer early.

**Two things the SNI fall-through can't see:**

- **HTTP/3** runs over UDP 443 and skips the TCP listener that reads SNI. A
  browser that learned of HTTP/3 from one hostname could try it on another
  still served by NPM. So HTTP/3 stays **off** while NPM is in the path, and
  turns on (with UDP 443 opened, see below) once NPM is removed.
- **Connections without SNI** (very old clients, some scripts that connect
  by IP) can't be matched to a hostname. They go to NPM while it's there,
  and later get the `nosni_default` choice: reject, or the default
  certificate.

### Hostnames with no route

Once NPM is gone, a request for a hostname the load balancer doesn't know
gets the `unknown_host` setting:

- **`404`** (the default): Caddy completes the handshake with a self-signed
  certificate and serves a plain "No app here" page, with no hostnames or
  version in it.
- **`reject`**: the TLS handshake is refused (and plain HTTP gets a closed
  connection), for gateways that shouldn't admit anything is there.

Requests to the gateway's bare IP over plain HTTP are treated the same
way. Over HTTPS they carry no SNI, so they get `nosni_default`: `reject`
(the default) refuses the handshake, and `default` serves the default
certificate (step 7; until then the self-signed one) and then the
`unknown_host` answer.

How it's built (step 5): both servers end with a catch-all route, after
every route and Caddy's redirects: a `static_response` 404 with the plain
text body `No app here`, or `abort` for `reject`. The self-signed
certificate is for `unknown.docktrine.invalid`, signed by Caddy's
internal CA (its trust isn't installed anywhere), and served through the
TLS connection policy's `fallback_sni`. Since Caddy uses that fallback for
an empty SNI too, `nosni_default` `reject` adds a policy that drops
connections without SNI. A request whose SNI has a route but whose Host
header doesn't gets the same catch-all. While NPM is behind, none of this
applies: unknown hostnames go to NPM.

### Installs and upgrades

- **Docktrine runs on the gateway.** This is already how
  [the installer](../../deploy/README.md) sets it up, and the load balancer
  relies on it for the shared admin socket. A Docktrine running elsewhere
  would manage a load balancer as a remote instance, over WireGuard with
  mTLS: a [future improvement](#future-improvements).
- **Fresh installs** get the load balancer and no NPM. The installer's NPM
  questions go away, and `--no-npm` becomes the default. `--with-npm` stays
  for a while, for people who want it. The installer mounts the Docker
  socket and the admin volume on every new install, and writes
  `DOCKTRINE_ROUTER=lb` to `.env` when nothing holds ports 80 and 443
  (else it's left empty, the load balancer stays off, and the installer
  says what holds them; `--no-lb` leaves it off too). Docktrine reads
  `DOCKTRINE_ROUTER` and `DOCKTRINE_LETSENCRYPT_EMAIL` (as the ACME email)
  only while no settings are saved. `DOCKTRINE_LOCAL_NODE=false` keeps the
  mounted socket from making the gateway a node.
- **Upgrading an install that uses NPM** changes nothing on its own. The
  **Routes** page offers the migration, and `router` stays `npm` until
  someone starts it. The new tables are created, and nothing is moved.
- **Upgrading an install without NPM** (apps with no hostnames, or a proxy
  of their own): the load balancer isn't started until someone turns it on,
  since it would take ports 80 and 443.
- **Upgrades never touch `docker-compose.yml`**, so installs from before the
  load balancer lack the socket and volume mounts. Turning the load
  balancer on (or starting the migration) checks for them first and says
  what to add (`409`); the installer prints the same hint after an upgrade.
- **`proxy_hosts`** rows become generated routes when the migration moves
  a hostname. The row (and NPM's proxy host) stays while NPM is behind,
  so a hostname can move back; the table goes when [NPM support does](#future-improvements).
- **Ports and the firewall.** The load balancer needs TCP 80 and 443, and
  UDP 443 for HTTP/3, open on the gateway, on IPv4 and IPv6 (Caddy listens
  on both). Preflight checks that nothing else holds them, and the installer
  opens them in ufw or firewalld as it does for SSH today.

### Importing from NPM

`internal/npm` can already list proxy hosts. The import:

- Lists NPM's proxy hosts, and matches each to an environment through
  `proxy_hosts`. Matched hosts need nothing imported: the migration switch
  adds them to their environment's generated route when they move. The
  rest become imported routes.
- Maps forward host and port, websockets, HSTS, and whether the host has a
  certificate (`tls: none` when it hasn't). "Force SSL" off still
  redirects to HTTPS on the load balancer, and HTTP/2 is always on. NPM's
  "advanced" nginx snippets, custom locations, access lists (NPM's API
  doesn't give out their passwords) and HTTPS upstreams (no backend TLS
  option yet) can't be translated: those hosts are flagged and stay on NPM
  until someone makes a route by hand. Caching and "block common exploits"
  aren't carried over, and the preview says so.
- **Forward hosts only Docker can resolve.** NPM runs in a container and
  often forwards to other containers by name (`gitea:3000`). The load
  balancer runs on the host's network, where those names don't resolve,
  so such a route answers 502 once it moves. Found in the step 9
  rehearsal. The import flags forward hosts that look like container
  names (no dot, or `host.docker.internal`) and leaves them on NPM; the
  [migration guide](../migrating.md) gives those containers a loopback port and adds their
  routes by hand. Still to do: the renderer (or the import) turns a
  container name on the gateway's Docker into something the host reaches.
  A container's IP is not enough: it changes when the container is
  recreated.
- Leaves certificates to Caddy, which requests new ones on the first
  connection, instead of copying private keys out of NPM. Custom
  certificates are uploaded again. Hostnames are moved in batches, to stay
  well below Let's Encrypt's limits.
- Shows a preview (what moves, what's flagged) before changing anything,
  and moves nothing on its own: import creates disabled routes, and the
  migration switch enables them.

### Certificates

- **ACME account:** the email comes from `DOCKTRINE_LETSENCRYPT_EMAIL`, as
  now. Let's Encrypt is the default, with ZeroSSL as the fallback that
  Caddy already supports.
- **Staging first.** Tests and the first run of a new install can use
  Let's Encrypt's staging CA (`acme_ca: staging`), so mistakes don't use up
  the real rate limits. The migration screen requests a staging certificate
  for a hostname first, then the real one.
- **A default certificate**, like `DOCKTRINE_NPM_CERTIFICATE_ID` today: an
  uploaded wildcard, or one Caddy gets by DNS-01, used for every hostname it
  covers instead of one certificate per hostname.
- **DNS-01:** the provider's API token is stored as a secret (encrypted,
  write-only) and passed to Caddy in its config, which only Docktrine and
  Caddy can read. Cloudflare first.
- **No on-demand TLS for unknown names.** Caddy only gets certificates for
  hostnames that have a route. If on-demand TLS is ever on (for wildcard
  customers' domains), its `ask` endpoint is Docktrine, which answers yes
  only for hostnames with a route.
- **Expiry:** Docktrine reads each certificate's expiry from Caddy, shows it
  on the Routes page, and raises an alert when renewal has failed and the
  certificate has less than 14 days left.

How it's built (step 7):

- **Secrets stay out of the history.** `Render` writes placeholders
  (`{docktrine.secret.key.<id>}`, `{docktrine.secret.dns_token}`) where
  private keys and the DNS token go; `Fill` puts them in right before a
  load, and `Redact` takes them out of a config read back from Caddy (a
  pause). `lb_config_versions` and the API only ever hold placeholders; a
  revert fills in today's secrets. Hashes are of the filled config, what
  Caddy runs.
- **The default certificate** is the uploaded `default_certificate_id`, or
  else the DNS-01 `dns_wildcards` (a setting the design lacked: the
  wildcards Caddy gets even with no route for them). Hostnames it covers
  go in the HTTPS server's `automatic_https.skip_certificates`, so Caddy
  never orders one of their own. For `nosni_default` `default`,
  `default_sni` is the certificate's own first name, wildcard included:
  certmagic looks it up exactly, without wildcard matching.
- **Expiry is read by connecting**, as a visitor would, to each hostname
  the load balancer serves (`DOCKTRINE_LB_TLS_ADDRESS`, default
  `host.docker.internal:443`, which the installer's compose file maps to
  the gateway) every 10 minutes, a minute after a start, or on demand
  (`?check=true`). Caddy's admin API doesn't list certificates. A hostname
  served the self-signed certificate of hostnames with no route, or a
  failed handshake, has none yet.
- **The 14 days are for uploaded certificates.** ACME ones warn at the
  smaller of 14 days and a sixth of their life (Caddy renews at a third),
  so 6-day certificates (Pebble, Let's Encrypt's short-lived profile)
  don't alert all the time.
- Saving a route checks its TLS (`ValidateTLS`): a pinned certificate must
  exist and cover its hostnames, a wildcard needs DNS-01 or the default
  certificate. A certificate a route is pinned to can't be deleted. A DNS
  token is checked for Cloudflare's shape when saved, since Caddy refuses
  the whole config otherwise; removing the provider removes the token.

### Alerts

Docktrine has nowhere to tell you that something is wrong yet. This
milestone adds an `alerts` table and an **Alerts** panel on the dashboard,
shared with later milestones:

- **Raised by:** a certificate that failed to renew or is near expiry, an
  instance that's unreachable or drifted, a config Caddy refused, routes
  pending for more than 5 minutes, a TCP or UDP route's port held by
  something else or not opened in the firewall (phase 3), a backend that
  fails health checks (phase 4), and a WireGuard peer with no handshake
  for 10 minutes (phase 2, except intermittent nodes).
- An alert opens once, updates while it lasts, and resolves by itself when
  the condition clears.
- **Read through** the dashboard, `docktrine alerts`, and MCP
  (`list_alerts`, next to `list_events`).
- **Notifications** (email, a webhook, ntfy) are an open question: the
  webhook is the first candidate, since it can also start an assistant.

Built in step 7: the gateway's loop opens and resolves `lb-instance`
(unreachable or failed: critical; refused: warning),
`lb-routes-pending` (enabled routes written after the last config that
loaded, more than 5 minutes ago, including while paused), `cert-expiry`
and `cert-missing` (10 minutes after the route was written). Turning the
load balancer off resolves them all. `GET /api/alerts` (`?resolved=true`
adds the last 50 resolved) hides the load balancer's kinds from callers
without `routes.manage`. The dashboard shows an **Alerts** panel above the
cards while any is open. Drifted instances aren't an alert of their own:
the reconcile loop repairs drift within a minute, and failing to is
`lb-instance`.

### Surfaces

- **UI:** a **Routes** page listing every route, its source, status,
  certificate and traffic, with forms to add or edit custom routes. A
  **Migrate from NPM** screen does the import and the per-hostname switch.
  The app's **Domains** section shows its generated routes.
- **CLI:** `docktrine routes [list|add|rm|move|test|import]`, and
  `docktrine lb [status|history|revert|pause|resume|safe-mode]`. `routes
  move` is the migration switch (NPM ↔ load balancer).
- **API and MCP:** `list_routes`, `get_route`, `routes_state`,
  `route_traffic`, `set_route`, `delete_route`, `test_route`, `lb_status`, `lb_history`, `lb_revert`, behind the
  permissions in [Who can route where](#who-can-route-where): deployers
  change generated routes through deploys, and custom routes need
  `routes.manage`.
- **REST** (step 6): `/api/routes` (list, get, `POST`, `PUT /:id`,
  `DELETE /:id`, `?dry_run=true`), `/api/routes/test`, `/api/routes/move`,
  and under `/api/lb`: `status`, `history[/:id]`, `revert/:id`, `resume`,
  `settings` (`GET`, `PATCH`: router, NPM's addresses, unknown_host,
  nosni_default, acme_email, and from step 7 acme_ca,
  default_certificate_id (0 for none), dns_provider, dns_token
  (write-only), dns_wildcards; cause `settings`), `certificates` (`GET`,
  `?check=true`; `POST` uploads; `DELETE /:id`) and `import` (`GET` is the
  preview). `/api/alerts` lists alerts. Each change is audited with the route before and after, basic
  auth hashes left out.
- **Preflight and DNS checks** use the load balancer's addresses instead of
  NPM's.

### WireGuard network (phase 2)

Docktrine runs one private WireGuard network for the gateway, the nodes and
itself. Routes and node access go over it, and nodes can change IP or sit
behind NAT. It's off until an admin turns it on, and **nothing changes for
an install that doesn't**: existing nodes keep SSH and their ingress as they
are until each one is moved over.

**Topology:** hub and spoke through the gateway. Every member has one peer,
the gateway, except the gateway, which has them all. The gateway forwards
only Docktrine's traffic to nodes, never node to node: direct links between
nodes (for databases) come later, and so do load balancer instances on
other machines ([later](#future-improvements)).

```
 Docktrine (.2)           node A (.16)             node B (.17)
 userspace, inside        on a LAN or a            behind NAT,
 its container            public address           keepalive 25 s
       │                        │                        │
       └─────────── each dials UDP to the endpoint ──────┘
                                │
                                ▼
          gateway (.1): docktrine-wg, kernel wg0, 51820/udp
          docktrine-lb (host network) reaches nodes through wg0
```

#### Network data model

```
network                 one row; no row means the network is off
  id = 1
  cidr          10.88.0.0/16 by default; fixed once a member exists
  listen_port   51820 (UDP, on the gateway)
  endpoint      the gateway's public name, e.g. wg.example.com (an IP is
                accepted with a warning: it can't follow the gateway)
  mtu           1420
  keepalive     25 (seconds; nodes and Docktrine, not the gateway)
  docktrine_private_key   encrypted like secrets: the only private key
                          Docktrine holds (see Keys)
  enabled, created_at, updated_at

network_members
  id
  kind          gateway | docktrine | node
  server_id     nodes only; REFERENCES servers(id) ON DELETE CASCADE
  address       unique; from the CIDR (see Addresses)
  public_key    unique
  pending_public_key, rotation_started_at   while a key rotation runs
  mtu           NULL = the network's
  intermittent  boolean
  status        joining | up | stale | down | asleep | leaving
  last_handshake_at, endpoint (ip:port the gateway last saw),
  rx_bytes, tx_bytes       read back by the reconcile loop
  config_hash   of the config last applied to this member
  moved_from    JSON: the server's host, ingress_host and ingress_port
                before it moved over, for the way back; NULL for nodes
                that joined over the network
  created_at, updated_at

network_addresses
  address (primary key), last_used_at   every address ever given out
```

- **Migrations:** three new tables, made with `CREATE TABLE IF NOT EXISTS`
  like the rest. Nothing is added to `servers`: a node on the network
  keeps its row, and moving it over rewrites `host` (to
  `ssh://user@<address>:<port>`) and `ingress_host`, saving the old values
  in `moved_from`.
- **Status** comes from the last handshake. With a 25-second keepalive,
  WireGuard renews the handshake every two minutes, so: `up` under 3
  minutes, `stale` from 3 to 10, `down` after 10 (an alert), and `asleep`
  instead of `stale` or `down` for intermittent members.

#### Keys

**Each member makes its own key**; only public keys reach Docktrine, and a
private key never leaves the machine that uses it:

- Nodes and the gateway: `docktrine-wg` (below) generates the key on first
  start into its volume (`/var/lib/docktrine-wg/private.key`, `0600`) and
  reports the public key.
- Docktrine: its own key is in the `network` row, encrypted like secrets.
  It's the one private key in the database, and only reaches Docktrine's
  own member.

A stolen database or backup then gives no way into the network: Docktrine
has to approve a new peer on the gateway before a key works.

**Rotation** without dropping a node that's asleep:

1. Docktrine asks the member for a new key (`docktrine-wg rotate`). It
   generates one next to the old, keeps using the old, and returns the new
   public key, which goes in `pending_public_key`.
2. Docktrine swaps the peer's key on the gateway (same address, so its
   routes don't change), then tells the member to switch.
3. The member switches and waits for a handshake. If none comes within a
   minute it goes back to the old key; Docktrine sees no handshake for the
   new key within two minutes and puts the old one back on the gateway.
   Either way the member stays reachable.

A member that is `stale`, `down` or `asleep` doesn't start a rotation: the
rotation waits as `pending` and runs after its next handshake. Revoking a
key that may be stolen is different: removing the member removes the peer
at once, whether it's awake or not.

Built in step 8 (only **nodes'** keys rotate; the gateway's would strand
every node until each gets a new config, and Docktrine's needs its next
private key stored before the swap, so both wait for a later step):

- The agent: `docktrine-wg rotate` makes `next.key` beside `private.key`
  (or reports the one already made) and prints both public keys; `rotate
  switch` writes `switch.json` (due in 3 s) and returns at once, so the
  answer still comes back over the old tunnel. The daemon checks for it
  every second, `wg set private-key`s the next key, nudges a handshake
  (re-setting `persistent-keepalive` sends one), and renames `next.key`
  over `private.key` once the gateway's handshake is newer than the switch;
  after a minute without, it puts the old key back and deletes `next.key`.
  A switch found over a minute late (the daemon was down) isn't run.
- Docktrine: `pending_public_key` set means **switching** (the gateway
  renders the member with it: `Member.GatewayKey`), `rotation_started_at`
  alone means **pending** (asked for while the node wasn't up), and a new
  `rotation_error` column says why the last one failed. The hub's loop
  commits a switching key when the gateway reports a handshake with it at
  or after `rotation_started_at`, or after two minutes clears it (the
  gateway gets the old key back on the next pass), so a Docktrine restart
  mid-rotation still ends one way or the other. It starts pending
  rotations once their node is `up` again.
- Docktrine closes its connection to the node (ssh through the tunnel)
  **before** the gateway swaps keys: closing waits for ssh, which hangs on
  a tunnel a failed switch left dead.

#### Addresses

- `.1` is the gateway, `.2` is Docktrine, `.3` to `.15` are kept for more
  gateways and load balancer instances (later), and nodes get `.16` up.
- An address belongs to a member, not to its public IP, so roaming never
  changes it, and a key rotation keeps it.
- Allocation takes the lowest address that was never given out
  (`network_addresses`). Once the range runs out, it takes the one unused
  the longest. A removed node's address isn't given to the next node, so a
  stale firewall rule or a node coming back with an old config can't reach
  something new.
- **The CIDR must not overlap** a network a member already routes: the
  join and the move check the node's routes (`ip route`) and refuse with a
  message, and `network enable` checks the gateway and Docker's networks.
  The CIDR can't change once a member exists (that would re-address
  everyone).
- **The CIDR** is IPv4, private (RFC 1918 or `100.64.0.0/10`), written as
  its base address, and `/8` to `/27` (a `/27` holds nodes `.16` to
  `.30`; the broadcast address is never given out).

#### How members run WireGuard

In a small container, **`docktrine-wg`** (`ghcr.io/zeptile/docktrine-wg`,
built from `wg/` and released next to `docktrine-lb`, amd64 and arm64,
pinned by Docktrine's version), on the gateway and on nodes. Not `wg-quick`
on the host: Docktrine already deploys and upgrades containers on every
node, it needs no packages per distribution, and its config sits in a
volume Docktrine owns.

- **Runs with** `network_mode: host`, `cap_add: NET_ADMIN`, `restart:
  unless-stopped`, and a volume for its key and config. It makes the kernel
  interface `wg0` in the host's network (WireGuard is in Linux since 5.6),
  and falls back to wireguard-go with `/dev/net/tun` when the module is
  missing.
- **It's an agent, not the tunnel:** the interface lives in the host's
  kernel, so stopping or upgrading the container leaves the tunnel up. On
  start it makes the interface match its config, then keeps it there.
- **Commands,** run by Docktrine through the Docker API (`docker exec`,
  which reaches the gateway through its socket and nodes the way every
  Docker call does): `apply` (the member's desired config as JSON on
  stdin, read as one JSON value, not to EOF: closing stdin of an exec over
  SSH doesn't reach the agent; idempotent: what already matches isn't touched, so peers keep
  their sessions and the firewall has no gap), `status` (JSON: public key,
  the applied config's hash, kernel or wireguard-go, peers, last
  handshakes, endpoints, traffic), `down` (removes the interface, the
  chains and the saved config, keeps the key; `down forget` deletes it, for a
  node that leaves), `overlaps <cidr>` (the
  host's routes the CIDR would clash with, for `network enable` and the
  join), `probe <host:port>` (the HTTP status an address answers with,
  from the host's network: on the gateway, the load balancer's path to a
  node's ingress, from `.1`), and from step 8 `rotate` and `rotate switch` (see Keys). The agent's Go
  code is in `wg/` and imports `internal/wgnet`'s `Config`, so the image
  builds from the repository's root (`-f wg/Dockerfile`).
- **The agent keeps its own config applied:** it saves what `apply` gave
  it and applies it again at start and every 30 seconds, so a rebooted
  host, a deleted `wg0` or a peer or rule changed by hand comes back
  without Docktrine. It uses `iptables-nft` or `iptables-legacy`,
  whichever holds the host's rules (like Kubernetes' iptables-wrapper).
- **Forwarding:** `/proc/sys` is read-only in a container that isn't
  privileged, so the agent can't set `net.ipv4.ip_forward`. Docker sets it
  on any host with a bridge network; when it's off, `apply` fails with
  the `sysctl` command to run on the host.
- **The firewall inside the tunnel** is the agent's too (iptables, in its
  own chains, removed when the member leaves):
  - On the gateway: forward `wg0` to `wg0` only from Docktrine's address
    (plus replies). Nodes can't reach each other through it.
    What nodes can open on the gateway itself is the load balancer's ports
    (80, 443, and TCP and UDP routes') and Docktrine's, in `INPUT` and, for
    published ports, `DOCKER-USER`; the rest is dropped. Allowed packets
    `RETURN`, so the host's own firewall still applies.
  - On nodes: on `wg0`, accept SSH only from Docktrine's address and the
    ingress port only from the gateway's, and drop the rest (in `INPUT`
    and in `DOCKER-USER`, since published ports skip `INPUT`).
- **The config `apply` takes** (`internal/wgnet`, `Render`), one per
  member, with golden files in `internal/wgnet/testdata`:

  ```
  interface   name wg0, address (member's address with the network's
              prefix, e.g. 10.88.0.16/16), mtu, listen_port (gateway only)
  peers       public_key, allowed_ips, and for members dialing the
              gateway: endpoint (name:port) and persistent_keepalive
  firewall    chains: name, from (the built-in chain that jumps to it),
              jump (the jump's match, e.g. -i wg0), rules (each the
              arguments of one iptables -A); the agent owns, flushes and
              refills them
  sysctls     net.ipv4.ip_forward=1 on the gateway
  ```

  **No private key is ever in it:** members keep their own, and Docktrine
  adds its own in memory, so configs, hashes and golden files are safe to
  log. The gateway's peers are every member but itself and those
  `leaving`, sorted by address; a node's and Docktrine's only peer is the
  gateway, with the whole CIDR. A node's `DOCKTRINE-WG-DOCKER` chain
  matches the ingress with `--ctorigdstport`, because a published port is
  DNATed to the container's port before `DOCKER-USER` sees it.
- **Peers and the reconcile loop,** like the load balancer's: Docktrine
  renders each member's config from the database (the same database state
  always gives the same config) and pushes it on every change: a member
  added, moved, removed or rotated. A loop on the gateway every 30 seconds
  (and at startup) runs `status`, writes handshakes, endpoints and traffic
  back to `network_members`, and runs `apply` again when the hash differs
  or the interface is missing (a volume lost, or the agent's container
  replaced). It also recreates the agent's container when it's gone. With
  the network off it makes no Docker call at all. Nodes are checked every
  5 minutes, and only while their handshake is fresh.
- **Turning it off** (`DELETE /api/network`, only with no nodes on it)
  runs `down` on the gateway and removes the agent's container; its
  volume, and so the gateway's key, stays for the next time. The
  network's rows go, `network_addresses` included, since a new network
  may have another CIDR. A gateway whose key changed (its volume was
  lost) is trusted with the new key, since Docktrine reaches that agent
  through the local Docker socket.
- **MTU** 1420 (WireGuard's default for a 1500 link), per member when a
  link needs less (PPPoE, a tunnel inside a tunnel). Docktrine's own
  interface uses the network's.
- **Keepalive** 25 seconds on nodes and on Docktrine, which keeps NAT
  mappings open and handshakes fresh. The gateway sends none: it answers.

#### Docktrine without privileges

Docktrine joins as its own member (`.2`) with **userspace WireGuard inside
the binary**: wireguard-go with its gVisor network stack
(`golang.zx2c4.com/wireguard/tun/netstack`). The stack lives in
Docktrine's process: no interface, no `NET_ADMIN`, no `/dev/net/tun`, only
a UDP socket out to the gateway's endpoint. The container's capabilities
don't change.

- **Dialing:** a `Dialer` in Docktrine sends addresses in the CIDR through
  the stack, and everything else as before.
- **SSH and Docker:** both go through the `ssh` binary (Docker's API runs
  over `ssh … docker system dial-stdio`). Docktrine's ssh wrapper
  (`<data>/ssh/bin/ssh`) already adds its own options to every ssh
  command, including `docker compose` and git. It gains an ssh config that
  lists the member addresses (rewritten when members change) with
  `ProxyCommand docktrine-api net-dial %h %p`, a small command that joins
  its stdin and stdout to a connection through Docktrine's stack, over a
  Unix socket only root in the container can open (`<data>/ssh/net.sock`,
  next to the key, in a `0700` directory). The config
  (`<data>/ssh/network_config`) lists the node addresses, then includes
  `~/.ssh/config` and `/etc/ssh/ssh_config` under `Match all`, and the
  wrapper passes it with `-F` only while a node is on the network, so an
  install without one runs exactly the ssh it did. The SSH client is
  unchanged, and nodes that aren't on the network are untouched.
- **Joining:** Docktrine adds its own member (`.2`, the public key of the
  key in the `network` row) once the gateway's member exists, and tells
  the hub, which pushes its peer to the gateway at once. Its stack is
  rebuilt only when its address or MTU changes, and its one peer is set
  again only when its own config changes (the gateway's key, the
  endpoint, the keepalive), not when nodes come and go. It resolves the
  gateway's name itself (WireGuard's UAPI takes an address), at start and
  as [Roaming](#roaming) says.
- **Host keys:** `known_hosts` records keys per address, so moving a node
  copies its keys to the new address (`TrustHostKeys`), with no new trust
  on first use.
- **On the gateway,** Docktrine's packets go from its container to the
  gateway's endpoint name. When that resolves to the gateway's own public
  address, the packets don't leave the machine, which is fine, but it
  means Docktrine's handshake doesn't prove the port is open to the
  internet. The first node does.
- **The load balancer** runs on the gateway's host network, so it reaches
  nodes through the gateway's kernel `wg0`, with no help from Docktrine.
  Its connections come from `.1`, which the node's ingress trusts for
  forwarded headers (added to `ingressTrustedIPs` for nodes on the
  network). NPM, during the migration, reaches them the same way through
  Docker's NAT.

Docktrine on a separate address is also a boundary: a node accepts SSH
over the tunnel only from `.2`, so no route, whatever its backend name
resolves to later, can reach a node's SSH through the load balancer (`.1`).

#### Firewall

- **Gateway:** UDP `listen_port` open to the internet. The installer opens
  it with ufw or firewalld, like 80 and 443, on fresh installs that turn
  the network on. `--wireguard-endpoint NAME` turns it on too: the
  installer writes `DOCKTRINE_NETWORK_ENDPOINT` (and `_PORT`, `_CIDR`) to
  `.env`, and Docktrine turns the network on from them at its first start,
  trying again every minute while the agent can't start, then records in
  `docktrine_meta` (`network_seeded`) that it did, so turning the network
  off later sticks. `--wireguard` alone only opens the port (and asks for
  the name when it can). An upgrade never writes `.env`, so the network
  stays off; an upgraded gateway gets the command to run from `network
  enable` (and the docs): Docktrine's container can't change the host's
  firewall. A cloud provider's firewall is the user's to open; the
  first node's join says so when it gets no handshake.
- **Nodes:** nothing inbound. They dial out, and a stateful firewall lets
  the replies in. A node that joins over the network opens no SSH port to
  the gateway (`install-node.sh` skips that step).

#### Moving an existing node over

`docktrine network join <node>` (and the API, MCP and UI), for a node
Docktrine already reaches over SSH:

1. **Check:** the node's kernel or `/dev/net/tun`, a CIDR clash with its
   routes, the gateway's hub up.
2. **Start the agent** on the node over the current connection; it makes
   its key. Docktrine gives it an address, adds the peer on the gateway,
   pushes the node's config, and waits up to a minute for a handshake.
3. **Check over the tunnel:** SSH and `docker version` to the private
   address, through Docktrine's stack, with the node's host keys.
4. **Switch SSH:** `host` becomes the private address; the old one goes in
   `moved_from`.
5. **Switch the ingress:** re-apply the node's config so its firewall
   lets `.1` in on the ingress port (the port Traefik publishes on the
   node, read from its container, not `ingress_port`, which for a tunnel
   is the gateway's end). An ingress published on given addresses
   (`127.0.0.1` for an SSH tunnel) is restarted on those **and** the
   private address, so the tunnel keeps working until it's retired; one
   on every address already answers there and is restarted only when it
   doesn't trust `.1`'s forwarded headers. Then the gateway's agent
   `probe`s the address (the load balancer's path, from `.1`), and only
   then `ingress_host` and `ingress_port` become the address and the
   node's port, and every generated route whose backend was the old
   ingress is rewritten to it and loaded. If any check fails, Docktrine
   undoes the steps before it, in reverse, and says which one failed. A
   node with no ingress keeps its `ingress_host`.

How the ingress listened goes in `moved_from` (`ingress_bind`, when the
move restarted it), for the way back. The host keys for step 3 are read from the
node's `/etc/ssh/ssh_host_*_key.pub` by a one-off container of the agent's
image over the current connection, so a node whose keys Docktrine never
recorded (added by hand) moves too.

**The way back** is `docktrine network leave <node>`: it checks SSH and
Docker at the old address first (and stays on the network if that fails),
restarts the ingress where it listened before, points the generated routes
back at the old ingress, puts `host` and the ingress back from
`moved_from`, then removes the peer
from the gateway and the agent and its firewall chains from the node. A
node that joined over the network has no way back to public SSH: leaving
is refused (409), and it is removed with `docktrine nodes remove`.
Removing a node removes its peer, and its address stays retired.

**Removing a node reached through the tunnel** can't run `down` over a
`docker exec`: `down` takes away the tunnel the exec runs through, and the
exec never returns. Docktrine removes the agent's container first (`wg0`
outlives it), then starts a one-off, self-removing container of the
agent's image that runs `down`, without waiting for it.

**A new machine joining over the network:** the join (`network: true`,
the default while the network is ready) gives the install script the
CIDR, the agent's image and the endpoint. The script starts
`docktrine-wg` itself, refuses a CIDR clash (`overlaps`), skips the
firewall step, and posts its report with the agent's public key to `POST
/api/join/:token/network`. Docktrine creates the node at its new address
(`host` and `ingress_host`), trusts its host keys there, pushes the peer,
and streams back a `config <base64 JSON>` line that the script pipes into
`docktrine-wg apply`. It then waits up to a minute for SSH over the
tunnel, checks Docker and starts the ingress, published on the node's
private address only, so it needs no public port either (its firewall lets
in only `.1`). On failure the node and its member are removed, and the
script takes its agent down.

**The ingress after a reboot:** Docker can't publish a port on an address
that doesn't exist yet, and at boot it may start Traefik before the agent
brings `wg0` up; the start fails (`cannot assign requested address`) and
Docker doesn't try again. So the hub's loop starts a node's ingress that is
there but stopped, for nodes whose `ingress_host` is their address: when
the node's endpoint changes (a reboot gives `wg0` a new port, and a node
that comes back from behind a NAT shows up from a new one) and every 10
minutes otherwise. Any ingress Docktrine installs on a node on the network
trusts `.1` for forwarded headers, and listens on the node's private
address unless told otherwise (`--bind`).

What Docktrine doesn't do: close the node's public SSH, or stop the SSH
tunnel the gateway ran to its ingress. Both are outside Docktrine; the
docs (step 9) say how, once the node has run over the network for a
while.

#### The deny list

Member addresses become valid backends for custom routes, with
`network.route` on top of `routes.manage` (checked when a route is saved,
with names looked up; a name that doesn't resolve is let through, like the
rest of the list). Generated routes reach nodes'
ingresses through `ingress_host` and need nothing new. Refused whoever
asks, on top of today's list:

- Docktrine's address (`.2`), any port: it has no services, and the
  stack is Docktrine's own.
- The gateway's address (`.1`), treated like the gateway's other
  addresses: its SSH port and Docktrine's port are refused.
- Each node's SSH port at its member address, and Docker's ports (already
  refused everywhere).

Like the rest of the list, this checks names when the route is saved and
is a guard against mistakes; the node's firewall inside the tunnel is the
boundary.

#### Roaming

- **The gateway follows nodes by itself:** a node whose public IP changes
  sends its next keepalive from the new address, and WireGuard updates the
  peer's endpoint. The reconcile loop reads it back, so the UI shows the
  new endpoint. Docktrine never writes a node's endpoint to the gateway.
- **Members follow the gateway:** WireGuard resolves the endpoint name only
  when it's set. The agent (and Docktrine's stack) looks the name up again
  when the handshake with the gateway is older than 3 minutes, and every 5
  minutes after that until it's fresh, and sets the new address if it
  changed.
- **The agent resolves the name itself** (IPv4, 5-second timeout) and gives
  `wg syncconf` an address, never the name: `wg` would look the name up on
  every 30-second re-apply, and with DNS down it retries for a long time
  while holding the agent's lock. While the handshake is fresh it keeps the
  endpoint the interface has (which may be one WireGuard roamed to); a
  failed lookup keeps it too, with a warning, and is an error only when
  there's no endpoint yet (a join). The config's port changing means a
  lookup at once.
- **When the gateway moves, the old address must go:** a gateway that
  still has its old address can keep answering from it (seen in testing,
  with both on one interface), and nodes roam back to it, where nothing
  gets through. Moving the gateway means taking the old address away.

#### Network surfaces

- **Permissions:** `network.view` (members, addresses, status; deployers
  and admins by default) and `network.manage` (turning it on, moving and
  removing members, rotating keys, intermittent; admins only), both
  global-only, like `routes.manage`. `network.route` gates custom routes
  to member addresses.
- **API:** `GET /api/network` (the network and its members with status,
  the gateway's agent, and the firewall commands; never public keys or
  config hashes, so MCP doesn't get them either),
  `POST /api/network` (turn it on: endpoint, CIDR, port), `PATCH
  /api/network` (endpoint, MTU, keepalive), `DELETE /api/network` (off,
  only with no nodes as members), `POST /api/network/members` (`{server}`:
  move a node over), `PATCH /api/network/members/:node` (by node name, like
  leaving; `intermittent` from step 7, MTU still to come),
  `DELETE /api/network/members/:node` (leave, by node name; `?confirm=`
must be the node's name when given), `POST
  /api/network/members/:node/rotate` (by node name; 200 rotated, 202 pending, 502 fell back with `rotation_error`). Joins add `POST
  /api/join/:token/network`. Each change is audited.
- **CLI:** `docktrine network [status|enable|disable|join|leave|rotate|set]`;
  `docktrine nodes join` takes `--network` (the default once the network
  is on).
- **MCP:** `list_network` (read), `join_network` (move a node over),
  `remove_member` (leave) and `rotate_keys`, which need `confirm` set to
  the member's name (see [MCP server and Claude skill](#mcp-server-and-claude-skill)),
  and `set_member` (intermittent; MTU to come). Keys and configs stay out of MCP.
- **UI:** a **Network** page (it holds the gateway and Docktrine too, not
  only nodes): members with address, status, last handshake, endpoint and
  traffic, and rotate, intermittent and leave. On **Nodes**, a column for
  the node's network status and a **Move to the network** action. Built
  in step 8: the Nodes page has cards, not a table, so the status is a
  **Network** line in each card. Alerts are visible to callers with
  `network.view` only, like the load balancer's with `routes.manage`.
- **Alerts:** `network-member` when a member is `down` (no handshake for
  10 minutes; never for intermittent ones, which show as asleep), and
  `network-hub` when the gateway's agent isn't running or refuses its
  config. Both critical, and they resolve by themselves.
- **Skill:** (in [docs/network.md](../network.md), for the skill to embed, like
  the routes playbooks) playbooks for joining a node over the network, a node that
  went quiet (asleep or down, then the endpoint, then the firewall), and
  rotating keys.

#### Testing the network

Locally, with the systemd-container recipe for nodes, all on one host
(the host's kernel needs the `wireguard` module loaded, since containers
can't load modules):

- **Gateway:** a container from the server installer's test image, running
  Docktrine and `docktrine-wg`, on a Docker network `wan`, with the
  endpoint name `wg.test` in each member's `/etc/hosts`.
- **Node A:** on `wan`, reachable directly. Moved over from SSH, then back.
- **Node B, behind NAT:** on an internal network `lan-b` only, with its
  default route through a router container on both networks that
  masquerades. Joins over the network with no inbound port. Changing the
  router's source address (a second address on `wan` and an `SNAT` rule
  swapped to it, then `conntrack -F`) must leave B's address, SSH and
  routes working, with the new endpoint on the gateway.
- **The gateway moves:** give it a second address on `wan`, change
  `wg.test` on the nodes, then remove the old address (with
  `promote_secondaries` on, or the new one goes too); they re-resolve once
  the handshake goes stale. The agent's container has its own copy of the
  host's `/etc/hosts`, made when it was created: change it there too.
- **Fallbacks:** the agent with wireguard-go instead of the module, and a
  node with no handshake (UDP blocked) that the move undoes cleanly.
- **Unit:** config rendering with golden files, address allocation and
  retirement, rotation states, status from handshake times, and the deny
  list's new rules.

**Nodes that move or come and go.** A desktop at home, a laptop, or a server
on a dynamic IP can be a node: it dials out, needs no open ports and no
dynamic DNS, and keeps its address when its IP changes. A node can be
marked **intermittent**, for a machine that sleeps or shuts down: it shows
as asleep instead of down and raises no alerts. From phase 4 the scheduler
never puts the only replica of something there, avoids it for stateful
work, and treats it going away as normal rather than an incident. See
[Replicas and failover](#replicas-and-failover-phase-4). Such nodes matter most for
the [compute queue](compute-queue.md) (milestone 5).

### TCP and UDP routes (phase 3)

Routes for anything that isn't HTTP: databases, game servers, DNS, Git
over SSH, MQTT. A TCP or UDP route takes a port on the gateway and sends
what arrives there to its backends, optionally ending TLS first or
choosing a backend by SNI. Apps ask for them in `docktrine.yaml`, so a
database no longer needs a port published on its node.

**Nothing changes for an install with no TCP or UDP route:** no new port
opens on the gateway, and the rendered config is byte for byte what it
was (no `layer4` app, no listener wrapper on 443 unless NPM is behind).

Checked by hand against the `docktrine-lb` image (caddy-l4 v0.1.3) while
writing this: plain TCP and UDP proxying, passthrough by SNI on 443 next to
an HTTP route, Postgres behind termination (both the `SSLRequest` handshake
and PostgreSQL 17's direct TLS), and open TCP connections surviving a
reload that adds or removes other routes. (UDP sessions don't: step 2
found every load starts them again; see [UDP](#udp).)

#### What a route is

The [data model](#data-model) already has the columns; phase 3 fills them:

| | `tcp` | `udp` |
| --- | --- | --- |
| `listen_port` | required, 1–65535 | required, 1–65535 |
| `hostnames` | SNI names: required with `passthrough`, `auto` and `certificate:<id>`; none with `none` | none |
| `tls` | `none` (default), `auto`, `certificate:<id>`, `passthrough` | `none` only |
| `backends` | `host:port`, through the deny list | the same |
| `match` | none (SNI is `hostnames`) | none |

`options` for these kinds (anything else in `options` is refused):

- `proxy_protocol`: `off` (default), `v1` or `v2`. UDP takes `v2` only.
- `idle_timeout` (UDP): how long a client's session lasts with no packets,
  default 60 s, 5 s to 1 h. Caddy's default is 30 s; a minute keeps game
  and voice clients that send a keepalive every 30 s.
- `starttls: postgres` (TCP termination): the backend is Postgres, whose
  clients ask for TLS in plain text first (`SSLRequest`).
- `alpn` (TCP termination): protocols to offer, e.g. `["postgresql"]`. A
  client that sends ALPN gets refused when the server offers none
  (`tlsv1 alert no application protocol`, from psql 18 even without direct
  TLS), so `starttls: postgres` sets `["postgresql"]` itself.
- `allow` and `deny`: client address ranges, like HTTP routes', matched on
  the visitor's address. Worth setting on database routes.

Generated TCP and UDP routes also have `source: generated` and an
`environment_id`; there is one per entry in the environment's `routes:`
(see [Apps](#apps-tcp-and-udp-routes)), next to its HTTP route.

#### Listen ports

**One route per port and protocol**, with one exception: TCP routes that
all use SNI (`passthrough` or termination, with hostnames) can share a port
as long as no hostname is on two of them (an exact name under another
route's wildcard is fine: exact is matched first). A route without SNI takes its
port alone. TCP 5432 and UDP 5432 are different ports.

**Reserved**, whoever asks:

- TCP: the gateway's SSH port (the deny list's), 80, Docktrine's port (the
  port of `DOCKTRINE_LISTEN`, 3000 by default, even on loopback, since
  Caddy listens on every address), Docker's 2375 and 2376, and, while NPM
  is behind, the ports of `npm_http` and `npm_https`, and NPM's admin
  port 81.
- TCP 443 for anything but SNI routes, which share it with HTTP routes (see
  [TLS](#tls-for-tcp-routes)).
- UDP: 443 (HTTP/3, whether it's on yet or not) and the WireGuard port
  (`network.listen_port`, 51820 by default, even while the network is off).

A route on a reserved port is refused when it's saved, with the reason
(`port 3000 is Docktrine's`).

**Something else holds the port.** Caddy refuses a whole config when one
listener can't bind, which would take every route down with it. So:

1. The gateway's agent (below) reports the ports bound on the host, from
   `/proc/net/{tcp,tcp6,udp,udp6}` in the host's network namespace.
2. A port that's bound and isn't in the config Caddy runs now is held by
   something else: its routes are left out of the render, show
   **Port taken** on the Routes page and in `lb status`, and raise
   `lb-port-taken`. The rest of the config loads.
3. The report can be stale. If Caddy still refuses with `address already
   in use`, the loop marks the port it names as taken and renders again
   without it, once.

The alert resolves once the port is free and the route loads. A common
case: UDP or TCP 53 on a gateway running `systemd-resolved`, whose stub
listens on `127.0.0.53:53` and stops Caddy binding `:53`; the alert says to
set `DNSStubListener=no`.

#### The firewall

Docktrine's container can't change the host's firewall, and the load
balancer's container shouldn't be able to. The gateway already runs a
privileged agent, `docktrine-wg` (host network, `NET_ADMIN`), so it opens
route ports too:

- **The agent runs when the network is on or a TCP or UDP route exists.**
  Without the network, it runs with no interface: its `apply` JSON gets a
  `ports` list (`[{protocol, port}]`) and `interface` becomes optional.
  The container keeps its name.
- **The ports to open are the ones in the config Caddy runs** (the last
  accepted `lb_config_versions` row), so a revert, a pause or safe mode
  opens and closes the same ports as the routes they load. A port is opened
  before the config that listens on it is loaded, and closed after the
  config without it is.
- **ufw, or no manager:** the agent's own chain `DOCKTRINE-LB-INPUT`, in
  iptables and ip6tables (Caddy listens on both), jumped to first from
  `INPUT`, with one `ACCEPT` per port. ufw's own chains come after it in
  the same table, so the port opens without a `ufw allow`, and `ufw
  status` doesn't list it: `docktrine lb status` does. The agent uses the
  host's iptables backend (nft or legacy), as it does for `wg0`.
- **firewalld:** an `ACCEPT` in iptables doesn't help, since firewalld's own
  nftables table drops the packet anyway. The agent sees firewalld's table
  and says so in its report; Docktrine then recreates it with the host's
  system D-Bus socket mounted, and it adds each port to firewalld's
  **runtime** config (`addPort` on the default zone), never `--permanent`.
- **Only Docktrine's rules.** The agent records what it added and removes
  only that. A port firewalld already had open is recorded as the user's
  and never removed. Rules go when the route goes, and all of them when
  the agent is removed (the load balancer and the network both off).
- **Runtime only, put back by the loop.** Nothing is written to the host's
  saved firewall config. A reboot or `firewall-cmd --reload` drops the
  rules; the agent's 30-second re-apply puts them back, and a rule that
  can't be applied raises `lb-firewall`. Removing Docktrine leaves nothing
  behind after a reboot.
- **Nftables rulesets of the user's own** (no ufw, no firewalld, a `drop`
  policy) aren't managed: `lb status` says the firewall is unknown and
  prints the ports to open. Cloud providers' firewalls are the user's too,
  and saving a route says so.

Deleting or disabling a TCP route stops new connections. Ones already open
go on until they end (seen in the spike: the route's listener closes, its
connections don't, and conntrack keeps them through the firewall).
Restarting `docktrine-lb` ends them. A UDP route's sessions end with it.

Built in step 3, with what the design above left open:

- **The agent:** a config with no interface name has only `ports`
  (ParseConfig refuses anything else in it), and applying one removes a
  `wg0` the previous config made. `docktrine-wg ports` reports the
  firewall (`iptables`, `firewalld` or `unknown`), whether it has D-Bus,
  each port and whether it's open now, the last error opening them, and
  the host's bound sockets. firewalld is told apart by its `inet
  firewalld` nftables table (`nft` and `dbus-send` are in the image);
  `unknown` is a dropping input chain in any other nftables table. A port
  that can't be opened is a warning, never a failed apply, so it can't
  take the tunnel down. The D-Bus mount is sticky: once the container has
  it, upgrades keep it.
- **Never opening a taken port:** taken ports are found before anything
  opens, so a service someone else runs on the gateway isn't exposed by
  Docktrine's rule. A port Caddy refuses with `address already in use`
  that the report missed is left out for 5 minutes, then tried again.
- **Pinned configs** (revert, pause, safe mode) open their ports like any
  other, but taken ports aren't left out of them: a stored version is
  loaded as it is.
- **Docktrine restarting** with the network on keeps the agent's ports
  (the hub adopts them from `ports`) until the load balancer says which
  it wants, so there's no gap.
- **`lb status` and `/api/lb/status`** list each port with a state: `open`,
  `failed`, `unmanaged`, `taken` or `not loaded` (its routes aren't in
  the config Caddy runs yet).
- **firewalld quirk:** a port the user opened in the runtime config only
  (not `--permanent`) is gone after `firewall-cmd --reload`; the agent then
  opens it and counts it as its own. Ports the user made permanent are
  never touched.

#### TLS for TCP routes

- **`none`:** bytes in, bytes out.
- **Termination** (`auto` or `certificate:<id>`): Caddy's `tls` handler with
  a connection policy for the route, then the proxy, so the backend gets
  plain TCP. `auto` names are added to the TLS app's managed certificates,
  and Caddy gets them by HTTP-01 on 80: the HTTP server answers challenges
  for every name Caddy manages, NPM behind or not (step 5 checked it
  against a Pebble that validates for real, a name only a Postgres route
  has, with NPM behind). Uploaded certificates are picked by tag, as for HTTP. A port with
  one terminating route sets `default_sni` to its first hostname, so
  clients that connect by IP (no SNI) still get a certificate.
- **Postgres** (`starttls: postgres`): a route matching `postgres` runs
  `postgres_tls` (it answers the `SSLRequest`), then `tls`, then the
  proxy; a second route matching `tls` takes direct TLS from PostgreSQL 17+
  clients (`sslnegotiation=direct`). Tested with psql 18 (`sslmode=verify-full`, both
  `sslnegotiation` modes) against Postgres 16 behind the gateway. A
  Postgres route takes its port alone: sharing one by SNI after
  `postgres_tls` would need a `subroute` handler per SNI, and wasn't
  built (step 5 left it; a second database gets a second port). MySQL's and SMTP's in-band
  TLS aren't supported: their routes use `none` or `passthrough`.
- **Passthrough:** matched on the `tls` SNI, proxied still encrypted. The
  backend holds the certificate.
- **On 443**, passthrough and terminating TCP routes go in the HTTPS
  server's layer4 listener wrapper, before the NPM fall-through and before
  Caddy's own TLS. A connection whose SNI matches a TCP route goes to it;
  anything else carries on to Caddy's HTTP routes (seen in the spike: an
  unmatched SNI reaches the next wrapper), then NPM or the unknown-host
  answer, as today. The wrapper is only there when a TCP route uses 443 or
  NPM is behind.
- **Precedence on 443:** a hostname can't be on an HTTP route and a TCP
  route at once, and a TCP wildcard can't cover an HTTP route's exact
  hostname (refused when saved; the wrapper can't hand a connection back
  once it has matched). An exact TCP hostname under an HTTP wildcard wins,
  as exact before wildcard says. Among TCP routes on one port: exact before
  wildcard, then `priority`.
- Certificates for TCP hostnames are checked like HTTP ones (expiry by
  connecting, `cert-expiry`, `cert-missing`), dialing the route's port
  (with an `SSLRequest` and ALPN `postgresql` first for Postgres). Only
  routes that end TLS: a passed-through certificate is the backend's. A
  hostname on an HTTP route and a TCP route is checked once, on 443; a
  route on a taken port isn't loaded, so it isn't checked (`lb-port-taken`
  says why). A failed handshake counts as missing.

#### UDP

- One session per client address and port. A session ends after
  `idle_timeout` without packets; the next packet starts a new one, from a
  new source port on the gateway. Backends that key players or peers on
  the address they see (some game servers) drop them then: raise the
  timeout.
- **What caddy-l4 can't do for UDP:** DTLS (no TLS of any kind, so `tls`
  is `none`), choosing a backend by anything in the packet (QUIC SNI
  included), PROXY protocol v1, and health checks (TCP's come with phase
  4).
- **Every config load starts new sessions, on every UDP route.** caddy-l4
  closes its UDP sockets on each load (Caddy reuses the bound port, but
  the session table goes), so after any route change, a pause, a revert
  or a certificate setting change, a client's next packet starts a new
  session from a new source port, as after `idle_timeout`. Clients keep
  being answered (DNS, and anything stateless, doesn't notice); backends
  that key peers on their address see a new one. Found in step 2's
  integration test (the spike only checked that answers kept coming). The
  Routes screen and the docs should say so for UDP routes; avoiding it
  would mean a caddy-l4 change.

#### Visitors' addresses on TCP and UDP

The PROXY protocol, per route, off by default, since a backend that doesn't
expect it reads the header as garbage: `v1` (text, TCP only) or `v2`
(binary, TCP and UDP). Postgres, MySQL and Redis don't take it; nginx,
HAProxy, Traefik's TCP entry points and many game and mail servers do.
Without it, backends see the gateway's address (`.1` on the WireGuard
network). Inbound PROXY headers (a load balancer in front of the gateway)
aren't accepted.

#### Backends

As for HTTP routes: `host:port`, checked against the deny list when saved,
WireGuard member addresses with `network.route` on top of `routes.manage`.
UDP backends are dialed with `udp/`. Several backends are balanced round
robin with weights, with no health checks until phase 4.

#### Apps: TCP and UDP routes

`docktrine.yaml` gets a `routes:` list per environment for TCP and UDP, and
an `http:` block for the options of the environment's HTTP route:

```yaml
environments:
  production:
    node: n1
    hostnames: [notes.example.com]
    port: 8000
    http:                       # the HTTP route of hostnames
      max_body: 2GB
      headers: { X-Frame-Options: DENY }
      allow: [203.0.113.0/24]
    routes:
      - port: 5432              # on the gateway
        service: db             # compose apps; default: expose.service
        target: 5432            # the container's port; default: port
        tls: auto
        hostnames: [db.notes.example.com]
        options: { starttls: postgres, allow: [198.51.100.7/32] }
      - port: 27015
        protocol: udp           # default tcp
        service: game
        options: { idle_timeout: 2m, proxy_protocol: v2 }
```

- **Becoming routes.** Each entry is a generated route (`source:
  generated`, named `<app>-<env>-<protocol>-<port>`) to the node: Docktrine
  publishes the container's port on the node at `<node's WireGuard
  address>:<node port>`, so it's reachable only through the tunnel, and the
  route's backend is that address and port. The node port is picked by
  Docktrine from `40000–40999` (`DOCKTRINE_ROUTE_NODE_PORTS`), the lowest
  one no other generated route on that node has, and kept in the route so
  redeploys reuse it. On the gateway as a local node it's published on
  `127.0.0.1`.
- **The node's firewall** lets in from `.1` only the ingress port today, so
  writing such a route also pushes the node's agent config with its node
  ports added (`NodeAccess`, TCP and UDP), as `set_member` pushes. The
  periodic node pass (phase 2's leftover) is still not needed for this.
- **Nodes not on the WireGuard network** can't have these routes: the
  deploy fails and says to move the node over (`docktrine network join`),
  or to use `publish:` on the node instead.
- **Who may open a port.** Deployers change their apps' routes through
  deploys, and a new public port is a bigger thing than a hostname, so apps
  may only take ports in `lb_settings.app_ports` (ranges, e.g.
  `5432,6379,27000-27100`), which only admins set. Empty by default: a
  deploy asking for a port says to ask an admin.
- **Conflicts.** A port (and protocol) another environment or a custom
  route holds fails the deploy before any container starts, and names the
  owner, as a hostname does. SNI routes on a shared port conflict only on
  overlapping hostnames. `routes move` doesn't take ports; deleting the
  custom route frees one.
- **`publish:` stays** what it is: a port on the node, which the gateway
  doesn't know about. A deploy that publishes the same container port it
  also routes says so in its log (`5432 is still published on n1 at
  0.0.0.0:5432; drop it from publish: once clients use the gateway`).
  Published ports aren't turned into routes by themselves, since that would
  open public ports nobody asked for.
- **Previews** can't have TCP or UDP routes (they can't publish either).
- **Deploys and destroys** behave as for HTTP: routes written and loaded
  before containers change (a route to a container that isn't up yet
  refuses connections for a moment), routes pending when the instance is
  unreachable, a refusal failing the deploy, destroys removing routes
  first.
- **Built in step 6:** one route per port and protocol in an environment
  (the name has no room for more; list every SNI hostname on it). The
  node's firewall rules come from the routes themselves: rendering a
  node's config adds every generated tcp/udp route's node port to its
  address, so a later push (move, rotation) keeps them. A deploy pushes
  only when an address's node ports changed, and a failed push fails the
  deploy with the routes put back. Image apps keep their node port, so a
  redeploy stops the old container first, as `publish:` does. The
  gateway's own machine is a `unix://` node. Moves between NPM and the
  load balancer, and an ingress rerouted when a node moves, keep an
  environment's tcp and udp routes.
- **Found in step 7 (not built):** the installer sets
  `DOCKTRINE_LOCAL_NODE=false`, so on a real gateway the apps on its own
  machine run on an `ssh://` node to itself. That node can't join the
  network (it's the hub) and isn't `unix://`, so `routes:` refuses it.
  Until Docktrine recognises the gateway's own SSH node as local (publish
  on `127.0.0.1`, no push), such ports move with a custom route to a port
  published on `127.0.0.1` ([how](../routes.md#moving-a-published-port-to-the-gateway)). Also
  open: a container bound to a node's WireGuard address fails to start if
  Docker starts it before `wg0` at boot, and nothing restarts it (the
  ingress has `watchIngresses`; route containers don't). Documented in
  `docs/routes.md`.
- **The HTTP options question** ([Open questions](#open-questions)) is
  settled here: `http:` takes `max_body`, `headers` (response headers, set
  as for custom routes) and `allow`/`deny`, applied to all of the
  environment's hostnames. Path prefixes aren't in: the node's Traefik
  routes by Host only, so a path on the gateway can't reach another
  service yet.

#### Rendering TCP and UDP

`Render` adds a `layer4` app with one server per port and protocol, named
`tcp-<port>` or `udp-<port>`, listening on `tcp/:<port>` or `udp/:<port>`
(IPv4 and IPv6):

```json
"tcp-5432": {
  "listen": ["tcp/:5432"],
  "routes": [
    { "match": [{ "postgres": {} }],
      "handle": [
        { "handler": "postgres_tls" },
        { "handler": "tls", "connection_policies": [{ "alpn": ["postgresql"], "default_sni": "db.example.com" }] },
        { "handler": "proxy", "upstreams": [{ "dial": ["10.88.0.16:40000"] }] }
      ] },
    { "match": [{ "tls": {} }],
      "handle": [ "…the same tls and proxy…" ] }
  ]
},
"udp-27015": {
  "listen": ["udp/:27015"],
  "idle_timeout": "1m0s",
  "routes": [{ "handle": [{ "handler": "proxy", "proxy_protocol": "v2",
    "upstreams": [{ "dial": ["udp/10.88.0.17:40001"] }] }] }]
}
```

- Routes inside a server: `allow`/`deny` as a `remote_ip` match on each,
  SNI routes sorted exact first, then wildcards, then `priority`; a shared
  port ends with no catch-all, so an unknown SNI is closed.
- TCP routes on 443 become routes of the HTTPS server's layer4 listener
  wrapper instead, before the NPM fall-through.
- **Other routes' TCP connections survive a change.** Caddy loads a new config
  as a whole, but layer4 servers whose listeners are unchanged keep their
  sockets, and TCP connections already proxied go on through loads that
  add and remove other ports; a change to a route's own server lets its TCP
  connections finish on the old backend. **UDP sessions restart on every
  load** (see [UDP](#udp)): the client is still answered, in a new session.
  Step 2's integration test (`TestAgainstCaddyL4`) keeps both checked.
- A TCP route alone on a port (not 443) that ends TLS matches any TLS
  connection, with `default_sni`, so clients by IP work; on a shared port,
  and on 443, routes match by SNI and nothing else is caught.
- caddy-l4's proxy differs from Caddy's HTTP one: the balancing policy is
  `load_balancing.selection` (`round_robin`, or `weighted_round_robin` with
  `weight` on each upstream), and `dial` is a list.
- History, revert, pause and safe mode work as for HTTP: the layer4 app is
  part of the same config, hash and `lb_config_versions` row. Safe mode
  loads system routes only, so it closes every TCP and UDP port.

#### Surfaces for TCP and UDP

- **API:** `/api/routes` takes `kind`, `listen_port`, `tls` and the options
  above, with `?dry_run=true` listing ports to open and close and
  certificates to get. `/api/routes/test` also takes `tcp://host:port` and
  `udp://:port` (with `sni` for TCP): which route, and why. With
  `connect=true` (TCP) it also dials each backend from Docktrine, and for
  a route with TLS does the handshake through the gateway's port, returning
  the certificate a client gets (the load balancer's when it ends TLS, the
  backend's when passed through; none while the load balancer is off); it
  can't prove the gateway's firewall, since it doesn't come from outside. `lb_settings` gains
  `app_ports`. `/api/lb/status` lists each port: route, firewall state
  (open, failed, unmanaged) and whether something else holds it.
- **CLI:** `docktrine routes add NAME --tcp 5432 --to 10.88.0.16:5432
  [--tls auto|passthrough|cert:<id> --hostname db.example.com]
  [--proxy-protocol v2] [--allow CIDR]`, `--udp 27015 [--idle-timeout
  2m]`; `routes list` gains kind and port columns; `routes test
  tcp://db.example.com:5432`; `lb status` lists the open ports.
- **MCP:** `set_route` (with `dry_run`) and `test_route` take the same
  fields; `lb_status` shows the ports. The same permissions.
- **UI:** the Routes page's form gets a kind (HTTP, TCP, UDP), the listen
  port, and only the TLS modes and options the kind allows; the list
  shows `tcp/5432` where HTTP routes show a hostname, and Port taken or
  Firewall failed as a status. An app's Domains section lists its TCP and
  UDP routes.
- **Permissions:** custom TCP and UDP routes need `routes.manage` (and
  `network.route` for member addresses), like HTTP ones. Apps' need a port
  in `app_ports`.
- **Alerts:** `lb-port-taken` (warning, one per port), `lb-firewall`
  (critical: the port of a loaded route isn't open), and `cert-expiry` and
  `cert-missing` for TCP hostnames.
- **Skill playbooks:** expose a database (a `routes:` entry with
  termination and an `allow` list, then psql with `sslmode=verify-full`),
  and a port that won't open (`lb status`: port taken, firewall, then the
  cloud provider's firewall).

#### Testing TCP and UDP

From a client outside the gateway's Docker (the laptop, against a gateway
in a systemd container with ufw on, and once with firewalld):

- a TCP echo and a UDP echo (`socat`), on a node over WireGuard and on a
  plain address, including a session that stays open while another route
  is added and removed;
- Postgres behind termination with a Pebble certificate, with `psql
  sslmode=verify-full`, by `SSLRequest` and by direct TLS;
- a TLS service (`openssl s_server`) passed through by SNI on 443 next to
  an HTTP route and the NPM fall-through, and on another port;
- a port held by something else (`socat` bound first): the alert, and every
  other route still loaded;
- the firewall rule removed by hand (`iptables -D`, `firewall-cmd
  --reload`): back within 30 seconds.

### Replicas and failover (phase 4)

An environment can run replicas on several nodes. Every replica is a
backend of the environment's routes, so a replica or a node that fails
leaves the pool instead of taking the app down. What happens when something
fails:

| What fails | What happens | Who does it |
| --- | --- | --- |
| A replica crashes or hangs | Health checks take it out of the pool in seconds. Requests that never reached it, and idempotent ones, retry on another replica. | The gateway: health checks, retries |
| A whole node goes down, or an intermittent node goes to sleep | All its replicas leave the pool, and traffic moves to the other nodes | The gateway |
| …and capacity needs restoring | After a grace period a replacement starts on a healthy node, and joins the pool without a config load | Docktrine: scheduler, dynamic upstreams |
| A deploy | Replicas are replaced one at a time, across nodes, each drained first and health-gated after | Docktrine drives it, the gateway drains |
| A load balancer instance | Nothing takes over yet: there is one, on the gateway | A [future improvement](#future-improvements) |
| Docktrine itself | Traffic and failover between existing replicas keep working, from the gateway's last list. Nothing is rescheduled until Docktrine is back. | The gateway; Docktrine HA is an open question |

**Nothing changes for an environment with one replica, or a route with one
backend:** the environment keeps its node, its containers and their names,
and its routes render byte for byte as before (static upstreams, no health
checks, no new handler). `docktrine.yaml` files without the new keys mean
what they meant before. A route only renders differently once it has a
second backend, or once its options ask for checks or a policy.

**Settled here** (they were [open questions](#open-questions)):

- **Multi-node environments are in this milestone**, as phase 4, for
  stateless environments only. Anything with a volume waits for milestone 2
  (replicated databases) or shared storage.
- **Scheduling** is spread first (one replica per node), then the least
  loaded node, filtered by labels and pins: see [Scheduling](#scheduling).

Checked against the sources this build pins (Caddy v2.11.9, caddy-l4
v0.1.3) while writing this:

- **Caddy runs no active health checks for dynamic upstreams**
  (`reverseproxy/healthchecks.go`). A dynamic upstream module has to check
  health itself and return only usable backends. (Step 4: their passive
  state is kept, though, in a table of dynamic hosts that forgets an
  address after it goes unused for a while, so passive checks and
  `fail_duration` work on dynamic routes as on static ones.)
- **Every config load closes WebSockets on every HTTP route**: the proxy's
  `stream_close_delay` defaults to none and we don't set it. Phase 4 keeps
  replica changes off the config load path for this reason (see
  [Dynamic upstreams](#dynamic-upstreams)); setting the delay would change
  every route's rendered config, so it stays out of this phase.
- **caddy-l4's checks are a TCP dial**: `active` (`port`, `interval`,
  `timeout`, `rise`, `fall`, `close_if_unhealthy`) and `passive`
  (`fail_duration`, `max_fails`, `unhealthy_connection_count`). A UDP dial
  always succeeds, so neither catches a dead UDP backend. Policies:
  `random`, `random_choose`, `least_conn`, `round_robin`,
  `weighted_round_robin`, `first`, `ip_hash`; retries as
  `try_duration`/`try_interval`. It has no dynamic upstream sources.

#### Replicas in the data model

```
replicas
  id, environment_id (ON DELETE CASCADE), ordinal (1, 2, …)
  server         the node's name, as environments.server
  state          pending | starting | running | draining | stopping |
                 stopped | failed | lost
  health         unknown | healthy | unhealthy (the gateway's view), health_at
  deployment_id  the deployment it runs
  node_ports     JSON {route_id: port}: TCP and UDP routes' node ports here
  pinned         from nodes: / node: in docktrine.yaml
  lost_at, created_at, updated_at
  UNIQUE(environment_id, server)        -- one replica per node

environments  + replicas INTEGER NOT NULL DEFAULT 1   (wanted)
              + placement JSON                         (labels, intermittent)
              + candidates JSON   (nodes the last deployer could use)
servers       + labels JSON                            ({"zone": "a"})
```

- **The container or compose project is not stored:** it's what it is
  today (`<app>-<env>`, or an adopted project's name), on each replica's
  node. One replica per node keeps names, Traefik's labels and node ports
  as they are.
- **`environments.server` stays**, as the node of the lowest ordinal still
  running (replica 1 until it's lost or scaled away). Everything that reads
  it today (destroys, logs, backups, `docktrine status`) keeps working for
  one-replica environments; code that acts on replicas reads the rows.
- **The migration** inserts one row per environment that has none:
  ordinal 1, `server` = the environment's `server`, `deployment_id` = its
  `current_deployment_id`, state `running` when that's set (else
  `stopped`), health `unknown`, `pinned` true. It's one `INSERT … SELECT …
  WHERE NOT EXISTS`, so it runs on every start, touches no container, and
  every environment created afterwards gets its row in the same
  transaction. Step 2 checks it on a copy of a real database's schema.
- **The API's environment** keeps `server` and adds `replicas` (wanted) and
  `replica_list` (`ordinal`, `server`, `state`, `health`, `deployment_id`,
  `pinned`, `created_at`, …). A one-replica
  environment's output only gains the two fields.
- **Node ports move to the replica:** phase 3 keeps a generated TCP or UDP
  route's node port in the route; with replicas each node picks its own
  (still the lowest free in `40000–40999` there), kept on the replica so
  redeploys reuse it. A one-replica environment keeps the route's port.

#### Asking for replicas in `docktrine.yaml`

```yaml
environments:
  production:
    replicas: 3                 # default 1
    nodes: [n1, n2]             # pinned; the rest are scheduled
    placement:
      labels: { zone: east }     # scheduled nodes must have these labels
      intermittent: extra       # never (default) | extra
    healthcheck: /healthz       # required with replicas > 1
    health:                     # optional, the gateway's checks
      interval: 2s
      timeout: 2s
      fall: 2                   # failures before out
      rise: 2                   # successes before back
      status: 2xx
    http:
      balance: least_conn       # see Policies
      sticky: cookie            # off | cookie | client_ip
      retries: { methods: [GET, HEAD, OPTIONS], duration: 5s }
    drain: 10s                  # how long a replica drains before it stops
```

- **In the deploy's spec**, `node` stays the first pinned node and
  `nodes` lists every pin (empty with a single `node:`), so what reads
  `node` today keeps working. With `replicas` and no pins at all, `node`
  is empty until the scheduler places replica 1.
- **`replicas` is a count; `nodes` pins.** `node: n1` is the same as
  `nodes: [n1]`; giving both is refused. With `nodes` and no `replicas`,
  `replicas` is the length of `nodes`. More pins than `replicas` is
  refused. `node:` alone, as today, is one pinned replica.
- **Labels** filter the nodes the scheduler may add (not the pinned ones).
  Labels are set on nodes by admins (`docktrine nodes label n2 zone=east`).
- **Compose stacks are replicated whole:** every service runs on every
  replica's node. A stack's services reach each other on the node's compose
  network; there's no network between one node's `web` and another's
  `redis`, so replicating some services and not others would break them.
  A stack that needs a shared service (a database) keeps it in another
  environment with one replica and reaches it by a route.
- **Refused with `replicas` > 1**, before anything is pulled, with the
  reason in the error:
  - `volumes:` on the environment, and in a compose stack any named
    volume, anonymous volume, or writable bind mount: each replica would
    write its own copy, and the copies drift apart silently. Read-only
    binds of files in the stack's directory are fine (they ship with the
    stack to every node), and so is `tmpfs`.
  - `backup:` (there's nothing to back up).
  - `publish:`: a port on each node isn't load balanced or health
    checked; `routes:` does that.
  - No `healthcheck` path, when the environment has `hostnames`: the
    gateway checks each node through its Traefik, which answers 404 for a
    hostname it has no container for, so without a path the check can't
    tell a missing replica from an app's 404. An environment with only TCP
    or UDP routes needs no path (its checks dial node ports).
  - A node that isn't on the WireGuard network, pinned or scheduled: the
    gateway reaches replicas, checks them and their node ports over it.
- **Previews** always have one replica, on the preview's node; `replicas`,
  `nodes` and `placement` are ignored for them, with a line in the log.

#### Scheduling

Which nodes get the replicas that aren't pinned, at a deploy, a `scale`,
or a replacement:

1. **Candidates:** nodes the deployer may deploy to (a deployer limited to
   some servers only gets those), on the WireGuard network, status `up`,
   matching `placement.labels`, without a replica of this environment.
   Every node the deployer may deploy to is saved on the environment
   (`candidates`, whatever state it's in then; step 6), so replacements run
   later by Docktrine itself stay within what the last deployer could use.
   A spec that needs host access only saves nodes where they have that too.
2. **Not intermittent:** intermittent nodes are left out, unless
   `placement.intermittent: extra` (below).
3. **Least loaded:** fewest running containers that Docktrine manages,
   then most memory (`docker info`'s `MemTotal`), then name. Resource
   requests (`cpus`, `memory`) are out of this phase. (Step 5 counts
   replica rows that aren't stopped, failed or lost, then the name: no
   Docker call while scheduling, so a dry run is instant. Memory is left
   for when it matters.)
4. **Stable:** a redeploy keeps every replica where it is. Nothing moves
   unless a node is lost, a pin changes, or `replicas` goes down (the
   highest ordinals go first).

**Step 5 also found:** the gateway's own node (Docker over the local
socket) counts as on the network, since the load balancer reaches it on
127.0.0.1; a node needs an ingress (`ingress_host`/`ingress_port`) only
when the environment has hostnames; and pinned nodes are checked like
scheduled ones (but not filtered by labels) once there's more than one
replica.

**Not enough nodes:** a deploy or `scale` that can't place every replica
fails before anything changes, naming the candidates and why the others
were left out (`n3: not on the network`, `n4: no label zone=east`). A
replacement that can't find a node leaves the environment short and raises
`replicas-short`; the environment keeps serving from what's left.

**Intermittent nodes** (phase 2's flag) never count towards `replicas`, so
the environment never depends on one for its last replica. With
`intermittent: extra`, each eligible intermittent node also gets a replica
on top of the count, with a quarter of the others' weight while it's
awake, and its sleep raises nothing and replaces nothing. Step 6 settled:

- `extra` works with `replicas: 1` too (one node plus a desktop at home),
  and then refuses what replicas do (volumes, `backup:`, no `healthcheck`).
- Pinning an intermittent node is refused once the environment is
  replicated. A regular replica on a node later marked intermittent stays
  until the next deploy.
- An extra replica never fails a deploy: it's left out with a warning, and
  tried again later.
- Regular replicas weigh 4 and extra ones 1, only while there's an extra
  one, so other environments' lists don't change.

#### Health checks and retries

| | HTTP | TCP | UDP |
| --- | --- | --- | --- |
| Active | `GET <healthcheck>` with the route's first hostname as `Host`, through the node's Traefik; `status` (default 2xx) | caddy-l4's dial; a replica's node port, or `health_port` (`options.health.port` on custom routes) | none in caddy-l4: its check dials with the upstream's own network, so a `udp/` backend is dialed over UDP even on another port, which always succeeds. Custom UDP routes refuse `health`; `health_port` for apps' replicas needs Docktrine or the module to dial it (step 5) |
| Passive | custom routes: Caddy's (`fail_duration` 30s, `max_fails` 3, dial errors only); generated: none (see above) | `fail_duration` 30s, `max_fails` 1 | none |
| Retries | dial errors always; after a request was sent, only `retries.methods` (default GET, HEAD, OPTIONS), within `duration` (5 s) every 250 ms | `try_duration` 5s: connections that never got through | none |
| Defaults | interval 2s, timeout 2s, fall 2, rise 2 | the same | — |

- **The module's checks send `Host`** (step 5): its health settings
  gained `host`, which generated routes set to their first hostname, so
  the check through the node's Traefik reaches the app rather than
  Traefik's 404.
- **A dead replica is out in about 4 to 6 seconds** with the defaults;
  meanwhile its new connections fail to dial and are retried on another.
  That holds for a dead *node*. When only the container stops, the node's
  Traefik is still there and answers 502 or 504 for it, which Caddy passes
  on (step 7: 9 requests failed at 200 a second before the checks caught
  it). Retrying those for idempotent methods (`retry_match` on the status)
  would close the gap; not built.
- **Where the checks come from:** the environment's `healthcheck` path
  (today's key, already a path for image apps) and its `health:` block;
  custom routes take the same fields in `options.health`. A route with one
  backend has no checks unless asked, so it renders as today.
- **The deploy's Docker health check** (`waitHealthy`) is separate and
  stays: it gates a replica before the gateway sees it.
- **UDP replicas** leave the pool when Docktrine sees them gone (container
  not running, node lost), through a config load; with `health_port`, as
  soon as Docktrine's own dial of it fails (caddy-l4 can't: see the table;
  found in step 3).
- **Opt-in on custom routes** (step 3): a route renders passive checks and
  retries only once its options ask for any of `health`, `balance`,
  `sticky`, `retries`, `max_requests` or `close_if_unhealthy`. A custom
  route that already has several backends and none of them renders as
  before (round robin, no checks), so upgrades change no config.
- **A backend that failed passive checks stays out** until its failures
  are older than `fail_duration` (30 s), even once it passes its active
  checks again: measured in step 3, it came back about 30 s after the
  last failed request, not after `rise` checks.
- `close_if_unhealthy` (TCP) is an option, off by default: open
  connections to a replica that fails its checks are closed so clients
  reconnect elsewhere, instead of hanging until a timeout.

#### Policies

Per route (custom routes' `options`, an environment's `http:` or a
`routes:` entry's `options`), with these defaults:

- **`balance`:** `round_robin` (default; `weighted_round_robin` when
  weights differ), `least_conn`, `random_two` (`random_choose` 2),
  `first` (failover only: the first healthy backend takes everything).
- **Weights:** per backend on custom routes, as today. On generated routes
  all replicas weigh the same, except intermittent ones (a quarter).
  Caddy's and caddy-l4's other policies ignore weights, so weights other
  than 1 are refused with `balance` other than `round_robin` and with
  `sticky: client_ip` (step 3).
- **`sticky`:** `off` (default), `cookie` (HTTP: Caddy's `cookie` policy,
  cookie `dt_sticky`, HMAC with one secret per install, derived from the
  secrets box's key and filled in like certificate keys (`{docktrine.secret.sticky}`),
  falling back to `balance`; step 3 dropped "per route": a cookie only
  names a backend's address, and stays on its own hostname), or `client_ip` (HTTP `client_ip_hash`, which uses the
  visitor's address as [trusted](#visitors-addresses); TCP and UDP
  `ip_hash`). A sticky replica that fails its checks loses its clients to
  another, which is the point.
- **Circuit breaking** is passive health checks plus a per-backend limit
  (`max_requests`, HTTP, static upstreams only). Caddy ships no circuit
  breaker module, and we don't add one in this phase.

**Changed without a deploy** (polish step 3): an app's `balance`, `sticky`,
`max_requests`, `retries`, `health` (all but its path) and `drain` can be
set through `PATCH /api/routes/<id>/balancing`, with deploy on the
environment. What differs from the current deployment's spec is kept in
`environments.balancing`, written in the same transaction as the route, and
put on top of the spec whenever the environment's routes are written again
(a rollback, a scale, the keeper replacing a replica). Only a deploy of
`docktrine.yaml` (`POST /deployments`) leaves it out, and drops it once it
succeeds; a failed one leaves it. Replicas and nodes stay with `scale`.

**Backup backends** (custom HTTP and TCP routes; built in
[backup-backends-progress.md](backup-backends-progress.md), used as in
[routes.md](../routes.md#backup-backends)): balance over the main backends,
and use the backups only when no main one is healthy.
`balance: first` already gives failover in order, one backend at a time. No
policy of Caddy's or caddy-l4's does "these, else those": each picks among
all available upstreams. So there is:

- a selection policy module in `lb/docktrine`, once for HTTP and once for
  caddy-l4 (`docktrine_tiers`): it asks an inner policy for one of the main
  upstreams, and asks for a backup when there is none. `lb/docktrine`
  depends on caddy-l4 for it;
- `Backend.Backup`, its validation (not with `first`, sticky or weights), the
  render, `on_backups` in the route state, `--backup` in the CLI, and the
  Routes page;
- and, since a config with a new module can't load in an older image, the
  same care as `docktrine_traffic`: render it only when the image has it,
  and `forget_lb_config` in `install-server.sh` for downgrades.

#### Dynamic upstreams

**A Caddy module in our build** (`lb/docktrine/`, compiled in with
xcaddy), not admin API patches: Caddy turns every admin API change into a
config load, and a load closes every route's WebSockets.

- **`http.reverse_proxy.upstreams.docktrine`** is the upstream source of a
  generated HTTP route whose environment has more than one replica:
  `"dynamic_upstreams": {"source": "docktrine", "route": "<route id>"}`. It
  returns the route's backends that are healthy and not draining. Weights
  are applied **by repetition** (step 4; sampling was the first idea, but
  with round robin a 3:1 weight gave about 5:1): a backend of weight 3 is in
  the list three times, interleaved in smooth weighted round robin order
  (`a b a c a`), weights divided by their GCD and scaled to at most 64
  entries. Every Caddy policy then shares requests by weight, with no
  policy of our own. Sticky routes render `all_backends` and get each
  healthy backend once, since their policies hash the list. With no
  healthy backend it **fails open**: every backend not draining, then every
  backend, so Caddy's passive checks and retries decide rather than a
  certain 502. A backend new to a list starts healthy (it joins after its
  health gate) and is checked at once; one already in it keeps its state.
- **It checks health itself**, with the route's `health` settings, since
  Caddy doesn't for dynamic upstreams. State lives in a package-level pool,
  so it survives config loads.
- **Docktrine sets the lists through the admin socket**, on endpoints the
  module adds (`caddy.AdminRouter`; they don't load a config):
  `PUT /docktrine/upstreams/<route>` with `{hash, backends: [{address,
  weight, draining}], health, max_requests}`, `DELETE` of the same, and
  `GET /docktrine/upstreams` (every route's list, each backend's health,
  last error and in-flight count, and the hash). The hash is Docktrine's,
  stored and handed back as is, so the two sides never have to agree on an
  encoding. In-flight counts come from Caddy's own
  `/reverse_proxy/upstreams` handler, called in process (its host table
  isn't exported). The reconcile loop compares hashes on every pass, puts
  back what differs and deletes lists of routes that are gone, whatever
  config runs (pinned or refused too). What it read is in the gateway's
  status (`upstreams`); step 5 copies health into `replicas.health`.
- **When Docktrine is down** the module keeps its last lists and keeps
  checking, so failover between existing replicas goes on. Lists are also
  written to `/data/docktrine/upstreams.json` on every change, so a
  gateway restarted while Docktrine is down starts with them.
- **Config history and revert:** the config holds the route and its
  options, not its backends. Reverting a config never brings back an old
  list of replicas (which could point at containers that are gone);
  backends always follow the replica rows. Changes to the lists are in the
  deployment's log and the audit log, not in `lb_config_versions`.
- **What still loads a config:** an environment going from one replica to
  two or back (its route switches between static and dynamic, once), and
  TCP and UDP routes, since caddy-l4 has no upstream sources. Their
  backend changes are loads with cause `replicas:<app>/<env>`; as phase 3
  found, open TCP connections survive them, and UDP sessions restart.
- **Custom routes keep static upstreams** and Caddy's own active and
  passive checks (step 3 renders them): people change them by hand, and
  each change is already a load.
- Safe mode loads system routes only, so it leaves the module unused.

#### Deploys across nodes

- **Pull first, everywhere:** every replica's node pulls (or builds and
  pushes, as today) before any replica changes, so a missing image fails
  the deploy with nothing touched. (Step 5: image apps only. A compose
  stack still pulls on each node as its replica's turn comes; a missing
  image there fails that replica, which rolls the others back.)
- **One replica at a time**: new ones first (step 5), so an existing one
  always has another to drain to and a bad version fails before anything
  that serves is touched, then the existing ones, lowest ordinal last (so
  `server` changes last). For each:
  1. **Drain:** the replica is marked draining in the gateway; new requests
     go elsewhere. Docktrine waits until its in-flight count is zero or
     `drain` (default 10 s) passes. (The module counts in-flight requests
     per address, and every app on a node shares its ingress's address,
     so on a busy node the wait is the whole of `drain`.) Image apps
     drain too (step 5): the on-node switch starts the new container
     first, but under load (about 1,000 requests a second) its Traefik
     still dialed the removed one for a moment, which answered 502 and
     504. The replica comes back once the node's ingress routes only to
     containers that run.
  2. **Deploy on the node**, as today.
  3. **Health gate:** the replica is healthy in Docker, then healthy in the
     gateway's checks, within `health_gate` (default 60 s). Then it's
     undrained and the next one starts.
- **A failed replica stops the deploy:** that replica goes back to the
  previous version (image apps: the old container never stopped; compose:
  the previous spec, then the health gate), and the replicas already done
  are rolled back the same way, one at a time. An environment never ends a
  deploy with two versions. The deployment is `failed` with the replica
  and the reason.
- **Scaling in a deploy:** new replicas start before the existing ones are
  updated, each behind the health gate; extra ones drain and stop last.
- **TCP and UDP replicas** (step 5): generated TCP routes have active
  checks and dial retries but no passive checks, since 30 s out for one
  refused dial adds up to every replica being out during a rolling deploy.
  The next replica waits 6 s for those checks. Nothing can check a UDP
  backend, so one being replaced leaves the route by a config load.
- **Permissions** (step 5): whoever deploys, scales, updates or rolls back
  needs deploy on every node a replica runs on or would, and destroy on
  each to destroy; host access counts only if they have it on all of them.
- **Rollbacks** are rolling deploys of the previous deployment's spec.
- **Routes:** generated routes are written before containers change, as
  today; a replica joins its routes' backends when its health gate passes
  and leaves when it starts draining.
- **Concurrency:** one deploy, scale or replacement per environment at a
  time, as deploys today.

#### Losing a node

(Step 6 built this as the keeper, `internal/deploy/keeper.go`: a pass every
30 seconds, only while some environment is replicated.)

- **Down or asleep:** a node is *lost* when its WireGuard handshake is
  older than 3 minutes (status `stale` or `down`) **and** Docktrine can't
  reach its Docker API on two passes 30 seconds apart. An intermittent node
  with an old handshake is `asleep` (phase 2), never lost. The gateway's
  checks have taken its replicas out of the pool long before either. While
  the gateway's own agent doesn't work (`network-hub`), every node looks
  lost, so none is judged.
- **A node that hangs isn't lost:** WireGuard runs in the kernel, so a
  frozen machine's handshake can stay fresh. Its replicas leave the pool
  and raise alerts, but aren't replaced.
- **Grace period:** a lost node's replicas are replaced after 5 minutes
  (`DOCKTRINE_REPLACE_AFTER`; `off` never): the gateway has already moved
  traffic, so the wait is only about capacity, and it saves a reboot from
  causing churn. `lost_at` on the row counts it, so it survives a restart
  of Docktrine. The environment's `server` moves off the node at once.
- **Replacing:** the scheduler picks a node (pinned replicas too, since
  their pin can't be honoured now), the environment's current deployment
  starts there behind the health gate, and the lost row is marked `lost`.
  One replacement per environment at a time; a failed one retries with
  backoff (1, 2, 4… up to 30 minutes, on another node if there is one) and
  raises `replica-replace-failed`. What it does is in the current
  deployment's log and the audit log.
- **Deploys meanwhile** don't wait for the grace period: a lost node's
  replica gets a substitute, or, with no node for it, the deploy goes on
  short with a warning. A replica left out is `pending`, out of the pool,
  so an old version never serves when its node wakes.
- **When the node returns** (up for 2 minutes, so a flapping node doesn't
  count): if its replicas were replaced, their containers are removed (they
  were never back in the pool). If not, each is brought to the current
  version if it's behind, health-gated, and put back. A pinned replica
  that was replaced elsewhere moves back to its pin: start there, gate,
  then drain and remove the substitute.
- **The same pass repairs what a restart interrupted:** a replica left
  `pending`, `starting` or on another version by a deploy that was cut
  short is brought to the current deployment.
- **One replica is never moved**, since it may keep data on its node.
- **Destroying** an environment is refused while a node of its replicas is
  lost or asleep: its containers would run on with nothing that knows them.
  Removing the node from Docktrine unblocks it.
- **Apps on a rebooted node:** Docker starts them before `wg0` has its
  address, so ones with tcp or udp node ports fail to bind, and Docker never
  retries. The hub, which already started the ingress for this, now starts
  them too (any app's, replicated or not).
- **A TCP route's check is a dial**, which a frozen machine's kernel (and
  Docker's port forwarding) can still answer: a hung app stays in a TCP
  pool. `close_if_unhealthy` doesn't help; an HTTP check does.
- **UDP routes** drop a replica whose node is lost or asleep, or whose
  containers don't run, by a config load. Replicas with no hostname get
  their health from Docker, since the gateway reports only HTTP ones. That
  takes two passes, so up to a minute of datagrams to a dead node are lost.
- **A node that comes back at a new address** (roaming) is the same node:
  its WireGuard address doesn't change, so nothing in the routes does.

#### Surfaces for replicas

- **API:** the environment's `replicas` and `replica_list`; `POST
  /api/apps/:app/:env/scale` (next to `rollback`; step 5) with `replicas` and optional
  `nodes`, and `?dry_run=true` listing where replicas would go and what
  stops; `PUT /api/nodes/:name/labels` (`labels` replaces them, or `set` and
  `remove`; `?dry_run=true`); `/api/routes/test` lists every
  backend with its health in the gateway and, with `connect=true`, dials
  each from Docktrine; `/api/lb/status` lists dynamic routes' lists.
- **CLI:** `docktrine scale ENV N [--app APP] [--nodes n1,n2] [--dry-run]`
  (the app from `docktrine.yaml`, as `rollback`; step 5);
  `docktrine status` shows `3/3` replicas and each replica's node, state
  and health; `docktrine nodes label NODE k=v [k-]`; `routes test` prints a
  row per backend.
- **MCP:** `scale` (with `dry_run`); `get_environment` and `list_apps`
  include replicas; `test_route` includes each backend; `set_route` takes
  the health and policy options. The same permissions.
- **UI:** the environment screen gets a Replicas table (node, state,
  health, version, since) and Scale; the Routes screen shows each backend
  with a health dot and the policy; the Nodes screen shows and edits
  labels.
- **Permissions:** `scale` needs deploy on the environment and on every
  node it would use; labels need admin; custom routes' options need
  `routes.manage`, as today.
- **Alerts:** `replica-down` (warning: a replica unhealthy in the gateway
  for a minute, or its container gone), `replicas-short` (warning when
  fewer than wanted are healthy, critical when none are),
  `replica-replace-failed` (critical). An asleep intermittent node's
  replicas raise nothing.
- **Skill playbooks:** give an app replicas (what's refused and why, then
  `scale --dry-run`), and a replica that's down (`status`, `routes test`,
  the node's network status, then logs).

#### Limits that failover can't hide

- A request in flight on a node that dies is lost, unless it's safe to
  retry (an idempotent method, or a connection that never got through).
- WebSockets and long TCP sessions to a lost replica drop and have to
  reconnect. UDP sessions on a route restart when its backends change.
- Only stateless environments can have replicas on several nodes. An image
  with a `VOLUME` of its own isn't refused (step 7): the manifest doesn't
  say, and `docker inspect` on a node would.
- A container that stops on a node that's up costs a few requests, until
  the checks catch it (see [Health checks](#health-checks-and-retries)).
- The gateway's own machine, added as an SSH node, can't hold a replica: it
  can't join the network it's the hub of. Scaling with `--nodes` moves its
  app to nodes that can, and a deploy or rollback with one replica moves it
  back (step 7: the scheduler asks for the network only with more than one).
- Docktrine down means nothing is replaced, only failed over.
- There is one load balancer instance; switching to another is a
  [future improvement](#future-improvements).

#### Testing replicas

[`lb/bench/failover.sh`](../../lb/bench/failover.sh) (step 7) sets up a
gateway and three nodes as `docker:dind` containers and runs the HTTP part
of this with the failed requests counted; results in
[lb-benchmark.md](../lb-benchmark.md#replicas).

From a client outside the gateway's Docker (the laptop), against a gateway
and three nodes as systemd containers on the WireGuard network:

- an HTTP app with three replicas on three nodes, under steady load
  (`hey` or `oha`), counting failed requests: kill one node (`machinectl
  terminate`), freeze another (`systemctl freeze`), and
  deploy during traffic; no failed GETs, and the replacement after the
  grace period;
- the same with a compose app (drain), and a TCP echo with three replicas
  (a killed node's connections fail once, new ones don't);
- Docktrine stopped while a replica dies: traffic goes on; the gateway
  restarted with Docktrine still down keeps its lists;
- a node that comes back, before and after its replicas were replaced, and
  one with a new public address;
- an intermittent node as extra capacity going to sleep: no alert, no
  replacement.

### MCP server and Claude skill

Every part of this milestone is driven from the [MCP server](../mcp.md) and
the Claude Code skill, not only the UI. An assistant should be able to set
up a route, migrate a hostname off NPM, add a desktop to the network or
scale an app, and explain what went wrong when
something fails.

**New MCP tools**, each behind a permission like the existing ones:

| Area | Read | Change |
| --- | --- | --- |
| Routes | `list_routes`, `get_route`, `lb_status` (instances, config hash, certificates, errors) | `set_route`, `delete_route`, `move_hostname` (NPM ↔ load balancer) |
| NPM import | `preview_npm_import` | `import_from_npm` (creates disabled routes) |
| Network | `list_network` (members, addresses, last handshake, endpoint) | `create_node_invite` (a join command to run on the new machine), `remove_member`, `rotate_keys` |
| Replicas | `get_environment` gains replicas, nodes and health | `scale_environment`, `drain_node` |
| Failover | `list_events` (replicas lost, nodes offline, instances failed over) | none |

**The same rules as today, and a few more:**

- An assistant can do what its key's owner can and nothing more, and every
  call lands in the audit log.
- **A plan before the change.** Tools that change routing (`set_route`,
  `move_hostname`, `import_from_npm`, `scale_environment`, `drain_node`)
  take `dry_run`, which returns exactly what would change: routes added or
  removed, certificates to request, replicas started or stopped. Clients
  can show it before running it for real.
- **Confirmation for what can't be undone easily:** `delete_route`,
  `remove_member` and `rotate_keys` need `confirm` set to the route's name
  or the member's name, as `destroy_environment` does now.
- **Kept out of MCP:** Caddy's admin API, raw WireGuard keys and configs,
  and shells on nodes. They stay in the UI and CLI.

**The skill** (`docktrine skill install`) learns:

- `docktrine.yaml` route options, replica counts and node labels, with
  examples.
- **Playbooks** to follow step by step:
  - *A hostname returns 502 or a certificate error:* check DNS
    (`check_dns`), the route (`get_route`), certificates (`lb_status`),
    replica health (`get_environment`), the node's tunnel (`list_network`),
    and then the logs.
  - *Migrate off NPM:* preview, import, move hostnames in small batches,
    check each one, and roll back a hostname that fails.
  - *Add a machine as a node:* create an invite, run it there, check the
    handshake, and label the machine (for example intermittent, or gpu).
  - *Something failed over:* read `list_events`, explain what happened,
    and suggest a fix (more replicas, another node, a lower limit).
- **When to ask first:** anything that changes public traffic (moving
  hostnames, deleting routes, draining a node with the last replicas),
  or removes a member.

The tools and the skill ship in the same release as the feature they
cover, and the skill's version follows the CLI, so they always match.

## Performance targets

"Fast" needs numbers, both to check the load balancer and to know when Caddy
has hit a limit. Measured on the gateway, against NPM first as a baseline:

| What | Target |
| --- | --- |
| Added latency per request (HTTP/1.1 and HTTP/2, kept-alive) | under 1 ms at p50, under 5 ms at p99 |
| New TLS handshakes per second, one core | at least NPM's |
| Throughput through one instance | the gateway's link, not the CPU |
| Applying a config with 1,000 routes | under 1 second, no dropped connections |
| Applying a config with 10,000 routes | under 5 seconds |
| Memory with 1,000 routes and certificates | under 200 MB |
| Time from deploy to route live | under 2 seconds |

A benchmark (`lb/bench`, using `oha`) runs these against NPM and the
load balancer on the same machine, and its results go in the docs:
[lb-benchmark.md](../lb-benchmark.md). The first run met every target but
two: new TLS handshakes per core (Caddy's default post-quantum key exchange
costs ~20%; X25519 only beats NPM, so it's configuration, and the default
stays) and dropped connections while a config loads (~0.15% of requests on
idle kept-alive connections, which browsers retry). If
Caddy misses a target and we can't fix it with configuration or a module,
that's the trigger for [leaving Caddy](#engine-caddy).

## Testing

- **Unit:** the renderer with golden files, for every route type, option
  and precedence case, plus the validation rules and the backend deny list.
- **Integration:** tests that start the real `docktrine-lb` image, load
  rendered configs over the admin socket, and send requests through it:
  routing, precedence, headers, WebSockets, large streamed uploads, the
  fall-through to a stub NPM, reverts and safe mode.
- **Certificates:** [Pebble](https://github.com/letsencrypt/pebble), Let's
  Encrypt's test server, runs next to the integration tests, so ACME
  issuing and renewal are tested without the internet or rate limits.
- **Failure cases:** an instance that's down during a deploy, a config Caddy
  refuses, an instance restarted with Docktrine down, an expired
  certificate.
- **Load:** the benchmark above, run before each phase ships.
- **Live:** on a real gateway, a test app's hostname first, then the rest,
  one at a time, as the [migration guide](../migrating.md) does.

## Phases

1. **HTTP and HTTPS routes**, generated from apps, plus custom and system
   routes. Certificates, side by side with NPM through SNI fall-through,
   import from NPM, migration per hostname. *(Built.)*
2. **WireGuard network:** the gateway, nodes and Docktrine on one private
   network. Routes and node access over it. *(Built.)*
3. **TCP and UDP routes:** TLS termination and passthrough, published ports
   as routes, and custom rules in `docktrine.yaml`. *(Built.)*
4. **Replicas and failover:** environments on more than one node, health
   checks, weights, sticky sessions, draining during deploys, replacing lost
   replicas, intermittent nodes, and dynamic upstreams fed by Docktrine.
   *(Built.)*

MCP tools and skill updates are part of every phase, not a phase of their
own: each phase's work is done when the assistant can use it too.

## Future improvements

Not part of this milestone, and not scheduled. They were phases 5 and 6 of
the first plan; nothing built so far depends on them.

- **Several load balancer instances:** shared certificate storage, failover
  between gateways, and clones started on demand. Until then the gateway is
  a single point of failure for hostnames: replicas survive losing a node,
  not losing the gateway.
- **Removing Nginx Proxy Manager support:** deleting `internal/npm`, the SNI
  fall-through and the `proxy_hosts` table. It stays for as long as installs
  still route through NPM or are [moving off it](../migrating.md).

## Building phase 1

The order of work, each step mergeable on its own. Progress is tracked in
[load-balancer-progress.md](load-balancer-progress.md).

1. **The image.** A `lb/` directory with the xcaddy build (Caddy, caddy-l4,
   one DNS provider to start with: Cloudflare), a release workflow next to
   the main image (amd64 and arm64), and a smoke test.
2. **Model, validation and renderer.** The tables, `internal/lb` with
   validation, precedence, the backend deny list, `Render()` with golden
   files, and an admin client over the Unix socket.
3. **Instance management.** Deploying `docktrine-lb` on the gateway, the
   reconcile loop, config history, revert and pause, safe mode, the local
   admin socket for the CLI, the
   integration tests with Pebble, and `docktrine lb status`.
4. **Generated and system routes.** Deploys write routes when the router
   setting is `lb`, with the pending behaviour. A `Router` interface with an
   NPM and an LB implementation replaces the direct NPM calls in
   `internal/deploy`. Traefik switches to trusted forwarded headers.
5. **Side by side.** The SNI fall-through to NPM, unknown hostnames, and the
   migration switch per hostname.
6. **Custom routes and import.** Permissions, API, CLI, MCP tools (with
   `dry_run`), the skill's migration and 502 playbooks, then the Routes and
   Migrate screens in the UI.
7. **Certificates and alerts.** Default certificate, DNS-01, staging, the
   alerts table and panel.
8. **Installer and benchmark.** Fresh installs without NPM, firewall rules,
   the benchmark against NPM.
9. **Docs and the migration of a live gateway:** a test app's hostname
   first, then the rest, one at a time: the
   [migration guide](../migrating.md).

## Building phase 2

The [WireGuard network](#wireguard-network-phase-2), in this order, each
step mergeable on its own. Progress is tracked in
[load-balancer-phase-2-progress.md](load-balancer-phase-2-progress.md).

1. **Design and build order.** This section and the one it builds.
2. **Model, addresses and config rendering.** The three tables, address
   allocation and retirement, the reserved addresses, status from
   handshake times, Docktrine's own key (encrypted like secrets), and a
   renderer for each member's config (the agent's `apply` JSON, firewall
   chains included) with golden files. Nothing calls it outside tests.
3. **The agent and the gateway's hub.** The `docktrine-wg` image (`wg/`,
   its release workflow next to `docktrine-lb`, a smoke test), deployed on
   the gateway when the network is turned on, the reconcile loop, the
   gateway's forward rule, the firewall rule for the UDP port (installer
   for fresh installs; the command for upgrades), `network.view` and
   `network.manage`, and `docktrine network status|enable|disable` with
   the API and MCP read tool (`list_network`). Off until turned on.
4. **Docktrine on the network, unprivileged.** wireguard-go with its
   netstack in the binary as member `.2`, the dialer, `net-dial` and the
   ssh wrapper's config, re-resolving the gateway's name. The Docker
   client and SSH use it for nodes on the network; others are untouched.
   The container needs no new capabilities.
5. **Node join over WireGuard.** `POST /api/join/:token/network` and the
   agent in `install-node.sh` (no inbound port), the node's firewall
   chains, `docktrine network join|leave` for existing nodes with the
   checks and undo, host keys at the new address, and removing a node
   removes its peer.
6. **Routes over the network.** A node on the network gets its private
   address as its ingress, trusted for forwarded headers, so generated
   routes reach it without the SSH tunnel. Custom routes to member
   addresses with `network.route`, and the deny list's new rules. Deploy
   an app to a node on the network and reach it through the load balancer.
7. **Roaming and intermittent nodes.** The NAT test with a changing source
   address, the gateway changing address, the intermittent flag and the
   asleep status, and no alerts while such a node is away.
8. **Keys, alerts and the UI.** Rotation (UI, CLI, MCP) with its fallback,
   the Network page and the Nodes column, `network-member` and
   `network-hub` alerts, and the skill's playbooks. Driven with
   Playwright.
9. **Installs, upgrades and moving existing nodes.** Fresh installs can
   turn the network on; an upgrade leaves it off. How to move an
   existing install's nodes over one at a time, rehearsed locally (the
   [migration guide](../migrating.md#4-move-nodes-to-the-private-network)); latency and throughput over
   WireGuard against the SSH tunnel; how-to docs.

## Building phase 3

[TCP and UDP routes](#tcp-and-udp-routes-phase-3), in this order, each step
mergeable on its own. Progress is tracked in
[load-balancer-phase-3-progress.md](load-balancer-phase-3-progress.md).

1. **Design and build order.** This section and the one it builds.
2. **Model, validation and rendering.** Validation for TCP and UDP routes
   (reserved ports, one route per port and protocol, SNI sharing, TLS
   modes and options per kind, backends through the deny list), the 443
   precedence rules next to HTTP routes, `app_ports` in the settings, and
   the `layer4` rendering with golden files (plain, termination,
   Postgres, passthrough, UDP, the 443 wrapper, PROXY protocol, allow and
   deny). An integration test loads the rendered config into the real
   `docktrine-lb` image and checks that an open TCP connection survives a
   load that changes another route (a UDP client is still answered, in a
   new session: see [UDP](#udp)). Nothing creates such a route yet.
3. **Listeners and the firewall.** The agent's `ports` list and optional
   interface, running it on the gateway when a TCP or UDP route exists
   (and the network is off), `DOCKTRINE-LB-INPUT` for iptables and
   ip6tables, firewalld's runtime ports over D-Bus, the listening-ports
   report, leaving taken ports out of the render (and the `address already
   in use` retry), `lb-port-taken` and `lb-firewall`, and the open ports in
   `docktrine lb status`. Tested in a systemd-container gateway with ufw,
   and with firewalld.
4. **Custom TCP and UDP routes.** API, CLI, MCP (with `dry_run`), `routes
   test` for `tcp://` and `udp://`, and the Routes screen. A TCP and a UDP
   echo behind the gateway, on a node over WireGuard and on a plain
   address. Driven with Playwright.
5. **TLS for TCP, and the PROXY protocol.** Termination (automatic and
   uploaded certificates, Postgres's `starttls`, ALPN, `default_sni`),
   passthrough by SNI on 443 and on other ports, certificate checks for TCP
   hostnames, and the PROXY protocol. Postgres behind termination with a
   Pebble certificate, and a TLS service passed through.
6. **Apps' TCP and UDP routes.** `routes:` and `http:` in `docktrine.yaml`,
   node ports bound to the WireGuard address, the node's firewall pushed
   with them, `app_ports`, conflicts failing the deploy, the `publish:`
   warning, manifest docs and `docktrine init`. A compose app with a
   database port and a UDP service, reached from outside.
7. **Installs, docs and moving published ports.** Upgrades change nothing
   until a TCP or UDP route exists. `docs/routes.md`, the manifest docs and
   the skill's playbooks. A benchmark of TCP throughput and connection
   setup through the gateway against a port published directly. How
   to move an existing install's published ports onto the gateway, rehearsed
   locally: [migration guide](../migrating.md#5-move-published-ports-to-the-gateway).
   Numbers in [docs/lb-benchmark.md](../lb-benchmark.md#tcp-routes).

## Building phase 4

[Replicas and failover](#replicas-and-failover-phase-4), in this order,
each step mergeable on its own. Progress is tracked in
[load-balancer-phase-4-progress.md](load-balancer-phase-4-progress.md).

1. **Design and build order.** This section and the one it builds.
2. **Model, migration and manifest.** The `replicas` table, the new
   `environments` and `servers` columns, the migration (checked on a copy
   of a real database's schema), `docktrine.yaml` validation for
   `replicas`, `nodes`, `placement`, `health`, `drain` and the `http:`
   policy keys (with every refusal: volumes, `backup:`, `publish:`, no
   `healthcheck`, `node` with `nodes`), node labels in the API and CLI, and
   the environment's replicas in the API's output. Nothing deploys a
   second replica yet; every existing test passes unchanged.
3. **Health checks, retries and policies.** Rendering for routes with
   several backends, with static upstreams: Caddy's active and passive
   checks, retries, `balance`, weights, `sticky` and `max_requests`, and
   caddy-l4's checks, `try_duration` and policies for TCP and UDP
   (`health_port` for UDP), with golden files; today's golden files don't
   change. Custom routes get them first, through the API, CLI, MCP and the
   Routes screen. An integration test with the real `docktrine-lb` image
   stops one of three backends and checks that no request fails after the
   checks catch it. Driven with Playwright.
4. **Dynamic upstreams.** The `docktrine` Caddy module in `lb/` (upstream
   source, its own health checks, weights by sampling, draining, the admin
   endpoints, the state file), rendering a route with it, the push and the
   reconcile loop's hash check, and health read back into Docktrine. Tested
   against the built image by adding and removing backends under load with
   open WebSockets and TCP connections on other routes (none drop), and by
   stopping Docktrine, then restarting the gateway, while a backend dies.
5. **Replicas across nodes.** The scheduler, deploys to several nodes
   (pull everywhere, one replica at a time, draining, the health gate,
   rolling back on failure), generated HTTP routes through the module and
   TCP and UDP routes with every replica's node port, rollbacks, `docktrine
   scale` (API, CLI, MCP with `dry_run`), and replicas in `status` and on
   the environment screen. A three-replica app on three systemd-container
   nodes, deployed during traffic with no failed idempotent requests.
6. **Lost replicas and intermittent nodes.** Telling a node lost from
   asleep, the grace period and replacement, nodes coming back (removing
   replaced replicas, moving pinned ones back), intermittent nodes as
   extra capacity, the three alerts and the skill's playbook for a replica
   that's down. Tested by killing a node, freezing an intermittent one,
   and a node that comes back with a new address.
7. **Installs, docs and failover drills.** Upgrades change nothing for
   one-replica environments (the migration, then the same rendered
   config). `docs/routes.md`, the manifest docs, `docktrine init` and the
   skill's playbooks. A benchmark of requests per second and failed
   requests through a node failure and a rolling deploy, in
   [docs/lb-benchmark.md](../lb-benchmark.md). How to pick an
   environment that can take replicas and give it a second one, rehearsed
   locally: [migration guide](../migrating.md#6-run-an-app-on-several-nodes).

## Open questions

- **Config loads drop connections that are just being made** (phase 4,
  step 5): under about 1,000 new HTTPS connections a second, each load
  closed 1 to 4 of them mid-handshake, for every route, whatever changed.
  Replica changes avoid loads, but an environment going from one replica
  to two needs one. Look at Caddy's shutdown of the old server.
- **DNS providers:** which do we compile in beyond Cloudflare? Each one
  grows the image a little.
- ~~**Multi-node environments**~~: settled in phase 4, for stateless
  environments ([Replicas and failover](#replicas-and-failover-phase-4)).
- **Docktrine HA:** a second Docktrine that takes over if the first dies,
  so rescheduling keeps working. This needs the database replicated (or on
  milestone 2's managed databases).
- ~~**Scheduling**~~: settled in phase 4 ([Scheduling](#scheduling)).
  Still open: resource requests (`cpus`, `memory`) and spreading across a
  label (zones) rather than nodes.
- **WebSockets across config loads:** every load closes them on every HTTP
  route (no `stream_close_delay`). Phase 4 keeps replica changes off loads;
  setting a delay for everyone changes every rendered route.
- **Events for assistants:** MCP clients can't receive pushes yet, so
  `list_events` is polled. Should Docktrine also send events to a webhook
  that starts an assistant (for example, a scheduled Claude task)?
- **Failover of the public IP** on hosts without floating IPs (a
  [future improvement](#future-improvements)): DNS with health checks, or VRRP where the provider allows it?
