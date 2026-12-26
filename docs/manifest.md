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
| `security` | How much the container is limited: `docker`, `default` or `strict`. See [Security profiles](#security-profiles). |
| `host_ports` | Ports of the node itself that the app opens, like `[9100/tcp]`. See [The node's ports](#the-nodes-ports). |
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


## The node's ports

`host_ports:` lists what the app opens on the node it runs on, rather than in
a container: an exporter, or a database installed there. On a node with [its
own ports closed](network.md#the-nodes-own-ports), nothing else on it answers.

```yaml
app: monitoring
environments:
  prod:
    host_ports: [9100/tcp, 8125/udp]   # 9100 alone is 9100/tcp
```

- It's for the environment's containers, compose apps included, on every node
  they run on, at any of the node's addresses.
- Deploying the list with a port less closes it again, and cuts what's open.
- It needs [host access](access.md#host-access) (`apps.deploy_host`) to deploy.
- It opens nothing in the node's own firewall. If ufw refuses the port, allow
  it there too.
- To reach another app, use [`uses:`](#private-services) instead.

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

[Managed databases](databases.md) has the rest: users, importing one you have,
snapshots, restoring, replicas and upgrades.

## Security profiles

`security` limits what an app's containers can do:

```yaml
    security: strict
```

or, with adjustments:

```yaml
    security:
      profile: strict                      # default when left out
      user: "101"                          # a name or number; the image's when left out
      writable: [/var/cache/nginx, /run]   # strict only: directories the app writes to
      pids: 4096                           # processes and threads
      cap_add: [CHOWN]                     # only for a container that runs as root
      sandbox: gvisor                      # see "Running in gVisor" below
```

| | `docker` | `default` | `strict` |
| --- | --- | --- | --- |
| New privileges (`sudo`, setuid binaries) | allowed | refused | refused |
| Capabilities | Docker's | Docker's without `NET_RAW` | none |
| Processes and threads | no limit | 2048 | 1024 |
| Filesystem | writable | writable | read-only, except volumes, `/tmp` and `writable` |
| User | the image's | the image's | the image's; if that's root, `user` must say which |

- **Without `security`** a new environment, or one where no deploy has
  succeeded yet, gets `default`. An existing one
  keeps the profile it has, with its adjustments, so taking the line out
  changes nothing: write `security: default` to go back. Environments from
  before profiles, and containers taken over by an import, have `docker`.
- **Each deployment records its profile.** Rollbacks, restores and replicas
  started later run with the one they had. The deployment's log names it.
- **`writable`** directories and `/tmp` are in memory: they start empty, hide
  what the image has there, can't hold programs to run, and are gone with the
  container. Data to keep goes in a volume.
- **`user`:** the app must be able to write to its volumes. A volume it used as
  root has files that belong to root, and a health check may pass while the
  app can't save anything: check that it can before relying on it.
- **`user: root`** under `strict` is for images that start as root and switch
  to another user themselves. They usually need
  `cap_add: [CHOWN, SETUID, SETGID]` with it.
- **`cap_add`** takes only capabilities Docker gives by default.

### In compose apps

The profile applies to every service. `services` sets another for some:

```yaml
    security:
      profile: strict
      services:
        worker: docker                     # a profile alone
        db: { user: "70", writable: [/run/postgresql] }   # still strict
```

- A service listed there has only its own settings: `user`, `writable`,
  `pids` and `cap_add` of the stack don't reach it. A `profile` or `sandbox`
  left out is the stack's.
- **What the compose file sets that is stricter stays:** a lower
  `pids_limit`, dropped capabilities, `read_only`. `cap_add` here doesn't
  give back what the file drops; the deployment's log says so.
- **What it sets that is looser stays too:** `cap_add`, `privileged`,
  `no-new-privileges:false`, or a higher `pids_limit` than the profile's.
  The log names each. Only `pids` here lowers a higher limit.
- **`user`** for the whole stack is for services whose compose file doesn't
  name one. Under `services` it replaces the file's.
- **`strict`** refuses a service whose image runs as root when neither the
  compose file nor `security` names a user, and one with configs or secrets
  that aren't files (`content:`, `environment:`), which compose can't write
  into a read-only container. What runs is left alone.

Previews take the `security` of the `preview` environment. A container made
outside an app, with `POST /containers/create`, always has `default`.

### Running in gVisor

```yaml
    security:
      profile: default
      sandbox: gvisor
```

[gVisor](https://gvisor.dev) puts a kernel of its own between the app and the
node's, for code you don't trust. It goes with any profile. It costs speed on
files and system calls, and **some programs don't run in it**: a deploy whose
containers don't start fails as usual, and says that gVisor may be why. Use
[`security try`](#moving-an-app-to-a-stricter-profile) for an app that runs
already: `docktrine security try shop production default --sandbox gvisor`.

- **The node needs gVisor:** `sudo bash install-node.sh --with-gvisor` on it
  ([Add nodes](../deploy/README.md#gvisor)). A deploy to a node without it is
  refused, the preflight checks say so before, and
  [replicas](#replicas) are only placed on nodes that have it.
- **In compose apps** it's for every service, or for some with `services`.
  `sandbox: none` there leaves one out. A service can also have
  `runtime: runsc` in the compose file; any other `runtime:` is
  [host access](access.md#host-access). `privileged`, `devices` and the
  node's or another service's network, PID or IPC namespace are refused with it.
- **Names** of its own environment, of what it `uses` and public ones work.
  They go through a small container next to the app,
  `docktrine-<app>-<env>-resolver`, since Docker's own DNS can't be reached from
  gVisor. Names of other apps on the shared network, and a compose file's
  `dns:`, don't work.
- **After a quarantine** is lifted with `--resume`, its containers restart, as
  gVisor doesn't see a network that's joined later. What they had in memory
  is lost.
- It isn't part of a node's minimum: that's about the profile.

### A node's minimum

A node has a least profile. A deploy below it needs `apps.deploy_host`, like
other [host access](access.md#host-access), asks to confirm, and is in the
audit log. New nodes start with `default`; ones from before minimums have
`docker`, which is none, until someone raises it:

```bash
docktrine nodes minimum eu-1                 # what it is, and what runs below it
docktrine nodes minimum eu-1 --for strict    # what would be below strict
docktrine nodes minimum eu-1 default
```

- **What counts** is what the containers get: a looser profile, `cap_add` or
  `pids` beyond what the minimum gives, and the same or `privileged` in a
  compose file. `user` and `writable` don't count.
- **Raising it restarts nothing.** What runs below keeps running, and is held
  to it at its next deploy. An environment whose last deploy is from before
  minimums may be listed as not known: its next deploy tells.
- **Raising it** takes `servers.manage`. Lowering it takes `apps.deploy_host`
  on the node too, and asks to confirm.
- **Replicas:** Docktrine doesn't move a replica by itself to a node whose
  minimum it's below. Only a deploy puts one there.
- The [preflight checks](launching.md#preflight-checks) say it before a deploy does.

### Moving an app to a stricter profile

```bash
docktrine security show shop production
docktrine security try shop production strict --user 1000 --check
docktrine security try shop production strict --user 1000
```

In the web UI it's on the environment's **Security** tab: **Try a stricter one**
checks first, and after a try that was put back, **Add it and try again** fills
in what was missing. **Configure** takes any profile, looser ones too, as a plain
deploy.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/security-try-dark.png">
  <img src="assets/screenshots/security-try-light.png" alt="Trying the strict profile on an app: its settings, what happens, and what the check found before it starts">
</picture>

`security try` deploys what runs now with the stricter profile, without
pulling images again, and watches it for 3 minutes (`--minutes`, up to 60). If
containers stop, restart or turn unhealthy, it puts back what ran before and
says why where the logs tell: "it writes to `/var/run/app`", with the line to
add to `security`. A container that had such trouble before doesn't count.

- **First it checks** (`--check` does only that): images that run as root
  and need a `user`, and files in volumes that the app can write now but not as
  its new user. It refuses for those unless you say `--anyway`, because a
  health check may pass while the app can't save anything. It also says when
  there will be a short gap, as with a published port.
- **An app may fail to write and go on.** It's kept then, and what its log
  says about it is shown: look at that before you leave it.
- **When it works** the environment keeps the profile, and deploys that
  don't name one use it. Put it in `docktrine.yaml` too, or a `security`
  there replaces it. Until then the environment's own profile stays.
- **It leaves things alone** when another deploy, a stop by hand or a
  quarantine comes in between, or a node stops answering: the result
  is then not known, and `security show` says what to look at.
- A restart of Docktrine doesn't end the watch.
- It takes `apps.deploy`. Trying a looser profile is refused: deploy with it.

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
