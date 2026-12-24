# docktrine.yaml

Each repository describes how it runs in a `docktrine.yaml`. `docktrine init`
writes a starting one.

```yaml
app: invoicer                  # lowercase letters, digits and dashes

# Exactly one of build, image or compose:
build:
  dockerfile: Dockerfile       # default: Dockerfile
  context: .                   # default: .
  platform: linux/amd64        # default: what the environment's node runs
  args:
    NODE_ENV: production
# image: ghcr.io/acme/tool:1.4  # run a prebuilt image instead
# compose: docker-compose.yml   # see "Compose apps" below

environments:
  dev:
    node: onsite               # a node name in Docktrine
    hostnames: [invoicer.dev.example.com]
    port: 8080                 # container port the hostnames route to
    publish: ["8080:8080"]     # also reachable on the node itself
    env:
      LOG_LEVEL: debug

  prod:
    node: node1
    hostnames: [invoicer.example.com, www.invoicer.example.com]
    port: 8080
    secrets: [DATABASE_URL, STRIPE_KEY]
    volumes:
      - data:/app/data         # named volume, kept across deploys
    healthcheck: /healthz
    command: ["node", "server.js", "--cluster"]

  preview:                     # optional, see "Preview environments"
    node: onsite
    hostnames: ["{branch}.invoicer.dev.example.com"]
    port: 8080
    ttl: 72h
```

