# Load balancer

**Status:** built · **Engine:** Caddy, with Docktrine's own modules ·
**Replaces:** Nginx Proxy Manager on the gateway

A load balancer built into Docktrine that routes HTTP, TCP and UDP traffic
by rules. It already knows every app, environment, node and hostname, so it
creates, changes and removes routes as apps deploy. A WireGuard network
managed by Docktrine connects the gateway, the nodes and Docktrine itself,
so nodes can sit anywhere, even behind NAT.

How to use it: [Routes and the load balancer](../routes.md),
[The private network](../network.md), [Replicas](../manifest.md#replicas).
This page keeps the reasons behind it and the decisions that shaped it.

## Why

- **One less dependency.** Before it, the gateway ran Nginx Proxy Manager, and
  Docktrine drove it through its API (`internal/npm`). NPM only does HTTP
  well, keeps its state in its own database, and could drift from what
  Docktrine thinks is deployed.
- **More than HTTP.** Databases (milestone 3), game servers, MQTT, SMTP,
  DNS and anything else on raw TCP or UDP can't go through NPM's proxy
  hosts. Apps published ports on nodes instead, with no failover.
- **Nodes anywhere.** Each node needed an SSH tunnel or a reachable
  address for its ingress port. A private network removes that.
- **Redundancy.** One environment ran on one node. A real load balancer is the base for
  running environments on several nodes and several gateways.
- **Groundwork.** Managed databases need stable endpoints that follow the
  primary on failover. Blob storage needs one entry point in front of many
  nodes. Both want a private network between nodes.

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
  which also lets the load balancer sit in front of NPM during a migration,
  passing hostnames it has no route for through by SNI.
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
- Backend changes that happen often (deploys, draining, health) come from a
  dynamic upstream source, so they don't need a full reload.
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

How it's built: a `Router` interface in `internal/deploy`, with an
NPM implementation (proxy hosts, written after the deploy, failures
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
  only admins have by default. It is granted everywhere: a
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
forwards plain HTTP to the node's ingress, as NPM did. On the WireGuard
network, that hop is encrypted by the tunnel. TCP routes can choose
between termination and passthrough ([TLS](../routes.md#tcp-and-udp-routes)).

## Future improvements

Not part of this milestone, and not scheduled. Nothing built depends on them.

- **Several load balancer instances:** shared certificate storage, failover
  between gateways, and clones started on demand. Until then the gateway is
  a single point of failure for hostnames: replicas survive losing a node,
  not losing the gateway.
- **Removing Nginx Proxy Manager support:** deleting `internal/npm`, the SNI
  fall-through and the `proxy_hosts` table. It stays for as long as installs
  still route through NPM or are [moving off it](../migrating.md).
