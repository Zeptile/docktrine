# Runbook: moving prd1-tor from NPM to the load balancer

The step-by-step plan for moving the real gateway, prd1-tor, from Nginx
Proxy Manager to Docktrine's load balancer: Docktrine's own hostname first
(it moves the moment the load balancer starts), then the test app
`notes.dev.zeptile.software`, then every other hostname, one at a time,
with a check and a way back for each. The background is in
[Side by side with NPM](load-balancer.md#side-by-side-with-npm) and the
user guide, [Routes](../routes.md#moving-off-npm).

It runs in a normal session with the user there. Nothing here has been run
on prd1-tor yet; it was rehearsed on a local copy of the setup (see
[Rehearsal](#rehearsal)).

## Rules for the session

- **One change at a time**, and the user says yes to each one that changes
  public traffic: every phase from 3 on, and every hostname in phase 6.
- **Hands off the apps.** Nothing here redeploys, restarts or edits an app
  (gymstrack, kimai, gitea, ...), except `notes/dev`, the test app, which
  can be redeployed freely. Reinstalling the node's ingress restarts it, so
  it's left out (see [Afterwards](#afterwards)).
- **Check before going on.** Every step has a check; if it fails, take that
  step's way back first and look afterwards.
- **Quiet hours.** Phase 3 has an outage of a few seconds on every
  hostname. Pick a time when that doesn't matter (not during a gymstrack
  payment rush).
- Commands run as root on prd1-tor (`ssh prd1-tor`, then `sudo -i`), unless
  they say "from the laptop".
- `<hostname>` and `vX.Y.Z` are placeholders; the rehearsal's real output
  is at the end.

## Before the day

1. **A release with the load balancer.** The user tags it (a patch bump
   from the newest tag); the release workflow publishes
   `ghcr.io/zeptile/docktrine:vX.Y.Z` and `ghcr.io/zeptile/docktrine-lb:vX.Y.Z`
   for amd64, which is what prd1-tor needs. Check both exist:

   ```sh
   docker manifest inspect ghcr.io/zeptile/docktrine:vX.Y.Z >/dev/null && echo ok
   docker manifest inspect ghcr.io/zeptile/docktrine-lb:vX.Y.Z >/dev/null && echo ok
   ```

2. **An admin API key** for the session (Access, API keys), kept in the
   shell on prd1-tor only:

   ```sh
   read -rs KEY   # paste it
   api() { curl -fsS -H "X-API-Key: $KEY" -H 'Content-Type: application/json' "$@"; }
   A=http://127.0.0.1:3000/api
   ```

   Docktrine listens on `127.0.0.1:3000` on the gateway, so these calls
   don't go through NPM or the load balancer and keep working whatever
   happens to ports 80 and 443. The `docktrine` commands below run on the
   gateway too, for the same reason, with the CLI from Docktrine's image
   (after phase 1, so it matches):

   ```sh
   docker cp docktrine:/app/cli/docktrine-linux-amd64 /usr/local/bin/docktrine
   export DOCKTRINE_API_URL=http://127.0.0.1:3000 DOCKTRINE_API_KEY=$KEY
   ```

   `docktrine lb ...` needs neither: it talks to Docktrine's local socket
   (`/opt/docktrine/data/lb.sock`) as root. The same goes for the UI through
   `ssh -L 3000:127.0.0.1:3000 prd1-tor` and `http://localhost:3000`:
   **keep that tunnel open all session.**

## Phase 0: survey (read-only)

Nothing changes here. Write the answers down: the later phases need them.

```sh
cd /opt/docktrine
grep -E '^(DOCKTRINE_(IMAGE|URL|NPM_URL|ROUTER|LOCAL_NODE|LETSENCRYPT_EMAIL|GATEWAY_IPS|PUBLIC_IP))=' .env
grep -nE 'docker.sock|docktrine-lb-admin' docker-compose.yml || echo "no load balancer mounts"
api $A/nodes | jq -r '.[] | "\(.name) \(.host) ingress \(.ingress_host):\(.ingress_port)"'

# NPM: which container, where its compose file lives, its ports
docker ps --format '{{.Names}}\t{{.Image}}\t{{.Ports}}' | grep -i nginx-proxy-manager
NPM=<its container name>
docker inspect $NPM --format '{{index .Config.Labels "com.docker.compose.project.working_dir"}} {{index .Config.Labels "com.docker.compose.project.config_files"}}'

# Who holds 80 and 443 (should be NPM's docker-proxy only)
ss -ltnup | grep -E ':(80|443)\b'

# Firewall
ufw status verbose 2>/dev/null || firewall-cmd --list-all 2>/dev/null
```

The hostnames, from NPM's UI (Hosts, Proxy Hosts: each one's source,
destination, SSL and access list), and where their DNS points (from the
laptop):

```sh
dig +short <each hostname>          # all should be prd1-tor's address
```

**Can the host reach every destination?** The load balancer runs on the
host's network, not in Docker's, so a destination that is a container name
(`gitea:3000`) doesn't resolve there and answers **502** once its hostname
moves (found in the [rehearsal](#rehearsal)). Phase 4's import flags
destinations that are container names (no dot, or `host.docker.internal`)
and leaves them on NPM, but a dotted name only Docker resolves still gets
through. On the gateway, for each NPM destination and each node's
`ingress_host`:

```sh
getent hosts <destination host> || echo "only Docker resolves this"
curl -s -o /dev/null -w '%{http_code}\n' http://<destination host>:<port>/
```

Answers to have before going on:

- **Docktrine's version**, and its own hostname (`DOCKTRINE_URL`).
- **Is NPM's compose file one we can edit?** If NPM was started by hand
  with `docker run`, phase 3 recreates it with the same volumes and the new
  ports: write the exact `docker run` line down first (`docker inspect`
  has everything).
- **Nodes.** Is prd1-tor itself a node, and under what name? Mounting the
  Docker socket in phase 2 adds a `local` node unless
  `DOCKTRINE_LOCAL_NODE=false`; if prd1-tor is already a node over SSH, that
  would be a second copy of it, so set it to `false`.
- **The hostname list**, sorted into the order of phase 6 (see there),
  with for each: Docktrine app or not, custom certificate or Let's
  Encrypt, access list or not, and whether the host reaches its
  destination. Phase 4's preview adds the import status (app, import,
  flagged, skipped).
- **Anything else on 80/443**, or a firewall in front of the machine (the
  provider's), which must allow TCP 80 and 443 to prd1-tor. They already do
  for NPM, so this is only a check.
- **The host's firewall** (`ufw status verbose` above). Docker's published
  ports bypass ufw and firewalld, so NPM works without any rule for 80/443;
  the load balancer runs on the host's network and doesn't. If ufw or
  firewalld is active and doesn't allow TCP 80 and 443 already, phase 2
  adds the rules, or every hostname goes dark in phase 3.

## Phase 1: upgrade Docktrine

Changes nothing for traffic: NPM keeps routing, and the load balancer isn't
started.

```sh
curl -fsSL https://github.com/Zeptile/docktrine/releases/download/vX.Y.Z/install.sh | sudo bash -s -- --upgrade vX.Y.Z
```

**Check:**

```sh
grep ^DOCKTRINE_IMAGE= /opt/docktrine/.env          # the new version
api $A/lb/settings | jq '{router, npm_http, npm_https}'   # "npm", null, null
docker ps -a --filter name=docktrine-lb             # nothing
```

Open a couple of apps in the browser: still NPM's certificates.

**Way back:** the installer prints the undo commands, with its backup's
name (`backups/data-<old>-<time>.tar.gz`), as in
[Upgrades](../../deploy/README.md#upgrades-and-backups).

## Phase 2: the mounts

The load balancer needs the Docker socket and the admin volume in
Docktrine's container. Upgrades don't add them. Back up the compose file
first, then edit it:

```sh
cd /opt/docktrine && cp docker-compose.yml docker-compose.yml.pre-lb
```

```yaml
services:
  docktrine:
    volumes:
      # keep the ones there
      - /var/run/docker.sock:/var/run/docker.sock
      - docktrine-lb-admin:/run/docktrine-lb

volumes:
  docktrine-lb-admin:
    name: docktrine-lb-admin
```

And, if the survey said so, `DOCKTRINE_LOCAL_NODE=false` in `.env`. Then:

```sh
docker compose up -d
```

Docktrine restarts (a few seconds; apps aren't touched).

**The host's firewall**, if the survey found ufw or firewalld active
without 80/443 allowed. Nothing changes for traffic while NPM still holds
the ports through Docker. The rules also let Docktrine's container reach
`host.docker.internal:443` for the certificate check.

```sh
ufw allow 80/tcp comment docktrine-lb && ufw allow 443/tcp comment docktrine-lb
# or: firewall-cmd --permanent --add-port=80/tcp --add-port=443/tcp && firewall-cmd --reload
```

**Check:**

```sh
docker compose ps                                   # healthy
ufw status | grep docktrine-lb                      # if ufw is active: 80/tcp and 443/tcp
api $A/nodes | jq -r '.[].name'                      # same nodes as before, no new "local"
docker ps -a --filter name=docktrine-lb             # still nothing
```

**Way back:** `cp docker-compose.yml.pre-lb docker-compose.yml`, take
`DOCKTRINE_LOCAL_NODE` out of `.env`, `docker compose up -d`. The firewall
rules can stay; to remove them, `ufw delete allow 80/tcp` and `ufw delete
allow 443/tcp`.

## Phase 3: put NPM behind the load balancer

The load balancer takes 80 and 443, and passes every hostname it has no
route for to NPM, still encrypted, so NPM keeps serving them with its own
certificates. Docktrine's own hostname is the exception: it's a system
route, on the load balancer from the start, with a certificate from
Let's Encrypt.

**Outage:** from NPM letting go of 80/443 until Caddy takes them: 3.8 s in
the rehearsal, with the image already pulled.

1. **Settings and the image first** (nothing starts yet):

   ```sh
   docker pull ghcr.io/zeptile/docktrine-lb:vX.Y.Z
   api -X PATCH $A/lb/settings -d '{"acme_email":"<the user's email>","acme_ca":"production"}' | jq '{acme_email, acme_ca}'
   ```

   Use the real CA, not staging: staging is global, so Docktrine's own
   hostname would get an untrusted certificate. One certificate per
   hostname is far below Let's Encrypt's limits.

2. **Move NPM to 8080 and 8443 on loopback.** Back up NPM's compose file
   first (the way back needs the original):

   ```sh
   cd <NPM's compose dir> && cp docker-compose.yml docker-compose.yml.pre-lb
   ```

   Then change its ports, and keep the admin port as it is:

   ```yaml
       ports:
         - "127.0.0.1:8080:80"
         - "127.0.0.1:8443:443"
         - "81:81"          # unchanged, whatever it was
   ```

   Loopback, so nobody reaches NPM around the load balancer. Then, both
   commands together (the outage starts with the first):

   ```sh
   cd <NPM's compose dir> && docker compose up -d \
     && api -X PATCH $A/lb/settings -d '{"npm_http":"127.0.0.1:8080","npm_https":"127.0.0.1:8443"}' | jq '{npm_http, npm_https}'
   ```

   Docktrine reaches NPM's admin API over the `docktrine` network
   (`DOCKTRINE_NPM_URL`), which the port change doesn't touch.

**Check** (within a minute):

```sh
docktrine lb status                         # running, in sync, npm: 127.0.0.1:8080 / 8443
ss -ltnp | grep -E ':(80|443)\b'            # caddy, not docker-proxy
for h in <every hostname>; do
  printf '%-40s ' $h; echo | openssl s_client -connect 127.0.0.1:443 -servername $h 2>/dev/null | openssl x509 -noout -issuer
done                                        # NPM's issuers, as before
curl -sI http://<an NPM hostname>/ --resolve <an NPM hostname>:80:127.0.0.1 | head -3   # NPM's redirect or page
```

From the laptop: open Docktrine's UI at its hostname (Caddy's certificate,
`routes certs --check` lists it) and a few apps (unchanged). In the UI,
**Routes** shows the load balancer running, and **Migrate from NPM** says
NPM is behind it. No alerts on the dashboard after 10 minutes.

**Way back** (NPM gets 80/443 again; also the way back from any later
phase, in one go):

```sh
api -X PATCH $A/lb/settings -d '{"router":"npm","npm_http":"","npm_https":""}'
docker stop docktrine-lb                    # the reconcile loop would within a minute
cd <NPM's compose dir> && cp docker-compose.yml.pre-lb docker-compose.yml && docker compose up -d
```

NPM still has every proxy host and certificate, including the moved ones,
so everything is back as before the migration. Docktrine's routes stay as
they were left (moved hostnames still marked as on the load balancer):
starting the migration again later puts them straight back on it, so move
them to `npm` first thing after phase 3, or review them before it.

## Phase 4: import NPM's proxy hosts

```sh
docktrine routes import            # the preview again: read the notes with the user
docktrine routes import --apply    # creates imported routes, switched off
```

Changes nothing for traffic: imported routes are off until a hostname
moves. **Flagged** hosts (advanced config, custom locations, access lists,
HTTPS upstreams, container-name destinations) and **skipped** ones stay on NPM: each needs a route made
by hand (`docktrine routes add`, off until moved) or stays on NPM until
phase 8. **App** hosts aren't imported: they move through their
environment's route.

**Check:** `docktrine routes list` shows the imported routes, disabled;
`docktrine lb status` is in sync and has no new config version.

**Way back:** `docktrine routes rm <name>` for each imported route.

## Phase 5: the test app

`notes.dev.zeptile.software` (`notes/dev`) goes first: it's ours, and it
can be redeployed and broken.

```sh
docktrine routes move notes.dev.zeptile.software lb --dry-run
docktrine routes move notes.dev.zeptile.software lb
```

**Check:**

```sh
docktrine routes test https://notes.dev.zeptile.software/      # the route notes/dev
docktrine routes certs --check | grep notes                    # Let's Encrypt, not NPM's (a few seconds)
curl -sI https://notes.dev.zeptile.software/ | head -3          # 200
curl -sI http://notes.dev.zeptile.software/ | head -3           # 308 to https
docktrine lb status                                             # in sync, nothing pending
docktrine alerts                                                # nothing new
```

Then use the app (create and read a note), and redeploy it once
(from the laptop: `docktrine deploy` in `~/prod/docktrine-notes`) to see a deploy rewrite its
route while `router` is still `npm`: the hostname stays on the load
balancer, `routes_pending` is false, and it keeps working.

For the first seconds after a move, until Caddy has the certificate
(about 5 s with the rehearsal's CA), new HTTPS connections to that hostname
fail the handshake (`tls: internal error`, and `routes certs --check` says
"none yet"). Visitors already connected keep going; a reload a moment
later works. Allow for it on every move.

**Way back:** `docktrine routes move notes.dev.zeptile.software npm`. The
next connection goes to NPM again, with its old certificate.

## Phase 6: everything else, one at a time

Order, least important first:

1. Our own tools on `*.dev.zeptile.software`, other than notes.
2. Hostnames with **access lists** on NPM, early, since NPM sees every
   visitor as `127.0.0.1` while it's behind (a visitor allow-list stops
   working): make their route by hand with the same rules first.
3. The other apps' hostnames (gitea, kimai, ...).
4. **gymstrack last**, at a quiet hour: it takes live payments. Check its
   Stripe webhook endpoint answers after the move (Stripe's dashboard shows
   the next delivery).

Hostnames with an **uploaded certificate** in NPM: upload it again first
(`docktrine routes certs add`, then pin the route to it), or Caddy gets one
from Let's Encrypt, which is fine only if DNS points at prd1-tor.

Hostnames whose NPM destination **only Docker resolves** (the survey's
list) need a backend the host reaches before they move, or they answer
502:

- A **Docktrine app**: nothing to do, it moves through its environment's
  route to the node's ingress, which the survey checked.
- Anything else: give the container a port on loopback
  (`127.0.0.1:<port>:<port>`), which recreates it, so only with the user's
  yes for that app; or leave the hostname on NPM until the load balancer
  can resolve container names (see the design's
  [Importing from NPM](load-balancer.md#importing-from-npm)). Pointing
  the route at the container's IP works (the rehearsal did) but breaks
  the next time the container is recreated.

The import flags container-name destinations and creates no route for
them; once the container has its loopback port, add the route by hand, off
until it moves:

```sh
docktrine routes add --host <hostname> --backend 127.0.0.1:<port> --disabled --dry-run
docktrine routes add --host <hostname> --backend 127.0.0.1:<port> --disabled
```

A dotted name only Docker resolves is imported as is. Changing an imported
route's backend, before its move:

```sh
docktrine routes list --json | jq '.[] | select(.name=="<route>") | .backends=[{"address":"127.0.0.1:<port>"}]' > route.json
docktrine routes add -f route.json --dry-run
docktrine routes add -f route.json
```

For each hostname, the same loop:

```sh
docktrine routes move <hostname> lb --dry-run   # read it out: route, with which hostnames, certificate
docktrine routes move <hostname> lb             # after the user's yes
docktrine routes test https://<hostname>/
docktrine routes certs --check | grep <hostname>
curl -sI https://<hostname>/ | head -3          # same answer as before the move
docktrine lb status                              # in sync, nothing pending
```

An imported route moves with all its hostnames: the dry run lists them.
A 502 right after the move is almost always the backend: `docker logs
docktrine-lb 2>&1 | grep <hostname> | tail` names it. Open the site in a
browser too. Wait a few minutes between hostnames and
watch `docktrine alerts`; a `cert-missing` alert means the ACME challenge
fails (DNS not on prd1-tor, or a firewall).

**Way back, per hostname:** `docktrine routes move <hostname> npm`.

A 502 or a certificate error after a move follows the
[502 playbook](../routes.md#a-hostname-returns-502-or-a-certificate-error),
after moving the hostname back.

## Phase 7: send new deploys to the load balancer

Once every app hostname is on the load balancer and has had a day of
traffic:

```sh
api -X PATCH $A/lb/settings -d '{"router":"lb"}' | jq .router
```

(Or **Send new deploys to the load balancer** on the Migrate screen.) New
deploys write their routes on the load balancer and stop writing NPM proxy
hosts.

**Check:** redeploy `notes/dev`; its environment page lists the hostname
with no "Routes pending", and `docktrine routes list` shows its route
updated.

**Way back:** `api -X PATCH $A/lb/settings -d '{"router":"npm"}'`. Hostnames
moved back to NPM after this stay there only until their environment's next
deploy, so set the router back before moving apps back.

## Phase 8: NPM goes

When nothing is left on NPM (the Migrate screen's **Served by** column is
all load balancer) and a few days have passed with no alerts:

1. Take NPM out of the path. Settings first, so the load balancer stops
   sending to it (it keeps running, since `router` is `lb`):

   ```sh
   api -X PATCH $A/lb/settings -d '{"npm_http":"","npm_https":""}' | jq '{router, npm_http, npm_https}'
   ```

   Unknown hostnames now get the plain 404 page, and connections without
   SNI are refused (`nosni_default`).

2. Stop NPM, but keep its volumes for a while:

   ```sh
   cd <NPM's compose dir> && docker compose stop
   ```

3. Take `DOCKTRINE_NPM_URL` and NPM's credentials out of
   `/opt/docktrine/.env`, then `docker compose up -d` in `/opt/docktrine`,
   so destroys stop trying to reach NPM.

**Check:** every hostname still answers (the loop of phase 3, now with
Let's Encrypt or uploaded certificates), and a hostname nobody routes gets
the 404 page:

```sh
curl -sk https://nothing.invalid/ --resolve nothing.invalid:443:127.0.0.1 -w ' %{http_code}\n'   # No app here 404
```

(`https://127.0.0.1/` sends no SNI, so it's refused, as `nosni_default`
says.)

**Way back:** start NPM again (`docker compose start`), put the
`DOCKTRINE_NPM_URL` lines back, and set `npm_http`/`npm_https` again as in
phase 3.

Removing NPM's container and volumes is a separate decision, weeks later.

## Afterwards

Not part of the migration, each its own decision with the user:

- **HTTP/3**: `api -X PATCH $A/lb/settings -d '{"http3":true}'` and open
  UDP 443 (`ufw allow 443/udp`) on prd1-tor and any provider firewall.
- **Visitors' addresses.** Nodes installed before the load balancer keep
  Traefik's `forwardedheaders.insecure` (any client can set
  `X-Forwarded-For`). Reinstalling the ingress
  (`docktrine nodes ingress <node> --port <port>`) fixes it, but restarts
  Traefik, which blinks every app on that node. If nodes reach prd1-tor
  over public addresses, set `DOCKTRINE_GATEWAY_IPS` on the gateway first.
- **The default certificate** for `*.dev.zeptile.software` through DNS-01
  (Cloudflare token), so new dev hostnames are served at once.

## If something goes wrong

- **One hostname:** move it back (`routes move <hostname> npm`).
- **A config change broke many:** `docktrine lb history`, then
  `docktrine lb revert <version>` (pins the load balancer; `lb resume`
  after the fix).
- **The UI is unreachable through its hostname:** the SSH tunnel to
  `127.0.0.1:3000` still works; `docktrine lb safe-mode` loads only
  Docktrine's own routes.
- **Everything:** phase 3's way back puts NPM on 80/443 with every proxy
  host it had.

## Rehearsal

Every phase was run on 2026-12-12 against a local copy of prd1-tor's
shape, built from this branch: a systemd Ubuntu 24.04 container with Docker
29 as the gateway, NPM 2.12.3 from its own compose file on 80/443 with an
uploaded certificate, Docktrine installed with `--with-npm` and then
stripped of the load balancer mounts (an install from before the load
balancer), two whoami containers as non-app hosts (`gitea`, `kimai`), and
`notes/dev` deployed through Docktrine on the `local` node. Pebble stood in
for Let's Encrypt (`DOCKTRINE_LB_ACME_DIRECTORY`, test-only), so
certificates are Pebble's below. Hostnames were `*.sim.test`. Phase 1 (the
upgrade) wasn't repeated: step 8 tested it. Then everything was removed.

What it changed in this runbook: both compose backups were taken after the
edit (now before); the container-name destinations below; the handshake
failures right after a move; and the phase 8 check, which used a bare IP.

Phase 3, NPM behind the load balancer (outage measured with `curl` every
0.1 s on one hostname: 3.8 s):

```
$ docktrine lb status
Mode:       live
Router:     npm
NPM:        behind the load balancer at 127.0.0.1:8080 and 127.0.0.1:8443; hostnames with no route go there
Container:  docktrine-lb, running
Image:      ghcr.io/zeptile/docktrine-lb:v0.2.99
Config:     running e3904d4dd656, wanted e3904d4dd656, in sync: yes
Status:     ok, last seen 2026-12-13 02:34:04
Last load:  version 1, settings, accepted, 2026-12-13 02:34:04
$ ss -ltnp | grep -E ':(80|443)\b'
LISTEN 0  4096  *:443  *:*  users:(("caddy",pid=5747,fd=8))
LISTEN 0  4096  *:80   *:*  users:(("caddy",pid=5747,fd=4))
gitea.sim.test        issuer=CN = npm-sim
kimai.sim.test        issuer=CN = npm-sim
notes.sim.test        issuer=CN = npm-sim
docktrine.sim.test    issuer=CN = Pebble Intermediate CA 66b27f
```

Phase 4, the import:

```
NPM  HOSTNAMES           FORWARD                 IMPORT           ON LB
3    docktrine.sim.test  http://docktrine:3000   route docktrine  docktrine.sim.test
1    gitea.sim.test      http://gitea-sim:80     import
2    kimai.sim.test      http://kimai-sim:80     import
4    notes.sim.test      http://172.17.0.2:8000  app notes/dev
Created 2 imported route(s), disabled.
```

Phase 5, the test app (the first check is right after the move; ten
seconds later the certificate is there):

```
$ docktrine routes move notes.sim.test lb
Moved notes.sim.test to the load balancer (route notes/dev).
  Certificates to request: notes.sim.test
$ docktrine routes test https://notes.sim.test/
notes.sim.test/ -> route "notes/dev" (4, generated) -> 172.17.0.2:8000
$ docktrine routes certs --check
notes.sim.test      none yet (remote error: tls: internal error)
$ curl -sI http://notes.sim.test/
HTTP/1.1 308 Permanent Redirect
$ docktrine routes certs --check        # 10 s later
notes.sim.test      acme         Pebble Intermediate CA 66b27f  2027-03-13
```

A redeploy while `router` was `npm` logged "Routes loaded", and
`routes_pending` stayed false.

Phase 6, a container-name destination, and its way back:

```
$ docktrine routes move gitea.sim.test lb
$ curl -sk -o /dev/null -w '%{http_code}\n' https://gitea.sim.test/
502
$ docker logs docktrine-lb 2>&1 | grep gitea-sim
... "dial tcp: lookup gitea-sim on 1.1.1.1:53: no such host" ...
$ docktrine routes move gitea.sim.test npm
200 issuer=CN = npm-sim
```

With `kimai`'s backend changed to an address the host reaches first, the
same loop went through: 200, Pebble's certificate, in sync, no alerts.

Phases 7 and 8: router `lb`, `notes/dev` redeployed ("Routes loaded"),
then NPM's addresses cleared and NPM stopped:

```
gitea.sim.test         200 issuer=CN = Pebble Intermediate CA 66b27f
kimai.sim.test         200 issuer=CN = Pebble Intermediate CA 66b27f
notes.sim.test         200 issuer=CN = Pebble Intermediate CA 66b27f
docktrine.sim.test     200 issuer=CN = Pebble Intermediate CA 66b27f
$ curl -sk https://nothing.invalid/ --resolve nothing.invalid:443:127.0.0.1 -w ' %{http_code}\n'
No app here 404
```

The ways back: phase 8's (NPM started, addresses set again, `gitea` moved
back: NPM's certificate again), then phase 3's from there, with `router`
`lb` and every hostname moved:

```
0.0.0.0:443 users:(("docker-proxy",...))
0.0.0.0:80  users:(("docker-proxy",...))
gitea.sim.test         200 issuer=CN = npm-sim
kimai.sim.test         200 issuer=CN = npm-sim
notes.sim.test         200 issuer=CN = npm-sim
docktrine.sim.test     200 issuer=CN = npm-sim
docktrine-lb Exited (0) About a minute ago     # a minute later: stays stopped
```