| Field | Meaning |
| --- | --- |
| `node` | The node (compute machine) the environment runs on. Required, unless `nodes` or `replicas` above 1 places it. |
| `replicas`, `nodes`, `placement`, `health`, `drain` | Run it on several nodes. See [Replicas](#replicas). |
| `hostnames` | Public hostnames. Requires `port`, or `expose` for compose apps. |
| `port` | The port the app listens on inside the container. |
| `publish` | Ports to open on the node, as `[address:]hostPort:containerPort[/udp]`, to reach the app without a hostname. See [Publishing ports](#publishing-ports). Not available for previews. |
| `http` | Options of the hostnames' route on Docktrine's load balancer: `max_body`, `headers`, `allow`/`deny`, the [`firewall`](#the-firewall), [`private`](#private-hostnames), and with replicas `balance`, `sticky`, `retries`, `max_requests`. See [HTTP options](#http-options). |
| `routes` | TCP and UDP ports on the gateway that reach the app through the load balancer. See [TCP and UDP routes](#tcp-and-udp-routes). Not available for previews. |
| `private` | Ports other apps reach on the WireGuard network, at `<environment>.<app>.internal`, and who may: `allow`. See [Private services](#private-services). Not available for previews. |
| `uses` | The private services the app connects to, as `app/environment`. See [Private services](#private-services). Previews inherit it. |
| `databases` | The [managed databases](#managed-databases) the environment has a database in: `name`, and optionally `secret` and `database`. Previews inherit it. |
| `env` | Plain environment variables, committed with the repository. |
| `secrets` | Names of secrets to inject as environment variables. Values live in Docktrine, never in the repository. |
| `volumes` | `name:/path` is a volume of the environment's own (`invoicer-prod-data`), kept across deploys. `/host/path:/path` mounts a node directory. |
| `healthcheck` | An HTTP path that must answer before the new version takes traffic. Checked with `wget` or `curl` inside the container (distroless images have neither). Without one, the container just has to stay up 10 seconds. With [replicas](#replicas), the gateway also checks it on each one all the time. |
| `command` | Overrides the image's command. |
| `backup` | When deploys back up the volumes first, and how many backups to keep. See [Backups](operations.md#backups). |
| `ttl` | Preview environments only. How long a preview lives after its last deploy, e.g. `72h`. |

Paths are relative to `docktrine.yaml`. Unknown fields are rejected, so typos fail loudly.

## Publishing ports

`publish: ["8080:80"]` opens the container's port 80 at port 8080 of the
node, handy before an app has a hostname.

- Anyone who can reach the node can use it, and Docker bypasses firewalls
  like `ufw`. `127.0.0.1:8080:80` keeps it local.
- Only one container can hold a port, so image redeploys have a short
  outage (the old container comes back if the new one fails).
- In compose apps the ports go to `expose.service`.

## HTTP options

With Docktrine's load balancer in front (`router: lb`, or a hostname moved
over from NPM), `http:` sets options on the route of all the environment's
hostnames:

```yaml
    hostnames: [notes.example.com]
    http:
      max_body: 2GB                  # larger request bodies get 413
      headers: { X-Frame-Options: DENY }   # set on every response
      allow: [203.0.113.0/24]        # everyone else gets 403
      deny: [203.0.113.66]           # checked first
```

There are no path rules: the node's ingress routes by hostname only.
`balance`, `sticky`, `retries` and `max_requests` are for [replicas](#replicas).

### Private hostnames

`private: true` keeps the hostnames off the internet: only devices on the
WireGuard network whose owner may connect to the environment (the
**Connect** permission, which deployers and admins have) get the app.

```yaml
    hostnames: [admin.example.com]
    http:
      private: true
```

- To everyone else the hostname looks unknown, over HTTP/1.1, 2 and 3:
  the same "No app here" page (or closed connection) as a name with no
  route. The name and its certificate stay public.
- Devices find it through the network's DNS, which answers it with the
  gateway's address on the network. Wildcard hostnames aren't in that DNS.
- Access follows roles, teams and devices within seconds, with no config
  load. The firewall and the other `http:` options still apply.
- Certificates come over HTTP-01, which needs the public record pointing
  at the gateway. With a DNS provider set on the load balancer
  (Cloudflare), they come over DNS-01 and the hostname needs no public
  record; the DNS check says so.
- Needs the WireGuard network on and every hostname on the load balancer:
  a hostname still behind NPM is refused, since NPM would serve it to
  everyone.

## The firewall

`http.firewall` sets the [web application firewall](firewall.md) on the
route of the environment's hostnames. Each deploy applies it, as a load
balancer config change (in `docktrine lb history`, and reverted with the
deploy on a rollback). Without it the route follows the load balancer's
default, and so does each field it leaves out.

```yaml
    hostnames: [shop.example.com, www.shop.example.com]
    http:
      firewall:
        mode: block                  # off, detect (log only) or block
        paranoia: 2                  # 1 (default) to 4: more rules, more false positives
        body_limit: 256KB            # how much of a request body is inspected
        over_limit: { uploads: pass, others: refuse }   # bodies past it
        exclusions:                  # rules turned off for false positives
          - rule: 942100             # everywhere on the route
          - { rule: 932200, path: /api/search }   # only under this path
        patches_off: [VP-0001]       # virtual patches the route doesn't run
```

- It covers all the environment's hostnames: they share one route. Give a
  hostname other settings by putting it in an environment of its own.
- The environment's page shows what the route runs and where it comes
  from; the [Firewall page](firewall.md#reading-events) shows its events.
  Exclusions come from an event's rule ID there.
- A deploy that turns `block` on writes to its log how many requests of
  the last 7 days block mode would have refused, by rule. Try `detect`
  first, then `block` once the log is quiet.
- Apps' routes can't be changed with `docktrine waf set` or the Firewall
  page: the next deploy would undo it. Change `docktrine.yaml` and deploy.
- Preview environments take theirs from the `preview` environment, like
  every other key.

## Rate limits

`http.rate_limits` caps the requests one visitor makes to the environment's
hostnames, by path, whether the firewall is on or not. More get a `429`.
Each deploy applies them, like the firewall; without the key there are none.

```yaml
    http:
      rate_limits:
        - preset: sign-in            # POST /login, 10 a minute, block
        - { preset: sign-in, path: /admin/login, requests: 5 }   # what's given wins
        - path: /api                 # a prefix; every path when left out
          methods: [GET, POST]       # every method when left out
          requests: 300              # from one visitor
          per: 1m                    # in this time, 1s to 24h
          mode: detect               # off, detect (log only) or block
```

Who counts as a visitor, and what to do behind a CDN, is in
[Rate limits](firewall.md#rate-limits).

## Replicas

`replicas: 3` runs the environment on three nodes, one replica on each. The
load balancer shares requests between them and stops using one that fails;
deploys replace them one at a time.

```yaml
environments:
  prod:
    replicas: 3
    hostnames: [shop.example.com]
    port: 8080
    healthcheck: /healthz            # required with hostnames
    # All optional:
    nodes: [n1, n2]                  # pinned; Docktrine picks the rest
    placement:
      labels: { zone: east }          # only pick nodes with these labels
      intermittent: extra            # never (default) | extra
    health: { interval: 2s, timeout: 2s, fall: 2, rise: 2, status: 2xx }
    drain: 10s                       # time for requests to finish before one stops
    http:
      balance: least_conn            # round_robin (default), random_two, first
      sticky: cookie                 # off (default), client_ip
      retries: { methods: [GET, HEAD, OPTIONS], duration: 5s }
      max_requests: 100              # in flight to each replica; 0 (default) is no limit
```

(The values shown for `health`, `drain` and `retries` are the defaults.)

**What can have replicas.** Only an environment that keeps no data on its
node: each replica would write its own copy, and the copies would drift
apart. Docktrine refuses `replicas` above 1 with:

- `volumes:`, or a compose file with a named or anonymous volume or a
  writable bind mount (`:ro` binds and `tmpfs` are fine). Keep the data in
  another environment with one replica, and reach it by a
  [route](#tcp-and-udp-routes);
- `backup:`, or `publish:` (use `routes:` for TCP and UDP ports);
- `hostnames` without a `healthcheck` path;
- hostnames or routes while apps still go through NPM: replicas need
  [Docktrine's load balancer](routes.md).

It can't see everything. An image that declares a `VOLUME` of its own
(database images do) isn't refused, and neither is an app that writes
files inside its container, keeps sessions in memory (`sticky: cookie`
helps) or runs scheduled jobs (every replica runs them).

**Where they run.** One per node, on nodes that are up on the
[private network](network.md), with the fewest replicas first. `node: n1`
with `replicas: 2` keeps one on n1 and places the other. A redeploy moves
nothing. When too few nodes can take one, the deploy fails before anything
changes and says why for each node. The image must run on every node's
platform: `docktrine deploy` builds for one (`build.platform`).
Labels are set with `docktrine nodes label n2 zone=east`.

**`docktrine.yaml` decides.** `docktrine scale prod 3` changes the count
right away, but the next deploy goes back to what the file says, and
without `replicas:` that's one. The same goes for `health`, `drain` and
`http`'s `balance`, `sticky`, `retries` and `max_requests`, which
`docktrine routes balance` changes without a deploy
([Routes](routes.md#changing-an-apps-balancing-without-a-deploy)); it
prints the lines to add here to keep them.

**Compose apps** are replicated whole: every service runs on every
replica's node, and reaches only the ones next to it. Each stack is briefly
down while it's replaced, which the other replicas cover.

**Previews** always have one replica.

`intermittent: extra` adds a replica on every node marked intermittent (a
desktop at home), on top of the count, while it's awake. What happens when
a node goes away is in [When a node goes away](routes.md#when-a-node-goes-away).

## TCP and UDP routes

`routes:` puts a TCP or UDP port of the gateway in front of a container
port, for databases, game servers, DNS or anything that isn't HTTP:

```yaml
environments:
  production:
    node: n1
    routes:
      - port: 5432                   # on the gateway
        service: db                  # compose apps; default: expose.service
        target: 5432                 # the container's port; default: port
        tls: auto                    # tcp: none (default), auto, passthrough, certificate:<id>
        hostnames: [db.notes.example.com]
        options: { starttls: postgres, allow: [198.51.100.7/32] }
      - port: 27015
        protocol: udp                # default tcp
        service: game
        options: { idle_timeout: 2m, proxy_protocol: v2 }
```

- **An admin allows the ports first.** Apps may only take gateway ports in
  the load balancer's app ports (`docktrine routes app-ports
  5432,27000-27100`), empty by default. A deploy asking for another port
  fails and says so.
- **The node must be on the WireGuard network** (`docktrine network join
  <node>`). The container's port is published on the node's private
  address only, at a port Docktrine picks from 40000-40999 and keeps across
  deploys, and the node's firewall lets the gateway alone in to it. On the
  gateway's own machine it's published on `127.0.0.1`.
- **One environment per port.** A port another app or a custom route holds
  fails the deploy before anything changes, and names the owner. TCP routes
  with TLS can share a port when their `hostnames` differ.
- **Deploys and destroys** write and remove the routes, as for hostnames.
  The gateway opens the port in its own firewall; a cloud provider's
  firewall in front of it is yours to open.
- **UDP sessions restart** whenever the load balancer loads a new config:
  clients are still answered, from a new gateway port.
- `publish:` still opens a port on the node itself. A deploy that does both
  for the same container port says so in its log; drop it from `publish:`
  once clients use the gateway.
- **After a node reboots**, Docker can start a container whose port is bound
  to the node's private address before WireGuard is up, which fails.
  Docktrine starts it once the node is back on the network.
- The gateway's own machine, added as an SSH node, can't use `routes:` yet
  (it isn't on the private network): see [moving a published
  port](routes.md#moving-a-published-port-to-the-gateway).
- **`options: { private: true }`** keeps the port on the WireGuard
  network: closed to the internet, and reached by the containers of other
  nodes at the gateway's private address (`10.88.0.1` by default), e.g. a
  database for an app whose replicas run elsewhere. See [private
  routes](routes.md#private-routes).
- `tls` and `options` are as in [custom TCP routes](routes.md#tcp-and-udp-routes):
  `starttls: postgres` for Postgres behind `tls: auto`, `alpn`,
  `allow`/`deny`, `idle_timeout` (UDP) and `proxy_protocol` (`v1` for TCP,
  `v2`), only for backends that expect it.

## Private services

`private:` makes ports of the app reachable by other apps, and only by
those it allows, at a name of its own on the WireGuard network; `uses:` is
the other side, the apps it connects to. Both must agree:

```yaml
app: shop-db
environments:
  prod:
    node: n1
    private:
      - port: 5432                   # what clients connect to
        service: db                  # compose apps; default: expose.service
        target: 5432                 # the container's port; default: port
        protocol: tcp                # default; or udp
        allow: [shop/prod, shop/preview]
```

```yaml
app: shop
environments:
  prod:
    node: n2
    uses: [shop-db/prod]             # connects to prod.shop-db.internal:5432
```

- **The name** is `<environment>.<app>.internal`, with an address of its
  own that never changes while the environment exists. Every container of
  an app that uses it has it as a host entry. Clients connect to the
  service's own port there, whatever node it runs on, through the load
  balancer on the gateway, with its replicas and health checks.
- **`allow`** lists who may connect, by port, as `app/environment`:
  `shop/preview` is every preview of `shop`, `shop/*` all its environments.
  An entry in `uses` that isn't allowed is *pending*: the app deploys, the
  deploy log warns, and connections are refused until the provider allows
  it. Deploying the provider with a new `allow` opens or closes it at once,
  without redeploying the consumer; closing cuts open connections.
- **Live grants.** Whoever may deploy the provider can also allow or refuse
  a consumer without a deploy: `docktrine links approve prod shop/prod`,
  `revoke` (wins over `allow` and over grants, and cuts open connections)
  and `lift` (back to the files), or the same from MCP. They apply within
  seconds, restart nothing and are in the audit log. `docktrine links` and
  `docktrine status` show each link and why it stands as it does.
- **Everyone else is refused**, other apps on the same node included, by
  name, by address, and at the node port the service is published on.
  Containers on the host's network, or deployed with host access, aren't
  covered; nor, on a node with isolation off, apps on the provider's own
  node, which can reach its container directly on the network all apps on
  a node share. New nodes have isolation on; for older ones, see who talks
  to whom with `docktrine nodes isolation <node>`, declare it, then turn
  it on with `docktrine nodes isolation <node> on`.
- **The node must be on the WireGuard network**, for both apps, and the
  service needs Docktrine's load balancer. The gateway port behind each
  service (20000-24999) is Docktrine's to pick; no app ports are needed,
  and a public `routes:` entry may use the same port number.
- **Use an environment that has `private:` already.** One deployed before
  its provider had `private:` has no host entry for it: deploy it again
  (the deploy log says so).
- `uses` names one environment, not `preview`, and not the environment
  itself. An app may use another of its own environments.
- **From your own machine**, a private service is open to those with the
  Connect permission on its environment: through a [device](network.md#your-devices)
  on the network, by name, or with `docktrine connect shop-db/prod`, on
  `127.0.0.1:5432`.

## Managed databases

An environment gets a database and a user of its own in a PostgreSQL server
that Docktrine runs (**Databases → Create a database**, or `docktrine db
create shop-db`):

```yaml
app: shop
environments:
  prod:
    databases:
      - name: shop-db
        secret: DATABASE_URL     # the default
        database: shop           # the default: the app's name
        replicas_secret: DATABASE_RO_URL   # optional: to read from replicas
```

- **The deploy links it:** it makes the database and its user, opens the
  private network to this environment only, and gives the container
  `DATABASE_URL=postgresql://…@shop-db.internal:5432/shop?sslmode=disable`.
  The name stays the same wherever the database runs, and connections are
  encrypted between nodes by WireGuard. Other apps are refused.
- **The secret is Docktrine's to keep.** It doesn't need to be under
  `secrets:`, and can't be set or deleted by hand. In a compose app, pass it
  on as `${DATABASE_URL}`.
- **Whoever deploys needs `databases.manage`** on the database the first
  time. Otherwise the link is *pending*: the deploy goes on with a warning
  and without the secret, until someone approves it on the database's page or
  with `docktrine db link shop-db shop/prod`. List the secret under `secrets:` too and the deploy
  fails instead.
- **Each preview has its own database**, empty at first and deleted with the
  preview. `database` can't be set for them. Approve `shop/preview` once for
  all previews.
- **Removing the lines doesn't unlink**, and a destroyed environment leaves
  its data. `docktrine db unlink` closes it and `--delete-data` deletes the
  data. After an unlink, deploys don't link again: `docktrine db link` does.
- Both nodes must be on the [WireGuard network](network.md), and the gateway
  must run Docktrine's load balancer.

Everything here is on the database's page too: link, approve and unlink apps,
its logs, and `psql` in the browser. Change the password there, or with
`docktrine db rotate shop-db shop/prod`: it deploys
the app again, and both passwords work until that is done. Connections still
open with the old one are cut 2 minutes after the deploy.

### Users and settings

On the database's page, or with [`docktrine db`](cli.md):

- **Users** for people and for tools that aren't apps here. Each is for one
  database: it reads every table, also those made later, or changes rows too,
  never tables. Its password is shown once and not kept. It connects from a
  device on the [private network](network.md#your-devices), or through
  `docktrine connect shop-db`, by someone with `databases.connect`.
- **Extensions** that come with PostgreSQL and can't read files, run programs
  or connect elsewhere. PostGIS and pgvector aren't in its image.
- **Settings** follow from the memory you give it. Those you change are read by
  PostgreSQL first; ones that need a restart are tried on an empty server, and
  the old ones come back if it doesn't start. Those that its snapshots, its
  replicas or its safety depend on can't be changed. More memory or CPUs
  restarts it too.

### Import

An app that has PostgreSQL in its own stack, or a database somewhere else, can
move into a managed one. **Import** on the *Data and users* tab, or:

```sh
docktrine db import shop-db --list              # what runs in your apps
docktrine db import shop-db notes/production    # from an app
docktrine db import shop-db --from-url          # asks for postgres://user:password@host/name
```

It makes a copy, and only reads the source. First it checks that the version
isn't newer than this one (PostgreSQL 10 or later), that the source's
extensions are here, that the user you gave may read every table, and that
there is room. Then it copies, and counts the rows of every table on both
sides. If anything fails or differs, the copy is removed and the source is as
it was.

- **What is written while it's copied doesn't come along.** The copy is of one
  moment, and Docktrine says which. For a move without loss, stop the app
  first, import, then switch it over. An import tells you if it saw changes.
- **What comes along:** tables, indexes, sequences, views, functions, triggers,
  policies and large objects, all owned by the new database's owner.
  Users with their passwords and rights, publications and subscriptions don't. Nor do
  settings made with `ALTER DATABASE`, which the checks name.
- **An address** has to be reachable from the database's node. Its connection
  string is kept encrypted until the import is done, and then deleted.

**Switching the app over** is up to you, and the database's drawer shows the
steps with their commands (also `docktrine db import shop-db --guide notes`):

1. Stop what writes to the old one, if you haven't.
2. Link the app to the copy: `docktrine db link shop-db notes/production
   --database notes`.
3. Have it connect with `${DATABASE_URL}` instead of its own server.
4. Deploy, and look whether all is there.
5. Leave the old database where it is for a while.

**Going back** is the same the other way: have the app connect as before,
deploy it, and unlink it. The old database has what it had when you switched;
what was written since is only in the copy.

### Monitoring

A database's **Monitoring** tab, or `docktrine db monitor shop-db`, shows its
size, its connections, how far its replicas were behind and its slowest
queries, over 1, 7 or 30 days. It's measured every minute while it runs.

- **Disk full in** goes by how much everything on that disk grew over the last
  week, not only the database. It's known after a day.
- **The slowest queries** are those that took the most time together, so a
  quick one that runs all the time can be among them. Those of the primary, by
  PostgreSQL's own count (`pg_stat_statements`, which Docktrine turns on in the
  database `postgres`). Values are left out, and what is typed in the console
  isn't counted.
- **Alerts** go to your [channels](alerts.md): when it doesn't answer for 3
  minutes, when its disk is full within 14 days, when a replica is over 5
  minutes behind and when 80% of its connections are taken. Change the last
  three on the tab, or with `docktrine db alerts shop-db --disk-days 30`.

### Newer versions

PostgreSQL fixes bugs and security holes in minor versions, about every three
months. When one is out, the database's **Settings** say so, as do the list
and `docktrine db status`. **Upgrade**, or `docktrine db upgrade shop-db`,
goes there on the same data:

1. The new version is tried on an empty server with this database's settings,
   and a snapshot is taken. The database runs meanwhile.
2. It stops, and starts with the new version. Apps can't connect for about 10
   seconds.
3. If it doesn't answer within 2 minutes, or doesn't open every database, the
   version from before comes back by itself, on the same data.

Without a snapshot there is no upgrade, so the database has to run and its
node needs room for one. Read what changed first: now and then a version asks
for a step afterwards, such as rebuilding an index. Nothing is upgraded by
itself.

**Another major version**, such as from 18 to 19, is refused: PostgreSQL
changes how its files are laid out between those, so the new one doesn't
start on the old data. Create a new database with it and copy the data there.

### Read replicas

A replica is a copy on another node that has every change within moments. Apps
can read from it. Add one on the database's **Replicas** tab, or with
`docktrine db replica add shop-db --node par-1`: the data is copied while the
database runs. Up to 4, each on its own node, all on the [WireGuard
network](network.md).

- **Reading from them:** `shop-db-ro.internal` leads to the replicas that are
  less than a minute behind, and to the primary when there are none. Set
  `replicas_secret`, or `docktrine db link shop-db shop/prod --replicas-secret
  DATABASE_RO_URL`, and the app gets a second connection string for it, from
  its next deploy. It can only read, wherever it leads.
- **What is read there can be a moment old.** Someone who just saved something
  may not see it yet: read that from `DATABASE_URL`.
- **A replica isn't a [snapshot](#snapshots).** A table that is dropped is gone
  there too, a moment later.
- **One that stops or falls behind** never holds up the primary. Within 3
  minutes, or once it's 5 minutes behind, there is an
  [alert](alerts.md) (`database-replica`). The primary keeps its log for it, up
  to a tenth of its disk and less when that is filling up. After that the
  replica catches up from [S3](#a-second-copy-in-s3) by itself, or without S3
  has to be built again: **Build again**, or `docktrine db replica rebuild`.
- After a restore in place the replicas are copied again by themselves. Until
  then reads go to the primary.
- If the primary's node is lost, a replica doesn't take over by itself:
  [promote](#promoting-a-replica) it.

#### Promoting a replica

**Promote** on the Replicas tab, or `docktrine db replica promote shop-db
par-1`, makes a replica the primary. The name `shop-db.internal` moves with
it, so apps change nothing. It first shows its checks and what happens
(`--dry-run` only does that).

- **While the primary is there, nothing is lost.** It stops, the replica is
  checked to have everything it wrote, takes its place, and the old primary
  comes back as a replica. Apps can't connect for a few seconds. If anything
  goes wrong before the replica has taken over, the primary starts again.
- **When the primary doesn't answer** nobody knows whether it stopped, so it's
  refused unless you force it. It shows how far behind the replica was when
  that was last known: that, and what was written since, can be lost. Forcing
  needs `databases.destroy` and the database's name typed (`--force`; an API
  key's owner approves it).
- **After forcing it,** apps get to the new primary at once, and the old one is
  cut off at the gateway. If its node was only cut off, apps *on that same
  node* can still write to the old primary, and those changes are lost. It's
  stopped within seconds of the node answering again, and doesn't start after
  a reboot. Until then there is a critical [alert](alerts.md)
  (`database-fence`).
- **Then its node gets a new replica.** The old primary's data stays there for
  7 days, in the volume that the promotion left, in case a change that didn't
  make it matters. **Delete its data** frees the room earlier.
- **Snapshots** on the old node can't be restored any more, so a new one is
  taken right away. Those in [S3](#a-second-copy-in-s3) go on, and can still be
  restored to moments from before.
- A primary with replicas isn't started by Docker after a crash or a reboot,
  but by Docktrine, within a minute: only it knows whether another one took
  over meanwhile. So while Docktrine is down it stays down.

Docktrine finds new versions in Docker Hub, every
[`DOCKTRINE_UPDATE_INTERVAL`](server.md), and knows those it comes with.

### Snapshots

Every managed database is copied once a day while it runs, and its log all
the time, so that it can be restored to any moment and not only to when a
snapshot was taken. Nothing needs to be turned on.

- **When:** every day at 03:00 UTC, kept for 7 days; a full one each week,
  and in between only what changed. Change both on the database's
  **Snapshots** tab or with `docktrine db snapshots shop-db --at 02:30
  --keep-days 14`. A full one stays until the next full one is old enough
  too, so up to a week more is kept.
- **Take one yourself** before something risky: **Take a snapshot**, or
  `docktrine db snapshot shop-db --note "before the migration"`.
- **Where:** on the node, in `/var/lib/docktrine/databases`. Those are lost
  with it, so [keep a second copy in S3](#a-second-copy-in-s3).
- **When the disk is nearly full** (a tenth of it free, or 10 GB of a large
  one) snapshots pause so that the database keeps running, with an
  [alert](alerts.md). They go on by themselves once there is room. What was
  written meanwhile can't be restored, and the tab shows that hole.
- Destroying a database keeps them, unless its data is deleted too. Those in
  S3 stay either way.

### Restore

A migration dropped a table at 09:30? Go back to 09:29:59. **Restore** on the
Snapshots tab, or `docktrine db restore`, takes any moment the tab shows, to
the second, or one of the snapshots.

- **Into a new database** (the default): the first one and its apps don't
  notice. Look at the copy, or take a table out of it. It has the users and
  passwords of that moment, and no app is linked to it. With S3 it can be on
  another node, also when the first one's node is lost.

  ```sh
  docktrine db restore shop-db --to "2026-12-24 09:29:59" --into shop-db-restored
  ```
- **In place:** the database itself goes back, and its apps with it. It's
  restored and checked beside the one that runs, so the node needs room for
  both. Then a snapshot is taken of how it is now, and the restored one takes
  its place: apps can't connect for a few seconds. If anything fails before
  that, nothing has changed.

  ```sh
  docktrine db restore shop-db --to "2026-12-24 09:29:59" --in-place
  ```

**After a restore in place, look whether everything is there.** The data from
before stays on the node until you say so: **Keep the restored data** (or
`docktrine db restore shop-db --keep`) deletes it, **Go back** (`--undo`)
returns to it. Going back leaves out what was written since the restore, so a
snapshot is taken of that first.

- **Passwords stay those of now** after a restore in place, and apps keep
  their secrets. Whoever was removed since that moment stays out, users added
  since are gone, and what each may do is as it was then. If the database was
  stopped, only linked apps keep theirs.
- An app that was linked after that moment gets an empty database.
- Settings, memory and the version aren't changed by a restore. A new database
  never gets an older minor version than the first one has.
- The minutes right after a restore in place, until its first snapshot is
  taken, can't be restored to: the tab shows that hole.

### A second copy in S3

**Set up S3** on the Snapshots tab, or `docktrine db s3 set shop-db
--endpoint https://s3.example.com --bucket backups`, keeps snapshots and the
log in any S3-compatible storage too. If the node is lost, so are at most
the last minutes of changes.

- **What it needs:** an address with HTTPS, a bucket that exists, and an
  access key that may list, read, write and delete in it. A certificate of
  your own can be given. The connection is tested, by writing and reading
  something encrypted, before anything is saved.
- **Save the encryption key.** Everything is encrypted before it leaves the
  node. Docktrine makes the key, shows it once, and asks for it before it
  sends anything. If the server is lost and nobody has the key, nobody can
  read the snapshots. Keep it where your passwords are.
- **When:** the first one at once, then daily at 03:00 UTC, kept for 30
  days, apart from the node's own schedule. A snapshot you take yourself is
  taken on the node and then in S3.
- **When the storage is down,** the log waits on the node and is sent once
  it's back. There is an [alert](alerts.md) after 15 minutes. If the log
  would fill the disk, or holds up the node's own copy, S3 is paused so that
  the database keeps running. It goes on by itself with a new snapshot, and
  the tab shows what S3 misses.
- **Removing S3** or destroying the database leaves the bucket as it is. To
  use the same folder for that database again, give its encryption key.

The bucket's keys are stored encrypted on the server and never shown again.
The database reads them from a file on its node, so whoever has
`databases.console` can too: give each database a key for its own bucket.

### Restore from S3 by hand

This works without Docktrine, on any machine with Docker, from the text you
saved with the encryption key and the bucket's keys. For PostgreSQL 18, put
this in `pgbackrest.conf`:

```ini
[global]
repo1-type=s3
repo1-s3-endpoint=<Address, without https://>
repo1-s3-region=<Region>
repo1-s3-bucket=<Bucket>
repo1-s3-uri-style=path
repo1-s3-key=<the bucket's access key>
repo1-s3-key-secret=<the bucket's secret key>
repo1-path=/<Folder>
repo1-cipher-type=aes-256-cbc
repo1-cipher-pass=<Encryption key>
repo1-storage-ca-file=/opt/docktrine/ca-certificates.crt
lock-path=/tmp
spool-path=/tmp
log-level-file=off

[<Stanza>]
pg1-path=/var/lib/postgresql/18/docker
```

On Amazon S3, use `repo1-s3-uri-style=host`. A port in the address goes in
`repo1-storage-port`. With a certificate of your own,
mount it and name it in `repo1-storage-ca-file`. The file has every key in
it: delete it afterwards.

```bash
docker run --rm -v restore-tools:/opt/docktrine ghcr.io/zeptile/docktrine-dbtools
docker run --rm -v restore-tools:/opt/docktrine:ro -v "$PWD/pgbackrest.conf:/etc/pgbackrest.conf:ro" \
  -v restore-data:/var/lib/postgresql postgres:18-trixie \
  sh -c 'install -d -o postgres -m 700 "$PGDATA" && exec gosu postgres \
    /opt/docktrine/pgbackrest --config=/etc/pgbackrest.conf --stanza=<Stanza> restore'
docker run -d --name restored -v restore-tools:/opt/docktrine:ro \
  -v "$PWD/pgbackrest.conf:/etc/pgbackrest.conf:ro" -v restore-data:/var/lib/postgresql \
  postgres:18-trixie -c hot_standby=off
docker exec -it -u postgres restored psql
```

It reads the rest of the log from S3 before it answers, up to the last change
that was sent. For PostgreSQL 17 and older, use that version's image,
`pg1-path=/var/lib/postgresql/data`, and mount `restore-data` there.

## Images and tags

With `build`, `docktrine deploy` builds `<registry>/<app>:<tag>` for the
node's platform and pushes it to the [built-in registry](server.md#built-in-registry)
(`docktrine.example.com/<app>:<tag>`), logging Docker in the first time.
The tag is the short git commit (`-dirty` with uncommitted changes), or `--tag`.

`--no-build` deploys a tag that's already pushed, e.g. exactly what you
tested on dev.

## Compose apps

```yaml
app: analytics
compose: docker-compose.yml
expose:
  service: web                 # the service hostnames route to
  port: 3000
environments:
  prod:
    node: node1
    hostnames: [analytics.example.com]
    env:
      REDIS_PASSWORD: ...      # available as ${REDIS_PASSWORD} in the compose file
    secrets: [DATABASE_URL]
```

Services with `build:` are built and pushed as
`<registry>/<app>-<service>:<commit>`, and the node runs those images.
`context`, `dockerfile`, `target` and `args` work as in Compose (not remote
contexts), and `rollback` goes back to the images built then:

```yaml
services:
  web:
    build: ./web               # → <registry>/analytics-web:<commit>
  api:
    build: { context: ./api, target: release }
  db:
    image: postgres:17         # pulled as usual
```

Docktrine runs `docker compose up` on the node with an override for its
labels and routing. `env` and `secrets` are available as `${VAR}` and set on
the exposed service. Only changed services are recreated, and each is
briefly down while it is, unlike single-image apps.

## Preview environments

An app with a `preview` environment can deploy any branch as its own
temporary environment:

```sh
git checkout feature/login
docktrine deploy preview       # → preview-feature-login
docktrine destroy preview      # or let the ttl expire
```

`{branch}` becomes the branch in DNS-safe form (`feature-login`). Each
deploy restarts the `ttl`; when it runs out, the preview and its volumes are
removed. Previews share the secrets set on `preview`.

## Secrets

```sh
docktrine secrets set prod DATABASE_URL=postgres://... STRIPE_KEY=sk_live_...
docktrine secrets list prod
docktrine secrets unset prod STRIPE_KEY
```

Values are encrypted (AES-256-GCM) and never shown again; `list` shows
names. Changes apply on the next deploy. A deploy missing a secret fails
before touching what runs, and the UI's Secrets tab flags missing ones.
