# Routes and the load balancer

Docktrine's load balancer (Caddy, on the gateway) sends each hostname to
where it belongs. It replaces Nginx Proxy Manager one hostname at a time.
Moving an existing install over: [migrating.md](migrating.md). The design is
in [roadmap/load-balancer.md](roadmap/load-balancer.md).

## The Routes page

The load balancer's state is a line at the top: live, paused, reverted or
safe mode, and whether it runs what the routes say. It grows, with
**Resume**, only when something is wrong. Below it are four tabs, each with
its own address:

- **Routes** (`#/routes`): test a URL, then every route, problems first
  (backends down, a port that won't open, a missing or expiring
  certificate, many 5xx errors). Search names, hostnames, backends and
  ports, filter by source, kind and state; the search, filters and page are
  in the address, so Back and shared links keep them. Each row has its
  health, the last day's traffic as a sparkline, its balancing and its
  certificate.
- **Certificates** (`#/routes/certificates`): what each hostname is served,
  missing and soonest to expire first, and uploaded certificates.
- **History** (`#/routes/history`): the configs loaded, 20 to a page.
- **Settings** (`#/routes/settings`): the certificate authority, the DNS
  provider and the ports apps may take.

A route opens its own view (`#/routes/<id>`): where it listens, its
backends and their health, traffic over 1 hour to 30 days, TLS, its
settings, and **Load balancing**. There, an app's route has its replicas
(scaled as `docktrine scale` does) and its balancing (as
`docktrine routes balance` does, below); a custom route has its backends'
weights, [backups](#backup-backends), policy, sticky sessions, health check
and retries. Both are
checked with a dry run before they're saved.

People with `routes.view` see all of it and change nothing. Those without
see their apps' routes only, without the tabs. Anyone can change an app's
balancing where they may deploy.

### Where requests go

A diagram on top of the list draws the gateway, the routes and the nodes
behind them. It follows the search and the filters. Only 8 routes get a box
of their own (6 on a phone): broken ones first, then the busiest; the rest
share one. Point at a route or a node to see its path, click a route to open
it, or a node to see what it serves. It can be folded away, and stays so in
that browser.

A route's own page draws its path from the visitor to each backend, by node:

- **Thickness** is the share of the traffic, **moving dots** are measured
  traffic. With none, or when it isn't measured, they stand still; with your
  system's "reduce motion" they never move.
- **Dashed** gets nothing new now: failing, lost, asleep, draining, or
  standing by with `balance: first`. The icon and the word say which.
- Shares cover the last 5 minutes, among the backends that take traffic now.
  One that stops getting traffic drops to 0% at the next reading; one that
  comes back climbs to its full share over 5 minutes.

## Kinds of route

- **App routes** (`generated`) come from deploys: an environment's
  `hostnames:`. Change them in `docktrine.yaml`; they can't be edited here.
- **Docktrine's own** (`system`): its UI and API, and the registry. Always
  matched first, and can't be changed or deleted.
- **Custom routes**, for anything that isn't a Docktrine app: a NAS, Home
  Assistant, another server.
- **Imported routes** come from NPM. They act like custom routes and start
  switched off, until their hostnames are moved.

Changing custom and imported routes, the migration and the load balancer's
settings need the `routes.manage` permission, which only admins have. It's
granted everywhere (not per hostname yet). Seeing every route, the
certificates, the settings and the history takes `routes.view`, which comes
with it. Everyone sees the app routes of the environments they can see.

Some backends are always refused, whoever asks: Docker's ports and sockets,
the load balancer's admin socket, Docktrine's own port, the gateway's SSH
port, and link-local and cloud metadata addresses. With the WireGuard network
on, so are Docktrine's address on it (any port), the gateway's address there
like its other addresses, and each node's SSH port at its private address.

A backend on the WireGuard network (a node's private address, say) also
needs the `network.route` permission, which only admins have: those
machines aren't public. So does
[every other way](access.md#routing-to-the-private-network) to such a route. App routes reach a node on the network at its
private address without it.

## Custom routes

On the **Routes** page, **Add a route**: hostnames (a wildcard such as
`*.lab.example.com` catches names no other route has), backends as
`host:port`, and optionally path prefixes, a login (basic auth), the
addresses allowed in, WebSockets and HSTS. **Check** shows what would
change and which certificates Caddy will request, before anything does.

From the CLI:

```sh
docktrine routes add --host nas.example.com --backend 192.168.1.20:5000
docktrine routes add --file route.json --dry-run
docktrine routes test https://nas.example.com/photos
docktrine routes rm nas.example.com
```

`--file` takes the route as JSON, with every option (`options.redirect`,
`options.request_headers`, `match.methods`, `priority`, ...). Basic auth
users take a `password`, which is hashed when it's saved and never shown
again; leave it out to keep the old one.

**Test a URL** (`docktrine routes test`, MCP `test_route`) says which route
a URL hits and why: system routes first, then an exact hostname before a
wildcard, a longer path prefix, more method and header rules, and then
`priority`.

### Several backends: health checks and balancing

A route with several backends balances them round robin (weighted, with
`host:port=3` in the CLI and the form). On its own that has no checks: a
backend that's down still gets its share. Ask for any of these, in the
form's **Health checks and balancing**, the CLI or `options` in JSON, and
the route also gets **passive checks** (a backend whose connections fail 3
times in 30 s, once for TCP, is left out for 30 s) and **retries** (a
connection that never got through, and GET, HEAD and OPTIONS requests, are
tried on another backend for up to 5 s):

| Option | HTTP | TCP | UDP |
| --- | --- | --- | --- |
| `health` | `{path, interval, timeout, fall, rise, status}`: GET `path` on each backend every 2 s; 2 failures take it out, 2 successes bring it back; a 2xx is healthy unless `status` says otherwise | `{port, interval, timeout, fall, rise}`: dial each backend, or `port` on it | refused: sending a datagram always succeeds |
| `balance` | `round_robin` (default), `least_conn`, `random_two`, `first` (the first healthy backend takes everything: failover) | the same | the same |
| `sticky` | `cookie` (`dt_sticky`), `client_ip` | `client_ip` | `client_ip` |
| `retries` | `{methods, duration}` | `{duration}` | refused |
| `max_requests` | requests in flight per backend | - | - |
| `close_if_unhealthy` | - | with `health`: close open connections to a backend that fails its checks | - |

Weights only work with `round_robin`, and not with `sticky: client_ip`.
A backend that comes back is used again once it passes its checks and its
failed requests are 30 s old.

```sh
docktrine routes add --host app.example.com --backend 192.168.1.20:80=3 --backend 192.168.1.21:80 --health /healthz --sticky cookie
docktrine routes add --tcp 6379 --to 192.168.1.20:6379 --to 192.168.1.21:6379 --health tcp --balance first
```

Give a custom route's backends an address the gateway can reach on that
port, such as a node's own address. A node's address on the
[private network](network.md) (`10.88.0.x`) only lets in its ingress and
SSH, so a container's published port there doesn't answer; an app's port
goes through its `routes:` instead ([below](#moving-a-published-port-to-the-gateway)).

#### Backup backends

`"backup": true` on a backend of a custom HTTP or TCP route keeps it for when
every main backend (the ones without it) is down. The main ones share the
traffic as usual:

```json
{
  "hostnames": ["app.example.com"],
  "backends": [
    {"address": "192.168.1.16:80"},
    {"address": "192.168.1.17:80"},
    {"address": "192.168.1.20:80", "backup": true}
  ],
  "options": {"health": {"path": "/healthz"}}
}
```

Send it to `POST /api/routes` (`PUT /api/routes/<id>` to replace a route), with
`?dry_run=true` to only see the plan, or save it as a file for
`docktrine routes add --file`. Or with flags, `--backup` being repeatable:

```sh
docktrine routes add --host app.example.com --backend 192.168.1.16:80 --backend 192.168.1.17:80 --backup 192.168.1.20:80 --health /healthz
```

On the Routes page, **Backup backends** in a route's form takes them, and
**Load balancing** in its view has a box to tick on each backend; both say
which choices don't go together before you save. The view draws backups in
dashed boxes of their own, and says when the route is running on them.

`docktrine routes` and `docktrine routes status` mark them `(backup)`, and the
status says when the route is running on them, as does the
[dashboard](dashboard.md).

- **Down, not busy.** Main backends that are only at `max_requests` still count
  as up: visitors get the same answer as without backups.
- **Back by itself.** New requests return to a main backend once it's healthy
  again. Open connections stay where they are.
- **Fast with `health`.** With checks every 2 s, the backup answered 0.3 s
  after the last main backend was killed, and a main one took over again 2 to
  3 s after it started ([measured](lb-benchmark.md#backups)).
- **Set `health`.** A backup turns on passive checks and retries like the
  options above, but without `health` it only takes over once requests to the
  main backends have failed; the answer to a save says so.
- **Refused:** a route with only backups, and backups with `balance: first`
  (already failover, in the order of the list), `sticky`, weights or UDP.
- **Backups are backends:** the same addresses are refused, and one on the
  WireGuard network needs `network.route`.
- **Older clients drop it.** `PUT` replaces the whole route, so a client that
  doesn't know `backup` (an older `docktrine`, a script) sends the route back
  without it, and the backup becomes a main backend.
- **Older load balancer images can't use backups.** Until the image is updated
  to Docktrine's version, the route runs on its main backends only. The answer
  to a save says so, and so does `backups_unused` in `GET /api/routes/state`.

## Health and traffic

`docktrine routes status [id|name]` shows every enabled route's backends and
its traffic over the last 5 minutes. `GET /api/routes/state` (MCP
`routes_state`) is the same as JSON, light enough to poll every few seconds.
You see the routes you can see in the list.

Each backend has a `state`:

| State | Means |
| --- | --- |
| `healthy` | It passes its checks: a replica's, or the route's `health` |
| `unhealthy` | It fails them. Without `health`, requests to it just failed (passive checks) |
| `draining` | A replica about to stop: no new requests, the ones in flight finish |
| `not_checked` | Nothing checks it, so nobody knows: routes without `health`, an app with one replica, and all UDP routes |
| `unknown` | The load balancer can't be asked, or hasn't loaded or checked it yet |

Next to it: `takes_traffic` (whether new requests go there now; with
`balance: first`, only the first healthy one), `in_flight` (to its address,
from every route that has it), the requests it answered, its node and its
replica. A replica the load balancer sends nothing to (starting, lost) is
listed without an `address`.

A [backup](#backup-backends) has `backup: true`, and takes traffic only while
every main backend is down. The route's `on_backups` is `true` while its backups
take the traffic, `false` when they don't or it has none, and `null` when that
isn't known. A TCP route with backups but no `health` is never known: the load
balancer doesn't say which backends it left out after failed connections, so
`takes_traffic` is `null` too. After an outage, a TCP route may keep using its
backups for up to 30 s after its main backends show as `healthy`.

`traffic` has the route's `requests`, `errors_4xx`, `errors_5xx`, `p50_ms` and
`p95_ms`, over `seconds` (300, less just after Docktrine started). Latency is
the time to the first byte, so long downloads and WebSockets don't count as
slow. It's estimated from buckets, the way Prometheus does it. **What isn't
measured is `null`, never 0**, and `why` says why:

- **TCP and UDP routes** only have `connections` (for UDP, sessions). Errors
  and latency aren't measured. `in_flight` starts again at 0 when a config
  loads, and nothing is measured when two TCP or UDP routes share a backend.
- **Hostnames with no route** aren't counted, nor is what passes through to
  NPM during the migration.

`GET /api/routes/<id>/traffic?hours=24` (MCP `route_traffic`) is one route's
history, kept for 30 days: a point every 5 minutes up to a day back, every
hour up to a week, else every 4 hours, and a `total`. A time when the load
balancer wasn't measured (Docktrine was down, say) has no point; a quiet time
has zeros. Restarting the load balancer loses at most the last 10 seconds,
restarting Docktrine about a minute.

`GET /api/routes/traffic` is every route's last 24 hours at once, for the
list's sparklines: `counts` (requests, or connections for TCP and UDP) and
`errors_5xx` per hour, oldest first, `null` for an hour nobody measured.
Routes with no traffic at all are left out.

## TCP and UDP routes

A TCP or UDP route puts a port of the gateway in front of a backend, for
databases, game servers, DNS, Git over SSH or anything else that isn't
HTTP. Apps ask for theirs in `docktrine.yaml`
([TCP and UDP routes](manifest.md#tcp-and-udp-routes)); custom ones are
made here. On the **Routes** page, **Add a route** and pick TCP or UDP and
the gateway port; or from the CLI:

```sh
docktrine routes add --tcp 7000 --to 192.168.1.20:7000
docktrine routes add --tcp 5432 --to 192.168.1.20:5432 --tls auto --host db.example.com --postgres --allow 198.51.100.7/32
docktrine routes add --tcp 443 --to 192.168.1.21:443 --tls passthrough --host git.example.com
docktrine routes add --udp 27015 --to 192.168.1.20:27015 --idle-timeout 2m
docktrine routes disable tcp-7000          # the port closes; enable opens it again
docktrine routes test tcp://db.example.com:5432 --connect
docktrine lb status                        # the open ports, and the gateway's firewall
```

**Ports.** One route per port and protocol (`tcp/53` and `udp/53` are
two). A disabled route keeps its port. Refused: TCP 22 (the gateway's SSH),
80, 3000 (Docktrine), 2375 and 2376 (Docker), NPM's ports while it's behind
the load balancer, and UDP 443 (HTTP/3) and the WireGuard port. TCP 443 is
only for routes chosen by SNI (TLS below), next to the HTTP routes.

**The gateway's firewall.** Docktrine opens a route's port in the gateway's
own firewall when the route is loaded, and closes it when the route goes:
in its own iptables chain (`DOCKTRINE-LB-INPUT`, with ufw or no firewall),
or as a runtime port in firewalld (never a permanent one). Rules Docktrine
didn't add are left alone, and a rule removed by hand is back within 30
seconds. It's done by the `docktrine-wg` agent, which runs on the gateway
whenever a TCP or UDP route exists, even with the private network off.
**A cloud provider's firewall** in front of the gateway (security groups,
Hetzner's firewall) is yours to open.

**A port something else holds** (another container publishing it, a
service on the gateway) isn't taken from it: the route is left out of the
load balancer's config, with a **Port taken** state and an `lb-port-taken`
alert, and every other route keeps working. Once the port is free, the next
check (within a minute) loads it. Moving a port to the gateway is in
[Moving a published port to the gateway](#moving-a-published-port-to-the-gateway).

**TLS** (TCP only):

- `none` (the default): bytes go through as they are.
- `auto` or `certificate:<id>`: the load balancer ends TLS with a
  certificate for the route's hostnames (Caddy gets it over HTTP-01 on 80,
  so the hostname must point at the gateway) and sends plain TCP on. For
  Postgres add `--postgres` (`starttls: postgres`): clients ask for TLS in
  plain text first. A client connecting by IP sends no hostname and gets
  the route's first hostname's certificate. These certificates are checked
  and alerted on like HTTP ones. One Postgres route per port.
- `passthrough`: the backend ends TLS with its own certificate; the load
  balancer only reads the hostname the client asks for (SNI). Docktrine
  doesn't check or alert on those certificates (they aren't its own);
  `routes test --connect` shows what a client gets.

TCP routes with TLS can share a port when their hostnames differ (an exact
hostname wins over a wildcard). On 443, HTTP routes and TCP routes share
the port by hostname, and a hostname no route has goes to NPM (during the
migration) or the 404 page. A TCP wildcard can't cover an HTTP route's
hostname.

**Visitors' addresses.** The backend sees the gateway's address. For
backends that understand it, `--proxy-protocol v1` (TCP) or `v2` sends the
visitor's address first. Off by default: a backend that doesn't expect it
breaks.

**UDP** has no connections: a client's packets are a session, kept until
it's quiet for the idle timeout (60 seconds by default). **Sessions restart
whenever the load balancer loads a new config** (any route change): the
next packet starts a new session from a new gateway port. Clients are still
answered; protocols that tie a session to the server's port (some games,
WireGuard behind it) reconnect.

**Testing.** `routes test tcp://host:port` (or `udp://:port`, MCP
`test_route`) says which route a port hits and why. With `--connect` it
also dials each backend from Docktrine and, with TLS, does the handshake
through the gateway, showing the certificate a client gets. It can't prove
the firewall (it doesn't come from outside): try from another machine,
`nc -vz gateway 7000` or `nc -vzu gateway 27015`.

**Upgrading** changes nothing until the first TCP or UDP route exists: no
port opens, no firewall rule is added, and the `docktrine-wg` agent doesn't
start (unless the private network is on). Deleting the last route closes
its port and stops the agent again.

### Moving a published port to the gateway

A port published on a node (`publish: ["5432:5432"]`, `ports:` in
compose, `docker run -p`) can move to the gateway, so it stops being public
on the node and the gateway's firewall, allow lists and TLS apply.

**An app on a node on the [private network](network.md):**

1. An admin allows the port for apps: `docktrine routes app-ports 5432`.
2. In `docktrine.yaml`, add a `routes:` entry for the port and drop the
   port from `publish:` (or the compose file's `ports:`), then deploy. The
   gateway's port is free, so it answers once the deploy is done.
3. Point clients at the gateway (its address, or a hostname on it).

**A port published on the gateway's own machine** (a container started by
hand, or an app on the gateway added to Docktrine as an SSH node, which
`routes:` can't use: it isn't on the private network): publish it on
`127.0.0.1` at another port, and give it a custom route. In this order, so
clients see about a second without it:

```sh
docktrine routes add --tcp 5432 --to 127.0.0.1:15432 --name db --disabled
# republish: -p 127.0.0.1:15432:5432 instead of -p 5432:5432
docker rm -f db && docker run -d --name db -p 127.0.0.1:15432:5432 ...
docktrine routes enable db                  # loads it at once
```

A route enabled while the old container still holds the port shows **Port
taken**, and loads at the next check once the port is free: up to a
minute without it.

Either way, check from outside: `nc -vz gateway 5432` (or the client), and
`docktrine lb status` lists the port open.

A container bound to the node's private address (every app route's port)
fails to start if Docker starts it before the private network is up at
boot, and Docker doesn't try again. Docktrine starts an app's container
itself once the node is back on the network; until then the gateway's port
is open but nothing answers.

## Moving off NPM

On the gateway, `install.sh --migrate-npm` does all of it: see [From NPM,
with the installer](migrating.md#from-npm-with-the-installer). The **Migrate
from NPM** screen (from the Routes page) walks through it by hand:

1. **Put NPM behind the load balancer.** Move NPM's ports to 8080 and 8443
   on the gateway, then give those addresses. The load balancer takes 80
   and 443, and passes every hostname it has no route for to NPM, still
   encrypted, so nothing changes yet.
2. **Import NPM's proxy hosts.** The ones that aren't Docktrine apps become
   imported routes, switched off. Hosts with advanced nginx configuration,
   custom locations, access lists, HTTPS upstreams or a container name as
   the destination (which the load balancer, on the host's network, can't
   resolve) can't be translated: they stay on NPM until someone makes a
   route for them by hand.
   Certificates aren't copied; Caddy gets new ones as hostnames move.
3. **Move hostnames, a few at a time.** Moving one gives it a route on the
   load balancer from the next connection. An app's hostname moves through
   its environment's route; an imported route moves with all its
   hostnames. **Back to NPM** undoes it at once.
4. **Send new deploys to the load balancer** once the apps work there.

The same from the CLI: `docktrine routes import [--apply]` and
`docktrine routes move <hostname> lb|npm [--dry-run]`.

## Certificates

Caddy gets a certificate for each hostname with a route, from Let's
Encrypt (ZeroSSL as the fallback). The **Certificates** tab of the
Routes page (or `docktrine routes certs`) shows what each hostname is
served; its **Settings** tab holds the settings:

- **Staging:** set the certificate authority to Let's Encrypt staging
  while you try things out; its certificates aren't trusted, but mistakes
  don't use up the real rate limits.
- **Uploaded certificates:** upload a certificate and its key (the key is
  stored encrypted and never shown again), then pin a route to it (TLS
  `certificate:<id>`) or make it the **default certificate**: every
  hostname it covers uses it instead of getting one of its own, and so do
  connections without SNI when `nosni_default` is `default`.
- **DNS-01:** with a DNS provider (Cloudflare: an API token with Zone.DNS
  edit; it's write-only and stored encrypted), wildcard routes get their
  certificates, and the wildcards you list are got even without a route
  and become the default certificate when none is uploaded.

Hostnames are checked every 10 minutes. You get an alert when a
certificate is close to expiry: 14 days for an uploaded one, and for one
Caddy got, when it should have renewed long ago (14 days, or a sixth of
its life for short-lived ones). A hostname that still has no certificate
10 minutes after its route was written raises one too. Alerts are on the
dashboard, in `docktrine alerts` and MCP's `list_alerts`, and resolve by
themselves.

## History, revert and resume

The last 100 configs loaded into the load balancer are kept. The Routes
page's **History** tab lists them with what caused each one; **Changes** shows the difference from the
one before, and **Revert** loads an older one and pins the load balancer
to it, so route changes wait until you **Resume**.

## When the load balancer locks you out

Docktrine's UI is a route on the load balancer too. From a root shell on the
gateway, without logging in:

```sh
docktrine lb status
docktrine lb history
docktrine lb revert <version>
docktrine lb safe-mode      # only Docktrine's own routes
docktrine lb resume
```

Or `ssh -L 3000:127.0.0.1:3000 gateway` and open `http://localhost:3000`.

## Apps with replicas

An app's route gets several backends when its environment has
[`replicas:`](manifest.md#replicas), one per node. Docktrine keeps the list:
you don't edit it here.

```sh
docktrine scale prod 2 --dry-run    # where they'd go, or why it can't
docktrine scale prod 2
docktrine status                    # 2/2, and each replica's node and health
```

Add `replicas: 2` to `docktrine.yaml` too, or the next deploy goes back to
one. `docktrine scale prod 1` is the way back, and leaves the route as it
was before.

A new replica takes traffic once it's healthy, and one that stops is drained
first. The gateway checks each replica's `healthcheck` path every 2 seconds
and leaves one out after 2 failures. Until then:

- **A node that's gone**: new connections to it fail and go to another
  replica. A request it had already taken waits, then is tried again only
  if it's a GET, HEAD or OPTIONS.
- **A container that stops while its node is up** costs a few requests over
  those seconds: the node's own ingress answers them with 502 or 504, and
  an answer isn't tried again elsewhere.

Going from one replica to two (or back) loads the load balancer's config
once; after that, replicas come and go without a load. TCP and UDP
routes' do load it.

Upgrading changes nothing for an environment with one replica: the same
container on the same node, and the same config in the load balancer.
Requests through a rolling deploy and a node failure are
[measured here](lb-benchmark.md#replicas).

### Changing an app's balancing without a deploy

An app's balancing comes from `docktrine.yaml` (`http.balance`,
`http.sticky`, `http.max_requests`, `http.retries`, `health`, `drain`). It
can also be changed on the spot, checked as a deploy would check it:

```sh
docktrine routes balance shop/prod                       # what applies, and what the file says
docktrine routes balance shop/prod --sticky cookie --max-requests 100 --dry-run
docktrine routes balance shop/prod --sticky cookie --max-requests 100
docktrine routes balance shop/prod --reset sticky        # back to the file's (or --reset all)
```

The change loads at once and is kept through rollbacks, `docktrine scale`,
replaced replicas and restarts, **until the next deploy**, which goes back
to `docktrine.yaml`. Each answer prints the part of `docktrine.yaml` that
keeps it. Replicas and nodes change with `docktrine scale`, and the health
check's path with `healthcheck:` and a deploy. An environment with one
replica keeps the settings for when it has more; its route balances
nothing until then. `drain` applies the next time a replica stops.

It needs the deploy permission on the environment, not `routes.manage`, and
is audited (`route.balancing`) with the route before and after.

`GET /api/routes/<id>/balancing` (an app's route) answers `settings` (what
applies, defaults filled in), `file` (what the deployed `docktrine.yaml`
says), `changed` and `keys` (what differs) and `yaml`.
`PATCH /api/routes/<id>/balancing?dry_run=true` takes the settings to
change, like `{"sticky": "cookie", "health": {"interval": "5s"}}`: keys left
out stay, and `null` puts back the file's value. It answers the same, with
`action` (`update` or `none`), the route `before` and after (`route`),
`loaded` and `notes`. MCP: `set_route_balancing`.

## When a node goes away

An environment with `replicas:` above 1 keeps serving when a node dies: the
gateway's checks take its replica out in seconds. Docktrine then restores
the capacity:

- **Lost** is no WireGuard handshake for 3 minutes *and* no answer from the
  node's Docker. After 5 more minutes (`DOCKTRINE_REPLACE_AFTER`) another
  node that the last deployer could use takes the replica, pinned or not. A
  replacement that fails is tried again after 1, 2, 4… up to 30 minutes.
- **Back** is up for 2 minutes. If the replica was replaced, what's left of
  it is removed, and a pinned one moves back to its node. If not, it's
  brought to the current version if it missed a deploy.
- **Deploys don't wait for a lost node:** its replica gets a substitute, or
  the deploy goes on one short when no node can take it.
- **An environment with one replica never moves by itself.** It may keep
  data on its node.
- A node that hangs (its handshake is fine but nothing on it answers) isn't
  lost: you get the alerts, and restart or remove it yourself.

`placement.intermittent: extra` in `docktrine.yaml` adds a replica on every
[intermittent](network.md) node on top of `replicas:`, with a quarter of the
others' traffic while it's awake. It falling asleep alerts nobody and
replaces nothing. Intermittent nodes never hold one of the `replicas:`.

Alerts: `replica-down` (failing its checks for a minute, or its node is
lost), `replicas-short` (fewer healthy than wanted; critical with none) and
`replica-replace-failed`. Expect one 1 to 3 minutes after the fact.

## Playbooks for assistants

An assistant with the [MCP server](mcp.md) follows these. Tools that change
routing take `dry_run`: run it first and show the plan. Ask before anything
that changes public traffic: moving hostnames, changing or deleting routes,
reverting.

### A custom route that should survive a backend going down

1. `list_routes`: the route needs at least two backends (`set_route` adds
   them).
2. Find a health path: the backend's own (`/healthz`, `/health`, `/up`),
   or `/` when it answers 200 there. `test_route` against the hostname
   shows what it answers today.
3. `set_route` with `dry_run`, the route as it is plus
   `options.health.path`. For a spare that only serves in an outage, add
   `backup: true` to that backend; with one backend at a time, in order,
   `balance: first`. Keep the `backup` of the backends that have it. Show
   the plan, ask, then run it.
4. `lb_status` to see the config loaded. A request in flight on a backend
   that dies can still fail unless it's a GET, HEAD or OPTIONS.

### Give an app replicas on several nodes

1. `get_environment`: replicas need an environment that keeps no data (no
   volumes, no `backup:`, no `publish:`) and, with hostnames, a
   `healthcheck` path the app answers 200 on. Say why when it doesn't
   qualify: each replica would write its own copy of its data. Ask about
   what Docktrine can't see: files written inside the container, sessions
   in memory, scheduled jobs (every replica would run them).
2. `list_nodes`: replicas go one per node, on nodes on the WireGuard
   network and up; `placement.labels` (set with `label_node`) narrows
   them.
3. `scale` with `dry_run` and the count: show where each replica would go
   and which stop. Ask, then run it and follow the deployment: replicas
   are replaced one at a time, and a failed one rolls them all back.
4. `get_environment`: every replica `running` and `healthy`. The way back
   is `scale` to 1.
5. Tell the user to add `replicas:` to `docktrine.yaml`, or the next
   deploy goes back to what it says.

### A replica is down

1. `list_alerts`: `replica-down` names the replica and why,
   `replicas-short` whether the app still serves, `replica-replace-failed`
   what stopped a replacement.
2. `get_environment`: in `replica_list`, `lost_at` means its node is lost,
   and Docktrine replaces it by itself after 5 minutes; `state: lost` means
   it has. `node_status: asleep` on an `extra` one is normal: leave it.
3. Node lost: `list_network` for its last handshake and endpoint. Is the
   machine on? Once it's back for 2 minutes Docktrine tidies up by itself;
   don't redeploy to force it.
4. Node up but the replica unhealthy: `get_logs`, then `list_containers` on
   that node. Docktrine doesn't replace a replica whose node is up, so fix
   the app (`rollback` if it came with a deploy) or the node.
5. `replicas-short` with no node to take one: it lists why each was left
   out. Offer another node, `label_node`, or `scale` down with `dry_run`.

### A hostname returns 502 or a certificate error

1. `check_dns` the hostname: does it point at the gateway?
2. `test_route` its URL: which route does it hit? None means it falls
   through to NPM (during the migration) or gets the 404 page.
3. `get_route` that route: are the backends and TLS right? Is it on?
4. `lb_status`: is the load balancer live and running what the routes say?
   A refused config shows its error here; `lb_history` shows when it
   started.
5. For an app route, `get_environment`: are its containers running and
   healthy? Then `get_logs`.
6. A certificate error: `list_certificates` with `check` says what the
   hostname is served (issuer, expiry, or none yet) and `list_alerts`
   whether it's been failing. On a hostname that just moved, Caddy may
   still be getting its certificate (seconds), or DNS doesn't reach the
   gateway, so the ACME challenge fails.

### Expose a database

1. Ask what may connect: an app on another network, the user's own
   address, everyone? Prefer an `allow` list; a database open to the whole
   internet is rarely what's wanted.
2. `lb_status`: is the load balancer live? Without it there are no TCP
   routes.
3. For an app (the database is in its `docktrine.yaml`): the port must be
   in the app ports (an admin: `docktrine routes app-ports 5432`), and its
   node on the private network (`list_nodes`, `network status`). Add a
   `routes:` entry with `tls: auto`, a hostname pointing at the gateway,
   `options: { starttls: postgres, allow: [...] }` (for Postgres), and
   deploy. Drop the port from `publish:` once clients use the gateway.
4. For anything else, `set_route` with `kind: tcp`, `listen_port`, `tls:
   auto`, the hostname, `options.starttls: postgres` and `allow_ips`, with
   `dry_run` first: show the ports it opens and the certificate it gets.
5. `test_route` `tcp://<hostname>:5432` with `connect`: the backend
   answers, and the handshake shows the load balancer's certificate for
   the hostname. A missing certificate right after: `check_dns` the
   hostname (HTTP-01 needs it at the gateway).
6. Give the user the client side: `psql "host=<hostname> port=5432
   sslmode=verify-full sslrootcert=system user=…"`, and say a cloud
   provider's firewall must let the port in.

### A port that won't open

A client can't connect to a TCP or UDP route's port.

1. `test_route` `tcp://<gateway>:<port>` (or `udp://:<port>`): does a route
   have the port, and is it on? Then `connect`: does the backend answer
   from Docktrine?
2. `lb_status`, its ports: the port's firewall state and whether something
   else holds it.
   - **Port taken:** another program or a container publishing it on the
     gateway. `list_alerts` (`lb-port-taken`) names the port; the user
     stops the other one (or picks another port). The route loads within
     a minute of the port coming free.
   - **Firewall failed:** the gateway's agent couldn't add the rule
     (`lb-firewall`, critical). `get_logs` isn't for this: the user runs
     `docker logs docktrine-wg` on the gateway.
   - **Open** and still nothing: the cloud provider's firewall in front of
     the gateway, which Docktrine can't see. Ask the user to open the port
     there (TCP or UDP).
3. For an app's route on another node, the backend is the node's private
   address: `node_health` for the node, and whether its container is
   running (`get_environment`). After a node reboot Docktrine starts it
   once the node is back on the private network.
4. TLS: a client by IP needs the route's certificate to match what it
   checks; passthrough needs the client to send the hostname (SNI).

### Migrate off NPM

1. `lb_status`: is NPM behind the load balancer (`npm` is set)? If not, the
   user does step 1 of the Migrate screen first.
2. `preview_npm_import`: explain what becomes a route, what stays on NPM
   and why, and what changes for visitors (the notes).
3. With the user's go-ahead, `import_from_npm`. Nothing moves yet.
4. Move hostnames in small batches, least important first:
   `move_hostname` with `dry_run`, then for real, one at a time.
5. Check each one before the next: `test_route`, and `lb_status` for a
   refused config or a pending move.
6. If one fails, `move_hostname` it back to `npm` and report why.
