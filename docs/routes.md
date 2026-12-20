# Routes and the load balancer

Docktrine's load balancer (Caddy, on the gateway) sends each hostname and
port to where it belongs. App routes come from deploys; anything else gets a
custom route. Moving an existing install over from Nginx Proxy Manager:
[migrating.md](migrating.md).

## The Routes page

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/routes-dark.png">
  <img src="assets/screenshots/routes-light.png" alt="The Routes page: the load balancer live, and a diagram of where requests go from the gateway through each route to the nodes">
</picture>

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

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/route-dark.png">
  <img src="assets/screenshots/route-light.png" alt="A route with two healthy backends sharing the traffic, and a backup in a dashed box for when both are down">
</picture>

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

### The firewall

HTTP routes can inspect requests with a web application firewall (Coraza
and the OWASP Core Rule Set, in the gateway's image) before they reach the
backends. Set it on the **Firewall** page (under Traffic: the default and
each HTTP route's mode, checked before it's applied, as any route change),
on a route's own page, through the API, or with a route's `firewall` in
`--file` (`--dry-run` shows what the route would run):

```json
"firewall": {"mode": "detect", "paranoia": 1, "body_limit": 16384,
  "over_limit": {"uploads": "pass", "others": "refuse"},
  "exclusions": [{"rule": 942100, "path": "/search"}]}
```

- `mode`: `off`, `detect` (log what matches, change nothing) or `block`.
- `paranoia`: the Core Rule Set's level, 1 to 4. Higher catches more, and
  trips on more ordinary traffic.
- `body_limit`: how many bytes of a request body are inspected. Past it,
  `uploads` (`multipart/form-data`, `application/octet-stream`, or
  `upload_types`) pass on, inspected up to the limit; `others` (JSON,
  forms, XML) are refused with 413 in block mode, and logged in detect.
- `exclusions`: rule IDs turned off for the route, or only under a path
  prefix. One at a time, from an event: `POST` or `DELETE
  /api/routes/{id}/firewall/exclusions` with `{"rule": 942100, "path":
  "/search"}` (see [false positives](firewall.md#false-positives)).

Fields a route leaves out follow the global default, in the load
balancer's settings (`PATCH /api/lb/settings` with `{"firewall": {...}}`,
`?dry_run=true` to check it first; no exclusions there). New installs start
in `detect`; installs from before the firewall start `off`. Docktrine's own
routes (its UI, API and registry) are `off` until you set theirs with
`PUT /api/routes/{id}/firewall`, which takes only the firewall (`null` to
follow the default) and works on any route but apps' routes, whose
firewall comes from `docktrine.yaml` (`http.firewall`, see
[The firewall](manifest.md#the-firewall)). tcp and udp routes can't have one. When a change turns a
route's mode to `block`, its plan has `block_preview`: the requests of the
last 7 days block would have refused, and their rules (see
[Moving to block](firewall.md#modes)).

`GET /api/lb/settings` also suggests a body limit for the gateway
(`firewall_suggestion`), from its CPUs and memory: inspecting text costs
about 3 us of CPU a byte, so the suggestion keeps a request at the limit to
about 50 ms of each CPU (16 KiB on one). It's never applied by itself.

A gateway on an older image runs routes without the firewall, and saving
one says so.

**Events.** What the firewall sees (the rule, what matched, the client,
and whether it was blocked) is read from the gateway every 10 seconds and
kept by Docktrine for 14 days or 100,000 events, whichever is fewer
(`firewall_events: {"days", "events"}` in the load balancer's settings). The
Firewall page lists them, newest first or counted by rule, route or
client, with filters; each links to its route and to its app's logs at
that time, and a route's page shows its own. Through the API:
`GET /api/firewall/events`, filtered by
`route`, `app` and `env`, `rule`, `client`, `action` (`blocked`,
`would_block`, `logged`), `since` and `until`, and
`GET /api/firewall/events/counts?by=rule` (or `route`, `client`). Each event
links to its route and to its environment's logs around it. You see the
events of the routes you can see.

[Web application firewall](firewall.md) covers the modes, reading events
and quieting false positives, with `docktrine waf` and the MCP tools.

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

Save it as a file for `docktrine routes add --file`, or use flags:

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
  3 s after it started ([measured](../lb/bench/README.md#backups)).
- **Set `health`.** A backup turns on passive checks and retries like the
  options above, but without `health` it only takes over once requests to the
  main backends have failed; the answer to a save says so.
- **Refused:** a route with only backups, and backups with `balance: first`
  (already failover, in the order of the list), `sticky`, weights or UDP.
- **Backups are backends:** the same addresses are refused, and one on the
  WireGuard network needs `network.route`.
- **Update clients and the load balancer.** An older `docktrine` CLI drops
  `backup` when it edits a route, and an older load balancer image ignores
  backups; a save says so when that happens.

## Health and traffic

`docktrine routes status [route]` shows each route's backends and its last
5 minutes of traffic. The Routes page shows the same, with history over 30
days. Each backend is in one of these states:

| State | Means |
| --- | --- |
| `healthy` | It passes its checks: a replica's, or the route's `health` |
| `unhealthy` | It fails them. Without `health`, requests to it just failed |
| `draining` | A replica about to stop: no new requests, the ones in flight finish |
| `not_checked` | Nothing checks it: routes without `health`, an app with one replica, every UDP route |
| `unknown` | The load balancer can't be asked, or hasn't checked it yet |

Traffic counts requests, 4xx and 5xx errors and latency (time to first byte,
so downloads and WebSockets don't look slow). TCP and UDP routes only count
connections. What isn't measured shows as empty, never as 0.

For scripts, `GET /api/routes/state` returns all of this as JSON and is
cheap enough to poll every few seconds; `GET /api/routes/<id>/traffic` is
one route's history. See the [API reference](https://zeptile.github.io/docktrine/#/api).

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
own firewall when the route is loaded (a [private route](#private-routes)'s
from the WireGuard network only), and closes it when the route goes:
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

### Private routes

A private TCP or UDP route listens only on the [private network](network.md):
its gateway port stays closed to the internet, and nodes reach it at the
gateway's address on the network (`10.88.0.1` by default). It's how an app
on one node uses a database or another service on another, since nodes
can't reach each other directly.

```sh
docktrine routes add --tcp 5432 --to 10.88.0.18:5432 --private
```

An app's own port takes `options: { private: true }` on its route in
`docktrine.yaml` ([TCP and UDP routes](manifest.md#tcp-and-udp-routes)); its
clients on other nodes then connect to `10.88.0.1:5432`.

- **The network must be on.** While it's off, a private route isn't loaded.
- **The gateway's firewall** lets the port in from `wg0` only and drops it
  from everywhere else, IPv6 included, so it stays closed even on a gateway
  with no firewall of its own. With firewalld it opens in `wg0`'s zone, so
  put `wg0` in a zone of its own (`firewall-cmd --permanent --zone=trusted
  --add-interface=wg0 && firewall-cmd --reload`; the network's own rules
  still decide what nodes reach). In the default zone it isn't opened, and
  `docktrine lb status` says why. A cloud provider's firewall needs nothing:
  the traffic arrives through the WireGuard port.
- **The load balancer** also answers only connections from the network's
  range, or from the route's allow list, which must be inside it, and for
  TCP only those to the gateway's address on it. So even a gateway agent
  older than private routes, which opens the port to everyone, lets no one
  else through.
- **Not on 443**, and a private route can't share its port with a public one.
- `docktrine lb status` and the Routes page mark the port private.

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

`install.sh --migrate-npm` on the gateway moves every hostname it can, one at
a time, checking each and putting it back if it answers worse. The **Migrate
from NPM** screen, under Routes, does the same by hand. Both are in
[Migrating an existing install](migrating.md).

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
[measured here](../lb/bench/README.md#replicas).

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

## Troubleshooting

### A hostname returns 502 or a certificate error

1. Does its DNS point at the gateway? Let's Encrypt can't issue a
   certificate otherwise.
2. `docktrine routes test https://<hostname>/` says which route it hits.
   None means it falls through to NPM (during a migration) or the 404 page.
3. `docktrine lb status`: is the load balancer live and in sync? A refused
   config shows its error here.
4. For an app, are its containers running and healthy? `docktrine status`,
   then `docktrine logs`.
5. `docktrine routes certs --check` says what certificate the hostname gets.
   Right after a hostname moves, Caddy may still be fetching one (seconds).

### A TCP or UDP port won't open

1. `docktrine routes test tcp://<gateway>:<port> --connect`: does a route
   have the port, is it on, and does the backend answer?
2. `docktrine lb status` lists each port's firewall state:
   - **Port taken:** something else on the gateway holds the port. Stop it;
     the route loads within a minute.
   - **Firewall failed:** see `docker logs docktrine-wg` on the gateway.
   - **Open**, and still nothing: a cloud firewall in front of the gateway,
     which Docktrine can't see, needs the port opened.
3. For an app on another node, check the node is up on the private network
   and its container is running.

### A replica is down

`docktrine alerts` names it and why. If its node is lost, Docktrine moves
the replica after 5 minutes and tidies up when the node returns, so don't
redeploy to force it. If the node is up and the replica is unhealthy, it's
the app: check `docktrine logs`, and `docktrine rollback` if a deploy caused
it.
