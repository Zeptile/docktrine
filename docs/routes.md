# Routes and the load balancer

Docktrine's load balancer (Caddy, on the gateway) sends each hostname to
where it belongs. It replaces Nginx Proxy Manager one hostname at a time.
The design is in [roadmap/load-balancer.md](roadmap/load-balancer.md).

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
granted everywhere (not per hostname yet). Everyone sees the app routes of
the environments they can see.

Some backends are always refused, whoever asks: Docker's ports and sockets,
the load balancer's admin socket, Docktrine's own port, the gateway's SSH
port, and link-local and cloud metadata addresses. With the WireGuard network
on, so are Docktrine's address on it (any port), the gateway's address there
like its other addresses, and each node's SSH port at its private address.

A backend on the WireGuard network (a node's private address, say) also
needs the `network.route` permission, which only admins have: those
machines aren't public. App routes reach a node on the network at its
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

## Moving off NPM

The **Migrate from NPM** screen (from the Routes page) walks through it:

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
Encrypt (ZeroSSL as the fallback). The **Certificates** section of the
Routes page (or `docktrine routes certs`) shows what each hostname is
served, and holds the settings:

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

Every config loaded into the load balancer is kept. The Routes page lists
them with what caused each one; **Changes** shows the difference from the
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

## Playbooks for assistants

An assistant with the [MCP server](mcp.md) follows these. Tools that change
routing take `dry_run`: run it first and show the plan. Ask before anything
that changes public traffic: moving hostnames, changing or deleting routes,
reverting.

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
